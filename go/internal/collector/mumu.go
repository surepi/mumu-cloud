package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"mumu-cloud/internal/hostops"
	"mumu-cloud/internal/rentalname"
)

type LocalInstance struct {
	ID               string `json:"id"`
	Index            string `json:"index"`
	CreatedTimestamp string `json:"created_timestamp"`
}

type MuMuInstance struct {
	Index            string `json:"index"`
	CreatedTimestamp string `json:"created_timestamp"`
	Name             string `json:"name"`
	State            string `json:"state"`
	Serial           string `json:"serial,omitempty"`
	processStarted   *bool
	androidStarted   bool
	headlessPID      int
}

type MuMu struct {
	*ADB
	bindings    map[string]LocalInstance
	discovered  map[string]LocalInstance
	bindingMu   sync.RWMutex
	provisionMu sync.Mutex
	hostCPU     cpuTimes
	mutations   chan struct{}
}

func NewMuMu(cfg Config) (*MuMu, error) {
	if cfg.Mode != "local_mumu" || !filepath.IsAbs(cfg.ManagerPath) || !filepath.IsAbs(cfg.ADBPath) {
		return nil, fmt.Errorf("local_mumu 需要 MuMuManager.exe 和 MuMu 自带 adb.exe 的绝对路径")
	}
	if cfg.RemoteHost != "" || len(cfg.RemoteInstances) != 0 {
		return nil, fmt.Errorf("local_mumu 配置使用 local_instances")
	}
	for alias, path := range cfg.Templates {
		if strings.HasPrefix(alias, "clone-0-") || !safeID.MatchString(alias) || !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".mumudata") {
			return nil, fmt.Errorf("templates 需要合法别名和 .mumudata 的绝对路径")
		}
	}
	adb, err := newADB(cfg)
	if err != nil {
		return nil, err
	}
	bindings := make(map[string]LocalInstance, len(cfg.LocalInstances))
	indices := make(map[string]bool, len(cfg.LocalInstances))
	for _, binding := range cfg.LocalInstances {
		if !safeID.MatchString(binding.ID) || !validIndex(binding.Index) ||
			!validTimestamp(binding.CreatedTimestamp) || bindings[binding.ID].ID != "" || indices[binding.Index] {
			return nil, fmt.Errorf("本机清单有无效或重复的 ID、编号或创建时间")
		}
		bindings[binding.ID] = binding
		indices[binding.Index] = true
	}
	return &MuMu{ADB: adb, bindings: bindings, mutations: make(chan struct{}, 1)}, nil
}

func validIndex(index string) bool {
	return decimal.MatchString(index) && (index == "0" || index[0] != '0')
}

func validTimestamp(value string) bool {
	timestamp, err := strconv.ParseInt(value, 10, 64)
	return err == nil && timestamp > 0 && strconv.FormatInt(timestamp, 10) == value
}

func (m *MuMu) info(ctx context.Context, index string) ([]MuMuInstance, error) {
	raw, err := m.managerCommand(ctx, 3*time.Second, "info", "-v", index)
	if err != nil {
		return nil, err
	}
	return parseMuMuInfo(raw)
}

func (m *MuMu) managerCommand(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if args[0] != "info" {
		select {
		case m.mutations <- struct{}{}:
			defer func() { <-m.mutations }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	cmd := localCommand(ctx, m.cfg.ManagerPath, args...)
	cmd.Dir = filepath.Dir(m.cfg.ManagerPath)
	cmd.Env = m.env
	cmd.WaitDelay = 500 * time.Millisecond
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("MuMuManager 执行失败: %w", err)
	}
	return raw, nil
}

func (m *MuMu) Inventory(ctx context.Context) ([]MuMuInstance, error) {
	return m.info(ctx, "all")
}

func (m *MuMu) Discover(ctx context.Context) ([]Device, error) {
	devices, err := m.discoverLocal(ctx)
	if err != nil {
		return nil, err
	}
	checked, err := m.ADB.discover(ctx, devices)
	if err == nil || ctx.Err() != nil {
		return checked, err
	}
	slog.Warn("ADB 检查失败，保留 MuMu 清单", "error", err)
	for i := range devices {
		if devices[i].State == "ready" {
			devices[i].State = "unknown"
			devices[i].fault = faultText("本机 5037 检查失败，" + err.Error())
		}
	}
	return devices, nil
}

func (m *MuMu) discoverLocal(ctx context.Context) ([]Device, error) {
	// 模板导入期间继续上报已绑定的实例，等导入分配好 ID 再接入新实例。
	allowNew := m.cfg.AutoDiscover && m.provisionMu.TryLock()
	if allowNew {
		defer m.provisionMu.Unlock()
	}
	inventory, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	return m.inventoryDevices(inventory, allowNew), nil
}

func (m *MuMu) inventoryDevices(inventory []MuMuInstance, allowNew bool) []Device {
	byIndex := make(map[string]MuMuInstance, len(inventory))
	for _, item := range inventory {
		byIndex[item.Index] = item
	}
	m.bindingMu.Lock()
	defer m.bindingMu.Unlock()

	devices := make([]Device, 0, len(inventory))
	for _, binding := range m.bindings {
		item := byIndex[binding.Index]
		if item.CreatedTimestamp == binding.CreatedTimestamp {
			devices = append(devices, item.device(binding.ID, false))
			delete(byIndex, item.Index)
		} else {
			delete(m.nextConnect, binding.ID)
		}
	}
	discovered := make(map[string]LocalInstance)
	for _, item := range byIndex {
		key := hostops.DiscoveredID(item.Index, item.CreatedTimestamp)
		if _, reserved := m.bindings[key]; reserved || (!allowNew && m.discovered[key].ID == "") {
			continue
		}
		discovered[key] = LocalInstance{ID: key, Index: item.Index, CreatedTimestamp: item.CreatedTimestamp}
		devices = append(devices, item.device(key, true))
	}
	for key := range m.discovered {
		if discovered[key].ID == "" {
			delete(m.nextConnect, key)
		}
	}
	m.discovered = discovered
	sort.Slice(devices, func(i, j int) bool { return devices[i].ID < devices[j].ID })
	return devices
}

func (item MuMuInstance) device(id string, autoDiscovered bool) Device {
	base := []rune(rentalname.Base(item.Name, item.Index))
	return Device{
		ID: id, Index: item.Index, Name: string(base[:min(len(base), 160)]),
		State: item.State, Serial: item.Serial, localTitle: item.Name, bindingIdentity: item.CreatedTimestamp,
		autoDiscovered: autoDiscovered,
	}
}

func (m *MuMu) verifyCaptureTarget(ctx context.Context, device Device) error {
	binding, ok := m.lookupBinding(device.ID)
	if !ok || binding.Index != device.Index || device.Serial == "" {
		return fmt.Errorf("实例缺少有效的本机绑定")
	}
	instance, err := m.boundInstance(ctx, binding)
	if err != nil {
		return err
	}
	if instance.Serial != device.Serial || instance.State != "ready" {
		return fmt.Errorf("MuMu 实例状态或 ADB 端口已变化")
	}
	return nil
}

func (m *MuMu) lookupBinding(id string) (LocalInstance, bool) {
	m.bindingMu.RLock()
	defer m.bindingMu.RUnlock()
	binding, ok := m.bindings[id]
	if !ok {
		binding, ok = m.discovered[id]
	}
	return binding, ok
}

func (m *MuMu) boundInstance(ctx context.Context, binding LocalInstance) (MuMuInstance, error) {
	inventory, err := m.info(ctx, binding.Index)
	if err != nil {
		return MuMuInstance{}, err
	}
	if len(inventory) != 1 || inventory[0].Index != binding.Index ||
		inventory[0].CreatedTimestamp != binding.CreatedTimestamp {
		return MuMuInstance{}, errMuMuIdentity
	}
	return inventory[0], nil
}

func parseMuMuInfo(raw []byte) ([]MuMuInstance, error) {
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	if !utf8.Valid(raw) {
		var err error
		raw, err = simplifiedchinese.GB18030.NewDecoder().Bytes(raw)
		if err != nil {
			return nil, fmt.Errorf("解码 MuMuManager 实例清单: %w", err)
		}
	}
	rows, err := mumuInfoRows(raw)
	if err != nil {
		return nil, fmt.Errorf("读取 MuMuManager 实例清单: %w", err)
	}
	instances := make([]MuMuInstance, 0, len(rows))
	indices, endpoints := map[string]bool{}, map[string]int{}
	for _, raw := range rows {
		var row struct {
			Index     json.Number     `json:"index"`
			Created   json.Number     `json:"created_timestamp"`
			Name      string          `json:"name"`
			ErrorCode int             `json:"error_code"`
			Process   *bool           `json:"is_process_started"`
			Android   *bool           `json:"is_android_started"`
			PID       json.RawMessage `json:"headless_pid"`
			Host      string          `json:"adb_host_ip"`
			Port      int             `json:"adb_port"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			return nil, fmt.Errorf("读取 MuMu 实例字段: %w", err)
		}
		name := []rune(strings.TrimSpace(row.Name))
		index, created := row.Index.String(), row.Created.String()
		if row.ErrorCode != 0 || !validIndex(index) || !validTimestamp(created) || len(name) == 0 || indices[index] {
			return nil, fmt.Errorf("MuMu 实例信息不完整或索引重复")
		}
		indices[index] = true
		var pidField json.Number
		_ = json.Unmarshal(row.PID, &pidField)
		pid, _ := strconv.Atoi(pidField.String())
		item := MuMuInstance{
			Index: index, CreatedTimestamp: created, Name: string(name), State: "unknown",
			processStarted: row.Process, androidStarted: row.Android != nil && *row.Android, headlessPID: pid,
		}
		if row.Process != nil {
			switch {
			case !*row.Process:
				item.State = "stopped"
			case row.Android != nil && !*row.Android:
				item.State = "starting"
			case row.Android != nil && row.Port >= 1 && row.Port <= 65535 &&
				(row.Host == "127.0.0.1" || strings.EqualFold(row.Host, "localhost")):
				item.State = "ready"
				item.Serial = "127.0.0.1:" + strconv.Itoa(row.Port)
				endpoints[item.Serial]++
			}
		}
		instances = append(instances, item)
	}
	for i, item := range instances {
		if endpoints[item.Serial] > 1 {
			instances[i].State, instances[i].Serial = "unknown", ""
		}
	}
	sort.Slice(instances, func(i, j int) bool {
		a, b := instances[i].Index, instances[j].Index
		if len(a) == len(b) {
			return a < b
		}
		return len(a) < len(b)
	})
	return instances, nil
}

func mumuInfoRows(raw []byte) ([]json.RawMessage, error) {
	if len(raw) > 0 && raw[0] == '[' {
		var rows []json.RawMessage
		err := json.Unmarshal(raw, &rows)
		return rows, err
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if root == nil {
		return nil, fmt.Errorf("实例清单为空响应")
	}
	if status, ok := root["error_code"]; ok {
		var code int
		if err := json.Unmarshal(status, &code); err != nil || code != 0 {
			return nil, fmt.Errorf("MuMuManager 返回错误码 %s", status)
		}
		delete(root, "error_code")
	}
	if _, ok := root["index"]; ok {
		return []json.RawMessage{raw}, nil
	}
	if items, ok := root["instances"]; ok && len(items) > 0 && items[0] == '[' {
		return mumuInfoRows(items)
	}
	rows := make([]json.RawMessage, 0, len(root))
	for key, row := range root {
		if !validIndex(key) {
			return nil, fmt.Errorf("实例清单的索引格式无效")
		}
		rows = append(rows, row)
	}
	return rows, nil
}

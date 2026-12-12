package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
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
}

type MuMu struct {
	*ADB
	bindings map[string]LocalInstance
}

func NewMuMu(cfg Config) (*MuMu, error) {
	if cfg.Mode != "local_mumu" || !filepath.IsAbs(cfg.ManagerPath) || !filepath.IsAbs(cfg.ADBPath) {
		return nil, fmt.Errorf("local_mumu 需要 MuMuManager.exe 和 MuMu 自带 adb.exe 的绝对路径")
	}
	if cfg.RemoteHost != "" || len(cfg.RemoteInstances) != 0 {
		return nil, fmt.Errorf("local_mumu 配置使用 local_instances")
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
	return &MuMu{ADB: adb, bindings: bindings}, nil
}

func validIndex(index string) bool {
	return decimal.MatchString(index) && (index == "0" || index[0] != '0')
}

func validTimestamp(value string) bool {
	timestamp, err := strconv.ParseInt(value, 10, 64)
	return err == nil && timestamp > 0 && strconv.FormatInt(timestamp, 10) == value
}

func (m *MuMu) info(ctx context.Context, index string) ([]MuMuInstance, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.cfg.ManagerPath, "info", "-v", index)
	cmd.Dir = filepath.Dir(m.cfg.ManagerPath)
	cmd.Env = m.env
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("MuMuManager 查询实例: %w", err)
	}
	return parseMuMuInfo(raw)
}

func (m *MuMu) Inventory(ctx context.Context) ([]MuMuInstance, error) {
	return m.info(ctx, "all")
}

func (m *MuMu) Discover(ctx context.Context) ([]Device, error) {
	inventory, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	byIndex := make(map[string]MuMuInstance, len(inventory))
	for _, item := range inventory {
		byIndex[item.Index] = item
	}
	devices := make([]Device, 0, len(m.cfg.LocalInstances))
	for _, binding := range m.cfg.LocalInstances {
		item := byIndex[binding.Index]
		if item.CreatedTimestamp == binding.CreatedTimestamp {
			devices = append(devices, Device{
				ID: binding.ID, Index: item.Index, Name: item.Name, State: item.State, Serial: item.Serial,
			})
		} else {
			delete(m.nextConnect, binding.ID)
		}
	}
	return m.ADB.discover(ctx, devices)
}

func (m *MuMu) verifyCaptureTarget(ctx context.Context, device Device) error {
	binding, ok := m.bindings[device.ID]
	if !ok || binding.Index != device.Index || device.Serial == "" {
		return fmt.Errorf("实例缺少有效的本机绑定")
	}
	inventory, err := m.info(ctx, binding.Index)
	if err != nil {
		return err
	}
	if len(inventory) != 1 || inventory[0].Index != binding.Index ||
		inventory[0].CreatedTimestamp != binding.CreatedTimestamp ||
		inventory[0].Serial != device.Serial || inventory[0].State != "ready" {
		return fmt.Errorf("MuMu 实例身份或 ADB 端口已变化")
	}
	return nil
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
			Index     json.Number `json:"index"`
			Created   json.Number `json:"created_timestamp"`
			Name      string      `json:"name"`
			ErrorCode int         `json:"error_code"`
			Process   *bool       `json:"is_process_started"`
			Android   *bool       `json:"is_android_started"`
			Host      string      `json:"adb_host_ip"`
			Port      int         `json:"adb_port"`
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
		item := MuMuInstance{Index: index, CreatedTimestamp: created, Name: string(name[:min(len(name), 160)]), State: "unknown"}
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

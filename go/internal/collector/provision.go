package collector

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mumu-cloud/internal/hostops"
)

func isHostJobID(id string) bool {
	_, err := hex.DecodeString(id)
	return len(id) == 32 && err == nil
}

func (m *MuMu) managedDir() string {
	return filepath.Join(m.cfg.ADBStateDir, "managed-instances")
}

func (m *MuMu) loadManagedBindings() error {
	files, err := os.ReadDir(m.managedDir())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(file.Name(), ".json")
		var binding LocalInstance
		raw, err := os.ReadFile(filepath.Join(m.managedDir(), file.Name()))
		if err != nil {
			return err
		}
		if json.Unmarshal(raw, &binding) != nil || !isHostJobID(id) || binding.ID != hostops.LocalID(id) ||
			!validIndex(binding.Index) || !validTimestamp(binding.CreatedTimestamp) {
			return fmt.Errorf("管理实例绑定文件无效: %s", file.Name())
		}
		if err := m.addManagedBinding(binding); err != nil {
			return err
		}
	}
	return nil
}

func (m *MuMu) addManagedBinding(binding LocalInstance) error {
	m.bindingMu.Lock()
	defer m.bindingMu.Unlock()
	for _, existing := range m.bindings {
		if (existing.ID == binding.ID || (existing.Index == binding.Index && existing.CreatedTimestamp == binding.CreatedTimestamp)) &&
			existing != binding {
			return fmt.Errorf("新实例绑定与本机已有条目冲突")
		}
	}
	m.bindings[binding.ID] = binding
	return nil
}

func (m *MuMu) saveManagedBinding(jobID string, binding LocalInstance) error {
	if err := os.MkdirAll(m.managedDir(), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(m.managedDir(), ".binding-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(binding)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(file.Name(), filepath.Join(m.managedDir(), jobID+".json")); err != nil {
		return err
	}
	return m.addManagedBinding(binding)
}

func (m *MuMu) provision(ctx context.Context, task hostops.Task) hostops.Result {
	if !isHostJobID(task.ID) {
		return hostops.Result{Status: "failed", Detail: "模板任务标识无效"}
	}
	var command []string
	if strings.HasPrefix(task.Template, "clone-0-") {
		zero, ok := m.lookupBinding("win-0")
		if !ok || zero.Index != "0" || task.Template != "clone-0-"+zero.CreatedTimestamp || task.ReplaceLocal == zero.ID {
			return hostops.Result{Status: "failed", Detail: "0 号模板绑定不匹配"}
		}
		command = []string{"clone", "-v", "0", "-n", "1"}
	} else {
		path, allowed := m.cfg.Templates[task.Template]
		if !allowed {
			return hostops.Result{Status: "failed", Detail: "未登记该模板"}
		}
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return hostops.Result{Status: "failed", Detail: "模板文件不可用"}
		}
		command = []string{"import", "-p", path, "-n", "1"}
	}
	if task.ReplaceLocal != "" && m.powerBinding(task.ReplaceLocal) != task.ReplaceIdentity {
		return hostops.Result{Status: "failed", Detail: "待回收实例绑定已变化"}
	}
	m.provisionMu.Lock()
	defer m.provisionMu.Unlock()
	localID := hostops.LocalID(task.ID)
	binding, haveBinding := m.lookupBinding(localID)
	if !haveBinding {
		inventory, err := m.Inventory(ctx)
		if err != nil {
			return hostops.Result{Status: "failed", Detail: "导入前无法读取 MuMu 实例清单"}
		}
		old := make(map[string]bool, len(inventory))
		for _, instance := range inventory {
			old[instance.Index] = true
		}
		if command[0] == "clone" {
			valid := false
			for _, item := range inventory {
				if item.Index == "0" && item.State == "stopped" && task.Template == "clone-0-"+item.CreatedTimestamp {
					valid = true
				}
			}
			if !valid {
				return hostops.Result{Status: "failed", Detail: "0 号模板未停机或身份已改变"}
			}
		}
		raw, err := m.managerCommand(ctx, 120*time.Second, command...)
		if err != nil {
			return hostops.Result{Status: "uncertain", Detail: "模板导入未返回，请检查多开器"}
		}
		if err := controlError(raw, ""); err != nil {
			return hostops.Result{Status: "failed", Detail: err.Error()}
		}
		inventory, err = m.Inventory(ctx)
		if err != nil {
			return hostops.Result{Status: "uncertain", Detail: "导入后无法读取实例清单"}
		}
		for _, instance := range inventory {
			if old[instance.Index] {
				continue
			}
			if binding.ID != "" {
				return hostops.Result{Status: "uncertain", Detail: "导入期间出现多个新实例，请人工核对"}
			}
			binding = LocalInstance{ID: localID, Index: instance.Index, CreatedTimestamp: instance.CreatedTimestamp}
		}
		if binding.ID == "" {
			return hostops.Result{Status: "uncertain", Detail: "无法在多开器中确认新实例"}
		}
		if err := m.saveManagedBinding(task.ID, binding); err != nil {
			return hostops.Result{Status: "uncertain", Detail: "新实例已创建，保存绑定失败"}
		}
	}
	state, detail := m.Power(ctx, localID, "launch")
	if state == "succeeded" && task.ReplaceLocal != "" {
		if previous, _ := m.Power(ctx, task.ReplaceLocal, "shutdown"); previous != "succeeded" {
			return hostops.Result{Status: "uncertain", Detail: "新实例已就绪，旧实例的停机仍待确认"}
		}
	}
	return hostops.Result{Status: state, Detail: detail, Identity: binding.CreatedTimestamp}
}

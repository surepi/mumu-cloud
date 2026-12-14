package collector

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
	"mumu-cloud/internal/hostops"
)

var kernel = windows.NewLazySystemDLL("kernel32.dll")
var getSystemTimes = kernel.NewProc("GetSystemTimes")
var getMemoryStatus = kernel.NewProc("GlobalMemoryStatusEx")

func filetimeTicks(value windows.Filetime) uint64 {
	return uint64(value.HighDateTime)<<32 | uint64(value.LowDateTime)
}

func (m *MuMu) readHostMetrics() *hostops.Metrics {
	result := &hostops.Metrics{}
	var idle, kernelTime, user windows.Filetime
	ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernelTime)), uintptr(unsafe.Pointer(&user)))
	if ok != 0 {
		now := cpuTimes{idle: filetimeTicks(idle), total: filetimeTicks(kernelTime) + filetimeTicks(user)}
		if m.hostCPU.total > 0 && now.total > m.hostCPU.total && now.idle >= m.hostCPU.idle {
			total, idle := now.total-m.hostCPU.total, now.idle-m.hostCPU.idle
			if idle <= total {
				cpu := int((total - idle) * 100 / total)
				result.CPU = &cpu
			}
		}
		m.hostCPU = now
	}
	var memory struct {
		Length, Load                                      uint32
		Total, Available, TotalPage, FreePage             uint64
		TotalVirtual, AvailableVirtual, AvailableExtended uint64
	}
	memory.Length = uint32(unsafe.Sizeof(memory))
	ok, _, _ = getMemoryStatus.Call(uintptr(unsafe.Pointer(&memory)))
	if ok != 0 && memory.Available <= memory.Total {
		result.MemoryTotal, result.MemoryUsed = memory.Total, memory.Total-memory.Available
	}
	folder, err := windows.UTF16PtrFromString(filepath.Dir(m.cfg.ManagerPath))
	if err == nil {
		var total, free uint64
		if err := windows.GetDiskFreeSpaceEx(folder, nil, &total, &free); err == nil && free <= total {
			result.DiskTotal, result.DiskUsed = total, total-free
		}
	}
	return result
}

func systemPower(ctx context.Context, kind string) error {
	option := "/s"
	if kind == "restart" {
		option = "/r"
	}
	path := filepath.Join(os.Getenv("SystemRoot"), "System32", "shutdown.exe")
	if !filepath.IsAbs(path) {
		return fmt.Errorf("无法定位 Windows 电源命令")
	}
	if err := localCommand(ctx, path, option, "/t", "15").Run(); err != nil {
		return fmt.Errorf("Windows 电源操作失败: %w", err)
	}
	return nil
}

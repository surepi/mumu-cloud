package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func hideConsole() {
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	var pid uint32
	owners, _, _ := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pid)), 1)
	if owners != 1 || pid != uint32(os.Getpid()) {
		return
	}
	window, _, _ := kernel.NewProc("GetConsoleWindow").Call()
	if window != 0 {
		windows.NewLazySystemDLL("user32.dll").NewProc("ShowWindow").Call(window, 0)
	}
}

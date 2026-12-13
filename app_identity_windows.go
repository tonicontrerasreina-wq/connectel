//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

const connectelAppUserModelID = "Connectel.Desktop"

func setProcessAppUserModelID() {
	id, err := syscall.UTF16PtrFromString(connectelAppUserModelID)
	if err != nil {
		return
	}
	shell32 := syscall.NewLazyDLL("shell32.dll")
	proc := shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
	proc.Call(uintptr(unsafe.Pointer(id)))
}

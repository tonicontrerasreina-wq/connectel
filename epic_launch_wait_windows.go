//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var epicWaitState = struct {
	sync.Mutex
	active bool
}{}
var pProcessSnapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
var pProcessFirst = kernel32.NewProc("Process32FirstW")
var pProcessNext = kernel32.NewProc("Process32NextW")
var pProcessImagePath = kernel32.NewProc("QueryFullProcessImageNameW")

type epicProcessEntry struct {
	Size              uint32
	Usage             uint32
	ProcessID         uint32
	DefaultHeapID     uintptr
	ModuleID          uint32
	Threads           uint32
	ParentProcessID   uint32
	PriorityClassBase int32
	Flags             uint32
	ExeFile           [260]uint16
}

func epicGameProcessPath(base, path string) bool {
	if !filepath.IsAbs(base) || !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".exe") {
		return false
	}
	base = strings.ToLower(filepath.Clean(base))
	path = strings.ToLower(filepath.Clean(path))
	if !strings.HasPrefix(path, strings.TrimRight(base, `\/`)+`\`) {
		return false
	}
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return false
	}
	parts := strings.Split(rel, `\`)
	for _, part := range parts[:len(parts)-1] {
		switch part {
		case "easyanticheat", "anticheat", "battleye", "_redist", "redist":
			return false
		}
	}
	name := strings.ToLower(filepath.Base(path))
	for _, ignored := range []string{"launcher", "bootstrap", "anticheat", "crashreport", "crashpad", "crashhandler", "unins", "setup", "install", "updater", "update", "helper", "epicwebhelper"} {
		if strings.Contains(name, ignored) {
			return false
		}
	}
	return true
}

func epicGameProcessRunning(directory string) bool {
	snapshot, _, _ := pProcessSnapshot.Call(2, 0)
	if snapshot == 0 || snapshot == ^uintptr(0) {
		return false
	}
	defer pCloseHandle.Call(snapshot)
	var entry epicProcessEntry
	// Reuse one buffer for the entire snapshot: allocating the maximum Windows
	// image path once per process creates megabytes of garbage on every poll.
	var buf [32768]uint16
	entry.Size = uint32(unsafe.Sizeof(entry))
	ok, _, _ := pProcessFirst.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	for ok != 0 {
		process, _, _ := pOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(entry.ProcessID))
		if process != 0 {
			size := uint32(len(buf))
			found, _, _ := pProcessImagePath.Call(process, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
			pCloseHandle.Call(process)
			if found != 0 && epicGameProcessPath(directory, syscall.UTF16ToString(buf[:size])) {
				return true
			}
		}
		ok, _, _ = pProcessNext.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	}
	return false
}

func canWatchEpicFolder(directory string) bool {
	if !filepath.IsAbs(directory) || filepath.Dir(filepath.Clean(directory)) == filepath.Clean(directory) {
		return false
	}
	info, err := os.Stat(directory)
	return err == nil && info.IsDir()
}

func beginEpicWait() error {
	epicWaitState.Lock()
	if epicWaitState.active {
		epicWaitState.Unlock()
		return errors.New("Ya hay un juego de Epic esperando a iniciarse.")
	}
	epicWaitState.active = true
	epicWaitState.Unlock()
	return nil
}
func endEpicWait() { epicWaitState.Lock(); epicWaitState.active = false; epicWaitState.Unlock() }

func waitForEpicGame(directory, name string) error {
	defer endEpicWait()
	setActionResult(nil, "Esperando a Epic para iniciar "+name+"…")
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	deadline := time.NewTimer(8 * time.Minute)
	defer deadline.Stop()
	reminder := time.NewTicker(25 * time.Second)
	defer reminder.Stop()
	stable := 0
	for {
		select {
		case <-uiStop:
			return nil
		case <-deadline.C:
			return fmt.Errorf("Epic sigue sin confirmar que %s se haya iniciado. Comprueba Epic y su conexión.", name)
		case <-reminder.C:
			setActionResult(nil, "Epic sigue preparando "+name+"…")
		case <-ticker.C:
			if epicGameProcessRunning(directory) {
				stable++
			} else {
				stable = 0
			}
			if stable >= 2 {
				recordGamePlayed(name)
				closeAfterGameLaunch()
				return nil
			}
		}
	}
}

//go:build windows

package main

import (
	"fmt"
	"unsafe"
)

func chooseDownloadOption(key string, bounds rect) {
	values := []int{1, 2, 3, 4, 5, 6, 7, 8}
	if key == "download_rate" {
		values = []int{0, 256, 512, 1024, 2048, 5120, 10240, 20480, 51200}
	}
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	for i, value := range values {
		label := fmt.Sprintf("%d", value)
		if key == "download_rate" {
			if value == 0 {
				label = "Sin límite"
			} else {
				label = fmt.Sprintf("%d KiB/s", value)
			}
		}
		user32.NewProc("AppendMenuW").Call(menu, 0, uintptr(i+1), uintptr(unsafe.Pointer(utf16(label))))
	}
	anchor := point{X: bounds.Left, Y: bounds.Bottom}
	user32.NewProc("ClientToScreen").Call(mainHWND, uintptr(unsafe.Pointer(&anchor)))
	chosen, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100, intptr32(anchor.X), intptr32(anchor.Y), 0, mainHWND, 0)
	if chosen == 0 || chosen > uintptr(len(values)) {
		return
	}
	next := vaultPrefs
	if key == "download_rate" {
		next.DownloadLimitKiB = values[chosen-1]
	} else {
		next.DownloadConnections = values[chosen-1]
	}
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return
	}
	vaultPrefs = next
	setActionResult(nil, "El cambio se aplicará a las descargas nuevas.")
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func chooseDownloadMode(bounds rect) {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	for i, option := range []struct{ mode, label string }{
		{"turbo", "Rápida por Wi-Fi (Telegram acelerado)"},
		{"normal", "Desde Telegram (descarga clásica)"},
	} {
		flags := uintptr(0)
		if (i == 0 && vaultPrefs.DownloadMode != "normal") || (i == 1 && vaultPrefs.DownloadMode == "normal") {
			flags = 8
		}
		user32.NewProc("AppendMenuW").Call(menu, flags, uintptr(i+1), uintptr(unsafe.Pointer(utf16(option.label))))
	}
	anchor := point{X: bounds.Left, Y: bounds.Bottom}
	user32.NewProc("ClientToScreen").Call(mainHWND, uintptr(unsafe.Pointer(&anchor)))
	selected, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100, intptr32(anchor.X), intptr32(anchor.Y), 0, mainHWND, 0)
	if selected != 1 && selected != 2 {
		return
	}
	next := vaultPrefs
	if selected == 1 {
		next.DownloadMode, next.TurboDownload = "turbo", true
	} else {
		next.DownloadMode, next.TurboDownload = "normal", false
	}
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return
	}
	vaultPrefs = next
	setActionResult(nil, "El modo se aplicará a las descargas nuevas.")
	pInvalidateRect.Call(mainHWND, 0, 0)
}

//go:build windows

package main

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// Closing the window during a download hides it next to the clock, so the
// download goes on. The icon only exists while the window is hidden.

const (
	wmAppShow = 0x8004
	wmAppTray = 0x8005

	// Reasons sent in the wParam of wmClose. Windows itself sends zero.
	closeForUpdate = 1
	closeForGame   = 2
)

var nativeWindowClass = "TelegramVaultNativeWindow"

type notifyIconData struct {
	Size             uint32
	HWnd             uintptr
	ID               uint32
	Flags            uint32
	CallbackMessage  uint32
	Icon             uintptr
	Tip              [128]uint16
	State, StateMask uint32
	Info             [256]uint16
	Timeout          uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GUID             [16]byte
	BalloonIcon      uintptr
}

var (
	pShellNotifyIcon     = syscall.NewLazyDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	pSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	pFindWindowW         = user32.NewProc("FindWindowW")
	trayHidden           atomic.Bool
	trayExplained        bool
	trayTip              string
	taskbarCreated       uint32
)

func copyUTF16(target []uint16, value string) {
	encoded, _ := syscall.UTF16FromString(strings.ReplaceAll(value, "\x00", ""))
	if len(encoded) > len(target) {
		encoded = encoded[:len(target)]
		encoded[len(encoded)-1] = 0
	}
	copy(target, encoded)
}

// sendTrayIcon adds (0), changes (1) or removes (2) the icon.
func sendTrayIcon(action uintptr, tip, title, message string) bool {
	hinst, _, _ := pGetModuleHandleW.Call(0)
	icon, _, _ := user32.NewProc("LoadIconW").Call(hinst, 1)
	if icon == 0 {
		icon, _, _ = user32.NewProc("LoadIconW").Call(0, 32512)
	}
	data := notifyIconData{HWnd: mainHWND, ID: 1, Flags: 1 | 2 | 4, CallbackMessage: wmAppTray, Icon: icon}
	data.Size = uint32(unsafe.Sizeof(data))
	copyUTF16(data.Tip[:], tip)
	if message != "" {
		data.Flags |= 0x10
		data.InfoFlags = 4 | 0x10 | 0x20 // Our own large icon, without sound.
		data.BalloonIcon = icon
		copyUTF16(data.InfoTitle[:], title)
		copyUTF16(data.Info[:], message)
	}
	ok, _, _ := pShellNotifyIcon.Call(action, uintptr(unsafe.Pointer(&data)))
	if ok == 0 && message != "" {
		return sendTrayIcon(action, tip, "", "") // The icon matters more than its message.
	}
	return ok != 0
}

// movingDownloads counts what would stop if the application ended.
func movingDownloads() int {
	ns.RLock()
	defer ns.RUnlock()
	count := 0
	for _, job := range ns.Jobs {
		if !downloadFinished(job) && job.Status != "paused" {
			count++
		}
	}
	return count
}

func trayTipText() string {
	jobs, active, speed := orderedDownloads()
	if active == 0 || jobs[0].Status == "paused" {
		return translateUI(connectelName)
	}
	value := fmt.Sprintf("%s · %d %%", downloadTitle(jobs[0]), int(downloadPercent(jobs[0])))
	if speed > 0 {
		value += fmt.Sprintf(" · %.1f MB/s", speed)
	}
	return value
}

func updateTrayTip() {
	if tip := trayTipText(); trayHidden.Load() && tip != trayTip {
		trayTip = tip
		sendTrayIcon(1, tip, "", "")
	}
}

func hideToTray(hwnd uintptr) {
	trayTip = trayTipText()
	title, message := "", ""
	if !trayExplained {
		title, message = "Connectel sigue abierto aquí", "Pulsa este icono para volver a la ventana."
		if movingDownloads() > 0 {
			title = "La descarga continúa"
		}
	}
	if !sendTrayIcon(0, trayTip, translateUI(title), translateUI(message)) {
		pShowWindow.Call(hwnd, 6) // Without an icon there would be no way back.
		return
	}
	trayExplained = true
	gameLaunchClosing.Store(false)
	closeCardMenu()
	trayHidden.Store(true)
	windowMinimized.Store(true)
	scrollAnimating = false
	stopWheelClock()
	pShowWindow.Call(hwnd, swHide)
}

func showFromTray(hwnd uintptr) {
	if trayHidden.Swap(false) {
		sendTrayIcon(2, "", "", "")
		pShowWindow.Call(hwnd, swShow)
	}
	if minimized, _, _ := user32.NewProc("IsIconic").Call(hwnd); minimized != 0 {
		pShowWindow.Call(hwnd, 9) // SW_RESTORE
	}
	if windowMinimized.Swap(false) {
		select {
		case statusWake <- struct{}{}:
		default:
		}
	}
	pSetForegroundWindow.Call(hwnd)
	layoutControls(hwnd)
	pInvalidateRect.Call(hwnd, 0, 0)
}

func openDownloadsPage() {
	detailGame, settingsVisible, guideVisible, identityVisible, telegramView = nil, false, false, false, ""
	scrollAnimating, notificationPanelOpen = false, false
	ns.Lock()
	ns.Filter, ns.CurrentGame, ns.ScrollY = "downloads", "", 0
	ns.Unlock()
	layoutControls(mainHWND)
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func handleTrayMessage(hwnd, event uintptr) {
	switch event & 0xffff {
	case 0x202: // Left button.
		showFromTray(hwnd)
	case 0x405: // The balloon was clicked.
		showFromTray(hwnd)
		openDownloadsPage()
	case 0x205:
		switch trackMenu([]string{"Abrir Connectel", "Ver descargas", "Salir"}, -1, nil) {
		case 0:
			showFromTray(hwnd)
		case 1:
			showFromTray(hwnd)
			openDownloadsPage()
		case 2:
			gameLaunchClosing.Store(true) // A pending update must not reopen it.
			pDestroyWindow.Call(hwnd)
		}
	}
}

// trackMenu shows a Windows menu under the anchor, or at the pointer, and
// returns the chosen position or -1.
func trackMenu(labels []string, checked int, anchor *rect) int {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return -1
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	for i, label := range labels {
		flags := uintptr(0)
		if i == checked {
			flags = 8
		}
		user32.NewProc("AppendMenuW").Call(menu, flags, uintptr(i+1), uintptr(unsafe.Pointer(utf16(translateUI(label)))))
	}
	var at point
	if anchor != nil {
		at = point{anchor.Left, anchor.Bottom}
		user32.NewProc("ClientToScreen").Call(mainHWND, uintptr(unsafe.Pointer(&at)))
	} else {
		user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&at)))
	}
	pSetForegroundWindow.Call(mainHWND) // Otherwise a click elsewhere leaves it open.
	chosen, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100, intptr32(at.X), intptr32(at.Y), 0, mainHWND, 0)
	return int(chosen) - 1
}

// closeAction decides what closing does: "hide", "ask" or "exit".
func closeAction(mode string, reason uintptr, moving int) string {
	switch {
	case reason == closeForUpdate:
		return "exit"
	case moving > 0 && (mode != "exit" || reason == closeForGame):
		return "hide" // Playing must not interrupt a download.
	case mode == "tray" && reason != closeForGame:
		return "hide"
	case moving > 0:
		return "ask"
	}
	return "exit"
}

func handleWindowClose(hwnd, reason uintptr) {
	switch closeAction(vaultPrefs.CloseMode, reason, movingDownloads()) {
	case "hide":
		if !trayHidden.Load() {
			hideToTray(hwnd)
		}
		return
	case "ask":
		if !askYesNo(hwnd, "Hay descargas en curso. Si cierras Connectel se detendrán y continuarán cuando vuelvas a abrirlo.\n\n¿Quieres cerrar?") {
			return
		}
	}
	pDestroyWindow.Call(hwnd)
}

func askYesNo(owner uintptr, message string) bool {
	answer, _, _ := pMessageBoxW.Call(owner, uintptr(unsafe.Pointer(utf16(translateUI(message)))), uintptr(unsafe.Pointer(utf16(connectelName))), 0x34)
	return answer == 6
}

// showRunningInstance brings back the window of the copy that is already open.
func showRunningInstance() bool {
	hwnd, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(utf16(nativeWindowClass))), 0)
	if hwnd == 0 {
		return false
	}
	user32.NewProc("AllowSetForegroundWindow").Call(^uintptr(0))
	var answer uintptr
	ok, _, _ := user32.NewProc("SendMessageTimeoutW").Call(hwnd, wmAppShow, 0, 0, 2, 4000, uintptr(unsafe.Pointer(&answer)))
	return ok != 0 && answer == 1 // Older versions answer zero.
}

var closeModes = []struct{ mode, button, label string }{
	{"", "Al cerrar: automático", "Seguir en la bandeja solo si hay descargas"},
	{"tray", "Al cerrar: a la bandeja", "Seguir siempre en la bandeja"},
	{"exit", "Al cerrar: salir", "Cerrar Connectel del todo"},
}

func closeModeIndex() int {
	for i, option := range closeModes {
		if option.mode == vaultPrefs.CloseMode {
			return i
		}
	}
	return 0
}

func chooseCloseMode(bounds rect) {
	labels := make([]string, len(closeModes))
	for i, option := range closeModes {
		labels[i] = option.label
	}
	chosen := trackMenu(labels, closeModeIndex(), &bounds)
	if chosen < 0 || chosen >= len(closeModes) {
		return
	}
	next := vaultPrefs
	next.CloseMode = closeModes[chosen].mode
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return
	}
	vaultPrefs = next
	pInvalidateRect.Call(mainHWND, 0, 0)
}

// postDownload queues a download. When the disk may be too small to extract
// it, the backend asks first and the user decides.
func postDownload(path string, body map[string]any, started string) {
	busy := movingDownloads() > 0
	for attempt := 0; attempt < 2; attempt++ {
		var out struct {
			OK      bool   `json:"ok"`
			Confirm string `json:"confirm"`
		}
		if err := apiPost(path, body, &out); err != nil {
			setActionResult(err, "")
			return
		}
		if out.Confirm == "" {
			if busy {
				started = "Añadido a la cola de descargas"
			}
			setActionResult(nil, started)
			return
		}
		if !askYesNo(mainHWND, out.Confirm+"\n\n¿Quieres descargarlo de todos modos?") {
			return
		}
		body["force"] = true
	}
	setActionResult(errors.New("No se pudo iniciar la descarga."), "")
}

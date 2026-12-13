package main

import "unsafe"

var (
	appGetStyle          = user32.NewProc("GetWindowLongW")
	appSetStyle          = user32.NewProc("SetWindowLongW")
	appGetPlacement      = user32.NewProc("GetWindowPlacement")
	appSetPlacement      = user32.NewProc("SetWindowPlacement")
	appMonitorFromWindow = user32.NewProc("MonitorFromWindow")
	appGetMonitorInfo    = user32.NewProc("GetMonitorInfoW")
)

type appWindowPlacement struct {
	Length, Flags, Show uint32
	Min, Max            point
	Normal              rect
}

var appFullscreen struct {
	active          bool
	style, extended uintptr
	placement       appWindowPlacement
}

func appMonitorBounds(hwnd uintptr) (rect, bool) {
	var info struct {
		Size          uint32
		Monitor, Work rect
		Flags         uint32
	}
	info.Size = uint32(unsafe.Sizeof(info))
	monitor, _, _ := appMonitorFromWindow.Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST
	ok, _, _ := appGetMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	return info.Monitor, ok != 0
}

func positionAppWindow(hwnd uintptr, bounds rect) bool {
	ok, _, _ := pSetWindowPos.Call(hwnd, 0, uintptr(bounds.Left), uintptr(bounds.Top),
		uintptr(bounds.Right-bounds.Left), uintptr(bounds.Bottom-bounds.Top),
		swpNoZOrder|0x0010|0x0020) // SWP_NOACTIVATE | SWP_FRAMECHANGED
	return ok != 0
}

// Only the UI thread calls this. Save the standard Windows placement so F11
// also restores a window that was maximized or moved to another monitor.
func setAppFullscreen(hwnd uintptr, enable bool) {
	if enable == appFullscreen.active {
		return
	}
	const styleIndex = ^uintptr(15) // GWL_STYLE
	const exIndex = ^uintptr(19)    // GWL_EXSTYLE
	if enable {
		bounds, ok := appMonitorBounds(hwnd)
		if !ok {
			return
		}
		p := &appFullscreen.placement
		p.Length = uint32(unsafe.Sizeof(*p))
		saved, _, _ := appGetPlacement.Call(hwnd, uintptr(unsafe.Pointer(p)))
		if saved == 0 {
			return
		}
		appFullscreen.style, _, _ = appGetStyle.Call(hwnd, styleIndex)
		appFullscreen.extended, _, _ = appGetStyle.Call(hwnd, exIndex)
		appFullscreen.active = true
		appSetStyle.Call(hwnd, styleIndex, (appFullscreen.style&^(wsOverlappedWindow|0x01000000))|0x80000000) // WS_POPUP
		appSetStyle.Call(hwnd, exIndex, appFullscreen.extended&^0x00000001)                                   // WS_EX_DLGMODALFRAME
		if positionAppWindow(hwnd, bounds) {
			return
		}
	}
	appFullscreen.active = false
	current, _, _ := appGetStyle.Call(hwnd, styleIndex)
	appSetStyle.Call(hwnd, styleIndex, (appFullscreen.style&^wsVisible)|(current&wsVisible))
	appSetStyle.Call(hwnd, exIndex, appFullscreen.extended)
	p := &appFullscreen.placement
	if p.Show == swHide {
		p.Show = 1 // SW_SHOWNORMAL when restoring the initially hidden window.
	}
	appSetPlacement.Call(hwnd, uintptr(unsafe.Pointer(p)))
	pSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, 0x0037) // Refresh frame, keep bounds, order and activation.
}

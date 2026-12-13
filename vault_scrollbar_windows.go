//go:build windows

package main

var vaultScrollPage int
var vaultScrollRail, vaultScrollThumb rect
var vaultScrollDragging bool
var vaultScrollGrab int
var downloadNoticeSurface rect

func drawVaultScrollbar(hdc uintptr, w, h int) {
	vaultScrollRail, vaultScrollThumb = rect{}, rect{}
	if vaultScrollPage <= 0 || h < 150 {
		return
	}
	ns.RLock()
	maximum, position := ns.MaxScroll, ns.ScrollY
	ns.RUnlock()
	if maximum <= 0 {
		return
	}
	const top = 80
	height := h - top - 18
	length := min(height, max(36, height*vaultScrollPage/(maximum+vaultScrollPage)))
	y := top + (height-length)*position/maximum
	vaultScrollRail = rect{int32(w - 18), top, int32(w), int32(h - 18)}
	vaultScrollThumb = rect{int32(w - 10), int32(y), int32(w - 5), int32(y + length)}
	color := cLine
	if vaultScrollDragging || inRect(int(glassMouse.X), int(glassMouse.Y), vaultScrollRail) {
		color = cMuted
	}
	roundFill(hdc, vaultScrollThumb, color, 5)
}

func moveVaultScroll(hwnd uintptr, y int) {
	span := int(vaultScrollRail.Bottom - vaultScrollRail.Top - vaultScrollThumb.Bottom + vaultScrollThumb.Top)
	if span <= 0 {
		return
	}
	scrollAnimating = false
	ns.Lock()
	ns.ScrollY = max(0, min(ns.MaxScroll, (y-int(vaultScrollRail.Top)-vaultScrollGrab)*ns.MaxScroll/span))
	ns.Unlock()
	pInvalidateRect.Call(hwnd, 0, 0)
}

func beginVaultScroll(hwnd uintptr, x, y int) bool {
	if !inRect(x, y, vaultScrollRail) {
		return false
	}
	vaultScrollGrab = y - int(vaultScrollThumb.Top)
	if y < int(vaultScrollThumb.Top) || y >= int(vaultScrollThumb.Bottom) {
		vaultScrollGrab = int(vaultScrollThumb.Bottom-vaultScrollThumb.Top) / 2
	}
	vaultScrollDragging = true
	user32.NewProc("SetCapture").Call(hwnd)
	moveVaultScroll(hwnd, y)
	return true
}

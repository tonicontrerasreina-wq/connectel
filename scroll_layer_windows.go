//go:build windows

package main

// drawScrollableLayer separates the scrolling content pass from fixed UI and
// its overlays while preserving the existing GDI renderer and hit coordinates.
func drawScrollableLayer(hdc uintptr, viewport rect, paint func()) {
	saved, _, _ := pSaveDC.Call(hdc)
	pIntersectClipRect.Call(hdc, uintptr(viewport.Left), uintptr(viewport.Top), uintptr(viewport.Right), uintptr(viewport.Bottom))
	paint()
	pRestoreDC.Call(hdc, saved)
}

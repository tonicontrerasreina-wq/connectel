//go:build windows

package main

import (
	"fmt"
	"runtime"
	"testing"
)

func TestPlatformIconIsRasterizedAtDisplaySize(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	canvas := makeGlassSurface(28, 28, nil)
	if canvas == nil {
		t.Fatal("GDI surface unavailable")
	}
	defer canvas.close()
	key := fmt.Sprintf("steam-%d-%d-%t", 28, 28, vaultPrefs.Light)
	delete(platformIconSurfaces, key)
	drawProviderIcon(canvas.dc, rect{0, 0, 28, 28}, "steam")
	icon := platformIconSurfaces[key]
	if icon == nil || icon.width != 28 || icon.height != 28 {
		t.Fatalf("platform icon was not rasterized at 28x28: %+v", icon)
	}
	delete(platformIconSurfaces, key)
	icon.close()
}

func TestMinecraftIconUsesOpticalInset(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	canvas := makeGlassSurface(28, 28, nil)
	if canvas == nil {
		t.Fatal("GDI surface unavailable")
	}
	defer canvas.close()
	key := fmt.Sprintf("minecraft-%d-%d-%t", 24, 24, vaultPrefs.Light)
	delete(platformIconSurfaces, key)
	drawProviderIcon(canvas.dc, rect{0, 0, 28, 28}, "minecraft")
	icon := platformIconSurfaces[key]
	if icon == nil || icon.width != 24 || icon.height != 24 {
		t.Fatalf("Minecraft icon did not receive its optical inset: %+v", icon)
	}
	delete(platformIconSurfaces, key)
	icon.close()
}

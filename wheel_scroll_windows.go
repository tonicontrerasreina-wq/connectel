//go:build windows

package main

import (
	"math"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var pSystemParametersInfo = user32.NewProc("SystemParametersInfoW")
var pGetDeviceCaps = gdi32.NewProc("GetDeviceCaps")
var wheelFineRemainder float64
var scrollClockGeneration atomic.Uint64
var scrollFrameQueued atomic.Bool
var pDwmFlush = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmFlush")
var multimediaTimer = syscall.NewLazyDLL("winmm.dll")

// The animation clock runs outside the UI thread and coalesces frame requests:
// a slow paint cannot build up a queue of stale frames.
func startWheelClock(hwnd uintptr) {
	generation := scrollClockGeneration.Add(1)
	interval := time.Second / time.Duration(wheelRefreshHz(hwnd))
	go func() {
		multimediaTimer.NewProc("timeBeginPeriod").Call(1)
		defer multimediaTimer.NewProc("timeEndPeriod").Call(1)
		for {
			waitForScreen(interval)
			if scrollClockGeneration.Load() != generation {
				return
			}
			if scrollFrameQueued.CompareAndSwap(false, true) {
				ok, _, _ := pPostMessageW.Call(hwnd, wmTimer, 3, 0)
				if ok == 0 {
					scrollFrameQueued.Store(false)
					return
				}
			}
		}
	}()
}
// waitForScreen returns when Windows has just shown a frame, so each step of
// the scroll lands on one refresh of the screen: none repeated, none skipped.
func waitForScreen(interval time.Duration) {
	started := time.Now()
	failed, _, _ := pDwmFlush.Call()
	if waited := time.Since(started); failed != 0 || waited < interval/8 {
		time.Sleep(interval - min64(waited, interval))
	}
}

func min64(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func stopWheelClock() { scrollClockGeneration.Add(1) }

func fineWheelStep(step float64) int {
	wheelFineRemainder += step
	whole := int(math.Trunc(wheelFineRemainder))
	wheelFineRemainder -= float64(whole)
	return whole
}

// Read by the UI thread. WM_SETTINGCHANGE invalidates the snapshot when
// Windows changes wheel distance or the client's animation preference.
var wheelSystemSettings struct {
	valid      bool
	lines      uint32
	animations int32
}

func wheelPreferences(page int) (float64, bool) {
	if !wheelSystemSettings.valid {
		lines, animations := uint32(3), int32(1)
		if ok, _, _ := pSystemParametersInfo.Call(0x0068, 0, uintptr(unsafe.Pointer(&lines)), 0); ok == 0 {
			lines = 3
		}
		if ok, _, _ := pSystemParametersInfo.Call(0x1042, 0, uintptr(unsafe.Pointer(&animations)), 0); ok == 0 {
			animations = 1
		}
		wheelSystemSettings.lines, wheelSystemSettings.animations, wheelSystemSettings.valid = lines, animations, true
	}
	lines, animations := wheelSystemSettings.lines, wheelSystemSettings.animations
	if lines == ^uint32(0) {
		return float64(max(1, page)), animations != 0
	}
	return float64(lines) * 32, animations != 0
}

// WM_TIMER is the native event-loop equivalent here. Use the display's
// current reported refresh rate and real elapsed time for each spring step.
func wheelRefreshHz(hwnd uintptr) uintptr {
	hdc, _, _ := user32.NewProc("GetDC").Call(hwnd)
	hz := uintptr(60)
	if hdc != 0 {
		value, _, _ := pGetDeviceCaps.Call(hdc, 116)
		user32.NewProc("ReleaseDC").Call(hwnd, hdc)
		if value >= 30 && value <= 360 {
			hz = value
		}
	}
	return hz
}
func wheelFrameInterval(hwnd uintptr) uintptr {
	return uintptr(max(1, min(33, int(math.Round(1000/float64(wheelRefreshHz(hwnd)))))))
}

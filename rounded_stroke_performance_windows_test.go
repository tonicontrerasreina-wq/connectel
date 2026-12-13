//go:build windows

package main

import (
	"bytes"
	"testing"
	"unsafe"
)

func TestRoundedStrokeEdgeBandsMatchFullComposite(t *testing.T) {
	cases := []struct{ w, h, width, diameter int }{{320, 248, 1, 24}, {80, 36, 2, 18}, {12, 12, 1, 24}, {150, 80, 3, 0}}
	for _, tc := range cases {
		a := makeGlassSurface(tc.w, tc.h, make([]byte, tc.w*tc.h*4))
		b := makeGlassSurface(tc.w, tc.h, make([]byte, tc.w*tc.h*4))
		if a == nil || b == nil {
			t.Fatal("GDI surface unavailable")
		}
		r := rect{0, 0, int32(tc.w), int32(tc.h)}
		fill(a.dc, r, rgb(40, 50, 60))
		fill(b.dc, r, rgb(40, 50, 60))
		drawSmoothRoundedStroke(a.dc, r, rgb(150, 160, 180), tc.width, int32(tc.diameter))
		key := [5]int{tc.w, tc.h, int(rgb(150, 160, 180)), tc.width, tc.diameter}
		blendRoundedSurface(b.dc, r, smoothStrokes[key])
		pGdiFlush.Call()
		ap := unsafe.Slice((*byte)(unsafe.Pointer(a.bits)), tc.w*tc.h*4)
		bp := unsafe.Slice((*byte)(unsafe.Pointer(b.bits)), tc.w*tc.h*4)
		if !bytes.Equal(ap, bp) {
			t.Errorf("edge bands differ from full composite: %+v", tc)
		}
		a.close()
		b.close()
	}
}

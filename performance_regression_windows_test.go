//go:build windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestCardPixelsAgainstReference(t *testing.T) {
	for _, wh := range [][2]int{{9, 19}, {41, 25}, {272, 288}} {
		w, h := wh[0], wh[1]
		buf := make([]byte, w*h*4)
		for i := range buf {
			buf[i] = byte(i * 17)
		}
		card := makeGlassSurface(w, h, buf)
		dest := makeGlassSurface(w, h, buf)
		ref := makeGlassSurface(w, h, buf)
		if card == nil || dest == nil || ref == nil {
			t.Fatal("no GDI surface")
		}
		maskRoundedSurface(card, 24)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				a := int(roundedCoverage(x, y, w, h, 24))
				i := (y*w + x) * 4
				for c := 0; c < 3; c++ {
					buf[i+c] = byte((int(buf[i+c])*a + 127) / 255)
				}
				buf[i+3] = byte(a)
			}
		}
		pixels := func(s *glassSurface) []byte { return unsafe.Slice((*byte)(unsafe.Pointer(s.bits)), w*h*4) }
		if !bytes.Equal(buf, pixels(card)) {
			t.Fatalf("mask differs at size %dx%d", w, h)
		}
		r := rect{0, 0, int32(w), int32(h)}
		blendRoundedSurface(ref.dc, r, card)
		blendOpaqueCard(dest.dc, r, card)
		pGdiFlush.Call()
		if !bytes.Equal(pixels(dest), pixels(ref)) {
			t.Fatalf("composition differs at size %dx%d", w, h)
		}
		card.close()
		dest.close()
		ref.close()
	}
}

func TestArtworkPruningOwnsOnlyHashedBlobs(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, strings.Repeat("a", 64)+".img")
	recent := filepath.Join(dir, strings.Repeat("b", 64)+".img")
	user := filepath.Join(dir, "custom.img")
	meta := filepath.Join(dir, strings.Repeat("c", 64)+".json")
	for _, path := range []string{old, recent, user, meta} {
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	stamp := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	pruneArtwork(dir, 4)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old cache entry retained")
	}
	for _, p := range []string{recent, user, meta} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
}

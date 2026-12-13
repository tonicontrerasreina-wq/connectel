//go:build windows

package main

import "testing"

func TestTrimArtworkBlackBars(t *testing.T) {
	bmp := &gameBitmap{width: 100, height: 40, pixels: make([]byte, 100*40*4)}
	for y := 0; y < 40; y++ {
		for x := 8; x < 92; x++ {
			i := (y*100 + x) * 4
			bmp.pixels[i], bmp.pixels[i+1], bmp.pixels[i+2] = 80, 100, 160
		}
	}
	if got := trimArtworkBlackBars(bmp); got.width != 84 || got.height != 40 {
		t.Fatalf("got %dx%d", got.width, got.height)
	}
	black := &gameBitmap{width: 100, height: 40, pixels: make([]byte, 100*40*4)}
	if got := trimArtworkBlackBars(black); got.width != 100 {
		t.Fatalf("cropped a dark image: %d", got.width)
	}
}

func TestTrimArtworkWhitePaddingOnAllEdges(t *testing.T) {
	bmp := &gameBitmap{width: 100, height: 50, pixels: make([]byte, 100*50*4)}
	for i := 0; i < len(bmp.pixels); i += 4 {
		bmp.pixels[i], bmp.pixels[i+1], bmp.pixels[i+2] = 255, 255, 255
	}
	for y := 5; y < 45; y++ {
		for x := 8; x < 92; x++ {
			i := (y*100 + x) * 4
			bmp.pixels[i], bmp.pixels[i+1], bmp.pixels[i+2] = 30, 80, 160
		}
	}
	got := trimArtworkBlackBars(bmp)
	if got.width != 84 || got.height != 40 {
		t.Fatalf("got %dx%d; want 84x40", got.width, got.height)
	}
}

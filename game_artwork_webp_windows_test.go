//go:build windows

package main

import (
	"os"
	"testing"
)

func TestWebPCoverDecodes(t *testing.T) {
	raw, err := os.ReadFile("testdata/webp-cover.webp")
	if err != nil {
		t.Fatal(err)
	}
	cover := decodeArtwork(raw)
	if cover == nil || cover.width < 1 || cover.height < 1 || len(cover.pixels) != cover.width*cover.height*4 {
		t.Fatalf("WebP game cover was not decoded: %+v", cover)
	}
}

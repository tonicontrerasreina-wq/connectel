//go:build windows

package main

import "testing"

func TestCoverVisibleFraction(t *testing.T) {
	cases := []struct {
		name             string
		imageW, imageH   int
		frameW, frameH   int
		minimum, maximum float64
	}{
		{"wide store cover", 460, 215, 280, 138, 0.9, 1},
		{"landscape key art", 1600, 900, 280, 138, 0.85, 0.9},
		{"portrait poster", 600, 900, 280, 138, 0.3, 0.35},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := coverVisibleFraction(tc.imageW, tc.imageH, tc.frameW, tc.frameH)
			if got < tc.minimum || got > tc.maximum {
				t.Fatalf("visible fraction = %v; want [%v, %v]", got, tc.minimum, tc.maximum)
			}
		})
	}
}

func TestOnlySteamHeadersAreHistoricalCoverCandidates(t *testing.T) {
	if !isStoreCover("https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/123/header.jpg?t=1") {
		t.Fatal("official Steam store header rejected")
	}
	for _, target := range []string{
		"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/123/ss_gameplay.jpg",
		"https://example.com/steam/apps/123/header.jpg",
	} {
		if isStoreCover(target) {
			t.Fatalf("non-store cover accepted: %s", target)
		}
	}
}

func TestCoverFittingKeepsNearAspectImagesComplete(t *testing.T) {
	if !shouldStretchCover(460, 215, 280, 138) || !shouldStretchCover(1600, 900, 280, 138) {
		t.Fatal("horizontal covers should fit the entire frame without clipping edge text")
	}
	if shouldStretchCover(375, 500, 280, 138) {
		t.Fatal("portrait artwork must not be stretched into a landscape card")
	}
}

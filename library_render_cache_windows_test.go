//go:build windows

package main

import (
	"runtime"
	"testing"
	"time"
)

func TestGroupedCardUsesArtworkFromAnotherPlatform(t *testing.T) {
	base := gameFolder{Name: "Shared Example", Source: "ea", SourceID: "one"}
	variant := gameFolder{Name: "Shared Example", Source: "epic", SourceID: "two"}
	const cover = "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/123/header.jpg"
	key := metadataKey(variant)
	catalogState.Lock()
	old, hadOld := catalogState.data[key]
	catalogState.data[key] = gameMetadata{Title: variant.Name, Cover: cover, SourceURL: "https://store.example.com/shared", Fetched: time.Now()}
	catalogState.Unlock()
	artwork.Lock()
	oldBitmap, hadBitmap := artwork.images[cover]
	artwork.images[cover] = &gameBitmap{width: 640, height: 300, pixels: make([]byte, 640*300*4)}
	artwork.Unlock()
	t.Cleanup(func() {
		catalogState.Lock()
		if hadOld {
			catalogState.data[key] = old
		} else {
			delete(catalogState.data, key)
		}
		catalogState.Unlock()
		artwork.Lock()
		if hadBitmap {
			artwork.images[cover] = oldBitmap
		} else {
			delete(artwork.images, cover)
		}
		artwork.Unlock()
	})
	group := groupedFolder{gameFolder: base, Variants: []gameFolder{base, variant}}
	if got := groupedCardCover(group, 300, 138); got != cover {
		t.Fatalf("multi-platform card did not use the available cover: %q", got)
	}
}

func BenchmarkGameCardRendering(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer disposeGlass()
	const target = "https://shared.akamai.steamstatic.com/test.jpg"
	game := groupedFolder{gameFolder: gameFolder{Name: "Example", Source: "steam", SourceID: "123"}}
	game.Variants = []gameFolder{game.gameFolder}
	catalogState.data[metadataKey(game.gameFolder)] = gameMetadata{Cover: target, Description: "Example", Fetched: time.Now()}
	bitmap := &gameBitmap{pixels: make([]byte, 960*450*4), width: 960, height: 450}
	bitmap.frosted = makeFrostedBitmap(bitmap)
	artwork.images[target] = bitmap
	defer delete(catalogState.data, metadataKey(game.gameFolder))
	defer delete(artwork.images, target)
	surface := makeGlassSurface(350, 320, make([]byte, 350*320*4))
	if surface == nil {
		b.Fatal("GDI surface unavailable")
	}
	defer surface.close()
	b.Run("Redraw", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			drawGameFolderCard(surface.dc, rect{10, 10, 330, 258}, game)
		}
	})
	b.Run("Cached", func(b *testing.B) {
		drawCachedGameCard(surface.dc, rect{10, 10, 330, 258}, game)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			drawCachedGameCard(surface.dc, rect{10, 10, 330, 258}, game)
		}
	})
}

func BenchmarkDetailArtwork(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer disposeGlass()
	const target = "https://shared.akamai.steamstatic.com/benchmark-detail.jpg"
	artwork.images[target] = &gameBitmap{pixels: make([]byte, 960*450*4), width: 960, height: 450}
	defer delete(artwork.images, target)
	surface := makeGlassSurface(1600, 420, make([]byte, 1600*420*4))
	if surface == nil {
		b.Fatal("surface unavailable")
	}
	defer surface.close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		drawRoundedArtwork(surface.dc, rect{0, 0, 1600, 420}, target, true, 24)
	}
}

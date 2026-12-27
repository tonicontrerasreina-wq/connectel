//go:build windows

package main

import "testing"

func TestRestoredCoversSurviveWrongMetadataAndWorkOffline(t *testing.T) {
	for _, item := range []struct{ name, url string }{
		{"HITMAN 3", restoredHitmanURL},
		{"Egging On", restoredEggingURL},
		{"Photomaly", restoredPhotomalyURL},
		{"UEBS 2", restoredUebsURL},
		{"UEBS II", restoredUebsURL},
		{"Ultimate Epic Battle Simulator 2", restoredUebsURL},
	} {
		t.Run(item.name, func(t *testing.T) {
			g := gameFolder{Name: item.name, Source: "telegram"}
			key := metadataKey(g)
			catalogState.Lock()
			old, existed := catalogState.data[key]
			catalogState.data[key] = gameMetadata{Cover: "https://example.com/wrong.jpg", Screenshots: []string{"https://example.com/gameplay.jpg"}}
			catalogState.Unlock()
			t.Cleanup(func() {
				catalogState.Lock()
				defer catalogState.Unlock()
				if existed {
					catalogState.data[key] = old
				} else {
					delete(catalogState.data, key)
				}
			})
			if gameCover(g) != item.url || cardGameCover(g, 900, 120) != item.url {
				t.Fatal("metadata or card dimensions replaced the restored cover")
			}
			bmp := decodeArtwork(bundledCoverBytes(item.url))
			w, h := 460, 215
			if item.name == "HITMAN 3" {
				w, h = 1600, 900
			}
			if bmp == nil || bmp.width != w || bmp.height != h {
				t.Fatal("original cover cannot be decoded offline at its original size")
			}
		})
	}
}

func TestRestoredCoversDoNotOverrideOtherGames(t *testing.T) {
	for _, name := range []string{"HITMAN 2", "HITMAN World of Assassination", "Photomaly 2", "Egging On Demo", "Portal 2", "UEBS", "Ultimate Epic Battle Simulator"} {
		if restoredCoverURL(name) != "" {
			t.Fatalf("unrelated title overridden: %s", name)
		}
	}
	if restoredCoverURL("Egging On [FitGirl Repack]") != restoredEggingURL {
		t.Fatal("release tag prevents restoring the same game")
	}
}

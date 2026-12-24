//go:build windows

package main

import "testing"

func TestShelfAssets(t *testing.T) {
	art := parseShelfAssets([]byte(`{"response":{"store_items":[{"appid":1,"assets":{"asset_url_format":"steam/apps/1/${FILENAME}?t=9","main_capsule":"a/capsule_616x353.jpg","library_capsule":"b/library_capsule.jpg","community_icon":"x"}}]}}`))
	const base = "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/1/"
	if art.Portrait != base+"b/library_capsule.jpg?t=9" || art.Wide != base+"a/capsule_616x353.jpg?t=9" {
		t.Fatalf("%+v", art)
	}
	if got := parseShelfAssets([]byte(`{}`)); got.Portrait != "" || got.Wide != "" {
		t.Fatal(got)
	}
}

func TestShelfLayoutFillsTheRow(t *testing.T) {
	for _, available := range []int{780, 1022, 1660, 2302} {
		count, open, spine := shelfLayout(available, 60)
		if used := open + (count-1)*(spine+shelfGap); used > available || available-used > 40 {
			t.Fatalf("%d: %d books, open %d, spine %d use %d", available, count, open, spine, used)
		}
	}
}

func TestArtworkFocusFindsDetail(t *testing.T) {
	bmp := &gameBitmap{version: 987654, width: 100, height: 20, pixels: make([]byte, 100*20*4)}
	for y := 0; y < 20; y++ {
		for x := 60; x < 80; x += 4 {
			bmp.pixels[(y*100+x)*4+1] = 255
		}
	}
	if x := artworkFocus(bmp, 24); x < 54 || x > 62 {
		t.Fatal(x)
	}
}

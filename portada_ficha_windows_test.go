//go:build windows

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func testLogo(t *testing.T, ink color.NRGBA, area image.Rectangle) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 200, 100))
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			if area == img.Rect || x/10%2 == 0 { // Letters leave gaps.
				img.SetNRGBA(x, y, ink)
			}
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestLogoIsTrimmedAndVisibleInBothThemes(t *testing.T) {
	white := decodeLogo(testLogo(t, color.NRGBA{255, 255, 255, 255}, image.Rect(20, 30, 171, 60)))
	if white == nil || white.width > 151 || white.height != 30 {
		t.Fatalf("unexpected logo: %+v", white)
	}
	for _, light := range []bool{false, true} {
		if shade, ok := logoShade(white, light); shade || !ok {
			t.Fatal("a white logo needs a black shade in both themes")
		}
	}
	black := decodeLogo(testLogo(t, color.NRGBA{0, 0, 0, 255}, image.Rect(20, 30, 171, 60)))
	for _, light := range []bool{false, true} {
		if shade, ok := logoShade(black, light); !shade || !ok {
			t.Fatal("a black logo needs a white shade in both themes")
		}
	}
	red := decodeLogo(testLogo(t, color.NRGBA{230, 90, 60, 255}, image.Rect(20, 30, 171, 60)))
	for _, light := range []bool{false, true} {
		if shade, ok := logoShade(red, light); shade != light || !ok {
			t.Fatal("a logo that reads well follows the theme")
		}
	}
	if decodeLogo(testLogo(t, color.NRGBA{200, 40, 40, 255}, image.Rect(0, 0, 200, 100))) != nil || decodeLogo([]byte("no")) != nil {
		t.Fatal("a picture with a background is not a logo")
	}
	for _, size := range [][2]int{{640, 100}, {360, 360}, {60, 20}, {100, 900}} {
		if w, h := logoSize(size[0], size[1], 460, 165); w > 460 || h > 165 || w < 1 || h < 1 {
			t.Fatalf("%v: %dx%d", size, w, h)
		}
	}
}

func TestBannerShowsTheWholeArtwork(t *testing.T) {
	// Enlarged and reduced: both ends are visible, and it melts downwards.
	for _, width := range []int{320, 2400} {
		bmp := &gameBitmap{version: artworkVersion.Add(1), width: width, height: width * 620 / 1920}
		bmp.pixels = bytes.Repeat([]byte{200, 120, 40, 255}, bmp.width*bmp.height)
		for y := 0; y < bmp.height; y++ {
			for x := 0; x < width/6; x++ {
				copy(bmp.pixels[(y*width+x)*4:], []byte{10, 220, 10})
				copy(bmp.pixels[(y*width+width-1-x)*4:], []byte{10, 10, 220})
			}
		}
		const w = 960
		h := bannerHeight(bmp, w, 1000)
		if h < 305 || h > 312 || bannerHeight(bmp, w, 200) != 200 {
			t.Fatal(h)
		}
		target := makeGlassSurface(w, h, nil)
		if target == nil {
			t.Fatal("could not create graphics surface")
		}
		drawDetailBanner(target.dc, bmp, 0, w, h, 0)
		pGdiFlush.Call()
		pixels := unsafe.Slice((*byte)(unsafe.Pointer(target.bits)), w*h*4)
		for x, want := range map[int][]byte{120: {10, 220, 10}, 480: {200, 120, 40}, 950: {10, 10, 220}} {
			if got := pixels[(20*w+x)*4:][:3]; !bytes.Equal(got, want) {
				t.Errorf("width %d, x %d: got %v want %v", width, x, got, want)
			}
		}
		// The new surface is empty, so what vanishes is black here.
		for name, at := range map[string]int{"end": (h-1)*w + 480, "side": 20 * w} {
			if got := pixels[at*4:][:3]; !bytes.Equal(got, []byte{0, 0, 0}) {
				t.Errorf("width %d: the %s does not melt: %v", width, name, got)
			}
		}
		target.close()
	}
	disposeDetailArt()
}

func TestGalleryLeavesOutSmallThumbnails(t *testing.T) {
	small, big, other := "https://a.net/1.jpg.240p.jpg", "https://a.net/2.1920x1080.jpg", "https://a.net/3.1920x1080.jpg"
	if got := detailGalleryPictures(gameFolder{}, gameMetadata{Screenshots: []string{small, big, other}}); len(got) != 2 || got[0] != big {
		t.Fatalf("thumbnails must not lead the gallery: %v", got)
	}
	if got := detailGalleryPictures(gameFolder{}, gameMetadata{Screenshots: []string{small}}); len(got) != 1 {
		t.Fatal("a thumbnail is better than nothing")
	}
}

func TestShortDescriptionEndsWell(t *testing.T) {
	sentence := strings.Repeat("a", 60) + ". " + strings.Repeat("palabra ", 30)
	if got := shortDescription(sentence, 100); got != strings.Repeat("a", 60)+"." {
		t.Fatal(got)
	}
	if got := shortDescription(strings.Repeat("palabra, ", 40), 100); !strings.HasSuffix(got, "palabra…") {
		t.Fatal(got)
	}
	if got := shortDescription("Corta.", 100); got != "Corta." {
		t.Fatal(got)
	}
}

func TestLastPlayedLabel(t *testing.T) {
	now := time.Date(2026, 3, 10, 0, 30, 0, 0, time.Local)
	for want, played := range map[string]time.Time{
		"Hoy": now.Add(-10 * time.Minute), "Ayer": now.Add(-time.Hour), "Esta semana": now.AddDate(0, 0, -5), "01/02/2026": time.Date(2026, 2, 1, 9, 0, 0, 0, time.Local),
	} {
		if got := lastPlayedLabel(played, now); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}

func TestSpanishDescriptionsAreKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.json")
	if len(loadSpanishDescriptions(path)) != 0 {
		t.Fatal("nothing saved yet")
	}
	if err := os.WriteFile(path, []byte(`{"the game":"el juego"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if loadSpanishDescriptions(path)["the game"] != "el juego" {
		t.Fatal("saved translation lost")
	}
	if err := os.WriteFile(path, []byte(`null`), 0600); err != nil {
		t.Fatal(err)
	}
	if loadSpanishDescriptions(path) == nil {
		t.Fatal("a damaged file must give an empty map")
	}
}

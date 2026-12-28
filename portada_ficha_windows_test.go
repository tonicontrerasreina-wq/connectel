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
	if logoForTheme(white, false) != white || logoForTheme(white, true).pixels[0] > 50 {
		t.Fatal("a white logo turns black over a light page only")
	}
	black := decodeLogo(testLogo(t, color.NRGBA{0, 0, 0, 255}, image.Rect(20, 30, 171, 60)))
	at := func(logo *gameBitmap) color.NRGBA {
		p := logo.pixels // The first pixel is part of a trimmed logo.
		return color.NRGBA{p[0], p[1], p[2], p[3]}
	}
	if logoForTheme(black, true) != black || at(logoForTheme(black, false)).R < 200 {
		t.Fatal("a black logo turns white over a dark page only")
	}
	red := decodeLogo(testLogo(t, color.NRGBA{230, 90, 60, 255}, image.Rect(20, 30, 171, 60)))
	for _, light := range []bool{false, true} {
		if logoForTheme(red, light) != red {
			t.Fatal("a logo that reads well keeps its colours")
		}
	}
	navy := decodeLogo(testLogo(t, color.NRGBA{10, 10, 70, 255}, image.Rect(20, 30, 171, 60)))
	if c := at(logoForTheme(navy, false)); c.R < 100 || c.B <= c.R {
		t.Fatalf("a dark blue logo gets lighter and stays blue: %v", c)
	}
	// Two words: the black one changes over a dark page, the red one does not.
	mixed := &gameBitmap{width: 40, height: 10, pixels: make([]byte, 40*10*4)}
	for y := range 10 {
		for x := range 18 {
			copy(mixed.pixels[(y*40+x)*4:], []byte{0, 0, 0, 255})
			copy(mixed.pixels[(y*40+x+22)*4:], []byte{230, 40, 40, 255})
		}
	}
	if got := logoForTheme(mixed, false).pixels; got[0] < 200 || got[22*4] != 230 || got[22*4+1] != 40 {
		t.Fatal(got[:4], got[22*4:22*4+4])
	}
	// White letters with a black outline: inverted, the outline would be a halo.
	outlined := &gameBitmap{width: 60, height: 40, pixels: make([]byte, 60*40*4)}
	for y := range 30 {
		for x := range 60 {
			value := byte(255)
			if x < 3 || x >= 57 || y < 3 || y >= 27 {
				value = 0
			}
			copy(outlined.pixels[(y*60+x)*4:], []byte{value, value, value, 255})
			if y < 6 { // A grey line below, without an outline.
				copy(outlined.pixels[((y+34)*60+x)*4:], []byte{190, 190, 190, 255})
			}
		}
	}
	if got := logoForTheme(outlined, true).pixels; got[0] != 0 || got[(15*60+30)*4] != 255 || got[(36*60+30)*4] > 90 {
		t.Fatal("only the grey line has to change", got[0], got[(15*60+30)*4], got[(36*60+30)*4])
	}
	// The same with a thin white line around the black outline.
	double := &gameBitmap{width: 60, height: 40, pixels: make([]byte, 60*40*4)}
	for y := range 40 {
		for x := range 60 {
			value := byte(255)
			if edge := min(min(x, 59-x), min(y, 39-y)); edge >= 1 && edge < 6 {
				value = 0
			}
			copy(double.pixels[(y*60+x)*4:], []byte{value, value, value, 255})
		}
	}
	if logoForTheme(double, true) != double {
		t.Fatal("a logo with both tones is already readable")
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
		drawDetailBanner(target.dc, bmp, 0, 0, w, h)
		pGdiFlush.Call()
		pixels := unsafe.Slice((*byte)(unsafe.Pointer(target.bits)), w*h*4)
		for x, want := range map[int][]byte{120: {10, 220, 10}, 480: {200, 120, 40}, 950: {10, 10, 220}} {
			if got := pixels[(20*w+x)*4:][:3]; !bytes.Equal(got, want) {
				t.Errorf("width %d, x %d: got %v want %v", width, x, got, want)
			}
		}
		// The new surface is empty, so what vanishes is black here.
		for name, at := range map[string]int{"end": (h-1)*w + 480, "corner": 0} {
			if got := pixels[at*4:][:3]; !bytes.Equal(got, []byte{0, 0, 0}) {
				t.Errorf("width %d: the %s is not transparent: %v", width, name, got)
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

func TestNeonGlowIsRemovedFromLogos(t *testing.T) {
	picture := func(around color.NRGBA) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, 200, 100))
		for y := range 100 {
			for x := range 200 {
				img.SetNRGBA(x, y, around)
				if x >= 60 && x < 140 && y >= 30 && y < 70 {
					img.SetNRGBA(x, y, color.NRGBA{255, 241, 186, 255})
				}
			}
		}
		return img
	}
	neon := picture(color.NRGBA{255, 218, 73, 40})
	removeLogoGlow(neon.Pix)
	if neon.NRGBAAt(5, 5).A != 0 || neon.NRGBAAt(100, 50).A != 255 {
		t.Fatal("the glow goes and the letters stay")
	}
	shadow := picture(color.NRGBA{0, 0, 0, 40})
	removeLogoGlow(shadow.Pix)
	if shadow.NRGBAAt(5, 5).A != 40 {
		t.Fatal("a dark shadow is not a glow")
	}
}

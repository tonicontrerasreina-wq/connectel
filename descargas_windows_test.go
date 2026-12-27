//go:build windows

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"
)

func withDownloads(t *testing.T, folders []gameFolder, jobs map[string]downloadJob) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	ns.Lock()
	oldFolders, oldJobs, oldFilter, oldGame, oldScroll, oldMax := ns.Folders, ns.Jobs, ns.Filter, ns.CurrentGame, ns.ScrollY, ns.MaxScroll
	ns.Folders, ns.Jobs, ns.Filter, ns.CurrentGame, ns.ScrollY = folders, jobs, "downloads", "", 0
	ns.Unlock()
	oldHits, oldTarget := actionHits, ambient.target
	actionHits = nil
	t.Cleanup(func() {
		ns.Lock()
		ns.Folders, ns.Jobs, ns.Filter, ns.CurrentGame, ns.ScrollY, ns.MaxScroll = oldFolders, oldJobs, oldFilter, oldGame, oldScroll, oldMax
		ns.Unlock()
		actionHits, ambient.target = oldHits, oldTarget
	})
}

// fakeCover registers a decoded cover so no test needs the network.
func fakeCover(t *testing.T, game gameFolder, url string, c color.RGBA) {
	t.Helper()
	pixels := make([]byte, 64*36*4)
	for i := 0; i < len(pixels); i += 4 {
		pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = c.B, c.G, c.R, 255
	}
	bmp := &gameBitmap{width: 64, height: 36, pixels: pixels, used: time.Now(), version: artworkVersion.Add(1)}
	bmp.frosted = makeFrostedBitmap(bmp)
	artwork.Lock()
	artwork.images[url] = bmp
	artwork.Unlock()
	key := metadataKey(game)
	catalogState.Lock()
	catalogState.data[key] = gameMetadata{Title: game.Name, Cover: url, Description: "x", Screenshots: []string{"a", "b"}, Fetched: time.Now()}
	catalogState.Unlock()
	shelfArtwork.Lock()
	shelfArtwork.once.Do(func() {})
	shelfArtwork.games[normalizedGameTitle(game.Name)] = shelfArt{Portrait: url, Version: shelfArtVersion, Checked: time.Now()}
	shelfArtwork.Unlock()
	t.Cleanup(func() {
		artwork.Lock()
		delete(artwork.images, url)
		artwork.Unlock()
		catalogState.Lock()
		delete(catalogState.data, key)
		catalogState.Unlock()
	})
}

func TestDownloadsShowTheCoverOfTheGameNotTheFile(t *testing.T) {
	first := gameFolder{Name: "Prueba Uno [FitGirl Repack]", Source: "telegram"}
	second := gameFolder{Name: "Prueba Dos", Source: "telegram"}
	withDownloads(t, []gameFolder{{Name: "Prueba Dos", Source: "steam", SourceID: "1"}, first, second}, map[string]downloadJob{
		"a": {ID: "a", Status: "downloading", Name: "uno.part03.rar", Game: first.Name, Current: 3, Total: 7, Percent: 40, SpeedHistory: []float64{1, 2}, CreatedAt: 1},
		"b": {ID: "b", Status: "done", Name: "Descarga terminada · archivos guardados", Game: second.Name, CreatedAt: 2},
	})
	fakeCover(t, first, "https://covers.example.com/uno.jpg", color.RGBA{220, 30, 30, 255})
	fakeCover(t, second, "https://covers.example.com/dos.jpg", color.RGBA{30, 220, 30, 255})

	const w, h = 1280, 800
	surface := makeGlassSurface(w, h, nil)
	if surface == nil {
		t.Fatal("could not create graphics surface")
	}
	defer surface.close()
	drawDownloadsPage(surface.dc, w, h)

	getPixel := gdi32.NewProc("GetPixel")
	at := func(r rect) (int, int) {
		p, _, _ := getPixel.Call(surface.dc, uintptr((r.Left+r.Right)/2), uintptr((r.Top+r.Bottom)/2))
		return int(p & 255), int(p >> 8 & 255)
	}
	covers := map[string]rect{}
	keys := map[string]int{}
	for _, hit := range actionHits {
		keys[hit.Key]++
		if hit.Key == "job_open" {
			covers[hit.Text] = hit.R // The cover is added after the button.
		}
	}
	if r, g := at(covers[first.Name]); r < 200 || g > 60 {
		t.Fatalf("active download has no cover: r=%d g=%d", r, g)
	}
	if r, g := at(covers[second.Name]); g < 200 || r > 60 {
		t.Fatalf("finished download has no cover: r=%d g=%d", r, g)
	}
	if keys["job_remove"] != 1 || keys["jobs_clear"] != 1 {
		t.Fatalf("finished downloads cannot be removed: %v", keys)
	}
	if keys["job_pause"] != 1 || keys["job_cancel"] != 1 || keys["job_folder"] != 1 {
		t.Fatalf("missing controls: %v", keys)
	}
}

func TestDownloadGamePrefersTelegramAndSurvivesALoadingLibrary(t *testing.T) {
	withDownloads(t, []gameFolder{{Name: "Doom", Source: "steam", SourceID: "9"}, {Name: "Doom", Source: "telegram"}}, nil)
	if game, ok := downloadGame(downloadJob{Game: "Doom", Name: "doom.rar"}); !ok || game.Source != "telegram" {
		t.Fatalf("wrong library entry: %+v", game)
	}
	if game, ok := downloadGame(downloadJob{Game: "Quake", Name: "quake.rar"}); ok || game.Name != "Quake" {
		t.Fatalf("unknown game must keep its name without a library link: %+v %v", game, ok)
	}
	if downloadCover(gameFolder{Name: ungroupedGame}, 100, 60, false) != "" {
		t.Fatal("ungrouped files must not look for a cover")
	}
}

func TestDownloadHeroLayoutKeepsRoomForControls(t *testing.T) {
	for _, width := range []int32{782, 1022, 1660, 2300} {
		panel := rect{0, 0, width, downloadHeroHeight}
		art := downloadArtRect(panel, "")
		// Two buttons need 230 px after the 28 px margins.
		if art.Left-56 < 230 || art.Right != width-24 || art.Top < 24 || art.Bottom > downloadHeroHeight-24 || (art.Right-art.Left)*10 < (art.Bottom-art.Top)*17 {
			t.Fatalf("width %d: %+v", width, art)
		}
	}
}

func TestDownloadsPauseLeavesMainPanelToTheRunningGame(t *testing.T) {
	withDownloads(t, nil, map[string]downloadJob{
		"p": {ID: "p", Status: "paused", CreatedAt: 9}, "r": {ID: "r", Status: "downloading", CreatedAt: 1, SpeedMBps: 2}, "d": {ID: "d", Status: "done", CreatedAt: 20},
	})
	jobs, active, speed := orderedDownloads()
	if active != 2 || speed != 2 || jobs[0].ID != "r" || jobs[1].ID != "p" || jobs[2].ID != "d" {
		t.Fatalf("wrong order: %+v", jobs)
	}
	if got := downloadSummary(active, 0, 1, speed); got != "2 en curso · 1 terminada · 2.0 MB/s" {
		t.Fatal(got)
	}
}

func TestDownloadProgressOnlyRepaintsScreensThatShowIt(t *testing.T) {
	withDownloads(t, nil, map[string]downloadJob{"r": {ID: "r", Status: "downloading"}})
	oldActive, oldOpen, oldDetail, oldSettings, oldView := paintedActiveJobs, notificationPanelOpen, detailGame, settingsVisible, telegramView
	defer func() {
		paintedActiveJobs, notificationPanelOpen, detailGame, settingsVisible, telegramView = oldActive, oldOpen, oldDetail, oldSettings, oldView
	}()
	paintedActiveJobs, notificationPanelOpen, detailGame, settingsVisible, telegramView = 0, false, nil, false, ""
	if !downloadsNeedRepaint() {
		t.Fatal("the downloads page must follow the progress")
	}
	ns.Lock()
	ns.Filter = "all"
	ns.Unlock()
	if downloadsNeedRepaint() {
		t.Fatal("the library does not show progress")
	}
	notificationPanelOpen = true
	if !downloadsNeedRepaint() {
		t.Fatal("the open notification panel shows progress")
	}
	notificationPanelOpen = false
	ns.Lock()
	ns.Jobs = nil
	ns.Unlock()
	if !downloadsNeedRepaint() {
		t.Fatal("the number of active downloads is shown everywhere")
	}
}

func TestSpeedHistoryAcceptsShortHistories(t *testing.T) {
	surface := makeGlassSurface(100, 30, nil)
	if surface == nil {
		t.Fatal("could not create graphics surface")
	}
	defer surface.close()
	for _, samples := range [][]float64{nil, {3}, {0, 0}, {3, 4}} {
		drawSpeedHistory(surface.dc, rect{0, 0, 100, 30}, samples)
	}
}

func testPhoto(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{byte(40 + x*180/w), byte(40 + y*180/h), byte(90 + (x+y)*100/(w+h)), 255})
		}
	}
	var out bytes.Buffer
	_ = jpeg.Encode(&out, img, &jpeg.Options{Quality: 95})
	return out.Bytes()
}

func TestDecodedArtworkKeepsItsColours(t *testing.T) {
	for _, size := range [][2]int{{640, 360}, {2400, 1350}} {
		raw := testPhoto(size[0], size[1])
		source, _ := jpeg.Decode(bytes.NewReader(raw))
		bmp := decodeArtwork(raw)
		if bmp == nil {
			t.Fatal("cover was not decoded")
		}
		for y := 0; y < bmp.height; y += 37 {
			for x := 0; x < bmp.width; x += 41 {
				r, g, b, _ := source.At(x*size[0]/bmp.width, y*size[1]/bmp.height).RGBA()
				p := bmp.pixels[(y*bmp.width+x)*4:]
				for c, want := range []uint32{b >> 8, g >> 8, r >> 8} {
					if absInt(int(p[c])-int(want)) > 6 {
						t.Fatalf("%v at %d,%d channel %d: got %d want %d", size, x, y, c, p[c], want)
					}
				}
			}
		}
	}
}

func BenchmarkDecodeArtwork(b *testing.B) {
	raw := testPhoto(1920, 1080)
	b.ReportAllocs()
	for b.Loop() {
		decodeArtwork(raw)
	}
}

func TestOnlyFinishedDownloadsCanBeRemoved(t *testing.T) {
	surface := makeGlassSurface(1100, 700, nil)
	if surface == nil {
		t.Fatal("could not create graphics surface")
	}
	defer surface.close()
	for name, c := range map[string]struct {
		jobs        map[string]downloadJob
		remove, all int
	}{
		"finished": {map[string]downloadJob{"d": {ID: "d", Status: "done"}, "e": {ID: "e", Status: "error"}, "c": {ID: "c", Status: "cancelled"}}, 3, 1},
		"active":   {map[string]downloadJob{"r": {ID: "r", Status: "downloading"}, "p": {ID: "p", Status: "paused"}}, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			withDownloads(t, nil, c.jobs)
			drawDownloadsPage(surface.dc, 1100, 700)
			keys := map[string]int{}
			for _, hit := range actionHits {
				keys[hit.Key]++
			}
			if keys["job_remove"] != c.remove || keys["jobs_clear"] != c.all {
				t.Fatalf("%v", keys)
			}
		})
	}
}

// A cover that left the memory must stay on the card while it grows.
func TestZoomedCardKeepsItsCover(t *testing.T) {
	game := gameFolder{Name: "Prueba Zoom", Source: "steam", SourceID: "77"}
	withDownloads(t, []gameFolder{game}, nil)
	const url = "https://covers.example.com/zoom.jpg"
	fakeCover(t, game, url, color.RGBA{220, 30, 30, 255})
	group := groupedFolder{gameFolder: game, Variants: []gameFolder{game}}
	surface := makeGlassSurface(400, 320, nil)
	if surface == nil {
		t.Fatal("could not create graphics surface")
	}
	defer surface.close()
	defer disposeCardZoom()
	key, r := catalogKey(game), rect{40, 30, 340, 278}
	defer func() {
		staticGameCards[key].close()
		delete(staticGameCards, key)
	}()
	red := func() bool {
		if !drawZoomedCard(surface.dc, r, group, 1, func(uintptr) {}) {
			t.Fatal("the card was not painted")
		}
		p, _, _ := gdi32.NewProc("GetPixel").Call(surface.dc, 190, 90)
		return p&255 > 180 && p>>8&255 < 80
	}
	drawCachedGameCard(surface.dc, r, group)
	artwork.Lock()
	kept := artwork.images[url]
	delete(artwork.images, url)
	artwork.Unlock()
	if !red() {
		t.Fatal("the cover disappeared under the pointer")
	}
	if staticGameCards[key].big != nil {
		t.Fatal("kept the enlarged picture although the cover may return")
	}
	artwork.Lock()
	artwork.images[url] = kept
	artwork.Unlock()
	if !red() || staticGameCards[key].big == nil {
		t.Fatal("the detailed picture was not used")
	}
}

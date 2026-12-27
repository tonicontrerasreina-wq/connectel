//go:build windows

package main

import (
	"testing"
	"unsafe"
)

func TestShelfOnlyShowsGamesToDiscover(t *testing.T) {
	yes, no := true, false
	games := []gameFolder{
		{Name: "Alpha", Source: "steam", SourceID: "1", Installed: &yes},
		{Name: "Bravo", Source: "steam", SourceID: "2", Installed: &no},
		{Name: "Charlie", Source: "steam", SourceID: "3", Installed: &no},
		{Name: "Delta", Source: "epic", SourceID: "4", Installed: &no},
		{Name: "Echo", Source: "telegram", FileCount: 2},
		{Name: "Foxtrot", Source: "telegram", FileCount: 2},
		{Name: "Golf", Source: "telegram", FileCount: 2},
		{Name: "Alpha", Source: "telegram", FileCount: 2}, // Installed on Steam.
		{Name: "Hotel", Source: "steam", SourceID: "5"},   // Not checked yet.
		{Name: "India", Source: "epic", SourceID: "6", Installed: &no, Installing: true},
	}
	withLists(t, games)
	localGameState.Lock()
	files := localGameState.files
	localGameState.files = map[string]localGameFiles{catalogKey(games[6]): {setup: "setup.exe"}} // Golf is on the disk.
	localGameState.Unlock()
	t.Cleanup(func() { localGameState.Lock(); localGameState.files = files; localGameState.Unlock() })
	moving := map[string]bool{normalizedGameTitle("Foxtrot"): true}
	show := func(filter string) (names []string) {
		return cardNames(discoverGames(prepareLibraryView(games, "", filter, true), moving, "2026-12-27", nil, 24))
	}
	want := map[string]bool{"Bravo": true, "Charlie": true, "Delta": true, "Echo": true}
	got := show("all")
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for _, name := range got {
		if !want[name] {
			t.Fatal("already on this PC or on its way:", name)
		}
	}
	if last := got[3]; last != "Bravo" && last != "Charlie" {
		t.Fatal("every platform has its turn before one repeats:", got)
	}
	if got := show("telegram"); len(got) != 1 || got[0] != "Echo" {
		t.Fatal("in Telegram, only its own games, without those installed elsewhere:", got)
	}
}

func TestRefreshingTheShelfBringsOtherGames(t *testing.T) {
	no := false
	var games []gameFolder
	for i := 0; i < 12; i++ {
		games = append(games, gameFolder{Name: "Game " + string(rune('A'+i)), Source: "steam", SourceID: string(rune('a' + i)), Installed: &no})
	}
	withLists(t, games)
	old := shelf
	t.Cleanup(func() { shelf = old })
	shelf.seen, shelf.source = nil, nil
	view := prepareLibraryView(games, "", "all", true)
	shown := map[string]int{}
	for press := 0; press < 3; press++ {
		libraryNav.shelf = nil
		for _, card := range shelfGames(view)[:4] {
			key := catalogKey(card.game.gameFolder)
			libraryNav.shelf = append(libraryNav.shelf, key)
			shown[key]++
		}
		refreshShelf()
	}
	if len(shown) != 12 {
		t.Fatal("no game returns before the others have been shown:", shown)
	}
	if next := shelfGames(view); len(next) != 12 {
		t.Fatal("the shelf starts again:", len(next))
	}
}

func TestRecommendationsStartWithWhatIsNotInstalled(t *testing.T) {
	yes, no := true, false
	games := []gameFolder{
		{Name: "Open", Source: "steam", SourceID: "0", Installed: &no},
		{Name: "Alpha", Source: "ubisoft", SourceID: "1", Installed: &no},
		{Name: "Bravo", Source: "ubisoft", SourceID: "2", Installed: &yes},
		{Name: "Charlie", Source: "steam", SourceID: "3", Installed: &no},
		{Name: "Delta", Source: "telegram", FileCount: 2},
		{Name: "Echo", Source: "epic", SourceID: "4", Installed: &yes},
	}
	withLists(t, games)
	view := prepareLibraryView(games, "", "all", true)
	pick := func(filter string, limit int) []string {
		return cardNames(recommendGames(view, games[0], filter, "x", nil, limit))
	}
	got := pick("ubisoft", 24)
	if len(got) != 5 || got[0] != "Alpha" || got[3] != "Bravo" || got[4] != "Echo" {
		t.Fatal("the platform first, then the rest, and installed games last:", got)
	}
	if got := pick("telegram", 1); got[0] != "Delta" {
		t.Fatal(got)
	}
	if got := pick("all", 3); len(got) != 3 {
		t.Fatal(got)
	} else {
		for _, name := range got {
			if name == "Bravo" || name == "Echo" || name == "Open" {
				t.Fatal("there were others to discover:", got)
			}
		}
	}
	title := func(filter string, limit int) string {
		return recommendationsTitle(recommendGames(view, games[0], filter, "x", nil, limit), filter)
	}
	if title("telegram", 1) != "Otros juegos de Telegram" || title("telegram", 3) != "Otros juegos" || title("all", 3) != "Otros juegos" {
		t.Fatal(title("telegram", 1), title("telegram", 3), title("all", 3))
	}
}

func TestShelfBookGrowsWithoutTouchingTheOthers(t *testing.T) {
	r := rect{300, 186, 404, 186 + shelfHeight}
	if left, top, width, height := grownBook(r, 0); left != 300 || top != 186 || width != 104 || height != shelfHeight {
		t.Fatal("it moves at rest")
	}
	for _, spine := range []int32{84, 104, 150} {
		r.Right = r.Left + spine
		left, top, width, height := grownBook(r, 1)
		if width <= float64(spine) || left < float64(r.Left-shelfGap) || left+width > float64(r.Right+shelfGap) {
			t.Errorf("%d: from %.1f, %.1f wide", spine, left, width)
		}
		// The button above ends 14 pixels over the shelf; the ledge is 10 below.
		if top < float64(r.Top-15) || top+height > float64(r.Bottom+10) {
			t.Errorf("%d: from %.1f to %.1f", spine, top, top+height)
		}
	}
	surface := makeGlassSurface(640, 640, nil)
	big := makeGlassSurface(104*cardZoomDetail, shelfHeight*cardZoomDetail, nil)
	defer surface.close()
	defer big.close()
	r.Right = r.Left + 104
	fill(big.dc, rect{0, 0, int32(big.width), int32(big.height)}, rgb(200, 40, 40))
	if !drawGrownBook(surface.dc, r, big, 1, cLine) {
		t.Fatal("not painted")
	}
	pGdiFlush.Call()
	if at := pixelAt(surface, 352, 178); at == 0 {
		t.Fatal("it did not grow")
	}
}

func pixelAt(s *glassSurface, x, y int) uint32 {
	return *(*uint32)(unsafe.Pointer(s.bits + uintptr(y*s.width+x)*4)) & 0xffffff
}

//go:build windows

package main

import (
	"testing"
	"time"
)

func actionLabels(actions []gameCardAction) string {
	out := ""
	for _, action := range actions {
		out += action.label + "|"
	}
	return out
}

func TestCardShowsOnlyTheMainActions(t *testing.T) {
	yes, no := true, false
	telegram := gameFolder{Name: "Example", Source: "telegram", FileCount: 2}
	steam := gameFolder{Name: "Example", Source: "steam", SourceID: "1", Installed: &yes}
	epic := gameFolder{Name: "Example", Source: "epic", SourceID: "2", Installed: &no}
	for _, c := range []struct {
		name, visible, menu           string
		local                         localGameFiles
		installs, installed, waitings []gameFolder
	}{
		{name: "new", visible: "Descargar|"},
		{name: "two ways to get it", visible: "Descargar|Instalar|", installs: []gameFolder{epic}},
		{name: "portable", visible: "Jugar|", menu: "Desinstalar|", local: localGameFiles{play: "a.exe", folder: "a"}},
		{name: "steam", visible: "Jugar|", menu: "Descargar|Desinstalar Steam|", installed: []gameFolder{steam}},
		{name: "both", visible: "Jugar|", menu: "Jugar Steam|Desinstalar|Desinstalar Steam|", local: localGameFiles{play: "a.exe", folder: "a"}, installed: []gameFolder{steam}},
		{name: "installing", visible: "Epic Games · Instalando o pendiente…|", menu: "Descargar|", waitings: []gameFolder{epic}},
	} {
		visible, menu := telegramCardActions(telegram, c.local, c.installs, c.installed, c.waitings)
		if actionLabels(visible) != c.visible || actionLabels(menu) != c.menu {
			t.Errorf("%s: %q %q", c.name, actionLabels(visible), actionLabels(menu))
		}
	}
	java := gameFolder{Name: "Minecraft", Source: "minecraft", SourceID: "java", Installed: &yes}
	for _, c := range []struct {
		game          gameFolder
		visible, menu string
	}{
		{steam, "Jugar|", "Desinstalar|"}, {epic, "Instalar|", ""}, {java, "Jugar|", "Cambiar perfil|"},
		{gameFolder{Source: "microsoft", Installed: &yes}, "Jugar|", ""}, {gameFolder{Source: "steam"}, "", ""},
	} {
		visible, menu := providerCardActions(c.game)
		if actionLabels(visible) != c.visible || actionLabels(menu) != c.menu {
			t.Errorf("%s: %q %q", c.game.Source, actionLabels(visible), actionLabels(menu))
		}
	}
}

func TestCardMenuKeepsTheGameOfItsCard(t *testing.T) {
	surface := makeGlassSurface(900, 700, nil)
	if surface == nil {
		t.Fatal("could not create graphics surface")
	}
	defer surface.close()
	oldQuick, oldProvider, oldChoices := quickDownloadHits, providerHits, cardMenuChoices
	defer func() {
		quickDownloadHits, providerHits, cardMenuChoices = oldQuick, oldProvider, oldChoices
		closeCardMenu()
	}()
	quickDownloadHits, providerHits, cardMenuChoices = nil, nil, nil
	yes := true
	for i, name := range []string{"First", "Second"} {
		game := gameFolder{Name: name, Source: "steam", SourceID: name, Installed: &yes}
		drawProviderActions(surface.dc, rect{int32(i * 300), 400, int32(i*300 + 260), 656}, game, 0, 700)
	}
	if len(providerHits) != 2 || len(quickDownloadHits) != 2 {
		t.Fatalf("unexpected buttons: %d %d", len(providerHits), len(quickDownloadHits))
	}
	more := quickDownloadHits[1]
	runQuickHit(more)
	drawCardMenu(surface.dc, 900, 700)
	if !cardMenu.open || len(cardMenu.hits) != 1 || cardMenu.bounds.Bottom > 688 {
		t.Fatalf("menu not shown inside the window: %+v", cardMenu.bounds)
	}
	if hit := cardMenu.items[0].hit(more.R); hit.Action != "uninstall" || hit.SourceID != "Second" {
		t.Fatalf("the menu belongs to another game: %+v", hit)
	}
	if !handleCardMenuClick(2, 2, false) || cardMenu.open || handleCardMenuClick(2, 2, false) {
		t.Fatal("a click outside must only close the menu")
	}
}

func TestInternalNamesAreReadable(t *testing.T) {
	game := gameFolder{Name: "someinternalgame", Source: "epic", SourceID: "title-test"}
	if got := gameDisplayName(game); got != "Someinternalgame" {
		t.Fatal(got)
	}
	key := metadataKey(game)
	catalogState.Lock()
	catalogState.data[key] = gameMetadata{Title: "Some Internal Game", SourceURL: "https://example.com", Fetched: time.Now()}
	catalogState.Unlock()
	defer func() {
		catalogState.Lock()
		delete(catalogState.data, key)
		catalogState.Unlock()
	}()
	for name, want := range map[string]string{"someinternalgame": "Some Internal Game", "rocketleague": "Rocket League", "PEAK": "PEAK", "One-armed robber": "One-armed robber", "": ""} {
		game.Name = name
		catalogState.Lock()
		catalogState.data[metadataKey(game)] = catalogState.data[key]
		catalogState.Unlock()
		if got := gameDisplayName(game); got != want {
			t.Errorf("%q: got %q want %q", name, got, want)
		}
	}
}

func TestNotificationsUseReadableNames(t *testing.T) {
	if got := notificationDetail(notificationEntry{Detail: "rocketleague", Source: "epic", SourceID: "x"}); got != "Rocket League" {
		t.Fatal(got)
	}
	if got := notificationDetail(notificationEntry{Detail: "error", Game: "Example"}); got != "error" {
		t.Fatal(got)
	}
}

func TestProgressColourComesFromTheCover(t *testing.T) {
	solid := func(r, g, b byte) *gameBitmap {
		bmp := &gameBitmap{width: 40, height: 20, pixels: make([]byte, 40*20*4), version: artworkVersion.Add(1)}
		for i := 0; i < len(bmp.pixels); i += 4 {
			bmp.pixels[i], bmp.pixels[i+1], bmp.pixels[i+2] = b, g, r
		}
		return bmp
	}
	red := artworkAccent(solid(190, 20, 20))
	if r, b := red&255, red>>16&255; r < 200 || b > r {
		t.Fatalf("red cover gave %06x", red)
	}
	blue := artworkAccent(solid(10, 20, 120))
	if light := 0.3*float64(blue&255) + 0.59*float64(blue>>8&255) + 0.11*float64(blue>>16&255); light < 110 || blue>>16&255 < blue&255 {
		t.Fatalf("a dark blue cover must give a visible blue: %06x", blue)
	}
	if artworkAccent(solid(90, 90, 90)) != cAccent || artworkAccent(nil) != cAccent {
		t.Fatal("covers without colour use the one of the app")
	}
}

func TestDetailThumbnailsFitBesideThePicture(t *testing.T) {
	for _, c := range [][3]int{{6, 330, 340}, {6, 718, 620}, {4, 718, 620}, {6, 1378, 620}, {2, 300, 400}} {
		columns, w, h := detailThumbLayout(c[0], c[1], c[2])
		rows := (c[0] + columns - 1) / columns
		if w < 60 || columns*w+(columns-1)*12 > c[1] || rows*h+(rows-1)*12 > c[2] {
			t.Errorf("%v: %d columns of %dx%d", c, columns, w, h)
		}
	}
}

func TestBellStaysAwayFromTheOtherHeaderButtons(t *testing.T) {
	oldDetail, oldView, oldHits := detailGame, telegramView, actionHits
	defer func() { detailGame, telegramView, actionHits = oldDetail, oldView, oldHits }()
	detailGame, telegramView, actionHits = nil, "", nil
	surface := makeGlassSurface(1040, 100, nil)
	if surface == nil {
		t.Fatal("could not create graphics surface")
	}
	defer surface.close()
	drawVaultHeaderActions(surface.dc, 1040)
	drawViewSwitch(surface.dc, 1040-24-148-16)
	bell := notificationBellRect(1040)
	for _, hit := range actionHits {
		if hit.R.Left < bell.Right && hit.R.Right > bell.Left {
			t.Fatalf("the bell covers %s: %+v %+v", hit.Key, bell, hit.R)
		}
	}
}

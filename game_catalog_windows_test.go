//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type metadataTransport func(*http.Request) (*http.Response, error)

func TestIndexedStoreFallbackChecksIdentity(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	steamNameIndex.Lock()
	steamNameIndex.ids = nil
	steamNameIndex.attempted = time.Time{}
	steamNameIndex.Unlock()
	t.Cleanup(func() {
		steamNameIndex.Lock()
		steamNameIndex.ids = nil
		steamNameIndex.attempted = time.Time{}
		steamNameIndex.Unlock()
	})
	fakeMetadataHTTP(t, func(r *http.Request) string {
		if r.URL.Host == "raw.githubusercontent.com" {
			return `[{"appid":42,"name":"Example Legacy"}]`
		}
		if r.URL.Query().Get("appids") == "42" {
			return `{"42":{"success":true,"data":{"name":"Example Legacy","type":"game","short_description":"Descripción","header_image":"https://steamstatic.com/example.jpg"}}}`
		}
		return `{}`
	})
	m, err := steamIndexedMetadata(context.Background(), "Example Legacy")
	if err != nil || m.Cover == "" || m.Description == "" {
		t.Fatalf("missing verified index result: %+v %v", m, err)
	}
	if _, err := steamIndexedMetadata(context.Background(), "Example Enhanced"); err == nil {
		t.Fatal("matched a different edition")
	}
}

func TestLiveIndexedFallback(t *testing.T) {
	if os.Getenv("CONNECTEL_INDEX_LIVE") != "1" {
		t.Skip("live test only")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	steamNameIndex.Lock()
	steamNameIndex.ids = nil
	steamNameIndex.attempted = time.Time{}
	steamNameIndex.Unlock()
	t.Cleanup(func() {
		steamNameIndex.Lock()
		steamNameIndex.ids = nil
		steamNameIndex.attempted = time.Time{}
		steamNameIndex.Unlock()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m, err := steamIndexedMetadata(ctx, "Grand Theft Auto V Legacy")
	if err != nil || m.Cover == "" || m.Description == "" {
		t.Fatalf("index failed: %v", err)
	}
}

func TestRejectUnverifiedSearchThumbnails(t *testing.T) {
	bad := "https://encrypted-tbn0.gstatic.com/images?q=boots"
	valid := "https://cdn.cloudflare.steamstatic.com/game/shot.jpg"
	m, changed := removeUnverifiedImages(gameMetadata{Cover: bad, Screenshots: []string{bad, valid}, Description: "Descripción", Fetched: time.Now()})
	if !changed || m.Cover != "" || len(m.Screenshots) != 1 || m.Screenshots[0] != valid || m.Description == "" || !m.Fetched.IsZero() {
		t.Fatalf("incorrect cleanup: %+v", m)
	}
	shot := "https://cdn.cloudflare.steamstatic.com/game/real-gameplay.jpg"
	m, changed = removeUnverifiedImages(gameMetadata{Cover: valid, Screenshots: []string{shot}, Source: "Steam"})
	if changed || m.Cover != valid || len(m.Screenshots) != 1 || m.Screenshots[0] != shot {
		t.Fatalf("removed verified image: %+v", m)
	}
	m, changed = removeUnverifiedImages(gameMetadata{Cover: valid, Screenshots: []string{valid}, Source: "Steam"})
	if !changed || m.Cover != valid || len(m.Screenshots) != 0 {
		t.Fatalf("cover duplicate must not count as gameplay: %+v", m)
	}
}

func TestFailedCoverDoesNotSubstituteGameplayImage(t *testing.T) {
	g := gameFolder{Name: "Example fallback", Source: "telegram"}
	cover := "https://example.com/broken.jpg"
	shot := "https://example.com/screenshot.jpg"
	key := metadataKey(g)
	catalogState.Lock()
	catalogState.data[key] = gameMetadata{Cover: cover, Screenshots: []string{shot}, Fetched: time.Now(), SourceURL: "https://example.com"}
	catalogState.Unlock()
	artwork.Lock()
	artwork.failed[cover] = time.Now()
	artwork.images[shot] = &gameBitmap{width: 1, height: 1}
	artwork.Unlock()
	t.Cleanup(func() {
		catalogState.Lock()
		delete(catalogState.data, key)
		catalogState.Unlock()
		artwork.Lock()
		delete(artwork.failed, cover)
		delete(artwork.images, shot)
		artwork.Unlock()
	})
	if got := gameCover(g); got != cover {
		t.Fatalf("gameplay screenshot was incorrectly used as card cover: %q", got)
	}
}

func TestDetailGalleryKeepsGameplaySeparateFromCover(t *testing.T) {
	g := gameFolder{Name: "Juego de prueba", Source: "telegram"}
	m := gameMetadata{Cover: "https://cdn.example/cover.jpg", Screenshots: []string{"https://cdn.example/shot.jpg"}}
	got := detailGalleryPictures(g, m)
	if len(got) != 1 || got[0] != m.Screenshots[0] {
		t.Fatalf("gallery should contain gameplay screenshots without counting the cover: %#v", got)
	}
	m.Screenshots = []string{m.Cover}
	got = detailGalleryPictures(g, m)
	if len(got) != 1 {
		t.Fatalf("cover should be a fallback only when no gameplay screenshot exists: %#v", got)
	}
	m.Screenshots = nil
	got = detailGalleryPictures(g, m)
	if len(got) != 1 || got[0] != m.Cover {
		t.Fatalf("cover fallback missing when there are no gameplay screenshots: %#v", got)
	}
}

func TestStoreTitleMatchingAcceptsKnownRenamesAndRejectsUnrelatedGames(t *testing.T) {
	for _, pair := range [][2]string{
		{"Los Sims 4", "The Sims 4"},
		{"HITMAN 3", "HITMAN World of Assassination"},
		{"Grand Thef Auto V Enchanced", "Grand Theft Auto V Enhanced"},
		{"ELDENG RING", "Elden Ring"},
		{"BeamNG", "BeamNG.drive"},
	} {
		if !sameStoreGameTitle(pair[0], pair[1]) {
			t.Errorf("expected %q and %q to identify the same game", pair[0], pair[1])
		}
	}
	if sameStoreGameTitle("Fortnite", "Minecraft") {
		t.Fatal("unrelated titles must not share artwork")
	}
}

func TestStoreTitleVariants(t *testing.T) {
	for _, p := range [][2]string{{"Fireworks Mania", "Fireworks Mania - An Explosive Simulator"}, {"Spider-man Remastered", "Marvel’s Spider-Man Remastered"}, {"Spider-Man - Miles Morales", "Marvel’s Spider-Man: Miles Morales"}, {"Assassins's Creed 4 - Black Flag", "Assassin’s Creed® IV Black Flag™"}} {
		if !sameStoreGameTitle(p[0], p[1]) {
			t.Errorf("missed %q / %q", p[0], p[1])
		}
	}
	for _, p := range [][2]string{{"Portal", "Portal 2"}, {"Game", "Game Remastered"}, {"Game", "Game - Remastered Special Edition"}, {"Spider-Man", "Marvel’s Spider-Man: Miles Morales"}} {
		if sameStoreGameTitle(p[0], p[1]) {
			t.Errorf("wrong match %q / %q", p[0], p[1])
		}
	}
}
func TestMergePartialMetadata(t *testing.T) {
	old := gameMetadata{Title: "Example", Description: "Descripción", Screenshots: []string{"shot"}, SourceURL: "https://example.com"}
	got := mergeGameMetadata(gameMetadata{Cover: "cover"}, old)
	if got.Cover != "cover" || got.Description != old.Description || len(got.Screenshots) != 1 || got.SourceURL != old.SourceURL {
		t.Fatalf("lost existing fields: %+v", got)
	}
	got = mergeGameMetadata(gameMetadata{Description: "Nueva"}, gameMetadata{Cover: "cover"})
	if got.Cover != "cover" || got.Description != "Nueva" {
		t.Fatalf("lost complementary fields: %+v", got)
	}
	prior := gameMetadata{Title: "Example", Cover: "https://example.com/verified-cover.jpg", Screenshots: []string{"https://example.com/gameplay.jpg"}}
	got = mergeGameMetadata(gameMetadata{}, prior)
	if got.Cover != prior.Cover || len(got.Screenshots) != 1 {
		t.Fatalf("failed refresh removed previously verified artwork: %+v", got)
	}
}

func TestLiveMissingExamples(t *testing.T) {
	if os.Getenv("VAULT_MISSING_LIVE") != "1" {
		t.Skip("explicit live probe only")
	}
	for _, name := range []string{"Fireworks Mania", "Spider-man Remastered", "Spider-Man - Miles Morales", "Assassins's Creed 4 - Black Flag"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			m := fetchGameMetadata(ctx, gameFolder{Name: name, Source: "telegram"})
			if m.Description == "" || m.Cover == "" {
				t.Errorf("missing description or cover: %+v", m)
			} else {
				t.Logf("found %s via %s", m.Title, m.Source)
			}
		})
	}
}

func (f metadataTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fakeMetadataHTTP(t *testing.T, fn func(*http.Request) string) {
	t.Helper()
	old := catalogHTTP
	t.Cleanup(func() { catalogHTTP = old })
	catalogHTTP = &http.Client{Transport: metadataTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fn(r))), Header: make(http.Header)}, nil
	})}
}

func TestOcarinaRemakeUsesOfficialCoverAndGameplay(t *testing.T) {
	const cover = "https://www.nintendo.com/eu/media/images/assets/nintendo_switch_2_games/thelegendofzeldaocarinaoftime/banners/16x9_PDP_NSwitch2_TloZOcarinaOfTime_AnniLogo_image1280w.jpg"
	const shot = "https://www.nintendo.com/eu/media/images/assets/nintendo_switch_2_games/thelegendofzeldaocarinaoftime/OcarinaOfTime_screenshot_hyrule_02.jpg"
	fakeMetadataHTTP(t, func(r *http.Request) string {
		if !strings.Contains(r.URL.Path, "Nintendo-Switch-2-games/The-Legend-of-Zelda-Ocarina-of-Time") {
			t.Fatalf("unexpected metadata source: %s", r.URL)
		}
		return `<meta property="og:image" content="` + cover + `"><meta property="og:description" content="The Ocarina of Time remake for Switch 2."><img src="` + shot + `"><img src="https://www.nintendo.com/eu/media/images/assets/nintendo_switch_2_games/thelegendofzeldaocarinaoftime/OcarinaOfTime_BG_reborn.webp">`
	})
	m := nintendoOcarinaMetadata(context.Background(), gameFolder{Name: "The Legend of Zelda - Ocarina of Time"})
	if m.Cover != cover || len(m.Screenshots) != 1 || m.Screenshots[0] != shot || m.Source != "Nintendo Switch 2" {
		t.Fatalf("incorrect remake cover or gameplay gallery: %+v", m)
	}
	for _, shot := range m.Screenshots {
		if strings.Contains(shot, "BG_reborn") || !strings.Contains(shot, "OcarinaOfTime_screenshot_") {
			t.Fatalf("non-gameplay or decorative image retained as gameplay: %s", shot)
		}
	}
	if m.Release != "2026" || !strings.Contains(m.Description, "Switch 2") {
		t.Fatalf("remake metadata is not the current Switch 2 version: %+v", m)
	}
}

func TestLiveOcarinaRemakeArtwork(t *testing.T) {
	if os.Getenv("CONNECTEL_METADATA_LIVE") != "1" {
		t.Skip("live metadata check only")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m := nintendoOcarinaMetadata(ctx, gameFolder{Name: "The Legend of Zelda - Ocarina of Time"})
	if m.Source != "Nintendo Switch 2" || m.Cover == "" || len(m.Screenshots) < 3 || !strings.Contains(m.Cover, "16x9_PDP_NSwitch2_TloZOcarinaOfTime") {
		t.Fatalf("official remake cover/gameplay metadata missing: %+v", m)
	}
	raw, err := catalogRead(ctx, m.Cover)
	if err != nil || decodeArtwork(raw) == nil {
		t.Fatalf("official remake cover is not a usable image: %v", err)
	}
	for _, shot := range m.Screenshots {
		if !strings.Contains(shot, "OcarinaOfTime_screenshot_") {
			t.Fatalf("non-gameplay image in remake gallery: %s", shot)
		}
	}
	t.Logf("Official remake: cover loaded, %d gameplay images", len(m.Screenshots))
}

func TestMetadataCacheDoesNotRefetchEveryLaunch(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	complete := gameMetadata{Cover: "cover", Description: "description", Screenshots: []string{"shot1", "shot2"}, Source: "Kryoto", Fetched: now.Add(-14 * 24 * time.Hour)}
	if metadataNeedsRefresh(complete, true, now) {
		t.Fatal("complete Kryoto metadata should remain cached for 30 days")
	}
	if !metadataNeedsRefresh(complete, true, now.Add(31*24*time.Hour)) {
		t.Fatal("Kryoto metadata should refresh after its 30-day cache lifetime")
	}
	incomplete := gameMetadata{Cover: "cover", Source: "FitGirl metadata", Fetched: now.Add(-12 * time.Hour)}
	if metadataNeedsRefresh(incomplete, true, now) {
		t.Fatal("incomplete metadata should not trigger a network lookup on every app launch")
	}
	if !metadataNeedsRefresh(incomplete, true, now.Add(25*time.Hour)) {
		t.Fatal("incomplete metadata should retry after a day")
	}
}

func TestTelegramMetadataUsesKryotoFirstAndOnlyMetadataFields(t *testing.T) {
	calls := []string{}
	const cover = "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/400/header.jpg"
	const shot1 = "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/400/shot1.jpg"
	const shot2 = "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/400/shot2.jpg"
	fakeMetadataHTTP(t, func(r *http.Request) string {
		calls = append(calls, r.URL.Host+r.URL.Path)
		if r.URL.Host == "kryo.to" && strings.HasSuffix(r.URL.Path, "/api/games/cards") {
			return `{"cards":[{"slug":"portal","title":"Portal","cover":"` + cover + `"}]}`
		}
		if r.URL.Host == "kryo.to" && r.URL.Path == "/api/games/portal" {
			return `{"game":{"title":"Portal","short":"Portal description","cover":"` + cover + `","screenshots":["` + shot1 + `","` + shot2 + `"],"links":[{"url":"https://dl.example.invalid/secret.7z"}]}}`
		}
		if r.URL.Host == "fitgirl-repacks.site" || r.URL.Host == "www.google.com" {
			t.Fatalf("lower priority source was queried after complete Kryoto metadata: %s", r.URL)
		}
		return `{}`
	})
	m := fetchGameMetadata(context.Background(), gameFolder{Name: "Portal", Source: "telegram"})
	if m.Source != "Kryoto" || m.SourceURL != "" || m.Cover != cover || m.Description != "Portal description" || len(m.Screenshots) != 2 {
		t.Fatalf("unexpected metadata: %+v", m)
	}
	if strings.Contains(strings.Join(calls, " "), "dl.example.invalid") {
		t.Fatal("download links must not enter metadata requests or output")
	}
}

func TestFitGirlMetadataReadsOnlyExactTitleArtAndScreenshotSection(t *testing.T) {
	const cover = "https://i7.imageban.ru/out/2026/06/27/cover.jpg"
	const shot1 = "http://s01.riotpixels.net/data/one.jpg.240p.jpg"
	const shot2 = "http://s01.riotpixels.net/data/two.jpg.240p.jpg"
	var calls []string
	fakeMetadataHTTP(t, func(r *http.Request) string {
		calls = append(calls, r.URL.String())
		switch r.URL.Host {
		case "fitgirl-repacks.site":
			if r.URL.Path == "/" {
				if r.URL.Query().Get("s") != "Portal 2" {
					return `<html></html>`
				}
				return `<article><h1 class="entry-title"><a href="https://fitgirl-repacks.site/portal-2/">Portal 2 [FitGirl Repack]</a></h1></article>`
			}
			return `<meta property="og:image" content="` + cover + `"><meta property="og:description" content="Download mirrors are listed here"><div class="entry-content"><h3>Screenshots (Click to enlarge)</h3><img src="` + shot1 + `"><img src="` + shot2 + `"><h3>Download Mirrors</h3><a href="https://files.example.invalid/game.zip">download</a><img src="https://torrent-stats.info/tracker.png"></div>`
		default:
			t.Fatalf("unexpected host requested: %s", r.URL.Host)
			return ""
		}
	})
	m := fitgirlMetadata(context.Background(), "Portal 2")
	if m.Cover != cover || len(m.Screenshots) != 2 || m.Description != "" || m.SourceURL != "" {
		t.Fatalf("unexpected FitGirl metadata: %+v; calls=%#v", m, calls)
	}
	for _, shot := range m.Screenshots {
		if strings.HasPrefix(shot, "http://") || strings.Contains(shot, "files.example") || strings.Contains(shot, "torrent-stats") {
			t.Fatalf("non-artwork URL leaked from repack page: %s", shot)
		}
	}
}

func TestKryotoRejectsSequelMismatch(t *testing.T) {
	fakeMetadataHTTP(t, func(r *http.Request) string {
		return `{"cards":[{"slug":"portal","title":"Portal","cover":"https://shared.akamai.steamstatic.com/cover.jpg"}]}`
	})
	if m := kryotoMetadata(context.Background(), "Portal 2"); m.Cover != "" {
		t.Fatalf("matched a different game: %+v", m)
	}
}

func TestFitGirlTitleNormalizationStripsOnlyReleaseVersion(t *testing.T) {
	for _, title := range []string{"Squirrel with a Gun – v1.5.10.0", "Portal 2 - v1.0.4 + DLC"} {
		base := "Squirrel with a Gun"
		if strings.HasPrefix(title, "Portal") {
			base = "Portal 2"
		}
		if !sameFitgirlTitle(base, title) {
			t.Errorf("did not match versioned title %q to %q", title, base)
		}
	}
	if sameFitgirlTitle("Portal", "Portal 2 – v1.0.4") {
		t.Fatal("version stripping must not collapse sequels")
	}
}

func TestLiveTelegramMetadataSourcePriority(t *testing.T) {
	if os.Getenv("CONNECTEL_METADATA_LIVE") != "1" {
		t.Skip("live metadata check only")
	}
	for _, name := range []string{"Squirrel with a Gun", "BeamNG"} {
		m := fetchGameMetadata(context.Background(), gameFolder{Name: name, Source: "telegram"})
		if m.Cover == "" || m.Description == "" {
			t.Errorf("%q is missing live cover/description: %+v", name, m)
			continue
		}
		if m.Source != "Kryoto" || m.SourceURL != "" {
			t.Errorf("%q should prefer Kryoto metadata without exposing a source page: %+v", name, m)
		}
		if len(m.Screenshots) < 2 {
			t.Errorf("%q should have a gameplay gallery, got %d images", name, len(m.Screenshots))
		}
		if !allowedArtwork(m.Cover) {
			t.Errorf("%q returned an unsafe artwork URL: %q", name, m.Cover)
		}
		t.Logf("%s: source=%s gallery=%d", name, m.Source, len(m.Screenshots))
	}
	fitgirl := fitgirlMetadata(context.Background(), "Squirrel with a Gun")
	if fitgirl.Cover == "" || len(fitgirl.Screenshots) == 0 || fitgirl.SourceURL != "" {
		t.Errorf("FitGirl art parser failed its live page check: cover=%t gallery=%d sourceURL=%q", fitgirl.Cover != "", len(fitgirl.Screenshots), fitgirl.SourceURL)
	} else {
		t.Logf("FitGirl metadata-only fallback: cover present, gallery=%d", len(fitgirl.Screenshots))
	}
}

func TestConfirmedArtworkCorrectionsSkipLegacyCache(t *testing.T) {
	for _, name := range []string{"The Legend of Zelda - Ocarina of Time", "Basement To The Sky Demo"} {
		if !requiresFreshGameArtwork(gameFolder{Name: name}) {
			t.Errorf("%q must ignore the stale previous artwork cache", name)
		}
	}
	if requiresFreshGameArtwork(gameFolder{Name: "Pih"}) {
		t.Fatal("unrelated confirmed artwork should keep normal cache behavior")
	}
	for _, id := range []string{"java", "bedrock"} {
		if !requiresFreshGameArtwork(gameFolder{Source: "minecraft", SourceID: id}) {
			t.Errorf("Minecraft %s must bypass the old cover cache", id)
		}
	}
}

func TestMinecraftEditionsHaveDistinctLandscapeCovers(t *testing.T) {
	java := minecraftCatalog(gameFolder{Name: "Minecraft: Java Edition", Source: "minecraft", SourceID: "java"})
	bedrock := minecraftCatalog(gameFolder{Name: "Minecraft: Bedrock Edition", Source: "minecraft", SourceID: "bedrock"})
	if java.Cover == "" || bedrock.Cover == "" || java.Cover == bedrock.Cover {
		t.Fatalf("Minecraft editions need separate artwork: Java=%q Bedrock=%q", java.Cover, bedrock.Cover)
	}
	for edition, cover := range map[string]string{"Java": java.Cover, "Bedrock": bedrock.Cover} {
		if !strings.Contains(cover, "/screenshots/PDP-Gallery_") || !strings.Contains(cover, "16x9") {
			t.Errorf("%s cover should use a landscape game image, got %q", edition, cover)
		}
		if strings.Contains(cover, "Vanilla_bundle_") {
			t.Errorf("%s still points at the generic bundle artwork: %q", edition, cover)
		}
	}
}

func TestMicrosoftStoreMinecraftSharesBedrockArtwork(t *testing.T) {
	store := gameFolder{Name: "Minecraft for Windows", Source: "microsoft", SourceID: "Microsoft.MinecraftUWP_8wekyb3d8bbwe!Game"}
	bedrock := gameFolder{Name: "Minecraft: Bedrock Edition", Source: "minecraft", SourceID: "bedrock"}
	java := gameFolder{Name: "Minecraft: Java Edition", Source: "minecraft", SourceID: "java"}
	storeMedia, ok := cachedGameMetadata(store)
	if !ok || storeMedia.Cover == "" || storeMedia.Description == "" || len(storeMedia.Screenshots) < 2 {
		t.Fatalf("Microsoft Store Bedrock should have immediately available official media: %+v", storeMedia)
	}
	bedrockMedia, ok := cachedGameMetadata(bedrock)
	if !ok || storeMedia.Cover != bedrockMedia.Cover {
		t.Fatalf("Store and launcher Bedrock media diverged: %q / %q", storeMedia.Cover, bedrockMedia.Cover)
	}
	for _, target := range []string{bedrockMedia.Cover, minecraftCatalog(java).Cover} {
		if decodeArtwork(bundledCoverBytes(target)) == nil {
			t.Fatalf("official Minecraft cover not bundled or not decodable: %q", target)
		}
	}
	if gameGroupingKey(store) != gameGroupingKey(bedrock) || gameGroupingKey(java) == gameGroupingKey(bedrock) {
		t.Fatal("Minecraft editions were grouped incorrectly")
	}
	groups := groupedFolders([]gameFolder{store, bedrock, java}, "", "all")
	if len(groups) != 2 || len(groups[0].Variants) != 2 {
		t.Fatalf("Store and launcher Bedrock should form one card: %+v", groups)
	}
}

func TestMetadataNeverConfusesSequelsOrMods(t *testing.T) {
	for _, pair := range [][2]string{{"DOOM", "DOOM II"}, {"Portal", "Portal 2"}, {"Five Nights at Freddy’s Movie Doom", "DOOM"}, {"Odyssey", "Assassin's Creed Odyssey"}, {"Game", "Game Remastered"}} {
		if sameGameTitle(pair[0], pair[1]) {
			t.Fatalf("false match: %q / %q", pair[0], pair[1])
		}
	}
	for _, pair := range [][2]string{{"Assassin's Creed® Odyssey", "Assassin’s Creed Odyssey"}, {"Bread and Fred", "Bread & Fred"}, {"Portal 2 [FitGirl Repack]", "Portal 2"}, {"Los Sims™ 4", "The Sims™ 4"}} {
		if !sameGameTitle(pair[0], pair[1]) {
			t.Fatalf("missed equivalent title: %q / %q", pair[0], pair[1])
		}
	}
}

func TestMetadataRecognizesDownloadFolderSuffix(t *testing.T) {
	if !sameGameTitle("Ready or Not - Kryoto", "Ready or Not") {
		t.Fatal("download suffix prevented game matching")
	}
	if sameGameTitle("Ready or Not 2 - Kryoto", "Ready or Not") {
		t.Fatal("matched a different game")
	}
}

func TestLiveTelegramCatalog(t *testing.T) {
	if os.Getenv("VAULT_AUDIT_TELEGRAM") != "1" {
		t.Skip("live audit only")
	}
	names := []string{"A Game About Digging A Hole", "Amigo: Kebab Simulator", "Assassin's Creed Mirage", "BeamNG", "Cuphead", "Egging On", "Fernbus Simulator", "Five Nights at Freddy’s Movie Doom", "Granny Remake", "HITMAN 3", "LEGO Marvel's Avengers", "MOUSE - P.I. For Hire", "No, I'm not a Human", "Overgrowth", "Photomaly", "Ready or Not - Kryoto", "Retro Rewind - Video Store Simulator", "Scam With Your Friends", "Squirrel with a Gun", "UEBS 2"}
	for _, name := range names {
		name := name
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			m := fetchGameMetadata(ctx, gameFolder{Name: name, Source: "telegram"})
			if m.Cover == "" || m.Description == "" {
				t.Errorf("missing: source=%s cover=%t description=%t", m.Source, m.Cover != "", m.Description != "")
			} else {
				t.Logf("source=%s gallery=%d", m.Source, len(m.Screenshots))
			}
		})
	}
}
func TestMetadataKeepsPlatformIdentity(t *testing.T) {
	fakeMetadataHTTP(t, func(r *http.Request) string {
		if r.URL.Host == "kryo.to" {
			return `{"cards":[]}`
		}
		if r.URL.Host == "fitgirl-repacks.site" {
			return `<html></html>`
		}
		if strings.Contains(r.URL.Path, "storesearch") {
			return `{"items":[{"id":11,"name":"Portal"},{"id":22,"name":"Portal 2"}]}`
		}
		if r.URL.Query().Get("appids") != "22" {
			t.Fatalf("requested wrong game: %s", r.URL)
		}
		return `{"22":{"success":true,"data":{"name":"Portal 2","type":"game","short_description":"Una &amp; otra aventura.","header_image":"https://shared.fastly.steamstatic.com/header.jpg","screenshots":[{"path_full":"https://shared.fastly.steamstatic.com/shot.jpg"}],"developers":["Valve"],"genres":[{"description":"Puzles"}],"release_date":{"date":"2011"}}}}`
	})
	for _, source := range []string{"epic", "ubisoft", "ea", "telegram"} {
		game := gameFolder{Name: "Portal 2", Source: source, SourceID: "original-id", LauncherID: "original-launcher"}
		before := game
		m := fetchGameMetadata(context.Background(), game)
		if m.Title != "Portal 2" || len(m.Screenshots) != 1 || m.Description != "Una & otra aventura." {
			t.Fatalf("incomplete metadata: %+v", m)
		}
		if game.Source != before.Source || game.SourceID != before.SourceID || game.LauncherID != before.LauncherID {
			t.Fatal("metadata changed game identity")
		}
	}
}
func TestMetadataRejectsDLCAndAmbiguousSearch(t *testing.T) {
	fakeMetadataHTTP(t, func(r *http.Request) string {
		if strings.Contains(r.URL.Path, "storesearch") {
			return `{"items":[{"id":99,"name":"Portal 2"}]}`
		}
		if r.URL.Host == "www.google.com" {
			return `<a href="https://store.steampowered.com/app/99/">Portal 2</a>`
		}
		return `{"99":{"success":true,"data":{"name":"Portal 2","type":"dlc","short_description":"Wrong"}}}`
	})
	if m := fetchGameMetadata(context.Background(), gameFolder{Name: "Portal", Source: "telegram"}); m.SourceURL != "" || m.Description != "" {
		t.Fatalf("matched wrong title: %+v", m)
	}
	if _, e := steamMetadata(context.Background(), "99"); e == nil {
		t.Fatal("DLC accepted as a game")
	}
}
func TestGoogleFindsOfficialPageAndValidatesTitle(t *testing.T) {
	fakeMetadataHTTP(t, func(r *http.Request) string {
		switch r.URL.Host {
		case "store.steampowered.com":
			return `{"items":[]}`
		case "www.google.com":
			return `<a href="https://store.epicgames.com/es-ES/p/example">Example</a>`
		default:
			return `<meta content="Example | Download and Buy Today - Epic Games Store" property="og:title"><meta property='og:description' content='A game description'><meta property="og:image" content="https://cdn1.epicgames.com/image.jpg">`
		}
	})
	m := fetchGameMetadata(context.Background(), gameFolder{Name: "Example", Source: "epic"})
	if m.Source != "store.epicgames.com" || m.Description != "A game description" || m.Cover == "" {
		t.Fatalf("Google fallback failed: %+v", m)
	}
	if _, err := officialMetadata(context.Background(), "https://store.epicgames.com/es-ES/p/example", "Example 2"); err == nil {
		t.Fatal("accepted wrong title")
	}
}
func TestArtworkSafetyAndDimensions(t *testing.T) {
	for _, s := range []string{"http://shared.fastly.steamstatic.com/a.jpg", "https://steamstatic.com.evil.test/a.jpg", "file:///C:/secret.png", "https://127.0.0.1/a.jpg"} {
		if allowedArtwork(s) {
			t.Fatalf("unsafe image URL accepted: %s", s)
		}
	}
	var buf bytes.Buffer
	if e := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1920, 1080))); e != nil {
		t.Fatal(e)
	}
	bmp := decodeArtwork(buf.Bytes())
	// Full HD artwork is retained for sharp game pages and high-DPI displays.
	if bmp == nil || bmp.width != 1920 || bmp.height != 1080 || len(bmp.pixels) != 1920*1080*4 {
		t.Fatal("invalid scaled image")
	}
	if decodeArtwork([]byte("<html>error</html>")) != nil {
		t.Fatal("HTML treated as an image")
	}
}
func TestMetadataCacheRoundTrip(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	m := gameMetadata{Title: "Example", Description: "Descripción", Fetched: time.Now()}
	b, _ := json.Marshal(m)
	path := catalogPath("../invalid filename game", "json")
	writeArtworkCache(path, b)
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var got gameMetadata
	if json.Unmarshal(raw, &got) != nil || got.Description != m.Description {
		t.Fatal("cache failed")
	}
}

func TestEpicMetadataAvailableBeforeGalleryLookup(t *testing.T) {
	g := gameFolder{Name: "Example", Source: "epic", SourceID: "owned-id", Metadata: &gameMetadata{Title: "Example", Description: "<p>Descripción &amp; imágenes</p>", Cover: "https://cdn1.epicgames.com/cover.jpg", Source: "Epic Games", SourceURL: "https://store.epicgames.com/es-ES/p/example"}}
	m, ok := cachedGameMetadata(g)
	if !ok || m.Description != "Descripción & imágenes" || m.Cover == "" {
		t.Fatal("existing provider metadata not shown immediately")
	}
	g.Metadata.Title = "Example 2"
	if _, ok := providerGameMetadata(g); ok {
		t.Fatal("mismatched provider metadata accepted")
	}
}

func TestLiveGameMetadata(t *testing.T) {
	if os.Getenv("VAULT_METADATA_LIVE") != "1" {
		t.Skip("explicit live probe only")
	}
	for _, g := range []gameFolder{{Name: "Among Us", Source: "steam", SourceID: "945360"}, {Name: "Assassin's Creed Odyssey", Source: "ubisoft"}, {Name: "Bread and Fred", Source: "epic"}, {Name: "The Sims 4", Source: "ea"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		m := fetchGameMetadata(ctx, g)
		cancel()
		if m.Description == "" || m.Cover == "" || len(m.Screenshots) == 0 {
			t.Errorf("missing live metadata for %s: %+v", g.Name, m)
		} else {
			t.Logf("%s: description, cover and %d screenshots (%s)", g.Name, len(m.Screenshots), m.Source)
		}
	}
}

func TestLiveGameJoltFnaf(t *testing.T) {
	if os.Getenv("VAULT_METADATA_LIVE") != "1" {
		t.Skip("explicit live probe only")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m, err := gameJoltMetadata(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m.SourceURL != fnafMovieGameJoltURL || m.Title == "" || m.Description == "" || m.Cover == "" || len(m.Screenshots) < 3 {
		t.Fatalf("incomplete Game Jolt metadata: %+v", m)
	}
	t.Logf("%s: %d screenshots, %s", m.Title, len(m.Screenshots), m.SourceURL)
	for _, name := range []string{"Five Nights at Freddy’s Movie Doom", "MOUSE - P.I. For Hire"} {
		found := fetchGameMetadata(ctx, gameFolder{Name: name, Source: "telegram"})
		raw, err := catalogRead(ctx, found.Cover)
		if err != nil || decodeArtwork(raw) == nil || found.Description == "" {
			t.Fatalf("%s: description or decodable cover missing (%v)", name, err)
		}
		t.Logf("%s: description and decodable cover from %s", name, found.Source)
	}
}

func TestLiveLibraryAudit(t *testing.T) {
	if os.Getenv("VAULT_LIBRARY_AUDIT") != "1" {
		t.Skip("local library audit")
	}
	var games []gameFolder
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		if raw, err := os.ReadFile(filepath.Join(local, "TelegramFileDownloader", "library-startup.json")); err == nil {
			var snapshot struct{ Games []gameFolder }
			if err = json.Unmarshal(raw, &snapshot); err != nil {
				t.Fatal(err)
			}
			games = snapshot.Games
		}
	}
	if len(games) == 0 {
		raw, err := os.ReadFile(filepath.Join(os.Getenv("APPDATA"), "TelegramFileDownloader", "providers_cache.json"))
		if err != nil {
			t.Fatal(err)
		}
		var library map[string]json.RawMessage
		if err = json.Unmarshal(raw, &library); err != nil {
			t.Fatal(err)
		}
		for _, source := range []string{"steam", "epic", "ubisoft", "ea", "microsoft", "minecraft"} {
			var entries []gameFolder
			if err = json.Unmarshal(library[source], &entries); err != nil {
				t.Fatal(err)
			}
			games = append(games, entries...)
		}
		for _, name := range []string{"Five Nights at Freddy’s Movie Doom", "MOUSE - P.I. For Hire", "Retro Rewind - Video Store Simulator", "UEBS 2"} {
			games = append(games, gameFolder{Name: name, Source: "telegram"})
		}
	}
	groups := groupedFolders(games, "", "all")
	games = make([]gameFolder, 0, len(groups))
	for _, group := range groups {
		games = append(games, group.gameFolder)
	}
	limit := make(chan struct{}, 4)
	for _, g := range games {
		g := g
		t.Run(g.Source+"/"+g.Name, func(t *testing.T) {
			t.Parallel()
			limit <- struct{}{}
			defer func() { <-limit }()
			ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
			defer cancel()
			m := fetchGameMetadata(ctx, g)
			if m.Description == "" || m.Cover == "" || len(m.Screenshots) < 2 {
				t.Errorf("incomplete: %s description=%t cover=%t images=%d", m.Source, m.Description != "", m.Cover != "", len(m.Screenshots))
				return
			}
			pictures := detailGalleryPictures(g, m)
			if len(pictures) < 2 {
				t.Error("game details exposes fewer than two distinct images")
				return
			}
			usable := 0
			for _, target := range pictures[:2] {
				if raw, err := catalogRead(ctx, target); err == nil && decodeArtwork(raw) != nil {
					usable++
				}
			}
			if usable < 2 {
				t.Errorf("only %d of the first two gallery images are usable", usable)
			}
			if m.Title != "" && !sameStoreGameTitle(g.Name, m.Title) {
				t.Errorf("metadata title %q does not match game %q", m.Title, g.Name)
			}
		})
	}
}

func TestLiveMicrosoftGameMedia(t *testing.T) {
	if os.Getenv("VAULT_METADATA_LIVE") != "1" {
		t.Skip("explicit live probe only")
	}
	for _, g := range []gameFolder{
		{Name: "Minecraft: Java Edition", Source: "minecraft", SourceID: "java"},
		{Name: "Minecraft: Bedrock Edition", Source: "minecraft", SourceID: "bedrock"},
		{Name: "Roblox", Source: "microsoft", SourceID: "ROBLOXCorporation.RobloxGDK_55nm5eh3cm0pr!Game"},
	} {
		t.Run(g.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
			defer cancel()
			m := fetchGameMetadata(ctx, g)
			if m.Description == "" || m.Cover == "" || len(m.Screenshots) == 0 {
				t.Fatalf("incomplete game media: %+v", m)
			}
			for _, img := range append([]string{m.Cover}, m.Screenshots[0]) {
				raw, err := catalogReadRetry(ctx, img)
				if err != nil || decodeArtwork(raw) == nil {
					t.Fatalf("image %s: %v", img, err)
				}
			}
		})
	}
}

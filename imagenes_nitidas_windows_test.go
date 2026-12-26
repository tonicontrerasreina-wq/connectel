//go:build windows

package main

import (
	"strings"
	"testing"
)

func TestSharpPictures(t *testing.T) {
	small := gameMetadata{Cover: "https://i.example/c.jpg", Screenshots: []string{
		"https://s01.riotpixels.net/data/one.jpg.240p.jpg",
		"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/abc.jpg",
		"https://shared.akamai.steamstatic.com/a/ss_1.600x338.jpg?t=1",
	}}
	got := sharpGameMetadata("Some Game", small)
	for i, want := range []string{"one.jpg.1080p.jpg", "t_1080p/abc.jpg", "ss_1.1920x1080.jpg?t=1"} {
		if !strings.HasSuffix(got.Screenshots[i], want) {
			t.Errorf("got %s want %s", got.Screenshots[i], want)
		}
	}
	if got.Cover != small.Cover || !strings.Contains(small.Screenshots[0], "240p") {
		t.Fatal("the rest stays, and the saved data is not modified")
	}
	if again := smallerAddresses(got.Screenshots[0]); len(again) != 2 || again[1] != small.Screenshots[0] {
		t.Fatal("the small picture is the last resort:", again)
	}
	for _, name := range []string{"Grand Theft Auto VI", "GTA 6", "The Legend of Zelda - Ocarina of Time"} {
		if m := sharpGameMetadata(name, small); m.Cover == small.Cover || len(m.Screenshots) < 6 || !allowedArtwork(m.Cover) || !allowedArtwork(m.Screenshots[0]) {
			t.Errorf("%s must use the pictures of its publisher: %+v", name, m)
		}
	}
	if cover, _ := officialPictures("Grand Theft Auto V"); cover != "" {
		t.Fatal("another game of the series")
	}
}

func TestSameTitleStillIgnoresTranslatedArticles(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{{"Los Sims 4", "The Sims 4", true}, {"Sims 4", "The Sims 4", false}, {"Portal", "portal", true}, {"Portal", "Portal 2", false}, {"", "", false}} {
		if sameGameTitle(c.a, c.b) != c.same || sameGameTitle(c.a, c.b) != c.same {
			t.Errorf("%q %q", c.a, c.b)
		}
	}
}

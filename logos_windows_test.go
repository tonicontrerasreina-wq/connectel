//go:build windows

package main

import (
	"strings"
	"testing"
)

func TestSteamLogosAreRead(t *testing.T) {
	hash := strings.Repeat("0a", 20)
	data := `{"data":{"7":{"common":{"library_assets_full":{"library_logo":{"image":{"english":"` + hash + `/logo.png","spanish":"logo_spanish.png","french":"../x.png"},"image2x":{"english":"../../logo.png"}}}}}}}`
	if got := parseSteamLogos([]byte(data), "7"); strings.Join(got, "|") != "logo_spanish.png|"+hash+"/logo.png" {
		t.Fatal(got)
	}
	if parseSteamLogos([]byte(data), "8") != nil || parseSteamLogos([]byte("no"), "7") != nil {
		t.Fatal("nothing to find")
	}
}

func TestWikiLogosMustBeOfTheGame(t *testing.T) {
	page := func(id, title, size string) string {
		return `"` + id + `":{"title":"File:` + title + `","imageinfo":[{` + size + `,"thumburl":"https://thumb.wikimedia.org/` + id + `.png?utm=1"}]}`
	}
	const wide = `"width":900,"height":300`
	data := []byte(`{"query":{"pages":{` + strings.Join([]string{
		page("1", "LEGO Demo Quest logo.svg", wide), page("2", "Demo Quest 2 logo.png", wide), page("3", "Demo Quest cover.png", wide),
		page("4", "Demo Quest (video game) logo 2021.svg", wide), page("5", "Demo Quest logo.jpg", wide),
	}, ",") + `}}}`)
	if got := parseWikiLogo(data, "Demo Quest"); got != "https://thumb.wikimedia.org/4.png" {
		t.Fatal(got)
	}
	if got := parseWikiLogo(data, "Demo"); got != "" {
		t.Fatal(got)
	}
}

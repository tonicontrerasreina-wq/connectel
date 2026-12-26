//go:build windows

package main

import (
	"strings"
	"sync"
)

// ---- Titles ---------------------------------------------------------------

// titleMemo remembers the result of a pure function of a title. The library
// compares titles on every frame, and their rules use regular expressions.
type titleMemo struct {
	sync.RWMutex
	known map[string]string
}

var cleanTitles, normalTitles, articleTitles, storeTitles titleMemo

func (m *titleMemo) get(name string, read func(string) string) string {
	m.RLock()
	value, ok := m.known[name]
	m.RUnlock()
	if ok {
		return value
	}
	value = read(name)
	m.Lock()
	if m.known == nil || len(m.known) >= 8192 {
		m.known = make(map[string]string, 512)
	}
	m.known[name] = value
	m.Unlock()
	return value
}

// ---- Sharp pictures -------------------------------------------------------

const (
	nintendoOcarina = "https://assets.nintendo.com/image/upload/c_limit,w_2560/f_jpg/q_auto:best/store/software/switch2/70010000130792/"
	playstationGTA  = "https://gmedia.playstation.com/is/image/SIEPDC/grand-theft-auto-vi-screenshot-"
)

// officialPictures are the publisher's own ones, for games whose usual sources
// only offer thumbnails.
func officialPictures(name string) (cover string, shots []string) {
	switch normalizedGameTitle(name) {
	case "grandtheftautovi", "grandtheftauto6", "gtavi", "gta6":
		// The first one is also the banner of its page.
		for _, n := range []string{"10", "02", "09", "08", "06", "07", "05", "04", "03", "01"} {
			shots = append(shots, playstationGTA+n+"-en-06may25?wid=2560&fmt=jpeg&qlt=90")
		}
		return "https://cms-assets.xboxservices.com/assets/d8/9f/d89fa52b-66cc-4be6-88b0-37be37171381.png?n=GTAVI_Submission_TitledHero_1920x1080_R01.png", shots
	case "thelegendofzeldaocarinaoftime":
		for _, id := range []string{
			"9fb8faf644291a8398e43eadab602842d21c6b80537f71be0462685f52605c51",
			"2e76ea7cb3eb833a0cbe8c9b016b28b3a7ef95838b66c1eaced1c0db7747dd37",
			"0b9ca24526fc399ba297a38fe4ef67307acb15b597520858e7db19b86488810c",
			"d96d5a7a81993f16b80186798e7b2a13e1f02fc01cb168845a8ad55655d47c3d",
			"5a35ca13d17509ef3d469db21d0abb24a1d4c47f5d4fb950da4878b1cd97cab7",
			"67d498d429f20cc080565aa28f14ddd9a996a6e058e7717009389cdce9afd661",
		} {
			shots = append(shots, nintendoOcarina+id)
		}
		return "https://www.nintendo.com/eu/media/images/assets/nintendo_switch_2_games/thelegendofzeldaocarinaoftime/banners/16x9_PDP_NSwitch2_TloZOcarinaOfTime_AnniLogo.jpg", shots
	}
	return "", nil
}

// These servers keep several sizes of each picture and name them in the address.
var sharperAddress = strings.NewReplacer(
	".jpg.240p.jpg", ".jpg.1080p.jpg",
	"/igdb/image/upload/t_screenshot_huge/", "/igdb/image/upload/t_1080p/",
	"/igdb/image/upload/t_screenshot_big/", "/igdb/image/upload/t_1080p/",
	"/igdb/image/upload/t_screenshot_med/", "/igdb/image/upload/t_1080p/",
	"/igdb/image/upload/t_720p/", "/igdb/image/upload/t_1080p/",
	".600x338.jpg", ".1920x1080.jpg",
)

// smallerAddresses are tried when a server lacks the largest size.
func smallerAddresses(target string) []string {
	if base, ok := strings.CutSuffix(target, ".jpg.1080p.jpg"); ok {
		return []string{base + ".jpg.720p.jpg", base + ".jpg.240p.jpg"}
	}
	return nil
}

// sharpGameMetadata points every picture of a game to its best version.
func sharpGameMetadata(name string, m gameMetadata) gameMetadata {
	cover, shots := officialPictures(name)
	if cover == "" {
		cover = sharperAddress.Replace(m.Cover)
	}
	if len(shots) == 0 {
		for _, shot := range m.Screenshots {
			shots = append(shots, sharperAddress.Replace(shot))
		}
	}
	m.Cover, m.Screenshots = cover, uniqueGameplayScreenshots(cover, shots)
	return m
}

//go:build windows

package main

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// ---- Logos of the games ---------------------------------------------------

// searchStoreID returns the Steam number of a title, or nothing.
func searchStoreID(ctx context.Context, name string) (string, error) {
	title := cleanGameTitle(name)
	// The store finds nothing when the punctuation is not the official one.
	plain := strings.Join(strings.FieldsFunc(strings.NewReplacer("'", "", "’", "").Replace(title), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.'
	}), " ")
	for _, term := range []string{title, plain} {
		data, err := catalogReadRetry(ctx, "https://store.steampowered.com/api/storesearch/?term="+url.QueryEscape(term)+"&l=spanish&cc=es")
		if err != nil {
			return "", err
		}
		var result struct {
			Items []struct {
				ID   int
				Name string
			}
		}
		if err := json.Unmarshal(data, &result); err != nil {
			return "", err
		}
		// Prefer the exact title over accepted variations such as subtitles.
		for _, exact := range []bool{true, false} {
			for _, item := range result.Items {
				if normalizedGameTitle(name) == normalizedGameTitle(item.Name) || !exact && sameStoreGameTitle(name, item.Name) {
					return strconv.Itoa(item.ID), nil
				}
			}
		}
		if plain == title {
			break
		}
	}
	return "", nil
}

// steamLogo asks for the address of the logo. Newer games keep it in a folder
// that the store does not reveal; the older ones, in a fixed place.
func steamLogo(ctx context.Context, appID string) string {
	base := "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/" + appID + "/"
	if data, err := catalogReadRetry(ctx, "https://api.steamcmd.net/v1/info/"+appID); err == nil {
		for _, file := range parseSteamLogos(data, appID) {
			if _, err := catalogReadRetry(ctx, base+file); err == nil {
				return base + file
			}
		}
	}
	if _, err := catalogRead(ctx, base+"logo.png"); err == nil {
		return base + "logo.png"
	}
	return ""
}

var steamLogoFile = regexp.MustCompile(`^(?:[0-9a-f]{40}/)?logo[a-z0-9_]*\.png$`)

func parseSteamLogos(data []byte, appID string) []string {
	type images map[string]string
	var result struct {
		Data map[string]struct {
			Common struct {
				Full struct {
					Logo struct {
						Image  images `json:"image"`
						Double images `json:"image2x"`
					} `json:"library_logo"`
				} `json:"library_assets_full"`
			} `json:"common"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &result) != nil {
		return nil
	}
	logo := result.Data[appID].Common.Full.Logo
	var files []string
	for _, set := range []images{logo.Image, logo.Double} {
		for _, language := range []string{"spanish", "english"} {
			if file := set[language]; steamLogoFile.MatchString(file) {
				files = append(files, file)
			}
		}
	}
	return files
}

const wikimediaThumb = "https://thumb.wikimedia.org/wikipedia/commons/thumb/"

const minecraftLogo = wikimediaThumb + "c/cb/Minecraft_Logo-en.svg/960px-Minecraft_Logo-en.svg.png"

// Games that are not on Steam.
var knownLogos = map[string]string{
	"minecraft": minecraftLogo, "minecraftbedrockedition": minecraftLogo, "minecraftjavaedition": minecraftLogo,
	"fortnite":                      wikimediaThumb + "0/0e/FortniteLogo.svg/960px-FortniteLogo.svg.png",
	"grandtheftautovi":              wikimediaThumb + "d/d6/Grand_Theft_Auto_VI_logo_%28with_gradient%29.svg/960px-Grand_Theft_Auto_VI_logo_%28with_gradient%29.svg.png",
	"thelegendofzeldaocarinaoftime": wikimediaThumb + "4/48/The_Legend_of_Zelda_Ocarina_of_Time.svg/960px-The_Legend_of_Zelda_Ocarina_of_Time.svg.png",
	"roblox":                        wikimediaThumb + "8/80/Roblox_Logo_Black.svg/960px-Roblox_Logo_Black.svg.png",
	"fivenightsatfreddysmoviedoom":  "https://upload.wikimedia.org/wikipedia/commons/9/9a/Five_Nights_at_Freddy%27s_Movie_Logo.png",
}

// lookupOtherLogo looks for a game that Steam does not have.
func lookupOtherLogo(ctx context.Context, name string) string {
	if known := knownLogos[normalizedGameTitle(name)]; known != "" {
		return known
	}
	query := url.Values{"action": {"query"}, "format": {"json"}, "generator": {"search"}, "gsrnamespace": {"6"}, "gsrlimit": {"15"},
		"prop": {"imageinfo"}, "iiprop": {"url|size"}, "iiurlwidth": {"960"}, "gsrsearch": {cleanGameTitle(name) + " logo"}}
	data, err := catalogRead(ctx, "https://en.wikipedia.org/w/api.php?"+query.Encode())
	if err != nil {
		return ""
	}
	return parseWikiLogo(data, name)
}

var wikiLogoWords = regexp.MustCompile(`(?i)\.(?:svg|png)$|\([^)]*\)|\b(?:logo|wordmark|video ?game|the game|black|white|colou?r|(?:19|20)\d\d)\b`)

// parseWikiLogo only accepts files named after the game and nothing else.
func parseWikiLogo(data []byte, name string) string {
	var result struct {
		Query struct {
			Pages map[string]struct {
				Title     string `json:"title"`
				ImageInfo []struct {
					Width  int    `json:"width"`
					Height int    `json:"height"`
					Thumb  string `json:"thumburl"`
				} `json:"imageinfo"`
			} `json:"pages"`
		} `json:"query"`
	}
	if json.Unmarshal(data, &result) != nil {
		return ""
	}
	best, bestFile := "", ""
	for _, page := range result.Query.Pages {
		file := strings.TrimPrefix(page.Title, "File:")
		lower := strings.ToLower(file)
		if len(page.ImageInfo) == 0 || !strings.Contains(lower, "logo") && !strings.Contains(lower, "wordmark") || !strings.HasSuffix(lower, ".svg") && !strings.HasSuffix(lower, ".png") {
			continue
		}
		info := page.ImageInfo[0]
		target, _, _ := strings.Cut(info.Thumb, "?")
		if info.Width < info.Height || normalizedGameTitle(wikiLogoWords.ReplaceAllString(file, " ")) != normalizedGameTitle(name) || !allowedArtwork(target) {
			continue
		}
		if best == "" || len(file) < len(bestFile) || len(file) == len(bestFile) && file < bestFile {
			best, bestFile = target, file
		}
	}
	return best
}

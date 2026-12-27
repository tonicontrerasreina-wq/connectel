//go:build windows

package main

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// The shelf needs two pictures per game: the portrait box art for the spine
// and a large landscape capsule for the open book.
type shelfArt struct {
	Portrait string    `json:"portrait,omitempty"`
	Wide     string    `json:"wide,omitempty"`
	Hero     string    `json:"hero,omitempty"`  // Panoramic artwork without a logo.
	Large    string    `json:"large,omitempty"` // The same one at double size.
	Logo     string    `json:"logo,omitempty"`  // Transparent title.
	Version  int       `json:"version,omitempty"`
	Checked  time.Time `json:"checked"`
}

// Raised when a new picture is added, so saved entries are looked up again.
const shelfArtVersion = 4

var shelfArtwork = struct {
	sync.Mutex
	once    sync.Once
	games   map[string]shelfArt
	pending map[string]bool
	retry   map[string]time.Time
}{games: map[string]shelfArt{}, pending: map[string]bool{}, retry: map[string]time.Time{}}

var shelfArtSlots = make(chan struct{}, 3)

func shelfArtPath() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "TelegramFileDownloader", "shelf-artwork.json")
}

func (a shelfArt) fresh(now time.Time) bool {
	if a.Version != shelfArtVersion {
		return false
	}
	if a.Portrait == "" {
		return now.Sub(a.Checked) < 24*time.Hour
	}
	if a.Logo == "" {
		return now.Sub(a.Checked) < 6*time.Hour // Nearly every game has one.
	}
	return now.Sub(a.Checked) < 14*24*time.Hour
}

// gameShelfArt never blocks: it returns what is known and looks for the rest.
func gameShelfArt(game groupedFolder) shelfArt {
	key := normalizedGameTitle(game.Name)
	if key == "" {
		return shelfArt{}
	}
	appID := ""
	var own shelfArt
	for _, variant := range game.Variants {
		if variant.Source == "steam" && appID == "" {
			appID = variant.SourceID
		}
		if variant.Metadata != nil && own.Portrait == "" {
			own.Portrait = variant.Metadata.Portrait
		}
	}
	s := &shelfArtwork
	s.Lock()
	defer s.Unlock()
	s.once.Do(func() {
		if raw, err := os.ReadFile(shelfArtPath()); err == nil {
			_ = json.Unmarshal(raw, &s.games)
		}
		if s.games == nil {
			s.games = map[string]shelfArt{}
		}
	})
	known := s.games[key]
	if !known.fresh(time.Now()) && !s.pending[key] && time.Now().After(s.retry[key]) {
		s.pending[key] = true
		go findShelfArt(key, game.Name, appID)
	}
	if own.Portrait != "" {
		known.Portrait = own.Portrait
	}
	return editedShelfArt(game.gameFolder, known)
}

func findShelfArt(key, name, appID string) {
	shelfArtSlots <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	found, err := lookupShelfArt(ctx, name, appID)
	cancel()
	<-shelfArtSlots
	s := &shelfArtwork
	s.Lock()
	delete(s.pending, key)
	if err != nil {
		s.retry[key] = time.Now().Add(5 * time.Minute)
	} else {
		found.Checked, found.Version = time.Now(), shelfArtVersion
		if found.Logo == "" {
			found.Logo = s.games[key].Logo // One failed answer does not lose it.
		}
		s.games[key] = found
		if raw, err := json.Marshal(s.games); err == nil {
			_ = writeArtworkCache(shelfArtPath(), raw)
		}
	}
	s.Unlock()
	if err == nil && mainHWND != 0 {
		pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
	}
}

// Titles that the store search no longer returns, or that have another name.
var hiddenStoreIDs = map[string]string{
	"rocketleague": "252950", "fallguys": "1097150", "hitman3": "1659040", "eldengring": "1245620", "assassinsscreed4blackflag": "242050",
	"assassinscreed4blackflag": "242050", "grandthefautovenchanced": "3240220", "grandtheftautov": "271590", "grandtheftautovlegacy": "271590",
	"uebs2": "1468720", "uebsii": "1468720", "beamng": "284160", "fireworksmania": "1079260", "lossims4": "1222670",
}

func lookupShelfArt(ctx context.Context, name, appID string) (shelfArt, error) {
	art, err := lookupSteamArt(ctx, name, appID)
	if art.Logo == "" && err == nil {
		art.Logo = lookupOtherLogo(ctx, name)
	}
	return art, err
}

func lookupSteamArt(ctx context.Context, name, appID string) (shelfArt, error) {
	if appID == "" {
		appID = hiddenStoreIDs[strings.ReplaceAll(normalizedGameTitle(name), " ", "")]
	}
	if appID == "" {
		var err error
		if appID, err = searchStoreID(ctx, name); err != nil {
			return shelfArt{}, err
		}
		if appID == "" {
			return shelfArt{}, nil // Not on Steam: a confirmed answer.
		}
	}
	id, err := strconv.ParseUint(appID, 10, 32)
	if err != nil {
		return shelfArt{}, nil
	}
	query, _ := json.Marshal(map[string]any{
		"ids":          []any{map[string]any{"appid": id}},
		"context":      map[string]any{"language": "spanish", "country_code": "ES"},
		"data_request": map[string]any{"include_assets": true},
	})
	data, err := catalogReadRetry(ctx, "https://api.steampowered.com/IStoreBrowseService/GetItems/v1/?input_json="+url.QueryEscape(string(query)))
	if err == nil {
		if art := parseShelfAssets(data); art.Portrait != "" || art.Wide != "" {
			art.Logo = steamLogo(ctx, appID)
			return art, nil
		}
	}
	// Fixed addresses used by every game published before the hashed ones.
	base := "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/" + appID + "/"
	if _, probe := catalogRead(ctx, base+"library_600x900.jpg"); probe != nil {
		return shelfArt{}, err
	}
	return shelfArt{Portrait: base + "library_600x900.jpg", Wide: base + "capsule_616x353.jpg", Hero: base + "library_hero.jpg", Logo: steamLogo(ctx, appID)}, nil
}

func parseShelfAssets(data []byte) shelfArt {
	var result struct {
		Response struct {
			Items []struct {
				Assets map[string]any `json:"assets"`
			} `json:"store_items"`
		} `json:"response"`
	}
	if json.Unmarshal(data, &result) != nil || len(result.Response.Items) == 0 {
		return shelfArt{}
	}
	assets := result.Response.Items[0].Assets
	format, _ := assets["asset_url_format"].(string)
	pick := func(names ...string) string {
		for _, name := range names {
			file, _ := assets[name].(string)
			if file == "" || !strings.Contains(format, "${FILENAME}") {
				continue
			}
			target := "https://shared.akamai.steamstatic.com/store_item_assets/" + strings.TrimPrefix(strings.ReplaceAll(format, "${FILENAME}", file), "/")
			if allowedArtwork(target) {
				return target
			}
		}
		return ""
	}
	return shelfArt{Portrait: pick("library_capsule", "library_capsule_2x"), Wide: pick("main_capsule_2x", "main_capsule"), Hero: pick("library_hero", "library_hero_2x"), Large: pick("library_hero_2x")}
}

// ---- Framing --------------------------------------------------------------

type focusKey struct {
	version       uint64
	width, height int
}

var focusCache = map[focusKey]int{}

// artworkFocus returns the left edge of the most detailed vertical band, where
// titles and characters are. The centre wins between similar bands.
func artworkFocus(bmp *gameBitmap, band int) int {
	if band >= bmp.width {
		return 0
	}
	key := focusKey{bmp.version, band, bmp.height}
	if x, ok := focusCache[key]; ok {
		return x
	}
	detail := make([]float64, bmp.width+1)
	light := func(x, y int) float64 {
		i := (y*bmp.width + x) * 4
		return 0.11*float64(bmp.pixels[i]) + 0.59*float64(bmp.pixels[i+1]) + 0.3*float64(bmp.pixels[i+2])
	}
	step := max(1, bmp.height/160)
	for x := 0; x < bmp.width; x++ {
		sum := 0.0
		if x >= 2 {
			for y := 0; y < bmp.height; y += step {
				sum += math.Abs(light(x, y) - light(x-2, y))
			}
		}
		detail[x+1] = detail[x] + sum
	}
	best, bestScore := 0, -1.0
	room := float64(bmp.width - band)
	for x := 0; x <= bmp.width-band; x++ {
		away := math.Abs(float64(x)-room/2) / math.Max(1, room/2)
		if score := (detail[x+band] - detail[x]) * (1 - 0.35*away); score > bestScore {
			best, bestScore = x, score
		}
	}
	if len(focusCache) > 256 {
		focusCache = map[focusKey]int{}
	}
	focusCache[key] = best
	return best
}

// drawFocusedArtwork fills r with the artwork, keeping its most detailed band.
func drawFocusedArtwork(hdc uintptr, r rect, bmp *gameBitmap) {
	dw, dh := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if bmp == nil || dw <= 0 || dh <= 0 {
		return
	}
	sx, sy, sw, sh := 0, 0, bmp.width, bmp.height
	if sw*dh > sh*dw {
		sw = max(1, sh*dw/dh)
		sx = artworkFocus(bmp, sw)
	} else {
		sh = max(1, sw*dh/dw)
		sy = (bmp.height - sh) / 3
	}
	header := glassBitmapInfo{Size: 40, Width: int32(bmp.width), Height: -int32(bmp.height), Planes: 1, BitCount: 32}
	pSetStretchBltMode.Call(hdc, 4) // HALFTONE averages pixels when reducing.
	pStretchDIBits.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(dw), uintptr(dh), uintptr(sx), uintptr(sy), uintptr(sw), uintptr(sh),
		uintptr(unsafe.Pointer(&bmp.pixels[0])), uintptr(unsafe.Pointer(&header)), 0, srccopy)
}

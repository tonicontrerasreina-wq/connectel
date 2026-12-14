//go:build windows

package main

import (
	"context"
	"encoding/json"
	"html"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var horizontalCovers = struct {
	sync.Mutex
	results   map[string][]string
	attempted map[string]time.Time
}{results: map[string][]string{}, attempted: map[string]time.Time{}}
var bingImageURL = regexp.MustCompile(`"murl"\s*:\s*"(https://[^"\\]+)"`)

func searchHorizontalCovers(g gameFolder) []string {
	key := catalogKey(g)
	horizontalCovers.Lock()
	results := horizontalCovers.results[key]
	if time.Since(horizontalCovers.attempted[key]) > 30*time.Minute {
		horizontalCovers.attempted[key] = time.Now()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			query := cleanGameTitle(g.Name) + " game horizontal banner cover"
			data, err := catalogRead(ctx, "https://www.google.com/search?tbm=isch&tbs=iar:w&q="+url.QueryEscape(query))
			var found []string
			if err == nil {
				page := strings.ReplaceAll(html.UnescapeString(string(data)), "\\u003d", "=")
				seen := map[string]bool{}
				for _, target := range googleImageURL.FindAllString(page, 16) {
					if !seen[target] && allowedArtwork(target) {
						seen[target] = true
						found = append(found, target)
					}
					if len(found) >= 8 {
						break
					}
				}
			}
			// Google may return a consent page without image URLs. Bing's image
			// results provide full-size source URLs, so use them as a fallback.
			if len(found) == 0 {
				data, err = catalogRead(ctx, "https://www.bing.com/images/search?q="+url.QueryEscape(query))
				if err == nil {
					page := html.UnescapeString(string(data))
					seen := map[string]bool{}
					for _, match := range bingImageURL.FindAllStringSubmatch(page, 24) {
						target := match[1]
						if !seen[target] && allowedArtwork(target) {
							seen[target] = true
							found = append(found, target)
						}
						if len(found) >= 8 {
							break
						}
					}
				}
			}
			horizontalCovers.Lock()
			horizontalCovers.results[key] = found
			horizontalCovers.Unlock()
			pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
		}()
	}
	horizontalCovers.Unlock()
	return results
}

var historicalCovers = struct {
	sync.RWMutex
	once      sync.Once
	byTitle   map[string][]string
	attempted map[string]bool
}{byTitle: make(map[string][]string), attempted: make(map[string]bool)}

var officialCoverSearchSlots = make(chan struct{}, 2)

func requestOfficialHorizontalCover(name string) {
	key := normalizedGameTitle(name)
	if key == "" {
		return
	}
	historicalCovers.Lock()
	if historicalCovers.attempted[key] || len(historicalCovers.byTitle[key]) != 0 {
		historicalCovers.Unlock()
		return
	}
	historicalCovers.attempted[key] = true
	historicalCovers.Unlock()
	go func() {
		select {
		case officialCoverSearchSlots <- struct{}{}:
			defer func() { <-officialCoverSearchSlots }()
		case <-time.After(15 * time.Second):
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		endpoint := "https://store.steampowered.com/api/storesearch/?term=" + url.QueryEscape(cleanGameTitle(name)) + "&l=spanish&cc=es"
		data, err := catalogRead(ctx, endpoint)
		if err != nil {
			return
		}
		var result struct {
			Items []struct {
				ID   int
				Name string
			}
		}
		if json.Unmarshal(data, &result) != nil {
			return
		}
		for _, item := range result.Items {
			if !sameStoreGameTitle(name, item.Name) {
				continue
			}
			store, err := steamMetadata(ctx, strconv.Itoa(item.ID))
			if err != nil || !sameStoreGameTitle(name, store.Title) || !isStoreCover(store.Cover) {
				continue
			}
			historicalCovers.Lock()
			historicalCovers.byTitle[key] = append(historicalCovers.byTitle[key], store.Cover)
			historicalCovers.Unlock()
			if mainHWND != 0 {
				pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
			}
			return
		}
	}()
}

// Old catalog records can contain a horizontal store cover even when the
// newest metadata picked a portrait image. Build the index off the UI thread.
func loadHistoricalCovers() {
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "TelegramFileDownloader", "artwork")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	byTitle := make(map[string][]string)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var m gameMetadata
		if json.Unmarshal(data, &m) != nil || m.Source != "Steam" || m.Title == "" || !isStoreCover(m.Cover) {
			continue
		}
		key := normalizedGameTitle(m.Title)
		byTitle[key] = append(byTitle[key], m.Cover)
	}
	historicalCovers.Lock()
	for key, covers := range historicalCovers.byTitle {
		byTitle[key] = append(byTitle[key], covers...)
	}
	historicalCovers.byTitle = byTitle
	historicalCovers.Unlock()
	if mainHWND != 0 {
		pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
	}
}

func isStoreCover(target string) bool {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	path := strings.ToLower(u.Path)
	return (host == "shared.akamai.steamstatic.com" || host == "cdn.akamai.steamstatic.com" || host == "cdn.cloudflare.steamstatic.com") &&
		strings.Contains(path, "/steam/apps/") && strings.HasSuffix(path, "/header.jpg")
}

// Fraction of a cover retained when it is cropped to fill the card.
func coverVisibleFraction(imageW, imageH, frameW, frameH int) float64 {
	if imageW <= 0 || imageH <= 0 || frameW <= 0 || frameH <= 0 {
		return 0
	}
	imageAspect := float64(imageW) / float64(imageH)
	frameAspect := float64(frameW) / float64(frameH)
	if imageAspect > frameAspect {
		return frameAspect / imageAspect
	}
	return imageAspect / frameAspect
}

// Small aspect-ratio differences are safer to fit without cropping: logos
// near the edge must remain legible. Portrait art needs another cover instead.
func coverCanFitWithoutCropping(target string, w, h int) bool {
	bmp := getArtwork(target)
	return bmp != nil && shouldStretchCover(bmp.width, bmp.height, w, h)
}

func shouldStretchCover(imageW, imageH, frameW, frameH int) bool {
	return coverVisibleFraction(imageW, imageH, frameW, frameH) >= 0.84
}

// Keep screenshots in the detail gallery. Only substitute a store cover with
// the same exact normalized title when the current cover loses much of its art.
func cardGameCover(g gameFolder, w, h int) string {
	target := gameCover(g)
	if w <= 0 || h <= 0 {
		return target
	}
	var bmp *gameBitmap
	if target != "" {
		bmp = getArtwork(target)
	}
	if target != "" && bmp == nil {
		return target
	}
	if bmp != nil && coverVisibleFraction(bmp.width, bmp.height, w, h) >= 0.72 {
		return target
	}
	historicalCovers.once.Do(func() { go loadHistoricalCovers() })
	historicalCovers.RLock()
	candidates := append([]string(nil), historicalCovers.byTitle[normalizedGameTitle(g.Name)]...)
	if len(candidates) == 0 {
		for title, covers := range historicalCovers.byTitle {
			if sameStoreGameTitle(g.Name, title) {
				candidates = append(candidates, covers...)
			}
		}
	}
	historicalCovers.RUnlock()
	best, bestScore := target, 0.0
	if bmp != nil {
		bestScore = coverVisibleFraction(bmp.width, bmp.height, w, h)
	}
	for _, candidate := range candidates {
		if candidate == target {
			continue
		}
		other := getArtwork(candidate)
		if other == nil {
			continue
		}
		score := coverVisibleFraction(other.width, other.height, w, h)
		if score > bestScore+0.12 {
			best, bestScore = candidate, score
		}
	}
	if bestScore < 0.72 {
		requestOfficialHorizontalCover(g.Name)
	}
	return best
}

func groupedCardCover(group groupedFolder, w, h int) string {
	fallback := ""
	for _, variant := range group.Variants {
		target := cardGameCover(variant, w, h)
		if target == "" {
			continue
		}
		if fallback == "" {
			fallback = target
		}
		if getArtwork(target) != nil {
			return target
		}
	}
	return fallback
}

type staticGameCard struct {
	surface *glassSurface
	hover   *glassSurface
	game    groupedFolder
	cover   uint64
	url     string
}

var staticGameCards = map[string]staticGameCard{}
var paintingStaticCard bool

type cardHoverAnimation struct {
	from, target float64
	started      time.Time
}

var cardHoverAnimations = map[string]cardHoverAnimation{}
const cardHoverGrowth = 0.06
var activeCardBounds rect
var activeCardLevel float64
var activeCardAnimations bool

func activateCardButtons(game gameFolder, bounds rect) {
	if sortMenuCoversPointer() {
		activeCardBounds, activeCardLevel = rect{}, 0
		activeCardAnimations = false
		return
	}
	activeCardBounds = bounds
	state := cardHoverAnimations[catalogKey(game)]
	t := math.Min(1, math.Max(0, time.Since(state.started).Seconds()/0.20))
	t = 1 - math.Pow(1-t, 3)
	activeCardLevel = state.from + (state.target-state.from)*t
	_, animations := wheelPreferences(0)
	activeCardAnimations = animations
	if !animations {
		activeCardLevel = 0
	}
}
func scaleCardButton(r rect) rect {
	if activeCardBounds == (rect{}) || !activeCardAnimations {
		return r
	}
	level := activeCardLevel
	if inRect(int(glassMouse.X), int(glassMouse.Y), r) {
		level = 1
	}
	// When leaving a button for its own card, keep the button at the
	// enlarged size until the card catches up, instead of shrinking it first.
	if r == glassPrevious && inRect(int(glassMouse.X), int(glassMouse.Y), activeCardBounds) && time.Since(glassChanged) < 200*time.Millisecond {
		level = 1
	}
	if level <= 0 {
		return r
	}
	scale := 1 + cardHoverGrowth*level
	cx := float64(activeCardBounds.Left+activeCardBounds.Right) / 2
	cy := float64(activeCardBounds.Top+activeCardBounds.Bottom) / 2
	return rect{int32(math.Round(cx + (float64(r.Left)-cx)*scale)), int32(math.Round(cy + (float64(r.Top)-cy)*scale)), int32(math.Round(cx + (float64(r.Right)-cx)*scale)), int32(math.Round(cy + (float64(r.Bottom)-cy)*scale))}
}

func cardHoverValue(key string, hovered bool) float64 {
	state := cardHoverAnimations[key]
	now := time.Now()
	progress := math.Min(1, now.Sub(state.started).Seconds()/0.20)
	if progress < 0 {
		progress = 0
	}
	progress = 1 - math.Pow(1-progress, 3)
	value := state.from + (state.target-state.from)*progress
	want := 0.0
	if hovered {
		want = 1
	}
	if state.target != want {
		state = cardHoverAnimation{from: value, target: want, started: now}
		cardHoverAnimations[key] = state
	}
	return value
}

func drawCachedGameCard(hdc uintptr, bounds rect, game groupedFolder) {
	for _, variant := range game.Variants {
		requestGameMetadata(variant)
	}
	target := groupedCardCover(game, int(bounds.Right-bounds.Left)-4, 138)
	art := bitmapVersion(getArtwork(target))
	key := catalogKey(game.gameFolder)
	w, h := int(bounds.Right-bounds.Left), int(bounds.Bottom-bounds.Top)
	if w <= 0 || h <= 0 {
		return
	}
	entry := staticGameCards[key]
	if entry.surface == nil || entry.surface.width != w || entry.surface.height != h ||
		entry.url != target || entry.cover != art || !reflect.DeepEqual(entry.game, game) {
		if len(staticGameCards) >= 96 && entry.surface == nil {
			for oldKey, old := range staticGameCards {
				old.surface.close()
				old.hover.close()
				delete(staticGameCards, oldKey)
				delete(cardHoverAnimations, oldKey)
				break
			}
		}
		entry.surface.close()
		entry.hover.close()
		delete(staticGameCards, key)
		surface := makeGlassSurface(w, h, nil)
		if surface == nil {
			drawGameFolderCard(hdc, bounds, game)
			return
		}
		local := rect{0, 0, int32(w), int32(h)}
		fill(surface.dc, local, cBG)
		paintingStaticCard = true
		drawGameFolderCard(surface.dc, local, game)
		paintingStaticCard = false
		maskRoundedSurface(surface, 24)
		entry = staticGameCard{surface: surface, game: game, url: target, cover: art}
		staticGameCards[key] = entry
	}
	level := 0.0
	buttonArea := rect{bounds.Left + 12, bounds.Bottom - 48, bounds.Right - 12, bounds.Bottom - 10}
	if game.ActionRows > 0 {
		buttonArea.Top = bounds.Bottom - 10 - int32(game.ActionRows*38)
	}
	hovered := !sortMenuCoversPointer() && inRect(int(glassMouse.X), int(glassMouse.Y), bounds) && !inRect(int(glassMouse.X), int(glassMouse.Y), buttonArea)
	level = cardHoverValue(key, hovered)
	if sortMenuCoversPointer() {
		level = 0
	}
	if level > 0 {
		_, animations := wheelPreferences(0)
		if !animations {
			level = 0
		}
	}
	display := bounds
	if level > 0 {
		dx, dy := int32(math.Round(float64(w)*cardHoverGrowth*level/2)), int32(math.Round(float64(h)*cardHoverGrowth*level/2))
		display.Left -= dx
		display.Right += dx
		display.Top -= dy
		display.Bottom += dy
	}
	cardSurface := entry.surface
	if level > 0 {
		if entry.hover == nil {
			// Only animated cards need the high-resolution raster. Bound this
			// cache so browsing many games cannot retain unbounded VRAM/RAM.
			hoverCount := 0
			for _, old := range staticGameCards {
				if old.hover != nil {
					hoverCount++
				}
			}
			if hoverCount >= 16 {
				for oldKey, old := range staticGameCards {
					if oldKey != key && old.hover != nil {
						old.hover.close()
						old.hover = nil
						staticGameCards[oldKey] = old
						break
					}
				}
			}
			const resolution = 2
			hover := makeGlassSurface(w*resolution, h*resolution, nil)
			if hover != nil {
				local := rect{0, 0, int32(w * resolution), int32(h * resolution)}
				fill(hover.dc, local, cBG)
				paintingStaticCard = true
				drawGameFolderCardScaled(hover.dc, local, game, resolution)
				paintingStaticCard = false
				maskRoundedSurface(hover, 24*resolution)
				entry.hover = hover
				staticGameCards[key] = entry
			}
		}
		if entry.hover != nil {
			cardSurface = entry.hover
		}
	}
	blendOpaqueCard(hdc, display, cardSurface)
	// Draw the outline last, above the cover and the cached rounded mask, so
	// all four edges remain continuous even when artwork reaches the top.
	border := glassMix(cLine, cText, 0.12+0.25*cachedHoverLevel(level))
	strokeRound(hdc, display, border, 1, 24)
}

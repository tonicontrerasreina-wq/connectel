//go:build windows

package main

import (
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// The shelf shows games that are not on this PC yet as book spines. One of
// them is open and carries the same actions as its library card.

const (
	shelfHeight    = 340
	shelfGap       = 8
	shelfTitle     = 46
	shelfBlock     = shelfTitle + shelfHeight + 96 // Heading, shelf, ledge and the heading below it.
	shelfAnimation = 200 * time.Millisecond
	shelfRadius    = 24
	shelfGrowth    = 0.07 // Of a closed book under the pointer.
)

var (
	cAction = rgb(77, 93, 255)  // Primary buttons.
	cSignal = rgb(255, 79, 139) // Downloads only.

	fontHero   uintptr
	fontBig    uintptr
	fontMid    uintptr
	fontRead   uintptr // Paragraphs of the game page.
	fontSpine  uintptr // Rotated 90 degrees, read from bottom to top.
	fontSpine2 uintptr // The same at cardZoomDetail times its size.
)

func createDisplayFonts() {
	// Bahnschrift ships with Windows 10 and 11.
	face := uintptr(unsafe.Pointer(utf16("Bahnschrift")))
	font := func(size, weight int, angle uintptr) uintptr {
		h, _, _ := pCreateFontW.Call(^uintptr(size-1), 0, angle, angle, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, face)
		return h
	}
	fontTitle = font(24, 700, 0)
	fontHero = font(34, 700, 0)
	fontBig = font(68, 700, 0)
	fontMid = font(46, 700, 0)
	fontRead, _, _ = pCreateFontW.Call(^uintptr(16), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16("Segoe UI Variable Text"))))
	fontSpine, fontSpine2 = font(18, 600, 900), font(18*cardZoomDetail, 600, 900)
}

// ---- Ambient colour -------------------------------------------------------

var ambient struct {
	target  string // Artwork requested by the current screen.
	painted string
	version uint64
}

// ambientPixels spreads the blurred cover over the top of the window and fades
// it into the background. Bright covers are limited so text keeps its contrast.
func ambientPixels(soft *gameBitmap, w, h int) []byte {
	pixels := make([]byte, w*h*4)
	base := [3]float64{18, 10, 8} // BGR of the dark background.
	for y := 0; y < h; y++ {
		fy := float64(y) / float64(h)
		fade := math.Max(0, 1-fy/0.85)
		fade *= fade * 0.36
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			var c [3]float64
			if soft != nil {
				s := (y*soft.height/h*soft.width + x*soft.width/w) * 4
				for k := range c {
					c[k] = float64(soft.pixels[s+k])
				}
			} else {
				c = [3]float64{190, 80, 62}
			}
			light := 0.11*c[0] + 0.59*c[1] + 0.3*c[2]
			limit := math.Min(1, 115/math.Max(1, light))
			for k := range c {
				pixels[i+k] = byte(math.Min(255, base[k]+c[k]*limit*fade))
			}
			pixels[i+3] = 255
		}
	}
	return pixels
}

// refreshAmbient runs before the background is painted. Until the new cover is
// decoded the previous colour stays, so the window never flashes.
func refreshAmbient() {
	bmp := (*gameBitmap)(nil)
	if ambient.target != "" {
		if bmp = getArtwork(ambient.target); bmp == nil || bmp.frosted == nil {
			return
		}
	}
	version := bitmapVersion(bmp)
	if glassBackdrop != nil && ambient.painted == ambient.target && ambient.version == version {
		return
	}
	var soft *gameBitmap
	if bmp != nil {
		soft = bmp.frosted
	}
	const w, h = 480, 320
	next := makeGlassSurface(w, h, ambientPixels(soft, w, h))
	if next == nil {
		return
	}
	glassBackdrop.close()
	scaledBackdrop.close()
	glassBackdrop, scaledBackdrop = next, nil
	ambient.painted, ambient.version = ambient.target, version
}

// ---- Gradients ------------------------------------------------------------

var shadeTiles = map[string]*glassSurface{}

func shadeTile(kind string) *glassSurface {
	if s := shadeTiles[kind]; s != nil {
		return s
	}
	const n = 256
	w, h := 4, n
	if kind == "left" || kind == "edge" || kind == "ledge" {
		w, h = n, 4
	}
	pixels := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			t := float64(max(x*b2i(w == n), y*b2i(h == n))) / (n - 1)
			r, g, b, a := 8.0, 10.0, 18.0, 0.0
			switch kind {
			case "open":
				a = 0.93 * smoothstep((t-0.28)/0.56)
			case "actions": // Keeps the logo inside large capsules visible.
				a = 0.94 * smoothstep((t-0.5)/0.28)
			case "edge":
				a = 0.8 * (1 - smoothstep(t/0.62))
			case "foot":
				a = 0.75 * smoothstep((t-0.74)/0.24)
			case "left":
				a = 0.86 * (1 - smoothstep(t/0.75))
			case "ledge":
				r, g, b = 77+98*t, 93+107*t, 255
				a = 1 - 0.85*t
			}
			i := (y*w + x) * 4
			pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(b*a), byte(g*a), byte(r*a), byte(255*a)
		}
	}
	s := makeGlassSurface(w, h, pixels)
	if s != nil {
		shadeTiles[kind] = s
	}
	return s
}

func b2i(v bool) int {
	if v {
		return 1
	}
	return 0
}

func smoothstep(t float64) float64 {
	t = math.Max(0, math.Min(1, t))
	return t * t * (3 - 2*t)
}

// ---- Shelf ----------------------------------------------------------------

type shelfCover struct {
	surface *glassSurface
	target  string
	version uint64
	used    time.Time
}

type shelfBook struct {
	surface *glassSurface
	big     *glassSurface // At cardZoomDetail times its size, once it grows.
	sign    string
}

func (b shelfBook) close() {
	b.surface.close()
	b.big.close()
}

var shelf struct {
	selected, previous string
	changed            time.Time
	covers             map[string]shelfCover
	books              map[string]shelfBook

	source  *cachedCardActions // Identity of the cached library view.
	length  int
	ordered []cachedCardActions
	sorted  time.Time

	seed string          // Changes every time others are asked for.
	seen map[string]bool // Already shown; they return when there are no more.

	refreshed time.Time
}

func disposeShelf() {
	for _, c := range shelf.covers {
		c.surface.close()
	}
	for _, b := range shelf.books {
		b.close()
	}
	for _, s := range shadeTiles {
		s.close()
	}
	shelf.covers, shelf.books, shadeTiles = nil, nil, map[string]*glassSurface{}
	downloadHero.surface.close()
	downloadHero.surface = nil
}

func showsShelf(filter, query string, games int) bool {
	return !remotePolicyNow().Screens.HideShelf && !vaultPrefs.GridView && query == "" && filter != "downloads" && filter != filterHidden && games >= 3
}

// discoverable tells whether a game can be obtained but is not on this PC yet.
// Titles in moving are being downloaded or have just been.
func discoverable(card cachedCardActions, moving map[string]bool) bool {
	g := card.game
	if g.Installing || g.LocalPlay != "" || len(card.installed) > 0 || len(card.installing) > 0 || groupedGameInstalled(g) {
		return false
	}
	available := false
	for _, variant := range append([]gameFolder{card.telegram}, g.Variants...) {
		if variant.Source != "telegram" {
			if variant.Installing {
				return false
			}
			available = available || variant.Installed != nil
			continue
		}
		if localFiles(variant) != (localGameFiles{}) || moving[normalizedGameTitle(variant.Name)] {
			return false
		}
		available = available || variant.FileCount > 0
	}
	return available
}

func titlesOnTheirWay() map[string]bool {
	moving := map[string]bool{}
	ns.RLock()
	defer ns.RUnlock()
	for _, job := range ns.Jobs {
		if job.Game != "" && job.Status != "error" && job.Status != "cancelled" {
			moving[normalizedGameTitle(job.Game)] = true
		}
	}
	return moving
}

// shelfGames are the ones to discover: not on this PC, never played first, one
// of each platform in turn. The choice changes every day and on request.
func shelfGames(view []cachedCardActions) []cachedCardActions {
	if len(view) == 0 {
		return nil
	}
	if shelf.source == &view[0] && shelf.length == len(view) && time.Since(shelf.sorted) < 5*time.Second {
		return shelf.ordered
	}
	ordered := discoverGames(view, titlesOnTheirWay(), time.Now().Format("2006-01-02")+shelf.seed, shelf.seen, 24)
	shelf.source, shelf.length, shelf.ordered, shelf.sorted = &view[0], len(view), ordered, time.Now()
	return ordered
}

// refreshShelf brings other games at random, before repeating any.
func refreshShelf() {
	if shelf.seen == nil {
		shelf.seen = map[string]bool{}
	}
	repeated := false
	for _, key := range libraryNav.shelf {
		repeated = repeated || shelf.seen[key]
	}
	if repeated {
		clear(shelf.seen) // All of them have been shown.
	}
	for _, key := range libraryNav.shelf {
		shelf.seen[key] = true
	}
	shelf.seed = strconv.FormatInt(time.Now().UnixNano(), 36)
	shelf.source, shelf.selected, shelf.previous = nil, "", ""
	shelf.refreshed = time.Now()
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func discoverGames(view []cachedCardActions, moving map[string]bool, seed string, seen map[string]bool, limit int) []cachedCardActions {
	return shuffledGames(view, seed, seen, limit, func(card cachedCardActions) bool { return discoverable(card, moving) })
}

func shuffledGames(view []cachedCardActions, seed string, seen map[string]bool, limit int, wanted func(cachedCardActions) bool) []cachedCardActions {
	type ranked struct {
		card         cachedCardActions
		seen, played bool
		turn         int // Position among the games of its platform.
		order        uint32
	}
	var items []ranked
	for _, card := range view {
		if wanted(card) {
			key := catalogKey(card.game.gameFolder)
			hash := fnv.New32a()
			hash.Write([]byte(key + "|" + seed))
			items = append(items, ranked{card: card, seen: seen[key], played: groupedGameLastPlayed(card.game) > 0, order: mixBits(hash.Sum32())})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].seen != items[j].seen {
			return !items[i].seen
		}
		if items[i].played != items[j].played {
			return !items[i].played
		}
		return items[i].order < items[j].order
	})
	type group struct {
		source string
		seen   bool
	}
	turns := map[group]int{}
	for i := range items {
		g := group{items[i].card.game.Source, items[i].seen}
		items[i].turn = turns[g]
		turns[g]++
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].seen != items[j].seen {
			return !items[i].seen
		}
		return items[i].turn < items[j].turn
	})
	ordered := make([]cachedCardActions, 0, min(limit, len(items)))
	for _, item := range items[:min(limit, len(items))] {
		ordered = append(ordered, item.card)
	}
	return ordered
}

// mixBits spreads the last letters of the seed over the whole number.
func mixBits(v uint32) uint32 {
	v ^= v >> 16
	v *= 0x85ebca6b
	v ^= v >> 13
	v *= 0xc2b2ae35
	return v ^ v>>16
}

// shelfLayout fills the row exactly: the spines share what the open book leaves.
func shelfLayout(available, games int) (count, open, spine int) {
	open = max(420, min(600, available*30/100))
	width := 104
	if available < 1300 {
		width = 84
	}
	count = max(1, min(games, (available-open)/(width+shelfGap)+1))
	if count == 1 {
		return 1, min(640, available), width
	}
	spine = min(150, (available-open)/(count-1)-shelfGap)
	return count, min(680, available-(count-1)*(spine+shelfGap)), spine
}

func fileCountLabel(count int) string {
	if count == 1 {
		return "1 archivo"
	}
	return fmt.Sprintf("%d archivos", count)
}

func pickShelfGame(key string) {
	if key == shelf.selected {
		return
	}
	shelf.previous, shelf.selected, shelf.changed = shelf.selected, key, time.Now()
	if _, animate := wheelPreferences(0); !animate {
		shelf.changed = time.Time{}
	} else {
		glassChanged = time.Now()
		glassAnimating = true
		pSetTimer.Call(mainHWND, glassAnimationTimer, wheelFrameInterval(mainHWND), 0)
	}
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func shelfCoverSurface(key string, game groupedFolder, w int) (*glassSurface, uint64, string) {
	target := groupedCardCover(game, w, shelfHeight)
	// The large capsule replaces the small store header once it is ready.
	if wide := gameShelfArt(game).Wide; wide != "" && getArtwork(wide) != nil {
		target = wide
	}
	version := bitmapVersion(getArtwork(target))
	entry, found := shelf.covers[key]
	if found && entry.surface.width == w && entry.target == target && entry.version == version {
		entry.used = time.Now()
		shelf.covers[key] = entry
		return entry.surface, version, target
	}
	s := makeGlassSurface(w, shelfHeight, nil)
	if s == nil {
		return nil, version, target
	}
	all := rect{0, 0, int32(w), shelfHeight}
	fill(s.dc, all, cPanel2)
	if !drawArtwork(s.dc, all, target, false) {
		drawPlaceholderCover(s.dc, all, game.Name, game.Source, false)
	}
	if shelf.covers == nil {
		shelf.covers = map[string]shelfCover{}
	}
	if found {
		entry.surface.close()
	} else if len(shelf.covers) >= 40 {
		oldest := ""
		for k, c := range shelf.covers {
			if oldest == "" || c.used.Before(shelf.covers[oldest].used) {
				oldest = k
			}
		}
		shelf.covers[oldest].surface.close()
		delete(shelf.covers, oldest)
	}
	shelf.covers[key] = shelfCover{s, target, version, time.Now()}
	return s, version, target
}

func textWidth(hdc uintptr, value string, font uintptr) int {
	hdc = measureDC(hdc)
	u, _ := syscall.UTF16FromString(value)
	if len(u) <= 1 {
		return 0
	}
	var size cardTextExtent
	old, _, _ := pSelectObject.Call(hdc, font)
	gdi32.NewProc("GetTextExtentPoint32W").Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&size)))
	pSelectObject.Call(hdc, old)
	return int(size.Width)
}

// spineText draws upwards with its end near the top of the spine.
func spineText(hdc uintptr, title string, x, top, room, scale int) {
	runes := []rune(title)
	label := title
	for len(runes) > 1 && textWidth(hdc, label, fontSpine) > room {
		runes = runes[:len(runes)-1]
		label = string(runes) + "…"
	}
	u, _ := syscall.UTF16FromString(label)
	if len(u) <= 1 {
		return
	}
	y := (top + textWidth(hdc, label, fontSpine)) * scale
	x *= scale
	font, advances := fontSpine, uintptr(0)
	if scale > 1 {
		// Each letter keeps the place it has at rest.
		plain, _, _ := pSelectObject.Call(hdc, fontSpine)
		ends := make([]int32, len(u)-1)
		var size cardTextExtent
		pTextExtents.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(ends)), 0, 0, uintptr(unsafe.Pointer(&ends[0])), uintptr(unsafe.Pointer(&size)))
		pSelectObject.Call(hdc, plain)
		for i := len(ends) - 1; i >= 0; i-- {
			if i > 0 {
				ends[i] -= ends[i-1]
			}
			ends[i] *= int32(scale)
		}
		font, advances = smoothFont(fontSpine2), uintptr(unsafe.Pointer(&ends[0]))
	}
	old, _, _ := pSelectObject.Call(hdc, font)
	pSetBkMode.Call(hdc, transparent)
	for _, layer := range []struct {
		d     int
		color uintptr
	}{{1, rgb(4, 5, 10)}, {0, rgb(255, 255, 255)}} {
		pSetTextColor.Call(hdc, layer.color)
		pExtTextOut.Call(hdc, uintptr(x+layer.d*scale), uintptr(y+layer.d*scale), 0, 0, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), advances)
	}
	pSelectObject.Call(hdc, old)
}

func shelfStatus(card cachedCardActions) string {
	g := card.game
	if groupedGameInstalled(g) {
		minutes, known := groupedGamePlaytime(g)
		if known && minutes >= 60 {
			return fmt.Sprintf("Instalado · %d h jugadas", int(minutes/60))
		}
		if known && minutes >= 1 {
			return fmt.Sprintf("Instalado · %d min jugados", int(minutes))
		}
		return "Instalado"
	}
	if card.telegram.Source == "telegram" && card.telegram.FileCount > 0 {
		return fileCountLabel(card.telegram.FileCount) + " · " + humanSize(card.telegram.TotalSize)
	}
	if g.Installing {
		return installProgressLabel(g.gameFolder)
	}
	return "En tu biblioteca"
}

// spineArtwork prefers the panoramic artwork, which carries no logo under the
// title. Without it, the box art or the sharpest landscape cover.
func spineArtwork(game groupedFolder) (bmp *gameBitmap, clean bool) {
	art := gameShelfArt(game)
	if art.Hero != "" {
		if bmp := spineHero(art.Hero); bmp != nil {
			return bmp, true
		}
		if !artworkFailed(art.Hero) {
			return nil, true // On its way.
		}
	}
	if art.Portrait != "" {
		if bmp := getArtwork(art.Portrait); bmp != nil {
			return bmp, false
		}
	}
	return getArtwork(groupedCardCover(game, 540, shelfHeight)), false
}

// fadeTop makes the first rows gradually transparent (premultiplied alpha).
func fadeTop(pixels []byte, w, h, rows int) {
	for y := 0; y < h; y++ {
		alpha := 255
		if y < rows {
			alpha = int(255 * smoothstep(float64(y)/float64(rows)))
		}
		for i := y * w * 4; i < (y+1)*w*4; i += 4 {
			for c := 0; c < 3; c++ {
				pixels[i+c] = byte(int(pixels[i+c]) * alpha / 255)
			}
			pixels[i+3] = byte(alpha)
		}
	}
}

// spineBand is where the title goes: covers, which carry their own logo, start
// after it and melt into their blurred colours.
const spineBand = 38

// paintSpine paints a closed book at one or more times its size.
func paintSpine(hdc uintptr, w, scale int, game groupedFolder, title string, bmp *gameBitmap, clean bool) {
	drawSpineArtwork(hdc, w, scale, game, bmp, clean)
	spineText(hdc, title, 9, 16, shelfHeight-76, scale)
	s := int32(scale)
	drawProviderIcon(hdc, rect{7 * s, (shelfHeight - 38) * s, 31 * s, (shelfHeight - 14) * s}, game.Source)
}

func drawSpineArtwork(hdc uintptr, w, scale int, game groupedFolder, bmp *gameBitmap, clean bool) {
	all := rect{0, 0, int32(w * scale), int32(shelfHeight * scale)}
	switch {
	case bmp == nil:
		drawPlaceholderCover(hdc, all, game.Name, game.Source, false)
	case clean:
		drawSpineLabel(hdc, all, bmp, spineHeroHeight*scale)
	default:
		drawSpineCover(hdc, w, scale, bmp)
	}
	glassBlend(hdc, all, shadeTile("edge"), 255)
	if bmp == nil || clean {
		glassBlend(hdc, all, shadeTile("foot"), 255)
	}
}

func drawSpineCover(hdc uintptr, w, scale int, bmp *gameBitmap) {
	w *= scale
	height := shelfHeight * scale
	all := rect{0, 0, int32(w), int32(height)}
	fill(hdc, all, glassMix(rgb(8, 10, 18), artworkAccent(bmp), 0.3))
	if bmp.frosted != nil {
		drawFocusedArtwork(hdc, all, bmp.frosted)
	}
	start, melt := (spineBand-14)*scale, 34*scale
	pw := w - start
	picture := makeGlassSurface(pw, height, nil)
	if picture == nil {
		return
	}
	defer picture.close()
	area := rect{0, 0, int32(pw), int32(height)}
	if bmp.width <= bmp.height {
		drawFocusedArtwork(picture.dc, area, bmp)
	} else {
		drawSpineLabel(picture.dc, area, bmp, pw*17/10)
	}
	pGdiFlush.Call()
	fadeLeft(unsafe.Slice((*byte)(unsafe.Pointer(picture.bits)), pw*height*4), pw, height, melt)
	glassBlend(hdc, rect{int32(start), 0, int32(w), int32(height)}, picture, 255)
}

// fadeLeft makes the first columns gradually transparent (premultiplied alpha).
func fadeLeft(pixels []byte, w, h, columns int) {
	for x := 0; x < w; x++ {
		alpha := 255
		if x < columns {
			alpha = int(255 * smoothstep(float64(x)/float64(columns)))
		}
		for i := x * 4; i < w*h*4; i += w * 4 {
			for c := 0; c < 3; c++ {
				pixels[i+c] = byte(int(pixels[i+c]) * alpha / 255)
			}
			pixels[i+3] = byte(alpha)
		}
	}
}

// drawSpineLabel sets the most recognisable part of a landscape picture, sharp,
// at the bottom of the spine and lets it melt into its own blurred colours.
func drawSpineLabel(hdc uintptr, r rect, bmp *gameBitmap, height int) {
	if bmp.frosted != nil {
		drawFocusedArtwork(hdc, r, bmp.frosted)
	}
	w := int(r.Right - r.Left)
	label := makeGlassSurface(w, height, nil)
	if label == nil {
		return
	}
	defer label.close()
	drawFocusedArtwork(label.dc, rect{0, 0, int32(w), int32(height)}, bmp)
	pGdiFlush.Call()
	fadeTop(unsafe.Slice((*byte)(unsafe.Pointer(label.bits)), w*height*4), w, height, height/3)
	glassBlend(hdc, rect{r.Left, r.Bottom - int32(height), r.Right, r.Bottom}, label, 255)
}

// grownBook is where a book goes when it grows: mostly upwards, as if it were
// being taken out of the shelf.
func grownBook(r rect, growth float64) (left, top, width, height float64) {
	w, h := float64(r.Right-r.Left), float64(r.Bottom-r.Top)
	width, height = w*(1+shelfGrowth*growth), h*(1+shelfGrowth*growth)
	return float64(r.Left) - (width-w)/2, float64(r.Top) - (height-h)*0.62, width, height
}

// drawGrownBook paints a closed book under the pointer and tells whether it could.
func drawGrownBook(hdc uintptr, r rect, book *glassSurface, growth float64, border uintptr) bool {
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if !prepareZoom(w, h) {
		return false
	}
	z := &cardZoom
	pBitBlt.Call(z.work.dc, 0, 0, uintptr(z.work.width), uintptr(z.work.height), book.dc, 0, 0, srccopy)
	paintEnlarged(r, func(dc uintptr) { strokeRound(dc, r, border, 1, shelfRadius) })
	maskRoundedSurface(z.work, shelfRadius*cardZoomDetail)
	left, top, width, height := grownBook(r, growth)
	return drawReduced(hdc, z.work, left, top, width, height)
}

// drawShelfBook paints a book. Hover goes from 0 at rest to 1 under the pointer.
func drawShelfBook(hdc uintptr, r rect, card cachedCardActions, level, hover float64, openWidth int) string {
	key := catalogKey(card.game.gameFolder)
	w := int(r.Right - r.Left)
	if w <= 0 {
		return ""
	}
	var cover *glassSurface
	var version uint64
	target := ""
	if level > 0 {
		if cover, version, target = shelfCoverSurface(key, card.game, openWidth); cover == nil {
			return target
		}
	}
	var spine *gameBitmap
	clean := false
	if level < 1 {
		spine, clean = spineArtwork(card.game)
	}
	title, status := gameDisplayName(card.game.gameFolder), ""
	rows := max(1, card.game.ActionRows)
	if level == 1 {
		status = shelfStatus(card)
	}
	settled := level == 0 || level == 1
	// Store capsules include the game's own logo; no second large title.
	branded := target != "" && target == gameShelfArt(card.game).Wide
	sign := fmt.Sprint(w, openWidth, version, bitmapVersion(spine), clean, level, title, status, rows, card.game.Source, len(card.game.Variants))
	entry, found := shelf.books[key]
	if !found || entry.sign != sign {
		s := makeGlassSurface(w, shelfHeight, nil)
		if s == nil {
			return target
		}
		all := rect{0, 0, int32(w), shelfHeight}
		if level < 0.5 {
			paintSpine(s.dc, w, 1, card.game, title, spine, clean)
		} else {
			pBitBlt.Call(s.dc, 0, 0, uintptr(w), shelfHeight, cover.dc, uintptr(max(0, (openWidth-w)/2)), 0, srccopy)
			shade := "open"
			if branded {
				shade = "actions"
			}
			glassBlend(s.dc, all, shadeTile(shade), byte(255*level))
		}
		if level == 1 {
			white := rgb(255, 255, 255)
			bottom := int32(shelfHeight - 22 - rows*38)
			x := int32(20)
			for i, variant := range card.game.Variants {
				if i == 5 {
					break
				}
				drawProviderIcon(s.dc, rect{x, bottom - 26, x + 20, bottom - 6}, variant.Source)
				x += 27
			}
			if branded {
				// The shade under the buttons may cover a logo set at the bottom.
				status = title + " · " + status
			}
			text(s.dc, status, rect{x + 3, bottom - 28, int32(w - 16), bottom - 4}, fontBody, rgb(213, 220, 242), dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			if !branded {
				text(s.dc, title, rect{20, bottom - 74, int32(w - 16), bottom - 30}, fontHero, white, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			}
		}
		maskRoundedSurface(s, shelfRadius)
		if shelf.books == nil {
			shelf.books = map[string]shelfBook{}
		}
		if found {
			entry.close()
		} else if len(shelf.books) >= 48 {
			for k, old := range shelf.books {
				old.close()
				delete(shelf.books, k)
				break
			}
		}
		entry = shelfBook{surface: s, sign: sign}
		shelf.books[key] = entry
	}
	glow := cachedHoverLevel(glassHoverLevel(r))
	border := glassMix(cLine, rgb(255, 255, 255), 0.2+0.18*level+0.5*glow*(1-level))
	if hover > 0 && level == 0 {
		if entry.big == nil {
			if entry.big = makeGlassSurface(w*cardZoomDetail, shelfHeight*cardZoomDetail, nil); entry.big != nil {
				paintSpine(entry.big.dc, w, cardZoomDetail, card.game, title, spine, clean)
				shelf.books[key] = entry
			}
		}
		if entry.big != nil && drawGrownBook(hdc, r, entry.big, hover, border) {
			return target
		}
	}
	if hover > 0 && level > 0 && level < 1 { // It returns to its size while it opens.
		left, top, width, height := grownBook(r, hover*(1-level))
		if pGdiFlush.Call(); drawReduced(hdc, entry.surface, left, top, width, height) {
			return target
		}
	}
	blendOpaqueCard(hdc, r, entry.surface)
	if settled {
		strokeRound(hdc, r, border, 1, shelfRadius)
	}
	return target
}

func drawShelf(hdc uintptr, view []cachedCardActions, left, y, available, clipTop, clipBottom int, heading string) {
	games := shelfGames(view)
	count, open, spine := shelfLayout(available, len(games))
	games = games[:count]
	drawShelfHeading(hdc, left, y, clipTop, clipBottom)
	y += shelfTitle
	libraryNav.shelf = libraryNav.shelf[:0]
	selected, previous := -1, -1
	for i, card := range games {
		libraryNav.shelf = append(libraryNav.shelf, catalogKey(card.game.gameFolder))
		switch catalogKey(card.game.gameFolder) {
		case shelf.selected:
			selected = i
		case shelf.previous:
			previous = i
		}
	}
	if selected < 0 {
		selected, previous = 0, -1
		shelf.selected, shelf.previous = catalogKey(games[0].game.gameFolder), ""
	}
	t := math.Min(1, float64(time.Since(shelf.changed))/float64(shelfAnimation))
	t = 1 - math.Pow(1-t, 3)
	if previous < 0 || t > 0.999 {
		t = 1
	}
	x := float64(left)
	_, animations := wheelPreferences(0)
	for i, card := range games {
		for _, variant := range card.game.Variants {
			requestGameMetadata(variant)
		}
		level := 0.0
		if i == selected {
			level = t
		} else if i == previous {
			level = 1 - t
		}
		w := float64(spine) + float64(open-spine)*level
		r := rect{int32(math.Round(x)), int32(y), int32(math.Round(x + w)), int32(y + shelfHeight)}
		x += w + shelfGap
		visible := visibleCardRect(r, clipTop, clipBottom)
		hover := cardHoverValue("shelf:"+catalogKey(card.game.gameFolder), inRect(int(glassMouse.X), int(glassMouse.Y), visible) && !sortMenuCoversPointer())
		if !animations {
			hover = 0
		}
		target := drawShelfBook(hdc, r, card, level, hover, open)
		if visible.Bottom <= visible.Top {
			continue
		}
		g := card.game
		if i != selected {
			actionHits = append(actionHits, hitRect{R: visible, Key: "shelf_pick", Text: catalogKey(g.gameFolder)})
			continue
		}
		ambient.target = target
		if libraryNav.shown && libraryNav.inShelf {
			strokeRound(hdc, r, cAccent2, 3, shelfRadius)
		}
		folderHits = append(folderHits, hitRect{R: visible, Key: g.Source, Text: g.Name, SourceID: g.SourceID})
		if level == 1 {
			// The action row reuses the card layout inside the open book.
			area := rect{r.Left + 6, r.Top, min32(r.Right-6, r.Left+446), r.Bottom - 6}
			if card.telegram.Source == "telegram" {
				drawTelegramCardActions(hdc, area, clipTop, clipBottom, card.telegram, card.installs, card.installed, card.installing)
			} else {
				drawProviderActions(hdc, area, g.gameFolder, clipTop, clipBottom)
			}
		}
	}
	ledge := int32(y + shelfHeight + 10)
	glassBlend(hdc, rect{int32(left), ledge, int32(left + available), ledge + 3}, shadeTile("ledge"), 255)
	text(hdc, heading, rect{int32(left), ledge + 28, int32(left + available), ledge + 62}, fontTitle, cText, dtLeft|dtVCenter|dtSingleLine)
}

// drawShelfHeading names the shelf and offers other games.
func drawShelfHeading(hdc uintptr, left, y, clipTop, clipBottom int) {
	title := rect{int32(left), int32(y - 2), 0, int32(y + 34)}
	title.Right = title.Left + int32(textWidth(hdc, translateUI(discoverTitle()), fontTitle)) + 4
	text(hdc, discoverTitle(), title, fontTitle, cText, dtLeft|dtVCenter|dtSingleLine)
	label := int32(textWidth(hdc, translateUI("Actualizar"), fontBody))
	button := rect{title.Right + 16, int32(y), title.Right + 16 + label + 52, int32(y + 32)}
	level := cachedHoverLevel(glassHoverLevel(button))
	if time.Since(shelf.refreshed) < 200*time.Millisecond {
		level = 1
	}
	roundFill(hdc, button, glassMix(cPanel2, cAccent2, 0.14*level), 16)
	strokeRound(hdc, button, glassMix(cLine, cAccent2, 0.12+0.5*level), 1, 16)
	color := glassMix(cMuted, cText, 0.35+0.65*level)
	drawIcon(hdc, rect{button.Left + 10, button.Top, button.Left + 30, button.Bottom}, "refresh", 16, color)
	text(hdc, "Actualizar", rect{button.Left + 36, button.Top, button.Right - 8, button.Bottom}, fontBody, color, dtLeft|dtVCenter|dtSingleLine)
	if visible := visibleCardRect(button, clipTop, clipBottom); visible.Bottom > visible.Top {
		actionHits = append(actionHits, hitRect{R: visible, Key: "shelf_refresh"})
	}
}

func min32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

// ---- View switch and downloads page ----------------------------------------

func drawViewSwitch(hdc uintptr, right int) {
	const width = 216
	r := rect{int32(right - width), 22, int32(right), 60}
	roundFill(hdc, r, cPanel2, 20)
	for i, item := range []struct{ label, key string }{{"Estantería", "view_shelf"}, {"Cuadrícula", "view_grid"}} {
		part := rect{r.Left + 3 + int32(i)*105, r.Top + 3, r.Left + 108 + int32(i)*105, r.Bottom - 3}
		color := glassMix(cMuted, cText, glassHoverLevel(part))
		if vaultPrefs.GridView == (i == 1) {
			roundFill(hdc, part, cText, 16)
			color = cBG
		}
		text(hdc, item.label, part, fontBody, color, dtCenter|dtVCenter|dtSingleLine)
		actionHits = append(actionHits, hitRect{R: part, Key: item.key})
	}
}

func handleShelfAction(hit hitRect, dbl bool) bool {
	switch hit.Key {
	case "shelf_refresh":
		if !dbl {
			refreshShelf()
		}
	case "shelf_pick":
		pickShelfGame(hit.Text)
	case "view_shelf", "view_grid":
		next := vaultPrefs
		next.GridView = hit.Key == "view_grid"
		if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
			setActionResult(err, "")
			return true
		}
		vaultPrefs = next
		scrollAnimating = false
		ns.Lock()
		ns.ScrollY = 0
		ns.Unlock()
		pInvalidateRect.Call(mainHWND, 0, 0)
	case "job_pause", "job_resume", "job_cancel", "job_first":
		if dbl {
			return true
		}
		action := map[string][2]string{
			"job_pause":  {"/api/pause-download", "Pausando descarga…"},
			"job_resume": {"/api/resume-download", "Reanudando descarga…"},
			"job_cancel": {"/api/cancel-download", "Cancelando descarga…"},
			"job_first":  {"/api/prioritize-download", "Este juego se descarga ahora; el otro sigue después"},
		}[hit.Key]
		go actionPost(action[0], map[string]any{"job_id": hit.Text}, action[1])
	case "job_remove", "jobs_clear":
		if !dbl { // Only the list changes: the files stay on the PC.
			message := "Descarga quitada de la lista"
			if hit.Key == "jobs_clear" {
				message = "Descargas terminadas quitadas de la lista"
			}
			go actionPost("/api/downloads/clear", map[string]any{"job_id": hit.Text}, message)
		}
	case "job_open":
		if game, ok := downloadGame(downloadJob{Game: hit.Text}); ok {
			openGameDetails(game)
		}
	case "downloads_browse":
		scrollAnimating = false
		ns.Lock()
		ns.Filter, ns.Query, ns.ScrollY = "telegram", "", 0
		ns.Unlock()
		setWindowText(searchHWND, "")
		layoutControls(mainHWND)
		pInvalidateRect.Call(mainHWND, 0, 0)
	case "job_folder":
		if !dbl {
			go actionPost("/api/open-folder", map[string]any{"game": hit.Text}, "Carpeta abierta")
		}
	default:
		return false
	}
	return true
}

func downloadPercent(job downloadJob) float64 {
	value := float64(job.Percent)
	if job.Progress != nil && !downloadFinished(job) {
		value = *job.Progress
	}
	if job.Status == "done" {
		value = 100
	}
	return math.Max(0, math.Min(100, value))
}

func downloadLabel(job downloadJob) string {
	switch job.Status {
	case "queued":
		if !job.Running {
			return "En cola"
		}
	case "downloading":
		return "Descargando"
	case "extracting":
		return "Descomprimiendo"
	case "paused":
		return "Descarga pausada"
	case "done":
		return "Descarga terminada"
	case "error":
		return "Error al descargar"
	case "cancelled":
		return "Descarga cancelada"
	}
	return "Preparando descarga…"
}

func downloadDetail(job downloadJob) string {
	if job.Status == "error" {
		return job.Error
	}
	if job.Status != "downloading" {
		return ""
	}
	detail := ""
	if job.Remaining != nil && *job.Remaining >= 0 && *job.Remaining < 86400*30 {
		seconds := int(*job.Remaining)
		switch {
		case seconds >= 3600:
			detail = fmt.Sprintf("Quedan %d h %d min", seconds/3600, seconds%3600/60)
		case seconds >= 60:
			detail = fmt.Sprintf("Quedan %d min", seconds/60)
		default:
			detail = "Queda menos de un minuto"
		}
	}
	if job.SpeedMBps > 0 {
		if detail != "" {
			detail += " · "
		}
		detail += fmt.Sprintf("%.1f MB/s", job.SpeedMBps)
	}
	return detail
}

func discoverTitle() string { return nonEmpty(remotePolicyNow().Screens.ShelfTitle, "Descubrir") }

//go:build windows

package main

import (
	"fmt"
	"math"
	"sort"
	"syscall"
	"time"
	"unsafe"
)

// The shelf shows the games closest to being played as book spines. One of
// them is open and carries the same actions as its library card.

const (
	shelfHeight    = 340
	shelfGap       = 8
	shelfBlock     = shelfHeight + 96 // Shelf, ledge and the heading below it.
	shelfAnimation = 200 * time.Millisecond
	shelfRadius    = 24
)

var (
	cAction = rgb(77, 93, 255)  // Primary buttons.
	cSignal = rgb(255, 79, 139) // Downloads only.

	fontHero  uintptr
	fontBig   uintptr
	fontSpine uintptr // Rotated 90 degrees, read from bottom to top.
	pTextOutW = gdi32.NewProc("TextOutW")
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
	fontSpine = font(18, 600, 900)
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
	sign    string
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
}

func disposeShelf() {
	for _, c := range shelf.covers {
		c.surface.close()
	}
	for _, b := range shelf.books {
		b.surface.close()
	}
	for _, s := range shadeTiles {
		s.close()
	}
	shelf.covers, shelf.books, shadeTiles = nil, nil, map[string]*glassSurface{}
}

func showsShelf(filter, query string, games int) bool {
	return !vaultPrefs.GridView && query == "" && filter != "downloads" && games >= 3
}

// shelfGames puts the last played games first, then the installed ones.
func shelfGames(view []cachedCardActions) []cachedCardActions {
	if len(view) == 0 {
		return nil
	}
	if shelf.source == &view[0] && shelf.length == len(view) && time.Since(shelf.sorted) < 5*time.Second {
		return shelf.ordered
	}
	type ranked struct {
		card   cachedCardActions
		played int64
		ready  bool
	}
	items := make([]ranked, len(view))
	for i, card := range view {
		items[i] = ranked{card, groupedGameLastPlayed(card.game), groupedGameInstalled(card.game)}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].played != items[j].played {
			return items[i].played > items[j].played
		}
		return items[i].ready && !items[j].ready
	})
	ordered := make([]cachedCardActions, 0, 24)
	for _, item := range items[:min(24, len(items))] {
		ordered = append(ordered, item.card)
	}
	shelf.source, shelf.length, shelf.ordered, shelf.sorted = &view[0], len(view), ordered, time.Now()
	return ordered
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
		// No picture yet: a quiet panel with the platform icon.
		glassBlend(s.dc, all, shadeTile("left"), 255)
		c := int32(w / 2)
		drawProviderIcon(s.dc, rect{c - 24, 120, c + 24, 168}, game.Source)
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
func spineText(hdc uintptr, title string, x, top, room int) {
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
	y := top + textWidth(hdc, label, fontSpine)
	old, _, _ := pSelectObject.Call(hdc, fontSpine)
	pSetBkMode.Call(hdc, transparent)
	for _, layer := range []struct {
		d     int
		color uintptr
	}{{1, rgb(4, 5, 10)}, {0, rgb(255, 255, 255)}} {
		pSetTextColor.Call(hdc, layer.color)
		pTextOutW.Call(hdc, uintptr(x+layer.d), uintptr(y+layer.d), uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1))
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

// spineArtwork prefers box art; without it, the sharpest landscape cover.
func spineArtwork(game groupedFolder) *gameBitmap {
	art := gameShelfArt(game)
	if art.Portrait != "" {
		if bmp := getArtwork(art.Portrait); bmp != nil {
			return bmp
		}
	}
	return getArtwork(groupedCardCover(game, 540, shelfHeight))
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

func drawSpineArtwork(hdc uintptr, w int, game groupedFolder, bmp *gameBitmap) {
	all := rect{0, 0, int32(w), shelfHeight}
	fill(hdc, all, cPanel2)
	c := int32(w / 2)
	switch {
	case bmp == nil:
		drawProviderIcon(hdc, rect{c - 20, 140, c + 20, 180}, game.Source)
	case bmp.width <= bmp.height:
		drawFocusedArtwork(hdc, all, bmp)
	default:
		// A landscape cover would show only a sliver. Blur it behind and set
		// its most recognisable part, sharp, like the label of a book.
		if bmp.frosted != nil {
			drawFocusedArtwork(hdc, all, bmp.frosted)
		}
		h := w * 17 / 10
		label := makeGlassSurface(w, h, nil)
		if label == nil {
			return
		}
		defer label.close()
		drawFocusedArtwork(label.dc, rect{0, 0, int32(w), int32(h)}, bmp)
		pGdiFlush.Call()
		fadeTop(unsafe.Slice((*byte)(unsafe.Pointer(label.bits)), w*h*4), w, h, h/3)
		glassBlend(hdc, rect{0, int32(shelfHeight - h), int32(w), shelfHeight}, label, 255)
	}
}

func drawShelfBook(hdc uintptr, r rect, card cachedCardActions, level float64, openWidth int) string {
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
	if level < 1 {
		spine = spineArtwork(card.game)
	}
	title, status := gameDisplayName(card.game.gameFolder), ""
	rows := max(1, card.game.ActionRows)
	if level == 1 {
		status = shelfStatus(card)
	}
	settled := level == 0 || level == 1
	// Store capsules always include the game's own logo; no second title.
	branded := target != "" && target == gameShelfArt(card.game).Wide
	sign := fmt.Sprint(w, openWidth, version, bitmapVersion(spine), level, title, status, rows, card.game.Source, len(card.game.Variants))
	entry, found := shelf.books[key]
	if !found || entry.sign != sign {
		s := makeGlassSurface(w, shelfHeight, nil)
		if s == nil {
			return target
		}
		all := rect{0, 0, int32(w), shelfHeight}
		if level < 0.5 {
			drawSpineArtwork(s.dc, w, card.game, spine)
			glassBlend(s.dc, all, shadeTile("edge"), 255)
			glassBlend(s.dc, all, shadeTile("foot"), 255)
			spineText(s.dc, title, 8, 16, shelfHeight-76)
			drawProviderIcon(s.dc, rect{8, shelfHeight - 38, 34, shelfHeight - 12}, card.game.Source)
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
			entry.surface.close()
		} else if len(shelf.books) >= 48 {
			for k, old := range shelf.books {
				old.surface.close()
				delete(shelf.books, k)
				break
			}
		}
		entry = shelfBook{s, sign}
		shelf.books[key] = entry
	}
	blendRoundedSurface(hdc, r, entry.surface)
	if settled {
		glow := cachedHoverLevel(glassHoverLevel(r))
		strokeRound(hdc, r, glassMix(cLine, rgb(255, 255, 255), 0.2+0.18*level+0.5*glow*(1-level)), 1, shelfRadius)
	}
	return target
}

func drawShelf(hdc uintptr, view []cachedCardActions, left, y, available, clipTop, clipBottom int, heading string) {
	games := shelfGames(view)
	count, open, spine := shelfLayout(available, len(games))
	games = games[:count]
	selected, previous := -1, -1
	for i, card := range games {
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
		target := drawShelfBook(hdc, r, card, level, open)
		visible := visibleCardRect(r, clipTop, clipBottom)
		if visible.Bottom <= visible.Top {
			continue
		}
		g := card.game
		if i != selected {
			actionHits = append(actionHits, hitRect{R: visible, Key: "shelf_pick", Text: catalogKey(g.gameFolder)})
			continue
		}
		ambient.target = target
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
	case "job_pause", "job_resume", "job_cancel":
		if dbl {
			return true
		}
		action := map[string][2]string{
			"job_pause":  {"/api/pause-download", "Pausando descarga…"},
			"job_resume": {"/api/resume-download", "Reanudando descarga…"},
			"job_cancel": {"/api/cancel-download", "Cancelando descarga…"},
		}[hit.Key]
		go actionPost(action[0], map[string]any{"job_id": hit.Text}, action[1])
	case "job_open":
		if game, ok := notificationGame("", "", hit.Text); ok {
			openGameDetails(game)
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

// drawDownloadsPage lists this session's downloads, the active one first.
func drawDownloadsPage(hdc uintptr, w, h int) {
	left, right, top, bottom := 234, w-24, 84, h-16
	ns.RLock()
	jobs := make([]downloadJob, 0, len(ns.Jobs))
	for _, job := range ns.Jobs {
		jobs = append(jobs, job)
	}
	scroll := ns.ScrollY
	ns.RUnlock()
	sort.Slice(jobs, func(i, j int) bool {
		if a, b := downloadFinished(jobs[i]), downloadFinished(jobs[j]); a != b {
			return b
		}
		return jobs[i].CreatedAt > jobs[j].CreatedAt
	})
	if len(jobs) == 0 {
		text(hdc, "No hay descargas ahora mismo", rect{int32(left), int32(h/2 - 50), int32(right), int32(h/2 - 10)}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
		text(hdc, "Elige un juego de Telegram y pulsa Descargar. Aquí verás cómo avanza.", rect{int32(left), int32(h/2 - 6), int32(right), int32(h/2 + 24)}, fontBody, cMuted, dtCenter|dtVCenter|dtSingleLine)
		return
	}
	const heroHeight, rowHeight = 300, 98
	hero := !downloadFinished(jobs[0])
	total := 12 + len(jobs)*rowHeight
	if hero {
		total += heroHeight + 18 - rowHeight
	}
	maxScroll := max(0, total-(bottom-top))
	scroll = min(scroll, maxScroll)
	ns.Lock()
	ns.ScrollY, ns.MaxScroll = scroll, maxScroll
	ns.Unlock()
	setScrollRange(mainHWND, maxScroll, max(1, bottom-top), scroll)
	button := func(r rect, label, key, value string, accent bool) {
		drawButton(hdc, r, label, accent)
		actionHits = append(actionHits, hitRect{R: visibleCardRect(r, top, bottom), Key: key, Text: value})
	}
	controls := func(job downloadJob, right, y int32) {
		button(rect{right - 110, y, right, y + 40}, "Cancelar", "job_cancel", job.ID, false)
		if job.Status == "paused" {
			button(rect{right - 230, y, right - 120, y + 40}, "Reanudar", "job_resume", job.ID, true)
		} else {
			button(rect{right - 230, y, right - 120, y + 40}, "Pausar", "job_pause", job.ID, true)
		}
	}
	drawScrollableLayer(hdc, rect{210, int32(top), int32(w), int32(bottom)}, func() {
		y := int32(top + 12 - scroll)
		for i, job := range jobs {
			game, known := notificationGame("", "", job.Name)
			cover := ""
			if known {
				requestGameMetadata(game)
				cover = cardGameCover(game, right-left, heroHeight)
			}
			percent := downloadPercent(job)
			if i == 0 && hero {
				ambient.target = cover
				r := rect{int32(left), y, int32(right), y + heroHeight}
				roundFill(hdc, r, cPanel2, 28)
				drawRoundedArtwork(hdc, r, cover, false, 28)
				saved := glassClip(hdc, r, 28)
				glassBlend(hdc, r, shadeTile("open"), 255)
				glassBlend(hdc, r, shadeTile("left"), 255)
				pRestoreDC.Call(hdc, saved)
				strokeRound(hdc, r, cLine, 1, 28)
				white := rgb(255, 255, 255)
				soft := rgb(213, 220, 242)
				text(hdc, downloadLabel(job), rect{r.Left + 28, y + 22, r.Right - 28, y + 46}, fontCard, soft, dtLeft|dtVCenter|dtSingleLine)
				text(hdc, job.Name, rect{r.Left + 28, y + 48, r.Right - 28, y + 94}, fontHero, white, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
				text(hdc, fmt.Sprintf("%d %%", int(percent)), rect{r.Left + 28, y + 158, r.Left + 260, y + 242}, fontBig, white, dtLeft|dtVCenter|dtSingleLine)
				text(hdc, downloadDetail(job), rect{r.Left + 268, y + 196, r.Right - 280, y + 232}, fontCard, soft, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
				controls(job, r.Right-28, y+192)
				bar := rect{r.Left + 28, y + 256, r.Right - 28, y + 268}
				drawDownloadBar(hdc, bar, percent)
				y += heroHeight + 18
				continue
			}
			r := rect{int32(left), y, int32(right), y + rowHeight - 10}
			y += rowHeight
			if int(r.Bottom) <= top || int(r.Top) >= bottom {
				continue
			}
			roundFill(hdc, r, cPanel, 22)
			strokeRound(hdc, r, cLine, 1, 22)
			thumb := rect{r.Left + 10, r.Top + 10, r.Left + 131, r.Bottom - 10}
			roundFill(hdc, thumb, cPanel2, 14)
			drawRoundedArtwork(hdc, thumb, cover, false, 14)
			text(hdc, job.Name, rect{r.Left + 150, r.Top + 14, r.Right - 260, r.Top + 40}, fontCard, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			status := downloadLabel(job)
			if detail := downloadDetail(job); detail != "" {
				status += " · " + detail
			}
			color := cMuted
			if job.Status == "error" {
				color = cDanger
			}
			text(hdc, status, rect{r.Left + 150, r.Top + 40, r.Right - 260, r.Top + 62}, fontBody, color, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			if !downloadFinished(job) {
				drawDownloadBar(hdc, rect{r.Left + 150, r.Bottom - 18, r.Right - 260, r.Bottom - 12}, percent)
				controls(job, r.Right-14, r.Top+24)
			} else if known {
				button(rect{r.Right - 134, r.Top + 24, r.Right - 14, r.Top + 64}, "Ver juego", "job_open", job.Name, job.Status == "done")
			}
		}
	})
}

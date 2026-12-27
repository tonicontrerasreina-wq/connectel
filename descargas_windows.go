//go:build windows

package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Downloads page: the running game with its cover, then the rest of the list.

const (
	ungroupedGame      = "Sin agrupar" // Files the backend could not link to a game.
	downloadHeroHeight = 300
	downloadRowHeight  = 98
	downloadHeading    = 44
)

// downloadGame links a job to its library entry. The backend sends the exact
// game name; job.Name is only the file being transferred.
func downloadGame(job downloadJob) (gameFolder, bool) {
	name := job.Game
	if name == "" {
		name = job.Name
	}
	ns.RLock()
	defer ns.RUnlock()
	var other gameFolder
	for _, game := range ns.Folders {
		if game.Name != name {
			continue
		}
		if game.Source == "telegram" {
			return game, true
		}
		if other.Name == "" {
			other = game
		}
	}
	if other.Name != "" {
		return other, true
	}
	// The library may still be loading; the name is enough to find the cover.
	return gameFolder{Name: job.Game, Source: "telegram"}, false
}

func downloadTitle(job downloadJob) string {
	if job.Game == "" {
		return job.Name
	}
	return gameDisplayName(gameFolder{Name: job.Game, Source: "telegram"})
}

// downloadCover returns the best picture known for a w x h frame and asks for
// the missing ones in the background. The large option prefers the store
// capsule, which stays sharp in the main panel.
func downloadCover(game gameFolder, w, h int, large bool) string {
	if game.Name == "" || game.Name == ungroupedGame {
		return ""
	}
	requestGameMetadata(game)
	cover := cardGameCover(game, w, h)
	loaded := cover != "" && getArtwork(cover) != nil
	if loaded && !large {
		return cover
	}
	art := gameShelfArt(groupedFolder{gameFolder: game, Variants: []gameFolder{game}})
	for _, target := range []string{art.Wide, art.Portrait} {
		if target != "" && (!loaded || target == art.Wide) && getArtwork(target) != nil {
			return target
		}
	}
	return cover
}

// drawDownloadCover always fills its frame: until there is a picture it shows
// a gradient with the platform icon.
func drawDownloadCover(hdc uintptr, r rect, cover, name, source string, radius int32) {
	if cover == "" || !drawRoundedArtwork(hdc, r, cover, false, radius) {
		if source == "" {
			source = "telegram"
		}
		saved := glassClip(hdc, r, radius)
		drawPlaceholderCover(hdc, r, name, source, false)
		pRestoreDC.Call(hdc, saved)
	}
	strokeRound(hdc, r, glassMix(cLine, rgb(255, 255, 255), 0.12+0.4*cachedHoverLevel(glassHoverLevel(r))), 1, radius)
}

// ---- Main panel -----------------------------------------------------------

var downloadHero struct {
	surface *glassSurface
	version uint64
}

// downloadHeroPixels spreads the blurred cover over the panel. The left side,
// under the text, stays dark whatever the colours of the game are.
func downloadHeroPixels(soft *gameBitmap, w, h int) []byte {
	pixels := make([]byte, w*h*4)
	base := [3]float64{34, 19, 16} // BGR
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			color := [3]float64{190, 80, 62}
			if soft != nil {
				fx := float64(x) * float64(soft.width-1) / float64(max(1, w-1))
				fy := float64(y) * float64(soft.height-1) / float64(max(1, h-1))
				x0, y0 := int(fx), int(fy)
				x1, y1 := min(x0+1, soft.width-1), min(y0+1, soft.height-1)
				tx, ty := fx-float64(x0), fy-float64(y0)
				at := func(px, py, c int) float64 { return float64(soft.pixels[(py*soft.width+px)*4+c]) }
				for c := range color {
					color[c] = (at(x0, y0, c)*(1-tx)+at(x1, y0, c)*tx)*(1-ty) + (at(x0, y1, c)*(1-tx)+at(x1, y1, c)*tx)*ty
				}
			}
			light := 0.11*color[0] + 0.59*color[1] + 0.3*color[2]
			limit := math.Min(1, 130/math.Max(1, light))
			mix := 0.26 + 0.44*smoothstep((float64(x)/float64(w)-0.3)/0.7)
			for c := range color {
				pixels[i+c] = byte(base[c]*(1-mix) + color[c]*limit*mix)
			}
			pixels[i+3] = 255
		}
	}
	return pixels
}

func drawDownloadHeroBackground(hdc uintptr, r rect, cover string) {
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	var bmp, soft *gameBitmap
	if cover != "" {
		if bmp = getArtwork(cover); bmp != nil {
			soft = bmp.frosted
		}
	}
	s, version := downloadHero.surface, bitmapVersion(bmp)
	if s == nil || s.width != w || s.height != h || downloadHero.version != version {
		next := makeGlassSurface(w, h, downloadHeroPixels(soft, w, h))
		if next == nil {
			roundFill(hdc, r, cPanel2, 28)
			return
		}
		maskRoundedSurface(next, 28)
		s.close()
		downloadHero.surface, downloadHero.version = next, version
	}
	blendRoundedSurface(hdc, r, downloadHero.surface)
	strokeRound(hdc, r, cLine, 1, 28)
}

// downloadArtRect frames the cover at its own proportions. In a narrow window
// it shrinks, centred, to keep room for the text without cutting the logo.
func downloadArtRect(panel rect, cover string) rect {
	const margin = 24
	height := int(panel.Bottom-panel.Top) - 2*margin
	width := height * 7 / 4
	if cover != "" {
		if bmp := getArtwork(cover); bmp != nil {
			width = height * bmp.width / bmp.height
		}
	}
	width = max(height*2/3, min(width, height*215/100))
	if limit := int(panel.Right-panel.Left) * 38 / 100; width > limit {
		height = height * limit / width
		width = limit
	}
	top := (panel.Top + panel.Bottom - int32(height)) / 2
	return rect{panel.Right - margin - int32(width), top, panel.Right - margin, top + int32(height)}
}

// downloadFileLine says which file of the game is being transferred.
func downloadFileLine(job downloadJob) string {
	if job.Game == "" || job.Name == "" || job.Name == downloadLabel(job) || job.Status == "extracting" {
		return ""
	}
	if job.Total > 1 && job.Current > 0 {
		return fmt.Sprintf("%d / %d · %s", job.Current, job.Total, job.Name)
	}
	return job.Name
}

// downloadRowStatus keeps the final notes, such as missing parts, visible.
func downloadRowStatus(job downloadJob) string {
	if job.Status == "done" && job.Game != "" && strings.HasPrefix(job.Name, "Descarga") {
		return job.Name
	}
	status := downloadLabel(job)
	if !downloadFinished(job) && !(downloadWaiting(job) && downloadPercent(job) == 0) {
		status += fmt.Sprintf(" · %d %%", int(downloadPercent(job)))
	}
	if detail := downloadDetail(job); detail != "" {
		status += " · " + detail
	}
	return status
}

func downloadWaiting(job downloadJob) bool { return job.Status == "queued" && !job.Running }

func downloadRank(job downloadJob) int {
	switch {
	case downloadFinished(job):
		return 3
	case job.Status == "paused":
		return 2 // Leaves the main panel to the one that is moving.
	case downloadWaiting(job):
		return 1
	}
	return 0
}

// downloadBefore sorts by state, then by the order of the queue and by age.
func downloadBefore(a, b downloadJob) bool {
	if ra, rb := downloadRank(a), downloadRank(b); ra != rb {
		return ra < rb
	} else if ra == 1 && a.QueueOrder != b.QueueOrder {
		return a.QueueOrder < b.QueueOrder
	}
	if a.CreatedAt != b.CreatedAt {
		return a.CreatedAt > b.CreatedAt
	}
	return a.ID < b.ID
}

// orderedDownloads returns the running job, the queue, the paused and the rest.
func orderedDownloads() (jobs []downloadJob, active int, speed float64) {
	ns.RLock()
	jobs = make([]downloadJob, 0, len(ns.Jobs))
	for _, job := range ns.Jobs {
		jobs = append(jobs, job)
		if !downloadFinished(job) {
			active++
			speed += job.SpeedMBps
		}
	}
	ns.RUnlock()
	sort.Slice(jobs, func(i, j int) bool { return downloadBefore(jobs[i], jobs[j]) })
	return jobs, active, speed
}

func downloadSummary(active, waiting, finished int, speed float64) string {
	parts := make([]string, 0, 4)
	if active > 0 {
		parts = append(parts, fmt.Sprintf("%d en curso", active))
	}
	if waiting > 0 {
		parts = append(parts, fmt.Sprintf("%d en cola", waiting))
	}
	if finished == 1 {
		parts = append(parts, "1 terminada")
	} else if finished > 1 {
		parts = append(parts, fmt.Sprintf("%d terminadas", finished))
	}
	if speed > 0 {
		parts = append(parts, fmt.Sprintf("%.1f MB/s", speed))
	}
	return strings.Join(parts, " · ")
}

// suggestedDownloads returns games from Telegram that are not on this PC yet.
func suggestedDownloads(limit int) (games []gameFolder, any bool) {
	ns.RLock()
	folders := ns.Folders
	ns.RUnlock()
	if !vaultSourceEnabled("telegram") {
		return nil, false
	}
	for _, game := range folders {
		if game.Source != "telegram" || game.FileCount == 0 || game.Name == ungroupedGame {
			continue
		}
		any = true
		if len(games) == limit {
			break
		}
		if localFiles(game).play == "" {
			games = append(games, game)
		}
	}
	return games, any
}

func drawEmptyDownloads(hdc uintptr, left, right, h int) {
	const coverW, coverH, gap = 214, 100, 16
	columns := max(1, min(5, (right-left+gap)/(coverW+gap)))
	games, any := suggestedDownloads(columns)
	blockH := 250
	if h < blockH+coverH+190 {
		games = nil // No room for the pictures.
	}
	if len(games) > 0 {
		blockH += 72 + coverH + 30
	}
	c := int32(left+right) / 2
	y := int32(max(90, (h-blockH)/2))
	circle := rect{c - 44, y, c + 44, y + 88}
	roundFill(hdc, circle, glassMix(cPanel2, cAction, 0.22), 88)
	strokeRound(hdc, circle, glassMix(cLine, cAction, 0.5), 1, 88)
	drawIcon(hdc, circle, "download", 38, cAccent2)
	line := func(value string, top, height int32, font, color uintptr) {
		text(hdc, value, rect{int32(left), y + top, int32(right), y + top + height}, font, color, dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
	}
	line("No hay descargas ahora mismo", 104, 36, fontTitle, cText)
	label, key := "Ver juegos de Telegram", "downloads_browse"
	ns.RLock()
	connected := ns.Status.User != ""
	ns.RUnlock()
	if any {
		line("Elige un juego de Telegram y pulsa Descargar. Aquí verás cómo avanza.", 142, 26, fontBody, cMuted)
	} else if connected && vaultSourceEnabled("telegram") {
		line("Tus juegos de Telegram todavía se están cargando.", 142, 26, fontBody, cMuted)
	} else {
		line("Conecta Telegram en Ajustes para ver los juegos que puedes descargar.", 142, 26, fontBody, cMuted)
		label, key = "Abrir ajustes", "vault_settings"
	}
	button := rect{c - 115, y + 186, c + 115, y + 228}
	drawButton(hdc, button, label, true)
	actionHits = append(actionHits, hitRect{R: button, Key: key})
	ambient.target = ""
	if len(games) == 0 {
		return
	}
	line("Puedes empezar por uno de estos", 268, 28, fontCard, cMuted)
	x := c - int32(len(games)*(coverW+gap)-gap)/2
	for i, game := range games {
		r := rect{x, y + 308, x + coverW, y + 308 + coverH}
		cover := downloadCover(game, coverW, coverH, false)
		if i == 0 {
			ambient.target = cover
		}
		drawDownloadCover(hdc, r, cover, game.Name, game.Source, 18)
		text(hdc, gameDisplayName(game), rect{r.Left, r.Bottom + 6, r.Right, r.Bottom + 28}, fontSmall, cText, dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
		actionHits = append(actionHits, hitRect{R: r, Key: "job_open", Text: game.Name})
		x += coverW + gap
	}
}

func drawDownloadsPage(hdc uintptr, w, h int) {
	left, right, top, bottom := 234, w-24, 84, h-16
	jobs, active, speed := orderedDownloads()
	ns.RLock()
	scroll := ns.ScrollY
	ns.RUnlock()

	total := 0
	if len(jobs) > 0 {
		total = 12 + (len(jobs)-active)*downloadRowHeight
		if active > 0 {
			total += downloadHeroHeight + 18 + (active-1)*downloadRowHeight
		}
		if active < len(jobs) {
			total += downloadHeading
		}
	}
	maxScroll := max(0, total-(bottom-top))
	scroll = max(0, min(scroll, maxScroll))
	ns.Lock()
	ns.ScrollY, ns.MaxScroll = scroll, maxScroll
	ns.Unlock()
	setScrollRange(mainHWND, maxScroll, max(1, bottom-top), scroll)

	if len(jobs) == 0 {
		drawEmptyDownloads(hdc, left, right, h)
		return
	}
	waiting := 0
	for _, job := range jobs {
		if downloadWaiting(job) {
			waiting++
		}
	}
	text(hdc, downloadSummary(active-waiting, waiting, len(jobs)-active, speed), rect{236, 53, int32(w - 260), 72}, fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	hit := func(r rect, key, value string) {
		actionHits = append(actionHits, hitRect{R: visibleCardRect(r, top, bottom), Key: key, Text: value})
	}
	button := func(r rect, label, key, value string, accent bool) {
		drawButton(hdc, r, label, accent)
		hit(r, key, value)
	}
	controls := func(job downloadJob, x, y int32) {
		if job.Status == "paused" {
			button(rect{x, y, x + 110, y + 40}, "Reanudar", "job_resume", job.ID, true)
		} else if downloadWaiting(job) {
			button(rect{x, y, x + 110, y + 40}, "Descargar ya", "job_first", job.ID, false)
		} else {
			button(rect{x, y, x + 110, y + 40}, "Pausar", "job_pause", job.ID, true)
		}
		button(rect{x + 120, y, x + 230, y + 40}, "Cancelar", "job_cancel", job.ID, false)
	}
	drawScrollableLayer(hdc, rect{210, int32(top), int32(w), int32(bottom)}, func() {
		y := int32(top + 12 - scroll)
		if active == 0 {
			ambient.target = ""
		}
		for i, job := range jobs {
			game, known := downloadGame(job)
			percent := downloadPercent(job)
			if i == 0 && active > 0 {
				r := rect{int32(left), y, int32(right), y + downloadHeroHeight}
				y += downloadHeroHeight + 18
				cover := downloadCover(game, 441, downloadHeroHeight-48, true)
				ambient.target = cover
				if int(r.Bottom) <= top {
					continue
				}
				art := downloadArtRect(r, cover)
				drawDownloadHeroBackground(hdc, r, cover)
				drawDownloadCover(hdc, art, cover, game.Name, game.Source, 18)
				white, soft := rgb(255, 255, 255), rgb(213, 220, 242)
				x, edge := r.Left+28, art.Left-28
				text(hdc, downloadLabel(job), rect{x, r.Top + 22, edge, r.Top + 46}, fontCard, soft, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
				text(hdc, downloadTitle(job), rect{x, r.Top + 46, edge, r.Top + 90}, fontHero, white, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
				text(hdc, downloadFileLine(job), rect{x, r.Top + 90, edge, r.Top + 112}, fontSmall, soft, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
				number := fmt.Sprintf("%d %%", int(percent))
				numberRight := x + int32(textWidth(hdc, number, fontBig))
				text(hdc, number, rect{x, r.Top + 116, numberRight + 4, r.Top + 192}, fontBig, white, dtLeft|dtVCenter|dtSingleLine)
				text(hdc, downloadDetail(job), rect{numberRight + 18, r.Top + 154, edge, r.Top + 184}, fontCard, soft, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
				accent := coverAccent(cover)
				drawDownloadBar(hdc, rect{x, r.Top + 200, edge, r.Top + 212}, percent, accent)
				controls(job, x, r.Top+232)
				if edge-(x+254) >= 140 && job.Status == "downloading" {
					drawSpeedArea(hdc, rect{x + 254, r.Top + 226, edge, r.Bottom - 24}, job.SpeedHistory, glassMix(accent, white, 0.45))
				}
				if known {
					hit(art, "job_open", game.Name)
				}
				continue
			}
			if i == active {
				text(hdc, "Terminadas", rect{int32(left + 2), y, int32(right - 180), y + 32}, fontCard, cMuted, dtLeft|dtVCenter|dtSingleLine)
				if int(y)+34 > top && int(y) < bottom {
					button(rect{int32(right - 170), y, int32(right), y + 34}, "Quitar todas", "jobs_clear", "", false)
				}
				y += downloadHeading
			}
			r := rect{int32(left), y, int32(right), y + downloadRowHeight - 10}
			y += downloadRowHeight
			if int(r.Bottom) <= top || int(r.Top) >= bottom {
				continue
			}
			roundFill(hdc, r, cPanel, 22)
			strokeRound(hdc, r, cLine, 1, 22)
			thumb := rect{r.Left + 10, r.Top + 10, r.Left + 156, r.Bottom - 10} // Store header proportions.
			cover := downloadCover(game, 146, downloadRowHeight-30, false)
			drawDownloadCover(hdc, thumb, cover, game.Name, game.Source, 14)
			textLeft, textRight := r.Left+174, r.Right-262
			titleTop := r.Top + 12
			if downloadFinished(job) {
				titleTop, textRight = r.Top+18, r.Right-312
				button(rect{r.Right - 54, r.Top + 24, r.Right - 14, r.Top + 64}, "×", "job_remove", job.ID, false)
			}
			text(hdc, downloadTitle(job), rect{textLeft, titleTop, textRight, titleTop + 26}, fontCard, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			color := cMuted
			if job.Status == "error" {
				color = cDanger
			}
			text(hdc, downloadRowStatus(job), rect{textLeft, titleTop + 26, textRight, titleTop + 48}, fontBody, color, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			if !downloadFinished(job) {
				drawDownloadBar(hdc, rect{textLeft, r.Bottom - 20, textRight, r.Bottom - 12}, percent, coverAccent(cover))
				controls(job, r.Right-244, r.Top+24)
			} else if known {
				button(rect{r.Right - 174, r.Top + 24, r.Right - 64, r.Top + 64}, "Ver juego", "job_open", game.Name, job.Status == "done")
				if job.Status == "done" && game.Source == "telegram" {
					button(rect{r.Right - 294, r.Top + 24, r.Right - 184, r.Top + 64}, "Abrir carpeta", "job_folder", game.Name, false)
				}
			}
			if known {
				hit(thumb, "job_open", game.Name)
			}
		}
	})
}

// ---- Repainting -----------------------------------------------------------

var paintedActiveJobs int

// downloadsNeedRepaint runs on the window thread. Progress arrives four times a
// second; other screens only show how many downloads are running.
func downloadsNeedRepaint() bool {
	ns.RLock()
	active := 0
	for _, job := range ns.Jobs {
		if !downloadFinished(job) {
			active++
		}
	}
	page := ns.Filter == "downloads" && ns.CurrentGame == ""
	ns.RUnlock()
	changed := active != paintedActiveJobs
	paintedActiveJobs = active
	return changed || notificationPanelOpen || (page && detailGame == nil && !settingsVisible && telegramView == "")
}

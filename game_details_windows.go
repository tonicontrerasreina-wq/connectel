//go:build windows

package main

import (
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// View selection and hit targets are owned exclusively by the window thread.
var detailGame *gameFolder
var detailHits []hitRect
var detailImage int
var detailReturnScroll int
var detailDescriptionExpanded bool

func detailInlineWidth(hdc uintptr, value string, font uintptr) int32 {
	u, _ := syscall.UTF16FromString(value)
	if len(u) <= 1 {
		return 0
	}
	r := rect{0, 0, 1000, 0}
	old, _, _ := pSelectObject.Call(hdc, font)
	pDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), dtSingleLine|0x400)
	pSelectObject.Call(hdc, old)
	return r.Right - r.Left
}

func drawGalleryArrow(hdc uintptr, bounds rect, glyph string) {
	level := glassHoverLevel(bounds)
	pulse := 0.0
	if (clickAnimationKey == "image_previous" || clickAnimationKey == "image_next") && clickAnimationRect == bounds {
		t := time.Since(clickAnimationStart).Seconds() / 0.24
		if t >= 0 && t < 1 {
			pulse = math.Sin(math.Pi * t)
		}
	}
	cx, cy := (bounds.Left+bounds.Right)/2, (bounds.Top+bounds.Bottom)/2
	roundFill(hdc, rect{cx - 21, cy - 21, cx + 21, cy + 21}, glassMix(rgb(20, 24, 38), cAction, cachedHoverLevel(level)), 42)
	size := 15 + int(4*pulse+0.5)
	font, _, _ := pCreateFontW.Call(^uintptr(size-1), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16("Segoe UI Symbol"))))
	if font == 0 {
		font = fontTitle
	}
	text(hdc, glyph, bounds, font, rgb(255, 255, 255), dtCenter|dtVCenter|dtSingleLine)
	if font != fontTitle {
		pDeleteObject.Call(font)
	}
}

func detailGalleryPictures(g gameFolder, m gameMetadata) []string {
	pictures := make([]string, 0, len(m.Screenshots))
	seen := make(map[string]bool, len(m.Screenshots))
	for _, image := range m.Screenshots {
		if image != "" && image != m.Cover && !seen[image] {
			seen[image] = true
			pictures = append(pictures, image)
		}
	}
	// Show the cover only when no gameplay screenshot exists; don't make it look
	// like another gameplay capture in an otherwise populated gallery.
	if len(pictures) == 0 && m.Cover != "" {
		pictures = append(pictures, m.Cover)
	}
	return pictures
}

func moveDetailImage(forward bool) {
	if detailGame == nil {
		return
	}
	m, _ := cachedGameMetadata(*detailGame)
	count := len(detailGalleryPictures(*detailGame, m))
	if count < 2 {
		return
	}
	step := -1
	if forward {
		step = 1
	}
	detailImage = (detailImage + step + count) % count
	pInvalidateRect.Call(mainHWND, 0, 0)
}

var pShellExecuteDetails = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")

func openGameDetails(g gameFolder) {
	scrollAnimating = false
	detailGame = &g
	detailImage = 0
	detailDescriptionExpanded = false
	ns.Lock()
	detailReturnScroll = ns.ScrollY
	ns.ScrollY = 0
	ns.Unlock()
	requestGameMetadata(g)
	if g.Source == "telegram" {
		refreshLocalGame(g, "")
	}
	layoutControls(mainHWND)
	pInvalidateRect.Call(mainHWND, 0, 0)
}
func closeGameDetails() {
	if detailGame != nil && frameBuffer != nil {
		startRadialTransition(96, 40)
	}
	scrollAnimating = false
	detailGame = nil
	detailHits = nil
	ns.Lock()
	ns.ScrollY = detailReturnScroll
	ns.Unlock()
	layoutControls(mainHWND)
	pInvalidateRect.Call(mainHWND, 0, 0)
}
func openDetailsURL(target string) {
	u, e := url.Parse(target)
	if e != nil || u.Scheme != "https" || u.User != nil {
		return
	}
	pShellExecuteDetails.Call(mainHWND, uintptr(unsafe.Pointer(utf16("open"))), uintptr(unsafe.Pointer(utf16(target))), 0, 0, 1)
}
func handleDetailClick(x, y int, dbl bool) {
	if dbl {
		return
	}
	for _, hit := range detailHits {
		if inRect(x, y, hit.R) {
			g := *detailGame
			switch hit.Key {
			case "back":
				closeGameDetails()
			case "image":
				detailImage = int(hit.ID)
				pInvalidateRect.Call(mainHWND, 0, 0)
			case "image_previous", "image_next":
				detailImage = int(hit.ID)
				pInvalidateRect.Call(mainHWND, 0, 0)
			case "source":
				openDetailsURL(hit.Text)
			case "trailer":
				openDetailsURL(hit.Text)
			case "description_more":
				detailDescriptionExpanded = !detailDescriptionExpanded
				pInvalidateRect.Call(mainHWND, 0, 0)
			case "recommendation":
				ns.RLock()
				var chosen gameFolder
				for _, candidate := range ns.Folders {
					if candidate.Source == hit.SourceID && candidate.Name == hit.Text {
						chosen = candidate
						break
					}
				}
				ns.RUnlock()
				if chosen.Name != "" {
					openGameDetails(chosen)
				}
			case "google":
				openDetailsURL("https://www.google.com/search?q=" + url.QueryEscape(cleanGameTitle(g.Name)+" videojuego"))
			case "retry":
				catalogState.Lock()
				delete(catalogState.data, metadataKey(g))
				catalogState.Unlock()
				os.Remove(catalogPath(metadataKey(g), "json"))
				requestGameMetadata(g)
				pInvalidateRect.Call(mainHWND, 0, 0)
			case "download":
				quickDownloadGame(g.Name)
			case "recommendation_download":
				quickDownloadGame(hit.Text)
			case "recommendation_play":
				ns.RLock()
				var candidate gameFolder
				for _, entry := range ns.Folders {
					if entry.Source == hit.SourceID && entry.Name == hit.Text {
						candidate = entry
						break
					}
				}
				ns.RUnlock()
				if candidate.Name != "" && playLocalGame(candidate, hit.R, false) {
					recordGamePlayed(candidate.Name)
					closeAfterGameLaunch()
				}
			case "install_other":
				if !chooseInstallPlatform(g.Name, hit.R) {
					ns.RLock()
					choices := installPlatformChoices(ns.Folders, g.Name)
					ns.RUnlock()
					if len(choices) > 0 {
						first := choices[0]
						go providerActionPost(first.Source, first.SourceID, first.LauncherID, first.Name, "install")
					}
				}
			case "java_profile":
				selectJavaProfile(hit.R)
			case "java_launcher":
				if javaProfile.ID != "" || selectJavaProfile(hit.R) {
					go startJavaProfile(javaProfile)
				}
			case "java_prism":
				go openPrismLauncher()
			case "local_folder":
				if folder := chooseLocalGameFolder("Selecciona la carpeta del juego ya extraído"); folder != "" {
					refreshLocalGame(g, folder)
				}
			case "local_executable":
				selectGameExecutable(g)
			case "local_play":
				if playLocalGame(g, hit.R, false) {
					recordGamePlayed(g.Name)
					closeAfterGameLaunch()
				}
			case "local_launch_mode":
				if playLocalGame(g, hit.R, true) {
					recordGamePlayed(g.Name)
					closeAfterGameLaunch()
				}
			case "local_uninstall":
				uninstallLocalGame(g)
			case "local_setup":
				path := localFiles(g).setup
				if path == "" {
					return
				}
				message := "¿Quieres ejecutar este instalador?\n\n" + path
				answer, _, _ := pMessageBoxW.Call(mainHWND, uintptr(unsafe.Pointer(utf16(message))), uintptr(unsafe.Pointer(utf16("Abrir instalador"))), 0x134)
				if answer == 6 {
					launchLocalGame(path)
				}
			case "files":
				closeGameDetails()
				ns.Lock()
				ns.CurrentGame = g.Name
				ns.Items = nil
				ns.Selected = map[int64]bool{}
				ns.Query = ""
				ns.Filter = "all"
				ns.ScrollY = 0
				ns.Unlock()
				setWindowText(searchHWND, "")
				go loadGameFiles(g.Name, true)
			case "install", "play", "uninstall":
				if hit.Key == "install" && chooseInstallPlatform(g.Name, hit.R) {
					return
				}
				if hit.Key == "uninstall" {
					msg := "¿Quieres abrir las opciones para desinstalar " + g.Name + "?"
					ret, _, _ := pMessageBoxW.Call(mainHWND, uintptr(unsafe.Pointer(utf16(msg))), uintptr(unsafe.Pointer(utf16("Confirmar desinstalación"))), 0x134)
					if ret != 6 {
						return
					}
				}
				go providerActionPost(g.Source, g.SourceID, g.LauncherID, g.Name, hit.Key)
			}
			return
		}
	}
}
func detailButton(hdc uintptr, r rect, label, key string, accent bool) {
	drawButton(hdc, r, label, accent)
	detailHits = append(detailHits, hitRect{R: r, Key: key})
}
// detailAction is a button of the game page. Without a key it only informs.
type detailAction struct {
	label, key, text string
	accent           bool
}

func gameDetailActions(g gameFolder, trailer string, otherInstall bool, otherInstalling []gameFolder) []detailAction {
	var actions []detailAction
	add := func(label, key string, accent bool) { actions = append(actions, detailAction{label: label, key: key, accent: accent}) }
	local := localGameFiles{}
	switch {
	case g.Source == "telegram":
		local = localFiles(g)
		if local.play != "" {
			add("Jugar", "local_play", true)
		} else if local.setup != "" {
			add("Abrir instalador", "local_setup", true)
		}
		add("Descargar juego", "download", local.play == "" && local.setup == "")
	case g.Source == "minecraft" && g.SourceID == "java":
		add("Jugar", "java_launcher", true)
		label := "Cambiar perfil"
		if javaProfile.Name != "" {
			label = javaProfile.Name
		}
		add(label+"  ▾", "java_profile", false)
		add("Abrir Prism", "java_prism", false)
	case g.Source == "microsoft" || g.Source == "minecraft":
		add("Jugar", "play", true)
	case g.Installing:
		add(installProgressLabel(g), "", false)
	case g.Installed != nil && *g.Installed:
		add("Jugar", "play", true)
	case g.Installed != nil:
		add("Instalar", "install", true)
	}
	if trailer != "" {
		actions = append(actions, detailAction{label: "▶ Ver vídeo", key: "trailer", text: trailer})
	}
	if g.Source == "telegram" {
		if local.play != "" && len(localLaunchChoices(g, local)) > 1 {
			label := "Cambiar modo de inicio"
			if len(xsemuLaunchChoices(g, local.folder)) > 0 {
				label = "Cambiar emulador"
			}
			add(label, "local_launch_mode", false)
		}
		if otherInstall {
			add("Instalar desde otra plataforma", "install_other", false)
		}
		for _, item := range otherInstalling {
			add(providerLabel(item.Source)+" · "+installProgressLabel(item), "", false)
		}
		add("Elegir ejecutable…", "local_executable", false)
		if local.play != "" && local.folder != "" {
			add("Desinstalar", "local_uninstall", false)
		}
	} else if g.Installed != nil && *g.Installed && !g.Installing && g.Source != "microsoft" && g.Source != "minecraft" {
		add("Desinstalar", "uninstall", false)
	}
	return actions
}

func gameDetailState(g gameFolder) string {
	switch {
	case g.Source == "telegram":
		local := localFiles(g)
		if local.play != "" {
			return "Detectado · " + filepath.Base(local.play)
		}
		if local.setup != "" {
			return "Instalador · " + filepath.Base(local.setup)
		}
		return fileCountLabel(g.FileCount) + " · " + humanSize(g.TotalSize)
	case g.Installing:
		return installProgressLabel(g)
	case g.Installed != nil && *g.Installed:
		return "Instalado · listo para jugar"
	}
	return "En tu biblioteca"
}

// detailBackdropArt prefers the wide artwork without a logo, then a capture:
// a small store header would look blurred across the window.
func detailBackdropArt(g gameFolder, m gameMetadata) *gameBitmap {
	art := gameShelfArt(groupedFolder{gameFolder: g, Variants: []gameFolder{g}})
	candidates := []string{art.Hero}
	if len(m.Screenshots) > 0 {
		candidates = append(candidates, m.Screenshots[0])
	}
	for _, target := range append(candidates, art.Wide, m.Cover, gameCover(g)) {
		if target == "" {
			continue
		}
		if bmp := getArtwork(target); bmp != nil {
			return bmp
		}
		if !artworkFailed(target) {
			return nil // Wait for the best one instead of showing several in a row.
		}
	}
	return nil
}

// detailThumbLayout picks the number of columns that gives the largest
// thumbnails beside the main picture.
func detailThumbLayout(count, width, height int) (columns, thumbW, thumbH int) {
	const gap = 12
	for c := 1; c <= 3; c++ {
		rows := (count + c - 1) / c
		w := min((width-gap*(c-1))/c, (height-gap*(rows-1))/max(1, rows)*16/9)
		if w > thumbW {
			columns, thumbW = c, w
		}
	}
	return max(1, columns), thumbW, thumbW * 9 / 16
}

func measureText(hdc uintptr, value string, width int, font uintptr) int {
	r := rect{0, 0, int32(width), 0}
	u, _ := syscall.UTF16FromString(strings.ReplaceAll(translateUI(value), "\x00", ""))
	old, _, _ := pSelectObject.Call(hdc, font)
	pDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), dtWordBreak|0x400)
	pSelectObject.Call(hdc, old)
	return int(r.Bottom - r.Top)
}

func drawGameDetails(hdc uintptr, w, h int) {
	g := *detailGame
	// Refresh install state without letting metadata alter ownership or launcher IDs.
	ns.RLock()
	for _, current := range ns.Folders {
		if current.Source == g.Source && current.SourceID == g.SourceID && current.Name == g.Name {
			g = current
			break
		}
	}
	scroll := ns.ScrollY
	ns.RUnlock()
	*detailGame = g
	detailHits = nil
	m, ready := cachedGameMetadata(g)
	if !ready || m.Cover == "" || m.Description == "" || len(m.Screenshots) == 0 {
		ns.RLock()
		for _, candidate := range ns.Folders {
			if candidate.Source == g.Source && candidate.SourceID == g.SourceID || gameGroupingKey(candidate) != gameGroupingKey(g) {
				continue
			}
			if other, ok := cachedGameMetadata(candidate); ok {
				m = mergeGameMetadata(m, other)
				ready = true
			} else {
				requestGameMetadata(candidate)
			}
		}
		ns.RUnlock()
	}
	trailer := findGameTrailer(g, m)
	if ready && m.Description != "" {
		m.Description = spanishDescription(m.Description)
	}
	if !ready || m.Cover == "" || m.Description == "" {
		requestGameMetadata(g)
	}
	const top = 78
	bottom := h - 20
	left, right := 32, w-32
	contentW := max(1, right-left)
	available := max(1, w-258)
	homeColumns := max(1, (available+16)/(243+16))
	homeCardWidth := (available - 16*(homeColumns-1)) / homeColumns
	recColumns := max(1, (contentW+16)/(homeCardWidth+16))
	otherInstall := false
	var otherInstalling []gameFolder
	var recommendations []gameFolder
	ns.RLock()
	if g.Source == "telegram" {
		otherInstall = len(installPlatformChoices(ns.Folders, g.Name)) > 0
		for _, candidate := range ns.Folders {
			if candidate.Source != "telegram" && candidate.Installing && sameGameTitle(candidate.Name, g.Name) {
				otherInstalling = append(otherInstalling, candidate)
			}
		}
	}
	for _, candidate := range ns.Folders {
		if candidate.Source == "telegram" && vaultSourceEnabled(candidate.Source) && !sameGameTitle(candidate.Name, g.Name) && candidate.FileCount > 0 {
			recommendations = append(recommendations, candidate)
			if len(recommendations) == recColumns*2 {
				break
			}
		}
	}
	ns.RUnlock()

	// Text block over the artwork.
	textW := min(contentW, max(520, min(760, w*48/100)))
	title := gameDisplayName(g)
	titleFont, titleH := fontBig, 80
	if textWidth(hdc, translateUI(title), fontBig) > textW {
		titleFont, titleH = fontHero, 48
	}
	tags := strings.Join(m.Genres, "   ·   ")
	if tags == "" {
		tags = "VIDEOJUEGO"
	}
	facts := make([]string, 0, 3)
	for _, fact := range []string{providerLabel(g.Source), m.Developer, m.Release} {
		if fact != "" {
			facts = append(facts, fact)
		}
	}
	summary := m.Description
	if summary == "" {
		summary = "Descripción no disponible."
	}
	// Prefer a complete sentence, with a bounded fallback when there is none.
	longDescription := len([]rune(summary)) > 300
	if runes := []rune(summary); longDescription && !detailDescriptionExpanded {
		short := string(runes[:300])
		if cut := strings.LastIndexAny(short, ".!? "); cut > 140 {
			short = short[:cut+1]
		}
		summary = strings.TrimSpace(short) + "…"
	}
	summaryH := max(20, measureText(hdc, summary, textW, fontBody))
	moreH := 0
	if longDescription {
		moreH = 26
	}
	actions := gameDetailActions(g, trailer, otherInstall, otherInstalling)
	buttons := make([]rect, len(actions)) // Relative to the first button.
	x, rowY := 0, 0
	for i, action := range actions {
		width := textWidth(hdc, translateUI(action.label), fontBody) + 40
		if action.accent {
			width = max(width, 170)
		}
		width = min(width, textW)
		if x > 0 && x+width > textW {
			x, rowY = 0, rowY+52
		}
		buttons[i] = rect{int32(x), int32(rowY), int32(x + width), int32(rowY + 42)}
		x += width + 10
	}
	buttonsH := 0
	if len(actions) > 0 {
		buttonsH = rowY + 42
	}
	blockH := 24 + titleH + 26 + 14 + summaryH + moreH + 16 + 24 + 12 + buttonsH
	heroH := max(top+18+blockH+30, h*56/100)

	// Gallery: one large picture and its thumbnails.
	pictures := detailGalleryPictures(g, m)
	if detailImage >= len(pictures) {
		detailImage = 0
	}
	thumbs := min(6, len(pictures))
	pictureH := max(240, min(620, min(contentW*62/100*9/16, bottom-top-40)))
	pictureW := pictureH * 16 / 9
	if pictureW > contentW {
		pictureW, pictureH = contentW, contentW*9/16
	}
	thumbColumns, thumbW, thumbH := 1, 0, 0
	if thumbs > 1 {
		thumbColumns, thumbW, thumbH = detailThumbLayout(thumbs, contentW-pictureW-16, pictureH)
	}
	recRows := (len(recommendations) + recColumns - 1) / recColumns
	contentH := heroH - top + pictureH + 12 + 40
	if len(recommendations) > 0 {
		contentH += 62 + recRows*(gameCardHeight+16)
	}
	maxScroll := max(0, contentH-(bottom-top))
	scroll = min(scroll, maxScroll)
	ns.Lock()
	ns.ScrollY = scroll
	ns.MaxScroll = maxScroll
	ns.Unlock()
	setScrollRange(mainHWND, maxScroll, max(1, bottom-top), scroll)

	drawDetailBackdrop(hdc, detailBackdropArt(g, m), w, heroH+90, scroll)
	detailButton(hdc, rect{28, 20, 164, 58}, "← Biblioteca", "back", false)
	hit := func(r rect, key, value string, id int) {
		detailHits = append(detailHits, hitRect{R: visibleCardRect(r, top, bottom), Key: key, Text: value, ID: int64(id)})
	}
	drawScrollableLayer(hdc, rect{0, top, int32(w), int32(bottom)}, func() {
		y := heroH - 30 - blockH - scroll
		line := func(value string, height int, font, color, flags uintptr) {
			text(hdc, value, rect{int32(left), int32(y), int32(left + textW), int32(y + height)}, font, color, flags)
			y += height
		}
		const single = dtSingleLine | dtVCenter | dtEndEllipsis
		line(tags, 24, fontSmall, cAccent2, single)
		line(title, titleH, titleFont, cText, single)
		line(strings.Join(facts, "  ·  "), 26, fontSmall, cMuted, single)
		y += 14
		line(summary, summaryH, fontBody, cText, dtWordBreak)
		if longDescription {
			label := "Ver más"
			if detailDescriptionExpanded {
				label = "Ver menos"
			}
			link := rect{int32(left), int32(y), int32(left+textWidth(hdc, translateUI(label), fontSmall)) + 4, int32(y + moreH)}
			text(hdc, label, link, fontSmall, cAccent2, dtSingleLine|dtVCenter)
			hit(link, "description_more", "", 0)
			y += moreH
		}
		y += 16
		drawProviderIcon(hdc, rect{int32(left), int32(y + 1), int32(left + 22), int32(y + 23)}, g.Source)
		text(hdc, gameDetailState(g), rect{int32(left + 31), int32(y), int32(left + textW), int32(y + 24)}, fontBody, cAccent2, single)
		y += 36
		for i, action := range actions {
			r := buttons[i]
			r = rect{r.Left + int32(left), r.Top + int32(y), r.Right + int32(left), r.Bottom + int32(y)}
			drawButton(hdc, r, action.label, action.accent)
			if action.key != "" {
				hit(r, action.key, action.text, 0)
			}
		}

		y = heroH - scroll
		picture := rect{int32(left), int32(y), int32(left + pictureW), int32(y + pictureH)}
		drawGlassPanel(hdc, picture, 24, 0)
		target := ""
		if len(pictures) > 0 {
			target = pictures[detailImage]
		}
		if !drawRoundedArtwork(hdc, picture, target, true, 24) {
			label := "Buscando imágenes del juego…"
			if ready && target == "" {
				label = "No se han encontrado imágenes verificadas"
			} else if target != "" {
				label = "Cargando imagen…"
				if artworkFailed(target) {
					label = "Imagen no disponible. Puedes elegir otra captura."
				}
			}
			text(hdc, label, picture, fontBody, cMuted, dtCenter|dtVCenter|dtSingleLine)
		}
		if count := len(pictures); count > 1 {
			cy := (picture.Top + picture.Bottom) / 2
			previous := rect{picture.Left + 14, cy - 27, picture.Left + 68, cy + 27}
			next := rect{picture.Right - 68, cy - 27, picture.Right - 14, cy + 27}
			drawGalleryArrow(hdc, visibleCardRect(previous, top, bottom), "◀")
			drawGalleryArrow(hdc, visibleCardRect(next, top, bottom), "▶")
			hit(previous, "image_previous", "", (detailImage+count-1)%count)
			hit(next, "image_next", "", (detailImage+1)%count)
			for i := 0; i < thumbs && thumbW >= 40; i++ {
				tx := left + pictureW + 16 + (i%thumbColumns)*(thumbW+12)
				ty := y + (i/thumbColumns)*(thumbH+12)
				r := rect{int32(tx), int32(ty), int32(tx + thumbW), int32(ty + thumbH)}
				drawGlassPanel(hdc, r, 16, 0)
				drawRoundedArtwork(hdc, r, pictures[i], false, 16)
				if i == detailImage {
					strokeRound(hdc, r, cAccent2, 2, 16)
				}
				hit(r, "image", "", i)
			}
		}
		y += pictureH + 12
		if m.SourceURL != "" {
			r := rect{int32(left), int32(y), int32(left) + detailInlineWidth(hdc, m.Source, fontSmall) + 2, int32(y + 30)}
			text(hdc, m.Source, r, fontSmall, glassMix(cMuted, cAccent2, glassHoverLevel(visibleCardRect(r, top, bottom))), dtSingleLine|dtVCenter)
			hit(r, "source", m.SourceURL, 0)
		} else if ready {
			r := rect{int32(left), int32(y), int32(left + 180), int32(y + 38)}
			drawButton(hdc, r, "Reintentar búsqueda", false)
			hit(r, "retry", "", 0)
		}
		if len(recommendations) == 0 {
			return
		}
		y += 52
		text(hdc, "Otros juegos de Telegram", rect{int32(left), int32(y), int32(right), int32(y + 36)}, fontTitle, cText, dtSingleLine|dtVCenter)
		for i, candidate := range recommendations {
			row := i / recColumns
			rowCount := min(recColumns, len(recommendations)-row*recColumns)
			gap := 16
			if rowCount == recColumns && rowCount > 1 {
				gap = (contentW - rowCount*homeCardWidth) / (rowCount - 1)
			}
			cx := left + (i%recColumns)*(homeCardWidth+gap)
			cy := y + 42 + row*(gameCardHeight+16)
			card := rect{int32(cx), int32(cy), int32(cx + homeCardWidth), int32(cy + gameCardHeight)}
			if card.Bottom < 74 || int(card.Top) > bottom+4 {
				continue
			}
			group := groupedFolder{gameFolder: candidate, Variants: []gameFolder{candidate}, LocalPlay: localFiles(candidate).play}
			drawCachedGameCard(hdc, card, group)
			activateCardButtons(candidate, card)
			button := rect{card.Left + 14, card.Bottom - 46, card.Right - 14, card.Bottom - 12}
			action := "recommendation_download"
			if group.LocalPlay != "" {
				action = "recommendation_play"
				drawGameActionButton(hdc, button, "Jugar")
			} else {
				drawQuietActionButton(hdc, button, "Descargar")
			}
			activeCardBounds, activeCardLevel = rect{}, 0
			detailHits = append(detailHits, hitRect{R: visibleCardRect(button, top, bottom), Key: action, Text: candidate.Name, SourceID: candidate.Source})
			detailHits = append(detailHits, hitRect{R: visibleCardRect(card, top, bottom), Key: "recommendation", Text: candidate.Name, SourceID: candidate.Source})
		}
	})
}

func gameCover(g gameFolder) string {
	if restored := restoredCoverURL(g.Name); restored != "" {
		return restored
	}
	if normalizedGameTitle(g.Name) == "fortnite" {
		return fortniteHorizontalCover
	}
	m, ok := cachedGameMetadata(g)
	if ok && m.Cover != "" {
		// Never substitute a gameplay screenshot for the store/key-art cover.
		// A failed cover stays blank until its own cached or refreshed image loads.
		return m.Cover
	}
	if g.Source == "steam" {
		if _, e := strconv.ParseUint(g.SourceID, 10, 32); e == nil {
			return "https://cdn.akamai.steamstatic.com/steam/apps/" + g.SourceID + "/header.jpg"
		}
	}
	return ""
}

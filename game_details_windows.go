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
	// Some sources only offer 240 px thumbnails. They are left out when there
	// are real captures of the same game.
	full := make([]string, 0, len(pictures))
	for _, image := range pictures {
		if !strings.Contains(image, ".240p.") {
			full = append(full, image)
		}
	}
	if len(full) >= 2 {
		pictures = full
	}
	// Show the cover only when no gameplay screenshot exists; don't make it look
	// like another gameplay capture in an otherwise populated gallery.
	if len(pictures) == 0 && m.Cover != "" {
		pictures = append(pictures, m.Cover)
	}
	return pictures
}

// detailPagePictures leaves out the capture that is already the backdrop.
func detailPagePictures(g gameFolder, m gameMetadata) []string {
	pictures := detailGalleryPictures(g, m)
	if len(pictures) > 3 && pictures[0] == m.Screenshots[0] && detailArt(g).Hero == "" {
		return pictures[1:]
	}
	return pictures
}

func moveDetailImage(forward bool) {
	if detailGame == nil {
		return
	}
	m, _ := cachedGameMetadata(*detailGame)
	count := len(detailPagePictures(*detailGame, m))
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
	detailNav.index, detailNav.hits = 0, nil
	detailNav.shown = libraryNav.shown // Opened with the keyboard or the gamepad.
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
			case "game_favorite", "game_collections":
				runOrganizeHit(hit)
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
			case "own_forget":
				forgetOwnGame(g)
			case "cover":
				toggleCover(g, hit.Text)
			case "install", "play", "uninstall":
				if g.Source == localSource {
					playOwnGame(g)
					return
				}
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
	} else if g.Installed != nil && *g.Installed && !g.Installing && canUninstall(g.Source) {
		add("Desinstalar", "uninstall", false)
	} else if g.Source == localSource {
		add("Quitar de Connectel", "own_forget", false)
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
		return "Instalado"
	}
	return "Sin instalar"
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

	// Left: the captures. Right: a panel with everything about the game, so
	// nothing important is below the end of the window.
	pictures := detailPagePictures(g, m)
	if detailImage >= len(pictures) {
		detailImage = 0
	}
	const perRow, gap = 6, 10
	height := max(200, bottom-top)
	galleryW := max(320, w-max(380, w*33/100)-left-24)
	thumbSize := func(width int) (int, int) {
		tw := (width - gap*(perRow-1)) / perRow
		return tw, tw * 9 / 16
	}
	stripH := func(width int) int {
		if len(pictures) < 2 {
			return 0
		}
		_, th := thumbSize(width)
		return th + gap
	}
	if galleryW*9/16+stripH(galleryW) > height {
		// A wide window: the panel takes what the captures cannot use.
		for galleryW > 320 && galleryW*9/16+stripH(galleryW) > height {
			galleryW -= 4
		}
	}
	pictureH := galleryW * 9 / 16
	thumbW, thumbH := thumbSize(galleryW)
	rows := 0
	if len(pictures) > 1 {
		rows = 1
		if len(pictures) > perRow && pictureH+2*(thumbH+gap) <= height {
			rows = 2
		}
	}
	galleryEnd := top + pictureH + rows*(thumbH+gap)
	panelX := left + galleryW + 24
	panelW := w - panelX
	infoX := panelX + 28
	infoW := min(820, w-32-infoX)

	// Panel: the artwork with the logo, or the name, in its corner.
	artH := max(190, min(panelW*60/100, h*38/100))
	title := gameDisplayName(g)
	backdrop := detailBackdropArt(g, m, panelW)
	var logo *glassSurface
	waitingLogo, lightShade := false, vaultPrefs.Light
	if target := detailArt(g).Logo; target != "" && backdrop != nil {
		picture := loadDetailPicture(target, false)
		if picture.bmp != nil {
			logo, lightShade = detailLogoSurface(picture.bmp, min(infoW-70, max(200, panelW*46/100)), artH*46/100)
		} else if !picture.done && time.Since(picture.started) < 1500*time.Millisecond {
			waitingLogo = true // Do not swap the name for the logo at once.
			time.AfterFunc(1500*time.Millisecond, func() { pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0) })
		}
	}
	const titleY = 26
	titleW := infoW - 60 // The bell is at the right.
	titleFont, titleLine := fontMid, 52
	titleLines := []string{title}
	if textWidth(hdc, translateUI(title), fontMid) > titleW {
		titleFont, titleLine = fontHero, 42
		titleLines = strings.Split(wrapCardTitle(hdc, title, titleW, fontHero), "\n")
	}
	titleH := titleLine * len(titleLines)
	if logo != nil {
		titleH = logo.height
	}
	if backdrop == nil && ready && len(pictures) == 0 {
		artH = titleY + titleH + 14 // No artwork is expected.
	}
	artH = max(artH, titleY+titleH+14)

	// Buttons: the main one takes the whole width and the rest share rows.
	actions := gameDetailActions(g, trailer, otherInstall, otherInstalling)
	if key := gameGroupingKey(g); key != "" {
		label := "☆ Favorito"
		if inList(vaultPrefs.Favorites, []string{key}) {
			label = "★ En favoritos"
		}
		actions = append(actions, detailAction{label: label, key: "game_favorite", text: key}, detailAction{label: "Colecciones  ▾", key: "game_collections", text: key})
	}
	detailNav.hits = nil
	buttons := make([]rect, len(actions)) // Relative to the first button.
	buttonsH := 0
	for i := 0; i < len(actions); {
		count, used := 0, 0
		for i+count < len(actions) {
			action := actions[i+count]
			width := textWidth(hdc, translateUI(action.label), fontBody) + 36
			if count > 0 && (action.accent || used+gap+width > infoW) {
				break
			}
			used += width + gap
			count++
			if action.accent {
				break
			}
		}
		buttonH := 42
		if actions[i].accent {
			buttonH = 50
		}
		width := (infoW - gap*(count-1)) / count
		even := true
		for k := i; k < i+count; k++ {
			even = even && textWidth(hdc, translateUI(actions[k].label), fontBody)+24 <= width
		}
		spare := (infoW - used + gap) / count
		x := 0
		for k := i; k < i+count; k++ {
			own := width
			if !even {
				own = textWidth(hdc, translateUI(actions[k].label), fontBody) + 36 + spare
			}
			if k == i+count-1 {
				own = infoW - x
			}
			buttons[k] = rect{int32(x), int32(buttonsH), int32(x + own), int32(buttonsH + buttonH)}
			x += own + gap
		}
		buttonsH += buttonH + gap
		i += count
	}
	facts := gamePlayFacts(g, time.Now())
	factX := make([]int, len(facts))
	factRow := make([]int, len(facts))
	factsH, x := 0, 0
	for i, fact := range facts {
		width := max(textWidth(hdc, translateUI(fact.label), fontSmall), textWidth(hdc, translateUI(fact.value), fontBody)) + 32
		if x > 0 && x+width-32 > infoW {
			x, factsH = 0, factsH+54
		}
		factX[i], factRow[i] = x, factsH
		x += width
	}
	factsH += 44

	// The description gives way so the buttons are always on screen.
	full := plainDescription.Replace(m.Description)
	if full == "" && !ready {
		full = "Buscando información del juego…"
	}
	summary, summaryH, longDescription := "", 0, false
	for _, limit := range []int{420, 300, 210, 140, 90} {
		summary, longDescription = full, len([]rune(full)) > limit
		if longDescription && !detailDescriptionExpanded {
			summary = shortDescription(full, limit)
		}
		summaryH = 0
		if summary != "" {
			summaryH = 38 + measureText(hdc, summary, infoW, fontRead) + 18
		}
		if longDescription {
			summaryH += 22
		}
		if detailDescriptionExpanded || artH+summaryH+buttonsH+12+factsH <= bottom {
			break
		}
	}
	info := gameInfoFacts(g, m)
	const infoValueX = 118
	infoRowH := make([]int, len(info))
	infoY := artH + summaryH + buttonsH + 12 + factsH + 20
	panelEnd := infoY + 16 + 44 // Source or retry.
	for i, fact := range info {
		infoRowH[i] = max(20, measureText(hdc, fact.value, infoW-infoValueX, fontBody)) + 8
		panelEnd += infoRowH[i]
	}

	bodyEnd := max(panelEnd+20, galleryEnd+20)
	recRows := (len(recommendations) + recColumns - 1) / recColumns
	contentH := bodyEnd - 20 - top
	recommendationsY := max(h, bodyEnd) + 8
	if len(recommendations) > 0 {
		contentH = recommendationsY - top + 42 + recRows*(gameCardHeight+16)
	}
	maxScroll := max(0, contentH-(bottom-top))
	scroll = min(scroll, maxScroll)
	ns.Lock()
	ns.ScrollY = scroll
	ns.MaxScroll = maxScroll
	ns.Unlock()
	setScrollRange(mainHWND, maxScroll, max(1, bottom-top), scroll)

	// The shade reaches a little further than the logo or the name.
	nameW := 0
	if logo != nil {
		nameW = logo.width
	} else {
		for _, value := range titleLines {
			nameW = max(nameW, textWidth(hdc, value, titleFont))
		}
	}
	reach := max(panelW*60/100, (28+nameW)*155/100)
	panelBottom := int32(min(h, recommendationsY-8-scroll))
	fill(hdc, rect{int32(panelX), 0, int32(w), panelBottom}, cPanel)
	drawDetailBanner(hdc, backdrop, panelX, panelW, artH, reach, lightShade, scroll)
	fill(hdc, rect{int32(panelX), 0, int32(panelX + 1), panelBottom}, cLine)
	const single = dtSingleLine | dtVCenter | dtEndEllipsis
	if logo != nil {
		y := titleY - scroll
		glassBlend(hdc, rect{int32(infoX), int32(y), int32(infoX + logo.width), int32(y + logo.height)}, logo, 255)
	} else if !waitingLogo {
		for i, value := range titleLines {
			y := titleY + i*titleLine - scroll
			text(hdc, value, rect{int32(infoX), int32(y), int32(infoX + titleW), int32(y + titleLine)}, titleFont, cText, single)
		}
	}
	detailButton(hdc, rect{28, 20, 164, 58}, "← Biblioteca", "back", false)
	hit := func(r rect, key, value string, id int) {
		detailHits = append(detailHits, hitRect{R: visibleCardRect(r, top, bottom), Key: key, Text: value, ID: int64(id)})
	}
	drawScrollableLayer(hdc, rect{0, top, int32(w), int32(bottom)}, func() {
		// Panel: description, buttons and facts.
		y := artH - scroll
		if summary != "" {
			text(hdc, "Acerca del juego", rect{int32(infoX), int32(y - 2), int32(infoX + infoW), int32(y + 30)}, fontTitle, cText, single)
			end := y + summaryH - 14
			if longDescription {
				end -= 24
				label := "Ver más"
				if detailDescriptionExpanded {
					label = "Ver menos"
				}
				link := rect{int32(infoX), int32(end), int32(infoX+textWidth(hdc, translateUI(label), fontSmall)) + 4, int32(end + 24)}
				text(hdc, label, link, fontSmall, cAccent2, dtSingleLine|dtVCenter)
				hit(link, "description_more", "", 0)
			}
			text(hdc, summary, rect{int32(infoX), int32(y + 38), int32(infoX + infoW), int32(end)}, fontRead, glassMix(cText, cMuted, 0.3), dtWordBreak)
		}
		y += summaryH
		for i, action := range actions {
			r := buttons[i]
			r = rect{r.Left + int32(infoX), r.Top + int32(y), r.Right + int32(infoX), r.Bottom + int32(y)}
			drawButton(hdc, r, action.label, action.accent)
			if action.key != "" {
				hit(r, action.key, action.text, 0)
				if detailNav.shown && len(detailNav.hits) == detailNav.index {
					strokeRound(hdc, r, cText, 2, 20)
				}
				detailNav.hits = append(detailNav.hits, detailHits[len(detailHits)-1])
			}
		}
		y += buttonsH + 12
		for i, fact := range facts {
			x, fy := infoX+factX[i], y+factRow[i]
			text(hdc, fact.label, rect{int32(x), int32(fy), int32(infoX + infoW), int32(fy + 20)}, fontSmall, cMuted, single)
			text(hdc, fact.value, rect{int32(x), int32(fy + 20), int32(infoX + infoW), int32(fy + 44)}, fontBody, cText, single)
		}
		y = infoY - scroll
		fill(hdc, rect{int32(infoX), int32(y), int32(infoX + infoW), int32(y + 1)}, cLine)
		y += 16
		for i, fact := range info {
			text(hdc, fact.label, rect{int32(infoX), int32(y), int32(infoX + infoValueX - 8), int32(y + 20)}, fontBody, cMuted, single)
			text(hdc, fact.value, rect{int32(infoX + infoValueX), int32(y), int32(infoX + infoW), int32(y + infoRowH[i])}, fontBody, cText, dtWordBreak)
			y += infoRowH[i]
		}
		if m.SourceURL != "" {
			r := rect{int32(infoX), int32(y + 4), int32(infoX) + detailInlineWidth(hdc, m.Source, fontSmall) + 2, int32(y + 34)}
			text(hdc, m.Source, r, fontSmall, glassMix(cMuted, cAccent2, glassHoverLevel(visibleCardRect(r, top, bottom))), dtSingleLine|dtVCenter)
			hit(r, "source", m.SourceURL, 0)
		} else if ready && (m.Description == "" || len(pictures) < 2) {
			r := rect{int32(infoX), int32(y + 4), int32(infoX + 180), int32(y + 42)}
			drawButton(hdc, r, "Reintentar búsqueda", false)
			hit(r, "retry", "", 0)
		}

		// Captures.
		y = top - scroll
		picture := rect{int32(left), int32(y), int32(left + galleryW), int32(y + pictureH)}
		target := ""
		if len(pictures) > 0 {
			target = pictures[detailImage]
		}
		if target == "" && ready {
			saved := glassClip(hdc, picture, 16)
			drawPlaceholderCover(hdc, picture, title, g.Source, true)
			pRestoreDC.Call(hdc, saved)
		} else {
			drawGlassPanel(hdc, picture, 16, 0)
			// Captures fill the frame; a cover of another shape is shown whole.
			whole := false
			if bmp := getArtwork(target); bmp != nil {
				shape := float64(bmp.width) / float64(bmp.height)
				whole = target == m.Cover && (shape < 1.5 || shape > 2)
			}
			if !drawDetailCapture(hdc, picture, target, whole, 16) {
				label := "Buscando imágenes del juego…"
				if target != "" {
					label = "Cargando imagen…"
					if artworkFailed(target) {
						label = "Imagen no disponible. Puedes elegir otra captura."
					}
				}
				text(hdc, label, picture, fontBody, cMuted, dtCenter|dtVCenter|dtSingleLine)
			}
		}
		if bmp := getArtwork(target); bmp != nil && gameGroupingKey(g) != "" && (target != m.Cover || chosenCover(g) != "") {
			label := "Usar como portada"
			if chosenCover(g) == target {
				label = "✓ Es la portada"
			}
			pill := rect{picture.Right - 14 - int32(textWidth(hdc, translateUI(label), fontSmall)+32), picture.Top + 14, picture.Right - 14, picture.Top + 46}
			visible := visibleCardRect(pill, top, bottom)
			if visible.Bottom-visible.Top == pill.Bottom-pill.Top {
				roundFill(hdc, pill, glassMix(rgb(20, 24, 38), cAction, cachedHoverLevel(glassHoverLevel(pill))), 32)
				text(hdc, label, pill, fontSmall, rgb(255, 255, 255), dtCenter|dtVCenter|dtSingleLine)
				hit(pill, "cover", target, 0)
			}
		}
		if count := len(pictures); count > 1 {
			cy := (picture.Top + picture.Bottom) / 2
			previous := rect{picture.Left + 14, cy - 27, picture.Left + 68, cy + 27}
			next := rect{picture.Right - 68, cy - 27, picture.Right - 14, cy + 27}
			drawGalleryArrow(hdc, visibleCardRect(previous, top, bottom), "◀")
			drawGalleryArrow(hdc, visibleCardRect(next, top, bottom), "▶")
			hit(previous, "image_previous", "", (detailImage+count-1)%count)
			hit(next, "image_next", "", (detailImage+1)%count)
			strip := perRow * rows
			first := detailImage / strip * strip
			for i := first; i < count && i < first+strip; i++ {
				tx, ty := left+(i-first)%perRow*(thumbW+gap), y+pictureH+gap+(i-first)/perRow*(thumbH+gap)
				r := rect{int32(tx), int32(ty), int32(tx + thumbW), int32(ty + thumbH)}
				drawGlassPanel(hdc, r, 10, 0)
				drawRoundedArtwork(hdc, r, pictures[i], false, 10)
				if i == detailImage {
					strokeRound(hdc, r, cAccent2, 2, 10)
				}
				hit(r, "image", "", i)
			}
		}
		if len(recommendations) == 0 {
			return
		}
		y = recommendationsY - scroll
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
	if chosen := chosenCover(g); chosen != "" {
		return chosen
	}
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

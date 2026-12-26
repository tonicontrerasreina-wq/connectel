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

	// Banner: the artwork with the logo, or the name, in its corner.
	bannerH := bannerHeight(w, h)
	titleW := min(contentW, max(340, w*34/100))
	title := gameDisplayName(g)
	backdrop := detailBackdropArt(g, m, w)
	var logo *glassSurface
	waitingLogo, lightShade := false, vaultPrefs.Light
	if target := detailArt(g).Logo; target != "" && backdrop != nil {
		picture := loadDetailPicture(target, false)
		if picture.bmp != nil {
			logo, lightShade = detailLogoSurface(picture.bmp, titleW, bannerH*42/100)
		} else if !picture.done && time.Since(picture.started) < 1500*time.Millisecond {
			waitingLogo = true // Do not swap the name for the logo at once.
			time.AfterFunc(1500*time.Millisecond, func() { pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0) })
		}
	}
	titleFont, titleLine := fontBig, 78
	titleLines := []string{title}
	if textWidth(hdc, translateUI(title), fontBig) > titleW {
		titleFont, titleLine = fontMid, 52
		titleLines = strings.Split(wrapCardTitle(hdc, title, titleW, fontMid), "\n")
		if len(titleLines) > 2 {
			titleFont, titleLine = fontHero, 42
			titleLines = strings.Split(wrapCardTitle(hdc, title, titleW, fontHero), "\n")
		}
	}
	titleH := titleLine * len(titleLines)
	if logo != nil {
		titleH = logo.height
	}
	if backdrop == nil && ready && len(detailPagePictures(g, m)) == 0 {
		bannerH = top + 40 + titleH + 28 // No picture is expected.
	}

	// Bar with the buttons and, at their right or below, the play facts.
	const barPad = 18
	facts := gamePlayFacts(g, time.Now())
	factX := make([]int, len(facts))
	factsW := 0
	for i, fact := range facts {
		factX[i] = factsW
		factsW += max(textWidth(hdc, translateUI(fact.label), fontSmall), textWidth(hdc, translateUI(fact.value), fontBody)) + 36
	}
	actions := gameDetailActions(g, trailer, otherInstall, otherInstalling)
	buttons := make([]rect, len(actions)) // Relative to the first button.
	x, rowY := 0, 0
	for i, action := range actions {
		width := textWidth(hdc, translateUI(action.label), fontBody) + 40
		if action.accent {
			width = max(width, 200)
		}
		width = min(width, contentW)
		if x > 0 && x+width > contentW {
			x, rowY = 0, rowY+56
		}
		buttons[i] = rect{int32(x), int32(rowY), int32(x + width), int32(rowY + 46)}
		x += width + 10
	}
	factsLeft, factsY := left+x+26, rowY+1
	barH := barPad*2 + rowY + 46
	if factsLeft+factsW > right {
		factsLeft, factsY = left, rowY+58
		barH += 56
	}

	// Below: the gallery and, beside it, the text about the game.
	pictures := detailPagePictures(g, m)
	if len(pictures) == 1 && pictures[0] == m.Cover && detailArt(g).Hero != "" {
		pictures = nil // The banner already shows it better.
	}
	if detailImage >= len(pictures) {
		detailImage = 0
	}
	const strip = 6
	beside := contentW >= 880
	galleryW := contentW
	if beside {
		galleryW = contentW * 64 / 100
	}
	pictureH := min(galleryW*9/16, max(240, bottom-top-110))
	galleryW = pictureH * 16 / 9
	thumbW := (galleryW - 10*(strip-1)) / strip
	thumbH := thumbW * 9 / 16
	galleryH := pictureH
	if len(pictures) > 1 {
		galleryH += 10 + thumbH
	}
	infoX, infoW := left, contentW
	if len(pictures) == 0 && ready {
		pictureH, galleryH = 0, 0 // An empty frame would only take space.
		infoW = min(contentW, 760)
	} else if beside {
		infoX = left + galleryW + 32
		infoW = right - infoX
	}
	summary := plainDescription.Replace(m.Description)
	if summary == "" && !ready {
		summary = "Buscando información del juego…"
	}
	const summaryLimit = 420
	longDescription := len([]rune(summary)) > summaryLimit
	if !detailDescriptionExpanded {
		summary = shortDescription(summary, summaryLimit)
	}
	summaryH := 0
	if summary != "" {
		summaryH = 38 + measureText(hdc, summary, infoW, fontRead) + 8
	}
	if longDescription {
		summaryH += 26
	}
	info := gameInfoFacts(g, m)
	infoValueX := 124
	infoRowH := make([]int, len(info))
	infoH := summaryH + 12
	for i, fact := range info {
		infoRowH[i] = max(20, measureText(hdc, fact.value, infoW-infoValueX, fontBody)) + 10
		infoH += infoRowH[i]
	}
	infoH += 48 // Source or retry.
	bodyY := bannerH + barH + 24
	galleryY, infoY := bodyY, bodyY
	bodyH := max(galleryH, infoH)
	if infoX == left && pictureH > 0 {
		infoY += galleryH + 22
		bodyH = galleryH + 22 + infoH
	}
	recRows := (len(recommendations) + recColumns - 1) / recColumns
	contentH := bodyY - top + bodyH + 12
	if len(recommendations) > 0 {
		contentH += 58 + recRows*(gameCardHeight+16)
	}
	maxScroll := max(0, contentH-(bottom-top))
	scroll = min(scroll, maxScroll)
	ns.Lock()
	ns.ScrollY = scroll
	ns.MaxScroll = maxScroll
	ns.Unlock()
	setScrollRange(mainHWND, maxScroll, max(1, bottom-top), scroll)

	drawDetailBanner(hdc, backdrop, w, bannerH, min(w*62/100, titleW*165/100), lightShade, scroll)
	const single = dtSingleLine | dtVCenter | dtEndEllipsis
	titleY := bannerH - 30 - titleH - scroll
	if logo != nil {
		glassBlend(hdc, rect{int32(left), int32(titleY), int32(left + logo.width), int32(titleY + logo.height)}, logo, 255)
	} else if !waitingLogo {
		for i, value := range titleLines {
			text(hdc, value, rect{int32(left), int32(titleY + i*titleLine), int32(left + titleW), int32(titleY + (i+1)*titleLine)}, titleFont, cText, single)
		}
	}
	detailButton(hdc, rect{28, 20, 164, 58}, "← Biblioteca", "back", false)
	hit := func(r rect, key, value string, id int) {
		detailHits = append(detailHits, hitRect{R: visibleCardRect(r, top, bottom), Key: key, Text: value, ID: int64(id)})
	}
	drawScrollableLayer(hdc, rect{0, top, int32(w), int32(bottom)}, func() {
		y := bannerH - scroll
		fill(hdc, rect{0, int32(y), int32(w), int32(y + barH)}, cPanel)
		fill(hdc, rect{0, int32(y + barH - 1), int32(w), int32(y + barH)}, cLine)
		y += barPad
		for i, action := range actions {
			r := buttons[i]
			r = rect{r.Left + int32(left), r.Top + int32(y), r.Right + int32(left), r.Bottom + int32(y)}
			drawButton(hdc, r, action.label, action.accent)
			if action.key != "" {
				hit(r, action.key, action.text, 0)
			}
		}
		for i, fact := range facts {
			x, fy := factsLeft+factX[i], y+factsY
			text(hdc, fact.label, rect{int32(x), int32(fy), int32(right), int32(fy + 20)}, fontSmall, cMuted, single)
			text(hdc, fact.value, rect{int32(x), int32(fy + 20), int32(right), int32(fy + 44)}, fontBody, cText, single)
		}

		// Text about the game.
		y = infoY - scroll
		if summary != "" {
			text(hdc, "Acerca del juego", rect{int32(infoX), int32(y - 4), int32(infoX + infoW), int32(y + 28)}, fontTitle, cText, single)
			end := y + summaryH
			if longDescription {
				end -= 26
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
		y += summaryH + 12
		for i, fact := range info {
			text(hdc, fact.label, rect{int32(infoX), int32(y), int32(infoX + infoValueX - 8), int32(y + 20)}, fontBody, cMuted, single)
			text(hdc, fact.value, rect{int32(infoX + infoValueX), int32(y), int32(infoX + infoW), int32(y + infoRowH[i])}, fontBody, cText, dtWordBreak)
			y += infoRowH[i]
		}
		if m.SourceURL != "" {
			r := rect{int32(infoX), int32(y + 6), int32(infoX) + detailInlineWidth(hdc, m.Source, fontSmall) + 2, int32(y + 36)}
			text(hdc, m.Source, r, fontSmall, glassMix(cMuted, cAccent2, glassHoverLevel(visibleCardRect(r, top, bottom))), dtSingleLine|dtVCenter)
			hit(r, "source", m.SourceURL, 0)
		} else if ready {
			r := rect{int32(infoX), int32(y + 6), int32(infoX + 180), int32(y + 44)}
			drawButton(hdc, r, "Reintentar búsqueda", false)
			hit(r, "retry", "", 0)
		}

		y = galleryY - scroll
		picture := rect{int32(left), int32(y), int32(left + galleryW), int32(y + pictureH)}
		target := ""
		if len(pictures) > 0 {
			target = pictures[detailImage]
		}
		if pictureH > 0 {
			drawGlassPanel(hdc, picture, 16, 0)
		}
		// Captures fill the frame; a cover of another shape is shown whole.
		whole := false
		if bmp := getArtwork(target); bmp != nil {
			shape := float64(bmp.width) / float64(bmp.height)
			whole = target == m.Cover && (shape < 1.5 || shape > 2)
		}
		if pictureH > 0 && !drawRoundedArtwork(hdc, picture, target, whole, 16) {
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
			first := detailImage / strip * strip
			for i := first; i < count && i < first+strip; i++ {
				tx, ty := left+(i-first)*(thumbW+10), y+pictureH+10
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
		y = bodyY + bodyH + 12 - scroll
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

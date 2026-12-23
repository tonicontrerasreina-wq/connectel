//go:build windows

package main

import (
	"fmt"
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
	size := 23 + int(6*pulse+0.5)
	font, _, _ := pCreateFontW.Call(^uintptr(size-1), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16("Segoe UI Symbol"))))
	if font == 0 {
		font = fontTitle
	}
	text(hdc, glyph, bounds, font, glassMix(cText, cAccent2, level), dtCenter|dtVCenter|dtSingleLine)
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
	if frameBuffer != nil {
		x, y := glassMouse.X, glassMouse.Y
		if x < 0 || y < 0 {
			x, y = int32(frameBuffer.width/2), int32(frameBuffer.height/2)
		}
		startRadialTransition(x, y)
	}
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
	detailButton(hdc, rect{28, 20, 164, 58}, "← Biblioteca", "back", false)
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
	bottom := h - 20
	left, right := 32, w-32
	available := max(1, w-258)
	homeColumns := max(1, (available+16)/(243+16))
	homeCardWidth := (available - 16*(homeColumns-1)) / homeColumns
	recColumns := max(1, (right-left+16)/(homeCardWidth+16))
	var otherInstallChoices []gameFolder
	var otherInstalling []gameFolder
	var recommendations []gameFolder
	ns.RLock()
	if g.Source == "telegram" {
		otherInstallChoices = installPlatformChoices(ns.Folders, g.Name)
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
	// Active downloads live inside the notification center.
	job, show := downloadJob{}, false
	var notice rect
	if show {
		notice = downloadNoticeBounds(w, h, downloadMinimized[job.ID] && !downloadFinished(job))
	}
	sideW := 264
	mainW := right - left - sideW - 28
	summary := m.Description
	if summary == "" {
		summary = "Descripción no disponible."
	}
	// Keep the right-hand panel within the gallery for unusually long store text.
	// Prefer a complete sentence, with a bounded fallback when there is none.
	longDescription := len([]rune(summary)) > 220
	if runes := []rune(summary); longDescription && !detailDescriptionExpanded {
		short := string(runes[:220])
		if cut := strings.LastIndexAny(short, ".!? "); cut > 100 {
			short = short[:cut+1]
		}
		summary = strings.TrimSpace(short) + "…"
	}
	measure := rect{0, 0, int32(sideW), 0}
	u, _ := syscall.UTF16FromString(strings.ReplaceAll(summary, "\x00", ""))
	oldFont, _, _ := pSelectObject.Call(hdc, fontSmall)
	pDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&measure)), dtWordBreak|0x400)
	pSelectObject.Call(hdc, oldFont)
	summaryH := max(24, int(measure.Bottom-measure.Top))
	descriptionControlH := 0
	if longDescription {
		descriptionControlH = 24
	}
	actionCount := 0
	if g.Source == "telegram" {
		local := localFiles(g)
		actionCount = 2
		if len(otherInstallChoices) > 0 {
			actionCount++
		}
		actionCount += len(otherInstalling)
		if local.play != "" || local.setup != "" {
			actionCount++
		}
		if local.play != "" && len(localLaunchChoices(g, local)) > 1 {
			actionCount++
		}
		if local.play != "" && local.folder != "" {
			actionCount++
		}
	} else if g.Source == "minecraft" && g.SourceID == "java" {
		actionCount = 3
	} else if g.Source == "microsoft" || g.Source == "minecraft" {
		actionCount = 1
	} else if g.Installed != nil {
		actionCount = 1
		if *g.Installed {
			actionCount++
		}
	}
	lines := 1 // Platform.
	if m.Developer != "" {
		lines++
	}
	if m.Release != "" {
		lines++
	}
	heroH := max(420, 132+summaryH+descriptionControlH+6+22+4+actionCount*42+10+lines*20+12)
	thumbW := min(150, max(45, (mainW-10*5)/6))
	thumbH := thumbW * 9 / 16
	recRows := (len(recommendations) + recColumns - 1) / recColumns
	sideHeight := heroH
	contentH := 104 + sideHeight + thumbH + 70
	if len(recommendations) > 0 {
		contentH += 80 + recRows*304
	}
	if show && contentH > int(notice.Top)-78 {
		contentH += int(notice.Bottom-notice.Top) + 16
	}
	maxScroll := max(0, contentH-(bottom-78))
	scroll = min(scroll, maxScroll)
	ns.Lock()
	ns.ScrollY = scroll
	ns.MaxScroll = maxScroll
	ns.Unlock()
	setScrollRange(mainHWND, maxScroll, max(1, bottom-78), scroll)
	drawScrollableLayer(hdc, rect{0, 78, int32(w), int32(bottom)}, func() {
		y := 92 - scroll
		text(hdc, gameDisplayName(g), rect{int32(left), int32(y), int32(right), int32(y + 48)}, fontTitle, cText, dtSingleLine|dtVCenter|dtEndEllipsis)
		tags := strings.Join(m.Genres, "   ·   ")
		if tags == "" {
			tags = "VIDEOJUEGO  ·  " + strings.ToUpper(providerLabel(g.Source))
		}
		text(hdc, tags, rect{int32(left), int32(y + 50), int32(right), int32(y + 74)}, fontSmall, cMuted, dtSingleLine|dtEndEllipsis)
		y += 90
		hero := rect{int32(left), int32(y), int32(left + mainW), int32(y + heroH)}
		drawGlassPanel(hdc, hero, 24, 0)
		pictures := detailGalleryPictures(g, m)
		if detailImage >= len(pictures) {
			detailImage = 0
		}
		target := ""
		if len(pictures) > 0 {
			target = pictures[detailImage]
		}
		if !drawRoundedArtwork(hdc, hero, target, true, 24) {
			label := "Buscando imágenes del juego…"
			if ready && target == "" {
				label = "No se han encontrado imágenes verificadas"
			} else if target != "" {
				label = "Cargando imagen…"
				artwork.Lock()
				failed := !artwork.failed[target].IsZero()
				artwork.Unlock()
				if failed {
					label = "Imagen no disponible. Puedes elegir otra captura."
				}
			}
			text(hdc, label, hero, fontBody, cMuted, dtCenter|dtVCenter|dtSingleLine)
		}
		if len(pictures) > 1 {
			cy := (hero.Top + hero.Bottom) / 2
			previous := rect{hero.Left + 14, cy - 27, hero.Left + 68, cy + 27}
			next := rect{hero.Right - 68, cy - 27, hero.Right - 14, cy + 27}
			drawGalleryArrow(hdc, visibleCardRect(previous, 78, bottom), "◀")
			drawGalleryArrow(hdc, visibleCardRect(next, 78, bottom), "▶")
			detailHits = append(detailHits,
				hitRect{R: visibleCardRect(previous, 78, bottom), Key: "image_previous", ID: int64((detailImage + len(pictures) - 1) % len(pictures))},
				hitRect{R: visibleCardRect(next, 78, bottom), Key: "image_next", ID: int64((detailImage + 1) % len(pictures))})
		}
		if trailer != "" {
			button := rect{hero.Left + 18, hero.Bottom - 51, hero.Left + 165, hero.Bottom - 12}
			drawButton(hdc, button, "▶ Ver vídeo", true)
			detailHits = append(detailHits, hitRect{R: visibleCardRect(button, 78, bottom), Key: "trailer", Text: trailer})
		}
		sx := left + mainW + 28
		sidePanel := rect{int32(sx - 12), int32(y), int32(right + 12), int32(y + heroH)}
		drawGlassPanel(hdc, sidePanel, 24, 0)
		cover := rect{sidePanel.Left + 1, sidePanel.Top + 1, sidePanel.Right - 1, int32(y + 124)}
		roundFill(hdc, cover, cPanel, 10)
		coverTarget := m.Cover
		if coverTarget == "" {
			coverTarget = cardGameCover(g, int(cover.Right-cover.Left), int(cover.Bottom-cover.Top))
		}
		if !drawRoundedArtworkMode(hdc, cover, coverTarget, false, coverCanFitWithoutCropping(coverTarget, int(cover.Right-cover.Left), int(cover.Bottom-cover.Top)), 22) {
			cx, cy := (cover.Left+cover.Right)/2, (cover.Top+cover.Bottom)/2
			drawProviderIcon(hdc, rect{cx - 20, cy - 20, cx + 20, cy + 20}, g.Source)
		}
		state := "En tu biblioteca"
		if g.Source == "telegram" {
			state = fmt.Sprintf("%d archivos · %s", g.FileCount, humanSize(g.TotalSize))
			if local := localFiles(g); local.play != "" {
				state = "Detectado · " + filepath.Base(local.play)
			} else if local.setup != "" {
				state = "Instalador · " + filepath.Base(local.setup)
			}
		} else if g.Installing {
			state = installProgressLabel(g) + " · " + providerLabel(g.Source)
		} else if g.Installed != nil && *g.Installed {
			state = "Instalado · listo para jugar"
		}
		text(hdc, summary, rect{int32(sx), int32(y + 132), int32(right), int32(y + 132 + summaryH)}, fontSmall, cText, dtWordBreak)
		if longDescription {
			label := "… Ver más"
			if detailDescriptionExpanded {
				label = "Ver menos"
			}
			x := int32(sx)
			link := rect{x, int32(y + 132 + summaryH), x + detailInlineWidth(hdc, label, fontSmall) + 4, int32(y + 132 + summaryH + 24)}
			text(hdc, label, link, fontSmall, cAccent2, dtSingleLine|dtVCenter)
			detailHits = append(detailHits, hitRect{R: visibleCardRect(link, 78, bottom), Key: "description_more"})
		}
		stateY := y + 132 + summaryH + descriptionControlH + 6
		text(hdc, state, rect{int32(sx), int32(stateY), int32(right), int32(stateY + 22)}, fontSmall, cAccent2, dtSingleLine|dtVCenter|dtEndEllipsis)
		by := stateY + 26
		addAction := func(label, key string, accent bool) {
			r := rect{int32(sx), int32(by), int32(right), int32(by + 36)}
			if accent {
				drawGameActionButton(hdc, r, label)
			} else {
				drawButton(hdc, r, label, false)
			}
			detailHits = append(detailHits, hitRect{R: visibleCardRect(r, 78, bottom), Key: key})
			by += 42
		}
		if g.Source == "telegram" {
			local := localFiles(g)
			if local.play != "" {
				addAction("Jugar", "local_play", true)
				if len(localLaunchChoices(g, local)) > 1 {
					label := "Cambiar modo de inicio"
					if len(xsemuLaunchChoices(g, local.folder)) > 0 { label = "Cambiar emulador" }
					addAction(label, "local_launch_mode", false)
				}
			} else if local.setup != "" {
				addAction("Abrir instalador", "local_setup", true)
			}
			addAction("Descargar juego", "download", local.play == "" && local.setup == "")
			addAction("Elegir ejecutable…", "local_executable", false)
			if len(otherInstallChoices) > 0 {
				addAction("Instalar desde otra plataforma", "install_other", false)
			}
			for _, item := range otherInstalling {
				r := rect{int32(sx), int32(by), int32(right), int32(by + 36)}
				drawButton(hdc, r, providerLabel(item.Source)+" · "+installProgressLabel(item), false)
				by += 42
			}
			if local.play != "" && local.folder != "" {
				addAction("Desinstalar", "local_uninstall", false)
			}
		} else if g.Source == "microsoft" {
			addAction("Jugar", "play", true)
		} else if g.Source == "minecraft" && g.SourceID == "java" {
			label := "Cambiar perfil"
			if javaProfile.Name != "" {
				label = javaProfile.Name
			}
			addAction(label+"  ▾", "java_profile", false)
			addAction("Jugar", "java_launcher", true)
			addAction("Abrir Prism", "java_prism", false)
		} else if g.Source == "minecraft" {
			addAction("Jugar", "play", true)
		} else if g.Installing {
			r := rect{int32(sx), int32(by), int32(right), int32(by + 36)}
			drawButton(hdc, r, installProgressLabel(g), false)
			by += 42
		} else if g.Installed != nil {
			if *g.Installed {
				addAction("Jugar", "play", true)
				addAction("Desinstalar", "uninstall", false)
			} else {
				addAction("Instalar", "install", true)
			}
		}
		by += 10
		for _, line := range []string{providerLabel(g.Source), m.Developer, m.Release} {
			if line != "" {
				text(hdc, line, rect{int32(sx), int32(by), int32(right), int32(by + 19)}, fontSmall, cMuted, dtSingleLine|dtEndEllipsis)
				by += 20
			}
		}
		strokeRound(hdc, sidePanel, glassMix(cLine, cAccent, 0.2), 1, 24)
		ty := y + heroH + 14
		for i, picture := range pictures {
			if i >= 6 {
				break
			}
			x := left + i*(thumbW+10)
			r := rect{int32(x), int32(ty), int32(x + thumbW), int32(ty + thumbH)}
			drawGlassPanel(hdc, r, 14, 0)
			drawRoundedArtwork(hdc, r, picture, false, 14)
			if i == detailImage {
				strokeRound(hdc, r, cAccent2, 2, 4)
			}
			detailHits = append(detailHits, hitRect{R: visibleCardRect(r, 78, bottom), Key: "image", ID: int64(i)})
		}
		dy := ty + thumbH + 12
		if m.SourceURL != "" {
			label := m.Source
			r := rect{int32(left), int32(dy), int32(left) + detailInlineWidth(hdc, label, fontSmall) + 2, int32(dy + 30)}
			text(hdc, label, r, fontSmall, glassMix(cMuted, cAccent2, glassHoverLevel(visibleCardRect(r, 78, bottom))), dtSingleLine|dtVCenter)
			detailHits = append(detailHits, hitRect{R: visibleCardRect(r, 78, bottom), Key: "source", Text: m.SourceURL})
		} else if ready {
			r := rect{int32(left), int32(dy), int32(left + 180), int32(dy + 38)}
			drawButton(hdc, r, "Reintentar búsqueda", false)
			detailHits = append(detailHits, hitRect{R: visibleCardRect(r, 78, bottom), Key: "retry"})
		}
		if len(recommendations) > 0 {
			ry := max(dy+32, y+sideHeight+20)
			text(hdc, "Otros juegos de Telegram", rect{int32(left), int32(ry), int32(right), int32(ry + 36)}, fontCard, cText, dtSingleLine|dtVCenter)
			for i, candidate := range recommendations {
				row := i / recColumns
				rowCount := min(recColumns, len(recommendations)-row*recColumns)
				gap := 16
				if rowCount == recColumns && rowCount > 1 {
					gap = (right - left - rowCount*homeCardWidth) / (rowCount - 1)
				}
				rowWidth := rowCount*homeCardWidth + max(0, rowCount-1)*gap
				x := left + (right-left-rowWidth)/2 + (i%recColumns)*(homeCardWidth+gap)
				cy := ry + 42 + (i/recColumns)*304
				card := rect{int32(x), int32(cy), int32(x + homeCardWidth), int32(cy + 288)}
				if card.Bottom < 74 || int(card.Top) > bottom+4 {
					continue
				}
				group := groupedFolder{gameFolder: candidate, Variants: []gameFolder{candidate}, LocalPlay: localFiles(candidate).play}
				drawCachedGameCard(hdc, card, group)
				activateCardButtons(candidate, card)
				button := rect{card.Right - 118, card.Bottom - 42, card.Right - 12, card.Bottom - 10}
				action := "recommendation_download"
				label := "Descargar"
				if group.LocalPlay != "" {
					action = "recommendation_play"
					label = "Jugar"
				}
				drawGameActionButton(hdc, button, label)
				activeCardBounds, activeCardLevel = rect{}, 0
				detailHits = append(detailHits, hitRect{R: visibleCardRect(button, 78, bottom), Key: action, Text: candidate.Name, SourceID: candidate.Source})
				detailHits = append(detailHits, hitRect{R: visibleCardRect(card, 78, bottom), Key: "recommendation", Text: candidate.Name, SourceID: candidate.Source})
			}
		}
	})
	// Fixed header hit targets are re-added after the clipped, scrollable content.
	if show {
		drawJobProgress(hdc, notice, job)
	}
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

//go:build windows

package main

import (
	"strings"
)

// A card shows what the player most likely wants. Everything else, such as
// uninstalling, waits behind the "more" button.

const gameCardHeight = 256

type gameCardAction struct {
	label, key, text, action string
	game                     gameFolder
	primary, danger          bool
}

func (a gameCardAction) hit(r rect) hitRect {
	if a.key == "provider" {
		g := a.game
		return hitRect{R: r, Key: g.Source, Text: g.Name, SourceID: g.SourceID, LauncherID: g.LauncherID, Action: a.action}
	}
	return hitRect{R: r, Key: a.key, Text: a.text, Action: a.action}
}

// telegramCardActions splits the options of a Telegram game between the card
// and its menu.
func telegramCardActions(telegram gameFolder, local localGameFiles, installs, installed, installing []gameFolder) (visible, menu []gameCardAction) {
	var play, get, waiting, remove []gameCardAction
	if local.play != "" {
		play = append(play, gameCardAction{label: "Jugar", key: "local_play_quick", text: telegram.Name, primary: true})
		if local.folder != "" {
			remove = append(remove, gameCardAction{label: "Desinstalar", key: "local_uninstall_quick", text: telegram.Name, danger: true})
		}
	}
	for _, game := range installed {
		label := "Jugar"
		if len(play) > 0 {
			label += " " + providerLabel(game.Source)
		}
		play = append(play, gameCardAction{label: label, key: "provider", action: "play", game: game, primary: true})
		if canUninstall(game.Source) {
			remove = append(remove, gameCardAction{label: "Desinstalar " + providerLabel(game.Source), key: "provider", action: "uninstall", game: game, danger: true})
		}
	}
	for _, game := range installing {
		waiting = append(waiting, gameCardAction{label: providerLabel(game.Source) + " · " + installProgressLabel(game), key: "installing"})
	}
	if telegram.FileCount > 0 && local.play == "" {
		get = append(get, gameCardAction{label: "Descargar", key: "download_game_quick", text: telegram.Name})
	}
	if len(installs) > 0 {
		get = append(get, gameCardAction{label: "Instalar", key: "provider", action: "install", game: installs[0]})
	}
	switch {
	case len(play) > 0:
		visible, menu = play[:1], append(append(menu, play[1:]...), get...)
	case len(waiting) > 0:
		visible, menu = waiting[:1], append(menu, get...)
	default:
		visible = get
	}
	return visible, append(menu, remove...)
}

func drawTelegramCardActions(hdc uintptr, card rect, top, bottom int, telegram gameFolder, installs, installed, installing []gameFolder) {
	visible, menu := telegramCardActions(telegram, localFiles(telegram), installs, installed, installing)
	drawCardActions(hdc, card, top, bottom, visible, withOrganize(menu, telegram))
}

func providerCardActions(game gameFolder) (visible, menu []gameCardAction) {
	action := func(label, key string) gameCardAction {
		return gameCardAction{label: label, key: "provider", action: key, game: game, primary: label == "Jugar"}
	}
	switch {
	case game.Installing:
		return []gameCardAction{{label: installProgressLabel(game), key: "installing"}}, nil
	case game.Installed == nil:
		return nil, nil
	case game.Source == "minecraft" && game.SourceID == "java":
		return []gameCardAction{action("Jugar", "java_play")}, []gameCardAction{action("Cambiar perfil", "java_profiles")}
	case !*game.Installed:
		return []gameCardAction{action("Instalar", "install")}, nil
	}
	visible = []gameCardAction{action("Jugar", "play")}
	if canUninstall(game.Source) || game.Source == localSource {
		remove := action("Desinstalar", "uninstall")
		if game.Source == localSource {
			remove.label = "Quitar de Connectel"
		}
		remove.danger = true
		menu = append(menu, remove)
	}
	return visible, menu
}

func drawProviderActions(hdc uintptr, card rect, game gameFolder, top, bottom int) {
	visible, menu := providerCardActions(game)
	drawCardActions(hdc, card, top, bottom, visible, withOrganize(menu, game))
}

// Without a surface it only registers where the buttons are.
func drawCardActions(hdc uintptr, card rect, top, bottom int, visible, menu []gameCardAction) {
	left, right := card.Left+14, card.Right-14
	y := card.Bottom - 46
	if len(menu) > 0 {
		button := rect{right - 34, y, right, y + 34}
		right -= 42
		if hdc != 0 {
			drawMoreButton(hdc, button)
		}
		quickDownloadHits = append(quickDownloadHits, hitRect{R: visibleCardRect(button, top, bottom), Key: "card_menu", ID: int64(len(cardMenuChoices))})
		cardMenuChoices = append(cardMenuChoices, menu)
	}
	for i, action := range visible {
		rest := int32(len(visible) - i)
		width := (right - left - 8*(rest-1)) / rest
		button := rect{left, y, left + width, y + 34}
		left += width + 8
		if action.key == "installing" {
			if hdc != 0 {
				drawButton(hdc, button, action.label, false)
			}
			continue
		}
		if hdc == 0 {
			// Already painted.
		} else if action.primary {
			drawGameActionButton(hdc, button, action.label)
		} else {
			drawQuietActionButton(hdc, button, action.label)
		}
		if hit := action.hit(visibleCardRect(button, top, bottom)); action.key == "provider" {
			providerHits = append(providerHits, hit)
		} else {
			quickDownloadHits = append(quickDownloadHits, hit)
		}
	}
}

// drawQuietActionButton is for games that are not ready to play: it only takes
// the full colour under the pointer, so "Jugar" leads the library.
func drawQuietActionButton(hdc uintptr, r rect, label string) {
	level := cachedHoverLevel(glassHoverLevel(r))
	r = scaleCardButton(r)
	base, foreground := glassMix(cPanel2, cAction, 0.2), rgb(208, 216, 255)
	if vaultPrefs.Light {
		foreground = glassMix(cAction, rgb(0, 0, 0), 0.3)
	}
	base = glassMix(base, cAction, level)
	roundFill(hdc, r, base, 18)
	strokeRound(hdc, r, glassMix(base, cAction, 0.45), 1, 18)
	text(hdc, label, r, fontBody, glassMix(foreground, rgb(255, 255, 255), level), dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
}

func drawMoreButton(hdc uintptr, r rect) {
	level := cachedHoverLevel(glassHoverLevel(r))
	open := cardMenu.open && cardMenu.anchor == r
	if open {
		level = 1
	}
	r = scaleCardButton(r)
	roundFill(hdc, r, glassMix(cPanel2, cAccent2, 0.18*level), 18)
	strokeRound(hdc, r, glassMix(cLine, cAccent2, 0.5*level), 1, 18)
	drawIcon(hdc, r, "more", 18, glassMix(cMuted, cText, level))
}

// ---- Card menu -------------------------------------------------------------

// cardMenuChoices holds the menu of each card painted in the current frame.
var cardMenuChoices [][]gameCardAction

var cardMenu struct {
	open           bool
	page           bool // Opened from the page of a game.
	first, rows    int  // Part of a long list that is on screen.
	focus          int  // Chosen with the keyboard or the gamepad, or -1.
	anchor, bounds rect
	items          []gameCardAction
	hits           []hitRect
}

func openCardMenu(index int, anchor rect) {
	if index < 0 || index >= len(cardMenuChoices) {
		return
	}
	openMenu(append([]gameCardAction(nil), cardMenuChoices[index]...), anchor)
}

func openMenu(items []gameCardAction, anchor rect) {
	cardMenu.open, cardMenu.anchor, cardMenu.items = true, anchor, items
	cardMenu.page, cardMenu.first, cardMenu.focus = detailGame != nil, 0, -1
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func moveCardMenu(action string) {
	last := len(cardMenu.items) - 1
	switch action {
	case "down":
		cardMenu.focus = min(last, cardMenu.focus+1)
	case "up":
		cardMenu.focus = max(0, cardMenu.focus-1)
	case "accept", "play":
		if cardMenu.focus >= 0 && cardMenu.focus <= last {
			runCardMenuItem(cardMenu.focus)
		}
		return
	default:
		return
	}
	cardMenu.first = max(min(cardMenu.first, cardMenu.focus), cardMenu.focus-cardMenu.rows+1)
	pInvalidateRect.Call(mainHWND, 0, 0)
}

// scrollCardMenu moves a list that does not fit in the window.
func scrollCardMenu(delta int) bool {
	if !cardMenu.open || len(cardMenu.items) <= cardMenu.rows {
		return false
	}
	step := 1
	if delta > 0 {
		step = -1
	}
	cardMenu.first = max(0, min(len(cardMenu.items)-cardMenu.rows, cardMenu.first+step))
	pInvalidateRect.Call(mainHWND, 0, 0)
	return true
}

func runCardMenuItem(index int) {
	item, anchor := cardMenu.items[index], cardMenu.anchor
	closeCardMenu()
	if item.key == "installing" {
		return
	}
	switch item.key {
	case "executable_choose":
		selectGameExecutable(item.game)
	case "executable_remove":
		storeGameExecutable(item.game, noExecutable, "Este juego ya no tiene ejecutable. El archivo sigue en tu disco.")
	case "provider":
		runProviderHit(item.hit(anchor))
	default:
		runQuickHit(item.hit(anchor))
	}
}

func closeCardMenu() {
	if cardMenu.open {
		pInvalidateRect.Call(mainHWND, 0, 0)
	}
	cardMenu.open, cardMenu.items, cardMenu.hits, cardMenu.bounds = false, nil, nil, rect{}
}

// cardMenuRect opens downwards and moves up when the window ends.
func cardMenuRect(anchor rect, items, width, w, h int) rect {
	height := int32(items*40 + 12)
	left := int32(max(12, min(int(anchor.Right)-width, w-width-12)))
	top := anchor.Bottom + 6
	if top+height > int32(h-12) {
		top = int32(max(12, int(anchor.Top-6-height)))
	}
	return rect{left, top, left + int32(width), top + height}
}

func drawCardMenu(hdc uintptr, w, h int) {
	cardMenu.hits = nil
	if !cardMenu.open || cardMenu.page != (detailGame != nil) || settingsVisible || telegramView != "" {
		cardMenu.open = false
		return
	}
	width := 180
	cardMenu.rows = max(1, min(len(cardMenu.items), (h-36)/40))
	cardMenu.first = max(0, min(len(cardMenu.items)-cardMenu.rows, cardMenu.first))
	for _, item := range cardMenu.items {
		width = max(width, textWidth(hdc, translateUI(item.label), fontBody)+44)
	}
	r := cardMenuRect(cardMenu.anchor, cardMenu.rows, min(width, w-24), w, h)
	cardMenu.bounds = r
	roundFill(hdc, rect{r.Left + 3, r.Top + 5, r.Right + 3, r.Bottom + 5}, glassMix(cBG, cPanel, 0.3), 20)
	roundFill(hdc, r, cPanel, 20)
	strokeRound(hdc, r, glassMix(cLine, cAccent2, 0.24), 1, 20)
	for i := cardMenu.first; i < cardMenu.first+cardMenu.rows; i++ {
		item := cardMenu.items[i]
		y := r.Top + 6 + int32(i-cardMenu.first)*40
		row := rect{r.Left + 6, y + 1, r.Right - 6, y + 39}
		color := cText
		if item.danger {
			color = cDanger
		}
		if i == cardMenu.focus || inRect(int(glassMouse.X), int(glassMouse.Y), row) {
			roundFill(hdc, row, glassMix(cPanel2, color, 0.12), 14)
		}
		text(hdc, item.label, rect{row.Left + 14, row.Top, row.Right - 10, row.Bottom}, fontBody, color, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		cardMenu.hits = append(cardMenu.hits, hitRect{R: row, ID: int64(i)})
	}
}

// While open, the menu owns clicks; clicking elsewhere only dismisses it.
func handleCardMenuClick(x, y int, dbl bool) bool {
	if !cardMenu.open {
		return false
	}
	for _, hit := range cardMenu.hits {
		if !inRect(x, y, hit.R) {
			continue
		}
		if dbl {
			closeCardMenu()
		} else {
			runCardMenuItem(int(hit.ID))
		}
		return true
	}
	closeCardMenu()
	return true
}

// ---- Card picture and texts --------------------------------------------------

func gameCardStatus(g groupedFolder) (string, uintptr) {
	for _, variant := range g.Variants {
		if variant.Source != "telegram" {
			continue
		}
		if g.LocalPlay != "" || groupedGameInstalled(g) {
			return "Instalado", cAccent2
		}
		status := fileCountLabel(variant.FileCount)
		if variant.TotalSize > 0 {
			status += " · " + humanSize(variant.TotalSize)
		}
		return status, cMuted
	}
	status, color := "Comprobando…", cMuted
	if g.Installing {
		status = "Instalación en curso o incompleta"
	} else if groupedGameInstalled(g) {
		status, color = "Instalado", cAccent2
	} else if g.Installed != nil {
		status = "Disponible"
	}
	if g.Source == "minecraft" && g.SourceID == "java" && javaProfile.Name != "" {
		status = javaProfile.Name
	}
	if len(g.Variants) == 1 {
		status = providerLabel(g.Source) + " · " + status
	}
	return status, color
}

func cardCoverMissing(target string) bool { return target == "" || artworkFailed(target) }

func drawGameFolderCard(hdc uintptr, r rect, g groupedFolder) {
	target := groupedCardCover(g, int(r.Right-r.Left)-4, 138)
	title := gameDisplayName(g.gameFolder)
	saved := glassClip(hdc, r, 24)
	drawFrostedArtwork(hdc, r, target)
	drawGlassPanel(hdc, r, 24, 0)
	cover := rect{r.Left + 2, r.Top + 2, r.Right - 2, r.Top + 140}
	if !drawRoundedArtworkMode(hdc, cover, target, false, coverCanFitWithoutCropping(target, int(cover.Right-cover.Left), int(cover.Bottom-cover.Top)), 22) {
		drawPlaceholderCover(hdc, cover, title, g.Source, cardCoverMissing(target))
	}
	pRestoreDC.Call(hdc, saved)
	strokeRound(hdc, r, glassMix(cLine, cText, 0.12+glassHoverLevel(r)*0.25), 1, 24)

	if g.Favorite {
		badge := rect{r.Right - 42, r.Top + 12, r.Right - 12, r.Top + 42}
		roundFill(hdc, badge, rgb(12, 14, 24), 30)
		drawIcon(hdc, badge, "star", 18, rgb(255, 205, 92))
	}

	left, right := r.Left+14, r.Right-14
	if textWidth(hdc, translateUI(title), fontCard) <= int(right-left) {
		text(hdc, title, rect{left, r.Top + 150, right, r.Top + 178}, fontCard, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	} else {
		// Long names keep both lines in the same space, a little smaller.
		lines := strings.SplitN(wrapCardTitle(hdc, title, int(right-left), fontCardSmall), "\n", 2)
		for i, line := range lines {
			y := r.Top + 163 - int32(len(lines))*9 + int32(i)*18
			text(hdc, strings.ReplaceAll(line, "\n", " "), rect{left, y, right, y + 20}, fontCardSmall, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		}
	}
	for i, variant := range g.Variants {
		if i == 5 {
			break
		}
		drawProviderIcon(hdc, rect{left, r.Top + 184, left + 18, r.Top + 202}, variant.Source)
		left += 23
	}
	status, color := gameCardStatus(g)
	text(hdc, status, rect{left + 3, r.Top + 182, right, r.Top + 204}, fontSmall, color, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
}

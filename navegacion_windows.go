//go:build windows

package main

import (
	"strings"
	"time"
	"unsafe"
)

// Moving around with the keyboard. The gamepad uses the same functions.

var libraryNav struct {
	shown, inShelf bool
	key            string // Game under the ring, outside the shelf.
	cards          []cachedCardActions
	shelf          []string // Keys of the spines on screen.
	cols, shelfH   int
	step, page     int
}

var detailNav struct {
	shown bool
	index int
	hits  []hitRect // Buttons of the page in the last frame.
}

func hideFocusRing() {
	if libraryNav.shown || detailNav.shown {
		libraryNav.shown, detailNav.shown = false, false
		pInvalidateRect.Call(mainHWND, 0, 0)
	}
}

func libraryNavIndex() int {
	for i, card := range libraryNav.cards {
		if catalogKey(card.game.gameFolder) == libraryNav.key {
			return i
		}
	}
	return -1
}

// gridStep returns the next position in a grid, or -1 to go up to the shelf.
func gridStep(index, count, cols, dx, dy int) int {
	if dy < 0 && index < cols {
		return -1
	}
	next := index + dx + dy*cols
	if dy > 0 && next >= count {
		if index/cols == (count-1)/cols {
			return index
		}
		return count - 1
	}
	return max(0, min(count-1, next))
}

func focusGridCard(index int) {
	n := &libraryNav
	index = max(0, min(index, len(n.cards)-1))
	n.shown, n.inShelf, n.key = true, false, catalogKey(n.cards[index].game.gameFolder)
	y := 12 + n.shelfH + index/max(1, n.cols)*n.step
	scrollLibraryTo(y+n.step+4-n.page, y-12)
}

// scrollLibraryTo moves only as much as needed to stay between both limits.
func scrollLibraryTo(low, high int) {
	scrollAnimating = false
	ns.Lock()
	ns.ScrollY = max(0, min(high, max(low, ns.ScrollY)))
	ns.Unlock()
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func moveLibraryFocus(dx, dy int) {
	n := &libraryNav
	if len(n.cards) == 0 {
		return
	}
	ns.RLock()
	scroll := ns.ScrollY
	ns.RUnlock()
	first := !n.shown
	if first {
		n.inShelf = n.shelfH > 0 && scroll < n.shelfH/2
	}
	if n.inShelf && n.shelfH > 0 {
		n.shown = true
		if dy > 0 {
			focusGridCard(0)
			return
		}
		for i, key := range n.shelf {
			if key == shelf.selected && dx != 0 {
				pickShelfGame(n.shelf[max(0, min(len(n.shelf)-1, i+dx))])
				break
			}
		}
		scrollLibraryTo(0, 0)
		return
	}
	index := libraryNavIndex()
	if first || index < 0 {
		focusGridCard(max(0, (scroll-n.shelfH)/max(1, n.step)) * n.cols)
		return
	}
	if next := gridStep(index, len(n.cards), n.cols, dx, dy); next >= 0 {
		focusGridCard(next)
	} else if n.shelfH > 0 {
		n.inShelf = true
		scrollLibraryTo(0, 0)
	}
}

func focusedCard() (cachedCardActions, bool) {
	key := libraryNav.key
	if libraryNav.inShelf {
		key = shelf.selected
	}
	if !libraryNav.shown {
		return cachedCardActions{}, false
	}
	for _, card := range libraryNav.cards {
		if catalogKey(card.game.gameFolder) == key {
			return card, true
		}
	}
	return cachedCardActions{}, false
}

// playFocusedCard starts a game that is ready; otherwise it opens its page.
func playFocusedCard() {
	card, ok := focusedCard()
	if !ok {
		return
	}
	visible, _ := providerCardActions(card.game.gameFolder)
	if card.telegram.Source == "telegram" {
		visible, _ = telegramCardActions(card.telegram, localFiles(card.telegram), card.installs, card.installed, card.installing)
	}
	if len(visible) == 0 || !visible[0].primary {
		openGameDetails(card.game.gameFolder)
		return
	}
	if hit := visible[0].hit(rect{236, 120, 400, 160}); visible[0].key == "provider" {
		runProviderHit(hit)
	} else {
		runQuickHit(hit)
	}
}

func moveDetailFocus(step int) {
	if len(detailNav.hits) == 0 {
		return
	}
	if detailNav.shown {
		detailNav.index += step
	}
	detailNav.shown = true
	detailNav.index = max(0, min(len(detailNav.hits)-1, detailNav.index))
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func pressDetailFocus() {
	if detailNav.index >= len(detailNav.hits) {
		return
	}
	r := detailNav.hits[detailNav.index].R
	if r.Bottom-r.Top < 10 { // Scrolled out of view: show it first.
		scrollLibraryTo(0, 0)
		return
	}
	handleDetailClick(int(r.Left+r.Right)/2, int(r.Top+r.Bottom)/2, false)
}

func detailKey() string { return gameGroupingKey(*detailGame) }

func onLibraryGrid() bool {
	ns.RLock()
	defer ns.RUnlock()
	return !adminPanel.open && detailGame == nil && !settingsVisible && telegramView == "" && ns.CurrentGame == "" && ns.Filter != "downloads"
}

// goBack closes what is in front, or returns to the whole library.
func goBack() bool {
	switch {
	case namePrompt.accept != nil:
		closeNamePrompt()
	case adminPanel.open:
		closeAdminPanel()
	case sortMenuOpen:
		sortMenuOpen = false
	case cardMenu.open:
		closeCardMenu()
	case notificationPanelOpen:
		notificationPanelOpen = false
	case detailGame != nil:
		closeGameDetails()
	case telegramView != "":
		return false
	case settingsVisible:
		handleVaultSettingsAction("vault_done")
	default:
		ns.RLock()
		filter, query, inside := ns.Filter, ns.Query, ns.CurrentGame != ""
		ns.RUnlock()
		if inside || filter == "all" && query == "" {
			return false
		}
		if query == "" {
			filter = "all"
		}
		showLibraryFilter(filter)
	}
	pInvalidateRect.Call(mainHWND, 0, 0)
	return true
}

func navigate(action string) {
	if cardMenu.open && namePrompt.accept == nil {
		moveCardMenu(action)
		return
	}
	if adminPanel.open || namePrompt.accept != nil || sortMenuOpen || notificationPanelOpen {
		return
	}
	dx, dy := map[string]int{"left": -1, "right": 1}[action], map[string]int{"up": -1, "down": 1}[action]
	switch {
	case detailGame != nil:
		switch {
		case dx != 0:
			moveDetailImage(dx > 0)
		case dy != 0:
			moveDetailFocus(dy)
		case action == "accept" || action == "play":
			pressDetailFocus()
		case action == "favorite":
			toggleFavorite(detailKey())
		}
	case onLibraryGrid():
		switch {
		case dx != 0 || dy != 0:
			moveLibraryFocus(dx, dy)
		case action == "play":
			playFocusedCard()
		case action == "accept":
			if card, ok := focusedCard(); ok {
				openGameDetails(card.game.gameFolder)
			}
		case action == "favorite":
			if card, ok := focusedCard(); ok {
				toggleFavorite(gameGroupingKey(card.game.gameFolder))
			}
		}
	}
}

// libraryTabs are the entries of the sidebar, in order.
func libraryTabs() []string {
	tabs := []string{"all"}
	if showsFavorites("") {
		tabs = append(tabs, filterFavorites)
	}
	for _, source := range []string{"telegram", "steam", "epic", "ubisoft", "ea", "microsoft", "minecraft"} {
		if vaultSourceEnabled(source) && !hiddenTab(source) {
			tabs = append(tabs, source)
		}
	}
	for _, entry := range collectionEntries("") {
		if pinnedEntry(entry.key) || vaultPrefs.CollectionsOpen {
			tabs = append(tabs, entry.key)
		}
	}
	return append(tabs, "downloads")
}

func leavePages() {
	if detailGame != nil {
		closeGameDetails()
	}
	settingsVisible, guideVisible, identityVisible, notificationPanelOpen, sortMenuOpen = false, false, false, false, false
	closeCardMenu()
}

func nextLibraryTab(step int) {
	tabs := libraryTabs()
	ns.RLock()
	current := ns.Filter
	ns.RUnlock()
	at := 0
	for i, tab := range tabs {
		if tab == current {
			at = i
		}
	}
	showLibraryFilter(tabs[(at+step+len(tabs))%len(tabs)])
}

const shortcutHelp = "Ctrl + F\tBuscar un juego\n" +
	"Flechas\tMoverte por la biblioteca\n" +
	"Intro\tAbrir el juego; en su ficha, jugar o descargar\n" +
	"Ctrl + Intro\tJugar directamente\n" +
	"F\tAñadir a favoritos o quitar\n" +
	"Esc\tVolver\n" +
	"Ctrl + 1 … 9\tCambiar de plataforma\n" +
	"Ctrl + D\tDescargas\n" +
	"← →\tCambiar de imagen en la ficha\n" +
	"F5\tActualizar la biblioteca\n" +
	"F11\tPantalla completa\n" +
	"F1\tVer esta ayuda\n\n" +
	"También puedes usar un mando: cruceta o palanca para moverte, A para abrir, X para jugar, Y para favoritos, B para volver y LB / RB para cambiar de plataforma.\n\n" +
	"Para añadir un juego de tu PC, arrastra su carpeta o su acceso directo a la ventana."

func showShortcutHelp() {
	pMessageBoxW.Call(mainHWND, uintptr(unsafe.Pointer(utf16(shortcutHelp))), uintptr(unsafe.Pointer(utf16(translateUI("Atajos de teclado")))), 0)
}

// handleShortcut runs before the message reaches the focused control.
func handleShortcut(hwnd uintptr, m *msg) bool {
	if m.Message != 0x100 {
		return false
	}
	key, repeated := messageKey(m)
	ctrl := keyDown(0x11)
	if namePrompt.accept != nil {
		if key == 0x0d && !repeated {
			acceptNamePrompt()
		} else if key == 0x1b {
			closeNamePrompt()
		}
		return key == 0x0d || key == 0x1b
	}
	if adminShortcut(key, repeated, ctrl, keyDown(0x10), keyDown(0x12), time.Now()) {
		askAdminPassword()
		return true
	}
	if adminPanel.open {
		return key == 0x1b && goBack()
	}
	if telegramView != "" {
		return false
	}
	switch {
	case key == 0x70: // F1
		if !repeated {
			showShortcutHelp()
		}
		return true
	case key == 0x74: // F5
		if !repeated {
			go actionPost("/api/rescan", map[string]any{}, "Actualizando la biblioteca…")
		}
		return true
	case ctrl && key == 'F':
		leavePages()
		if !onLibraryGrid() {
			showLibraryFilter("all")
		}
		layoutControls(hwnd)
		pSetFocus.Call(searchHWND)
		pSendMessageW.Call(searchHWND, 0xB1, 0, ^uintptr(0))
		return true
	case ctrl && key == 'D':
		openDownloadsPage()
		return true
	case ctrl && key >= '1' && key <= '9':
		if tabs := libraryTabs(); int(key-'1') < len(tabs) {
			leavePages()
			showLibraryFilter(tabs[key-'1'])
		}
		return true
	}
	if m.HWnd == searchHWND && !settingsVisible && detailGame == nil {
		switch key {
		case 0x28, 0x0d: // Down or Enter go to the results.
			if !repeated && len(libraryNav.cards) > 0 {
				pSetFocus.Call(hwnd)
				focusGridCard(0)
				if key == 0x0d && strings.TrimSpace(getWindowText(searchHWND)) != "" {
					navigate("accept")
				}
			}
			return true
		case 0x1b:
			setWindowText(searchHWND, "")
			pSetFocus.Call(hwnd)
			return true
		}
		return false
	}
	if key == 0x1b {
		return goBack()
	}
	if m.HWnd != hwnd || settingsVisible {
		return false
	}
	action := map[uintptr]string{0x25: "left", 0x26: "up", 0x27: "right", 0x28: "down", 0x0d: "accept", 'F': "favorite"}[key]
	if action == "" || ctrl && key != 0x0d {
		return false
	}
	if ctrl {
		action = "play"
	}
	if repeated && (action == "accept" || action == "play" || action == "favorite") {
		return true
	}
	navigate(action)
	return true
}

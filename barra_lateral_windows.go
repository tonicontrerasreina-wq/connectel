//go:build windows

package main

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

// The sidebar of the library. "Colecciones" opens in place, and what is inside
// can be pinned: a pinned entry is one more tab, also while the section is closed.

const (
	sidebarTop       = 104
	sidebarStep      = 48
	sidebarRowHeight = 42
	sidebarOpenTime  = 180 * time.Millisecond
	sidebarTimer     = 42
)

const (
	rowTab = iota
	rowSection
	rowAdd
)

type sidebarRow struct {
	kind       int
	key, label string
	inside     bool // Belongs to the open section.
	pinnable   bool
}

var sidebar struct {
	scroll, maxScroll int
	started           time.Time // When the section was last opened or closed.
	reveal            bool      // Bring the section into view once.
	under             rect      // Small button below the pointer.
}

var pRectVisible = gdi32.NewProc("RectVisible")

// collectionEntries are the views that live in "Colecciones".
func collectionEntries(current string) []sidebarRow {
	var rows []sidebarRow
	add := func(key, label string) {
		rows = append(rows, sidebarRow{key: key, label: label, pinnable: true})
	}
	if len(vaultPrefs.OwnGames) > 0 || current == localSource {
		add(localSource, "Juegos de mi PC")
	}
	for _, c := range vaultPrefs.Collections {
		add(collectionPrefix+c.Name, c.Name)
	}
	if len(vaultPrefs.Hidden) > 0 || current == filterHidden {
		add(filterHidden, "Juegos ocultos")
	}
	return rows
}

func pinnedEntry(key string) bool { return slices.Contains(vaultPrefs.PinnedEntries, key) }

// sidebarRows returns every entry in order; those of the section come last.
func sidebarRows(current string) []sidebarRow {
	var rows, inside []sidebarRow
	for _, c := range []struct{ key, label string }{{"all", "Todos"}, {filterFavorites, "Favoritos"}, {"telegram", "Telegram"}, {"steam", "Steam"}, {"epic", "Epic Games"}, {"ubisoft", "Ubisoft"}, {"ea", "EA app"}, {"microsoft", "Microsoft Store"}, {"minecraft", "Minecraft Launcher"}} {
		if vaultSourceEnabled(c.key) && !hiddenTab(c.key) && (c.key != filterFavorites || showsFavorites(current)) {
			rows = append(rows, sidebarRow{key: c.key, label: c.label})
		}
	}
	for _, entry := range collectionEntries(current) {
		if pinnedEntry(entry.key) {
			rows = append(rows, entry)
		} else {
			entry.inside = true
			inside = append(inside, entry)
		}
	}
	rows = append(rows, sidebarRow{kind: rowSection, key: "collections_menu", label: "Colecciones"})
	return append(append(rows, inside...),
		sidebarRow{kind: rowAdd, key: "collection_new", label: "Nueva colección", inside: true},
		sidebarRow{kind: rowAdd, key: "own_game_new", label: "Añadir de mi PC", inside: true})
}

// sectionLevel goes from 0, closed, to 1, open.
func sectionLevel() float64 {
	t := math.Min(1, float64(time.Since(sidebar.started))/float64(sidebarOpenTime))
	t = 1 - math.Pow(1-t, 3)
	if !vaultPrefs.CollectionsOpen {
		return 1 - t
	}
	return t
}

func animateSidebar() {
	sidebar.started = time.Now()
	if mainHWND != 0 {
		pSetTimer.Call(mainHWND, sidebarTimer, wheelFrameInterval(mainHWND), 0)
		pInvalidateRect.Call(mainHWND, 0, 0)
	}
}

func sidebarTick(hwnd uintptr) {
	pInvalidateRect.Call(hwnd, 0, 0)
	if time.Since(sidebar.started) > sidebarOpenTime+20*time.Millisecond {
		pKillTimer.Call(hwnd, sidebarTimer)
	}
}

// keepPreferences stores a change of the sidebar itself, without any message.
func keepPreferences(next vaultPreferences) {
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return
	}
	vaultPrefs = next
}

func toggleCollectionSection() {
	next := vaultPrefs
	next.CollectionsOpen = !next.CollectionsOpen
	keepPreferences(next)
	sidebar.reveal = vaultPrefs.CollectionsOpen
	animateSidebar()
}

func togglePinnedEntry(key string) {
	next := vaultPrefs
	next.PinnedEntries, _ = toggled(vaultPrefs.PinnedEntries, []string{key})
	keepPreferences(next)
	if mainHWND != 0 {
		pInvalidateRect.Call(mainHWND, 0, 0)
	}
}

func openEntryMenu(filter string, anchor rect) {
	name := strings.TrimPrefix(filter, collectionPrefix)
	pin := "Anclar a la barra"
	if pinnedEntry(filter) {
		pin = "Soltar de la barra"
	}
	openMenu([]gameCardAction{
		{label: pin, key: "sidebar_pin", text: filter},
		{label: "Cambiar el nombre", key: "collection_rename", text: name},
		{label: "Eliminar esta colección", key: "collection_delete", text: name, danger: true},
	}, anchor)
}

// handleSidebarHit runs the entries that do not just show a view.
func handleSidebarHit(h hitRect, dbl bool) bool {
	switch h.Key {
	case "collections_menu":
		toggleCollectionSection()
	case "sidebar_pin", "sidebar_more", "collection_new", "own_game_new":
		if dbl {
			return true
		}
		if h.Key == "sidebar_more" {
			openEntryMenu(h.Text, h.R)
		} else if h.Key == "own_game_new" {
			chooseOwnGame()
		} else {
			runOrganizeHit(h)
		}
	default:
		return false
	}
	return true
}

func scrollSidebar(delta int) bool {
	if sidebar.maxScroll == 0 || glassMouse.X >= 210 || detailGame != nil || settingsVisible || telegramView != "" {
		return false
	}
	sidebar.scroll = max(0, min(sidebar.maxScroll, sidebar.scroll-delta*sidebarStep*2/120))
	pInvalidateRect.Call(mainHWND, 0, 0)
	return true
}

func drawSidebar(hdc uintptr, h int, current string) {
	rows, level := sidebarRows(current), sectionLevel()
	outside := 0
	for _, row := range rows {
		outside += b2i(!row.inside)
	}
	opened := int(math.Round(float64((len(rows)-outside)*sidebarStep) * level))
	top, bottom := sidebarTop-8, max(sidebarTop+sidebarStep, h-72)
	sidebar.maxScroll = max(0, sidebarTop+outside*sidebarStep+opened-6-bottom)
	if sidebar.reveal {
		// Show what has just been opened, but never hide its own heading.
		sidebar.scroll = min(sidebar.maxScroll, (outside-1)*sidebarStep)
		sidebar.reveal = level < 1
	}
	sidebar.scroll = max(0, min(sidebar.maxScroll, sidebar.scroll))
	area := rect{0, int32(top), 210, int32(bottom)}
	visible, _, _ := pRectVisible.Call(hdc, uintptr(unsafe.Pointer(&rect{0, 0, 210, int32(h)})))
	drawScrollableLayer(hdc, area, func() {
		y, end := sidebarTop-sidebar.scroll, 0
		for _, row := range rows {
			if row.kind == rowSection {
				end = y + sidebarStep + opened
			}
			r := rect{14, int32(y), 196, int32(y + sidebarRowHeight)}
			y += sidebarStep
			if row.inside && level <= 0 {
				break
			}
			if row.inside {
				// The section uncovers its entries from top to bottom.
				pIntersectClipRect.Call(hdc, 0, uintptr(top), 210, uintptr(max(top, end)))
				if level < 1 && int(r.Bottom) > end+sidebarRowHeight {
					break
				}
			}
			if int(r.Bottom) <= top || int(r.Top) >= bottom {
				continue
			}
			drawSidebarRow(hdc, r, row, current, area, visible != 0)
		}
	})
	if visible != 0 && sidebar.maxScroll > 0 {
		height := bottom - top
		length := max(28, height*height/(height+sidebar.maxScroll))
		at := top + (height-length)*sidebar.scroll/sidebar.maxScroll
		roundFill(hdc, rect{202, int32(at), 205, int32(at + length)}, cLine, 3)
	}

	r := rect{14, int32(h - 62), 196, int32(h - 62 + sidebarRowHeight)}
	sidebarHits = append(sidebarHits, hitRect{R: r, Key: "downloads"})
	if visible == 0 {
		return
	}
	color := cMuted
	if current == "downloads" {
		roundFill(hdc, r, cPanel2, 20)
		color = cText
	} else if glassHoverLevel(r) > 0 {
		drawGlassPanel(hdc, r, 16, 0)
	}
	drawIcon(hdc, rect{28, r.Top, 48, r.Bottom}, "download", 18, color)
	text(hdc, "Descargas", rect{54, r.Top, 160, r.Bottom}, fontBody, color, dtLeft|dtVCenter|dtSingleLine)
	if active := len(activeNotificationJobs()); active > 0 {
		badge := rect{160, r.Top + 10, 184, r.Top + 32}
		roundFill(hdc, badge, cSignal, 12)
		text(hdc, strconv.Itoa(active), badge, fontSmall, rgb(34, 4, 15), dtCenter|dtVCenter|dtSingleLine)
	}
}

func drawSidebarRow(hdc uintptr, r rect, row sidebarRow, current string, area rect, paint bool) {
	shown := visibleCardRect(r, int(area.Top), int(area.Bottom))
	over := inRect(int(glassMouse.X), int(glassMouse.Y), shown) && !sortMenuCoversPointer()
	selected := row.key == current
	if row.kind == rowSection && !vaultPrefs.CollectionsOpen {
		// The view on screen is one of those kept inside.
		selected = !pinnedEntry(current) && (current == localSource || specialFilter(current) && current != filterFavorites)
	}
	pin, more := rect{r.Right - 30, r.Top + 9, r.Right - 6, r.Bottom - 9}, rect{}
	if strings.HasPrefix(row.key, collectionPrefix) {
		more = rect{pin.Left - 24, pin.Top, pin.Left, pin.Bottom}
	}
	if row.pinnable && over {
		// Before the row itself, so they receive the click.
		sidebarHits = append(sidebarHits, hitRect{R: visibleCardRect(pin, int(area.Top), int(area.Bottom)), Key: "sidebar_pin", Text: row.key})
		if more != (rect{}) {
			sidebarHits = append(sidebarHits, hitRect{R: visibleCardRect(more, int(area.Top), int(area.Bottom)), Key: "sidebar_more", Text: row.key})
		}
	}
	sidebarHits = append(sidebarHits, hitRect{R: shown, Key: row.key})
	if !paint {
		return
	}
	color := cMuted
	if selected {
		color = cText
		roundFill(hdc, r, cPanel2, 20)
		roundFill(hdc, rect{r.Left, r.Top + 11, r.Left + 4, r.Top + 31}, cAction, 4)
	} else if glassHoverLevel(shown) > 0 {
		drawGlassPanel(hdc, r, 16, 0)
	}
	x := int32(28)
	if row.inside {
		x += 10
	}
	icon := rect{x, r.Top, x + 20, r.Bottom}
	switch {
	case row.key == filterFavorites:
		drawIcon(hdc, icon, "star", 19, color)
	case row.key == "all":
		drawIcon(hdc, icon, "grid", 18, color)
	case row.kind == rowAdd:
		drawIcon(hdc, icon, "plus", 16, color)
	case row.key == localSource:
		drawIcon(hdc, icon, "screen", 18, color)
	case row.key == filterHidden:
		drawIcon(hdc, icon, "hidden", 18, color)
	case row.kind == rowSection || row.pinnable:
		drawIcon(hdc, icon, "folder", 18, color)
	default:
		drawProviderIcon(hdc, rect{x, r.Top + 11, x + 20, r.Top + 31}, row.key)
	}
	font := fontBody
	if row.key == "minecraft" || row.key == "microsoft" {
		font = fontSmall
	}
	count := strconv.Itoa(librarySourcesCache.counts[row.key])
	label := rect{x + 26, r.Top, 166, r.Bottom}
	switch {
	case row.kind == rowAdd:
		label.Right = r.Right - 6
	case row.pinnable && over:
		label.Right = pin.Left - 2
		if more != (rect{}) {
			label.Right = more.Left - 2
		}
	case row.pinnable:
		label.Right = 176 - int32(textWidth(hdc, count, fontSmall))
	}
	text(hdc, row.label, label, font, color, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	switch {
	case row.kind == rowSection:
		arrow := "closed"
		if vaultPrefs.CollectionsOpen {
			arrow = "opened"
		}
		drawIcon(hdc, rect{164, r.Top, 184, r.Bottom}, arrow, 14, color)
	case row.kind == rowAdd:
	case row.pinnable && over:
		button := func(at rect, kind string, color uintptr) {
			if inRect(int(glassMouse.X), int(glassMouse.Y), at) {
				roundFill(hdc, at, glassMix(cPanel2, cText, 0.14), 10)
				color = cText
			}
			drawIcon(hdc, at, kind, 16, color)
		}
		if pinnedEntry(row.key) {
			button(pin, "pinned", cAccent2)
		} else {
			button(pin, "pin", cMuted)
		}
		if more != (rect{}) {
			button(more, "more", cMuted)
		}
	default:
		text(hdc, count, rect{145, r.Top, 182, r.Bottom}, fontSmall, cMuted, dtRight|dtVCenter|dtSingleLine)
	}
}

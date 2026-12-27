//go:build windows

package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

type libraryOrder struct{ key, label string }

var libraryOrders = []libraryOrder{{"original", "Predeterminado"}, {"name", "Nombre"}, {"recent", "Más recientes"}, {"last_played", "Jugados recientemente"}, {"platform", "Plataforma"}, {"installed", "Instalados primero"}, {"uninstalled", "No instalados primero"}}

func gameDateValue(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if parts := strings.Fields(strings.ToUpper(raw)); len(parts) == 3 {
		months := map[string]string{"ENE": "Jan", "FEB": "Feb", "MAR": "Mar", "ABR": "Apr", "MAY": "May", "JUN": "Jun", "JUL": "Jul", "AGO": "Aug", "SEP": "Sep", "OCT": "Oct", "NOV": "Nov", "DIC": "Dec"}
		if month := months[parts[1]]; month != "" {
			raw = parts[0] + " " + month + " " + parts[2]
		}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02", "2006/01/02", "02/01/2006", "Jan 2, 2006", "January 2, 2006", "2 Jan 2006", "2006"} {
		if value, err := time.Parse(layout, raw); err == nil {
			return value.Unix()
		}
	}
	return 0
}

func newerGameDate(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func groupedGameRecent(g groupedFolder) int64 {
	var latest int64
	for _, variant := range g.Variants {
		date := gameDateValue(variant.LatestDate)
		if variant.Metadata != nil {
			date = newerGameDate(date, gameDateValue(variant.Metadata.Release))
		}
		catalogState.Lock()
		metadata := catalogState.data[metadataKey(variant)]
		catalogState.Unlock()
		date = newerGameDate(date, gameDateValue(metadata.Release))
		latest = newerGameDate(latest, date)
	}
	return latest
}

func groupedGameLastPlayed(g groupedFolder) int64 {
	latest := gameLastPlayed(g.Name)
	for _, variant := range g.Variants {
		if variant.LastPlayed != nil && *variant.LastPlayed > 0 {
			latest = newerGameDate(latest, *variant.LastPlayed*int64(time.Second))
		}
	}
	return latest
}

func groupedGamePlaytime(g groupedFolder) (float64, bool) {
	var best float64
	known := false
	for _, variant := range g.Variants {
		if variant.PlaytimeMinutes != nil && *variant.PlaytimeMinutes >= 0 && (!known || *variant.PlaytimeMinutes > best) {
			best, known = *variant.PlaytimeMinutes, true
		}
	}
	return resolveGamePlaytime(g.Name, best, known)
}

func resolveGamePlaytime(name string, externalMinutes float64, externalKnown bool) (float64, bool) {
	if local, found := trackedPlaytimeMinutes(name); found && (!externalKnown || local > externalMinutes) {
		return local, true
	}
	return externalMinutes, externalKnown
}

func gamePlaytimeLabel(minutes float64, known bool) string {
	if !known || math.IsNaN(minutes) || math.IsInf(minutes, 0) || minutes < 0 {
		return "Tiempo de juego · Sin datos históricos"
	}
	total := int(math.Round(minutes))
	if total < 60 {
		return fmt.Sprintf("Tiempo de juego · %d min", total)
	}
	return fmt.Sprintf("Tiempo de juego · %d h %d min", total/60, total%60)
}

func playtimeBefore(a, b groupedFolder) (bool, bool) {
	ia, ib := groupedGameInstalled(a), groupedGameInstalled(b)
	if ia != ib {
		return ia, true
	}
	ta, oka := groupedGamePlaytime(a)
	tb, okb := groupedGamePlaytime(b)
	if oka != okb {
		return oka, true
	}
	if oka && ta != tb {
		return ta > tb, true
	}
	return false, false
}

func sortOrderLabel(key string) string {
	for _, order := range libraryOrders {
		if order.key == key {
			return order.label
		}
	}
	return "Predeterminado"
}

func groupedGameInstalled(g groupedFolder) bool {
	for _, variant := range g.Variants {
		if variant.Installed != nil && *variant.Installed {
			return true
		}
		if variant.Source == "telegram" && localFiles(variant).play != "" {
			return true
		}
	}
	return false
}

func chooseLibraryOrder(bounds rect) {
	sortMenuOpen = !sortMenuOpen
	sortMenuAnchor = bounds
	if sortMenuOpen {
		_, animate := wheelPreferences(0)
		if animate {
			sortMenuOpened = time.Now()
			glassChanged = sortMenuOpened
			glassAnimating = true
			pSetTimer.Call(mainHWND, glassAnimationTimer, wheelFrameInterval(mainHWND), 0)
		} else {
			sortMenuOpened = time.Time{}
		}
		for _, order := range libraryOrders {
			delete(cardHoverAnimations, "sort-menu:"+order.key)
		}
	}
	pInvalidateRect.Call(mainHWND, 0, 0)
}

var sortMenuOpen bool
var sortMenuOpened time.Time
var sortMenuAnchor, sortMenuBounds, sortMenuFullBounds rect
var sortMenuHits []hitRect

func sortMenuCoversPointer() bool {
	return sortMenuOpen && inRect(int(glassMouse.X), int(glassMouse.Y), sortMenuFullBounds) ||
		cardMenu.open && inRect(int(glassMouse.X), int(glassMouse.Y), cardMenu.bounds)
}

var sortOrderHints = []string{
	"El orden habitual de tu biblioteca",
	"Títulos de la A a la Z",
	"Los lanzamientos más nuevos arriba",
	"Tus últimas partidas primero",
	"Agrupados por la plataforma más grande",
	"Los que puedes jugar ahora primero",
	"Los pendientes de instalar primero",
}

const sortButtonCaption = "Ordenar por"

func librarySortButtonWidth(hdc uintptr) int32 {
	return int32(textWidth(hdc, translateUI(sortButtonCaption), fontBody)+textWidth(hdc, translateUI(sortOrderLabel(vaultPrefs.SortOrder)), fontCardSmall)) + 90
}

func drawLibrarySortButton(hdc uintptr, r rect) {
	level := cachedHoverLevel(glassHoverLevel(r))
	if sortMenuOpen {
		level = 1
	}
	roundFill(hdc, r, glassMix(cSearch, cAccent2, 0.12*level), 18)
	if level > 0 {
		strokeRound(hdc, r, glassMix(cLine, cAccent2, 0.55*level), 1, 18)
	}
	drawIcon(hdc, rect{r.Left + 13, r.Top, r.Left + 33, r.Bottom}, "sort", 16, glassMix(cMuted, cAccent2, 0.4+0.6*level))
	x := r.Left + 41
	const line = dtLeft | dtVCenter | dtSingleLine
	text(hdc, sortButtonCaption, rect{x, r.Top, r.Right - 34, r.Bottom}, fontBody, cMuted, line)
	x += int32(textWidth(hdc, translateUI(sortButtonCaption), fontBody)) + 7
	text(hdc, sortOrderLabel(vaultPrefs.SortOrder), rect{x, r.Top, r.Right - 34, r.Bottom}, fontCardSmall, cText, line|dtEndEllipsis)
	drawIcon(hdc, rect{r.Right - 30, r.Top + 1, r.Right - 14, r.Bottom + 1}, "opened", 12, glassMix(cMuted, cText, level))
}

func drawLibrarySortMenu(hdc uintptr, w, h int) {
	sortMenuHits = nil
	if !sortMenuOpen || detailGame != nil || settingsVisible || telegramView != "" {
		return
	}
	const rowHeight = int32(49)
	const headerHeight = int32(65)
	menuWidth := int32(346)
	left := sortMenuAnchor.Left
	if left+menuWidth > int32(w-16) {
		left = int32(w-16) - menuWidth
	}
	if left < 220 {
		left = 220
	}
	top := sortMenuAnchor.Bottom + 8
	menuHeight := headerHeight + rowHeight*int32(len(libraryOrders)) + 11
	if top+menuHeight > int32(h-12) {
		top = int32(h-12) - menuHeight
	}
	sortMenuFullBounds = rect{left, top, left + menuWidth, top + menuHeight}
	visibleHeight := menuHeight
	if !sortMenuOpened.IsZero() {
		progress := math.Min(1, float64(time.Since(sortMenuOpened))/float64(190*time.Millisecond))
		progress = 1 - math.Pow(1-progress, 3)
		visibleHeight = int32(math.Round(float64(menuHeight) * progress))
		if visibleHeight < 24 {
			visibleHeight = 24
		}
	}
	sortMenuBounds = rect{left, top, left + menuWidth, top + visibleHeight}
	radius := int32(20)
	if visibleHeight/2 < radius {
		radius = visibleHeight / 2
	}
	saved, _, _ := pSaveDC.Call(hdc)
	pIntersectClipRect.Call(hdc, uintptr(left), uintptr(top), uintptr(left+menuWidth+8), uintptr(top+visibleHeight+8))
	defer pRestoreDC.Call(hdc, saved)
	shadow := rect{left + 4, top + 7, left + menuWidth + 4, top + visibleHeight + 7}
	roundFill(hdc, shadow, glassMix(cBG, cPanel, 0.30), radius)
	roundFill(hdc, sortMenuBounds, cPanel, radius)
	strokeRound(hdc, sortMenuBounds, glassMix(cLine, cAccent2, 0.24), 1, radius)
	contentSaved, _, _ := pSaveDC.Call(hdc)
	pIntersectClipRect.Call(hdc, uintptr(left), uintptr(top), uintptr(left+menuWidth), uintptr(top+visibleHeight-1))
	defer pRestoreDC.Call(hdc, contentSaved)
	text(hdc, "Ordenar biblioteca", rect{left + 20, top + 12, left + menuWidth - 20, top + 38}, fontCard, cText, dtLeft|dtVCenter|dtSingleLine)
	text(hdc, "Elige cómo aparecen los juegos", rect{left + 20, top + 36, left + menuWidth - 20, top + 59}, fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine)
	for i, order := range libraryOrders {
		y := top + headerHeight + int32(i)*rowHeight
		row := rect{left + 9, y, left + menuWidth - 9, y + rowHeight - 3}
		active := order.key == vaultPrefs.SortOrder || order.key == "original" && vaultPrefs.SortOrder == ""
		hovered := inRect(int(glassMouse.X), int(glassMouse.Y), row)
		level := cardHoverValue("sort-menu:"+order.key, hovered)
		dx := int32(math.Round(5 * level))
		dy := int32(math.Round(level))
		displayRow := rect{row.Left - dx, row.Top - dy, row.Right + dx, row.Bottom + dy}
		if active || level > 0 {
			color := glassMix(cPanel, cAccent2, 0.08+0.12*level)
			if active {
				color = glassMix(cPanel2, cAccent2, 0.19+0.07*level)
			}
			roundFill(hdc, displayRow, color, 12)
			if active {
				strokeRound(hdc, displayRow, glassMix(cLine, cAccent2, 0.48+0.18*level), 1, 12)
			}
		}
		labelColor := glassMix(cText, cAccent2, 0.42*level)
		labelFont := fontBody
		if active {
			roundFill(hdc, rect{row.Left + 8, y + 9, row.Left + 12, y + rowHeight - 12}, cAccent2, 2)
			labelColor = cAccent2
			labelFont = fontCard
		}
		text(hdc, order.label, rect{row.Left + 22, y + 3, row.Right - 16, y + 25}, labelFont, labelColor, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		text(hdc, sortOrderHints[i], rect{row.Left + 22, y + 24, row.Right - 16, y + 43}, fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		sortMenuHits = append(sortMenuHits, hitRect{R: row, Key: order.key})
	}
}

// While open, the menu owns clicks; clicking elsewhere only dismisses it.
func handleLibrarySortMenuClick(x, y int) bool {
	if !sortMenuOpen {
		return false
	}
	if inRect(x, y, sortMenuAnchor) {
		sortMenuOpen = false
		pInvalidateRect.Call(mainHWND, 0, 0)
		return true
	}
	if !inRect(x, y, sortMenuBounds) {
		sortMenuOpen = false
		pInvalidateRect.Call(mainHWND, 0, 0)
		return true
	}
	for _, hit := range sortMenuHits {
		if inRect(x, y, hit.R) {
			selectLibraryOrder(hit.Key)
			break
		}
	}
	sortMenuOpen = false
	pInvalidateRect.Call(mainHWND, 0, 0)
	return true
}

func selectLibraryOrder(key string) {
	valid := false
	for _, order := range libraryOrders {
		if order.key == key {
			valid = true
			break
		}
	}
	if !valid || key == vaultPrefs.SortOrder {
		return
	}
	next := vaultPrefs
	next.SortOrder = key
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return
	}
	vaultPrefs = next
	ns.Lock()
	ns.ScrollY = 0
	ns.Unlock()
	pInvalidateRect.Call(mainHWND, 0, 0)
}

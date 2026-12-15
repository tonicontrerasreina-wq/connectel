//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const notificationToastTimer = 22

type notificationEntry struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Detail  string    `json:"detail"`
	Created time.Time `json:"created"`
}

type savedNotifications struct {
	KnownGames map[string]bool `json:"known_games"`
	KnownJobs  map[string]bool `json:"known_jobs"`
	Entries    []notificationEntry `json:"entries"`
}

type notificationState struct {
	sync.Mutex
	savedNotifications
	popupUntil time.Time
	initialized bool
}

var notificationCenter = notificationState{savedNotifications: savedNotifications{KnownGames: map[string]bool{}, KnownJobs: map[string]bool{}}}

// Panel state and hit targets are used only on the window thread.
var notificationPanelOpen bool
var notificationScroll int
var notificationBellBounds, notificationPanelBounds, notificationPopupBounds rect
var notificationSuppressBackgroundHover bool

func notificationPanelRect(w, h int) rect {
	width := int32(min(410, w-32))
	return rect{int32(w)-width-19, int32(max(20,h-545)), int32(w-19), int32(h-79)}
}

func notificationCoversPoint(x, y int) bool {
	return inRect(x, y, notificationBellBounds) ||
		inRect(x, y, notificationPopupBounds) ||
		(notificationPanelOpen && inRect(x, y, notificationPanelBounds))
}

func startNotificationBellAnimation() {
	notificationBellStarted = time.Now()
	if mainHWND != 0 {
		pSetTimer.Call(mainHWND, notificationBellTimer, 16, 0)
	}
}

func notificationPath() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "TelegramFileDownloader", "notifications.json")
}

func loadNotifications() {
	state := savedNotifications{}
	if raw, err := os.ReadFile(notificationPath()); err == nil {
		_ = json.Unmarshal(raw, &state)
	}
	if state.KnownGames == nil {
		state.KnownGames = map[string]bool{}
	}
	if state.KnownJobs == nil {
		state.KnownJobs = map[string]bool{}
	}
	notificationCenter.Lock()
	notificationCenter.savedNotifications = state
	notificationCenter.initialized = len(state.KnownGames) > 0
	notificationCenter.Unlock()
}

func saveNotificationsLocked() {
	raw, err := json.Marshal(notificationCenter.savedNotifications)
	if err == nil {
		_ = writeArtworkCache(notificationPath(), raw)
	}
}

func notificationGameKey(game gameFolder) string {
	return strings.ToLower(strings.TrimSpace(game.Source + "\x00" + game.SourceID + "\x00" + game.Name))
}

func seedNotificationsFromCachedGames(games []gameFolder) {
	notificationCenter.Lock()
	defer notificationCenter.Unlock()
	if notificationCenter.initialized || len(games) == 0 {
		return
	}
	for _, game := range games {
		notificationCenter.KnownGames[notificationGameKey(game)] = true
	}
	notificationCenter.initialized = true
	saveNotificationsLocked()
}

// Only an authoritative provider snapshot can introduce new games. Incomplete
// startup snapshots and metadata refreshes do not create notifications.
func recordLibraryNotifications(games []gameFolder) {
	if len(games) == 0 {
		return
	}
	notificationCenter.Lock()
	var added []string
	dirty := false
	for _, game := range games {
		key := notificationGameKey(game)
		if !notificationCenter.KnownGames[key] && notificationCenter.initialized {
			added = append(added, game.Name)
		}
		if !notificationCenter.KnownGames[key] {
			notificationCenter.KnownGames[key] = true
			dirty = true
		}
	}
	if !notificationCenter.initialized {
		notificationCenter.initialized = true
	}
	if len(added) > 0 {
		sort.Strings(added)
		title := "Nuevo juego añadido"
		if len(added) > 1 {
			title = fmt.Sprintf("%d juegos nuevos añadidos", len(added))
		}
		detail := strings.Join(added, ", ")
		notificationCenter.addLocked(notificationEntry{ID: fmt.Sprintf("games:%d", time.Now().UnixNano()), Title: title, Detail: detail, Created: time.Now()})
	}
	if dirty {
		saveNotificationsLocked()
	}
	notificationCenter.Unlock()
	if len(added) > 0 {
		wakeNotifications()
	}
}

func recordDownloadNotifications(jobs map[string]downloadJob) {
	notificationCenter.Lock()
	changed := false
	for id, job := range jobs {
		if !downloadFinished(job) || notificationCenter.KnownJobs[id] {
			continue
		}
		notificationCenter.KnownJobs[id] = true
		title := "Descarga completada"
		switch job.Status {
		case "cancelled":
			title = "Descarga cancelada"
		case "error":
			title = "Error en la descarga"
		}
		detail := job.Name
		if job.Status == "error" && job.Error != "" {
			detail += " · " + job.Error
		}
		notificationCenter.addLocked(notificationEntry{ID: "job:" + id, Title: title, Detail: detail, Created: time.Now()})
		changed = true
	}
	if changed {
		saveNotificationsLocked()
	}
	notificationCenter.Unlock()
	if changed {
		wakeNotifications()
	}
}

func (center *notificationState) addLocked(entry notificationEntry) {
	center.Entries = append(center.Entries, entry)
	center.popupUntil = time.Now().Add(3 * time.Second)
}

func wakeNotifications() {
	if mainHWND != 0 {
		pPostMessageW.Call(mainHWND, wmAppNotifications, 0, 0)
	}
}

func drawNotificationCenter(hdc uintptr, w, h int) {
	notificationBellBounds = rect{int32(w - 67), int32(h - 69), int32(w - 19), int32(h - 21)}
	notificationPanelBounds = rect{}
	notificationPopupBounds = rect{}
	if w < 360 || h < 240 {
		return
	}
	notificationCenter.Lock()
	entries := append([]notificationEntry(nil), notificationCenter.Entries...)
	popupUntil := notificationCenter.popupUntil
	notificationCenter.Unlock()
	bell := notificationBellBounds
	drawGlassPanel(hdc, bell, 14, 1)
	strokeRound(hdc, bell, cLine, 1, 14)
	drawNotificationBell(hdc, bell)
	if len(entries) > 0 {
		roundFill(hdc, rect{bell.Right - 15, bell.Top + 3, bell.Right - 5, bell.Top + 13}, cAccent2, 5)
	}
	if notificationPanelOpen {
		panel := notificationPanelRect(w, h)
		notificationPanelBounds = panel
		roundFill(hdc, panel, cPanel, 18)
		strokeRound(hdc, panel, cLine, 1, 18)
		text(hdc, "Notificaciones", rect{panel.Left+18,panel.Top+12,panel.Right-18,panel.Top+45}, fontCard,cText,dtLeft|dtVCenter|dtSingleLine)
		fill(hdc, rect{panel.Left+14,panel.Top+49,panel.Right-14,panel.Top+50}, cLine)
		if len(entries) == 0 {
			text(hdc, "Todavía no hay notificaciones", rect{panel.Left+18,panel.Top+65,panel.Right-18,panel.Top+110},fontSmall,cMuted,dtLeft|dtVCenter|dtSingleLine)
		}
		visible := max(1, int((panel.Bottom-panel.Top-68)/69))
		notificationScroll = max(0, min(notificationScroll, max(0,len(entries)-visible)))
		for i := notificationScroll; i < len(entries) && i < notificationScroll+visible; i++ {
			entry := entries[len(entries)-1-i]
			y := panel.Top+58+int32(i-notificationScroll)*69
			text(hdc, entry.Title, rect{panel.Left+18,y,panel.Right-18,y+23},fontBody,cText,dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			text(hdc, entry.Detail, rect{panel.Left+18,y+23,panel.Right-18,y+42},fontSmall,cMuted,dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			text(hdc, entry.Created.Local().Format("02/01/2006 15:04"),rect{panel.Left+18,y+44,panel.Right-18,y+61},fontSmall,cMuted,dtLeft|dtVCenter|dtSingleLine)
		}
	} else if len(entries) > 0 && time.Now().Before(popupUntil) {
		entry := entries[len(entries)-1]
		popupTop := int32(h-157)
		if downloadNoticeHit.job != "" { popupTop = int32(h-287) }
		popup := rect{int32(max(16,w-429)),popupTop,int32(w-19),popupTop+77}
		notificationPopupBounds = popup
		roundFill(hdc,popup,cPanel,16)
		strokeRound(hdc,popup,cAccent2,1,16)
		text(hdc,entry.Title,rect{popup.Left+15,popup.Top+10,popup.Right-15,popup.Top+36},fontCard,cText,dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		text(hdc,entry.Detail,rect{popup.Left+15,popup.Top+39,popup.Right-15,popup.Bottom-8},fontSmall,cMuted,dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	}
}

func handleNotificationClick(x, y int) bool {
	if inRect(x,y,notificationBellBounds) || inRect(x,y,notificationPopupBounds) {
		notificationPanelOpen = !notificationPanelOpen
		startNotificationBellAnimation()
		pInvalidateRect.Call(mainHWND,0,0)
		return true
	}
	if notificationPanelOpen {
		if inRect(x,y,notificationPanelBounds) { return true }
		notificationPanelOpen = false
		startNotificationBellAnimation()
		pInvalidateRect.Call(mainHWND,0,0)
		return true
	}
	return false
}

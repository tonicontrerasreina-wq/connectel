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
	Source  string    `json:"source,omitempty"`
	SourceID string   `json:"source_id,omitempty"`
	Game    string    `json:"game,omitempty"`
	Read    bool      `json:"read,omitempty"`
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
var notificationClearBounds rect
type notificationHit struct { bounds rect; entryID, jobID, action string }
var notificationHits []notificationHit

// notificationBellRect places the bell with the other header buttons, where it
// never covers a game.
func notificationBellRect(w int) rect {
	right := int32(w - 24)
	if detailGame == nil && telegramView == "" {
		right -= 104 // Theme and settings.
	}
	return rect{right - 44, 22, right, 60}
}

func notificationPanelRect(w, h int) rect {
	width := int32(min(410, w-32))
	return rect{int32(w)-width-19, 70, int32(w-19), int32(max(180,min(h-20,650)))}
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
	var added []gameFolder
	dirty := false
	for _, game := range games {
		key := notificationGameKey(game)
		if !notificationCenter.KnownGames[key] && notificationCenter.initialized {
			added = append(added, game)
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
		sort.Slice(added, func(i, j int) bool { return added[i].Name < added[j].Name })
		for i, game := range added {
			notificationCenter.addLocked(notificationEntry{ID: fmt.Sprintf("games:%d:%d", time.Now().UnixNano(), i), Title: "Nuevo juego añadido", Detail: game.Name, Source: game.Source, SourceID: game.SourceID, Created: time.Now()})
		}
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
		detail := downloadTitle(job)
		if job.Status == "error" && job.Error != "" {
			detail += " · " + job.Error
		}
		notificationCenter.addLocked(notificationEntry{ID: "job:" + id, Title: title, Detail: detail, Game: job.Game, Created: time.Now()})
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
	if len(center.Entries) > 200 { center.Entries = center.Entries[len(center.Entries)-200:] }
	center.popupUntil = time.Now().Add(3 * time.Second)
}

// lastDownloadNotice returns the newest notice when it is about a download.
func lastDownloadNotice() (title, detail string) {
	notificationCenter.Lock()
	defer notificationCenter.Unlock()
	if n := len(notificationCenter.Entries); n > 0 {
		if entry := notificationCenter.Entries[n-1]; !entry.Read && strings.HasPrefix(entry.ID, "job:") {
			return entry.Title, entry.Detail
		}
	}
	return "", ""
}

func wakeNotifications() {
	if mainHWND != 0 {
		pPostMessageW.Call(mainHWND, wmAppNotifications, 0, 0)
	}
}

func openNotificationPanel() {
	notificationPanelOpen = true
	notificationCenter.Lock()
	changed := false
	for i := range notificationCenter.Entries {
		if !notificationCenter.Entries[i].Read {
			notificationCenter.Entries[i].Read = true
			changed = true
		}
	}
	if changed { saveNotificationsLocked() }
	notificationCenter.Unlock()
}

func notificationGame(source, sourceID, name string) (gameFolder, bool) {
	ns.RLock()
	defer ns.RUnlock()
	for _, game := range ns.Folders {
		if sourceID != "" && game.Source == source && game.SourceID == sourceID { return game, true }
		if sourceID == "" && game.Name == name { return game, true }
	}
	return gameFolder{}, false
}

func activeNotificationJobs() []downloadJob {
	ns.RLock()
	defer ns.RUnlock()
	jobs := make([]downloadJob, 0, len(ns.Jobs))
	for _, job := range ns.Jobs {
		if !downloadFinished(job) { jobs = append(jobs, job) }
	}
	sort.Slice(jobs, func(i, j int) bool { return downloadBefore(jobs[i], jobs[j]) })
	return jobs
}

func notificationEntryGame(entry notificationEntry) (gameFolder, bool) {
	if entry.Game != "" {
		return downloadGame(downloadJob{Game: entry.Game})
	}
	return notificationGame(entry.Source, entry.SourceID, strings.SplitN(entry.Detail, " · ", 2)[0])
}

// Launchers can report internal names; notifications show the readable one.
func notificationDetail(entry notificationEntry) string {
	if entry.Game != "" || entry.Source == "" {
		return entry.Detail
	}
	return gameDisplayName(gameFolder{Name: entry.Detail, Source: entry.Source, SourceID: entry.SourceID})
}

func openNotificationEntry(entry notificationEntry) bool {
	game, ok := notificationEntryGame(entry)
	if !ok { return false }
	notificationPanelOpen = false
	openGameDetails(game)
	return true
}

func drawNotificationCenter(hdc uintptr, w, h int) {
	notificationBellBounds = notificationBellRect(w)
	notificationPanelBounds = rect{}
	notificationPopupBounds = rect{}
	notificationClearBounds = rect{}
	notificationHits = notificationHits[:0]
	if w < 360 || h < 240 {
		return
	}
	notificationCenter.Lock()
	entries := append([]notificationEntry(nil), notificationCenter.Entries...)
	popupUntil := notificationCenter.popupUntil
	notificationCenter.Unlock()
	jobs := activeNotificationJobs()
	bell := notificationBellBounds
	if detailGame != nil {
		drawGlassPanel(hdc, bell, 18, 1) // Readable over any picture.
	} else if notificationPanelOpen || inRect(int(glassMouse.X), int(glassMouse.Y), bell) {
		roundFill(hdc, bell, cPanel2, 18)
	}
	drawNotificationBell(hdc, bell)
	unread := 0
	for _, entry := range entries { if !entry.Read { unread++ } }
	if unread > 0 || len(jobs) > 0 {
		roundFill(hdc, rect{bell.Right - 17, bell.Top + 5, bell.Right - 7, bell.Top + 15}, cSignal, 10)
	}
	if notificationPanelOpen {
		panel := notificationPanelRect(w, h)
		notificationPanelBounds = panel
		roundFill(hdc, panel, cPanel, 18)
		strokeRound(hdc, panel, cLine, 1, 18)
		text(hdc, "Notificaciones", rect{panel.Left+18,panel.Top+12,panel.Right-125,panel.Top+48},fontCard,cText,dtLeft|dtVCenter|dtSingleLine)
		if len(entries) > 0 {
			notificationClearBounds = rect{panel.Right-112,panel.Top+13,panel.Right-14,panel.Top+44}
			drawButton(hdc, notificationClearBounds, "Borrar todo", false)
		}
		fill(hdc, rect{panel.Left+14,panel.Top+52,panel.Right-14,panel.Top+53}, cLine)
		if len(entries)+len(jobs) == 0 {
			text(hdc,"No hay notificaciones",rect{panel.Left+18,panel.Top+70,panel.Right-18,panel.Top+120},fontSmall,cMuted,dtLeft|dtVCenter|dtSingleLine)
		}
		items := len(jobs)+len(entries)
		visible := max(1,int((panel.Bottom-panel.Top-70)/94))
		notificationScroll = max(0,min(notificationScroll,max(0,items-visible)))
		for slot := 0; slot < visible && notificationScroll+slot < items; slot++ {
			index := notificationScroll+slot
			y := panel.Top+63+int32(slot)*94
			card := rect{panel.Left+12,y,panel.Right-12,y+87}
			if card.Bottom > panel.Bottom-8 { break }
			roundFill(hdc,card,cPanel2,12)
			strokeRound(hdc,card,cLine,1,12)
			if index < len(jobs) {
				job := jobs[index]
				status := "Descargando"
				if job.Status == "paused" { status = "Descarga pausada" }
				if downloadWaiting(job) { status = "En cola" }
				if job.Status == "extracting" { status = "Descomprimiendo" }
				game, _ := downloadGame(job)
				left := card.Left+137
				drawDownloadCover(hdc,rect{card.Left+9,y+10,card.Left+127,y+77},downloadCover(game,118,67,false),game.Name,game.Source,10)
				text(hdc,status,rect{left,y+7,card.Right-90,y+27},fontBody,cText,dtLeft|dtVCenter|dtSingleLine)
				text(hdc,fmt.Sprintf("%d%%",job.Percent),rect{card.Right-78,y+7,card.Right-12,y+27},fontSmall,cMuted,dtRight|dtVCenter|dtSingleLine)
				text(hdc,downloadTitle(job),rect{left,y+29,card.Right-12,y+50},fontSmall,cMuted,dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
				bar := rect{left,y+62,card.Right-80,y+70}
				drawDownloadBar(hdc,bar,downloadPercent(job),coverAccent(downloadCover(game,118,67,false)))
				pause := rect{card.Right-70,y+51,card.Right-40,y+80}
				cancel := rect{card.Right-38,y+51,card.Right-8,y+80}
				pauseLabel := "Ⅱ"; if job.Status == "paused" { pauseLabel = "▶" }
				drawButton(hdc,pause,pauseLabel,false)
				drawButton(hdc,cancel,"×",false)
				notificationHits = append(notificationHits,notificationHit{bounds:pause,jobID:job.ID,action:"pause"},notificationHit{bounds:cancel,jobID:job.ID,action:"cancel"})
				continue
			}
			entry := entries[len(entries)-1-(index-len(jobs))]
			left := card.Left+13
			if game, ok := notificationEntryGame(entry); ok {
				drawDownloadCover(hdc,rect{card.Left+9,y+10,card.Left+127,y+77},downloadCover(game,118,67,false),game.Name,game.Source,10)
				left = card.Left+137
			}
			text(hdc,entry.Title,rect{left,y+9,card.Right-12,y+31},fontBody,cText,dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			text(hdc,notificationDetail(entry),rect{left,y+34,card.Right-12,y+57},fontSmall,cMuted,dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			text(hdc,entry.Created.Local().Format("02/01 15:04"),rect{left,y+59,card.Right-12,y+79},fontSmall,cMuted,dtLeft|dtVCenter|dtSingleLine)
			notificationHits = append(notificationHits,notificationHit{bounds:card,entryID:entry.ID,action:"open"})
		}
	} else if len(entries) > 0 && time.Now().Before(popupUntil) {
		entry := entries[len(entries)-1]
		popupTop := int32(70)
		popup := rect{int32(max(16,w-429)),popupTop,int32(w-19),popupTop+77}
		notificationPopupBounds = popup
		roundFill(hdc,popup,cPanel,16)
		strokeRound(hdc,popup,cAccent2,1,16)
		left := popup.Left+15
		if game, ok := notificationEntryGame(entry); ok {
			drawDownloadCover(hdc,rect{popup.Left+10,popup.Top+9,popup.Left+128,popup.Bottom-9},downloadCover(game,118,59,false),game.Name,game.Source,10)
			left = popup.Left+140
		}
		text(hdc,entry.Title,rect{left,popup.Top+10,popup.Right-15,popup.Top+36},fontCard,cText,dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		text(hdc,notificationDetail(entry),rect{left,popup.Top+39,popup.Right-15,popup.Bottom-8},fontSmall,cMuted,dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	}
}

func handleNotificationClick(x, y int) bool {
	if inRect(x,y,notificationPopupBounds) {
		notificationCenter.Lock()
		var latest notificationEntry
		if n := len(notificationCenter.Entries); n > 0 {
			latest = notificationCenter.Entries[n-1]
			notificationCenter.Entries[n-1].Read = true
			saveNotificationsLocked()
		}
		notificationCenter.Unlock()
		if openNotificationEntry(latest) { return true }
		openNotificationPanel()
		pInvalidateRect.Call(mainHWND,0,0)
		return true
	}
	if inRect(x,y,notificationBellBounds) {
		notificationPanelOpen = !notificationPanelOpen
		if notificationPanelOpen { openNotificationPanel(); notificationScroll = 0 }
		startNotificationBellAnimation()
		pInvalidateRect.Call(mainHWND,0,0)
		return true
	}
	if notificationPanelOpen {
		if inRect(x,y,notificationClearBounds) {
			notificationCenter.Lock()
			notificationCenter.Entries = nil
			saveNotificationsLocked()
			notificationCenter.Unlock()
			notificationScroll = 0
			pInvalidateRect.Call(mainHWND,0,0)
			return true
		}
		for _, hit := range notificationHits {
			if !inRect(x,y,hit.bounds) { continue }
			if hit.jobID != "" {
				if hit.action == "cancel" { go actionPost("/api/cancel-download",map[string]any{"job_id":hit.jobID},"Cancelando descarga…") }
				if hit.action == "pause" {
					ns.RLock(); job := ns.Jobs[hit.jobID]; ns.RUnlock()
					endpoint, message := "/api/pause-download", "Pausando descarga…"
					if job.Status == "paused" { endpoint, message = "/api/resume-download", "Reanudando descarga…" }
					go actionPost(endpoint,map[string]any{"job_id":hit.jobID},message)
				}
				return true
			}
			if hit.entryID != "" {
				notificationCenter.Lock()
				var entry notificationEntry
				for _, candidate := range notificationCenter.Entries { if candidate.ID == hit.entryID { entry = candidate; break } }
				notificationCenter.Unlock()
				if openNotificationEntry(entry) { return true }
				return true
			}
		}
		if inRect(x,y,notificationPanelBounds) { return true }
		notificationPanelOpen = false
		startNotificationBellAnimation()
		pInvalidateRect.Call(mainHWND,0,0)
		return true
	}
	return false
}

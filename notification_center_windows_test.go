//go:build windows

package main

import (
	"os"
	"testing"
	"time"
)

func TestNotificationsPersistNewGamesAndDownloadResults(t *testing.T) {
	oldCenter := notificationCenter.savedNotifications
	oldInitialized := notificationCenter.initialized
	oldPopup := notificationCenter.popupUntil
	defer func() {
		notificationCenter.savedNotifications = oldCenter
		notificationCenter.initialized = oldInitialized
		notificationCenter.popupUntil = oldPopup
	}()
	oldAppData := os.Getenv("LOCALAPPDATA")
	t.Setenv("LOCALAPPDATA", t.TempDir())
	defer os.Setenv("LOCALAPPDATA", oldAppData)
	notificationCenter.savedNotifications = savedNotifications{KnownGames: map[string]bool{}, KnownJobs: map[string]bool{}}
	notificationCenter.initialized = false
	seedNotificationsFromCachedGames([]gameFolder{{Name: "Anterior", Source: "steam", SourceID: "1"}})
	recordLibraryNotifications([]gameFolder{{Name: "Anterior", Source: "steam", SourceID: "1"}, {Name: "Nuevo", Source: "steam", SourceID: "2"}})
	recordLibraryNotifications([]gameFolder{{Name: "Anterior", Source: "steam", SourceID: "1"}, {Name: "Nuevo", Source: "steam", SourceID: "2"}})
	recordDownloadNotifications(map[string]downloadJob{"completed": {ID: "completed", Name: "Nuevo", Status: "done"}})
	recordDownloadNotifications(map[string]downloadJob{"completed": {ID: "completed", Name: "Nuevo", Status: "done"}})
	if got := len(notificationCenter.Entries); got != 2 {
		t.Fatalf("expected one game and one download notification, got %d", got)
	}
	loadNotifications()
	if got := len(notificationCenter.Entries); got != 2 || !notificationCenter.KnownJobs["completed"] {
		t.Fatalf("notification history did not survive reload: %+v", notificationCenter.savedNotifications)
	}
}

func TestNotificationBellUsesTransparentArtworkAndSettles(t *testing.T) {
	if !loadNotificationBellAlpha() {
		t.Fatal("notification bell image could not be decoded")
	}
	if notificationBellAlpha[0] != 0 || notificationBellAlpha[48*96+48] < 200 {
		t.Fatal("notification bell image has a visible background or an empty center")
	}
	if notificationBellAngle(0) != 0 || notificationBellAngle(notificationBellDuration) != 0 {
		t.Fatal("bell must rest before and after the animation")
	}
	if notificationBellAngle(40*time.Millisecond) == 0 {
		t.Fatal("bell did not move after opening")
	}
}

func TestNotificationPanelBlocksUnderlyingControlsAndShakesOnClose(t *testing.T) {
	oldOpen, oldBell, oldPanel, oldPopup, oldStarted := notificationPanelOpen, notificationBellBounds, notificationPanelBounds, notificationPopupBounds, notificationBellStarted
	defer func() {
		notificationPanelOpen, notificationBellBounds, notificationPanelBounds, notificationPopupBounds, notificationBellStarted = oldOpen, oldBell, oldPanel, oldPopup, oldStarted
	}()
	notificationPanelOpen = false
	notificationBellBounds = rect{0, 0, 40, 40}
	notificationPanelBounds = rect{50, 0, 150, 100}
	notificationPopupBounds = rect{}
	if !handleNotificationClick(10, 10) || !notificationPanelOpen || notificationBellStarted.IsZero() {
		t.Fatal("bell did not open the panel and start shaking")
	}
	if !notificationCoversPoint(70, 50) || !handleNotificationClick(70, 50) || !notificationPanelOpen {
		t.Fatal("panel did not block a click on the content underneath")
	}
	notificationBellStarted = time.Time{}
	if !handleNotificationClick(10, 10) || notificationPanelOpen || notificationBellStarted.IsZero() {
		t.Fatal("bell did not shake when closing the panel")
	}
}

func TestOpeningNotificationsMarksHistoryRead(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	notificationCenter.Lock()
	previous := notificationCenter.savedNotifications
	previousOpen := notificationPanelOpen
	notificationCenter.savedNotifications = savedNotifications{KnownGames: map[string]bool{}, KnownJobs: map[string]bool{}, Entries: []notificationEntry{{ID: "new", Title: "Nuevo juego añadido", Detail: "Example"}}}
	notificationCenter.Unlock()
	t.Cleanup(func() { notificationCenter.Lock(); notificationCenter.savedNotifications = previous; notificationCenter.Unlock(); notificationPanelOpen = previousOpen })
	openNotificationPanel()
	if !notificationCenter.Entries[0].Read { t.Fatal("opening the panel did not mark the notification read") }
	loadNotifications()
	if !notificationCenter.Entries[0].Read { t.Fatal("read state was not persisted") }
}

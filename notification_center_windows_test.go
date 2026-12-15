//go:build windows

package main

import (
	"os"
	"testing"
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

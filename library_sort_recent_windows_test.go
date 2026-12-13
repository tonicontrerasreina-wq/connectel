//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecentGameDateFormats(t *testing.T) {
	for _, value := range []string{"2026-12-03", "3 DIC 2026", "Dec 3, 2026"} {
		if got := gameDateValue(value); got != gameDateValue("2026-12-03") {
			t.Fatalf("date %q parsed as %d", value, got)
		}
	}
	if gameDateValue("n/a") != 0 {
		t.Fatal("invalid date accepted")
	}
}

func TestGamePlayHistorySurvivesReload(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	path := gamePlayHistoryPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	gamePlayHistory.Lock()
	previousLoaded, previousTimes := gamePlayHistory.loaded, gamePlayHistory.times
	gamePlayHistory.loaded = false
	gamePlayHistory.times = map[string]int64{}
	gamePlayHistory.Unlock()
	defer func() {
		gamePlayHistory.Lock()
		gamePlayHistory.loaded, gamePlayHistory.times = previousLoaded, previousTimes
		gamePlayHistory.Unlock()
	}()
	recordGamePlayed("Minecraft: Java Edition")
	gamePlayHistory.Lock()
	gamePlayHistory.loaded = false
	gamePlayHistory.times = nil
	gamePlayHistory.Unlock()
	if got := gameLastPlayed("Minecraft: Java Edition"); got == 0 {
		t.Fatal("last played was not saved and reloaded")
	}
}

func TestDetectedGameUpdatesRecentOrderingWithoutOpeningConnectel(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	name := "External Game"
	key := gameHistoryKey(name)
	if err := os.MkdirAll(filepath.Dir(watchedPlayHistoryPath()), 0700); err != nil {
		t.Fatal(err)
	}
	recordWatchedGamePlayed(key)
	if got := gameLastPlayed(name); got == 0 {
		t.Fatal("externally launched game has no recent-play timestamp")
	}
	if got := gameLastPlayed("Never launched game"); got != 0 {
		t.Fatalf("unplayed game received a timestamp: %d", got)
	}
}

func TestRecentlyPlayedSortKeepsWholeLibraryAfterPlayedGames(t *testing.T) {
	previous := vaultPrefs.SortOrder
	vaultPrefs.SortOrder = "last_played"
	t.Cleanup(func() { vaultPrefs.SortOrder = previous })
	yes, no := true, false
	newer, older := time.Now().Add(-24*time.Hour).Unix(), time.Now().Add(-90*24*time.Hour).Unix()
	games := []gameFolder{
		{Name: "Unplayed uninstalled", Source: "steam", SourceID: "u1", Installed: &no},
		{Name: "Played older", Source: "steam", SourceID: "p1", Installed: &no, LastPlayed: &older},
		{Name: "Unplayed installed", Source: "steam", SourceID: "i1", Installed: &yes},
		{Name: "Played newer", Source: "steam", SourceID: "p2", Installed: &yes, LastPlayed: &newer},
		{Name: "Played recently uninstalled", Source: "steam", SourceID: "p3", Installed: &no, LastPlayed: &newer},
	}
	groups := groupedFolders(games, "", "all")
	want := []string{"Played newer", "Played recently uninstalled", "Unplayed installed", "Played older", "Unplayed uninstalled"}
	if len(groups) != len(want) {
		t.Fatalf("expected the full library, got %d games", len(groups))
	}
	for i, group := range groups {
		if group.Name != want[i] {
			t.Fatalf("position %d: got %q, want %q", i, group.Name, want[i])
		}
	}
}

//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatcherMatchesDistinctGamesAndExcludesHelpers(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "A"), filepath.Join(root, "B")
	for _, dir := range []string{a, b} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	games := []watchedGame{{ID: "epic:a", Name: "Game A", Directory: a}, {ID: "ea:b", Name: "Game B", Directory: b}}
	running := matchWatchedGames(games, []string{filepath.Join(a, "game.exe"), filepath.Join(a, "game-helper.exe"), filepath.Join(b, "game.exe"), filepath.Join(b, "setup.exe"), filepath.Join(root, "other.exe")})
	if len(running) != 2 || !running[gameHistoryKey("Game A")] || !running[gameHistoryKey("Game B")] {
		t.Fatalf("matched %v", running)
	}
	if got := matchWatchedGames(games, []string{filepath.Join(a, "game-helper.exe"), filepath.Join(b, "updater.exe")}); len(got) != 0 {
		t.Fatalf("helper counted as game: %v", got)
	}
}

func TestWatcherUsesSavedInstallPaths(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := t.TempDir()
	game := gameFolder{Name: "Sample", Source: "epic", SourceID: "artifact", InstallPath: dir}
	saved := savedStartupLibrary{Games: []gameFolder{game}}
	data, _ := json.Marshal(saved)
	if err := os.MkdirAll(filepath.Dir(startupLibraryPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(startupLibraryPath(), data, 0600); err != nil {
		t.Fatal(err)
	}
	got := loadWatchedGames()
	if len(got) != 1 || got[0].ID != "epic:artifact" {
		t.Fatalf("watched %v", got)
	}
}

func TestTrackedSessionsAccumulateAndDoNotInventTime(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	dir := playtimeSessionDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	saveTrackedSession(filepath.Join(dir, "one.json"), "Example Game", 90)
	saveTrackedSession(filepath.Join(dir, "two.json"), "Example Game", 30)
	trackedPlaytimeCache.Lock()
	previousAt, previousTimes := trackedPlaytimeCache.at, trackedPlaytimeCache.times
	trackedPlaytimeCache.at = time.Time{}
	trackedPlaytimeCache.Unlock()
	defer func() {
		trackedPlaytimeCache.Lock()
		trackedPlaytimeCache.at, trackedPlaytimeCache.times = previousAt, previousTimes
		trackedPlaytimeCache.Unlock()
	}()
	if minutes, known := trackedPlaytimeMinutes("Example Game"); !known || minutes != 2 {
		t.Fatalf("got %v minutes, known=%v", minutes, known)
	}
	if _, known := trackedPlaytimeMinutes("Other Game"); known {
		t.Fatal("an unrelated game was assigned playtime")
	}
}

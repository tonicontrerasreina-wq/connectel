//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStartupLibraryRestoresAndValidatesLocalExecutable(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	g := gameFolder{Name: "Example", Source: "telegram", SourceID: "example"}
	key := catalogKey(g)
	exe := filepath.Join(t.TempDir(), "game.exe")
	if err := os.WriteFile(exe, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	localGameState.Lock()
	old := localGameState.files
	localGameState.files = map[string]localGameFiles{key: {play: exe, folder: filepath.Dir(exe)}}
	localGameState.Unlock()
	t.Cleanup(func() { localGameState.Lock(); localGameState.files = old; localGameState.Unlock() })
	saveStartupLibrary([]gameFolder{g})
	localGameState.Lock()
	localGameState.files = map[string]localGameFiles{}
	localGameState.Unlock()
	if got := loadStartupLibrary(); len(got) != 1 || localFiles(g).play != exe {
		t.Fatalf("snapshot not restored: %+v", got)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	loadStartupLibrary()
	if localFiles(g).play != "" {
		t.Fatal("deleted executable treated as installed")
	}
}

func TestNewlyDetectedGameFoldersAreQueuedByPlatformIdentity(t *testing.T) {
	previous := []gameFolder{
		{Name: "Shared Game", Source: "steam", SourceID: "10"},
		{Name: "Shared Game", Source: "epic", SourceID: "shared-game"},
	}
	current := []gameFolder{
		{Name: "Shared Game", Source: "steam", SourceID: "10"},
		{Name: "Shared Game", Source: "epic", SourceID: "shared-game"},
		{Name: "New Game", Source: "steam", SourceID: "20"},
		{Name: "New Game", Source: "steam", SourceID: "20"},
	}
	added := newlyDetectedGameFolders(previous, current)
	if len(added) != 1 || added[0].Name != "New Game" || added[0].SourceID != "20" {
		t.Fatalf("new entries not deduplicated and detected: %+v", added)
	}
	added = newlyDetectedGameFolders(previous, append(current[:2], gameFolder{Name: "Shared Game", Source: "ubisoft", SourceID: "shared-game"}))
	if len(added) != 1 || added[0].Source != "ubisoft" {
		t.Fatalf("same title from a new platform was not treated as a new entry: %+v", added)
	}
}

func TestIncompleteStartupScanKeepsGamesUntilAuthoritativeSnapshot(t *testing.T) {
	previous := []gameFolder{
		{Name: "Old Telegram Game", Source: "telegram", SourceID: "old"},
		{Name: "Minecraft: Bedrock Edition", Source: "minecraft", SourceID: "bedrock"},
	}
	partial := []gameFolder{
		{Name: "Old Telegram Game", Source: "telegram", SourceID: "old"},
		{Name: "New Telegram Game", Source: "telegram", SourceID: "new"},
	}
	merged := mergeIncompleteStartupGames(previous, partial)
	if len(merged) != 3 || merged[0].SourceID != "old" || merged[1].SourceID != "new" || merged[2].SourceID != "bedrock" {
		t.Fatalf("partial scan hid a saved game or duplicated a current one: %+v", merged)
	}
	if added := newlyDetectedGameFolders(previous, merged); len(added) != 1 || added[0].SourceID != "new" {
		t.Fatalf("new game was not visible during the scan: %+v", added)
	}
}

func TestEpicTitleCorrectionReplacesCachedOpaqueCard(t *testing.T) {
	previous := []gameFolder{{Name: "2a86a842f0fa46d38228b4b701234567", Source: "epic", SourceID: "ns:game"}}
	current := []gameFolder{{Name: "Rocket League", Source: "epic", SourceID: "ns:game"}}
	merged := mergeIncompleteStartupGames(previous, current)
	if len(merged) != 1 || merged[0].Name != "Rocket League" {
		t.Fatalf("old Epic title survived corrected provider result: %+v", merged)
	}
	cleanStartupGameTitles(previous)
	if previous[0].Name != "Juego de Epic Games" {
		t.Fatalf("opaque Epic title remained in startup cache: %+v", previous)
	}
}

//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var epicOpaqueTitle = regexp.MustCompile(`(?i)^[0-9a-f]{24,64}$`)

func cleanStartupGameTitles(games []gameFolder) {
	for i := range games {
		game := &games[i]
		if game.Source != "epic" || !epicOpaqueTitle.MatchString(strings.TrimSpace(game.Name)) {
			continue
		}
		folder := filepath.Base(strings.TrimRight(game.InstallPath, `/\\`))
		if folder != "." && !epicOpaqueTitle.MatchString(folder) && !strings.EqualFold(folder, "Epic Games") && folder != "" {
			game.Name = folder
		} else {
			game.Name = "Juego de Epic Games"
		}
	}
}

type savedLocalGame struct{ Play, Setup, Folder string }
type savedStartupLibrary struct {
	Roots [2]string
	Saved time.Time
	Games []gameFolder
	Local map[string]savedLocalGame
}

// A provider snapshot is incomplete while launchers or Telegram are still
// scanning. Keep previously visible games until the scan is authoritative.
func mergeIncompleteStartupGames(previous, current []gameFolder) []gameFolder {
	merged := make([]gameFolder, 0, len(previous)+len(current))
	merged = append(merged, current...)
	seen := make(map[string]bool, len(previous)+len(current))
	identity := func(game gameFolder) string {
		if game.SourceID != "" {
			return game.Source + "\x00" + game.SourceID
		}
		return game.Source + "\x00" + game.Name
	}
	for _, game := range current {
		seen[identity(game)] = true
	}
	for _, game := range previous {
		if !seen[identity(game)] {
			merged = append(merged, game)
			seen[identity(game)] = true
		}
	}
	return merged
}

var startupSaveMu sync.Mutex

func startupLibraryPath() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "TelegramFileDownloader", "library-startup.json")
}

func loadStartupLibrary() []gameFolder {
	path := startupLibraryPath()
	st, err := os.Stat(path)
	if err != nil || st.Size() > 16<<20 || time.Since(st.ModTime()) > 7*24*time.Hour {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var saved savedStartupLibrary
	if json.Unmarshal(raw, &saved) != nil || len(saved.Games) == 0 {
		return nil
	}
	cleanStartupGameTitles(saved.Games)
	localGameState.Lock()
	defer localGameState.Unlock()
	if localGameState.roots != saved.Roots {
		return saved.Games
	}
	for key, item := range saved.Local {
		if item.Play != "" {
			if info, e := os.Stat(item.Play); e != nil || info.IsDir() {
				item.Play = ""
			}
		}
		if item.Setup != "" {
			if info, e := os.Stat(item.Setup); e != nil || info.IsDir() {
				item.Setup = ""
			}
		}
		if item.Folder != "" {
			if info, e := os.Stat(item.Folder); e != nil || !info.IsDir() {
				item.Folder = ""
			}
		}
		localGameState.files[key] = localGameFiles{play: item.Play, setup: item.Setup, folder: item.Folder}
	}
	localGameState.revision++
	return saved.Games
}

func saveStartupLibrary(games []gameFolder) error {
	if len(games) == 0 {
		return nil
	}
	startupSaveMu.Lock()
	defer startupSaveMu.Unlock()
	saved := savedStartupLibrary{Saved: time.Now(), Games: games, Local: map[string]savedLocalGame{}}
	localGameState.Lock()
	saved.Roots = localGameState.roots
	for key, item := range localGameState.files {
		if item.play != "" || item.setup != "" || item.folder != "" {
			saved.Local[key] = savedLocalGame{item.play, item.setup, item.folder}
		}
	}
	localGameState.Unlock()
	raw, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	return writeArtworkCache(startupLibraryPath(), raw)
}

//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var gamePlayHistory = struct {
	sync.Mutex
	loaded bool
	times  map[string]int64
}{times: make(map[string]int64)}

var watchedPlayHistory = struct {
	sync.Mutex
	at    time.Time
	times map[string]int64
}{times: make(map[string]int64)}

func gamePlayHistoryPath() string {
	return filepath.Join(filepath.Dir(vaultPreferencesPath()), "played-games.json")
}

func watchedPlayHistoryPath() string {
	return filepath.Join(filepath.Dir(gamePlayHistoryPath()), "played-games-detected.json")
}

func watchedLastPlayed(key string) int64 {
	if key == "" {
		return 0
	}
	watchedPlayHistory.Lock()
	defer watchedPlayHistory.Unlock()
	if time.Since(watchedPlayHistory.at) > 5*time.Second {
		watchedPlayHistory.times = make(map[string]int64)
		if data, err := os.ReadFile(watchedPlayHistoryPath()); err == nil {
			_ = json.Unmarshal(data, &watchedPlayHistory.times)
		}
		watchedPlayHistory.at = time.Now()
	}
	return watchedPlayHistory.times[key]
}

func recordWatchedGamePlayed(key string) {
	if key == "" {
		return
	}
	watchedPlayHistory.Lock()
	defer watchedPlayHistory.Unlock()
	times := make(map[string]int64)
	if data, err := os.ReadFile(watchedPlayHistoryPath()); err == nil {
		_ = json.Unmarshal(data, &times)
	}
	if times == nil {
		times = make(map[string]int64)
	}
	times[key] = time.Now().UnixNano()
	if data, err := json.Marshal(times); err == nil {
		if writeArtworkCache(watchedPlayHistoryPath(), data) == nil {
			watchedPlayHistory.times = times
			watchedPlayHistory.at = time.Now()
		}
	}
}

func gameHistoryKey(name string) string { return normalizedGameTitle(cleanGameTitle(name)) }

func loadGamePlayHistory() {
	gamePlayHistory.Lock()
	defer gamePlayHistory.Unlock()
	if gamePlayHistory.loaded {
		return
	}
	gamePlayHistory.loaded = true
	if data, err := os.ReadFile(gamePlayHistoryPath()); err == nil {
		_ = json.Unmarshal(data, &gamePlayHistory.times)
	}
	if gamePlayHistory.times == nil {
		gamePlayHistory.times = make(map[string]int64)
	}
}

func gameLastPlayed(name string) int64 {
	loadGamePlayHistory()
	gamePlayHistory.Lock()
	defer gamePlayHistory.Unlock()
	key := gameHistoryKey(name)
	last := gamePlayHistory.times[key]
	if detected := watchedLastPlayed(key); detected > last {
		return detected
	}
	return last
}

func recordGamePlayed(name string) {
	key := gameHistoryKey(name)
	if key == "" {
		return
	}
	loadGamePlayHistory()
	gamePlayHistory.Lock()
	defer gamePlayHistory.Unlock()
	gamePlayHistory.times[key] = time.Now().UnixNano()
	path := gamePlayHistoryPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return
	}
	data, err := json.Marshal(gamePlayHistory.times)
	if err != nil {
		return
	}
	file, err := os.CreateTemp(filepath.Dir(path), "played-games-*.tmp")
	if err != nil {
		return
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return
	}
	if err = file.Close(); err == nil {
		_ = os.Rename(file.Name(), path)
	}
}

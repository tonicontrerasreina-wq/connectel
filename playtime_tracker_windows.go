//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type trackedSession struct {
	Game    string `json:"game"`
	Seconds int64  `json:"seconds"`
}

func playtimeSessionDir() string {
	return filepath.Join(filepath.Dir(gamePlayHistoryPath()), "play-sessions")
}

func providerInstallDirectory(source, sourceID, name string) string {
	ns.RLock()
	defer ns.RUnlock()
	for _, game := range ns.Folders {
		if game.Source == source && game.SourceID == sourceID && game.Name == name {
			return game.InstallPath
		}
	}
	return ""
}

func startPlaytimeTracker(name, directory string) {
	if gameHistoryKey(name) == "" || !canWatchEpicFolder(directory) {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(executable, "--track-playtime", name, directory)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000200} // CREATE_NEW_PROCESS_GROUP
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}

func saveTrackedSession(path, name string, seconds int64) {
	if seconds <= 0 {
		return
	}
	data, err := json.Marshal(trackedSession{Game: gameHistoryKey(name), Seconds: seconds})
	if err != nil {
		return
	}
	// Each tracker has its own file, so simultaneous games cannot overwrite one another.
	_ = writeArtworkCache(path, data)
}

func runPlaytimeTracker(name, directory string) {
	if gameHistoryKey(name) == "" || !canWatchEpicFolder(directory) {
		return
	}
	if err := os.MkdirAll(playtimeSessionDir(), 0700); err != nil {
		return
	}
	path := filepath.Join(playtimeSessionDir(), fmt.Sprintf("%d-%d.json", time.Now().UnixNano(), os.Getpid()))
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	deadline := time.Now().Add(8 * time.Minute)
	var started, absent time.Time
	for now := range ticker.C {
		if _, err := os.Stat(filepath.Join(os.Getenv("LOCALAPPDATA"), "Connectel", "updates", "stop-workers")); err == nil {
			if !started.IsZero() {
				saveTrackedSession(path, name, int64(now.Sub(started).Seconds()))
			}
			return
		}
		running := epicGameProcessRunning(directory)
		if started.IsZero() {
			if !running {
				if now.After(deadline) {
					return
				}
				continue
			}
			started = now
		}
		if running {
			absent = time.Time{}
		} else if absent.IsZero() {
			absent = now
		}
		end := now
		if !absent.IsZero() {
			end = absent
		}
		seconds := int64(end.Sub(started).Seconds())
		if seconds > 0 {
			saveTrackedSession(path, name, seconds)
		}
		if (!absent.IsZero() && now.Sub(absent) >= 15*time.Second) || now.Sub(started) >= 24*time.Hour {
			return
		}
	}
}

var trackedPlaytimeCache = struct {
	sync.Mutex
	at    time.Time
	times map[string]int64
}{times: map[string]int64{}}

func trackedPlaytimeMinutes(name string) (float64, bool) {
	key := gameHistoryKey(name)
	if key == "" {
		return 0, false
	}
	trackedPlaytimeCache.Lock()
	defer trackedPlaytimeCache.Unlock()
	if time.Since(trackedPlaytimeCache.at) > 10*time.Second {
		times := map[string]int64{}
		entries, _ := os.ReadDir(playtimeSessionDir())
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(playtimeSessionDir(), entry.Name()))
			if err != nil || len(data) > 4096 {
				continue
			}
			var session trackedSession
			if json.Unmarshal(data, &session) == nil && session.Game != "" && session.Seconds > 0 && session.Seconds <= 86400 {
				times[session.Game] += session.Seconds
			}
		}
		trackedPlaytimeCache.times = times
		trackedPlaytimeCache.at = time.Now()
	}
	seconds := trackedPlaytimeCache.times[key]
	return float64(seconds) / 60, seconds > 0
}

var trackingSinceCache = struct {
	sync.Mutex
	at    time.Time
	label string
}{}

func trackingSinceLabel() string {
	trackingSinceCache.Lock()
	defer trackingSinceCache.Unlock()
	if time.Since(trackingSinceCache.at) > 30*time.Second {
		trackingSinceCache.label = ""
		if raw, err := os.ReadFile(filepath.Join(playtimeSessionDir(), "tracking-since.txt")); err == nil {
			if since, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw))); err == nil {
				trackingSinceCache.label = "Registrando desde: " + since.Format("02/01/2006")
			}
		}
		trackingSinceCache.at = time.Now()
	}
	return trackingSinceCache.label
}

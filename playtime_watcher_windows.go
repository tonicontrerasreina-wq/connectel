//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

type watchedGame struct {
	ID, Name, Directory string
}

func loadWatchedGames() []watchedGame {
	raw, err := os.ReadFile(startupLibraryPath())
	if err != nil || len(raw) > 16<<20 {
		return nil
	}
	var saved savedStartupLibrary
	if json.Unmarshal(raw, &saved) != nil {
		return nil
	}
	var games []watchedGame
	for _, game := range saved.Games {
		directory := game.InstallPath
		if game.Source == "telegram" {
			local := saved.Local[catalogKey(game)]
			if local.Play == "" {
				continue
			}
			directory = local.Folder
			if directory == "" {
				directory = filepath.Dir(local.Play)
			}
		}
		if gameHistoryKey(game.Name) == "" || !canWatchEpicFolder(directory) {
			continue
		}
		games = append(games, watchedGame{
			ID: game.Source + ":" + game.SourceID, Name: game.Name, Directory: filepath.Clean(directory),
		})
	}
	for _, own := range loadVaultPreferences(vaultPreferencesPath()).OwnGames {
		if directory := filepath.Dir(own.Path); gameHistoryKey(own.Name) != "" && canWatchEpicFolder(directory) {
			games = append(games, watchedGame{ID: localSource + ":" + own.Path, Name: own.Name, Directory: directory})
		}
	}
	return games
}

func runningGamePaths() []string {
	snapshot, _, _ := pProcessSnapshot.Call(2, 0)
	if snapshot == 0 || snapshot == ^uintptr(0) {
		return nil
	}
	defer pCloseHandle.Call(snapshot)
	var entry epicProcessEntry
	var buf [32768]uint16
	entry.Size = uint32(unsafe.Sizeof(entry))
	ok, _, _ := pProcessFirst.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	var paths []string
	for ok != 0 {
		process, _, _ := pOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(entry.ProcessID))
		if process != 0 {
			size := uint32(len(buf))
			found, _, _ := pProcessImagePath.Call(process, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
			pCloseHandle.Call(process)
			if found != 0 {
				paths = append(paths, syscall.UTF16ToString(buf[:size]))
			}
		}
		ok, _, _ = pProcessNext.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	}
	return paths
}

func matchWatchedGames(games []watchedGame, paths []string) map[string]bool {
	running := map[string]bool{}
	for _, path := range paths {
		best, length, ambiguous := "", 0, false
		for _, game := range games {
			if epicGameProcessPath(game.Directory, path) {
				if len(game.Directory) > length {
					best, length, ambiguous = gameHistoryKey(game.Name), len(game.Directory), false
				} else if len(game.Directory) == length && best != gameHistoryKey(game.Name) {
					ambiguous = true
				}
			}
		}
		if best != "" && !ambiguous {
			running[best] = true
		}
	}
	return running
}

func ensurePlaytimeWatcher() {
	prefs := loadVaultPreferences(vaultPreferencesPath())
	if prefs.PlaytimeAutostart && !prefs.DisablePlaytimeTracking {
		_ = configurePlaytimeAutostart(true)
	}
	if prefs.DisablePlaytimeTracking {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(executable, "--watch-playtime")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000200}
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}

func configurePlaytimeAutostart(enabled bool) error {
	const runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	args := []string{"delete", runKey, "/v", "ConnectelPlaytime", "/f"}
	if enabled {
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		args = []string{"add", runKey, "/v", "ConnectelPlaytime", "/t", "REG_SZ", "/d", `"` + executable + `" --watch-playtime`, "/f"}
	}
	cmd := exec.Command("reg.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

func runPlaytimeWatcher() {
	h, _, callErr := pCreateMutexW.Call(0, 1, uintptr(unsafe.Pointer(utf16("Local\\ConnectelPlaytimeWatcher-v1"))))
	if h == 0 {
		return
	}
	defer pCloseHandle.Call(h)
	if errno, ok := callErr.(syscall.Errno); ok && errno == errorAlreadyExists {
		return
	}
	_ = os.MkdirAll(playtimeSessionDir(), 0700)
	if marker, err := os.OpenFile(filepath.Join(playtimeSessionDir(), "tracking-since.txt"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err == nil {
		_, _ = marker.WriteString(time.Now().Format(time.RFC3339))
		_ = marker.Close()
	}
	type session struct {
		path        string
		seconds     int64
		last, saved time.Time
	}
	active := map[string]*session{}
	var sessionID uint64
	var games []watchedGame
	var loaded time.Time
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for now := range ticker.C {
		if _, err := os.Stat(filepath.Join(os.Getenv("LOCALAPPDATA"), "Connectel", "updates", "stop-workers")); err == nil {
			for key, item := range active {
				saveTrackedSession(item.path, key, item.seconds)
			}
			return
		}
		if time.Since(loaded) > 30*time.Second {
			if loadVaultPreferences(vaultPreferencesPath()).DisablePlaytimeTracking {
				for key, item := range active {
					saveTrackedSession(item.path, key, item.seconds)
				}
				return
			}
			games, loaded = loadWatchedGames(), now
		}
		running := matchWatchedGames(games, runningGamePaths())
		for key, item := range active {
			if !running[key] {
				saveTrackedSession(item.path, key, item.seconds)
				delete(active, key)
				continue
			}
			// Monotonic delta with a cap: sleeping/hibernating never becomes playtime.
			delta := now.Sub(item.last)
			if delta > 0 && delta <= 4*time.Second {
				item.seconds += int64(delta.Seconds())
			}
			item.last = now
			if now.Sub(item.saved) >= 10*time.Second {
				saveTrackedSession(item.path, key, item.seconds)
				item.saved = now
			}
		}
		for key := range running {
			if active[key] == nil {
				sessionID++
				active[key] = &session{path: filepath.Join(playtimeSessionDir(), fmt.Sprintf("%d-%d-%d.json", now.UnixNano(), os.Getpid(), sessionID)), last: now, saved: now}
				recordWatchedGamePlayed(key)
			}
		}
	}
}

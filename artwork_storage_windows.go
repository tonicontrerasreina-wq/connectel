//go:build windows

package main

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const artworkDiskBudget int64 = 512 << 20

var artworkHousekeeping struct {
	sync.Mutex
	running bool
	checked time.Time
	added   int64
}

func scheduleArtworkCleanup(dir string, added int) {
	artworkHousekeeping.Lock()
	defer artworkHousekeeping.Unlock()
	artworkHousekeeping.added += int64(added)
	if artworkHousekeeping.running || (time.Since(artworkHousekeeping.checked) < 6*time.Hour && artworkHousekeeping.added < 32<<20) {
		return
	}
	artworkHousekeeping.running = true
	artworkHousekeeping.checked = time.Now()
	artworkHousekeeping.added = 0
	go func() {
		pruneArtwork(dir, artworkDiskBudget)
		artworkHousekeeping.Lock()
		artworkHousekeeping.running = false
		artworkHousekeeping.Unlock()
	}()
}

// Only downloaded image blobs are expendable. Metadata and local files are
// kept independently, even when they share the cache directory.
func pruneArtwork(dir string, budget int64) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || !strings.EqualFold(filepath.Clean(dir), filepath.Clean(resolved)) {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var blobs []os.FileInfo
	var total int64
	for _, e := range entries {
		name := e.Name()
		if len(name) != 68 || !strings.HasSuffix(name, ".img") || !e.Type().IsRegular() {
			continue
		}
		if _, err := hex.DecodeString(name[:64]); err != nil {
			continue
		}
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		blobs = append(blobs, fi)
		total += fi.Size()
	}
	if total <= budget {
		return
	}
	sort.Slice(blobs, func(i, j int) bool { return blobs[i].ModTime().Before(blobs[j].ModTime()) })
	for _, fi := range blobs {
		if err := os.Remove(filepath.Join(dir, fi.Name())); err == nil {
			total -= fi.Size()
		}
		if total <= budget {
			break
		}
	}
}

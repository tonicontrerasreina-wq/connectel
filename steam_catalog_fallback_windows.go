//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// An independent name index includes games omitted by Steam's store search.
// Every match is checked again against Steam's own app-details response.
var steamNameIndex = struct {
	sync.Mutex
	ids       map[string][]int
	attempted time.Time
}{}

func steamCatalogIDs(ctx context.Context, name string) []int {
	steamNameIndex.Lock()
	defer steamNameIndex.Unlock()
	if steamNameIndex.ids == nil && time.Since(steamNameIndex.attempted) > 15*time.Minute {
		steamNameIndex.attempted = time.Now()
		path := filepath.Join(os.Getenv("LOCALAPPDATA"), "TelegramFileDownloader", "artwork", "steam-name-index.json")
		var raw []byte
		downloaded := false
		if st, err := os.Stat(path); err == nil && time.Since(st.ModTime()) < 7*24*time.Hour && st.Size() < 16<<20 {
			raw, _ = os.ReadFile(path)
		}
		if len(raw) == 0 {
			req, err := http.NewRequestWithContext(ctx, "GET", "https://raw.githubusercontent.com/Austrum-lab/steam-appdb/master/data/game.json", nil)
			if err == nil {
				resp, err := catalogHTTP.Do(req)
				if err == nil {
					if resp.StatusCode == http.StatusOK {
						raw, _ = io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
						downloaded = true
					}
					resp.Body.Close()
					if len(raw) > 16<<20 {
						raw = nil
					}
				}
			}
		}
		var items []struct {
			AppID int    `json:"appid"`
			Name  string `json:"name"`
		}
		if len(raw) > 0 && json.Unmarshal(raw, &items) == nil && len(items) > 0 {
			index := make(map[string][]int, len(items))
			for _, item := range items {
				if item.AppID > 0 {
					key := storeTitleKey(item.Name)
					if key != "" {
						index[key] = append(index[key], item.AppID)
					}
				}
			}
			steamNameIndex.ids = index
			if downloaded {
				writeArtworkCache(path, raw)
			}
		}
	}
	return append([]int(nil), steamNameIndex.ids[storeTitleKey(name)]...)
}

func steamIndexedMetadata(ctx context.Context, name string) (gameMetadata, error) {
	for _, id := range steamCatalogIDs(ctx, name) {
		m, err := steamMetadata(ctx, fmt.Sprint(id))
		if err == nil && sameStoreGameTitle(name, m.Title) {
			return m, nil
		}
	}
	return gameMetadata{}, fmt.Errorf("no verified Steam match")
}

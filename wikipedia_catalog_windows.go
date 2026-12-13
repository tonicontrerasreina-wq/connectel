//go:build windows

package main

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"
)

// Exact-title Wikipedia summaries provide a fallback for games absent from
// Steam and the repack catalogues. Both title and article type are checked;
// generic image-search thumbnails are never assigned to a game by guesswork.
func wikipediaTitleMetadata(ctx context.Context, name string) gameMetadata {
	name = cleanGameTitle(name)
	if name == "" {
		return gameMetadata{}
	}
	var result gameMetadata
	for _, lang := range []string{"es", "en"} {
		target := "https://" + lang + ".wikipedia.org/api/rest_v1/page/summary/" + url.PathEscape(strings.ReplaceAll(name, " ", "_"))
		raw, err := catalogRead(ctx, target)
		if err != nil {
			continue
		}
		var entry struct {
			Title, Extract, Description, Type string
			Thumbnail, Originalimage          struct{ Source string }
		}
		if json.Unmarshal(raw, &entry) != nil || entry.Type == "disambiguation" || !sameStoreGameTitle(name, entry.Title) {
			continue
		}
		kind := strings.ToLower(entry.Description)
		if !strings.Contains(kind, "videojuego") && !strings.Contains(kind, "video game") && !strings.Contains(kind, "computer game") {
			continue
		}
		if result.Description == "" {
			result.Description = catalogText(entry.Extract)
			result.SourceURL = "https://" + lang + ".wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(entry.Title, " ", "_"))
		}
		cover := entry.Originalimage.Source
		if !allowedArtwork(cover) {
			cover = entry.Thumbnail.Source
		}
		if result.Cover == "" && allowedArtwork(cover) {
			result.Cover = cover
		}
		if result.Description != "" && result.Cover != "" {
			break
		}
	}
	if result.Description != "" || result.Cover != "" {
		result.Title, result.Source, result.Fetched = name, "Wikipedia", time.Now()
	}
	return result
}

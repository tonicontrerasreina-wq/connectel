//go:build windows

package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestLiveMetadataForNewGame(t *testing.T) {
	name := os.Getenv("CONNECTEL_LIVE_METADATA_TITLE")
	if name == "" {
		t.Skip("set CONNECTEL_LIVE_METADATA_TITLE to verify a new game against live sources")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	m := fetchGameMetadata(ctx, gameFolder{Name: name, Source: "telegram"})
	if m.Cover == "" || m.Description == "" {
		t.Fatalf("metadata missing for %q: %+v", name, m)
	}
	image, err := catalogRead(ctx, m.Cover)
	if err != nil || decodeArtwork(image) == nil {
		t.Fatalf("cover could not be displayed for %q: %v (%s)", name, err, m.Cover)
	}
	t.Logf("verified %q from %s with %d gameplay images", name, m.Source, len(m.Screenshots))
}

//go:build windows

package main

import (
	"fmt"
	"testing"
)

func TestLibraryCountsMatchDeduplicatedVisibleCards(t *testing.T) {
	old := vaultPrefs
	defer func() { vaultPrefs = old; librarySourcesCache.valid = false }()
	vaultPrefs.Enabled = nil
	vaultPrefs.SortOrder = "original"
	games := make([]gameFolder, 0, 81)
	for i := 0; i < 78; i++ {
		games = append(games, gameFolder{Name: fmt.Sprintf("Juego %02d", i), Source: "telegram"})
	}
	for i := 0; i < 3; i++ {
		games = append(games, gameFolder{Name: fmt.Sprintf("Juego %02d", i), Source: "steam"})
	}
	visibleLibrarySources(games)
	if got := librarySourcesCache.counts["all"]; got != 78 {
		t.Fatalf("total count=%d, visible cards=%d", got, len(groupedFolders(games, "", "all")))
	}
	if got := librarySourcesCache.counts["steam"]; got != 3 {
		t.Fatalf("Steam count=%d, want 3 distinct games", got)
	}
}

func TestVisibleLibrarySourcesUpdatesOnPublicationAndSettings(t *testing.T) {
	old := vaultPrefs
	defer func() { vaultPrefs = old; librarySourcesCache.valid = false }()
	vaultPrefs.Enabled = nil
	source := []gameFolder{{Name: "A", Source: "steam"}, {Name: "B", Source: "epic"}}
	got := visibleLibrarySources(source)
	if len(got) != 2 {
		t.Fatal(got)
	}
	vaultPrefs.Enabled = map[string]bool{"steam": true}
	got = visibleLibrarySources(source)
	if len(got) != 1 || got[0].Name != "A" {
		t.Fatal(got)
	}
	vaultPrefs.Enabled["epic"] = true
	got = visibleLibrarySources(source)
	if len(got) != 2 {
		t.Fatal(got)
	}
	newer := []gameFolder{{Name: "C", Source: "steam"}, {Name: "D", Source: "epic"}}
	got = visibleLibrarySources(newer)
	if len(got) != 2 || got[0].Name != "C" {
		t.Fatal(got)
	}
}

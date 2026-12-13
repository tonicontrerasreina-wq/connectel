//go:build windows

package main

import (
	"fmt"
	"reflect"
	"testing"
)

func TestPreparedLibraryUpdatesWhenInputsChange(t *testing.T) {
	oldPrefs := vaultPrefs
	defer func() { vaultPrefs = oldPrefs; libraryFrameCache.valid = false }()
	vaultPrefs.Enabled = nil
	vaultPrefs.SortOrder = "original"
	installed := false
	games := []gameFolder{{Name: "Portal", Source: "telegram", FileCount: 1}, {Name: "Portal", Source: "steam", SourceID: "400", Installed: &installed}}
	cards := preparedLibraryCards(games, "", "all")
	if len(cards) != 1 || len(cards[0].installs) != 1 {
		t.Fatalf("missing platform: %+v", cards)
	}
	installedNow := true
	games[1].Installed = &installedNow
	cards = preparedLibraryCards(games, "", "all")
	if len(cards[0].installs) != 0 || len(cards[0].installed) != 1 {
		t.Fatalf("stale install state: %+v", cards[0])
	}
	if len(preparedLibraryCards(games, "no coincide", "all")) != 0 {
		t.Fatal("search did not update")
	}
}

func BenchmarkLibraryPreparation(b *testing.B) {
	oldPrefs := vaultPrefs
	defer func() { vaultPrefs = oldPrefs; libraryFrameCache.valid = false }()
	vaultPrefs.Enabled = nil
	vaultPrefs.SortOrder = "original"
	installed := false
	games := make([]gameFolder, 0, 100)
	for i := 0; i < 50; i++ {
		name := fmt.Sprintf("Example Game %d", i)
		games = append(games, gameFolder{Name: name, Source: "telegram", FileCount: 1}, gameFolder{Name: name, Source: "steam", SourceID: fmt.Sprint(i), Installed: &installed})
	}
	b.Run("Antes", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			groups := groupedFolders(games, "", "all")
			for _, g := range groups {
				for _, v := range g.Variants {
					if v.Source == "telegram" {
						_ = installPlatformChoices(games, v.Name)
						for _, candidate := range games {
							if candidate.Source != "telegram" && candidate.Installed != nil && *candidate.Installed {
								_ = sameGameTitle(candidate.Name, v.Name)
							}
						}
						break
					}
				}
			}
		}
	})
	b.Run("Cache", func(b *testing.B) {
		preparedLibraryCards(games, "", "all")
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = preparedLibraryCards(games, "", "all")
		}
	})
}

func TestIndexedLibraryActionsMatchReference(t *testing.T) {
	oldPrefs := vaultPrefs
	defer func() { vaultPrefs = oldPrefs; libraryFrameCache.valid = false }()
	vaultPrefs.Enabled = nil
	vaultPrefs.SortOrder = "original"
	no, yes := false, true
	games := []gameFolder{
		{Name: "Los Sims 4", Source: "telegram", FileCount: 1},
		{Name: "The Sims 4", Source: "steam", SourceID: "one", Installed: &no},
		{Name: "Los Sims 4", Source: "epic", SourceID: "two", Installed: &yes},
		{Name: "Las Sims 4", Source: "ea", SourceID: "three", Installed: &no, Installing: true},
		{Name: "The Sims 4", Source: "steam", SourceID: "four", Installed: &no},
		{Name: "Sims 4", Source: "ubisoft", SourceID: "five", Installed: &no},
	}
	for _, card := range preparedLibraryCards(games, "", "all") {
		tg := card.telegram
		if tg.Source != "telegram" {
			continue
		}
		expected := installPlatformChoices(games, tg.Name)
		if !reflect.DeepEqual(card.installs, expected) {
			t.Fatalf("install choices differ: got %+v, want %+v", card.installs, expected)
		}
		var installed, installing []gameFolder
		for _, candidate := range games {
			if candidate.Source != "telegram" && sameGameTitle(candidate.Name, tg.Name) {
				if candidate.Installing {
					installing = append(installing, candidate)
				}
				if candidate.Installed != nil && *candidate.Installed {
					installed = append(installed, candidate)
				}
			}
		}
		if !reflect.DeepEqual(card.installed, installed) || !reflect.DeepEqual(card.installing, installing) {
			t.Fatalf("installed/installing differ: %+v %+v", card.installed, card.installing)
		}
	}
}

func BenchmarkRebuildLibraryActions(b *testing.B) {
	oldPrefs := vaultPrefs
	defer func() { vaultPrefs = oldPrefs; libraryFrameCache.valid = false }()
	vaultPrefs.Enabled = nil
	vaultPrefs.SortOrder = "original"
	no := false
	games := make([]gameFolder, 0, 400)
	for i := 0; i < 200; i++ {
		name := fmt.Sprintf("The Example Game %d", i)
		games = append(games, gameFolder{Name: name, Source: "telegram", FileCount: 1}, gameFolder{Name: name, Source: "steam", SourceID: fmt.Sprint(i), Installed: &no})
	}
	b.Run("PreviousScan", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			view := groupedFolders(games, "", "all")
			for _, g := range view {
				for _, tg := range g.Variants {
					if tg.Source != "telegram" {
						continue
					}
					_ = installPlatformChoices(games, tg.Name)
					for _, candidate := range games {
						if candidate.Source != "telegram" && candidate.Installing && sameGameTitle(candidate.Name, tg.Name) {
						}
						if candidate.Source != "telegram" && candidate.Installed != nil && *candidate.Installed && sameGameTitle(candidate.Name, tg.Name) {
						}
					}
					break
				}
			}
		}
	})
	b.Run("Indexed", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			libraryFrameCache.valid = false
			_ = preparedLibraryCards(games, "", "all")
		}
	})
}

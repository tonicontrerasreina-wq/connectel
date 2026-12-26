//go:build windows

package main

import (
	"testing"
	"time"
)

func TestShelfOnlyShowsGamesToDiscover(t *testing.T) {
	yes, no := true, false
	games := []gameFolder{
		{Name: "Alpha", Source: "steam", SourceID: "1", Installed: &yes},
		{Name: "Bravo", Source: "steam", SourceID: "2", Installed: &no},
		{Name: "Charlie", Source: "steam", SourceID: "3", Installed: &no},
		{Name: "Delta", Source: "epic", SourceID: "4", Installed: &no},
		{Name: "Echo", Source: "telegram", FileCount: 2},
		{Name: "Foxtrot", Source: "telegram", FileCount: 2},
		{Name: "Golf", Source: "telegram", FileCount: 2},
		{Name: "Alpha", Source: "telegram", FileCount: 2}, // Installed on Steam.
		{Name: "Hotel", Source: "steam", SourceID: "5"},   // Not checked yet.
		{Name: "India", Source: "epic", SourceID: "6", Installed: &no, Installing: true},
	}
	withLists(t, games)
	localGameState.Lock()
	files := localGameState.files
	localGameState.files = map[string]localGameFiles{catalogKey(games[6]): {setup: "setup.exe"}} // Golf is on the disk.
	localGameState.Unlock()
	t.Cleanup(func() { localGameState.Lock(); localGameState.files = files; localGameState.Unlock() })
	moving := map[string]bool{normalizedGameTitle("Foxtrot"): true}
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	show := func(filter string) (names []string) {
		return cardNames(discoverGames(prepareLibraryView(games, "", filter, true), moving, now))
	}
	want := map[string]bool{"Bravo": true, "Charlie": true, "Delta": true, "Echo": true}
	got := show("all")
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for _, name := range got {
		if !want[name] {
			t.Fatal("already on this PC or on its way:", name)
		}
	}
	if last := got[3]; last != "Bravo" && last != "Charlie" {
		t.Fatal("every platform has its turn before one repeats:", got)
	}
	if got := show("telegram"); len(got) != 1 || got[0] != "Echo" {
		t.Fatal("in Telegram, only its own games, without those installed elsewhere:", got)
	}
}

//go:build windows

package main

import "testing"

func TestGroupPlaytimeUsesHighestKnownValue(t *testing.T) {
	a, b := 40.0, 120.0
	g := groupedFolder{Variants: []gameFolder{{PlaytimeMinutes: &a}, {}, {PlaytimeMinutes: &b}}}
	if value, ok := groupedGamePlaytime(g); !ok || value != 120 {
		t.Fatalf("got %v, %v", value, ok)
	}
	if _, ok := groupedGamePlaytime(groupedFolder{}); ok {
		t.Fatal("unknown time treated as known")
	}
}

func TestPlaytimeSortKeepsInstalledGamesFirst(t *testing.T) {
	yes, no := true, false
	short, long := 10.0, 1000.0
	installed := groupedFolder{Variants: []gameFolder{{Installed: &yes, PlaytimeMinutes: &short}}}
	uninstalled := groupedFolder{Variants: []gameFolder{{Installed: &no, PlaytimeMinutes: &long}}}
	if before, decisive := playtimeBefore(installed, uninstalled); !decisive || !before {
		t.Fatal("an uninstalled game with past playtime appeared above an installed game")
	}
	if before, decisive := playtimeBefore(uninstalled, installed); !decisive || before {
		t.Fatal("reverse ordering did not keep installed game first")
	}
}

func TestGamePlaytimeLabel(t *testing.T) {
	for _, item := range []struct {
		minutes float64
		known   bool
		want    string
	}{{0, false, "Tiempo de juego · Sin datos históricos"}, {0, true, "Tiempo de juego · 0 min"}, {61, true, "Tiempo de juego · 1 h 1 min"}} {
		if got := gamePlaytimeLabel(item.minutes, item.known); got != item.want {
			t.Errorf("got %q, want %q", got, item.want)
		}
	}
}

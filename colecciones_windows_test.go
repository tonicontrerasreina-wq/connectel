//go:build windows

package main

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func withLists(t *testing.T, games []gameFolder) {
	t.Helper()
	old := vaultPrefs
	t.Setenv("APPDATA", t.TempDir())
	ns.Lock()
	folders, filter := ns.Folders, ns.Filter
	ns.Folders = games
	ns.Unlock()
	vaultPrefs = vaultPreferences{SortOrder: "original"}
	libraryListsRevision++
	t.Cleanup(func() {
		vaultPrefs = old
		libraryListsRevision++
		libraryFrameCache.valid, librarySourcesCache.valid = false, false
		ns.Lock()
		ns.Folders, ns.Filter = folders, filter
		ns.Unlock()
	})
}

func cardNames(cards []cachedCardActions) (names []string) {
	for _, card := range cards {
		names = append(names, card.game.Name)
	}
	return names
}

func TestFavoritesCollectionsAndHiddenGames(t *testing.T) {
	games := []gameFolder{{Name: "The Sims 4", Source: "steam", SourceID: "1"}, {Name: "Los Sims 4", Source: "telegram", FileCount: 1}, {Name: "PEAK", Source: "steam", SourceID: "2"}, {Name: "Portal", Source: "epic", SourceID: "3"}}
	withLists(t, games)
	show := func(filter string) []string { return cardNames(prepareLibraryView(games, "", filter, true)) }
	if got := show("all"); len(got) != 3 || len(show(filterFavorites)) != 0 {
		t.Fatal(got)
	}
	toggleFavorite(gameGroupingKey(games[1])) // Another name of the same card.
	if got := show(filterFavorites); !reflect.DeepEqual(got, []string{"The Sims 4"}) {
		t.Fatal(got)
	}
	if len(prepareLibraryView(games, "", "telegram", true)) != 1 || !prepareLibraryView(games, "", "telegram", true)[0].game.Favorite {
		t.Fatal("also when only one platform is shown")
	}
	if !prepareLibraryView(games, "", "all", true)[0].game.Favorite {
		t.Fatal("the card must show its star")
	}
	toggleFavorite(gameGroupingKey(games[0]))
	if len(show(filterFavorites)) != 0 || len(vaultPrefs.Favorites) != 0 {
		t.Fatal("removing works from any of its names")
	}
	toggleHidden(gameGroupingKey(games[2]))
	if got := show("all"); len(got) != 2 || !reflect.DeepEqual(show(filterHidden), []string{"PEAK"}) || len(show("steam")) != 1 {
		t.Fatal(got)
	}
	visibleLibrarySources(games)
	if librarySourcesCache.counts["all"] != 2 || librarySourcesCache.counts[filterHidden] != 1 {
		t.Fatal(librarySourcesCache.counts)
	}
	if err := createCollection("Con amigos", gameGroupingKey(games[3])); err != nil {
		t.Fatal(err)
	}
	if got := show(collectionPrefix + "Con amigos"); !reflect.DeepEqual(got, []string{"Portal"}) {
		t.Fatal(got)
	}
	if createCollection("con AMIGOS", "") == nil || createCollection("", "") == nil {
		t.Fatal("empty and repeated names are rejected")
	}
	if err := renameCollection("Con amigos", "Online"); err != nil || len(show(collectionPrefix+"Online")) != 1 {
		t.Fatal(err)
	}
	saved := loadVaultPreferences(vaultPreferencesPath())
	if len(saved.Collections) != 1 || saved.Collections[0].Name != "Online" || len(saved.Hidden) != 1 {
		t.Fatalf("not saved in %s: %+v", filepath.Base(vaultPreferencesPath()), saved)
	}
}

func TestGridNavigation(t *testing.T) {
	// Eight games in rows of three.
	for _, c := range [][4]int{{0, 1, 0, 1}, {0, -1, 0, 0}, {1, 0, 1, 4}, {5, 0, 1, 7}, {7, 0, 1, 7}, {4, 0, -1, 1}, {1, 0, -1, -1}, {7, 1, 0, 7}} {
		if got := gridStep(c[0], 8, 3, c[1], c[2]); got != c[3] {
			t.Errorf("%v: %d", c, got)
		}
	}
}

func TestFavoritesEntryNeedsAFavorite(t *testing.T) {
	games := []gameFolder{{Name: "PEAK", Source: "steam", SourceID: "2"}, {Name: "Portal", Source: "steam", SourceID: "3"}}
	withLists(t, games)
	key := gameGroupingKey(games[0])
	for _, want := range []bool{false, true, false} {
		visibleLibrarySources(games)
		if got := slices.Contains(libraryTabs(), filterFavorites); got != want {
			t.Fatalf("got %v want %v", got, want)
		}
		if want {
			ns.Lock()
			ns.Filter = filterFavorites
			ns.Unlock()
		}
		toggleFavorite(key)
	}
	toggleFavorite(key) // Ends without favourites again.
	ns.RLock()
	defer ns.RUnlock()
	if ns.Filter != "all" {
		t.Fatal("the page of an entry that is gone must close:", ns.Filter)
	}
}

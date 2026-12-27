//go:build windows

package main

import (
	"strconv"
	"time"
)

// detailRecs are the other games under a game page. They are chosen once per
// visit, so nothing changes place while the page moves.
var detailRecs struct {
	key    string
	source *cachedCardActions // Library from which they were chosen.
	filter string
	seed   string
	cards  []cachedCardActions
}

const detailRecsMax = 24

func resetDetailRecommendations(filter string) {
	detailRecs.key, detailRecs.source, detailRecs.cards = "", nil, nil
	detailRecs.filter, detailRecs.seed = filter, strconv.FormatInt(time.Now().UnixNano(), 36)
}

func cardHasSource(card cachedCardActions, source string) bool {
	for _, variant := range card.game.Variants {
		if variant.Source == source {
			return true
		}
	}
	return false
}

// recommendGames puts first what is not on this PC yet: from the platform being
// browsed and then, to fill the space, from the rest. Installed games come last.
func recommendGames(view []cachedCardActions, self gameFolder, filter, seed string, moving map[string]bool, limit int) []cachedCardActions {
	var own, others []cachedCardActions
	for _, card := range view {
		if sameGameTitle(card.game.Name, self.Name) || gameGroupingKey(card.game.gameFolder) == gameGroupingKey(self) {
			continue
		}
		if cardHasSource(card, filter) {
			own = append(own, card)
		} else {
			others = append(others, card)
		}
	}
	chosen, seen := []cachedCardActions{}, map[string]bool{}
	add := func(cards []cachedCardActions) {
		for _, card := range cards {
			if key := catalogKey(card.game.gameFolder); len(chosen) < limit && !seen[key] {
				seen[key] = true
				chosen = append(chosen, card)
			}
		}
	}
	everything := func(cachedCardActions) bool { return true }
	add(discoverGames(own, moving, seed, nil, limit))
	add(discoverGames(others, moving, seed, nil, limit))
	add(shuffledGames(own, seed, nil, limit, everything))
	add(shuffledGames(others, seed, nil, limit, everything))
	return chosen
}

// detailRecommendations returns the games of this visit with their present
// state: one that has just been installed offers to play it.
func detailRecommendations(self gameFolder, count int) []cachedCardActions {
	ns.RLock()
	folders := visibleLibrarySources(ns.Folders)
	scroll := ns.ScrollY
	ns.RUnlock()
	view := prepareLibraryView(folders, "", "all", true)
	if len(view) == 0 {
		return nil
	}
	c, key := &detailRecs, catalogKey(self)
	if c.key != key || c.source != &view[0] && scroll == 0 && len(c.cards) < count {
		c.key, c.source = key, &view[0]
		c.cards = recommendGames(view, self, c.filter, c.seed, titlesOnTheirWay(), detailRecsMax)
	} else if c.source != &view[0] {
		current := make(map[string]cachedCardActions, len(view))
		for _, card := range view {
			current[catalogKey(card.game.gameFolder)] = card
		}
		for i, card := range c.cards {
			if fresh, ok := current[catalogKey(card.game.gameFolder)]; ok {
				c.cards[i] = fresh
			}
		}
		c.source = &view[0]
	}
	return c.cards[:min(count, len(c.cards))]
}

func recommendationsTitle(cards []cachedCardActions, filter string) string {
	for _, card := range cards {
		if !cardHasSource(card, filter) {
			return "Otros juegos"
		}
	}
	return "Otros juegos de " + providerLabel(filter)
}

//go:build windows

package main

import (
	"reflect"
	"sort"
)

type cachedCardActions struct {
	game                            groupedFolder
	telegram                        gameFolder
	installs, installed, installing []gameFolder
}

var libraryFrameCache struct {
	folders              []gameFolder
	published            []gameFolder
	enabled              map[string]bool
	query, filter, order string
	revision, lists      uint64
	cards                []cachedCardActions
	valid                bool
}

// Only rebuild the grouped library and per-card platform choices when an
// input changes, instead of doing quadratic title matching on every paint.
func preparedLibraryCards(folders []gameFolder, query, filter string) []cachedCardActions {
	return prepareLibraryView(folders, query, filter, false)
}

func prepareLibraryView(folders []gameFolder, query, filter string, published bool) []cachedCardActions {
	localGameState.Lock()
	revision := localGameState.revision
	localGameState.Unlock()
	c := &libraryFrameCache
	if c.valid && c.query == query && c.filter == filter && c.order == vaultPrefs.SortOrder && c.revision == revision && c.lists == libraryListsRevision && reflect.DeepEqual(c.enabled, vaultPrefs.Enabled) {
		if published && len(c.published) == len(folders) && (len(folders) == 0 || &c.published[0] == &folders[0]) && c.folders == nil {
			return c.cards
		}
		if !published && c.published == nil && reflect.DeepEqual(c.folders, folders) {
			return c.cards
		}
	}
	if published {
		c.published, c.folders = folders, nil
	} else {
		c.published = nil
		c.folders = append(c.folders[:0], folders...)
	}
	if vaultPrefs.Enabled == nil {
		c.enabled = nil
	} else {
		c.enabled = make(map[string]bool, len(vaultPrefs.Enabled))
		for k, v := range vaultPrefs.Enabled {
			c.enabled[k] = v
		}
	}
	c.query, c.filter, c.order, c.revision, c.lists = query, filter, vaultPrefs.SortOrder, revision, libraryListsRevision
	// Keep candidate lists in original library order: platform choice ordering
	// and first-provider deduplication are observable behaviour.
	exact := make(map[string][]int, len(folders))
	articles := make(map[string][]int, len(folders))
	for i, folder := range folders {
		if folder.Source == "telegram" {
			continue
		}
		if key := normalizedGameTitle(folder.Name); key != "" {
			exact[key] = append(exact[key], i)
		}
		if key := articleTitleKey(folder.Name); key != "" {
			articles[key] = append(articles[key], i)
		}
	}
	candidatesFor := func(name string) []gameFolder {
		key := normalizedGameTitle(name)
		if key == "" {
			return nil
		}
		indexes := append([]int(nil), exact[key]...)
		if article := articleTitleKey(name); article != "" {
			indexes = append(indexes, articles[article]...)
		}
		sort.Ints(indexes)
		result := make([]gameFolder, 0, len(indexes))
		last := -1
		for _, i := range indexes {
			if i != last {
				result = append(result, folders[i])
				last = i
			}
		}
		return result
	}
	source := filter
	if specialFilter(filter) {
		source = "all"
	}
	view := groupedFolders(folders, query, source)
	c.cards = make([]cachedCardActions, 0, len(view))
	for _, g := range view {
		if !shownInFilter(g, filter) {
			continue
		}
		g.Favorite = inList(vaultPrefs.Favorites, groupKeys(g))
		var entry cachedCardActions
		for _, variant := range g.Variants {
			if variant.Source == "telegram" {
				entry.telegram = variant
				break
			}
		}
		tg := entry.telegram
		g.LocalPlay = localFiles(tg).play
		candidates := candidatesFor(tg.Name)
		entry.installs = installPlatformChoices(candidates, tg.Name)
		if tg.Source == "telegram" {
			for _, candidate := range candidates {
				if candidate.Source != "telegram" && candidate.Installing && sameGameTitle(candidate.Name, tg.Name) {
					entry.installing = append(entry.installing, candidate)
				}
				if candidate.Source != "telegram" && candidate.Installed != nil && *candidate.Installed && sameGameTitle(candidate.Name, tg.Name) {
					entry.installed = append(entry.installed, candidate)
				}
			}
			local := localFiles(tg)
			count := len(entry.installs)
			if count > 0 {
				count = 1
			}
			if tg.FileCount > 0 && local.play == "" {
				count++
			}
			if local.play != "" {
				count++
				if local.folder != "" {
					count++
				}
			}
			for _, p := range entry.installed {
				count++
				if p.Source != "microsoft" && p.Source != "minecraft" {
					count++
				}
			}
			count += len(entry.installing)
			g.MultiActions = count > 3
			if count > 0 {
				g.ActionRows = 1 // The rest of the options are in the card menu.
			}
		}
		g.HasInstall = tg.Source == "telegram" && (len(entry.installs) > 0 || len(entry.installed) > 0 || g.LocalPlay != "")
		entry.game = g
		c.cards = append(c.cards, entry)
	}
	c.valid = true
	return c.cards
}

//go:build windows

package main

import "reflect"

// ns.Folders is published as an immutable slice. Keep a reference to the
// previous backing array so its address cannot be reused while cached.
var librarySourcesCache struct {
	source, filtered []gameFolder
	enabled          map[string]bool
	valid            bool
	lists            uint64
	counts           map[string]int
}

func visibleLibrarySources(source []gameFolder) []gameFolder {
	c := &librarySourcesCache
	same := len(c.source) == len(source) && (len(source) == 0 || &c.source[0] == &source[0])
	if c.valid && same && c.lists == libraryListsRevision && reflect.DeepEqual(c.enabled, vaultPrefs.Enabled) {
		return c.filtered
	}
	c.source = source
	c.counts = make(map[string]int)
	c.filtered = make([]gameFolder, 0, len(source))
	for _, g := range source {
		if vaultSourceEnabled(g.Source) && !hiddenTab(g.Source) && !removedRemotely(g) {
			c.filtered = append(c.filtered, g)
		}
	}
	c.filtered = append(c.filtered, ownGameFolders()...)
	if vaultPrefs.Enabled == nil {
		c.enabled = nil
	} else {
		c.enabled = make(map[string]bool, len(vaultPrefs.Enabled))
		for k, v := range vaultPrefs.Enabled {
			c.enabled[k] = v
		}
	}
	count := func(groups []groupedFolder, filter string) {
		c.counts[filter] = 0
		for _, group := range groups {
			c.counts[filter] += b2i(shownInFilter(group, filter))
		}
	}
	all := groupedFolders(c.filtered, "", "all")
	for _, filter := range []string{"all", filterFavorites, filterHidden} {
		count(all, filter)
	}
	for _, collection := range vaultPrefs.Collections {
		count(all, collectionPrefix+collection.Name)
	}
	for _, provider := range []string{"telegram", "steam", "epic", "ubisoft", "ea", "microsoft", "minecraft", localSource} {
		count(groupedFolders(c.filtered, "", provider), provider)
	}
	c.valid, c.lists = true, libraryListsRevision
	return c.filtered
}

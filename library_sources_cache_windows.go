//go:build windows

package main

import "reflect"

// ns.Folders is published as an immutable slice. Keep a reference to the
// previous backing array so its address cannot be reused while cached.
var librarySourcesCache struct {
	source, filtered []gameFolder
	enabled          map[string]bool
	valid            bool
	counts           map[string]int
}

func visibleLibrarySources(source []gameFolder) []gameFolder {
	c := &librarySourcesCache
	same := len(c.source) == len(source) && (len(source) == 0 || &c.source[0] == &source[0])
	if c.valid && same && reflect.DeepEqual(c.enabled, vaultPrefs.Enabled) {
		return c.filtered
	}
	c.source = source
	c.counts = make(map[string]int)
	c.filtered = make([]gameFolder, 0, len(source))
	for _, g := range source {
		if vaultSourceEnabled(g.Source) {
			c.filtered = append(c.filtered, g)
		}
	}
	if vaultPrefs.Enabled == nil {
		c.enabled = nil
	} else {
		c.enabled = make(map[string]bool, len(vaultPrefs.Enabled))
		for k, v := range vaultPrefs.Enabled {
			c.enabled[k] = v
		}
	}
	c.counts["all"] = len(groupedFolders(c.filtered, "", "all"))
	for _, provider := range []string{"telegram", "steam", "epic", "ubisoft", "ea", "microsoft", "minecraft"} {
		c.counts[provider] = len(groupedFolders(c.filtered, "", provider))
	}
	c.valid = true
	return c.filtered
}

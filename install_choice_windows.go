//go:build windows

package main

import (
	"strings"
	"unsafe"
)

func installPlatformChoices(games []gameFolder, title string) []gameFolder {
	key := normalizedGameTitle(title)
	if key == "" {
		return nil
	}
	var result []gameFolder
	seen := map[string]bool{}
	for _, game := range games {
		if game.Installing {
			continue
		}
		if !vaultSourceEnabled(game.Source) {
			continue
		}
		if (normalizedGameTitle(game.Name) != key && !sameGameTitle(game.Name, title)) || seen[game.Source] {
			continue
		}
		switch game.Source {
		case "steam", "epic", "ubisoft", "ea":
			if game.Installed == nil || *game.Installed {
				continue
			}
		default:
			continue
		}
		seen[game.Source] = true
		result = append(result, game)
	}
	return result
}

// Returns true when a choice menu was shown, including when it was cancelled.
func chooseInstallPlatform(title string, bounds rect) bool {
	ns.RLock()
	choices := installPlatformChoices(ns.Folders, title)
	ns.RUnlock()
	if len(choices) < 2 {
		return false
	}
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		setActionResult(nil, "No se pudo abrir la selección de plataforma.")
		return true
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	for i, game := range choices {
		label := providerLabel(game.Source)
		user32.NewProc("AppendMenuW").Call(menu, 0, uintptr(i+1), uintptr(unsafe.Pointer(utf16(strings.ReplaceAll(label, "&", "&&")))))
	}
	anchor := point{X: bounds.Left, Y: bounds.Bottom}
	user32.NewProc("ClientToScreen").Call(mainHWND, uintptr(unsafe.Pointer(&anchor)))
	selected, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100, intptr32(anchor.X), intptr32(anchor.Y), 0, mainHWND, 0)
	if selected > 0 && selected <= uintptr(len(choices)) {
		game := choices[selected-1]
		go providerActionPost(game.Source, game.SourceID, game.LauncherID, game.Name, "install")
	}
	return true
}

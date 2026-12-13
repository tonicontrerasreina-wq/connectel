//go:build windows

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// Only known, documented arguments are offered. Other games expose actual
// executables found on disk, never guessed renderer switches.
type localLaunchChoice struct {
	Label string   `json:"label"`
	Path  string   `json:"path"`
	Args  []string `json:"args,omitempty"`
}

func localLaunchChoices(g gameFolder, files localGameFiles) []localLaunchChoice {
	key := files.folder + "\x00" + files.play + "\x00" + g.Name
	launchChoiceCache.Lock()
	entry, ok := launchChoiceCache.items[key]
	if ok && time.Since(entry.at) < 15*time.Second {
		launchChoiceCache.Unlock()
		return entry.choices
	}
	launchChoiceCache.Unlock()
	choices := detectLocalLaunchChoices(g, files)
	launchChoiceCache.Lock()
	if len(launchChoiceCache.items) >= 256 {
		launchChoiceCache.items = make(map[string]cachedLaunchChoices)
	}
	launchChoiceCache.items[key] = cachedLaunchChoices{choices, time.Now()}
	launchChoiceCache.Unlock()
	return choices
}

type cachedLaunchChoices struct {
	choices []localLaunchChoice
	at      time.Time
}

var launchChoiceCache = struct {
	sync.Mutex
	items map[string]cachedLaunchChoices
}{items: make(map[string]cachedLaunchChoices)}

func detectLocalLaunchChoices(g gameFolder, files localGameFiles) []localLaunchChoice {
	if files.play == "" || !playableSelection(files.play) {
		return nil
	}
	root := files.folder
	if root == "" {
		root = filepath.Dir(files.play)
	}
	var candidates []string
	if insideFolder(root, files.play) {
		candidates = append(candidates, files.play)
	}
	visited := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && skipLocalGameDirectory(d.Name()) {
				return fs.SkipDir
			}
			visited++
			if visited > 1500 {
				return fs.SkipAll
			}
			return nil
		}
		if len(candidates) >= 48 || !strings.EqualFold(filepath.Ext(path), ".exe") || d.Type()&os.ModeSymlink != 0 || !playableSelection(path) {
			return nil
		}
		if strings.EqualFold(path, files.play) {
			return nil
		}
		name := normalizedGameTitle(strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())))
		wanted := normalizedGameTitle(g.Name)
		rel, _ := filepath.Rel(root, path)
		rootLauncher := !strings.Contains(rel, string(os.PathSeparator)) && strings.HasSuffix(name, "launcher")
		if name == "launcher" || name == "gamelauncher" || rootLauncher ||
			(strings.Contains(name, "vulkan") || strings.Contains(name, "directx") || strings.Contains(name, "dx11") || strings.Contains(name, "dx12")) && strings.Contains(name, wanted) ||
			len(wanted) >= 5 && strings.Contains(name, wanted) {
			candidates = append(candidates, path)
		}
		return nil
	})
	// BeamNG's own documentation lists these direct executable switches. The
	// direct binary bypasses its launcher after the user picks a renderer.
	for _, path := range candidates {
		if strings.EqualFold(filepath.Base(path), "BeamNG.drive.x64.exe") &&
			strings.EqualFold(filepath.Base(filepath.Dir(path)), "Bin64") {
			return []localLaunchChoice{
				{Label: "DirectX 12", Path: path, Args: []string{"-gfx", "d3d12"}},
				{Label: "Vulkan", Path: path, Args: []string{"-gfx", "vk"}},
				{Label: "DirectX 11", Path: path, Args: []string{"-gfx", "dx11"}},
			}
		}
	}
	if len(candidates) < 2 {
		return []localLaunchChoice{{Label: "Jugar", Path: files.play}}
	}
	// Show only real, eligible binaries. Names include the relative path so
	// similarly named builds in different folders remain distinguishable.
	sort.Slice(candidates[1:], func(i, j int) bool { return strings.ToLower(candidates[i+1]) < strings.ToLower(candidates[j+1]) })
	choices := make([]localLaunchChoice, 0, len(candidates))
	for _, path := range candidates {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			continue
		}
		choices = append(choices, localLaunchChoice{Label: rel, Path: path})
		if len(choices) == 8 {
			break
		}
	}
	return choices
}

func matchingLocalLaunchChoice(saved localLaunchChoice, choices []localLaunchChoice) (localLaunchChoice, bool) {
	for _, choice := range choices {
		if strings.EqualFold(saved.Path, choice.Path) && saved.Label == choice.Label && strings.Join(saved.Args, "\x00") == strings.Join(choice.Args, "\x00") {
			return choice, true
		}
	}
	return localLaunchChoice{}, false
}

// Returns false when a menu was cancelled or the game could not start.
func playLocalGame(g gameFolder, bounds rect, forceChoice bool) bool {
	files := localFiles(g)
	if files.folder == "" && files.play != "" {
		files.folder = filepath.Dir(files.play)
	}
	choices := localLaunchChoices(g, files)
	if len(choices) == 0 {
		started := launchLocalGame(files.play)
		return started
	}
	if !forceChoice {
		if selected, ok := matchingLocalLaunchChoice(vaultPrefs.GameLaunchModes[catalogKey(g)], choices); ok {
			started := launchLocalGameWithArgs(selected.Path, selected.Args)
			return started
		}
		if len(choices) == 1 {
			started := launchLocalGame(choices[0].Path)
			return started
		}
	}
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		setActionResult(errors.New("No se pudo abrir la selección de inicio."), "")
		return false
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	for i, choice := range choices {
		label := strings.ReplaceAll(choice.Label, "&", "&&")
		user32.NewProc("AppendMenuW").Call(menu, 0, uintptr(i+1), uintptr(unsafe.Pointer(utf16(label))))
	}
	anchor := point{X: bounds.Left, Y: bounds.Bottom}
	user32.NewProc("ClientToScreen").Call(mainHWND, uintptr(unsafe.Pointer(&anchor)))
	selected, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100, intptr32(anchor.X), intptr32(anchor.Y), 0, mainHWND, 0)
	if selected == 0 || selected > uintptr(len(choices)) {
		return false
	}
	choice := choices[selected-1]
	if !launchLocalGameWithArgs(choice.Path, choice.Args) {
		return false
	}
	next := vaultPrefs
	next.GameLaunchModes = make(map[string]localLaunchChoice, len(vaultPrefs.GameLaunchModes)+1)
	for key, value := range vaultPrefs.GameLaunchModes {
		next.GameLaunchModes[key] = value
	}
	next.GameLaunchModes[catalogKey(g)] = choice
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "No se pudo guardar el modo de inicio; el juego se ha abierto.")
	} else {
		vaultPrefs = next
	}
	return true
}

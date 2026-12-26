//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unsafe"
)

// Games the user adds by hand, by dropping a folder, a program or a shortcut
// on the window. They live in the preferences as a library source of their own.

const localSource = "local"

type ownGame struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

const wmDropFiles = 0x0233

func acceptDrops(hwnd uintptr) {
	syscall.NewLazyDLL("shell32.dll").NewProc("DragAcceptFiles").Call(hwnd, 1)
}

func ownGameFolders() []gameFolder {
	installed := true
	games := make([]gameFolder, 0, len(vaultPrefs.OwnGames))
	for _, own := range vaultPrefs.OwnGames {
		games = append(games, gameFolder{Name: own.Name, Source: localSource, SourceID: own.Path, InstallPath: filepath.Dir(own.Path), Installed: &installed})
	}
	return games
}

// canUninstall tells whether Connectel offers to remove a game of a source.
func canUninstall(source string) bool {
	return source != "microsoft" && source != "minecraft" && source != localSource
}

func droppedPaths(drop uintptr) []string {
	shell := syscall.NewLazyDLL("shell32.dll")
	query := shell.NewProc("DragQueryFileW")
	defer shell.NewProc("DragFinish").Call(drop)
	count, _, _ := query.Call(drop, 0xFFFFFFFF, 0, 0)
	var paths []string
	for i := uintptr(0); i < count && i < 20; i++ {
		size, _, _ := query.Call(drop, i, 0, 0)
		buf := make([]uint16, size+1)
		query.Call(drop, i, uintptr(unsafe.Pointer(&buf[0])), size+1)
		paths = append(paths, syscall.UTF16ToString(buf))
	}
	return paths
}

// shortcutTarget reads the local path stored in a .lnk file ([MS-SHLLINK]).
func shortcutTarget(data []byte) string {
	if len(data) < 0x4c || binary.LittleEndian.Uint32(data) != 0x4c {
		return ""
	}
	flags := binary.LittleEndian.Uint32(data[0x14:])
	at := 0x4c
	if flags&1 != 0 { // An item list comes first.
		if len(data) < at+2 {
			return ""
		}
		at += 2 + int(binary.LittleEndian.Uint16(data[at:]))
	}
	if flags&2 == 0 || len(data) < at+0x1c {
		return ""
	}
	size := int(binary.LittleEndian.Uint32(data[at:]))
	if size < 0x1c || size > len(data)-at {
		return ""
	}
	info := data[at : at+size]
	if binary.LittleEndian.Uint32(info[8:])&1 == 0 {
		return "" // On the network.
	}
	if header := binary.LittleEndian.Uint32(info[4:]); header >= 0x24 && size >= 0x24 {
		if start := int(binary.LittleEndian.Uint32(info[0x1c:])); start > 0 && start < size {
			var wide []uint16
			for i := start; i+1 < size; i += 2 {
				c := binary.LittleEndian.Uint16(info[i:])
				if c == 0 {
					return syscall.UTF16ToString(wide)
				}
				wide = append(wide, c)
			}
		}
	}
	start := int(binary.LittleEndian.Uint32(info[0x10:]))
	if start <= 0 || start >= size {
		return ""
	}
	text := info[start:]
	if end := slices.Index(text, 0); end >= 0 {
		text = text[:end]
	}
	return ansiText(text)
}

func ansiText(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	wide := make([]uint16, len(data))
	n, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("MultiByteToWideChar").Call(0, 0, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&wide[0])), uintptr(len(wide)))
	return syscall.UTF16ToString(wide[:n])
}

// Folders that say nothing about the game inside them.
var genericFolders = []string{"bin", "bin64", "win64", "win32", "x64", "x86", "binaries", "windows", "windowsnoeditor", "build", "game", "release", "desktop", "escritorio", "downloads", "descargas", "documents", "documentos", "games", "juegos", "programfiles", "programfilesx86"}

// gameNameFor suggests a title for a program, usually the one of its folder.
func gameNameFor(exe string) string {
	stem := strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe))
	for dir := filepath.Dir(exe); ; dir = filepath.Dir(dir) {
		name := filepath.Base(dir)
		if name == "." || len(name) <= 1 || strings.HasSuffix(name, ":") || dir == filepath.Dir(dir) {
			break
		}
		key := normalizedGameTitle(name)
		if slices.Contains(genericFolders, key) {
			if key == "desktop" || key == "escritorio" || key == "downloads" || key == "descargas" || key == "games" || key == "juegos" {
				break
			}
			continue
		}
		return localFolderTitle(name)
	}
	return strings.TrimSpace(strings.NewReplacer("_", " ", "-Win64-Shipping", "").Replace(stem))
}

// droppedGame finds the program and the title of something that was dropped.
func droppedGame(path string) (ownGame, error) {
	if strings.EqualFold(filepath.Ext(path), ".lnk") {
		data, err := os.ReadFile(path)
		if err != nil {
			return ownGame{}, err
		}
		target := shortcutTarget(data)
		if target == "" {
			return ownGame{}, errors.New("Este acceso directo no lleva a un programa de tu PC.")
		}
		game, err := droppedGame(target)
		if err == nil && !strings.EqualFold(filepath.Ext(target), ".lnk") {
			// The name of a shortcut is the title of the game.
			name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			for _, suffix := range []string{" - Acceso directo", " - Shortcut"} {
				name = strings.TrimSuffix(name, suffix)
			}
			game.Name = strings.TrimSpace(name)
		}
		return game, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return ownGame{}, errors.New("No se encuentra " + filepath.Base(path) + ".")
	}
	if info.IsDir() {
		name := localFolderTitle(filepath.Base(path))
		found := scanLocalGame(path, name)
		if found.play == "" {
			return ownGame{Name: name}, errors.New("No está claro qué programa abre " + name + ". Arrastra directamente su archivo .exe.")
		}
		return ownGame{name, found.play}, nil
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".exe":
		if !playableSelection(path) {
			return ownGame{}, errors.New(filepath.Base(path) + " es un instalador o una herramienta. Arrastra el juego ya instalado.")
		}
		return ownGame{gameNameFor(path), path}, nil
	case ".zip", ".rar", ".7z":
		return ownGame{}, errors.New("Descomprime primero " + filepath.Base(path) + " y arrastra la carpeta del juego.")
	}
	return ownGame{}, errors.New("Arrastra la carpeta de un juego, su archivo .exe o un acceso directo.")
}

// handleDrop runs on the interface thread; looking into folders does not.
func handleDrop(drop uintptr) {
	paths := droppedPaths(drop)
	var open gameFolder
	if detailGame != nil && detailGame.Source == "telegram" {
		open = *detailGame
	}
	if len(paths) == 0 || namePrompt.accept != nil {
		return
	}
	setActionResult(nil, "Buscando el juego…")
	go func() {
		var games []ownGame
		var failed error
		for _, path := range paths {
			if game, err := droppedGame(path); err != nil {
				failed = err
			} else {
				games = append(games, game)
			}
		}
		if len(games) == 0 {
			setActionResult(failed, "")
			return
		}
		droppedGames <- droppedBatch{games, open}
		pPostMessageW.Call(mainHWND, wmAppDrop, 0, 0)
	}()
}

const wmAppDrop = 0x8006

type droppedBatch struct {
	games []ownGame
	open  gameFolder // Page that was open: the program belongs to it.
}

var droppedGames = make(chan droppedBatch, 4)

func finishDrop() {
	select {
	case batch := <-droppedGames:
		if batch.open.Name != "" && len(batch.games) == 1 {
			saveGameExecutable(batch.open, batch.games[0].Path)
			return
		}
		if len(batch.games) == 1 && telegramGameNamed(batch.games[0].Name).Name == "" {
			askOwnGameName(batch.games[0])
			return
		}
		for _, game := range batch.games {
			addOwnGame(game)
		}
	default:
	}
}

func telegramGameNamed(name string) gameFolder {
	ns.RLock()
	defer ns.RUnlock()
	for _, g := range ns.Folders {
		if g.Source == "telegram" && sameStoreGameTitle(g.Name, name) {
			return g
		}
	}
	return gameFolder{}
}

func askOwnGameName(game ownGame) {
	askName("Nombre del juego", game.Name, func(name string) error {
		if normalizedGameTitle(name) == "" {
			return errors.New("Escribe el nombre del juego.")
		}
		addOwnGame(ownGame{name, game.Path})
		return nil
	})
}

func addOwnGame(game ownGame) {
	if known := telegramGameNamed(game.Name); known.Name != "" {
		saveGameExecutable(known, game.Path)
		return
	}
	next := vaultPrefs
	next.OwnGames = slices.DeleteFunc(slices.Clone(vaultPrefs.OwnGames), func(old ownGame) bool { return strings.EqualFold(old.Path, game.Path) })
	next.OwnGames = append(next.OwnGames, game)
	saveLibraryLists(next, game.Name+" añadido a tu biblioteca")
}

func forgetOwnGame(g gameFolder) {
	if !askYesNo(mainHWND, "¿Quieres quitar "+g.Name+" de Connectel?\n\nEl juego no se borra de tu PC.") {
		return
	}
	next := vaultPrefs
	next.OwnGames = slices.DeleteFunc(slices.Clone(vaultPrefs.OwnGames), func(old ownGame) bool { return old.Path == g.SourceID })
	if saveLibraryLists(next, g.Name+" ya no está en Connectel") && detailGame != nil && detailGame.Source == localSource {
		closeGameDetails()
	}
}

func playOwnGame(g gameFolder) {
	if launchLocalGame(g.SourceID) {
		recordGamePlayed(g.Name)
		closeAfterGameLaunch()
	}
}

func chooseOwnGame() {
	if path := pickExecutable("Elige el ejecutable del juego", ""); path != "" {
		game, err := droppedGame(path)
		if err != nil {
			setActionResult(err, "")
			return
		}
		askOwnGameName(game)
	}
}

// ---- Cover chosen from the captures ----------------------------------------

func chosenCover(g gameFolder) string {
	if len(vaultPrefs.Covers) == 0 {
		return ""
	}
	return vaultPrefs.Covers[gameGroupingKey(g)]
}

// toggleCover uses a capture as the cover of the game, or goes back to the
// original one when it was already chosen.
func toggleCover(g gameFolder, picture string) {
	keys := keysOfGame(gameGroupingKey(g))
	next := vaultPrefs
	next.Covers = map[string]string{}
	for key, value := range vaultPrefs.Covers {
		next.Covers[key] = value
	}
	message := "Portada restaurada"
	if chosenCover(g) == picture {
		for _, key := range keys {
			delete(next.Covers, key)
		}
	} else {
		message = "Esta imagen es ahora la portada del juego"
		for _, key := range keys {
			next.Covers[key] = picture
		}
	}
	saveLibraryLists(next, message)
}

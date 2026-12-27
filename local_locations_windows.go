package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	syscall16 "unicode/utf16"
	"unsafe"
)

func gameLocations(p vaultPreferences) (download, portable, installed string) {
	home := os.Getenv("USERPROFILE")
	defaultGames := filepath.Join(home, "OneDrive", "Documentos", "Games")
	for _, candidate := range []string{
		defaultGames,
		filepath.Join(home, "OneDrive", "Documents", "Games"),
		filepath.Join(home, "Documents", "Games"),
		filepath.Join(home, "Documentos", "Games"),
	} {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			defaultGames = candidate
			break
		}
	}
	return nonEmpty(p.DownloadPath, defaultGames), nonEmpty(p.PortablePath, defaultGames), nonEmpty(p.InstalledPath, `C:\Games`)
}

func updateLocalLocations(p vaultPreferences) {
	_, portable, installed := gameLocations(p)
	roots := [2]string{portable, installed}
	localGameState.Lock()
	if localGameState.roots != roots {
		localGameState.roots = roots
		localGameState.files = make(map[string]localGameFiles)
		localGameState.chosen = make(map[string]string)
		localGameState.revision++
		localGameState.generation++
		localGameState.libraryScan = time.Time{}
	}
	localGameState.executables = p.GameExecutables
	localGameState.Unlock()
}

func playableSelection(path string) bool {
	name := normalizedGameTitle(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".exe") || auxiliaryExecutable(name) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// noExecutable is stored for a game whose executable was removed by hand, so
// that the search does not assign it again.
const noExecutable = "-"

func withChosenExecutable(found localGameFiles, path string) localGameFiles {
	if path == noExecutable {
		found.play = ""
		return found
	}
	if path != "" && playableSelection(path) {
		found.play = path
		if !insideFolder(found.folder, path) {
			found.folder = "" // A hand-picked executable never implies permission to delete its parent.
		}
	}
	return found
}

func insideFolder(folder, path string) bool {
	if folder == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(folder, path)
	return err == nil && rel != "." && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// changeGameExecutable offers a new one or none; without any it goes straight
// to choosing the file.
func changeGameExecutable(g gameFolder, anchor rect) {
	if localFiles(g).play == "" {
		selectGameExecutable(g)
		return
	}
	openMenu([]gameCardAction{
		{label: "Elegir uno nuevo…", key: "executable_choose", game: g},
		{label: "Quitar ejecutable", key: "executable_remove", game: g, danger: true},
	}, anchor)
}

// forgetRemovedExecutable lets a game that is downloaded again be detected.
func forgetRemovedExecutable(g gameFolder) {
	if vaultPrefs.GameExecutables[catalogKey(g)] == noExecutable {
		storeGameExecutable(g, "", "")
	}
}

func selectGameExecutable(g gameFolder) {
	path := pickExecutable("Elegir el ejecutable de "+g.Name, localFiles(g).folder)
	if path == "" {
		return
	}
	if !playableSelection(path) {
		setActionResult(errors.New("Elige el ejecutable del juego. Este archivo es un instalador, una herramienta o ya no está disponible."), "")
		return
	}
	saveGameExecutable(g, path)
}

func pickExecutable(title, folder string) string {
	return pickFile(title, folder, "Juegos (*.exe)\x00*.exe\x00")
}

// pickFile wants the filter as pairs of name and pattern, each ended in NUL.
func pickFile(title, folder, types string) string {
	file := make([]uint16, 32768)
	filter := append(utf16Units(types), 0)
	// OPENFILENAMEW from commdlg.h.
	dialog := struct {
		Size                           uint32
		Owner, Instance                uintptr
		Filter, Custom                 *uint16
		MaxCustom, FilterIndex         uint32
		File                           *uint16
		MaxFile                        uint32
		FileTitle                      *uint16
		MaxTitle                       uint32
		InitialDir, Title              *uint16
		Flags                          uint32
		Offset, Ext                    uint16
		DefaultExt                     *uint16
		Data, Hook, Template, Reserved uintptr
		Reserved2, FlagsEx             uint32
	}{Owner: mainHWND, Filter: &filter[0], File: &file[0], MaxFile: uint32(len(file)),
		Title: utf16(title), Flags: 0x1000 | 0x800 | 0x8 | 0x80000}
	if folder != "" {
		dialog.InitialDir = utf16(folder)
	}
	dialog.Size = uint32(unsafe.Sizeof(dialog))
	dll := syscall.NewLazyDLL("comdlg32.dll")
	ok, _, _ := dll.NewProc("GetOpenFileNameW").Call(uintptr(unsafe.Pointer(&dialog)))
	if ok == 0 {
		if code, _, _ := dll.NewProc("CommDlgExtendedError").Call(); code != 0 {
			setActionResult(fmt.Errorf("No se pudo abrir el selector de archivos (código %d).", code), "")
		}
		return ""
	}
	return syscall.UTF16ToString(file)
}

func saveGameExecutable(g gameFolder, path string) {
	storeGameExecutable(g, path, "Ejecutable guardado para este juego.")
}

// storeGameExecutable keeps the choice for a game; an empty path forgets it.
func storeGameExecutable(g gameFolder, path, message string) {
	key := catalogKey(g)
	next := vaultPrefs
	next.GameExecutables = make(map[string]string, len(vaultPrefs.GameExecutables)+1)
	for k, v := range vaultPrefs.GameExecutables {
		next.GameExecutables[k] = v
	}
	if next.GameExecutables[key] = path; path == "" {
		delete(next.GameExecutables, key)
	}
	next.GameLaunchModes = make(map[string]localLaunchChoice, len(vaultPrefs.GameLaunchModes))
	for k, v := range vaultPrefs.GameLaunchModes {
		if k != key {
			next.GameLaunchModes[k] = v
		}
	}
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return
	}
	vaultPrefs = next
	localGameState.Lock()
	localGameState.executables = next.GameExecutables
	localGameState.generation++
	localGameState.files[key] = withChosenExecutable(localGameState.files[key], path)
	localGameState.revision++
	localGameState.Unlock()
	if message != "" {
		setActionResult(nil, message)
	}
}

func utf16Units(s string) []uint16 { return syscall16.Encode([]rune(s)) }

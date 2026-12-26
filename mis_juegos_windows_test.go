//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func writeProgram(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDroppedFoldersAndPrograms(t *testing.T) {
	root := t.TempDir()
	exe := writeProgram(t, filepath.Join(root, "Mi Juego", "bin", "x64", "MiJuego.exe"))
	for path, want := range map[string]string{filepath.Join(root, "Mi Juego"): "Mi Juego", exe: "Mi Juego", writeProgram(t, filepath.Join(root, "Downloads", "Cosa_rara.exe")): "Cosa rara"} {
		game, err := droppedGame(path)
		if err != nil || game.Name != want || !strings.HasSuffix(strings.ToLower(game.Path), ".exe") {
			t.Errorf("%s: %+v %v", path, game, err)
		}
	}
	for _, path := range []string{writeProgram(t, filepath.Join(root, "Otro", "setup.exe")), writeProgram(t, filepath.Join(root, "a.zip")), writeProgram(t, filepath.Join(root, "a.txt")), filepath.Join(root, "nada.exe"), filepath.Join(root, "Otro")} {
		if _, err := droppedGame(path); err == nil {
			t.Errorf("%s must be rejected", path)
		}
	}
}

func TestShortcutsLeadToTheGame(t *testing.T) {
	root := t.TempDir()
	exe := writeProgram(t, filepath.Join(root, "Niño veloz", "nv.exe"))
	link := filepath.Join(root, "Niño Veloz 2 - Acceso directo.lnk")
	script := `$s=(New-Object -ComObject WScript.Shell).CreateShortcut($env:LNK);$s.TargetPath=$env:EXE;$s.Save()`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-Command", script)
	cmd.Env = append(os.Environ(), "LNK="+link, "EXE="+exe)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("no shortcuts here: %v %s", err, out)
	}
	game, err := droppedGame(link)
	if err != nil || game.Name != "Niño Veloz 2" {
		t.Fatalf("%+v %v", game, err)
	}
	a, _ := os.Stat(game.Path)
	if b, _ := os.Stat(exe); a == nil || !os.SameFile(a, b) {
		t.Fatalf("got %s want %s", game.Path, exe)
	}
	data, _ := os.ReadFile(link)
	for n := range data {
		shortcutTarget(data[:n]) // Damaged files must not crash.
	}
}

func TestOwnGamesAndChosenCovers(t *testing.T) {
	games := []gameFolder{{Name: "PEAK", Source: "steam", SourceID: "2"}, {Name: "Portal", Source: "telegram", FileCount: 1}}
	withLists(t, games)
	addOwnGame(ownGame{"Mi Juego", `C:\Mis cosas\MiJuego.exe`})
	addOwnGame(ownGame{"Mi Juego", `c:\mis cosas\MiJuego.exe`}) // Dropped twice.
	shown := visibleLibrarySources(games)
	if len(shown) != 3 || librarySourcesCache.counts[localSource] != 1 || librarySourcesCache.counts["all"] != 3 {
		t.Fatalf("%d %v", len(shown), librarySourcesCache.counts)
	}
	cards := prepareLibraryView(shown, "", localSource, true)
	if len(cards) != 1 || !groupedGameInstalled(cards[0].game) {
		t.Fatalf("%+v", cards)
	}
	if visible, menu := providerCardActions(cards[0].game.gameFolder); actionLabels(visible) != "Jugar|" || actionLabels(menu) != "Quitar de Connectel|" {
		t.Fatal(actionLabels(visible), actionLabels(menu))
	}
	toggleCover(games[0], "https://example.com/a.jpg")
	if gameCover(games[0]) != "https://example.com/a.jpg" || cardGameCover(games[0], 240, 138) != "https://example.com/a.jpg" {
		t.Fatal(gameCover(games[0]))
	}
	toggleCover(games[0], "https://example.com/a.jpg")
	if chosenCover(games[0]) != "" {
		t.Fatal("choosing it again restores the original")
	}
}

// makeDrop builds what Windows sends when files are dropped on a window.
func makeDrop(paths ...string) uintptr {
	wide := []uint16{20, 0, 0, 0, 0, 0, 0, 0, 1, 0} // DROPFILES, with wide names.
	for _, path := range paths {
		name, _ := syscall.UTF16FromString(path)
		wide = append(wide, name...)
	}
	wide = append(wide, 0)
	kernel := syscall.NewLazyDLL("kernel32.dll")
	handle, _, _ := kernel.NewProc("GlobalAlloc").Call(0x42, uintptr(len(wide)*2))
	memory, _, _ := kernel.NewProc("GlobalLock").Call(handle)
	kernel.NewProc("RtlMoveMemory").Call(memory, uintptr(unsafe.Pointer(&wide[0])), uintptr(len(wide)*2))
	kernel.NewProc("GlobalUnlock").Call(handle)
	return handle
}

func TestDropListIsRead(t *testing.T) {
	want := []string{`C:\Juegos\Niño veloz`, `D:\b.exe`}
	if got := droppedPaths(makeDrop(want...)); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatal(got)
	}
}

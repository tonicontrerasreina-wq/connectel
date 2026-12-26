//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalGameDetection(t *testing.T) {
	for _, tc := range []struct {
		name        string
		paths       []string
		play, setup string
	}{
		{"Euro Truck Simulator 2", []string{"bin/win_x64/eurotrucks2.exe", "support/test.exe"}, "eurotrucks2.exe", ""},
		{"Grand Theft Auto V Legacy", []string{"setup.exe", "MD5/QuickSFV.EXE"}, "", "setup.exe"},
		{"Ambiguous", []string{"a.exe", "b.exe"}, "", ""},
		{"Shop Title", []string{"uninstall.exe", "bin/win_x64/ProjectOrion.exe", "bin/win_x86/ProjectOrion.exe", "settings.exe"}, "ProjectOrion.exe", ""},
		{"Another Game", []string{"setup.exe", "bin/Blackbird.exe", "Support/vcredist.exe"}, "Blackbird.exe", "setup.exe"},
		{"Mystery", []string{"Editor.exe", "RedFox.exe", "RedFox_Data/game.dat", "unins000.exe"}, "RedFox.exe", ""},
		{"Only Tools", []string{"unins000.exe", "Desinstalar.exe", "UnityCrashHandler64.exe", "UpdateHelper.exe"}, "", ""},
		{"Crash Bandicoot", []string{"CrashBandicoot.exe", "CrashReportClient.exe"}, "CrashBandicoot.exe", ""},
		{"Heavy Cargo", []string{"bin/HeavyCargos.exe", "bin/OtherGame.exe", "UnityCrashHandler64.exe"}, "HeavyCargos.exe", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, rel := range tc.paths {
				path := filepath.Join(root, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			assertLocalGame(t, root, tc.name, tc.play, tc.setup)
		})
	}
}

func assertLocalGame(t *testing.T, root, name, play, setup string) {
	t.Helper()
	found := scanLocalGame(root, name)
	if found.play != "" {
		found.play = filepath.Base(found.play)
	}
	if found.setup != "" {
		found.setup = filepath.Base(found.setup)
	}
	if found.play != play || found.setup != setup {
		t.Fatalf("unexpected detection for %s: %+v", name, found)
	}
	t.Logf("%s: play=%q installer=%q", name, found.play, found.setup)
}

func TestLiveLocalGameFolders(t *testing.T) {
	if os.Getenv("VAULT_LOCAL_GAME_LIVE") != "1" {
		t.Skip("local probe only")
	}
	downloads := filepath.Join(os.Getenv("USERPROFILE"), "Downloads")
	assertLocalGame(t, filepath.Join(downloads, "Euro Truck Simulator 2 - Kryoto"), "Euro Truck Simulator 2 - Kryoto", "eurotrucks2.exe", "")
	assertLocalGame(t, filepath.Join(downloads, "Grand Theft Auto V Legacy [FitGirl Repack]"), "Grand Theft Auto V Legacy [FitGirl Repack]", "", "setup.exe")
}

func TestConfiguredGameRoots(t *testing.T) {
	portable, installed := t.TempDir(), t.TempDir()
	title := "Squirrel with a Gun"
	for _, path := range []string{
		filepath.Join(portable, "Extraídos", "Colección", "2026", "Parte A", title, "setup.exe"),
		filepath.Join(installed, title, "SquirrelGun.exe"),
		filepath.Join(installed, title, "SquirrelGun", "Binaries", "Win64", "SquirrelGun-Win64-Shipping.exe"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	nested := filepath.Join(portable, "Extraídos", "Colección", "2026", "Parte B", "Heavy Cargo", "Windows", "Distribución", "Juego", "Runtime", "build", "client", "bin", "Win64", "HeavyCargo.exe")
	if err := os.MkdirAll(filepath.Dir(nested), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := detectLocalGame("Heavy Cargo", []string{portable, installed}); got.play != nested {
		t.Fatalf("expected nested executable, got %+v", got)
	}
	if got := detectLocalGame(title, []string{portable, installed}); got.play != filepath.Join(installed, title, "SquirrelGun.exe") {
		t.Fatalf("expected installed launcher over the installer and shipping binary: %+v", got)
	}
	if os.Getenv("VAULT_LOCAL_GAME_LIVE") == "1" {
		documents := filepath.Join(os.Getenv("USERPROFILE"), "OneDrive", "Documentos", "Games")
		got := detectLocalGame(title, []string{documents, `C:\Games`})
		t.Logf("Detected executable: %s", got.play)
		if got.play != `C:\Games\Squirrel with a Gun\SquirrelGun.exe` {
			t.Fatalf("unexpected live result: %+v", got)
		}
		assertLocalGame(t, filepath.Join(documents, "No, I'm not a Human - Kryoto"), "No, I'm not a Human", "NoImNotAHuman.exe", "")
		got = detectLocalGame("No, I'm not a Human", []string{documents})
		if filepath.Base(got.play) != "NoImNotAHuman.exe" {
			t.Fatalf("OneDrive detection failed: %+v", got)
		}
	}
}

func TestDefaultGameFolderAdaptsToDocumentsWithoutOneDrive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	want := filepath.Join(home, "Documents", "Games")
	if err := os.MkdirAll(want, 0700); err != nil {
		t.Fatal(err)
	}
	download, portable, _ := gameLocations(vaultPreferences{})
	if download != want || portable != want {
		t.Fatalf("default folder did not follow this PC's Documents: %q, %q", download, portable)
	}
}

func TestLauncherGameDetectedUnderEquivalentFolderName(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "BeamNG.drive")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(folder, "GameLauncher.exe")
	other := filepath.Join(folder, "client.exe")
	for _, path := range []string{launcher, other} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := detectLocalGame("BeamNG", []string{root}); got.play != launcher || got.folder != folder {
		t.Fatalf("equivalent folder and generic launcher not detected: %+v", got)
	}
	if got := detectLocalLibrary([]string{"BeamNG"}, []string{root})["BeamNG"]; got.play != launcher || got.folder != folder {
		t.Fatalf("bulk library scan lost launcher game: %+v", got)
	}
}

func TestIndependentLocationsAndManualExecutable(t *testing.T) {
	prefs := vaultPreferences{DownloadPath: t.TempDir(), PortablePath: t.TempDir(), InstalledPath: t.TempDir()}
	exe := filepath.Join(prefs.PortablePath, "Project.exe")
	if err := os.WriteFile(exe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	prefs.GameExecutables = map[string]string{"demo": exe}
	config := filepath.Join(t.TempDir(), "vault-preferences.json")
	if err := saveVaultPreferences(config, prefs); err != nil {
		t.Fatal(err)
	}
	saved := loadVaultPreferences(config)
	d, p, i := gameLocations(saved)
	if d != prefs.DownloadPath || p != prefs.PortablePath || i != prefs.InstalledPath {
		t.Fatal("locations did not survive restart")
	}
	found := withChosenExecutable(localGameFiles{}, saved.GameExecutables["demo"])
	if found.play != exe || found.folder != "" {
		t.Fatal(found)
	}
	for _, name := range []string{"uninstall.exe", "setup.exe", "unins000.exe"} {
		f := filepath.Join(p, name)
		if err := os.WriteFile(f, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if playableSelection(f) {
			t.Fatal("accepted as game", name)
		}
	}
}

func TestResolvedGamePathsAcceptCanonicalAncestorOnly(t *testing.T) {
	root := filepath.Join(`C:\`, "temporary", "games")
	canonical := filepath.Join(`D:\`, "canonical", "games")
	path := filepath.Join(root, "Example", "game.exe")
	if !pathResolvesUnderRoot(root, canonical, path, filepath.Join(canonical, "Example", "game.exe")) {
		t.Fatal("rejected a canonicalized ancestor")
	}
	if pathResolvesUnderRoot(root, canonical, path, filepath.Join(`D:\`, "other", "game.exe")) {
		t.Fatal("accepted a redirect outside the configured game tree")
	}
}

func TestExecutableCanBeChangedAndRemoved(t *testing.T) {
	g := gameFolder{Name: "Demo Game", Source: "telegram", FileCount: 1}
	withLists(t, []gameFolder{g})
	folder := t.TempDir()
	first, second := filepath.Join(folder, "Demo.exe"), filepath.Join(folder, "Other.exe")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	key := catalogKey(g)
	localGameState.Lock()
	files, executables := localGameState.files, localGameState.executables
	localGameState.files = map[string]localGameFiles{key: {play: first, folder: folder}}
	localGameState.Unlock()
	t.Cleanup(func() {
		localGameState.Lock()
		localGameState.files, localGameState.executables = files, executables
		localGameState.Unlock()
		closeCardMenu()
	})
	label := func() string {
		for _, action := range gameDetailActions(g, "", false, nil) {
			if action.key == "local_executable" {
				return action.label
			}
		}
		return ""
	}
	if !strings.HasPrefix(label(), "Cambiar") {
		t.Fatal(label())
	}
	changeGameExecutable(g, rect{100, 100, 200, 140})
	if !cardMenu.open || len(cardMenu.items) != 2 {
		t.Fatal("it must offer a new one or none")
	}
	runCardMenuItem(1)
	if localFiles(g).play != "" || !strings.HasPrefix(label(), "Elegir") {
		t.Fatal("still assigned")
	}
	if _, err := os.Stat(first); err != nil {
		t.Fatal("the file itself must stay")
	}
	saved := loadVaultPreferences(vaultPreferencesPath()).GameExecutables[key]
	if found := withChosenExecutable(localGameFiles{play: first, folder: folder}, saved); found.play != "" {
		t.Fatal("the next search must not assign it again")
	}
	saveGameExecutable(g, second)
	if localFiles(g).play != second {
		t.Fatal("a new one replaces it")
	}
	storeGameExecutable(g, noExecutable, "")
	forgetRemovedExecutable(g)
	if _, kept := vaultPrefs.GameExecutables[key]; kept {
		t.Fatal("downloading it again allows the search")
	}
}

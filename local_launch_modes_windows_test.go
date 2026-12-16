//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBeamNGLaunchModes(t *testing.T) {
	root := t.TempDir()
	launcher := filepath.Join(root, "BeamNG.drive.exe")
	direct := filepath.Join(root, "Bin64", "BeamNG.drive.x64.exe")
	if err := os.MkdirAll(filepath.Dir(direct), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{launcher, direct} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if found := scanLocalGame(root, "BeamNG"); found.play == "" {
		t.Fatal("BeamNG executables were considered ambiguous")
	}
	choices := detectLocalLaunchChoices(gameFolder{Name: "BeamNG"}, localGameFiles{play: launcher, folder: root})
	if len(choices) != 3 || choices[0].Label != "DirectX 12" || choices[1].Label != "Vulkan" || choices[2].Label != "DirectX 11" {
		t.Fatalf("unexpected modes: %+v", choices)
	}
	if choices[1].Path != direct || len(choices[1].Args) != 2 || choices[1].Args[1] != "vk" {
		t.Fatalf("Vulkan did not use the direct executable: %+v", choices[1])
	}
	if _, ok := matchingLocalLaunchChoice(choices[1], choices); !ok {
		t.Fatal("saved mode did not match")
	}
	if _, ok := matchingLocalLaunchChoice(localLaunchChoice{Label: "Vulkan", Path: direct, Args: []string{"-gfx", "unknown"}}, choices); ok {
		t.Fatal("unverified arguments were accepted")
	}
}

func TestLocalExecutableChoices(t *testing.T) {
	root := t.TempDir()
	launcher := filepath.Join(root, "ExampleLauncher.exe")
	direct := filepath.Join(root, "ExampleGame.exe")
	for _, path := range []string{launcher, direct, filepath.Join(root, "uninstall.exe")} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	choices := detectLocalLaunchChoices(gameFolder{Name: "Example Game"}, localGameFiles{play: launcher, folder: root})
	if len(choices) != 2 || choices[0].Path != launcher || choices[1].Path != direct {
		t.Fatalf("expected two playable executables, got %+v", choices)
	}
}

func TestGenericRootLauncherOfferedBesideDirectGame(t *testing.T) {
	root := t.TempDir()
	launcher := filepath.Join(root, "GameLauncher.exe")
	direct := filepath.Join(root, "ExampleGame.exe")
	for _, path := range []string{launcher, direct} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	files := scanLocalGame(root, "Example Game")
	choices := detectLocalLaunchChoices(gameFolder{Name: "Example Game"}, localGameFiles{play: files.play, folder: root})
	if len(choices) != 2 || choices[0].Path != direct || choices[1].Path != launcher {
		t.Fatalf("launcher choice missing: %+v", choices)
	}
}

func TestLaunchModePreferencesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	choice := localLaunchChoice{Label: "Vulkan", Path: `C:\Games\BeamNG\Bin64\BeamNG.drive.x64.exe`, Args: []string{"-gfx", "vk"}}
	if err := saveVaultPreferences(path, vaultPreferences{GameLaunchModes: map[string]localLaunchChoice{"beamng": choice}}); err != nil {
		t.Fatal(err)
	}
	got := loadVaultPreferences(path).GameLaunchModes["beamng"]
	if got.Label != choice.Label || got.Path != choice.Path || len(got.Args) != 2 || got.Args[1] != "vk" {
		t.Fatalf("launch choice not retained: %+v", got)
	}
}

func TestXSEmuChoicesUseInstalledRunners(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	game := filepath.Join(t.TempDir(), "Grand Theft Auto VI")
	gameExe := filepath.Join(game, "game", "game_scarlett_master.exe")
	if err := os.MkdirAll(filepath.Dir(gameExe), 0700); err != nil { t.Fatal(err) }
	if err := os.WriteFile(gameExe, nil, 0600); err != nil { t.Fatal(err) }
	for _, entry := range []struct{id, rel string}{{"vodka", "vodka.exe"}, {"larp", "bin/larp.exe"}} {
		dir := filepath.Join(local, "XSEmu", "runners", entry.id)
		exe := filepath.Join(dir, "app", filepath.FromSlash(entry.rel))
		if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil { t.Fatal(err) }
		if err := os.WriteFile(exe, nil, 0600); err != nil { t.Fatal(err) }
		if err := os.WriteFile(filepath.Join(dir, "runner.json"), []byte(`{"id":"`+entry.id+`","executable":"`+entry.rel+`"}`), 0600); err != nil { t.Fatal(err) }
	}
	choices := xsemuLaunchChoices(gameFolder{Name: "Grand Theft Auto VI"}, game)
	if len(choices) != 2 || choices[0].Label != "VODKA" || choices[1].Label != "LARP" { t.Fatalf("unexpected runners: %+v", choices) }
	for _, choice := range choices {
		if len(choice.Args) != 5 || choice.Args[1] != gameExe || choice.Args[4] != "series-x" { t.Fatalf("bad runner command: %+v", choice) }
		if len(choice.Env) != 2 { t.Fatalf("missing runner environment: %+v", choice) }
	}
	if err := os.Remove(filepath.Join(local, "XSEmu", "runners", "larp", "runner.json")); err != nil { t.Fatal(err) }
	if len(xsemuLaunchChoices(gameFolder{Name: "Grand Theft Auto VI"}, game)) != 1 { t.Fatal("removed runner remained selectable") }
}

func TestTelegramXGTA6MatchesInstalledGame(t *testing.T) {
	root := t.TempDir()
	game := filepath.Join(root, "Grand Theft Auto VI")
	exe := filepath.Join(game, "game", "game_scarlett_master.exe")
	if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil { t.Fatal(err) }
	if err := os.WriteFile(exe, nil, 0600); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(game, "AmericasLauncher.exe"), nil, 0600); err != nil { t.Fatal(err) }
	if !matchesLocalGameDirectory("XGTA 6", "Grand Theft Auto VI") { t.Fatal("Telegram title does not match local folder") }
	found := detectLocalLibrary([]string{"XGTA 6"}, []string{root})["XGTA 6"]
	if found.play != exe || found.folder != game { t.Fatalf("wrong local GTA executable: %+v", found) }
}

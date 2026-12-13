//go:build windows

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSteamLaunchCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "steam.exe")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd, err := steamLaunchCommand(path, "123")
	if err != nil || !reflect.DeepEqual(cmd.Args, []string{path, "-silent", "-applaunch", "123"}) {
		t.Fatalf("unexpected command: %v %v", cmd, err)
	}
	for _, id := range []string{"0", "invalid", "123 -other"} {
		if _, err := steamLaunchCommand(path, id); err == nil {
			t.Fatalf("accepted invalid id %q", id)
		}
	}
	if _, err := steamLaunchCommand(filepath.Join(filepath.Dir(path), "other.exe"), "123"); err == nil {
		t.Fatal("accepted another executable")
	}
}

func TestLocalProviderLaunchCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "game.exe")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd, err := localProviderLaunchCommand(path)
	if err != nil || cmd.Dir != filepath.Dir(path) || cmd.Path != path {
		t.Fatalf("bad command %v, %v", cmd, err)
	}
	if _, err := localProviderLaunchCommand(filepath.Join(filepath.Dir(path), "missing.exe")); err == nil {
		t.Fatal("accepted missing executable")
	}
}

func TestValidEpicLaunchURI(t *testing.T) {
	if !validEpicLaunchURI("com.epicgames.launcher://apps/ns%3Aid%3Aapp?action=launch&silent=true") {
		t.Fatal("rejected valid URI")
	}
	for _, raw := range []string{"https://apps/game?action=launch&silent=true", "com.epicgames.launcher://store/a?action=launch&silent=true", "com.epicgames.launcher://apps/a?action=install&silent=true"} {
		if validEpicLaunchURI(raw) {
			t.Fatalf("accepted %q", raw)
		}
	}
}

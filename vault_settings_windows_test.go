//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyTurboPreferenceMigratesToAuto(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault-preferences.json")
	if err := os.WriteFile(path, []byte(`{"setup_done":true,"turbo_download":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	prefs := loadVaultPreferences(path)
	if prefs.DownloadMode != "auto" {
		t.Fatalf("legacy Turbo preference became %q", prefs.DownloadMode)
	}
}

func TestCustomDownloadPreferencesPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault-preferences.json")
	prefs := vaultPreferences{SetupDone: true, DownloadMode: "custom", TurboDownload: true,
		DownloadConnections: 3, DownloadLimitKiB: 2048}
	if err := saveVaultPreferences(path, prefs); err != nil {
		t.Fatal(err)
	}
	got := loadVaultPreferences(path)
	if got.DownloadMode != "custom" || got.DownloadConnections != 3 || got.DownloadLimitKiB != 2048 {
		t.Fatalf("download preferences changed: %+v", got)
	}
}

func TestVaultPreferencesFirstRunAndExistingPC(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "vault-preferences.json")
	fresh := loadVaultPreferences(path)
	if fresh.SetupDone || fresh.Enabled["telegram"] || fresh.Enabled["minecraft"] {
		t.Fatalf("fresh installation enabled providers before selection: %+v", fresh)
	}
	config := filepath.Join(root, "config.json")
	original := []byte(`{"source_chat":"Example","source_topic":"Games"}`)
	if err := os.WriteFile(config, original, 0600); err != nil {
		t.Fatal(err)
	}
	p := loadVaultPreferences(path)
	if p.SetupDone || !p.Enabled["telegram"] {
		t.Fatal("existing configuration did not retain Telegram")
	}
	p.SetupDone, p.Light, p.Enabled["minecraft"] = true, true, false
	if err := saveVaultPreferences(path, p); err != nil {
		t.Fatal(err)
	}
	got := loadVaultPreferences(path)
	if !got.SetupDone || !got.Light || got.Enabled["minecraft"] || !got.Enabled["telegram"] {
		t.Fatalf("preference round trip failed: %+v", got)
	}
	data, err := os.ReadFile(config)
	if err != nil || string(data) != string(original) {
		t.Fatal("saving preferences modified the Telegram config")
	}
}

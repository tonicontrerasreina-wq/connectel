//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMinecraftProfiles(t *testing.T) {
	root := t.TempDir()
	data := `{"profiles":{"release":{"lastVersionId":"latest-release"},"fabric":{"name":"Mi perfil","lastVersionId":"fabric-loader-0.17.0-1.21.8"},"neo":{"name":"Mods","lastVersionId":"neoforge-21.1.200"},"forge":{"lastVersionId":"1.20.1-forge-47.4.0"}}}`
	if err := os.WriteFile(filepath.Join(root, "launcher_profiles.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	profiles := minecraftProfiles(root)
	got := map[string]minecraftProfile{}
	for _, p := range profiles {
		got[p.ID] = p
	}
	if len(got) != 4 || got["release"].Name != "Última versión" || got["fabric"].Loader != "Fabric" || got["neo"].Loader != "NeoForge" || got["forge"].Loader != "Forge" {
		t.Fatalf("unexpected profiles: %+v", profiles)
	}
	if os.Getenv("VAULT_LOCAL_GAME_LIVE") == "1" {
		actual := minecraftProfiles(filepath.Join(os.Getenv("APPDATA"), ".minecraft"))
		if len(actual) == 0 {
			t.Fatal("no real profiles on this PC")
		}
		for _, p := range actual {
			t.Logf("%s (%s)", p.Name, p.Version)
		}
	}
}

func TestPrismInstancesUseFolderID(t *testing.T) {
	root := t.TempDir()
	instance := filepath.Join(root, "instances", "fabric-26-3")
	if err := os.MkdirAll(instance, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instance, "instance.cfg"), []byte("[General]\r\nname=Fabric 26.3\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	profiles := prismInstances(root)
	if len(profiles) != 1 || profiles[0].Name != "Fabric 26.3" || profiles[0].Instance != "fabric-26-3" {
		t.Fatalf("unexpected Prism profile: %+v", profiles)
	}
}

func TestJavaDefaultProfileSurvivesRestartAndChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "minecraft-java-profile.json")
	fabric := minecraftProfile{ID: "fabric", Name: "Fabric 26.3", Instance: "fabric-26-3"}
	neo := minecraftProfile{ID: "neo", Name: "NeoForge 26.3", Instance: "neo-26-3"}
	profiles := []minecraftProfile{fabric, neo}
	for _, selected := range profiles {
		if err := saveJavaProfile(path, selected); err != nil {
			t.Fatal(err)
		}
		if got := loadJavaProfile(path, profiles); got != selected {
			t.Fatalf("expected %+v, got %+v", selected, got)
		}
	}
	if got := loadJavaProfile(path, []minecraftProfile{fabric}); got.ID != "" {
		t.Fatal("a removed profile was restored")
	}
}

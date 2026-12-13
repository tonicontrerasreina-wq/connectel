//go:build windows

package main

import "testing"

func TestInstallPlatformChoices(t *testing.T) {
	no, yes := false, true
	games := []gameFolder{
		{Name: "Example", Source: "steam", Installed: &no},
		{Name: "Example", Source: "epic", Installed: &no},
		{Name: "Example", Source: "telegram", FileCount: 2},
		{Name: "Example", Source: "ubisoft", Installed: &yes},
		{Name: "Other", Source: "ea", Installed: &no},
	}
	got := installPlatformChoices(games, "Example")
	if len(got) != 2 || got[0].Source != "steam" || got[1].Source != "epic" {
		t.Fatalf("unexpected choices: %+v", got)
	}
}

func TestLocalizedArticleMatchesAcrossPlatforms(t *testing.T) {
	no := false
	games := []gameFolder{{Name: "Los Sims™ 4", Source: "ea", Installed: &no}, {Name: "The Sims™ 4", Source: "steam", Installed: &no}, {Name: "The Sims™ 3", Source: "steam", Installed: &no}}
	if got := installPlatformChoices(games, "Los Sims™ 4"); len(got) != 2 {
		t.Fatalf("choices: %+v", got)
	}
	if got := groupedFolders(games, "", "all"); len(got) != 2 || len(got[0].Variants) != 2 {
		t.Fatalf("groups: %+v", got)
	}
}

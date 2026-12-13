//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSafeLocalGameRemoval(t *testing.T) {
	root := t.TempDir()
	game := filepath.Join(root, "nested", "Ready or Not - Kryoto")
	if err := os.MkdirAll(game, 0700); err != nil {
		t.Fatal(err)
	}
	if !safeLocalGameRemoval(game, "Ready or Not", []string{root}) {
		t.Fatal("expected matching game folder to be accepted")
	}
	for _, tt := range []struct{ folder, title, root string }{
		{root, filepath.Base(root), root},
		{game, "Other Game", root},
		{game, "Ready or Not", filepath.Join(root, "other")},
		{filepath.Join(root, "missing"), "missing", root},
	} {
		if safeLocalGameRemoval(tt.folder, tt.title, []string{tt.root}) {
			t.Fatalf("unsafe folder accepted: %+v", tt)
		}
	}
}

//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkGroupSearch(b *testing.B) {
	for _, n := range []int{100, 1000} {
		games := make([]gameFolder, n)
		for i := range games {
			games[i] = gameFolder{Name: fmt.Sprintf("Sample Game %04d", i/2), Source: []string{"telegram", "steam"}[i%2]}
		}
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				groupedFolders(games, "sample", "all")
			}
		})
	}
}

func BenchmarkLocalDirectoryBatch(b *testing.B) {
	root := b.TempDir()
	var names []string
	for i := 0; i < 48; i++ {
		name := fmt.Sprintf("Example Game %d", i)
		names = append(names, name)
		bin := filepath.Join(root, "Collection", name, "Binaries")
		if err := os.MkdirAll(bin, 0700); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, name+".exe"), nil, 0600); err != nil {
			b.Fatal(err)
		}
	}
	roots := []string{root}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		found := detectLocalLibrary(names, roots)
		for _, name := range names {
			if result := found[name]; result.play == "" {
				b.Fatal(name)
			}
		}
	}
}

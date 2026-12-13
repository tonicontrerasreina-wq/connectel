//go:build windows

package main

import "testing"

func TestInstallProgressLabel(t *testing.T) {
	value := 25.0
	if got := installProgressLabel(gameFolder{InstallProgress: &value}); got != "Descargando · 25%" {
		t.Fatal(got)
	}
	if got := installProgressLabel(gameFolder{}); got != "Instalando o pendiente…" {
		t.Fatal(got)
	}
}

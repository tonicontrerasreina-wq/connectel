package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLocalStartReportsWindowsCauseBeforePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Euro Truck Simulator 2", "bin", "win_x64")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "eurotrucks2.exe")
	unexpected := func(string) error { t.Fatal("unexpected shell retry"); return nil }
	for _, code := range []syscall.Errno{2, 193} {
		if code == 193 {
			if err := os.WriteFile(path, []byte("invalid executable"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		err := startLocalExecutable(path, unexpected)
		if !errors.Is(err, code) && !(code == 193 && errors.Is(err, syscall.Errno(216))) {
			t.Fatalf("want %v, got %v", code, err)
		}
		msg := localStartFailure(path, err)
		if !strings.HasPrefix(msg, "Windows ") || !strings.Contains(msg, "\n"+path+"\n") || strings.Contains(msg, "fork/exec") {
			t.Fatalf("incomplete diagnosis: %s", msg)
		}
	}
}

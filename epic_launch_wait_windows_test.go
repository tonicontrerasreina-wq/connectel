//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEpicGameProcessPath(t *testing.T) {
	root := `C:\Games\Example`
	for _, tc := range []struct {
		path string
		want bool
	}{
		{`C:\Games\Example\Binaries\Game.exe`, true},
		{`c:\games\example\Game.exe`, true},
		{`C:\Games\ExampleOther\Game.exe`, false},
		{`C:\Games\Example\EasyAntiCheat\start.exe`, false},
		{`C:\Games\Example\Launcher.exe`, false},
		{`C:\Games\Example\CrashBandicoot.exe`, true},
		{`C:\Games\Example\CrashReportClient.exe`, false},
		{`C:\Games\Example\Game.dll`, false},
	} {
		if got := epicGameProcessPath(root, tc.path); got != tc.want {
			t.Errorf("%q: %v", tc.path, got)
		}
	}
}

func TestFindRunningProcessInOwnDirectory(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !epicGameProcessRunning(filepath.Dir(exe)) {
		t.Fatal("could not detect the test process in its own directory")
	}
}

func TestEpicWaitRejectsDuplicate(t *testing.T) {
	if err := beginEpicWait(); err != nil {
		t.Fatal(err)
	}
	defer endEpicWait()
	if err := beginEpicWait(); err == nil {
		t.Fatal("accepted concurrent launch")
	}
}

func BenchmarkEpicProcessScan(b *testing.B) {
	for i := 0; i < b.N; i++ {
		epicGameProcessRunning(`C:\Games\NoSuchBenchmarkGame`)
	}
}

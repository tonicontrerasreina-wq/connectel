//go:build windows

package main

import (
	"testing"
	"unsafe"
)

func TestTrayStructureMatchesWindows(t *testing.T) {
	if size := unsafe.Sizeof(notifyIconData{}); size != 976 {
		t.Fatalf("NOTIFYICONDATAW is 976 bytes, got %d", size)
	}
	var short [4]uint16
	copyUTF16(short[:], "abcdef")
	if short != [4]uint16{'a', 'b', 'c', 0} {
		t.Fatal(short)
	}
}

func TestClosingNeverStopsADownloadUnnoticed(t *testing.T) {
	for _, c := range []struct {
		mode   string
		reason uintptr
		moving int
		want   string
	}{
		{"", 0, 0, "exit"}, {"", 0, 1, "hide"}, {"tray", 0, 0, "hide"}, {"exit", 0, 1, "ask"}, {"exit", 0, 0, "exit"},
		{"", closeForGame, 1, "hide"}, {"exit", closeForGame, 1, "hide"}, {"tray", closeForGame, 0, "exit"},
		{"tray", closeForUpdate, 0, "exit"}, {"", closeForUpdate, 1, "exit"},
	} {
		if got := closeAction(c.mode, c.reason, c.moving); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestQueuedDownloadsFollowTheirOrder(t *testing.T) {
	withDownloads(t, nil, map[string]downloadJob{
		"late":  {ID: "late", Status: "queued", QueueOrder: 3, CreatedAt: 1},
		"next":  {ID: "next", Status: "queued", QueueOrder: 2, CreatedAt: 9},
		"run":   {ID: "run", Status: "downloading", Running: true, Game: "Egging On", Percent: 40, SpeedMBps: 3, CreatedAt: 5},
		"pause": {ID: "pause", Status: "paused", CreatedAt: 10},
	})
	jobs, active, _ := orderedDownloads()
	order := ""
	for _, job := range jobs {
		order += job.ID + " "
	}
	if order != "run next late pause " || active != 4 {
		t.Fatal(order, active)
	}
	if downloadLabel(jobs[1]) != "En cola" || downloadLabel(downloadJob{Status: "queued", Running: true}) != "Preparando descarga…" {
		t.Fatal("a waiting download must say so")
	}
	if job, ok := visibleDownloadJob(); !ok || job.ID != "run" {
		t.Fatalf("the notice must follow the running download: %+v", job)
	}
	if movingDownloads() != 3 {
		t.Fatal("paused downloads do not keep the window alive")
	}
	if got := trayTipText(); got != "Egging On · 40 % · 3.0 MB/s" {
		t.Fatal(got)
	}
}

//go:build windows

package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDownloadMetricsDecodeFromBackend(t *testing.T) {
	raw := []byte(`{"status":"downloading","speed_mbps":3.2,"average_mib_s":2.5,"peak_mib_s":4.1,"remaining_seconds":12,"connections":3,"pending_blocks":7,"pending_reads":2,"transfer_mode":"auto","stalled":true,"speed_history":[1,2,3.2]}`)
	var job downloadJob
	if err := json.Unmarshal(raw, &job); err != nil {
		t.Fatal(err)
	}
	if job.SpeedMBps != 3.2 || job.AverageMiB != 2.5 || job.PeakMiB != 4.1 ||
		job.Remaining == nil || *job.Remaining != 12 || job.Connections != 3 || job.PendingBlocks != 7 || job.PendingReads != 2 || job.TransferMode != "auto" || !job.Stalled ||
		len(job.SpeedHistory) != 3 || job.SpeedHistory[2] != 3.2 {
		t.Fatalf("backend metrics lost: %+v", job)
	}
}

func TestDownloadSpeedVariationUsesRecentRealSamples(t *testing.T) {
	if got := downloadSpeedVariation([]float64{1, 1}); got != "Variación reciente: recopilando datos" {
		t.Fatal(got)
	}
	if got := downloadSpeedVariation([]float64{4, 4, 4, 4, 4, 4, 4, 4}); got != "Variación reciente: baja" {
		t.Fatal(got)
	}
	if got := downloadSpeedVariation([]float64{0, 8, 0, 8, 0, 8, 0, 8}); got != "Variación reciente: alta" {
		t.Fatal(got)
	}
	if got := downloadSpeedVariation([]float64{0, 0, 0, 0, 0, 0, 0, 0}); got != "Variación reciente: datos insuficientes" {
		t.Fatal(got)
	}
}

func TestDownloadNoticeLifecycle(t *testing.T) {
	oldJobs, oldDismissed, oldTerminal, oldMinimized, oldHit := ns.Jobs, downloadDismissed, downloadTerminalSince, downloadMinimized, downloadNoticeHit
	defer func() {
		ns.Jobs, downloadDismissed, downloadTerminalSince, downloadMinimized, downloadNoticeHit = oldJobs, oldDismissed, oldTerminal, oldMinimized, oldHit
	}()
	downloadDismissed = map[string]bool{}
	downloadTerminalSince = map[string]time.Time{}
	downloadMinimized = map[string]bool{}
	ns.Jobs = map[string]downloadJob{
		"older":  {ID: "older", Status: "done", CreatedAt: 1},
		"latest": {ID: "latest", Status: "done", CreatedAt: 2},
	}
	job, shown := visibleDownloadJob()
	if !shown || job.ID != "latest" {
		t.Fatal("latest completion must be visible")
	}
	downloadNoticeHit = downloadControl{job: job.ID, finished: true}
	applyDownloadNotice()
	if _, shown = visibleDownloadJob(); shown {
		t.Fatal("dismissed completion must not resurrect older notices")
	}
	ns.Jobs["active"] = downloadJob{ID: "active", Status: "downloading", CreatedAt: 0}
	job, shown = visibleDownloadJob()
	if !shown || job.ID != "active" {
		t.Fatal("active download must remain accessible")
	}
	downloadNoticeHit = downloadControl{job: "active"}
	applyDownloadNotice()
	if !downloadMinimized["active"] {
		t.Fatal("minimize failed")
	}
	applyDownloadNotice()
	if downloadMinimized["active"] {
		t.Fatal("restore failed")
	}
}

func TestDownloadNoticeAutomaticallyClosesAfterTwoSeconds(t *testing.T) {
	oldJobs, oldDismissed, oldTerminal := ns.Jobs, downloadDismissed, downloadTerminalSince
	defer func() { ns.Jobs, downloadDismissed, downloadTerminalSince = oldJobs, oldDismissed, oldTerminal }()
	downloadDismissed = map[string]bool{}
	downloadTerminalSince = map[string]time.Time{}
	start := time.Now()
	ns.Jobs = map[string]downloadJob{"done": {ID: "done", Status: "done", CreatedAt: 1}}
	if _, shown := visibleDownloadJobAt(start); !shown {
		t.Fatal("finished job should appear briefly")
	}
	if _, shown := visibleDownloadJobAt(start.Add(downloadDismissDelay - time.Millisecond)); !shown {
		t.Fatal("finished job disappeared before two seconds")
	}
	if _, shown := visibleDownloadJobAt(start.Add(downloadDismissDelay)); shown {
		t.Fatal("finished job remained after two seconds")
	}
	if got := finishedNoticeRemaining(start, start.Add(downloadDismissDelay+time.Second)); got != time.Millisecond {
		t.Fatalf("timer minimum was %v", got)
	}
}

func TestDownloadAnimationBounds(t *testing.T) {
	start := time.Now()
	animation := downloadAnimation{from: 20, to: 40, started: start}
	for _, tc := range []struct {
		offset time.Duration
		want   float64
	}{
		{-time.Second, 20}, {0, 20}, {downloadAnimationDuration / 2, 30}, {downloadAnimationDuration, 40}, {time.Second, 40},
	} {
		if got := animation.value(start.Add(tc.offset)); got != tc.want {
			t.Fatalf("offset %v: got %v, want %v", tc.offset, got, tc.want)
		}
	}
}

func TestDownloadPauseControlChangesToResume(t *testing.T) {
	surface := makeGlassSurface(500, 180, nil)
	if surface == nil {
		t.Fatal("could not create graphics surface")
	}
	defer surface.close()
	oldPause, oldCancel, oldNotice, oldBar := downloadPauseHit, downloadCancelHit, downloadNoticeHit, downloadBar
	defer func() {
		downloadPauseHit, downloadCancelHit, downloadNoticeHit, downloadBar = oldPause, oldCancel, oldNotice, oldBar
	}()
	for _, status := range []string{"downloading", "paused"} {
		drawJobProgress(surface.dc, rect{0, 0, 420, 164}, downloadJob{ID: "job", Status: status})
		if downloadPauseHit.job != "job" || downloadPauseHit.paused != (status == "paused") || downloadCancelHit.job != "job" {
			t.Fatalf("wrong controls for %s: %+v %+v", status, downloadPauseHit, downloadCancelHit)
		}
		if downloadPauseHit.bounds.Right > downloadCancelHit.bounds.Left {
			t.Fatal("pause and cancel controls overlap")
		}
	}
}

func TestSpeedHistoryDrawsWithoutChangingItsInput(t *testing.T) {
	surface := makeGlassSurface(200, 30, nil)
	if surface == nil {
		t.Fatal("could not create graphics surface")
	}
	defer surface.close()
	samples := []float64{0, 3, 1, 4, 2}
	drawSpeedHistory(surface.dc, rect{0, 0, 200, 30}, samples)
	if samples[0] != 0 || samples[3] != 4 {
		t.Fatalf("drawing modified the measurements: %v", samples)
	}
	getPixel := gdi32.NewProc("GetPixel")
	painted := 0
	for y := uintptr(0); y < 30; y++ {
		for x := uintptr(0); x < 200; x++ {
			pixel, _, _ := getPixel.Call(surface.dc, x, y)
			if pixel == cAccent2 {
				painted++
			}
		}
	}
	if painted == 0 {
		t.Fatal("speed chart did not draw any visible pixels")
	}
}

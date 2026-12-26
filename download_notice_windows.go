//go:build windows

package main

import (
	"fmt"
	"math"
	"time"
)

const (
	downloadAnimationTimer    = 1
	downloadDismissTimer      = 21
	downloadDismissDelay      = 2 * time.Second
	downloadAnimationDuration = 260 * time.Millisecond
)

// Notification presentation belongs to the window's UI thread.
var (
	downloadNoticeHit downloadControl
	downloadCancelHit downloadControl
	downloadPauseHit  downloadControl
	downloadMinimized = make(map[string]bool)
	downloadDismissed = make(map[string]bool)
	downloadTerminalSince = make(map[string]time.Time)
	downloadBar       downloadAnimation
)

type downloadControl struct {
	bounds   rect
	job      string
	finished bool
	paused   bool
}

type downloadAnimation struct {
	job     string
	bounds  rect
	started time.Time
	from    float64
	to      float64
}

func (a downloadAnimation) value(now time.Time) float64 {
	ratio := float64(now.Sub(a.started)) / float64(downloadAnimationDuration)
	if ratio >= 1 {
		return a.to
	}
	if ratio <= 0 {
		return a.from
	}
	return a.from + (a.to-a.from)*ratio
}

func downloadFinished(job downloadJob) bool {
	return job.Status == "done" || job.Status == "error" || job.Status == "cancelled"
}

func visibleDownloadJob() (downloadJob, bool) {
	return visibleDownloadJobAt(time.Now())
}

func visibleDownloadJobAt(now time.Time) (downloadJob, bool) {
	ns.RLock()
	defer ns.RUnlock()
	var active, finished downloadJob
	for _, job := range ns.Jobs {
		if downloadFinished(job) {
			if downloadTerminalSince[job.ID].IsZero() {
				downloadTerminalSince[job.ID] = now
			}
			if !now.Before(downloadTerminalSince[job.ID].Add(downloadDismissDelay)) {
				downloadDismissed[job.ID] = true
			}
			if finished.ID == "" || job.CreatedAt > finished.CreatedAt {
				finished = job
			}
		} else {
			delete(downloadTerminalSince, job.ID)
			if active.ID == "" || downloadBefore(job, active) {
				active = job
			}
		}
	}
	if active.ID != "" {
		return active, true
	}
	if finished.ID != "" && !downloadDismissed[finished.ID] && mainHWND != 0 {
		remaining := finishedNoticeRemaining(downloadTerminalSince[finished.ID], now)
		pSetTimer.Call(mainHWND, downloadDismissTimer, uintptr(remaining.Milliseconds()), 0)
	}
	return finished, finished.ID != "" && !downloadDismissed[finished.ID]
}

func finishedNoticeRemaining(started, now time.Time) time.Duration {
	remaining := started.Add(downloadDismissDelay).Sub(now)
	if remaining < time.Millisecond {
		return time.Millisecond
	}
	return remaining
}

func applyDownloadNotice() {
	if downloadNoticeHit.finished {
		downloadDismissed[downloadNoticeHit.job] = true
		delete(downloadMinimized, downloadNoticeHit.job)
	} else {
		downloadMinimized[downloadNoticeHit.job] = !downloadMinimized[downloadNoticeHit.job]
	}
}

func downloadNoticeBounds(w, h int, minimized bool) rect {
	width, height := 420, 126
	if minimized {
		width, height = 232, 40
	}
	return rect{int32(w - 24 - width), int32(h - 84 - height), int32(w - 24), int32(h - 84)}
}

func drawJobProgress(hdc uintptr, bounds rect, job downloadJob) {
	downloadCancelHit = downloadControl{}
	downloadPauseHit = downloadControl{}
	finished := downloadFinished(job)
	minimized := !finished && downloadMinimized[job.ID]
	downloadNoticeSurface = bounds
	roundFill(hdc, bounds, cPanel, 22)
	drawGlassPanel(hdc, bounds, 22, 1)

	button := rect{bounds.Right - 36, bounds.Top + 6, bounds.Right - 8, bounds.Top + 34}
	symbol := "−"
	if finished {
		symbol = "×"
	} else if minimized {
		symbol = "+"
		button.Left = bounds.Left + 8
		button.Right = bounds.Left + 36
	}
	drawButton(hdc, button, symbol, false)
	downloadNoticeHit = downloadControl{bounds: button, job: job.ID, finished: finished}
	if !finished && !minimized {
		cancel := rect{bounds.Right - 70, bounds.Top + 6, bounds.Right - 42, bounds.Top + 34}
		drawButton(hdc, cancel, "×", false)
		downloadCancelHit = downloadControl{bounds: cancel, job: job.ID}
		pause := rect{bounds.Right - 104, bounds.Top + 6, bounds.Right - 76, bounds.Top + 34}
		symbol := "Ⅱ"
		if job.Status == "paused" {
			symbol = "▶"
		}
		drawButton(hdc, pause, symbol, false)
		downloadPauseHit = downloadControl{bounds: pause, job: job.ID, paused: job.Status == "paused"}
	}

	percent := float64(job.Percent)
	if job.Progress != nil && !finished {
		percent = *job.Progress
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 || job.Status == "done" {
		percent = 100
	}
	right := bounds.Right - 112
	if finished {
		right = bounds.Right - 44
	}
	left := bounds.Left + 14
	percentLabel := fmt.Sprintf("%d%%", int(percent))
	if job.Status == "paused" && job.Progress == nil && job.Percent == 0 {
		percentLabel = "—"
	}
	if minimized {
		downloadBar = downloadAnimation{}
		pKillTimer.Call(mainHWND, downloadAnimationTimer)
		label := "Descargando"
		if job.Status == "paused" {
			label = "Descarga pausada"
		}
		if downloadWaiting(job) {
			label = "En cola"
		}
		text(hdc, label, rect{bounds.Left + 44, bounds.Top, bounds.Right - 60, bounds.Bottom},
			fontSmall, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		text(hdc, percentLabel, rect{bounds.Right - 58, bounds.Top, bounds.Right - 12, bounds.Bottom},
			fontSmall, cMuted, dtRight|dtVCenter|dtSingleLine)
		return
	}

	label, color := "Preparando descarga…", cText
	switch job.Status {
	case "queued":
		if downloadWaiting(job) {
			label = "En cola"
		}
	case "downloading":
		label = "Descargando"
	case "extracting":
		label = "Descomprimiendo"
	case "paused":
		label, color = "Descarga pausada", cMuted
	case "done":
		label, color = "Descarga terminada", cAccent2
	case "error":
		label, color = "Error al descargar", cDanger
	case "cancelled":
		label, color = "Descarga cancelada", cMuted
	}
	text(hdc, label, rect{left, bounds.Top + 7, right - 50, bounds.Top + 30},
		fontCard, color, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	text(hdc, percentLabel, rect{right - 46, bounds.Top + 6, right, bounds.Top + 27},
		fontSmall, cMuted, dtRight|dtVCenter|dtSingleLine)
	text(hdc, job.Name, rect{left, bounds.Top + 38, bounds.Right - 14, bounds.Top + 61},
		fontSmall, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	detail := ""
	if job.Status == "error" {
		detail = job.Error
	} else if job.Status == "downloading" && job.Remaining != nil && *job.Remaining >= 0 && *job.Remaining < 86400*30 {
		detail = "Tiempo restante: " + (time.Duration(*job.Remaining) * time.Second).Round(time.Second).String()
	}
	text(hdc, detail, rect{left, bounds.Top + 63, bounds.Right - 14, bounds.Top + 84},
		fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	bar := rect{left, bounds.Bottom - 26, bounds.Right - 14, bounds.Bottom - 13}
	now := time.Now()
	if downloadBar.job != job.ID {
		downloadBar = downloadAnimation{job: job.ID, from: percent, to: percent}
	}
	if downloadBar.to != percent {
		downloadBar.from = downloadBar.value(now)
		downloadBar.to = percent
		downloadBar.started = now
		pSetTimer.Call(mainHWND, downloadAnimationTimer, 16, 0)
	}
	downloadBar.bounds = bar
	drawDownloadBar(hdc, bar, downloadBar.value(now), cAccent)
}

// Variation describes only recent measured progress samples, not the cause
// of slowdowns or the physical stability of the user's network.
func downloadSpeedVariation(samples []float64) string {
	if len(samples) > 12 {
		samples = samples[len(samples)-12:]
	}
	if len(samples) < 8 {
		return "Variación reciente: recopilando datos"
	}
	mean := 0.0
	for _, value := range samples {
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return "Variación reciente: datos insuficientes"
		}
		mean += value
	}
	mean /= float64(len(samples))
	if mean < 0.05 {
		return "Variación reciente: datos insuficientes"
	}
	variance := 0.0
	for _, value := range samples {
		difference := value - mean
		variance += difference * difference
	}
	cv := math.Sqrt(variance/float64(len(samples))) / mean
	if cv < 0.2 {
		return "Variación reciente: baja"
	}
	if cv < 0.5 {
		return "Variación reciente: moderada"
	}
	return "Variación reciente: alta"
}

func drawSpeedHistory(hdc uintptr, area rect, samples []float64) {
	drawSpeedArea(hdc, area, samples, cAccent2)
}

// drawSpeedArea paints an antialiased line over a soft area.
func drawSpeedArea(hdc uintptr, area rect, samples []float64, color uintptr) {
	if len(samples) > 60 {
		samples = samples[len(samples)-60:]
	}
	var peak float64
	for _, v := range samples {
		if v > peak && v < 1e9 {
			peak = v
		}
	}
	w, h := int(area.Right-area.Left), int(area.Bottom-area.Top)
	if peak <= 0 || len(samples) < 2 || w < 2 || h < 6 {
		return
	}
	height := func(v float64) float64 {
		if v < 0 || v > peak || math.IsNaN(v) {
			v = 0
		}
		return 1.5 + (1-v/peak)*float64(h-4)
	}
	pixels := make([]byte, w*h*4)
	for x := 0; x < w; x++ {
		at := float64(x) * float64(len(samples)-1) / float64(w-1)
		i := min(int(at), len(samples)-2)
		from, to := height(samples[i]), height(samples[i+1])
		line := from + (to-from)*(at-float64(i))
		// Distance to the line, not only downwards: steep steps stay thin.
		slope := (to - from) * float64(len(samples)-1) / float64(w-1)
		norm := math.Sqrt(1 + slope*slope)
		for y := 0; y < h; y++ {
			alpha := math.Max(0, math.Min(1, 1.6-math.Abs(float64(y)-line)/norm))
			if float64(y) > line {
				alpha = math.Max(alpha, 0.3*(1-float64(y)/float64(h)))
			}
			p := (y*w + x) * 4
			for c := 0; c < 3; c++ { // COLORREF is RGB; the bitmap is BGR.
				pixels[p+c] = byte(float64((color>>(16-8*c))&255) * alpha)
			}
			pixels[p+3] = byte(255 * alpha)
		}
	}
	if s := makeGlassSurface(w, h, pixels); s != nil {
		glassBlend(hdc, area, s, 255)
		s.close()
	}
}
func drawDownloadBar(hdc uintptr, bounds rect, percent float64, color uintptr) {
	roundFill(hdc, bounds, cLine, 7)
	progress := bounds
	progress.Right = progress.Left + int32(float64(bounds.Right-bounds.Left)*percent/100)
	if progress.Right > progress.Left {
		roundFill(hdc, progress, color, 7)
	}
}

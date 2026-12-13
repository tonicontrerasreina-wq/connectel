//go:build windows

package main

import (
	"fmt"
	"math"
	"time"
)

const (
	downloadAnimationTimer    = 1
	downloadAnimationDuration = 260 * time.Millisecond
)

// Notification presentation belongs to the window's UI thread.
var (
	downloadNoticeHit downloadControl
	downloadCancelHit downloadControl
	downloadPauseHit  downloadControl
	downloadMinimized = make(map[string]bool)
	downloadDismissed = make(map[string]bool)
	downloadBar       downloadAnimation
	speedMoveTo       = gdi32.NewProc("MoveToEx")
	speedLineTo       = gdi32.NewProc("LineTo")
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
	ns.RLock()
	defer ns.RUnlock()
	var active, finished downloadJob
	for _, job := range ns.Jobs {
		if downloadFinished(job) {
			if finished.ID == "" || job.CreatedAt > finished.CreatedAt {
				finished = job
			}
		} else if active.ID == "" || job.CreatedAt > active.CreatedAt {
			active = job
		}
	}
	if active.ID != "" {
		return active, true
	}
	return finished, finished.ID != "" && !downloadDismissed[finished.ID]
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
	width, height := 420, 164
	if minimized {
		width, height = 232, 40
	}
	return rect{int32(w - 24 - width), int32(h - 24 - height), int32(w - 24), int32(h - 24)}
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
		text(hdc, label, rect{bounds.Left + 44, bounds.Top, bounds.Right - 60, bounds.Bottom},
			fontSmall, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		text(hdc, percentLabel, rect{bounds.Right - 58, bounds.Top, bounds.Right - 12, bounds.Bottom},
			fontSmall, cMuted, dtRight|dtVCenter|dtSingleLine)
		return
	}

	label, color := "Preparando descarga…", cText
	switch job.Status {
	case "downloading":
		label = "Descargando"
		if job.SpeedMBps > 0.05 {
			label = fmt.Sprintf("Descargando · %.1f MiB/s", job.SpeedMBps)
		}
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
	text(hdc, label, rect{left, bounds.Top + 6, right - 50, bounds.Top + 27},
		fontSmall, color, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	text(hdc, percentLabel, rect{right - 46, bounds.Top + 6, right, bounds.Top + 27},
		fontSmall, cMuted, dtRight|dtVCenter|dtSingleLine)
	detail := job.Name
	if job.Status == "error" {
		detail = job.Error
	}
	text(hdc, detail, rect{left, bounds.Top + 28, right, bounds.Top + 47},
		fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	if job.Status == "downloading" {
		engine := job.TransferBackend
		if job.TransferBackend == "TDLib" {
			engine = "TDLib · conexiones internas no disponibles"
		}
		if job.TransferBackend == "Telethon" && job.Connections > 0 {
			mode := map[string]string{"normal": "Normal", "turbo": "Turbo", "auto": "Auto Max", "custom": "Personalizado"}[job.TransferMode]
			engine = fmt.Sprintf("%s · %d clientes · %d lecturas · %d bloques", mode, job.Connections, job.PendingReads, job.PendingBlocks)
		}
		text(hdc, engine, rect{left, bounds.Top + 48, bounds.Right - 14, bounds.Top + 68},
			fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		metrics := fmt.Sprintf("Media %.1f · Máx. %.1f MiB/s", job.AverageMiB, job.PeakMiB)
		if job.Remaining != nil && *job.Remaining >= 0 && *job.Remaining < 86400*30 {
			metrics += fmt.Sprintf(" · Archivo: %s", (time.Duration(*job.Remaining) * time.Second).Round(time.Second))
		}
		text(hdc, metrics, rect{left, bounds.Top + 68, bounds.Right - 14, bounds.Top + 88},
			fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		variation := downloadSpeedVariation(job.SpeedHistory)
		if job.Stalled {
			variation = "Sin avance reciente"
		}
		text(hdc, variation, rect{left, bounds.Top + 88, bounds.Right - 14, bounds.Top + 106},
			fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	}
	if job.Status == "downloading" && len(job.SpeedHistory) > 1 {
		drawSpeedHistory(hdc, rect{left, bounds.Top + 108, bounds.Right - 14, bounds.Top + 131}, job.SpeedHistory)
	}
	bar := rect{left, bounds.Top + 142, bounds.Right - 14, bounds.Top + 150}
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
	drawDownloadBar(hdc, bar, downloadBar.value(now))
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
	if len(samples) > 60 {
		samples = samples[len(samples)-60:]
	}
	var peak float64
	for _, v := range samples {
		if v > peak && v < 1e9 {
			peak = v
		}
	}
	if peak <= 0 {
		return
	}
	pen, _, _ := pCreatePen.Call(psSolid, 1, cAccent2)
	if pen == 0 {
		return
	}
	old, _, _ := pSelectObject.Call(hdc, pen)
	defer func() { pSelectObject.Call(hdc, old); pDeleteObject.Call(pen) }()
	for i, v := range samples {
		if v < 0 || v > peak {
			v = 0
		}
		x := area.Left + int32(i)*((area.Right-area.Left)-1)/int32(len(samples)-1)
		y := area.Bottom - 1 - int32(v/peak*float64(area.Bottom-area.Top-1))
		if i == 0 {
			speedMoveTo.Call(hdc, uintptr(x), uintptr(y), 0)
		} else {
			speedLineTo.Call(hdc, uintptr(x), uintptr(y))
		}
	}
}

func drawDownloadBar(hdc uintptr, bounds rect, percent float64) {
	fill(hdc, bounds, cPanel2)
	roundFill(hdc, bounds, cLine, 4)
	progress := bounds
	progress.Right = progress.Left + int32(float64(bounds.Right-bounds.Left)*percent/100)
	if progress.Right > progress.Left {
		roundFill(hdc, progress, cAccent2, 4)
	}
}

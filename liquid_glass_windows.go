//go:build windows

package main

import (
	"math"
	"syscall"
	"time"
	"unsafe"
)

const glassAnimationTimer = 2

var (
	pGlassAlpha               = syscall.NewLazyDLL("msimg32.dll").NewProc("AlphaBlend")
	pGlassDIB                 = gdi32.NewProc("CreateDIBSection")
	pGlassRegion              = gdi32.NewProc("CreateRoundRectRgn")
	pGlassEllipse             = gdi32.NewProc("CreateEllipticRgn")
	pGlassClip                = gdi32.NewProc("ExtSelectClipRgn")
	pGlassTrack               = user32.NewProc("TrackMouseEvent")
	pGlassDWM                 = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	glassSurfaces             = map[int]*glassSurface{}
	glassBackdrop             *glassSurface
	glassMouse                = point{-1000, -1000}
	glassHover, glassPrevious rect
	glassChanged              time.Time
	glassAnimating            bool
	glassTracking             bool
	glassLightPoint           point
)

var clickAnimationRect rect
var clickAnimationStart time.Time
var clickAnimationKey string

func animateControlClick(hwnd uintptr, x, y int) {
	if settingsVisible {
		for _, hit := range actionHits {
			if hit.Key == "vault_settings" && inRect(x, y, hit.R) {
				if time.Since(headerButtonLastClick[hit.Key]) < 500*time.Millisecond {
					return
				}
				clickAnimationRect, clickAnimationKey, clickAnimationStart = hit.R, hit.Key, time.Now()
				pSetTimer.Call(hwnd, 20, wheelFrameInterval(hwnd), 0)
				return
			}
		}
		clickAnimationRect, clickAnimationKey = rect{}, ""
		pKillTimer.Call(hwnd, 20)
		return
	}
	for _, hits := range [][]hitRect{detailHits, providerHits, quickDownloadHits, actionHits, sidebarHits} {
		for _, hit := range hits {
			if inRect(x, y, hit.R) {
				if (hit.Key == "vault_settings" || hit.Key == "vault_theme") && time.Since(headerButtonLastClick[hit.Key]) < 500*time.Millisecond {
					return
				}
				clickAnimationRect = hit.R
				clickAnimationKey = hit.Key
				clickAnimationStart = time.Now()
				pSetTimer.Call(hwnd, 20, wheelFrameInterval(hwnd), 0)
				pInvalidateRect.Call(hwnd, 0, 0)
				return
			}
		}
	}
	clickAnimationRect = rect{}
	clickAnimationKey = ""
	pKillTimer.Call(hwnd, 20)
}

func drawControlClick(hdc uintptr) {
	// Click feedback is drawn by the controls themselves, without a focus box.
}

type glassSurface struct {
	dc, bitmap, old uintptr
	bits            uintptr
	width, height   int
}
type roundedArtworkKey struct {
	target           string
	width, height    int
	contain, stretch bool
	radius           int32
	panel            uintptr
	image            uint64
}
type roundedArtworkEntry struct {
	surface *glassSurface
	used    uint64
}

var roundedArtworkCache = map[roundedArtworkKey]roundedArtworkEntry{}
var roundedArtworkBytes int64
var roundedArtworkTick uint64

const roundedArtworkLimit int64 = 64 << 20

func clearRoundedArtwork() {
	for _, entry := range roundedArtworkCache {
		entry.surface.close()
	}
	roundedArtworkCache = map[roundedArtworkKey]roundedArtworkEntry{}
	roundedArtworkBytes = 0
}

type glassBitmapInfo struct {
	Size                   uint32
	Width, Height          int32
	Planes, BitCount       uint16
	Compression, SizeImage uint32
	XPels, YPels           int32
	Used, Important        uint32
}

func makeGlassSurface(w, h int, pixels []byte) *glassSurface {
	if w < 1 || h < 1 || (pixels != nil && len(pixels) != w*h*4) {
		return nil
	}
	dc, _, _ := pCreateCompatibleDC.Call(0)
	if dc == 0 {
		return nil
	}
	header := glassBitmapInfo{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
	var bits uintptr
	bitmap, _, _ := pGlassDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == 0 {
		pDeleteDC.Call(dc)
		return nil
	}
	if pixels != nil {
		copy(unsafe.Slice((*byte)(unsafe.Pointer(bits)), len(pixels)), pixels)
	}
	old, _, _ := pSelectObject.Call(dc, bitmap)
	return &glassSurface{dc: dc, bitmap: bitmap, old: old, bits: bits, width: w, height: h}
}
func (s *glassSurface) close() {
	if s != nil {
		pSelectObject.Call(s.dc, s.old)
		pDeleteObject.Call(s.bitmap)
		pDeleteDC.Call(s.dc)
	}
}
func disposeGlass() {
	disposeCardZoom()
	disposeIcons()
	clearRoundedArtwork()
	for _, s := range smoothFills {
		s.close()
	}
	smoothFills = map[[4]int]*glassSurface{}
	for _, s := range smoothStrokes {
		s.close()
	}
	smoothStrokes = map[[5]int]*glassSurface{}
	frameBuffer.close()
	for _, card := range staticGameCards {
		card.close()
	}
	scaledBackdrop.close()
	for _, s := range platformIconSurfaces {
		s.close()
	}
	platformIconSurfaces = map[string]*glassSurface{}
	for _, s := range glassSurfaces {
		s.close()
	}
	glassSurfaces = map[int]*glassSurface{}
	glassBackdrop.close()
	glassBackdrop = nil
}

func glassTile(style int) *glassSurface {
	if s := glassSurfaces[style]; s != nil {
		return s
	}
	const w, h = 96, 96
	pixels := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fx, fy := float64(x)/float64(w-1), float64(y)/float64(h-1)
			// Cool translucent graphite, with a broad reflection and a fine lip.
			sheen := math.Exp(-fy*7) * (10 + 10*math.Pow(1-fx, 2))
			shade := 15 + sheen + 3*fy
			alpha := 210.0
			r, g, b := shade, shade+3, shade+15
			switch style {
			case 1:
				r += 12
				g += 14
				b += 24
				alpha = 220
			case 2:
				r += 18
				g += 22
				b += 40
				alpha = 232
			case 3:
				r, g, b = 228+sheen/3, 234+sheen/3, 250+sheen/3
				alpha = 238
			case 4:
				r, g, b, alpha = 110, 126, 255, 34*math.Exp(-fy*4)*math.Pow(1-fx, 0.6)
			case 5:
				r, g, b, alpha = 150, 170, 255, 30*math.Exp(-((fx-0.5)*(fx-0.5)+(fy-0.5)*(fy-0.5))*18)
			}
			if vaultPrefs.Light && style < 4 {
				light := 245.0 - float64(style)*10 + sheen*0.35
				r, g, b, alpha = light-6, light-2, light+7, 242
			}
			i := (y*w + x) * 4
			pixels[i] = byte(math.Min(255, b) * alpha / 255)
			pixels[i+1] = byte(math.Min(255, g) * alpha / 255)
			pixels[i+2] = byte(math.Min(255, r) * alpha / 255)
			pixels[i+3] = byte(alpha)
		}
	}
	s := makeGlassSurface(w, h, pixels)
	if s != nil {
		glassSurfaces[style] = s
	}
	return s
}
func glassBlend(hdc uintptr, r rect, s *glassSurface, opacity byte) {
	if s == nil || r.Right <= r.Left || r.Bottom <= r.Top {
		return
	}
	pGlassAlpha.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), s.dc, 0, 0, uintptr(s.width), uintptr(s.height), uintptr(1<<24|uint32(opacity)<<16))
}
func glassClip(hdc uintptr, r rect, radius int32) uintptr {
	saved, _, _ := pSaveDC.Call(hdc)
	if scale := int32(zoomScale(hdc)); scale > 1 { // Regions use the pixels of the surface.
		x, y := cardZoom.x, cardZoom.y
		r = rect{(r.Left - x) * scale, (r.Top - y) * scale, (r.Right - x) * scale, (r.Bottom - y) * scale}
		radius *= scale
	}
	region, _, _ := pGlassRegion.Call(uintptr(r.Left), uintptr(r.Top), uintptr(r.Right+1), uintptr(r.Bottom+1), uintptr(radius), uintptr(radius))
	if region != 0 {
		pGlassClip.Call(hdc, region, 1) // RGN_AND preserves the existing scroll clip.
		pDeleteObject.Call(region)
	}
	return saved
}
func glassMix(a, b uintptr, t float64) uintptr {
	t = math.Max(0, math.Min(1, t))
	out := uintptr(0)
	for shift := uint(0); shift < 24; shift += 8 {
		av, bv := float64((a>>shift)&255), float64((b>>shift)&255)
		out |= uintptr(av+(bv-av)*t) << shift
	}
	return out
}

// glassLight is the light of one surface. Each one has its own clock, so a
// panel keeps its light while the pointer crosses the buttons inside it.
type glassLight struct {
	from   float64
	since  time.Time
	inside bool
	at     point // Last place of the pointer over it, where the light goes out.
	frame  uint64
}

const glassFade = 200 * time.Millisecond

var (
	glassLights = map[rect]glassLight{}
	glassFrame  uint64    // Raised with each painting of the window.
	glassMoved  time.Time // Last movement over a page with large panels.
	glassTurned time.Time // Last time that a surface began to light up or go out.
)

func (l glassLight) level(now time.Time) float64 {
	t := math.Max(0, math.Min(1, float64(now.Sub(l.since))/float64(glassFade)))
	t = 1 - math.Pow(1-t, 3)
	if l.inside {
		return l.from + (1-l.from)*t
	}
	return l.from * (1 - t)
}

func glassLightOf(r rect) (float64, point) {
	if notificationSuppressBackgroundHover || paintingStaticCard || sortMenuCoversPointer() {
		return 0, glassMouse
	}
	now, inside := time.Now(), inRect(int(glassMouse.X), int(glassMouse.Y), r)
	light, known := glassLights[r]
	if !known || glassFrame-light.frame > 1 { // It has just appeared here.
		light = glassLight{since: glassChanged, inside: inside, at: glassMouse}
		if !inside && r == glassPrevious {
			light.from = 1
		}
	} else if light.inside != inside {
		light.from, light.since, light.inside = light.level(now), now, inside
		glassTurned = now
		animateGlass(mainHWND)
	}
	if inside {
		light.at = glassMouse
	}
	light.frame = glassFrame
	if len(glassLights) > 512 {
		for key, old := range glassLights {
			if glassFrame-old.frame > 1 {
				delete(glassLights, key)
			}
		}
	}
	glassLights[r] = light
	return light.level(now), light.at
}

func glassHoverLevel(r rect) float64 {
	level, _ := glassLightOf(r)
	return level
}

func animateGlass(hwnd uintptr) {
	if !glassAnimating && hwnd != 0 {
		glassAnimating = true
		pSetTimer.Call(hwnd, glassAnimationTimer, wheelFrameInterval(hwnd), 0)
	}
}
func cachedHoverLevel(level float64) float64 { return math.Round(level*8) / 8 }
func drawGlassPanel(hdc uintptr, r rect, radius int32, style int) {
	if r.Right <= r.Left || r.Bottom <= r.Top {
		return
	}
	saved := glassClip(hdc, r, radius)
	glassBlend(hdc, r, glassTile(style), 255)
	level, at := glassLightOf(r)
	if level > 0 {
		glassBlend(hdc, r, glassTile(4), byte(160*level))
		if detailGame == nil {
			glassBlend(hdc, rect{at.X - 110, at.Y - 90, at.X + 110, at.Y + 90}, glassTile(5), byte(255*level))
		}
	}
	pRestoreDC.Call(hdc, saved)
	edge := rgb(52, 60, 88)
	if style == 3 {
		edge = rgb(228, 234, 250)
	}
	if vaultPrefs.Light {
		edge = cLine
	}
	strokeRound(hdc, r, glassMix(edge, cAccent, cachedHoverLevel(level)*0.45), 1, radius)
}

var scaledBackdrop *glassSurface

func drawGlassBackground(hdc uintptr, w, h int) {
	if vaultPrefs.Light {
		fill(hdc, rect{0, 0, int32(w), int32(h)}, cBG)
		return
	}
	if scaledBackdrop != nil && scaledBackdrop.width == w && scaledBackdrop.height == h {
		pBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), scaledBackdrop.dc, 0, 0, srccopy)
		return
	}
	if glassBackdrop == nil {
		fill(hdc, rect{0, 0, int32(w), int32(h)}, cBG)
		return
	}
	pSetStretchBltMode.Call(hdc, 4)
	pStretchBlt := gdi32.NewProc("StretchBlt")
	pStretchBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), glassBackdrop.dc, 0, 0, uintptr(glassBackdrop.width), uintptr(glassBackdrop.height), srccopy)
	scaledBackdrop.close()
	scaledBackdrop = makeGlassSurface(w, h, nil)
	if scaledBackdrop != nil {
		pBitBlt.Call(scaledBackdrop.dc, 0, 0, uintptr(w), uintptr(h), hdc, 0, 0, srccopy)
	}
}
func styleGlassWindow(hwnd uintptr) {
	attributes := []struct {
		id    uint32
		value uint32
	}{{20, 1}, {33, 2}, {34, uint32(rgb(36, 42, 66))}, {35, uint32(rgb(8, 10, 18))}, {36, uint32(rgb(242, 245, 255))}}
	if vaultPrefs.Light {
		attributes[0].value = 0
		attributes[2].value = uint32(cLine)
		attributes[3].value = uint32(cPanel)
		attributes[4].value = uint32(cText)
	}
	for _, entry := range attributes {
		value := entry.value
		pGlassDWM.Call(hwnd, uintptr(entry.id), uintptr(unsafe.Pointer(&value)), 4)
	}
}
func glassMouseMove(hwnd uintptr, x, y int) {
	glassMouse = point{int32(x), int32(y)}
	next := rect{}
	lists := [][]hitRect{providerHits, quickDownloadHits, detailHits, actionHits, sidebarHits, folderHits, cardHits}
	occluded := notificationCoversPoint(x, y)
	if occluded {
		lists = nil
	}
	if sortMenuCoversPointer() && !occluded {
		lists = [][]hitRect{sortMenuHits, cardMenu.hits}
	}
	if detailGame == nil {
		if !sortMenuCoversPointer() && !occluded {
			lists = [][]hitRect{providerHits, quickDownloadHits, actionHits, sidebarHits, folderHits, cardHits}
		}
	}
	found, small := false, rect{}
	for _, list := range lists {
		for _, hit := range list {
			if hit.Key == "sidebar_pin" || hit.Key == "sidebar_more" {
				// Part of its row, which keeps its own light.
				if inRect(x, y, hit.R) {
					small = hit.R
				}
				continue
			}
			if inRect(x, y, hit.R) {
				next = hit.R
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	if !occluded && downloadNoticeHit.job != "" && inRect(x, y, downloadNoticeHit.bounds) {
		next = downloadNoticeHit.bounds
	}
	if small != sidebar.under {
		sidebar.under = small
		pInvalidateRect.Call(hwnd, 0, 0)
	}
	if next != glassHover {
		glassPrevious, glassHover = glassHover, next
		glassChanged = time.Now()
		animateGlass(hwnd)
	}
	if settingsVisible || adminPanel.open {
		// Their panels are lit everywhere, not only over a button.
		glassMoved = time.Now()
		animateGlass(hwnd)
	}
	if next != (rect{}) && !glassAnimating && (absInt(x-int(glassLightPoint.X)) > 8 || absInt(y-int(glassLightPoint.Y)) > 8) {
		glassAnimating = true
		pSetTimer.Call(hwnd, glassAnimationTimer, wheelFrameInterval(hwnd), 0)
	}
	if !glassTracking && x >= 0 && y >= 0 {
		track := struct {
			Size, Flags uint32
			Window      uintptr
			HoverTime   uint32
		}{Flags: 2, Window: hwnd}
		track.Size = uint32(unsafe.Sizeof(track))
		pGlassTrack.Call(uintptr(unsafe.Pointer(&track)))
		glassTracking = true
	}
}
// resumeHover lights up what is under the pointer once the page stops.
func resumeHover(hwnd uintptr) {
	glassMouseMove(hwnd, int(glassMouse.X), int(glassMouse.Y))
	glassChanged = time.Now()
	if !glassAnimating {
		glassAnimating = true
		pSetTimer.Call(hwnd, glassAnimationTimer, wheelFrameInterval(hwnd), 0)
	}
}

func glassTimer(hwnd uintptr) {
	glassLightPoint = glassMouse
	pInvalidateRect.Call(hwnd, 0, 0)
	last := glassChanged
	for _, at := range []time.Time{glassMoved, glassTurned} {
		if at.After(last) {
			last = at
		}
	}
	if time.Since(last) >= glassFade+15*time.Millisecond {
		pKillTimer.Call(hwnd, glassAnimationTimer)
		glassAnimating = false
	}
}

func drawRoundedArtwork(hdc uintptr, r rect, target string, contain bool, radius int32) bool {
	return drawRoundedArtworkMode(hdc, r, target, contain, false, radius)
}
func drawRoundedArtworkMode(hdc uintptr, r rect, target string, contain, stretch bool, radius int32) bool {
	scale := zoomScale(hdc)
	w, h := int(r.Right-r.Left)*scale, int(r.Bottom-r.Top)*scale
	radius *= int32(scale)
	if w <= 0 || h <= 0 {
		return false
	}
	bmp := getArtwork(target)
	if bmp == nil {
		return false
	}
	key := roundedArtworkKey{target: target, width: w, height: h, contain: contain, stretch: stretch, radius: radius, panel: cPanel, image: bitmapVersion(bmp)}
	roundedArtworkTick++
	if cached, ok := roundedArtworkCache[key]; ok {
		cached.used = roundedArtworkTick
		roundedArtworkCache[key] = cached
		blendOpaqueCard(hdc, r, cached.surface)
		return true
	}
	s := makeGlassSurface(w, h, nil)
	if s == nil {
		return false
	}
	fill(s.dc, rect{0, 0, int32(w), int32(h)}, cPanel)
	if scale > 1 && !contain {
		sx, sy, sw, sh := 0, 0, bmp.width, bmp.height
		if !stretch && sw*h > sh*w {
			sw = max(1, sh*w/h)
			sx = (bmp.width - sw) / 2
		} else if !stretch {
			sh = max(1, sw*h/w)
			sy = (bmp.height - sh) / 2
		}
		scaleBand(s, bmp, sx, sy, sw, sh)
	} else if !drawArtworkMode(s.dc, rect{0, 0, int32(w), int32(h)}, target, contain, stretch) {
		s.close()
		return false
	}
	maskRoundedSurface(s, radius)
	blendRoundedSurface(hdc, r, s)
	bytes := int64(w) * int64(h) * 4
	if bytes > roundedArtworkLimit {
		s.close()
		return true
	}
	for roundedArtworkBytes+bytes > roundedArtworkLimit && len(roundedArtworkCache) > 0 {
		var oldest roundedArtworkKey
		var oldestTick uint64 = ^uint64(0)
		for k, v := range roundedArtworkCache {
			if v.used < oldestTick {
				oldest, oldestTick = k, v.used
			}
		}
		entry := roundedArtworkCache[oldest]
		entry.surface.close()
		roundedArtworkBytes -= int64(oldest.width) * int64(oldest.height) * 4
		delete(roundedArtworkCache, oldest)
	}
	roundedArtworkCache[key] = roundedArtworkEntry{surface: s, used: roundedArtworkTick}
	roundedArtworkBytes += bytes
	return true
}

func drawFrostedArtwork(hdc uintptr, r rect, target string) {
	bmp := getArtwork(target)
	if bmp == nil || bmp.frosted == nil {
		return
	}
	soft := bmp.frosted
	header := glassBitmapInfo{Size: 40, Width: int32(soft.width), Height: -int32(soft.height), Planes: 1, BitCount: 32}
	pSetStretchBltMode.Call(hdc, 4)
	pStretchDIBits.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), 0, 0, uintptr(soft.width), uintptr(soft.height), uintptr(unsafe.Pointer(&soft.pixels[0])), uintptr(unsafe.Pointer(&header)), 0, srccopy)
}

func makeFrostedBitmap(bmp *gameBitmap) *gameBitmap {
	const n = 6
	var grid [n][n][3]float64
	for gy := 0; gy < n; gy++ {
		for gx := 0; gx < n; gx++ {
			count := 0.0
			for y := gy * bmp.height / n; y < (gy+1)*bmp.height/n; y++ {
				for x := gx * bmp.width / n; x < (gx+1)*bmp.width/n; x++ {
					i := (y*bmp.width + x) * 4
					for c := 0; c < 3; c++ {
						grid[gy][gx][c] += float64(bmp.pixels[i+c])
					}
					count++
				}
			}
			if count > 0 {
				for c := 0; c < 3; c++ {
					grid[gy][gx][c] /= count
				}
			}
		}
	}
	for pass := 0; pass < 2; pass++ {
		var blurred [n][n][3]float64
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						weight := float64((2-absInt(dx))*(2-absInt(dy))) / 16
						for c := 0; c < 3; c++ {
							blurred[y][x][c] += grid[max(0, min(n-1, y+dy))][max(0, min(n-1, x+dx))][c] * weight
						}
					}
				}
			}
		}
		grid = blurred
	}
	const w, h = 192, 128
	soft := &gameBitmap{width: w, height: h, pixels: make([]byte, w*h*4)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fx, fy := float64(x)*(n-1)/(w-1), float64(y)*(n-1)/(h-1)
			x0, y0 := int(fx), int(fy)
			tx, ty := fx-float64(x0), fy-float64(y0)
			for c := 0; c < 3; c++ {
				top := grid[y0][x0][c]*(1-tx) + grid[y0][min(n-1, x0+1)][c]*tx
				bottom := grid[min(n-1, y0+1)][x0][c]*(1-tx) + grid[min(n-1, y0+1)][min(n-1, x0+1)][c]*tx
				soft.pixels[(y*w+x)*4+c] = byte(top*(1-ty) + bottom*ty)
			}
		}
	}
	return soft
}

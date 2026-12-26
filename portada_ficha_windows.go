//go:build windows

package main

import (
	"bytes"
	"context"
	"image"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// ---- Pictures of the game page --------------------------------------------

// The page needs two pictures that the shared cache cannot hold: a transparent
// logo and an artwork at double size, of which only the last one is kept.
type detailPicture struct {
	bmp     *gameBitmap
	large   bool
	done    bool
	started time.Time
	used    time.Time
}

var detailPictures = struct {
	sync.Mutex
	items map[string]*detailPicture
}{items: map[string]*detailPicture{}}

// loadDetailPicture never blocks. Once done, a nil picture is not usable.
func loadDetailPicture(target string, large bool) detailPicture {
	s := &detailPictures
	s.Lock()
	defer s.Unlock()
	if item := s.items[target]; item != nil && !(item.done && item.bmp == nil && time.Since(item.started) > 5*time.Minute) {
		item.used = time.Now()
		return *item
	}
	item := &detailPicture{large: large, started: time.Now(), used: time.Now()}
	for key, other := range s.items {
		if other.done && (large && other.large || len(s.items) > 32 && time.Since(other.used) > time.Minute) {
			delete(s.items, key)
		}
	}
	s.items[target] = item
	go func() {
		decode := decodeLogo
		if large {
			decode = func(raw []byte) *gameBitmap { return decodeArtworkSized(raw, 3840, 2160) }
		}
		path := catalogPath(target, "img")
		raw, _ := os.ReadFile(path)
		bmp := decode(raw)
		if bmp == nil && len(raw) == 0 && allowedArtwork(target) {
			ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
			data, err := catalogReadRetry(ctx, target)
			cancel()
			if err == nil {
				// An unsuitable logo is stored too, so it is not downloaded again.
				if bmp = decode(data); writeArtworkCache(path, data) == nil {
					scheduleArtworkCleanup(filepath.Dir(path), len(data))
				}
			}
		}
		s.Lock()
		item.bmp, item.done = bmp, true
		s.Unlock()
		if mainHWND != 0 {
			pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
		}
	}()
	return *item
}

// ---- Logo -----------------------------------------------------------------

// decodeLogo trims the transparent border. Pictures with a background are
// rejected: they would look like a sticker over the page.
func decodeLogo(raw []byte) *gameBitmap {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 40 || cfg.Height < 16 || cfg.Width*cfg.Height > 8000000 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	full := image.NewNRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
	draw.Draw(full, full.Rect, img, img.Bounds().Min, draw.Src)
	left, top, right, bottom, solid := cfg.Width, cfg.Height, 0, 0, 0
	for y := 0; y < cfg.Height; y++ {
		for x := 0; x < cfg.Width; x++ {
			if full.Pix[y*full.Stride+x*4+3] < 24 {
				continue
			}
			left, right, top, bottom = min(left, x), max(right, x+1), min(top, y), max(bottom, y+1)
			solid++
		}
	}
	w, h := right-left, bottom-top
	if w < 30 || h < 10 || solid*100 > w*h*90 {
		return nil
	}
	bmp := &gameBitmap{version: artworkVersion.Add(1), width: w, height: h, pixels: make([]byte, w*h*4)}
	for y := 0; y < h; y++ {
		copy(bmp.pixels[y*w*4:(y+1)*w*4], full.Pix[(y+top)*full.Stride+left*4:]) // Straight RGBA.
	}
	return bmp
}

// logoHidden is the part of the logo that would vanish on black or on white.
func logoHidden(logo *gameBitmap, light bool) float64 {
	base := 5.0
	if light {
		base = 252
	}
	lost, total := 0.0, 0.0
	for i := 0; i < len(logo.pixels); i += 4 {
		p := logo.pixels[i : i+4]
		total += float64(p[3])
		if math.Abs(0.3*float64(p[0])+0.59*float64(p[1])+0.11*float64(p[2])-base) < 75 {
			lost += float64(p[3])
		}
	}
	return lost / math.Max(1, total)
}

// logoShade chooses what goes behind the logo, which always keeps its own
// colours: the shade of the theme, or the opposite one if it reads better.
func logoShade(logo *gameBitmap, light bool) (shade, readable bool) {
	own, other := logoHidden(logo, light), logoHidden(logo, !light)
	if own >= 0.4 && other < own {
		light, own = !light, other
	}
	return light, own < 0.6
}

// logoSize gives wide and square logos a similar presence.
func logoSize(w, h, maxWidth, maxHeight int) (int, int) {
	scale := math.Sqrt(float64(maxWidth) * float64(maxHeight) * 0.5 / float64(w*h))
	scale = math.Min(scale, math.Min(float64(maxWidth)/float64(w), float64(maxHeight)/float64(h)))
	return max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
}

type logoKey struct {
	version uint64
	w       int
	light   bool
}

var detailLogo struct {
	surface *glassSurface
	key     logoKey
	light   bool // Shade that goes behind it.
}

// detailLogoSurface returns the logo ready to be blended, already reduced by
// averaging: AlphaBlend alone would leave jagged letters.
func detailLogoSurface(source *gameBitmap, maxWidth, maxHeight int) (*glassSurface, bool) {
	w, h := logoSize(source.width, source.height, maxWidth, maxHeight)
	key := logoKey{source.version, w, vaultPrefs.Light}
	if detailLogo.key == key {
		return detailLogo.surface, detailLogo.light
	}
	detailLogo.surface.close()
	detailLogo.surface, detailLogo.key = nil, key
	light, readable := logoShade(source, vaultPrefs.Light)
	detailLogo.light = light
	if !readable {
		return nil, light
	}
	pixels := make([]byte, w*h*4)
	const sub = 4
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum [4]int
			for s := 0; s < sub*sub; s++ {
				sx := (x*sub + s%sub) * source.width / (w * sub)
				sy := (y*sub + s/sub) * source.height / (h * sub)
				p := source.pixels[(sy*source.width+sx)*4:]
				a := int(p[3])
				sum[0] += int(p[2]) * a
				sum[1] += int(p[1]) * a
				sum[2] += int(p[0]) * a
				sum[3] += a
			}
			i := (y*w + x) * 4
			for k := 0; k < 3; k++ {
				pixels[i+k] = byte(sum[k] / (255 * sub * sub))
			}
			pixels[i+3] = byte(sum[3] / (sub * sub))
		}
	}
	detailLogo.surface = makeGlassSurface(w, h, pixels)
	return detailLogo.surface, light
}

// ---- Backdrop -------------------------------------------------------------

type backdropKey struct {
	version uint64
	w, h    int
	reach   int
	light   bool
	panel   uintptr
}

var detailBackdrop struct {
	surface *glassSurface
	key     backdropKey
}

func detailArt(g gameFolder) shelfArt {
	return gameShelfArt(groupedFolder{gameFolder: g, Variants: []gameFolder{g}})
}

// detailBackdropArt prefers the wide artwork without a logo, then a capture:
// a small store header would look blurred across the window.
func detailBackdropArt(g gameFolder, m gameMetadata, w int) *gameBitmap {
	art := detailArt(g)
	if art.Large != "" && w > 1300 {
		if picture := loadDetailPicture(art.Large, true); picture.bmp != nil {
			return picture.bmp
		} else if !picture.done {
			return nil
		}
	}
	candidates := []string{art.Hero}
	if len(m.Screenshots) > 0 {
		candidates = append(candidates, m.Screenshots[0])
	}
	for _, target := range append(candidates, art.Wide, m.Cover, gameCover(g)) {
		if target == "" {
			continue
		}
		if bmp := getArtwork(target); bmp != nil {
			return bmp
		}
		if !artworkFailed(target) {
			return nil // Wait for the best one instead of showing several in a row.
		}
	}
	return nil
}

// scaleBand stretches a band of the picture over the whole surface. GDI only
// averages well when reducing; enlarging needs interpolation to stay smooth.
func scaleBand(s *glassSurface, bmp *gameBitmap, sx, sy, sw, sh int) {
	if sw >= s.width {
		header := glassBitmapInfo{Size: 40, Width: int32(bmp.width), Height: -int32(bmp.height), Planes: 1, BitCount: 32}
		pSetStretchBltMode.Call(s.dc, 4)
		pStretchDIBits.Call(s.dc, 0, 0, uintptr(s.width), uintptr(s.height), uintptr(sx), uintptr(sy), uintptr(sw), uintptr(sh),
			uintptr(unsafe.Pointer(&bmp.pixels[0])), uintptr(unsafe.Pointer(&header)), 0, srccopy)
		pGdiFlush.Call()
		return
	}
	pixels := unsafe.Slice((*byte)(unsafe.Pointer(s.bits)), s.width*s.height*4)
	for y := 0; y < s.height; y++ {
		fy := math.Max(0, (float64(y)+0.5)*float64(sh)/float64(s.height)-0.5)
		y0 := int(fy)
		upper := bmp.pixels[(sy+y0)*bmp.width*4:]
		lower := bmp.pixels[(sy+min(y0+1, sh-1))*bmp.width*4:]
		for x := 0; x < s.width; x++ {
			fx := math.Max(0, (float64(x)+0.5)*float64(sw)/float64(s.width)-0.5)
			x0 := int(fx)
			l, r, o := (sx+x0)*4, (sx+min(x0+1, sw-1))*4, (y*s.width+x)*4
			for k := 0; k < 3; k++ {
				pixels[o+k] = mixArtworkChannel(upper[l+k], upper[r+k], lower[l+k], lower[r+k], fx-float64(x0), fy-float64(y0))
			}
		}
	}
}

func backdropFocus(bmp *gameBitmap, band int) int {
	const columns, rows = 240, 60
	if band >= bmp.width {
		return 0
	}
	at := func(cx, ry int) []byte {
		x, y := (cx*2+1)*bmp.width/(columns*2), (ry*2+1)*bmp.height*85/(rows*200)
		return bmp.pixels[(y*bmp.width+x)*4:]
	}
	var mean [3]float64
	for i := 0; i < columns*rows; i++ {
		for k, v := range at(i%columns, i/columns)[:3] {
			mean[k] += float64(v) / (columns * rows)
		}
	}
	var weight [columns]float64
	for x := range weight {
		for y := 0; y < rows; y++ {
			p := at(x, y)
			near := at(max(0, x-1), y)
			for k := range mean {
				weight[x] += math.Abs(float64(p[k])-mean[k]) + math.Abs(float64(p[k])-float64(near[k]))
			}
		}
		weight[x] *= weight[x] // A figure matters more than a busy background.
	}
	wide := max(1, columns*band/bmp.width)
	best, bestScore := 0, -1.0
	for left := 0; left <= columns-wide; left++ {
		score := 0.0
		for i := 0; i < wide; i++ {
			t := (float64(i) + 0.5) / float64(wide)
			score += weight[left+i] * (0.25 + 0.75*smoothstep(t/0.55)) * (1 - 0.85*smoothstep((t-0.78)/0.22))
		}
		if score > bestScore {
			best, bestScore = left, score
		}
	}
	return min(bmp.width-band, best*bmp.width/columns)
}

// drawDetailBanner shows the artwork, with its own colours, at the top of the
// side panel. The corner of the name is shaded in black or white and the end
// melts into the panel.
func drawDetailBanner(hdc uintptr, bmp *gameBitmap, left, w, h, reach int, light bool, scroll int) {
	if bmp == nil || scroll >= h || w < 1 || h < 1 {
		return
	}
	key := backdropKey{bmp.version, w, h, reach, light, cPanel}
	if detailBackdrop.surface == nil || detailBackdrop.key != key {
		s := makeGlassSurface(w, h, nil)
		if s == nil {
			return
		}
		sx, sy, sw, sh := 0, 0, bmp.width, bmp.width*h/w
		if sh > bmp.height {
			sw, sh = max(1, bmp.height*w/h), bmp.height
			sx = backdropFocus(bmp, sw)
		} else {
			sh = max(1, sh)
			sy = (bmp.height - sh) * 35 / 100
		}
		scaleBand(s, bmp, sx, sy, sw, sh)
		pixels := unsafe.Slice((*byte)(unsafe.Pointer(s.bits)), w*h*4)
		base := [3]float64{12, 7, 5} // BGR
		if light {
			base = [3]float64{255, 255, 255}
		}
		panel := [3]float64{float64(cPanel >> 16 & 255), float64(cPanel >> 8 & 255), float64(cPanel & 255)}
		for y := 0; y < h; y++ {
			dy := float64(y) / float64(h)
			end := smoothstep((float64(y+1)/float64(h) - 0.6) / 0.4)
			for x := 0; x < w; x++ {
				i := (y*w + x) * 4
				corner := 0.0
				if d := math.Hypot(float64(x)/float64(reach), dy); d < 1 {
					corner = 0.94 * smoothstep((1-d)/0.6)
				}
				if corner > 0 || end > 0 {
					noise := float64((x*7+y*13)&15) / 16 * (1 - end) // Avoids visible steps.
					for k := 0; k < 3; k++ {
						value := base[k]*corner + float64(pixels[i+k])*(1-corner)
						pixels[i+k] = byte(math.Min(255, panel[k]*end+value*(1-end)+noise))
					}
				}
				pixels[i+3] = 255
			}
		}
		detailBackdrop.surface.close()
		detailBackdrop.surface, detailBackdrop.key = s, key
	}
	glassBlend(hdc, rect{int32(left), int32(-scroll), int32(left + w), int32(h - scroll)}, detailBackdrop.surface, 255)
}

// ---- Main capture ---------------------------------------------------------

var detailCapture struct {
	surface *glassSurface
	key     backdropKey
}

// drawDetailCapture fills the frame with the capture, smooth at any size: GDI
// would show the square pixels of a picture smaller than the frame.
func drawDetailCapture(hdc uintptr, r rect, target string, whole bool, radius int32) bool {
	bmp := getArtwork(target)
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if bmp == nil || w < 1 || h < 1 {
		return false
	}
	sx, sy, sw, sh := 0, 0, bmp.width, bmp.height
	if whole {
		if width := h * sw / sh; width < w {
			r.Left += int32((w - width) / 2)
			w = max(1, width)
		} else {
			height := w * sh / sw
			r.Top += int32((h - height) / 2)
			h = max(1, height)
		}
		r.Right, r.Bottom = r.Left+int32(w), r.Top+int32(h)
	} else if sw*h > sh*w {
		sw = max(1, sh*w/h)
		sx = (bmp.width - sw) / 2
	} else {
		sh = max(1, sw*h/w)
		sy = (bmp.height - sh) / 2
	}
	key := backdropKey{version: bmp.version, w: w, h: h, reach: int(radius)}
	if detailCapture.surface == nil || detailCapture.key != key {
		s := makeGlassSurface(w, h, nil)
		if s == nil {
			return false
		}
		scaleBand(s, bmp, sx, sy, sw, sh)
		maskRoundedSurface(s, radius)
		detailCapture.surface.close()
		detailCapture.surface, detailCapture.key = s, key
	}
	blendRoundedSurface(hdc, r, detailCapture.surface)
	return true
}

func disposeDetailArt() {
	detailBackdrop.surface.close()
	detailBackdrop.surface = nil
	detailCapture.surface.close()
	detailCapture.surface = nil
	detailLogo.surface.close()
	detailLogo.surface, detailLogo.key = nil, logoKey{}
}

// shortDescription ends in a whole sentence when there is one.
func shortDescription(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	for i := limit - 1; i > limit*4/10; i-- {
		if strings.ContainsRune(".!?", runes[i]) && runes[i+1] == ' ' && runes[i-1] != '.' {
			return string(runes[:i+1])
		}
	}
	short := string(runes[:limit])
	if cut := strings.LastIndex(short, " "); cut > 0 {
		short = short[:cut]
	}
	return strings.TrimRight(short, " ,;:.") + "…"
}

// Some descriptions strike letters through with combining characters.
var plainDescription = strings.NewReplacer("\u0335", "", "\u0336", "", "\u0337", "", "\u0338", "")

// ---- Facts under the buttons ----------------------------------------------

type detailFact struct{ label, value string }

func lastPlayedLabel(played, now time.Time) string {
	day := func(t time.Time) time.Time { y, m, d := t.Date(); return time.Date(y, m, d, 12, 0, 0, 0, time.UTC) }
	switch days := int(day(now).Sub(day(played)).Hours() / 24); {
	case days <= 0:
		return "Hoy"
	case days == 1:
		return "Ayer"
	case days < 7:
		return "Esta semana"
	}
	return played.Format("02/01/2006")
}

// gamePlayFacts go under the buttons and gameInfoFacts close the panel.
func gamePlayFacts(g gameFolder, now time.Time) []detailFact {
	group := groupedFolder{gameFolder: g, Variants: []gameFolder{g}}
	facts := []detailFact{{"Estado", gameDetailState(g)}}
	if minutes, known := groupedGamePlaytime(group); known && minutes >= 1 {
		facts = append(facts, detailFact{"Jugado", strings.TrimPrefix(gamePlaytimeLabel(minutes, true), "Tiempo de juego · ")})
	}
	if last := groupedGameLastPlayed(group); last > 0 {
		facts = append(facts, detailFact{"Última vez", lastPlayedLabel(time.Unix(0, last), now)})
	}
	return facts
}

func gameInfoFacts(g gameFolder, m gameMetadata) []detailFact {
	var facts []detailFact
	for _, fact := range []detailFact{
		{"Plataforma", providerLabel(g.Source)}, {"Géneros", strings.Join(m.Genres[:min(4, len(m.Genres))], ", ")},
		{"Desarrollador", m.Developer}, {"Lanzamiento", m.Release},
	} {
		if fact.value != "" {
			facts = append(facts, fact)
		}
	}
	return facts
}

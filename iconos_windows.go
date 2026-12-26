//go:build windows

package main

import (
	"hash/fnv"
	"math"
	"strings"
	"time"
	"unsafe"
)

// ---- Interface icons ------------------------------------------------------

type iconKey struct {
	kind  string
	size  int
	color uintptr
}

var iconSurfaces = map[iconKey]*glassSurface{}

func segmentDistance(x, y, x0, y0, x1, y1 float64) float64 {
	dx, dy := x1-x0, y1-y0
	t := math.Max(0, math.Min(1, ((x-x0)*dx+(y-y0)*dy)/(dx*dx+dy*dy)))
	return math.Hypot(x-x0-t*dx, y-y0-t*dy)
}

// iconCovers tells whether a point of the -1..1 square belongs to the icon.
func iconCovers(kind string, x, y float64) bool {
	const pen = 0.1
	line := func(points ...float64) bool {
		for i := 0; i+3 < len(points); i += 2 {
			if segmentDistance(x, y, points[i], points[i+1], points[i+2], points[i+3]) <= pen {
				return true
			}
		}
		return false
	}
	switch kind {
	case "grid":
		const half, corner = 0.32, 0.12
		dx, dy := math.Abs(math.Abs(x)-0.42)-half+corner, math.Abs(math.Abs(y)-0.42)-half+corner
		return math.Hypot(math.Max(dx, 0), math.Max(dy, 0)) <= corner && dx <= corner && dy <= corner
	case "download":
		return line(0, -0.78, 0, 0.26) || line(-0.4, -0.12, 0, 0.28, 0.4, -0.12) || line(-0.72, 0.36, -0.72, 0.74, 0.72, 0.74, 0.72, 0.36)
	case "search":
		return math.Abs(math.Hypot(x+0.14, y+0.14)-0.52) <= pen || line(0.26, 0.26, 0.74, 0.74)
	case "more":
		return math.Hypot(math.Abs(math.Abs(x)-0.29)-0.29, y) <= 0.15
	}
	return false
}

// drawIcon paints a line icon centred in r. Surfaces are kept per size and
// colour, so painting it again is a single blend.
func drawIcon(hdc uintptr, r rect, kind string, size int, color uintptr) {
	key := iconKey{kind, size, color}
	s := iconSurfaces[key]
	if s == nil {
		pixels := make([]byte, size*size*4)
		half := float64(size) / 2
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				inside := 0
				for sub := 0; sub < 16; sub++ {
					px := (float64(x)+(float64(sub%4)+0.5)/4)/half - 1
					py := (float64(y)+(float64(sub/4)+0.5)/4)/half - 1
					if iconCovers(kind, px, py) {
						inside++
					}
				}
				a := uintptr(inside * 255 / 16)
				i := (y*size + x) * 4
				pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte((color>>16&255)*a/255), byte((color>>8&255)*a/255), byte((color&255)*a/255), byte(a)
			}
		}
		if s = makeGlassSurface(size, size, pixels); s == nil {
			return
		}
		if len(iconSurfaces) >= 96 {
			for old, surface := range iconSurfaces {
				surface.close()
				delete(iconSurfaces, old)
				break
			}
		}
		iconSurfaces[key] = s
	}
	x, y := (r.Left+r.Right-int32(size))/2, (r.Top+r.Bottom-int32(size))/2
	glassBlend(hdc, rect{x, y, x + int32(size), y + int32(size)}, s, 255)
}

// ---- Colours taken from the game ------------------------------------------

func hsvColor(hue, sat, value float64) (r, g, b float64) {
	at := func(n float64) float64 {
		k := math.Mod(n+hue*6, 6)
		return 255 * value * (1 - sat*math.Max(0, math.Min(1, math.Min(k, 4-k))))
	}
	return at(5), at(3), at(1)
}

type accentKey struct {
	version uint64
	light   bool
}

var accentColors = map[accentKey]uintptr{}

// artworkAccent returns the most characteristic colour of a cover, adjusted so
// a progress bar always stands out from its track.
func artworkAccent(bmp *gameBitmap) uintptr {
	if bmp == nil {
		return cAccent
	}
	key := accentKey{bmp.version, vaultPrefs.Light}
	if color, ok := accentColors[key]; ok {
		return color
	}
	const bins = 24
	var weight, saturation [bins]float64
	total, samples := 0.0, 0
	step := max(1, bmp.width*bmp.height/6000)
	for p := 0; p < bmp.width*bmp.height; p += step {
		b, g, r := float64(bmp.pixels[p*4]), float64(bmp.pixels[p*4+1]), float64(bmp.pixels[p*4+2])
		high, low := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
		samples++
		if high < 50 || (high-low)/high < 0.25 {
			continue
		}
		hue := 0.0
		switch high {
		case r:
			hue = math.Mod((g-b)/(high-low)+6, 6)
		case g:
			hue = (b-r)/(high-low) + 2
		default:
			hue = (r-g)/(high-low) + 4
		}
		bin := int(hue*bins/6) % bins
		score := (high - low) / 255
		weight[bin] += score
		saturation[bin] += score * (high - low) / high
		total += score
	}
	color := cAccent
	if total > float64(samples)*0.01 {
		best, bestScore := 0, -1.0
		for i := range weight {
			if score := weight[i] + 0.5*(weight[(i+1)%bins]+weight[(i+bins-1)%bins]); score > bestScore {
				best, bestScore = i, score
			}
		}
		sat := 0.7
		if weight[best] > 0 {
			sat = math.Max(0.5, math.Min(0.8, saturation[best]/weight[best]))
		}
		value := 1.0
		r, g, b := 0.0, 0.0, 0.0
		for i := 0; i < 20; i++ {
			r, g, b = hsvColor((float64(best)+0.5)/bins, sat, value)
			light := 0.3*r + 0.59*g + 0.11*b
			if !vaultPrefs.Light && light < 125 {
				sat -= 0.05
			} else if vaultPrefs.Light && light > 135 {
				value -= 0.05
			} else {
				break
			}
		}
		color = rgb(byte(r), byte(g), byte(b))
	}
	if len(accentColors) > 256 {
		accentColors = map[accentKey]uintptr{}
	}
	accentColors[key] = color
	return color
}

func coverAccent(cover string) uintptr {
	if cover == "" {
		return cAccent
	}
	return artworkAccent(getArtwork(cover))
}

// ---- Covers for games without a picture -----------------------------------

func artworkFailed(target string) bool {
	artwork.Lock()
	defer artwork.Unlock()
	return !artwork.failed[target].IsZero()
}

// drawPlaceholderCover paints a gradient that is always the same for a game.
// The title is only added when there is no picture to wait for.
func drawPlaceholderCover(hdc uintptr, r rect, name, source string, titled bool) {
	hash := fnv.New32a()
	hash.Write([]byte(normalizedGameTitle(name)))
	bucket := hash.Sum32() % 12
	key := "cover-" + string(rune('a'+bucket))
	tile := shadeTiles[key]
	if tile == nil {
		const n = 96
		pixels := make([]byte, n*n*4)
		hue := float64(bucket) / 12
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				t := (float64(x) + float64(y)*1.4) / (n * 2.4)
				red, green, blue := hsvColor(math.Mod(hue+0.09*t, 1), 0.62, 0.52-0.34*t)
				i := (y*n + x) * 4
				pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(blue), byte(green), byte(red), 255
			}
		}
		if tile = makeGlassSurface(n, n, pixels); tile == nil {
			fill(hdc, r, cPanel2)
			return
		}
		shadeTiles[key] = tile
	}
	glassBlend(hdc, r, tile, 255)
	w, h := r.Right-r.Left, r.Bottom-r.Top
	if !titled || w < 180 || h < 90 {
		size := min32(w, h) * 2 / 5
		x, y := (r.Left+r.Right-size)/2, (r.Top+r.Bottom-size)/2
		drawProviderIcon(hdc, rect{x, y, x + size, y + size}, source)
		return
	}
	lines := strings.Split(wrapCardTitle(hdc, name, int(w)-36, fontTitle), "\n")
	if len(lines) > 3 {
		lines = append(lines[:2], strings.Join(lines[2:], " "))
	}
	y := (r.Top + r.Bottom - int32(len(lines))*30) / 2
	for _, line := range lines {
		text(hdc, line, rect{r.Left + 18, y, r.Right - 18, y + 30}, fontTitle, rgb(255, 255, 255), dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
		y += 30
	}
}

// ---- Artwork without a logo -----------------------------------------------

type heroStrip struct {
	bmp  *gameBitmap
	used time.Time
}

// The artwork takes the lower part of a spine: filling its whole height would
// only show an unrecognisable detail.
const spineHeroHeight = 226

var heroStrips = map[string]heroStrip{}

// spineHero keeps only the band of the wide artwork that a spine shows. The
// full picture takes 5 MB, and a shelf needs twenty of them.
func spineHero(target string) *gameBitmap {
	if strip, ok := heroStrips[target]; ok {
		strip.used = time.Now()
		heroStrips[target] = strip
		return strip.bmp
	}
	full := getArtwork(target)
	if full == nil {
		return nil
	}
	w := min(full.width, full.height*150/spineHeroHeight)
	left := artworkFocus(full, w)
	bmp := &gameBitmap{version: full.version, width: w, height: full.height, pixels: make([]byte, w*full.height*4)}
	for y := 0; y < full.height; y++ {
		copy(bmp.pixels[y*w*4:(y+1)*w*4], full.pixels[(y*full.width+left)*4:])
	}
	bmp.frosted = makeFrostedBitmap(bmp)
	if len(heroStrips) >= 64 {
		oldest := ""
		for key, strip := range heroStrips {
			if oldest == "" || strip.used.Before(heroStrips[oldest].used) {
				oldest = key
			}
		}
		delete(heroStrips, oldest)
	}
	heroStrips[target] = heroStrip{bmp, time.Now()}
	return bmp
}

// ---- Backdrop of the game page --------------------------------------------

type backdropKey struct {
	version uint64
	w, h    int
}

var detailBackdrop struct {
	surface *glassSurface
	key     backdropKey
}

// drawDetailBackdrop spreads the artwork behind the title. It melts into the
// window at the left, under the text, and at the bottom.
func drawDetailBackdrop(hdc uintptr, bmp *gameBitmap, w, h, scroll int) {
	if bmp == nil || w <= 0 || scroll >= h {
		return
	}
	key := backdropKey{bmp.version, w, h}
	if detailBackdrop.surface == nil || detailBackdrop.key != key {
		s := makeGlassSurface(w, h, nil)
		if s == nil {
			return
		}
		sw, sh := bmp.width, bmp.width*h/w
		sx, sy := 0, (bmp.height-sh)/3
		if sh > bmp.height {
			sw, sh = bmp.height*w/h, bmp.height
			sx, sy = (bmp.width-sw)/2, 0
		}
		header := glassBitmapInfo{Size: 40, Width: int32(bmp.width), Height: -int32(bmp.height), Planes: 1, BitCount: 32}
		pSetStretchBltMode.Call(s.dc, 4)
		pStretchDIBits.Call(s.dc, 0, 0, uintptr(w), uintptr(h), uintptr(sx), uintptr(sy), uintptr(sw), uintptr(sh),
			uintptr(unsafe.Pointer(&bmp.pixels[0])), uintptr(unsafe.Pointer(&header)), 0, srccopy)
		pGdiFlush.Call()
		pixels := unsafe.Slice((*byte)(unsafe.Pointer(s.bits)), w*h*4)
		across := make([]float64, w)
		for x := range across {
			across[x] = 0.1 + 0.82*smoothstep((float64(x)/float64(w)-0.28)/0.46)
		}
		for y := 0; y < h; y++ {
			down := 255 * (1 - smoothstep((float64(y)/float64(h)-0.42)/0.58))
			for x := 0; x < w; x++ {
				a := int(across[x] * down)
				i := (y*w + x) * 4
				pixels[i] = byte(int(pixels[i]) * a / 255)
				pixels[i+1] = byte(int(pixels[i+1]) * a / 255)
				pixels[i+2] = byte(int(pixels[i+2]) * a / 255)
				pixels[i+3] = byte(a)
			}
		}
		detailBackdrop.surface.close()
		detailBackdrop.surface, detailBackdrop.key = s, key
	}
	glassBlend(hdc, rect{0, int32(-scroll), int32(w), int32(h - scroll)}, detailBackdrop.surface, 255)
}

func disposeIcons() {
	for _, s := range iconSurfaces {
		s.close()
	}
	iconSurfaces = map[iconKey]*glassSurface{}
	detailBackdrop.surface.close()
	detailBackdrop.surface = nil
}

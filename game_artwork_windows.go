//go:build windows

package main

import (
	"bytes"
	"context"
	_ "golang.org/x/image/webp"
	"image"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

type gameBitmap struct {
	version       uint64
	pixels        []byte
	width, height int
	used          time.Time
	frosted       *gameBitmap
}

var artworkVersion atomic.Uint64

const decodedArtworkBudget = 128 << 20

func mixArtworkChannel(a, b, c, d byte, fx, fy float64) byte {
	top := float64(a)*(1-fx) + float64(b)*fx
	bottom := float64(c)*(1-fx) + float64(d)*fx
	return byte(top*(1-fy) + bottom*fy + 0.5)
}

// artworkRows converts source rows to RGBA through the fast paths of
// image/draw. Reading every pixel through image.Image allocated four colours
// per output pixel. Bilinear sampling only needs two rows at a time.
type artworkRows struct {
	source image.Image
	rows   [2]*image.RGBA
	index  [2]int
}

func newArtworkRows(source image.Image) *artworkRows {
	width := source.Bounds().Dx()
	return &artworkRows{source: source, index: [2]int{-1, -1},
		rows: [2]*image.RGBA{image.NewRGBA(image.Rect(0, 0, width, 1)), image.NewRGBA(image.Rect(0, 0, width, 1))}}
}

// row returns row y; consecutive rows never share a buffer.
func (a *artworkRows) row(y int) []byte {
	slot := y & 1
	if a.index[slot] != y {
		origin := a.source.Bounds().Min
		draw.Draw(a.rows[slot], a.rows[slot].Rect, a.source, image.Pt(origin.X, origin.Y+y), draw.Src)
		a.index[slot] = y
	}
	return a.rows[slot].Pix
}
func bitmapBytes(b *gameBitmap) int {
	if b == nil {
		return 0
	}
	return len(b.pixels) + bitmapBytes(b.frosted)
}

func bitmapVersion(b *gameBitmap) uint64 {
	if b == nil {
		return 0
	}
	return b.version
}

var artwork = struct {
	sync.Mutex
	images  map[string]*gameBitmap
	pending map[string]bool
	failed  map[string]time.Time
}{images: map[string]*gameBitmap{}, pending: map[string]bool{}, failed: map[string]time.Time{}}
var artworkSlots = make(chan struct{}, 3)
var pStretchDIBits = gdi32.NewProc("StretchDIBits")
var pSetStretchBltMode = gdi32.NewProc("SetStretchBltMode")

func allowedArtwork(target string) bool {
	u, e := url.Parse(target)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(host); ip != nil || host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".test") || strings.HasSuffix(host, ".invalid") {
		return false
	}
	for _, domain := range []string{"steamstatic.com", "steamcdn-a.akamaihd.net", "epicgames.com", "unrealengine.com", "ubisoft.com", "ubi.com", "ea.com", "gjcdn.net"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	// Generic public HTTPS CDNs are allowed as a final Google Images fallback.
	return strings.Contains(host, ".")
}
func decodeArtwork(raw []byte) *gameBitmap {
	bmp := decodeArtworkSized(raw, 1920, 1200)
	if bmp != nil {
		bmp.frosted = makeFrostedBitmap(bmp)
	}
	return bmp
}

func decodeArtworkSized(raw []byte, maxWidth, maxHeight int) *gameBitmap {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 32000000 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	// Retain enough source detail for full-screen game pages and high-DPI
	// displays. The former 960x600 nearest-neighbour reduction made every large
	// cover/gallery image visibly soft or jagged when stretched by GDI.
	scale := 1.0
	if cfg.Width > maxWidth {
		widthScale := float64(maxWidth) / float64(cfg.Width)
		if widthScale < scale {
			scale = widthScale
		}
	}
	if cfg.Height > maxHeight {
		heightScale := float64(maxHeight) / float64(cfg.Height)
		if heightScale < scale {
			scale = heightScale
		}
	}
	w := max(1, int(float64(cfg.Width)*scale+0.5))
	h := max(1, int(float64(cfg.Height)*scale+0.5))
	if w < 1 || h < 1 {
		return nil
	}
	bmp := &gameBitmap{width: w, height: h, pixels: make([]byte, w*h*4), used: time.Now()}
	rows := newArtworkRows(img)
	columns := make([]struct {
		left, right int
		fraction    float64
	}, w)
	for x := range columns {
		sx := math.Max(0, (float64(x)+0.5)*float64(cfg.Width)/float64(w)-0.5)
		left := int(sx)
		columns[x].left, columns[x].right = left*4, min(left+1, cfg.Width-1)*4
		columns[x].fraction = sx - float64(left)
	}
	// Bilinear resampling avoids the blocky nearest-neighbour artifacts that
	// were especially noticeable on box art with text and fine line work.
	for y := 0; y < h; y++ {
		sy := math.Max(0, (float64(y)+0.5)*float64(cfg.Height)/float64(h)-0.5)
		y0 := int(sy)
		fy := sy - float64(y0)
		upper := rows.row(y0)
		lower := upper
		if y0+1 < cfg.Height {
			lower = rows.row(y0 + 1)
		}
		out := bmp.pixels[y*w*4 : (y+1)*w*4]
		for x, column := range columns {
			l, r, fx := column.left, column.right, column.fraction
			off := x * 4
			out[off] = mixArtworkChannel(upper[l+2], upper[r+2], lower[l+2], lower[r+2], fx, fy)
			out[off+1] = mixArtworkChannel(upper[l+1], upper[r+1], lower[l+1], lower[r+1], fx, fy)
			out[off+2] = mixArtworkChannel(upper[l], upper[r], lower[l], lower[r], fx, fy)
			out[off+3] = 0xff
		}
	}
	bmp = trimArtworkBlackBars(bmp)
	bmp.version = artworkVersion.Add(1)
	return bmp
}

// Remove near-black or near-white padding embedded in artwork. The source
// must have real image pixels inside the padding; all-white/black key art is
// left intact. This runs once during decoding, never during a paint frame.
func trimArtworkBlackBars(bmp *gameBitmap) *gameBitmap {
	if bmp == nil || bmp.width < 20 || bmp.height < 20 {
		return bmp
	}
	w, h := bmp.width, bmp.height
	isBlank := func(x, y int, white bool) bool {
		i := (y*w + x) * 4
		if white {
			return bmp.pixels[i] > 247 && bmp.pixels[i+1] > 247 && bmp.pixels[i+2] > 247
		}
		return bmp.pixels[i] < 12 && bmp.pixels[i+1] < 12 && bmp.pixels[i+2] < 12
	}
	blankColumn := func(x int, white bool) bool {
		count := 0
		for y := 0; y < h; y++ {
			if isBlank(x, y, white) {
				count++
			}
		}
		return count*100 >= h*98
	}
	blankRow := func(y int, white bool) bool {
		count := 0
		for x := 0; x < w; x++ {
			if isBlank(x, y, white) {
				count++
			}
		}
		return count*100 >= w*98
	}
	leftWhite, rightWhite := blankColumn(0, true), blankColumn(w-1, true)
	topWhite, bottomWhite := blankRow(0, true), blankRow(h-1, true)
	left, right := 0, w
	for left < w/5 && blankColumn(left, leftWhite) {
		left++
	}
	for right > w-w/5 && blankColumn(right-1, rightWhite) {
		right--
	}
	top, bottom := 0, h
	for top < h/5 && blankRow(top, topWhite) {
		top++
	}
	for bottom > h-h/5 && blankRow(bottom-1, bottomWhite) {
		bottom--
	}
	if left >= w/5 || w-right >= w/5 || top >= h/5 || h-bottom >= h/5 {
		return bmp
	}
	if left == 0 && right == w && top == 0 && bottom == h {
		return bmp
	}
	nw, nh := right-left, bottom-top
	out := &gameBitmap{width: nw, height: nh, pixels: make([]byte, nw*nh*4), used: bmp.used}
	for y := 0; y < nh; y++ {
		copy(out.pixels[y*nw*4:(y+1)*nw*4], bmp.pixels[((y+top)*w+left)*4:((y+top)*w+right)*4])
	}
	return out
}
func getArtwork(target string) *gameBitmap {
	artwork.Lock()
	if bmp := artwork.images[target]; bmp != nil {
		bmp.used = time.Now()
		artwork.Unlock()
		return bmp
	}
	if artwork.pending[target] || time.Since(artwork.failed[target]) < 5*time.Minute {
		artwork.Unlock()
		return nil
	}
	if !allowedArtwork(target) {
		artwork.Unlock()
		return nil
	}
	select {
	case artworkSlots <- struct{}{}:
	default:
		artwork.Unlock()
		return nil
	}
	artwork.pending[target] = true
	artwork.Unlock()
	go func() {
		defer func() {
			<-artworkSlots
			artwork.Lock()
			delete(artwork.pending, target)
			artwork.Unlock()
			pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
		}()
		path := catalogPath(target, "img")
		raw := bundledCoverBytes(target)
		if len(raw) == 0 {
			if fi, err := os.Stat(path); err == nil && fi.Size() <= 4<<20 {
				raw, _ = os.ReadFile(path)
			}
		}
		bmp := decodeArtwork(raw)
		if bmp == nil {
			for _, address := range append([]string{target}, smallerAddresses(target)...) {
				ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
				b, e := catalogReadRetry(ctx, address)
				cancel()
				if e != nil {
					continue
				}
				if bmp = decodeArtwork(b); bmp != nil {
					if writeArtworkCache(path, b) == nil {
						scheduleArtworkCleanup(filepath.Dir(path), len(b))
					}
					break
				}
			}
		}
		artwork.Lock()
		defer artwork.Unlock()
		if bmp == nil {
			artwork.failed[target] = time.Now()
			if len(artwork.failed) > 512 {
				for k, at := range artwork.failed {
					if time.Since(at) >= 5*time.Minute {
						delete(artwork.failed, k)
					}
				}
			}
			return
		}
		total := bitmapBytes(bmp)
		for _, cached := range artwork.images {
			total += bitmapBytes(cached)
		}
		for len(artwork.images) >= 160 || (total > decodedArtworkBudget && len(artwork.images) > 0) {
			oldest := ""
			var at time.Time
			for key, img := range artwork.images {
				if oldest == "" || img.used.Before(at) {
					oldest, at = key, img.used
				}
			}
			total -= bitmapBytes(artwork.images[oldest])
			delete(artwork.images, oldest)
		}
		artwork.images[target] = bmp
		delete(artwork.failed, target)
	}()
	return nil
}
func drawArtwork(hdc uintptr, r rect, target string, contain bool) bool {
	return drawArtworkMode(hdc, r, target, contain, false)
}
func drawArtworkMode(hdc uintptr, r rect, target string, contain, stretch bool) bool {
	bmp := getArtwork(target)
	if bmp == nil {
		return false
	}
	dw, dh := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if dw <= 0 || dh <= 0 {
		return false
	}
	sx, sy, sw, sh := 0, 0, bmp.width, bmp.height
	if contain {
		width := dw
		height := width * sh / sw
		if height > dh {
			height = dh
			width = height * sw / sh
		}
		r.Left += int32((dw - width) / 2)
		r.Top += int32((dh - height) / 2)
		dw, dh = width, height
	} else if !stretch && sw*dh > sh*dw {
		sw = sh * dw / dh
		sx = (bmp.width - sw) / 2
	} else if !stretch {
		sh = sw * dh / dw
		sy = (bmp.height - sh) / 2
	}
	header := struct {
		Size                   uint32
		Width, Height          int32
		Planes, BitCount       uint16
		Compression, SizeImage uint32
		XPels, YPels           int32
		Used, Important        uint32
	}{Size: 40, Width: int32(bmp.width), Height: -int32(bmp.height), Planes: 1, BitCount: 32}
	pSetStretchBltMode.Call(hdc, 4)
	pStretchDIBits.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(dw), uintptr(dh), uintptr(sx), uintptr(sy), uintptr(sw), uintptr(sh), uintptr(unsafe.Pointer(&bmp.pixels[0])), uintptr(unsafe.Pointer(&header)), 0, srccopy)
	return true
}

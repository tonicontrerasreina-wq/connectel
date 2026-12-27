//go:build windows

package main

import (
	"math"
	"syscall"
	"time"
	"unsafe"
)

// A card under the pointer grows like a zoom. It is painted at twice its size,
// with every letter where it stands at rest, and that single picture is
// reduced to the size of each frame. Text, artwork and buttons therefore move
// together, without jumps from one pixel to the next.

const (
	cardHoverGrowth = 0.06
	cardZoomDetail  = 2
)

var cardZoom struct {
	work    *glassSurface // The card at cardZoomDetail times its size.
	out     *glassSurface // The card at the size of this frame.
	dc      uintptr       // Not zero while something is painted in work.
	x, y    int32         // Corner of the card on the screen.
	measure uintptr       // Measures text at its usual size.
	fonts   map[uintptr]uintptr
	rows    []uint64
}

// paintingCardButtons: the buttons belong to a card, which already grows.
var paintingCardButtons bool

var (
	pSetGraphicsMode  = gdi32.NewProc("SetGraphicsMode")
	pSetWorld         = gdi32.NewProc("SetWorldTransform")
	pSetTextAlign     = gdi32.NewProc("SetTextAlign")
	pExtTextOut       = gdi32.NewProc("ExtTextOutW")
	pTextExtents      = gdi32.NewProc("GetTextExtentExPointW")
	pTextMetrics      = gdi32.NewProc("GetTextMetricsW")
	pGetObject        = gdi32.NewProc("GetObjectW")
	pCreateFontObject = gdi32.NewProc("CreateFontIndirectW")
	pCardStretch      = gdi32.NewProc("StretchBlt")
)

func disposeCardZoom() {
	z := &cardZoom
	z.work.close()
	z.out.close()
	for _, font := range z.fonts {
		pDeleteObject.Call(font)
	}
	if z.measure != 0 {
		pDeleteDC.Call(z.measure)
	}
	z.work, z.out, z.fonts, z.measure = nil, nil, nil, 0
}

// zoomScale is how many pixels a unit has in this surface.
func zoomScale(hdc uintptr) int {
	if hdc != 0 && hdc == cardZoom.dc {
		return cardZoomDetail
	}
	return 1
}

// measureDC gives the surface where text has its usual size.
func measureDC(hdc uintptr) uintptr {
	if zoomScale(hdc) == 1 {
		return hdc
	}
	if cardZoom.measure == 0 {
		cardZoom.measure, _, _ = pCreateCompatibleDC.Call(0)
	}
	return cardZoom.measure
}

// paintEnlarged runs paint with screen coordinates over the enlarged card.
func paintEnlarged(bounds rect, paint func(dc uintptr)) {
	z := &cardZoom
	saved, _, _ := pSaveDC.Call(z.work.dc)
	pSetGraphicsMode.Call(z.work.dc, 2)
	world := [6]float32{cardZoomDetail, 0, 0, cardZoomDetail, float32(-bounds.Left * cardZoomDetail), float32(-bounds.Top * cardZoomDetail)}
	pSetWorld.Call(z.work.dc, uintptr(unsafe.Pointer(&world)))
	z.dc, z.x, z.y = z.work.dc, bounds.Left, bounds.Top
	paint(z.dc)
	z.dc = 0
	pRestoreDC.Call(z.work.dc, saved)
}

// cardZoomLevel goes from 0 at rest to 1 under the pointer.
func cardZoomLevel(game gameFolder, bounds rect) float64 {
	if sortMenuCoversPointer() {
		return 0
	}
	level := cardHoverValue(catalogKey(game), inRect(int(glassMouse.X), int(glassMouse.Y), bounds))
	if _, animations := wheelPreferences(0); !animations {
		return 0
	}
	return level
}

// cardArtworkReady: painting the card now would give the same cover it shows.
func cardArtworkReady(entry staticGameCard, game groupedFolder, w int) bool {
	return groupedCardCover(game, w-4, 138) == entry.url && bitmapVersion(getArtwork(entry.url)) == entry.cover
}

// drawZoomedCard paints a growing card and tells whether it could.
func drawZoomedCard(hdc uintptr, r rect, game groupedFolder, level float64, buttons func(dc uintptr)) bool {
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	entry, ok := preparedGameCard(w, h, game)
	if !ok {
		return false
	}
	const s = cardZoomDetail
	z := &cardZoom
	if !prepareZoom(w, h) {
		return false
	}
	// The picture may have left the memory after the card was painted. Painting
	// the card again would lose its cover, so the finished one is enlarged.
	kept := entry.big == nil && entry.cover != 0 && !cardArtworkReady(entry, game, w)
	if entry.big == nil && !kept {
		big := makeGlassSurface(w*s, h*s, nil)
		if big == nil {
			return false
		}
		local := rect{0, 0, int32(w), int32(h)}
		paintingStaticCard = true
		paintEnlarged(local, func(dc uintptr) {
			fill(dc, local, cBG)
			drawGameFolderCard(dc, local, game)
		})
		paintingStaticCard = false
		pBitBlt.Call(big.dc, 0, 0, uintptr(w*s), uintptr(h*s), z.work.dc, 0, 0, srccopy)
		entry.big = big
		staticGameCards[catalogKey(game.gameFolder)] = entry
	}
	if kept {
		pSetStretchBltMode.Call(z.work.dc, 4)
		pCardStretch.Call(z.work.dc, 0, 0, uintptr(w*s), uintptr(h*s), entry.surface.dc, 0, 0, uintptr(w), uintptr(h), srccopy)
	} else {
		pBitBlt.Call(z.work.dc, 0, 0, uintptr(w*s), uintptr(h*s), entry.big.dc, 0, 0, srccopy)
	}
	paintEnlarged(r, func(dc uintptr) {
		strokeRound(dc, r, glassMix(cLine, cText, 0.12+0.25*cachedHoverLevel(level)), 1, 24)
		paintingCardButtons = true
		buttons(dc)
		paintingCardButtons = false
	})
	maskRoundedSurface(z.work, 24*s)

	scale := 1 + cardHoverGrowth*level
	width, height := float64(w)*scale, float64(h)*scale
	left, top := float64(r.Left)-(width-float64(w))/2, float64(r.Top)-(height-float64(h))/2
	return drawReduced(hdc, z.work, left, top, width, height)
}

// prepareZoom leaves work ready for a card of this size.
func prepareZoom(w, h int) bool {
	const s = cardZoomDetail
	z := &cardZoom
	if z.work == nil || z.work.width != w*s || z.work.height != h*s {
		z.work.close()
		z.work = makeGlassSurface(w*s, h*s, nil)
	}
	return z.work != nil
}

// drawReduced shows a whole picture at any position and size, also between pixels.
func drawReduced(hdc uintptr, picture *glassSurface, left, top, width, height float64) bool {
	z := &cardZoom
	x, y := math.Floor(left), math.Floor(top)
	cols, rows := int(math.Ceil(left+width)-x), int(math.Ceil(top+height)-y)
	if z.out == nil || z.out.width < cols || z.out.height < rows {
		wide, tall := cols+16, rows+16
		if z.out != nil {
			wide, tall = max(wide, z.out.width), max(tall, z.out.height)
		}
		z.out.close()
		if z.out = makeGlassSurface(wide, tall, nil); z.out == nil {
			return false
		}
	}
	pGdiFlush.Call()
	reduceCard(z.out, picture, cols, rows, left-x, top-y, float64(picture.width)/width)
	pGlassAlpha.Call(hdc, uintptr(int32(x)), uintptr(int32(y)), uintptr(cols), uintptr(rows), z.out.dc, 0, 0, uintptr(cols), uintptr(rows), uintptr(1<<24|255<<16))
	return true
}

// zoomTap says which pixels make one of the result and how much of each.
type zoomTap struct {
	first  int
	count  int
	weight [4]uint64
}

// zoomTaps splits the source among count pixels, step source pixels each. Those
// at both ends that are only partly covered become partly transparent.
func zoomTaps(count, size int, offset, step float64) []zoomTap {
	taps := make([]zoomTap, count)
	for i := range taps {
		from := (float64(i) - offset) * step
		first := int(math.Floor(from))
		used, t := 0, zoomTap{first: -1}
		for k := first; k < first+4; k++ {
			covered := math.Max(0, math.Min(1, (float64(k+1)-from)/step))
			upTo := int(math.Round(covered * 256))
			weight := upTo - used
			used = upTo
			if weight == 0 || k < 0 || k >= size {
				continue
			}
			if t.count == 0 {
				t.first = k
			}
			t.weight[t.count] = uint64(weight)
			t.count++
		}
		taps[i] = t
	}
	return taps
}

// reduceCard averages the pixels that fall on each one of the result, so the
// card can also move by fractions of a pixel.
func reduceCard(out, card *glassSurface, cols, rows int, left, top, step float64) {
	const lanes, half = 0x00ff00ff00ff00ff, 0x0080008000800080
	source := unsafe.Slice((*uint32)(unsafe.Pointer(card.bits)), card.width*card.height)
	target := unsafe.Slice((*uint32)(unsafe.Pointer(out.bits)), out.width*out.height)
	across, down := zoomTaps(cols, card.width, left, step), zoomTaps(rows, card.height, top, step)
	if len(cardZoom.rows) < card.width {
		cardZoom.rows = make([]uint64, card.width)
	}
	line := cardZoom.rows[:card.width]
	for y, tap := range down {
		clear(line)
		for k := 0; k < tap.count; k++ {
			weight := tap.weight[k]
			for x, pixel := range source[(tap.first+k)*card.width:][:card.width] {
				p := uint64(pixel)
				line[x] += (p&0x00ff00ff | p&0xff00ff00<<24) * weight
			}
		}
		for x := range line {
			line[x] = (line[x] + half) >> 8 & lanes
		}
		row := target[y*out.width:][:cols]
		for x := range row {
			t := &across[x]
			sum := uint64(half)
			for k := 0; k < t.count; k++ {
				sum += line[t.first+k] * t.weight[k]
			}
			sum = sum >> 8 & lanes
			row[x] = uint32(sum | sum>>24)
		}
	}
}

// smoothFont is the same font without colour fringes, which would show when
// the picture is reduced.
func smoothFont(font uintptr) uintptr {
	if smooth := cardZoom.fonts[font]; smooth != 0 {
		return smooth
	}
	var description [92]byte // LOGFONTW
	if n, _, _ := pGetObject.Call(font, uintptr(len(description)), uintptr(unsafe.Pointer(&description))); n == 0 {
		return font
	}
	description[26] = 4 // ANTIALIASED_QUALITY
	smooth, _, _ := pCreateFontObject.Call(uintptr(unsafe.Pointer(&description)))
	if smooth == 0 {
		return font
	}
	if cardZoom.fonts == nil {
		cardZoom.fonts = map[uintptr]uintptr{}
	}
	cardZoom.fonts[font] = smooth
	return smooth
}

// enlargedText writes a line in the enlarged card with each letter exactly
// where Windows puts it at the usual size.
func enlargedText(hdc uintptr, letters []uint16, r rect, font, color, flags uintptr) {
	plain := measureDC(hdc)
	previous, _, _ := pSelectObject.Call(plain, font)
	defer pSelectObject.Call(plain, previous)
	measure := func(value []uint16) (ends []int32, width int32) {
		if len(value) == 0 {
			return nil, 0
		}
		var size cardTextExtent
		ends = make([]int32, len(value))
		pTextExtents.Call(plain, uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)), 0, 0, uintptr(unsafe.Pointer(&ends[0])), uintptr(unsafe.Pointer(&size)))
		return ends, size.Width
	}
	ends, width := measure(letters)
	if available := r.Right - r.Left; flags&dtEndEllipsis != 0 && width > available {
		dots, _ := syscall.UTF16FromString("...")
		_, extra := measure(dots[:3])
		keep := 0
		for keep < len(ends) && ends[keep]+extra <= available {
			keep++
		}
		letters = append(append([]uint16(nil), letters[:keep]...), dots[:3]...)
		ends, width = measure(letters)
	}
	if len(letters) == 0 {
		return
	}
	var metrics [64]byte // TEXTMETRICW: height, ascent…
	pTextMetrics.Call(plain, uintptr(unsafe.Pointer(&metrics)))
	height, ascent := *(*int32)(unsafe.Pointer(&metrics[0])), *(*int32)(unsafe.Pointer(&metrics[4]))
	x, y := r.Left, r.Top
	if flags&dtCenter != 0 {
		x += (r.Right - r.Left - width) / 2
	} else if flags&dtRight != 0 {
		x = r.Right - width
	}
	if flags&dtVCenter != 0 {
		y += (r.Bottom - r.Top - height) / 2
	}
	for i := len(ends) - 1; i > 0; i-- {
		ends[i] -= ends[i-1] // The advance of each letter.
	}
	saved, _, _ := pSaveDC.Call(hdc)
	pIntersectClipRect.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom))
	pSelectObject.Call(hdc, smoothFont(font))
	pSetTextColor.Call(hdc, color)
	pSetBkMode.Call(hdc, transparent)
	pSetTextAlign.Call(hdc, 24) // From the base line.
	pExtTextOut.Call(hdc, uintptr(x), uintptr(y+ascent), 0, 0, uintptr(unsafe.Pointer(&letters[0])), uintptr(len(letters)), uintptr(unsafe.Pointer(&ends[0])))
	pRestoreDC.Call(hdc, saved)
}

// cardSettled: the card has returned to its size.
func cardSettled(key string) bool {
	state, moving := cardHoverAnimations[key]
	return !moving || state.target == 0 && time.Since(state.started) >= 200*time.Millisecond
}

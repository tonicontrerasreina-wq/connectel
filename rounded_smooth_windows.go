//go:build windows

package main

import "unsafe"

var smoothFills = map[[4]int]*glassSurface{}
var smoothStrokes = map[[5]int]*glassSurface{}
var pGdiFlush = gdi32.NewProc("GdiFlush")

// GDI rounded regions have hard pixel edges. Calculate coverage at 4x in the
// corner pixels and use premultiplied alpha for smooth compositing.
func roundedCoverage(x, y, w, h, diameter int) byte {
	r := float64(min(diameter, min(w, h))) / 2
	if r <= 0 {
		return 255
	}
	if float64(x) >= r && float64(x+1) <= float64(w)-r {
		return 255
	}
	if float64(y) >= r && float64(y+1) <= float64(h)-r {
		return 255
	}
	cx, cy := r, r
	if float64(x)+0.5 > float64(w)/2 {
		cx = float64(w) - r
	}
	if float64(y)+0.5 > float64(h)/2 {
		cy = float64(h) - r
	}
	count := 0
	for sy := 0; sy < 4; sy++ {
		for sx := 0; sx < 4; sx++ {
			px, py := float64(x)+(float64(sx)+0.5)/4, float64(y)+(float64(sy)+0.5)/4
			dx, dy := px-cx, py-cy
			if dx*dx+dy*dy <= r*r {
				count++
			}
		}
	}
	return byte((count*255 + 8) / 16)
}

func maskRoundedSurface(s *glassSurface, diameter int32) {
	pGdiFlush.Call()
	pixels := unsafe.Slice((*byte)(unsafe.Pointer(s.bits)), s.width*s.height*4)
	words := unsafe.Slice((*uint32)(unsafe.Pointer(s.bits)), s.width*s.height)
	edge := (min(int(diameter), min(s.width, s.height)) + 1) / 2
	for y := 0; y < s.height; y++ {
		row := words[y*s.width : (y+1)*s.width]
		// GDI can leave zero alpha in opaque pixels. Only the corners need
		// RGB premultiplication or coverage sampling.
		for i := range row {
			row[i] |= 0xff000000
		}
		if y >= edge && y < s.height-edge {
			continue
		}
		for j := 0; j < min(2*edge, s.width); j++ {
			x := j
			if j >= edge {
				x = s.width - min(2*edge, s.width) + j
			}
			a := roundedCoverage(x, y, s.width, s.height, int(diameter))
			i := (y*s.width + x) * 4
			for c := 0; c < 3; c++ {
				pixels[i+c] = byte((int(pixels[i+c])*int(a) + 127) / 255)
			}
			pixels[i+3] = a
		}
	}
}

func blendOpaqueCard(hdc uintptr, r rect, s *glassSurface) {
	// The middle rows of an unscaled card are completely opaque after
	// maskRoundedSurface. Only the first/last 12 rows need alpha blending.
	const edge = 12
	if s == nil || int(r.Right-r.Left) != s.width || int(r.Bottom-r.Top) != s.height || s.height <= 2*edge {
		blendRoundedSurface(hdc, r, s)
		return
	}
	w := uintptr(s.width)
	alpha := uintptr(1<<24 | 255<<16)
	pGlassAlpha.Call(hdc, uintptr(r.Left), uintptr(r.Top), w, edge, s.dc, 0, 0, w, edge, alpha)
	pBitBlt.Call(hdc, uintptr(r.Left), uintptr(r.Top+edge), w, uintptr(s.height-2*edge), s.dc, 0, edge, srccopy)
	pGlassAlpha.Call(hdc, uintptr(r.Left), uintptr(r.Bottom-edge), w, edge, s.dc, 0, uintptr(s.height-edge), w, edge, alpha)
}

func blendRoundedSurface(hdc uintptr, r rect, s *glassSurface) {
	if s == nil {
		return
	}
	pGlassAlpha.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), s.dc, 0, 0, uintptr(s.width), uintptr(s.height), uintptr(1<<24|255<<16))
}

func drawSmoothRoundedFill(hdc uintptr, r rect, color uintptr, diameter int32) {
	scale := zoomScale(hdc)
	w, h := int(r.Right-r.Left)*scale, int(r.Bottom-r.Top)*scale
	diameter *= int32(scale)
	if w <= 0 || h <= 0 {
		return
	}
	key := [4]int{w, h, int(color), int(diameter)}
	s := smoothFills[key]
	if s == nil {
		if len(smoothFills) >= 128 {
			for k, old := range smoothFills {
				old.close()
				delete(smoothFills, k)
				break
			}
		}
		pixels := make([]byte, w*h*4)
		for i := 0; i < len(pixels); i += 4 {
			pixels[i], pixels[i+1], pixels[i+2] = byte(color>>16), byte(color>>8), byte(color)
		}
		s = makeGlassSurface(w, h, pixels)
		if s == nil {
			return
		}
		maskRoundedSurface(s, diameter)
		smoothFills[key] = s
	}
	blendRoundedSurface(hdc, r, s)
}

func drawSmoothRoundedStroke(hdc uintptr, r rect, color uintptr, width int, diameter int32) {
	scale := zoomScale(hdc)
	w, h := int(r.Right-r.Left)*scale, int(r.Bottom-r.Top)*scale
	width, diameter = width*scale, diameter*int32(scale)
	if w <= 0 || h <= 0 || width <= 0 {
		return
	}
	key := [5]int{w, h, int(color), width, int(diameter)}
	s := smoothStrokes[key]
	if s == nil {
		if len(smoothStrokes) >= 128 {
			for k, old := range smoothStrokes {
				old.close()
				delete(smoothStrokes, k)
				break
			}
		}
		pixels := make([]byte, w*h*4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				// The middle of a rounded outline is transparent. Avoid sampling
				// every pixel in the interior on each new size or hover color.
				corner := int(diameter)/2 + width + 1
				if x >= width && x < w-width && y >= width && y < h-width &&
					((x >= corner && x < w-corner) || (y >= corner && y < h-corner)) {
					continue
				}
				outer := int(roundedCoverage(x, y, w, h, int(diameter)))
				inner := 0
				if x >= width && y >= width && x < w-width && y < h-width {
					inner = int(roundedCoverage(x-width, y-width, w-2*width, h-2*width, max(0, int(diameter)-2*width)))
				}
				a := max(0, outer-inner)
				i := (y*w + x) * 4
				pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(int(byte(color>>16))*a/255), byte(int(byte(color>>8))*a/255), byte(int(byte(color))*a/255), byte(a)
			}
		}
		s = makeGlassSurface(w, h, pixels)
		if s == nil {
			return
		}
		smoothStrokes[key] = s
	}
	// The interior is completely transparent. Blending only the four edge
	// bands avoids scanning the whole card on every frame. Bands do not
	// overlap: each destination pixel is composited exactly once.
	band := min(h/2, int(diameter)/2+width+1)
	if scale > 1 || w*h < 12000 || band <= 0 || w <= 2*width || h <= 2*band {
		blendRoundedSurface(hdc, r, s)
		return
	}
	alpha := uintptr(1<<24 | 255<<16)
	pGlassAlpha.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(w), uintptr(band), s.dc, 0, 0, uintptr(w), uintptr(band), alpha)
	pGlassAlpha.Call(hdc, uintptr(r.Left), uintptr(r.Bottom-int32(band)), uintptr(w), uintptr(band), s.dc, 0, uintptr(h-band), uintptr(w), uintptr(band), alpha)
	middle := h - 2*band
	pGlassAlpha.Call(hdc, uintptr(r.Left), uintptr(r.Top+int32(band)), uintptr(width), uintptr(middle), s.dc, 0, uintptr(band), uintptr(width), uintptr(middle), alpha)
	pGlassAlpha.Call(hdc, uintptr(r.Right-int32(width)), uintptr(r.Top+int32(band)), uintptr(width), uintptr(middle), s.dc, uintptr(w-width), uintptr(band), uintptr(width), uintptr(middle), alpha)
}

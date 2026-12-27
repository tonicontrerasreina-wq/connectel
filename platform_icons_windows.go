//go:build windows

package main

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	stddraw "image/draw"

	xdraw "golang.org/x/image/draw"
)

// Official application icons extracted from the installed Windows executables.
//
//go:embed platform_icons/*.png
var platformIconFiles embed.FS
var platformIconSurfaces = map[string]*glassSurface{}

func drawProviderIcon(hdc uintptr, r rect, source string) {
	if source == "minecraft" {
		// The Creeper artwork fills its entire square, unlike the other
		// platform icons which include transparent space around their marks.
		inset := int32(min(int(r.Right-r.Left), int(r.Bottom-r.Top)) / 10)
		r.Left, r.Top = r.Left+inset, r.Top+inset
		r.Right, r.Bottom = r.Right-inset, r.Bottom-inset
	}
	scale := zoomScale(hdc)
	key := fmt.Sprintf("%s-%d-%d-%t", source, int(r.Right-r.Left)*scale, int(r.Bottom-r.Top)*scale, vaultPrefs.Light)
	surface := platformIconSurfaces[key]
	if surface == nil {
		data, err := platformIconFiles.ReadFile("platform_icons/" + source + ".png")
		if err == nil {
			img, _, err := image.Decode(bytes.NewReader(data))
			if err == nil {
				bounds := img.Bounds()
				if source == "connectel" || source == "connectel-wordmark" {
					bounds = brandArtworkBounds(img)
				}
				w, h := bounds.Dx(), bounds.Dy()
				isBrand := source == "connectel" || source == "connectel-wordmark"
				width, height := int(r.Right-r.Left)*scale, int(r.Bottom-r.Top)*scale
				if width*bounds.Dy() > height*bounds.Dx() {
					width = height * bounds.Dx() / bounds.Dy()
				} else {
					height = width * bounds.Dy() / bounds.Dx()
				}
				w, h = max(1, width), max(1, height)
				if w > 384 || h > 384 {
					scale := float64(384) / float64(max(w, h))
					w, h = max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
				}
				pixels := make([]byte, w*h*4)
				var scaled *image.RGBA
				if !isBrand {
					// Downsample the original icon once at its actual display size.
					// GDI AlphaBlend stretching used to blur or alias the 128px
					// artwork when a card was hovered.
					scaled = image.NewRGBA(image.Rect(0, 0, w, h))
					xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), img, bounds, stddraw.Src, nil)
				}
				for y := 0; y < h; y++ {
					for x := 0; x < w; x++ {
						var red, green, blue, alpha uint32
						if isBrand {
							red, green, blue, alpha = img.At(bounds.Min.X+x*bounds.Dx()/w, bounds.Min.Y+y*bounds.Dy()/h).RGBA()
						} else {
							red, green, blue, alpha = scaled.At(x, y).RGBA()
						}
						if isBrand {
							var rr, gg, bb, aa uint64
							const samples = 4
							for sy := 0; sy < samples; sy++ {
								for sx := 0; sx < samples; sx++ {
									px := bounds.Min.X + (x*samples+sx)*bounds.Dx()/(w*samples)
									py := bounds.Min.Y + (y*samples+sy)*bounds.Dy()/(h*samples)
									cr, cg, cb, ca := img.At(px, py).RGBA()
									if vaultPrefs.Light && ca > 0 {
										// The white parts of the mark turn dark on light themes.
										if cr > ca*8/10 {
											cr, cg, cb = ca*18/255, ca*22/255, ca*38/255
										}
									}
									rr += uint64(cr)
									gg += uint64(cg)
									bb += uint64(cb)
									aa += uint64(ca)
								}
							}
							red, green, blue, alpha = uint32(rr/16), uint32(gg/16), uint32(bb/16), uint32(aa/16)
						}
						i := (y*w + x) * 4
						pixels[i] = byte(blue >> 8)
						pixels[i+1] = byte(green >> 8)
						pixels[i+2] = byte(red >> 8)
						pixels[i+3] = byte(alpha >> 8)
					}
				}
				surface = makeGlassSurface(w, h, pixels)
				if surface != nil {
					platformIconSurfaces[key] = surface
				}
			}
		}
	}
	if surface == nil {
		if source == "microsoft" {
			text(hdc, "▦", r, fontCard, cAccent2, dtCenter|dtVCenter|dtSingleLine)
		}
		if source == "minecraft" {
			text(hdc, "◆", r, fontCard, rgb(125, 191, 103), dtCenter|dtVCenter|dtSingleLine)
		}
		return
	}
	width, height := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if width*surface.height > height*surface.width {
		width = height * surface.width / surface.height
	} else {
		height = width * surface.height / surface.width
	}
	left, top := r.Left+(r.Right-r.Left-int32(width))/2, r.Top+(r.Bottom-r.Top-int32(height))/2
	glassBlend(hdc, rect{left, top, left + int32(width), top + int32(height)}, surface, 255)
}

func brandArtworkBounds(img image.Image) image.Rectangle {
	bounds := img.Bounds()
	var visible image.Rectangle
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			_, _, _, alpha := img.At(x, y).RGBA()
			if alpha >= 0x4000 {
				visible = visible.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if visible.Empty() {
		return bounds
	}
	return visible.Inset(-8).Intersect(bounds)
}

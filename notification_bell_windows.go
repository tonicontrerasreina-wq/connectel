//go:build windows

package main

import (
	"bytes"
	"image"
	stddraw "image/draw"
	"math"
	"time"

	xdraw "golang.org/x/image/draw"
)

const (
	notificationBellTimer = 23
	notificationBellDuration = 440 * time.Millisecond
)

type bellSurfaceKey struct {
	angle int
	light bool
}

var notificationBellStarted time.Time
var notificationBellAlpha []uint8
var notificationBellSurfaces = map[bellSurfaceKey]*glassSurface{}

func notificationBellAngle(elapsed time.Duration) float64 {
	if elapsed <= 0 || elapsed >= notificationBellDuration {
		return 0
	}
	t := float64(elapsed) / float64(notificationBellDuration)
	return 17 * math.Sin(5*math.Pi*t) * math.Pow(1-t, 1.15)
}

func loadNotificationBellAlpha() bool {
	if notificationBellAlpha != nil {
		return true
	}
	data, err := platformIconFiles.ReadFile("platform_icons/notification_bell.png")
	if err != nil {
		return false
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return false
	}
	const size = 96
	scaled := image.NewRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), img, brandArtworkBounds(img), stddraw.Src, nil)
	alpha := make([]uint8, size*size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			alpha[y*size+x] = scaled.RGBAAt(x, y).A
		}
	}
	notificationBellAlpha = alpha
	return true
}

func bellSampleAlpha(x, y float64) float64 {
	const size = 96
	if x < 0 || y < 0 || x >= size-1 || y >= size-1 {
		return 0
	}
	x0, y0 := int(x), int(y)
	fx, fy := x-float64(x0), y-float64(y0)
	a := notificationBellAlpha[y0*size+x0]
	b := notificationBellAlpha[y0*size+x0+1]
	c := notificationBellAlpha[(y0+1)*size+x0]
	d := notificationBellAlpha[(y0+1)*size+x0+1]
	return (float64(a)*(1-fx)+float64(b)*fx)*(1-fy) + (float64(c)*(1-fx)+float64(d)*fx)*fy
}

func bellSurface(angle int, light bool) *glassSurface {
	key := bellSurfaceKey{angle: angle, light: light}
	if surface := notificationBellSurfaces[key]; surface != nil {
		return surface
	}
	if !loadNotificationBellAlpha() {
		return nil
	}
	const size = 28
	pixels := make([]byte, size*size*4)
	radians := float64(angle) * math.Pi / 180
	sin, cos := math.Sin(radians), math.Cos(radians)
	color := float64(255)
	if light {
		color = 0
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			// Rotate around the bell's center. Four subpixel samples preserve the
			// supplied icon's smooth silhouette at the button's display size.
			var alpha float64
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					dx := (float64(x)+(float64(sx)+0.5)/2-float64(size)/2)*96/float64(size)
					dy := (float64(y)+(float64(sy)+0.5)/2-float64(size)/2)*96/float64(size)
					alpha += bellSampleAlpha(48+dx*cos+dy*sin, 48-dx*sin+dy*cos)
				}
			}
			a := alpha / 4
			i := (y*size+x)*4
			value := byte(color*a/255)
			pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = value, value, value, byte(a)
		}
	}
	surface := makeGlassSurface(size, size, pixels)
	if surface != nil {
		notificationBellSurfaces[key] = surface
	}
	return surface
}

func drawNotificationBell(hdc uintptr, bounds rect) {
	angle := 0
	if !notificationBellStarted.IsZero() {
		angle = int(math.Round(notificationBellAngle(time.Since(notificationBellStarted))/2)) * 2
	}
	x, y := (bounds.Left+bounds.Right)/2, (bounds.Top+bounds.Bottom)/2
	icon := rect{x - 14, y - 14, x + 14, y + 14}
	if surface := bellSurface(angle, vaultPrefs.Light); surface != nil {
		glassBlend(hdc, icon, surface, 255)
	}
}

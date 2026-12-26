//go:build windows

package main

import (
	"testing"
	"time"
	"unsafe"
)

func TestPadButtonsAreTranslated(t *testing.T) {
	if unsafe.Sizeof(xinputState{}) != 16 || unsafe.Sizeof(joyInfo{}) != 52 {
		t.Fatal(unsafe.Sizeof(xinputState{}), unsafe.Sizeof(joyInfo{}))
	}
	for want, s := range map[uint16]xinputState{
		padUp: {Buttons: 1}, padA: {Buttons: 0x1000}, padB: {Buttons: 0x2000}, padX: {Buttons: 0x4000}, padY: {Buttons: 0x8000},
		padLB: {Buttons: 0x100}, padRB: {Buttons: 0x200}, padLeft: {LX: -32768}, padDown: {LX: 9000, LY: -30000}, padScrollUp: {RY: 30000}, 0: {LX: 8000, RY: -6000},
	} {
		if got := xinputButtons(s); got != want {
			t.Errorf("%+v: got %b want %b", s, got, want)
		}
	}
	rest := joyInfo{X: 32767, Y: 32767, R: 32767, POV: 65535}
	with := func(change func(*joyInfo)) joyInfo { j := rest; change(&j); return j }
	for _, c := range []struct {
		j    joyInfo
		sony bool
		want uint16
	}{
		{rest, true, 0},
		{with(func(j *joyInfo) { j.Buttons = 2 }), true, padA}, // Cross.
		{with(func(j *joyInfo) { j.Buttons = 1 }), false, padA},
		{with(func(j *joyInfo) { j.POV = 27000 }), false, padLeft},
		{with(func(j *joyInfo) { j.POV = 0 }), true, padUp},
		{with(func(j *joyInfo) { j.Y = 65535 }), false, padDown},
	} {
		if got := joystickButtons(c.j, c.sony); got != c.want {
			t.Errorf("%+v: got %b want %b", c, got, c.want)
		}
	}
}

func TestPadRepeatsOnlyMovement(t *testing.T) {
	var r padRepeater
	now := time.Now()
	step := func(buttons uint16, ms int) uint16 {
		now = now.Add(time.Duration(ms) * time.Millisecond)
		return r.update(buttons, now)
	}
	for i, c := range []struct {
		buttons uint16
		ms      int
		want    uint16
	}{
		{padA, 0, padA}, {padA, 900, 0}, {0, 25, 0}, {padDown, 25, padDown}, {padDown, 100, 0}, {padDown, 300, padDown},
		{padDown, 50, 0}, {padDown, 90, padDown}, {padDown | padA, 25, padA}, {0, 25, 0}, {padDown, 10, padDown},
	} {
		if got := step(c.buttons, c.ms); got != c.want {
			t.Errorf("%d: got %b want %b", i, got, c.want)
		}
	}
}

func TestPadReaderWithoutPads(t *testing.T) {
	pad := padReader{slot: -1}
	if pad.find() { // Only on a computer with a pad connected.
		if _, ok := pad.read(); !ok {
			t.Fatal("found but not readable")
		}
	}
}

func TestNewLabelsInEnglish(t *testing.T) {
	old := vaultPrefs.Language
	defer func() { vaultPrefs.Language = old }()
	vaultPrefs.Language = "en"
	for text, want := range map[string]string{
		"Volver a mostrar": "Show again", "Volver": "Back", "Abrir": "Open", "Abrir instalador": "Open installer", "Elegir perfil": "Choose profile",
		"Favoritos": "Favourites", "☆ Favorito": "☆ Favourite", "Favorito": "Favourite", "Añadir a favoritos": "Add to favourites", "Quitar de Connectel": "Remove from Connectel",
		"Juegos de mi PC": "Games on my PC", "Mi PC": "My PC", "Añadir de mi PC": "Add from my PC", "Anclar a la barra": "Pin to the sidebar", "Soltar de la barra": "Unpin from the sidebar", "Nueva colección…": "New collection…", "Todos los juegos": "All games",
	} {
		if got := translateUI(text); got != want {
			t.Errorf("%q: got %q want %q", text, got, want)
		}
	}
}

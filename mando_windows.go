//go:build windows

package main

import (
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// The gamepad moves around with the same functions as the keyboard. Xbox pads
// answer through XInput; PlayStation and generic ones, through the older
// joystick interface of Windows.

const wmAppPad = 0x8007

const (
	padUp = 1 << iota
	padDown
	padLeft
	padRight
	padA
	padB
	padX
	padY
	padLB
	padRB
	padScrollUp
	padScrollDown
)

var padActions = []string{"up", "down", "left", "right", "accept", "back", "play", "favorite", "previous", "next", "scroll_up", "scroll_down"}

// padRepeats are the ones that go on while they are held.
const padRepeats = padUp | padDown | padLeft | padRight | padScrollUp | padScrollDown

type padInput struct {
	buttons uint16
	sony    bool
}

// padAxis turns a stick into directions. Values go from -1 to 1, up positive.
func padAxis(x, y float64) uint16 {
	const dead = 0.55
	ax, ay := x, y
	if ax < 0 {
		ax = -ax
	}
	if ay < 0 {
		ay = -ay
	}
	switch {
	case ax < dead && ay < dead:
		return 0
	case ax > ay && x > 0:
		return padRight
	case ax > ay:
		return padLeft
	case y > 0:
		return padUp
	}
	return padDown
}

func padScroll(y float64) uint16 {
	if y > 0.4 {
		return padScrollUp
	} else if y < -0.4 {
		return padScrollDown
	}
	return 0
}

type xinputState struct {
	Packet         uint32
	Buttons        uint16
	Left, Right    uint8
	LX, LY, RX, RY int16
}

func xinputButtons(s xinputState) uint16 {
	var b uint16
	for i, mask := range []uint16{0x0001, 0x0002, 0x0004, 0x0008, 0x1000, 0x2000, 0x4000, 0x8000, 0x0100, 0x0200} {
		if s.Buttons&mask != 0 {
			b |= 1 << i
		}
	}
	return b | padAxis(float64(s.LX)/32768, float64(s.LY)/32768) | padScroll(float64(s.RY)/32768)
}

type joyInfo struct {
	Size, Flags                uint32
	X, Y, Z, R, U, V           uint32
	Buttons, Number, POV, A, B uint32
}

func joystickButtons(j joyInfo, sony bool) uint16 {
	order := []uint16{padA, padB, padX, padY, padLB, padRB}
	right := j.R
	if sony {
		order = []uint16{padX, padA, padB, padY, padLB, padRB} // Square, cross, circle, triangle.
	}
	var b uint16
	for i, action := range order {
		if j.Buttons&(1<<i) != 0 {
			b |= action
		}
	}
	if j.POV < 36000 {
		switch (j.POV + 4500) / 9000 % 4 {
		case 0:
			b |= padUp
		case 1:
			b |= padRight
		case 2:
			b |= padDown
		case 3:
			b |= padLeft
		}
	}
	axis := func(v uint32) float64 { return float64(v)/32767.5 - 1 }
	return b | padAxis(axis(j.X), -axis(j.Y)) | padScroll(-axis(right))
}

// padReader finds the first pad connected and reads it.
type padReader struct {
	xinput *syscall.LazyProc
	slot   int // XInput slot, or 4 and up for joysticks. -1 while there is none.
	sony   bool
}

func (p *padReader) readXInput(slot int) (padInput, bool) {
	if p.xinput == nil {
		return padInput{}, false
	}
	var s xinputState
	if code, _, _ := p.xinput.Call(uintptr(slot), uintptr(unsafe.Pointer(&s))); code != 0 {
		return padInput{}, false
	}
	return padInput{buttons: xinputButtons(s)}, true
}

var (
	winmm         = syscall.NewLazyDLL("winmm.dll")
	pJoyGetPosEx  = winmm.NewProc("joyGetPosEx")
	pJoyGetDevCap = winmm.NewProc("joyGetDevCapsW")
)

func (p *padReader) readJoystick(id int, sony bool) (padInput, bool) {
	j := joyInfo{Flags: 0xff}
	j.Size = uint32(unsafe.Sizeof(j))
	if code, _, _ := pJoyGetPosEx.Call(uintptr(id), uintptr(unsafe.Pointer(&j))); code != 0 {
		return padInput{}, false
	}
	return padInput{joystickButtons(j, sony), sony}, true
}

func (p *padReader) find() bool {
	for slot := 0; slot < 4; slot++ {
		if _, ok := p.readXInput(slot); ok {
			p.slot, p.sony = slot, false
			return true
		}
	}
	for id := 0; id < 4; id++ {
		var caps [728]byte // JOYCAPSW: the maker comes first.
		if code, _, _ := pJoyGetDevCap.Call(uintptr(id), uintptr(unsafe.Pointer(&caps[0])), uintptr(len(caps))); code != 0 {
			continue
		}
		maker := uint16(caps[0]) | uint16(caps[1])<<8
		buttons := *(*uint32)(unsafe.Pointer(&caps[4+64+24])) // After the name and the X, Y and Z ranges.
		if _, ok := p.readJoystick(id, false); ok && buttons >= 6 {
			p.slot, p.sony = 4+id, maker == 0x054c
			return true
		}
	}
	p.slot = -1
	return false
}

func (p *padReader) read() (padInput, bool) {
	if p.slot >= 4 {
		return p.readJoystick(p.slot-4, p.sony)
	}
	return p.readXInput(p.slot)
}

// padRepeater decides which actions a change or a held button produces.
type padRepeater struct {
	held uint16
	next time.Time
}

func (r *padRepeater) update(buttons uint16, now time.Time) uint16 {
	pressed := buttons &^ r.held
	moving := buttons & padRepeats
	switch {
	case pressed&padRepeats != 0:
		r.next = now.Add(380 * time.Millisecond)
	case moving != 0 && now.After(r.next):
		pressed |= moving
		r.next = now.Add(110 * time.Millisecond)
	}
	r.held = buttons
	return pressed
}

func pollGamepad() {
	pad := padReader{slot: -1}
	for _, name := range []string{"xinput1_4.dll", "xinput9_1_0.dll"} {
		if proc := syscall.NewLazyDLL(name).NewProc("XInputGetState"); proc.Find() == nil {
			pad.xinput = proc
			break
		}
	}
	var repeat padRepeater
	foreground := user32.NewProc("GetForegroundWindow")
	ignore := true // Buttons held when the window comes to the front do nothing.
	for {
		delay := 25 * time.Millisecond
		if front, _, _ := foreground.Call(); front != mainHWND || mainHWND == 0 {
			ignore = true
			delay = 400 * time.Millisecond
		} else if pad.slot < 0 {
			if !pad.find() {
				delay = 3 * time.Second
			}
			ignore = true
		} else if input, ok := pad.read(); !ok {
			pad.slot = -1
		} else if ignore {
			repeat.held = input.buttons
			ignore = input.buttons != 0
		} else {
			actions := repeat.update(input.buttons, time.Now())
			for i := range padActions {
				if actions&(1<<i) != 0 {
					pPostMessageW.Call(mainHWND, wmAppPad, uintptr(i), uintptr(b2i(input.sony)))
				}
			}
		}
		select {
		case <-uiStop:
			return
		case <-time.After(delay):
		}
	}
}

// inMenu tells whether one of the menus of Windows is open.
func inMenu() bool {
	info := struct {
		size, flags                                   uint32
		active, focus, capture, menu, moveSize, caret uintptr
		r                                             rect
	}{}
	info.size = uint32(unsafe.Sizeof(info))
	thread, _, _ := user32.NewProc("GetWindowThreadProcessId").Call(mainHWND, 0)
	ok, _, _ := user32.NewProc("GetGUIThreadInfo").Call(thread, uintptr(unsafe.Pointer(&info)))
	return ok != 0 && info.flags&(4|16) != 0
}

var padHint struct {
	until time.Time
	sony  bool
}

// handlePad runs on the interface thread.
func handlePad(index int, sony bool) {
	if index < 0 || index >= len(padActions) {
		return
	}
	action := padActions[index]
	padHint.until, padHint.sony = time.Now().Add(20*time.Second), sony
	if inMenu() {
		if key := map[string]uintptr{"up": 0x26, "down": 0x28, "accept": 0x0d, "back": 0x1b}[action]; key != 0 {
			pPostMessageW.Call(mainHWND, 0x100, key, 1)
		}
		return
	}
	if enabled, _, _ := user32.NewProc("IsWindowEnabled").Call(mainHWND); enabled == 0 || telegramView != "" {
		return // A question is waiting for its answer.
	}
	pInvalidateRect.Call(mainHWND, 0, 0)
	step := map[string]int{"scroll_up": -90, "scroll_down": 90}[action]
	if detailGame == nil && !onLibraryGrid() {
		step += map[string]int{"up": -120, "down": 120}[action]
	}
	switch {
	case step != 0:
		scrollAnimating = false
		ns.Lock()
		ns.ScrollY = max(0, min(ns.MaxScroll, ns.ScrollY+step))
		ns.Unlock()
	case namePrompt.accept != nil && action == "accept":
		acceptNamePrompt()
	case action == "back":
		goBack()
	case action == "previous" || action == "next":
		if namePrompt.accept == nil && !adminPanel.open {
			leavePages()
			nextLibraryTab(map[string]int{"previous": -1, "next": 1}[action])
		}
	default:
		pSetFocus.Call(mainHWND)
		navigate(action)
	}
}

// drawPadHint reminds the buttons for a while after using the pad.
func drawPadHint(hdc uintptr, w, h int) {
	if !time.Now().Before(padHint.until) || telegramView != "" || settingsVisible || adminPanel.open {
		return
	}
	names := []string{"A", "X", "Y", "B", "LB / RB"}
	if padHint.sony {
		names = []string{"✕", "□", "△", "○", "L1 / R1"}
	}
	labels := []string{"Abrir", "Jugar", "Favorito", "Volver", "Plataforma"}
	if detailGame != nil {
		labels[0], names[1], labels[1] = "Elegir", "◀ ▶", "Imágenes"
	}
	parts := make([]string, len(names))
	for i := range names {
		parts[i] = names[i] + "  " + translateUI(labels[i])
	}
	hint := strings.Join(parts, "      ")
	width := textWidth(hdc, hint, fontSmall) + 44
	r := rect{int32(w - width - 24), int32(h - 50), int32(w - 24), int32(h - 16)}
	roundFill(hdc, r, cPanel, 34)
	strokeRound(hdc, r, cLine, 1, 34)
	text(hdc, hint, r, fontSmall, cText, dtCenter|dtVCenter|dtSingleLine)
}

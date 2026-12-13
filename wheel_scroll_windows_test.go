//go:build windows

package main

import (
	"math"
	"testing"
)

func TestWheelSpringConvergesSmoothly(t *testing.T) {
	pos, vel := 0.0, 0.0
	for i := 0; i < 180; i++ {
		next, speed := easeWheelScroll(pos, vel, 96, 1.0/144)
		if next < pos || next > 96.00001 {
			t.Fatalf("overshoot at frame %d: %f", i, next)
		}
		pos, vel = next, speed
	}
	if math.Abs(pos-96) > .01 {
		t.Fatalf("did not settle: %f", pos)
	}
}

func TestFineWheelRetainsFractionalMotion(t *testing.T) {
	wheelFineRemainder = 0
	defer func() { wheelFineRemainder = 0 }()
	total := 0
	for i := 0; i < 10; i++ {
		total += fineWheelStep(.3)
	}
	if total != 2 && total != 3 {
		t.Fatalf("lost fine movement: %d", total)
	}
}

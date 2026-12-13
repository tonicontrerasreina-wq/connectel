package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestTurboAdaptsAndBacksOff(t *testing.T) {
	c := newTurboController(4)
	if got := c.observe(100, 1, false, true); got != 1 {
		t.Fatal(got)
	}
	if got := c.observe(100, 1, false, true); got != 2 {
		t.Fatal(got)
	}
	if got := c.observe(70, 1, false, true); got != 2 {
		t.Fatal(got)
	}
	if got := c.observe(70, 1, false, true); got != 1 {
		t.Fatal(got)
	}
	if got := c.observe(0, 0, true, true); got != 1 {
		t.Fatal(got)
	}
	if got := c.observe(0, 0, false, false); got != 1 {
		t.Fatal(got)
	}
}

func TestTurboProtocol(t *testing.T) {
	var out bytes.Buffer
	err := serveTurboController(strings.NewReader("{\"maximum\":4,\"enabled\":true,\"bytes\":10,\"seconds\":1}\n{\"enabled\":false}\n"), &out)
	if err != nil || out.String() != "{\"limit\":1}\n{\"limit\":1}\n" {
		t.Fatalf("%q %v", out.String(), err)
	}
}

func TestTurboIgnoresIsolatedSlowWindow(t *testing.T) {
	c := newTurboController(4)
	c.observe(100, 1, false, true)
	if got := c.observe(100, 1, false, true); got != 2 {
		t.Fatal(got)
	}
	if got := c.observe(20, 1, false, true); got != 2 {
		t.Fatalf("changed after a single delayed window: %d", got)
	}
	if got := c.observe(220, 1, false, true); got != 3 {
		t.Fatalf("failed to account for the full measurement interval: %d", got)
	}
}

func TestTurboRespectsConnectionCap(t *testing.T) {
	c := newTurboController(99)
	for i := 1; i <= 30; i++ {
		limit := c.observe(int64(i)*1000, 1, false, true)
		if limit < 1 || limit > 8 {
			t.Fatalf("connection limit outside supported range: %d", limit)
		}
	}
}

func TestTurboReducesEstablishedLimitAfterSustainedDrop(t *testing.T) {
	c := newTurboController(4)
	for _, bytes := range []int64{100, 100, 200, 200, 300, 300, 400, 400} {
		c.observe(bytes, 1, false, true)
	}
	if c.limit != 4 {
		t.Fatalf("expected established limit 4, got %d", c.limit)
	}
	if got := c.observe(50, 1, false, true); got != 4 {
		t.Fatalf("reacted to one low window: %d", got)
	}
	if got := c.observe(50, 1, false, true); got != 3 {
		t.Fatalf("did not reduce limit after a sustained drop: %d", got)
	}
	c.observe(200, 1, false, true)
	c.observe(200, 1, false, true)
	c.observe(10, 1, false, true)
	if got := c.observe(10, 1, false, true); got != 3 {
		t.Fatalf("changed limit during hold: %d", got)
	}
}

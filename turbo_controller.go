package main

import (
	"bufio"
	"encoding/json"
	"io"
	"math"
)

// turboController changes the number of simultaneous MTProto connections
// between measurement windows, never in the middle of a block.
type turboController struct {
	limit, maximum int
	baseline       float64
	previous       int
	hold           int
	windows        int
	windowBytes    int64
	windowSeconds  float64
}

func newTurboController(maximum int) *turboController {
	maximum = max(1, min(maximum, 8))
	return &turboController{limit: 1, maximum: maximum}
}

func (c *turboController) observe(bytes int64, seconds float64, failed bool, enabled bool) int {
	if !enabled {
		c.limit, c.baseline, c.previous, c.hold = 1, 0, 0, 0
		c.windows, c.windowBytes, c.windowSeconds = 0, 0, 0
		return c.limit
	}
	if failed {
		c.limit = max(1, c.limit/2)
		c.baseline, c.previous, c.hold = 0, 0, 2
		c.windows, c.windowBytes, c.windowSeconds = 0, 0, 0
		return c.limit
	}
	if seconds <= 0 || bytes <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return c.limit
	}
	// Compare two complete windows at each concurrency. A single delayed
	// request should not cause the connection count to oscillate.
	c.windows++
	c.windowBytes += bytes
	c.windowSeconds += seconds
	if c.windows < 2 {
		return c.limit
	}
	speed := float64(c.windowBytes) / c.windowSeconds
	c.windows, c.windowBytes, c.windowSeconds = 0, 0, 0
	// Undo a speculative increase when it does not deliver a measurable gain.
	if c.previous != 0 && speed < c.baseline*1.03 {
		c.limit = c.previous
		c.baseline, c.previous, c.hold = 0, 0, 3
		return c.limit
	}
	// An established configuration can slow down after it was selected.
	// Use two complete windows and a substantial drop before reducing load;
	// the hold interval avoids reacting to a single noisy sample.
	if c.previous == 0 && c.hold == 0 && c.baseline > 0 && speed < c.baseline*0.70 && c.limit > 1 {
		c.limit--
		c.baseline, c.hold = 0, 3
		return c.limit
	}
	c.previous = 0
	c.baseline = speed
	if c.hold > 0 {
		c.hold--
		return c.limit
	}
	if c.limit < c.maximum {
		c.previous = c.limit
		c.limit++
	}
	return c.limit
}

func serveTurboController(input io.Reader, output io.Writer) error {
	type sample struct {
		Bytes   int64   `json:"bytes"`
		Seconds float64 `json:"seconds"`
		Failed  bool    `json:"failed"`
		Enabled bool    `json:"enabled"`
		Maximum int     `json:"maximum"`
		Start   int     `json:"start"` // Connections already open on the first sample.
	}
	scanner := bufio.NewScanner(input)
	encoder := json.NewEncoder(output)
	var controller *turboController
	for scanner.Scan() {
		var event sample
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return err
		}
		if controller == nil {
			controller = newTurboController(event.Maximum)
			controller.limit = max(1, min(event.Start, controller.maximum))
		}
		if err := encoder.Encode(struct {
			Limit int `json:"limit"`
		}{controller.observe(event.Bytes, event.Seconds, event.Failed, event.Enabled)}); err != nil {
			return err
		}
	}
	return scanner.Err()
}

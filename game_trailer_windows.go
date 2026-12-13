//go:build windows

package main

import (
	"context"
	"sync"
	"time"
)

var trailerState = struct {
	sync.Mutex
	values  map[string]string
	pending map[string]bool
}{values: map[string]string{}, pending: map[string]bool{}}

func findGameTrailer(g gameFolder, metadata gameMetadata) string {
	if metadata.Trailer != "" {
		return metadata.Trailer
	}
	id := ""
	if g.Source == "steam" {
		id = g.SourceID
	} else if hit := googleSteam.FindStringSubmatch(metadata.SourceURL); len(hit) > 1 {
		id = hit[1]
	}
	if id == "" {
		return ""
	}
	trailerState.Lock()
	if value, ok := trailerState.values[id]; ok {
		trailerState.Unlock()
		return value
	}
	if !trailerState.pending[id] {
		trailerState.pending[id] = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			m, err := steamMetadata(ctx, id)
			trailerState.Lock()
			delete(trailerState.pending, id)
			trailerState.values[id] = m.Trailer
			trailerState.Unlock()
			if err == nil {
				pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
			}
		}()
	}
	trailerState.Unlock()
	return ""
}

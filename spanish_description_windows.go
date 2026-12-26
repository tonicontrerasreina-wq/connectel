//go:build windows

package main

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var spanishDescriptions = struct {
	sync.Mutex
	once    sync.Once
	values  map[string]string
	pending map[string]bool
	failed  map[string]time.Time
}{values: map[string]string{}, pending: map[string]bool{}, failed: map[string]time.Time{}}

// The translation service has a daily quota, so results are kept on disk.
func spanishDescriptionsPath() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "TelegramFileDownloader", "spanish-descriptions.json")
}

func loadSpanishDescriptions(path string) map[string]string {
	values := map[string]string{}
	if raw, err := os.ReadFile(path); err == nil && (json.Unmarshal(raw, &values) != nil || values == nil) {
		return map[string]string{}
	}
	return values
}

// Translate text that appears to be English; keep Spanish text unchanged.
// When translation is unavailable the original is shown and tried again later.
func spanishDescription(source string) string {
	lower := " " + strings.ToLower(source) + " "
	english := 0
	for _, word := range []string{" the ", " you ", " your ", " with ", " and ", " explore ", " game ", " to ", " in ", " from ", " is ", " world "} {
		if strings.Contains(lower, word) {
			english++
		}
	}
	french := 0
	for _, word := range []string{" les ", " des ", " avec ", " vous ", " votre ", " dans ", " une ", " pour ", " jeu ", " est ", " cette ", " monde "} {
		if strings.Contains(lower, word) {
			french++
		}
	}
	if english < 2 && french < 2 {
		return source
	}
	sourceLanguage := "en"
	if french > english {
		sourceLanguage = "fr"
	}
	spanishDescriptions.Lock()
	spanishDescriptions.once.Do(func() { spanishDescriptions.values = loadSpanishDescriptions(spanishDescriptionsPath()) })
	if value, ok := spanishDescriptions.values[source]; ok {
		spanishDescriptions.Unlock()
		return value
	}
	if at, ok := spanishDescriptions.failed[source]; ok && time.Since(at) < 15*time.Minute {
		spanishDescriptions.Unlock()
		return source
	}
	if !spanishDescriptions.pending[source] {
		spanishDescriptions.pending[source] = true
		go func() {
			result := ""
			runes := []rune(source)
			var parts []string
			for len(runes) > 0 {
				n := min(200, len(runes))
				if n < len(runes) {
					for n > 100 && runes[n] != ' ' {
						n--
					}
				}
				parts = append(parts, string(runes[:n]))
				runes = runes[n:]
				if len(parts) >= 8 {
					break
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var translated []string
			for _, part := range parts {
				data, err := catalogRead(ctx, "https://api.mymemory.translated.net/get?langpair="+sourceLanguage+"%7Ces&q="+url.QueryEscape(part))
				var response struct {
					ResponseStatus int `json:"responseStatus"`
					ResponseData   struct {
						TranslatedText string `json:"translatedText"`
					} `json:"responseData"`
				}
				if err != nil || json.Unmarshal(data, &response) != nil || response.ResponseStatus != 200 || strings.TrimSpace(response.ResponseData.TranslatedText) == "" {
					translated = nil
					break
				}
				translated = append(translated, response.ResponseData.TranslatedText)
			}
			if len(translated) > 0 {
				result = catalogText(strings.Join(translated, " "))
			}
			spanishDescriptions.Lock()
			if result == "" {
				spanishDescriptions.failed[source] = time.Now()
			} else {
				spanishDescriptions.values[source] = result
				delete(spanishDescriptions.failed, source)
				if raw, err := json.Marshal(spanishDescriptions.values); err == nil {
					_ = writeArtworkCache(spanishDescriptionsPath(), raw)
				}
			}
			delete(spanishDescriptions.pending, source)
			spanishDescriptions.Unlock()
			pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
		}()
	}
	spanishDescriptions.Unlock()
	return "Traduciendo la descripción al español…"
}

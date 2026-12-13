//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const fnafMovieGameJoltURL = "https://gamejolt.com/games/FNaFMovieDoom/896445"

// This association was explicitly supplied by the user. It changes metadata only.
func usesFnafMovieGameJolt(name string) bool {
	switch normalizedGameTitle(name) {
	case "fivenightsatfreddysmoviedoom", "fivenightsandfreddysmoviedoom", "fnafmoviedoom":
		return true
	}
	return false
}

type gameJoltTextNode struct {
	Type    string             `json:"type"`
	Text    string             `json:"text"`
	Content []gameJoltTextNode `json:"content"`
}

func gameJoltNodeText(node gameJoltTextNode) string {
	var text strings.Builder
	text.WriteString(node.Text)
	for _, child := range node.Content {
		text.WriteString(gameJoltNodeText(child))
	}
	return text.String()
}
func gameJoltMetadata(ctx context.Context) (gameMetadata, error) {
	raw, err := catalogRead(ctx, "https://gamejolt.com/site-api/web/discover/games/896445")
	if err != nil {
		return gameMetadata{}, err
	}
	var result struct {
		Payload struct {
			Game struct {
				ID          int    `json:"id"`
				Title       string `json:"title"`
				Description string `json:"description_content"`
				Developer   struct {
					Name     string `json:"display_name"`
					Username string `json:"username"`
				} `json:"developer"`
				Thumbnail struct {
					URL string `json:"img_url"`
				} `json:"thumbnail_media_item"`
			} `json:"game"`
		} `json:"payload"`
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		return gameMetadata{}, err
	}
	g := result.Payload.Game
	if g.ID != 896445 || !usesFnafMovieGameJolt(g.Title) {
		return gameMetadata{}, fmt.Errorf("Game Jolt returned a different game")
	}
	var rich gameJoltTextNode
	if err = json.Unmarshal([]byte(g.Description), &rich); err != nil {
		return gameMetadata{}, err
	}
	description := ""
	for _, node := range rich.Content {
		if node.Type == "paragraph" {
			description = catalogText(gameJoltNodeText(node))
			if description != "" {
				break
			}
		}
	}
	if description == "" || !allowedArtwork(g.Thumbnail.URL) {
		return gameMetadata{}, fmt.Errorf("Game Jolt metadata incomplete")
	}
	developer := g.Developer.Name
	if developer == "" {
		developer = g.Developer.Username
	}
	m := gameMetadata{Title: g.Title, Description: description, Cover: g.Thumbnail.URL, Developer: developer, Source: "Game Jolt", SourceURL: fnafMovieGameJoltURL, Fetched: time.Now()}
	overview, err := catalogRead(ctx, "https://gamejolt.com/site-api/web/discover/games/overview/896445")
	if err != nil {
		return m, nil
	}
	var media struct {
		Payload struct {
			Items []struct {
				GameID    int    `json:"game_id"`
				MediaType string `json:"media_type"`
				Item      struct {
					ParentID int    `json:"parent_id"`
					Type     string `json:"type"`
					URL      string `json:"img_url"`
				} `json:"media_item"`
			} `json:"mediaItems"`
		} `json:"payload"`
	}
	if json.Unmarshal(overview, &media) == nil {
		for _, item := range media.Payload.Items {
			if item.GameID == 896445 && item.MediaType == "image" && item.Item.ParentID == 896445 && item.Item.Type == "game-screenshot" && allowedArtwork(item.Item.URL) {
				m.Screenshots = append(m.Screenshots, item.Item.URL)
				if len(m.Screenshots) >= 6 {
					break
				}
			}
		}
	}
	return m, nil
}

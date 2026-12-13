//go:build windows

package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const officialMinecraftJavaCover = "https://www.minecraft.net/content/dam/minecraftnet/games/minecraft/screenshots/PDP-Gallery_OV_2_16x9.jpg?v=1733855399835"
const officialMinecraftBedrockCover = "https://www.minecraft.net/content/dam/minecraftnet/games/minecraft/screenshots/PDP-Gallery_OV_6_16x9.jpg?v=1733855400702"

func minecraftEdition(game gameFolder) string {
	if game.Source == "minecraft" && (game.SourceID == "java" || game.SourceID == "bedrock") {
		return game.SourceID
	}
	if game.Source != "microsoft" {
		return ""
	}
	if strings.Contains(strings.ToLower(game.SourceID), "minecraftuwp") {
		return "bedrock"
	}
	switch normalizedGameTitle(game.Name) {
	case "minecraftforwindows", "minecraftbedrockedition":
		return "bedrock"
	}
	return ""
}

func officialMinecraftMetadata(game gameFolder) (gameMetadata, bool) {
	edition := minecraftEdition(game)
	if edition == "" {
		return gameMetadata{}, false
	}
	copy := game
	copy.SourceID = edition
	return minecraftCatalog(copy), true
}

func minecraftCatalog(game gameFolder) gameMetadata {
	const assets = "https://www.minecraft.net/content/dam/minecraftnet/games/minecraft/"
	// Use two distinct official landscape gameplay images rather than the
	// shared Java/Bedrock bundle key art that made both library cards look alike.
	description := "Explora mundos de bloques, construye y sobrevive. Java Edition para PC permite jugar en servidores Java y ampliar el juego con mods de la comunidad."
	cover := officialMinecraftJavaCover
	if game.SourceID == "bedrock" {
		description = "Explora, construye y sobrevive en Minecraft para Windows. Bedrock Edition permite jugar con amigos en otras plataformas compatibles y acceder al Marketplace desde el juego."
		cover = officialMinecraftBedrockCover
	}
	if metadataEnglish.Load() {
		description = "Explore block worlds, build and survive. Java Edition for PC supports Java servers and community mods."
		if game.SourceID == "bedrock" {
			description = "Explore, build and survive in Minecraft for Windows. Bedrock Edition supports cross-platform play and the in-game Marketplace."
		}
	}
	return gameMetadata{
		Title: game.Name, Description: description, Developer: "Mojang Studios", Source: "Minecraft",
		SourceURL:   "https://www.minecraft.net/en-us/store/minecraft-java-bedrock-edition-pc",
		Cover:       cover,
		Screenshots: []string{assets + "screenshots/PDP-Gallery_OV_1_16x9.jpg", assets + "screenshots/PDP-Gallery_OV_2_16x9.jpg", assets + "screenshots/PDP-Gallery_OV_5_16x9.jpg"},
		Fetched:     time.Now(),
	}
}

func robloxCatalog(ctx context.Context) gameMetadata {
	const product = "9PMF91N3LZ3M"
	lang := "es-es"
	if metadataEnglish.Load() {
		lang = "en-us"
	}
	data, err := catalogReadRetry(ctx, "https://displaycatalog.mp.microsoft.com/v7.0/products?bigIds="+product+"&market=ES&languages="+lang)
	if err != nil {
		return gameMetadata{}
	}
	var response struct {
		Products []struct {
			ProductID           string `json:"ProductId"`
			LocalizedProperties []struct {
				ShortDescription, ProductDescription string
				Images                               []struct{ ImagePurpose, URI string }
			}
		}
	}
	if json.Unmarshal(data, &response) != nil || len(response.Products) != 1 || !strings.EqualFold(response.Products[0].ProductID, product) || len(response.Products[0].LocalizedProperties) == 0 {
		return gameMetadata{}
	}
	entry := response.Products[0].LocalizedProperties[0]
	m := gameMetadata{Title: "Roblox", Description: catalogText(entry.ShortDescription), Source: "Microsoft Store", SourceURL: "https://apps.microsoft.com/detail/" + product, Developer: "Roblox Corporation", Fetched: time.Now()}
	if m.Description == "" {
		m.Description = catalogText(entry.ProductDescription)
	}
	seen := map[string]bool{}
	for _, img := range entry.Images {
		target := img.URI
		if strings.HasPrefix(target, "//") {
			target = "https:" + target
		}
		if !strings.HasPrefix(target, "https://store-images.s-microsoft.com/") || seen[target] {
			continue
		}
		seen[target] = true
		if img.ImagePurpose == "SuperHeroArt" {
			m.Cover = target
		}
		if img.ImagePurpose == "Screenshot" && len(m.Screenshots) < 6 {
			m.Screenshots = append(m.Screenshots, target)
		}
	}
	if m.Cover == "" && len(m.Screenshots) > 0 {
		m.Cover = m.Screenshots[0]
	}
	return m
}

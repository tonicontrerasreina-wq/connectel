//go:build windows

package main

import _ "embed"

// Keep the two edition covers available before any network request completes.
//
//go:embed official_covers/minecraft_java.jpg
var bundledMinecraftJavaCover []byte

//go:embed official_covers/minecraft_bedrock.jpg
var bundledMinecraftBedrockCover []byte

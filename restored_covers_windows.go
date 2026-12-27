//go:build windows

package main

import _ "embed"

// Egging On and Photomaly use their recovered November 28/29 Steam covers.
// UEBS 2 uses its Steam header: the store search does not know that name.
// HITMAN 3 uses its original titled key art, not World of Assassination art.
// Bundle the actual bytes so a provider refresh, missing disk cache or broken
// CDN URL cannot replace the explicitly selected library covers.
//
//go:embed restored_covers/hitman3.jpg
var restoredHitmanCover []byte

//go:embed restored_covers/egging_on.jpg
var restoredEggingCover []byte

//go:embed restored_covers/photomaly.jpg
var restoredPhotomalyCover []byte

//go:embed restored_covers/uebs2.jpg
var restoredUebsCover []byte

const restoredHitmanURL = "https://cdn.staticneo.com/ew/0/0b/Hitman3_Banner.jpg"
const restoredEggingURL = "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/2897610/header.jpg?t=1793285588"
const restoredPhotomalyURL = "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/4286120/18b61f7a1390d9f0d80c5d9058a8f1ee78884fef/header.jpg?t=1793034624"
const restoredUebsURL = "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/1468720/header.jpg?t=1736286994"

func restoredCoverURL(name string) string {
	switch normalizedGameTitle(name) {
	case "hitman3":
		return restoredHitmanURL
	case "eggingon":
		return restoredEggingURL
	case "photomaly":
		return restoredPhotomalyURL
	}
	switch storeTitleKey(name) { // Also with the number in Roman numerals.
	case "uebs2", "ultimateepicbattlesimulator2":
		return restoredUebsURL
	}
	return ""
}

func bundledCoverBytes(target string) []byte {
	switch target {
	case restoredHitmanURL:
		return restoredHitmanCover
	case restoredEggingURL:
		return restoredEggingCover
	case restoredPhotomalyURL:
		return restoredPhotomalyCover
	case restoredUebsURL:
		return restoredUebsCover
	case officialMinecraftJavaCover:
		return bundledMinecraftJavaCover
	case officialMinecraftBedrockCover:
		return bundledMinecraftBedrockCover
	}
	return nil
}

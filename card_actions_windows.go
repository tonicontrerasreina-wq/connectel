//go:build windows

package main

type gameCardAction struct {
	label, key, text, action string
	game                     gameFolder
	primary                  bool
}

func drawTelegramCardActions(hdc uintptr, card rect, top, bottom int, telegram gameFolder, installs, installed, installing []gameFolder) {
	local := localFiles(telegram)
	var actions []gameCardAction
	if local.play != "" {
		actions = append(actions, gameCardAction{label: "Jugar", key: "local_play_quick", text: telegram.Name, primary: true})
		if local.folder != "" {
			actions = append(actions, gameCardAction{label: "Desinstalar", key: "local_uninstall_quick", text: telegram.Name})
		}
	}
	if telegram.FileCount > 0 && local.play == "" {
		actions = append(actions, gameCardAction{label: "Descargar", key: "download_game_quick", text: telegram.Name, primary: local.play == ""})
	}
	if len(installs) > 0 {
		actions = append(actions, gameCardAction{label: "Instalar", key: "provider", action: "install", game: installs[0], primary: true})
	}
	for _, game := range installed {
		label := providerLabel(game.Source)
		actions = append(actions, gameCardAction{label: "Jugar " + label, key: "provider", action: "play", game: game, primary: true})
		if game.Source != "microsoft" && game.Source != "minecraft" {
			actions = append(actions, gameCardAction{label: "Desinstalar " + label, key: "provider", action: "uninstall", game: game})
		}
	}
	for _, game := range installing {
		actions = append(actions, gameCardAction{label: providerLabel(game.Source) + " · " + installProgressLabel(game), key: "installing"})
	}
	if len(actions) == 0 {
		return
	}
	columns := min(3, len(actions))
	rows := (len(actions) + columns - 1) / columns
	for i, action := range actions {
		row, col := i/columns, i%columns
		count := min(columns, len(actions)-row*columns)
		width := (card.Right - card.Left - 24 - int32(6*(count-1))) / int32(count)
		x := card.Left + 12 + int32(col)*(width+6)
		y := card.Bottom - 10 - int32((rows-row)*38)
		button := rect{x, y, x + width, y + 32}
		if action.primary {
			drawGameActionButton(hdc, button, action.label)
		} else {
			drawButton(hdc, button, action.label, false)
		}
		if action.key == "installing" {
			continue
		}
		if action.key == "provider" {
			g := action.game
			providerHits = append(providerHits, hitRect{R: visibleCardRect(button, top, bottom), Key: g.Source, Text: g.Name, SourceID: g.SourceID, LauncherID: g.LauncherID, Action: action.action})
		} else {
			quickDownloadHits = append(quickDownloadHits, hitRect{R: visibleCardRect(button, top, bottom), Key: action.key, Text: action.text})
		}
	}
}

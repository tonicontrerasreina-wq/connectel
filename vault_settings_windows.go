//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type vaultPreferences struct {
	SetupDone               bool                         `json:"setup_done"`
	Light                   bool                         `json:"light"`
	Enabled                 map[string]bool              `json:"enabled"`
	Name                    string                       `json:"name,omitempty"`
	Monogram                string                       `json:"monogram,omitempty"`
	BrandVersion            int                          `json:"brand_version"`
	SortOrder               string                       `json:"sort_order,omitempty"`
	Language                string                       `json:"language,omitempty"`
	DownloadPath            string                       `json:"download_path,omitempty"`
	PortablePath            string                       `json:"portable_path,omitempty"`
	InstalledPath           string                       `json:"installed_path,omitempty"`
	TurboDownload           bool                         `json:"turbo_download,omitempty"`
	DownloadMode            string                       `json:"download_mode,omitempty"`
	DownloadConnections     int                          `json:"download_connections,omitempty"`
	DownloadLimitKiB        int                          `json:"download_limit_kib,omitempty"`
	GameExecutables         map[string]string            `json:"game_executables,omitempty"`
	GameLaunchModes         map[string]localLaunchChoice `json:"game_launch_modes,omitempty"`
	DisablePlaytimeTracking bool                         `json:"disable_playtime_tracking,omitempty"`
	PlaytimeAutostart       bool                         `json:"playtime_autostart,omitempty"`
	GridView                bool                         `json:"grid_view,omitempty"`
	CloseMode               string                       `json:"close_mode,omitempty"`
	Favorites               []string                     `json:"favorites,omitempty"`
	Hidden                  []string                     `json:"hidden,omitempty"`
	Collections             []gameCollection             `json:"collections,omitempty"`
	OwnGames                []ownGame                    `json:"own_games,omitempty"`
	CollectionsOpen         bool                         `json:"collections_open,omitempty"`
	PinnedEntries           []string                     `json:"pinned_entries,omitempty"`
	PrivacyNoticeSeen       bool                         `json:"privacy_notice_seen,omitempty"`
	HideFromServer           bool                         `json:"hide_from_admin,omitempty"`
	ClosedMessage           string                       `json:"closed_message,omitempty"`
}

var vaultSources = []string{"telegram", "steam", "epic", "ubisoft", "ea", "microsoft", "minecraft"}
var vaultPrefs vaultPreferences
var settingsVisible bool
var headerButtonLastClick = map[string]time.Time{}
var themeTransition *glassSurface
var themeTransitionStart time.Time
var transitionOrigin point

func startRadialTransition(x, y int32) {
	if frameBuffer == nil {
		return
	}
	themeTransition.close()
	themeTransition = makeGlassSurface(frameBuffer.width, frameBuffer.height, nil)
	if themeTransition == nil {
		return
	}
	pBitBlt.Call(themeTransition.dc, 0, 0, uintptr(frameBuffer.width), uintptr(frameBuffer.height), frameBuffer.dc, 0, 0, srccopy)
	transitionOrigin = point{x, y}
	themeTransitionStart = time.Now()
	pShowWindowCtl.Call(searchHWND, swHide)
	pSetTimer.Call(mainHWND, 19, 16, 0)
}

var settingsSource = "telegram"
var guideVisible, identityVisible bool
var brandNameHWND, brandLogoHWND uintptr

const connectelName = "Connectel"

func vaultBrand() (string, string) {
	return nonEmpty(vaultPrefs.Name, connectelName), nonEmpty(vaultPrefs.Monogram, "C")
}

var darkVaultColors = [...]uintptr{cBG, cSearch, cSidebar, cPanel, cPanel2, cLine, cText, cMuted, cAccent, cAccent2, cWarn, cDanger}

func applyVaultTheme(hwnd uintptr) {
	colors := darkVaultColors
	if vaultPrefs.Light {
		colors = [...]uintptr{rgb(243, 245, 252), rgb(230, 234, 247), rgb(235, 238, 249), rgb(255, 255, 255), rgb(223, 228, 245), rgb(194, 202, 227), rgb(18, 22, 38), rgb(80, 88, 116), rgb(62, 76, 230), rgb(52, 66, 214), rgb(116, 70, 12), rgb(152, 33, 58)}
	}
	cBG, cSearch, cSidebar, cPanel, cPanel2, cLine, cText, cMuted, cAccent, cAccent2, cWarn, cDanger = colors[0], colors[1], colors[2], colors[3], colors[4], colors[5], colors[6], colors[7], colors[8], colors[9], colors[10], colors[11]
	for key, card := range staticGameCards {
		card.close()
		delete(staticGameCards, key)
	}
	disposeShelf()
	clearRoundedArtwork()
	for key, surface := range platformIconSurfaces {
		surface.close()
		delete(platformIconSurfaces, key)
	}
	for key, surface := range glassSurfaces {
		surface.close()
		delete(glassSurfaces, key)
	}
	if searchBrush != 0 {
		pDeleteObject.Call(searchBrush)
	}
	if editBrush != 0 {
		pDeleteObject.Call(editBrush)
	}
	searchBrush, _, _ = pCreateSolidBrush.Call(cSearch)
	editBrush, _, _ = pCreateSolidBrush.Call(cPanel2)
	styleGlassWindow(hwnd)
}

func vaultPreferencesPath() string {
	return filepath.Join(os.Getenv("APPDATA"), "TelegramFileDownloader", "vault-preferences.json")
}
func loadVaultPreferences(path string) vaultPreferences {
	p := vaultPreferences{}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &p)
	}
	p.Language = "es"
	if p.SortOrder == "playtime" {
		p.SortOrder = "last_played"
	}
	if p.DownloadMode == "" && p.TurboDownload {
		p.DownloadMode = "auto"
	}
	if p.BrandVersion == 0 {
		p.Name, p.Monogram, p.BrandVersion = "", "", 1
	}
	if p.Enabled == nil {
		p.Enabled = map[string]bool{}
		_, oldConfig := os.Stat(filepath.Join(filepath.Dir(path), "config.json"))
		_, oldLibrary := os.Stat(filepath.Join(filepath.Dir(path), "providers_cache.json"))
		existing := oldConfig == nil || oldLibrary == nil
		for _, source := range vaultSources {
			p.Enabled[source] = existing
		}
	}
	return p
}
func saveVaultPreferences(path string, p vaultPreferences) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "vault-preferences-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(p)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}
func vaultSourceEnabled(source string) bool {
	return source == "all" || source == "offers" || source == localSource || specialFilter(source) || vaultPrefs.Enabled == nil || vaultPrefs.Enabled[source]
}

func handleVaultSettingsAction(key string) bool {
	if key == "vault_settings" || key == "vault_theme" {
		if time.Since(headerButtonLastClick[key]) < 500*time.Millisecond {
			return true
		}
		headerButtonLastClick[key] = time.Now()
	}
	switch {
	case key == "vault_settings":
		if settingsVisible {
			return handleVaultSettingsAction("vault_home")
		}
		if frameBuffer != nil {
			startRadialTransition(int32(frameBuffer.width-46), 41)
		}
		settingsVisible = true
	case key == "vault_done":
		if settingsSource == "game_paths" {
			settingsSource = "telegram"
			break
		}
		if identityVisible {
			identityVisible, settingsVisible = false, false
			break
		}
		if guideVisible {
			if settingsSource == "folders" {
				settingsSource = "telegram"
			}
			guideVisible = false
			break
		}
		fallthrough
	case key == "vault_home":
		if settingsVisible && frameBuffer != nil {
			startRadialTransition(int32(frameBuffer.width-46), 41)
			clickAnimationKey, clickAnimationStart = "vault_settings", time.Now()
			pSetTimer.Call(mainHWND, 20, wheelFrameInterval(mainHWND), 0)
		}
		next := vaultPrefs
		next.SetupDone = true
		if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
			setActionResult(err, "")
			return true
		}
		vaultPrefs = next
		settingsVisible = false
		guideVisible, identityVisible = false, false
	case key == "vault_theme":
		if frameBuffer != nil {
			startRadialTransition(int32(frameBuffer.width-98), 41)
		}
		clickAnimationKey, clickAnimationStart = "vault_theme", time.Now()
		pSetTimer.Call(mainHWND, 20, wheelFrameInterval(mainHWND), 0)
		next := vaultPrefs
		next.Light = !next.Light
		if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
			setActionResult(err, "")
			return true
		}
		vaultPrefs = next
		applyVaultTheme(mainHWND)
		pInvalidateRect.Call(searchHWND, 0, 1)
	case key == "vault_prism":
		go openPrismLauncher()
	case key == "vault_paths":
		settingsSource, guideVisible = "game_paths", false
	case key == "vault_playtime":
		settingsSource, guideVisible = "playtime", false
	case key == "vault_update_check":
		startAutomaticUpdateCheck()
	case key == "vault_playtime_tracking" || key == "vault_playtime_autostart":
		next := vaultPrefs
		if key == "vault_playtime_tracking" {
			next.DisablePlaytimeTracking = !next.DisablePlaytimeTracking
			if next.DisablePlaytimeTracking && next.PlaytimeAutostart {
				if err := configurePlaytimeAutostart(false); err != nil {
					setActionResult(err, "")
					return true
				}
				next.PlaytimeAutostart = false
			}
		} else {
			if next.DisablePlaytimeTracking {
				return true
			}
			if err := configurePlaytimeAutostart(!next.PlaytimeAutostart); err != nil {
				setActionResult(err, "")
				return true
			}
			next.PlaytimeAutostart = !next.PlaytimeAutostart
		}
		if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
			setActionResult(err, "")
			return true
		}
		vaultPrefs = next
		if !next.DisablePlaytimeTracking {
			ensurePlaytimeWatcher()
		}
	case key == "vault_path_download" || key == "vault_path_portable" || key == "vault_path_installed":
		next := vaultPrefs
		var target *string
		var title string
		switch key {
		case "vault_path_download":
			target, title = &next.DownloadPath, "Guardar descargas de Telegram en"
		case "vault_path_portable":
			target, title = &next.PortablePath, "Buscar juegos descomprimidos en"
		default:
			target, title = &next.InstalledPath, "Buscar juegos instalados en"
		}
		if folder := chooseLocalGameFolder(title); folder != "" {
			*target = folder
			if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
				setActionResult(err, "")
				return true
			}
			vaultPrefs = next
			updateLocalLocations(next)
		}
	case key == "vault_guide":
		guideVisible = true
	case key == "vault_folders_guide":
		settingsSource, guideVisible = "folders", true
	case key == "vault_guide_back":
		if settingsSource == "folders" {
			settingsSource = "telegram"
		}
		guideVisible = false
	case key == "vault_guide_link":
		openDetailsURL(vaultGuides[settingsSource].url)
	case key == "vault_minecraft_download":
		openDetailsURL("https://www.minecraft.net/es-es/download")
	case key == "vault_brand":
		settingsVisible, identityVisible = true, true
		name, logo := vaultBrand()
		setWindowText(brandNameHWND, name)
		setWindowText(brandLogoHWND, logo)
	case key == "vault_brand_save":
		next := vaultPrefs
		next.Name = strings.TrimSpace(getWindowText(brandNameHWND))
		next.Monogram = strings.TrimSpace(getWindowText(brandLogoHWND))
		if len([]rune(next.Name)) > 32 || len([]rune(next.Monogram)) > 2 {
			setActionResult(errors.New("Usa un nombre de hasta 32 caracteres y un monograma de hasta dos."), "")
			return true
		}
		if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
			setActionResult(err, "")
			return true
		}
		vaultPrefs = next
		identityVisible, settingsVisible = false, false
	case key == "vault_telegram_api":
		openDetailsURL("https://my.telegram.org/apps")
	case key == "vault_steam":
		go actionPost("/api/providers/steam/connect", map[string]any{}, "Steam detectado")
	case strings.HasPrefix(key, "vault_info_"):
		settingsSource = strings.TrimPrefix(key, "vault_info_")
		guideVisible = false
	case strings.HasPrefix(key, "vault_toggle_"):
		settingsSource = strings.TrimPrefix(key, "vault_toggle_")
		next := vaultPrefs
		next.Enabled = map[string]bool{}
		for source, on := range vaultPrefs.Enabled {
			next.Enabled[source] = on
		}
		next.Enabled[settingsSource] = !vaultSourceEnabled(settingsSource)
		if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
			setActionResult(err, "")
			return true
		}
		vaultPrefs = next
		ns.Lock()
		if !vaultSourceEnabled(ns.Filter) && ns.CurrentGame == "" {
			ns.Filter = "all"
			ns.ScrollY = 0
		}
		st := ns.Status
		ns.Unlock()
		if settingsSource == "telegram" && next.Enabled["telegram"] && st.State == "telegram_disabled" {
			go actionPost("/api/retry", map[string]any{"clear_chat": false}, "Conectando Telegram…")
		} else if settingsSource == "telegram" && next.Enabled["telegram"] && st.State == "ready" {
			go actionPost("/api/rescan", map[string]any{}, "Actualizando Telegram…")
		} else if settingsSource != "telegram" && next.Enabled[settingsSource] {
			go actionPost("/api/providers/refresh", map[string]any{}, "Actualizando plataformas…")
		}
	default:
		return false
	}
	scrollAnimating = false
	layoutControls(mainHWND)
	pInvalidateRect.Call(mainHWND, 0, 0)
	return true
}

func drawSettingsButton(hdc uintptr, r rect, label, key string, accent bool) {
	drawButton(hdc, r, label, accent)
	actionHits = append(actionHits, hitRect{R: r, Key: key})
}
func drawHeaderIcon(hdc uintptr, r rect, kind string, angle float64, color uintptr) {
	const n = 28
	at := rect{(r.Left+r.Right)/2 - 14, (r.Top+r.Bottom)/2 - 14, (r.Left+r.Right)/2 + 14, (r.Top+r.Bottom)/2 + 14}
	still := iconKey{"header-" + kind, n, color}
	if s := iconSurfaces[still]; s != nil && angle == 0 {
		glassBlend(hdc, at, s, 255)
		return
	}
	pixels := make([]byte, n*n*4)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			inside := 0
			for sy := 0; sy < 4; sy++ {
				for sx := 0; sx < 4; sx++ {
					px := (float64(x) + (float64(sx)+.5)/4 - 14) / 14
					py := (float64(y) + (float64(sy)+.5)/4 - 14) / 14
					if kind != "gear" {
						c, s := math.Cos(angle), math.Sin(angle)
						px, py = px*c+py*s, -px*s+py*c
					}
					d := math.Hypot(px, py)
					yes := false
					switch kind {
					case "gear":
						radius := .69
						if math.Cos(8*(math.Atan2(py, px)-angle)) > .22 {
							radius = .89
						}
						yes = d < radius && d > .31
					case "sun":
						yes = d < .47
						for k := 0; k < 8; k++ {
							a := float64(k) * math.Pi / 4
							u := px*math.Cos(a) + py*math.Sin(a)
							v := -px*math.Sin(a) + py*math.Cos(a)
							if u > .57 && u < .89 && math.Abs(v) < .075 {
								yes = true
							}
						}
					case "moon":
						yes = d < .75 && math.Hypot(px-.35, py+.28) > .66
					}
					if yes {
						inside++
					}
				}
			}
			a := byte(inside * 255 / 16)
			i := (y*n + x) * 4
			pixels[i] = byte((color >> 16 & 255) * uintptr(a) / 255)
			pixels[i+1] = byte((color >> 8 & 255) * uintptr(a) / 255)
			pixels[i+2] = byte((color & 255) * uintptr(a) / 255)
			pixels[i+3] = a
		}
	}
	s := makeGlassSurface(n, n, pixels)
	if s == nil {
		return
	}
	glassBlend(hdc, at, s, 255)
	if angle != 0 || iconSurfaces[still] != nil {
		s.close()
		return
	}
	iconSurfaces[still] = s
}
func drawVaultHeaderActions(hdc uintptr, w int) int {
	right := int32(w - 24)
	r := rect{right - 44, 22, right, 60}
	gearColor := cText
	angle := 0.0
	if clickAnimationKey == "vault_settings" && time.Since(clickAnimationStart) < 400*time.Millisecond {
		progress := time.Since(clickAnimationStart).Seconds() / 0.4
		pulse := math.Sin(math.Pi * progress)
		angle = 2 * math.Pi * (1 - math.Pow(1-progress, 3))
		gearColor = glassMix(cText, cAccent2, 0.65*pulse)
	}
	drawHeaderIcon(hdc, r, "gear", angle, gearColor)
	actionHits = append(actionHits, hitRect{R: r, Key: "vault_settings"})
	label := "sun"
	if vaultPrefs.Light {
		label = "moon"
	}
	r = rect{right - 96, 22, right - 52, 60}
	themeAngle := 0.0
	if clickAnimationKey == "vault_theme" && time.Since(clickAnimationStart) < 400*time.Millisecond {
		p := math.Max(0, time.Since(clickAnimationStart).Seconds()/0.4)
		themeAngle = 2 * math.Pi * (1 - math.Pow(1-p, 3))
		if p < .5 {
			if label == "sun" {
				label = "moon"
			} else {
				label = "sun"
			}
		}
	}
	drawHeaderIcon(hdc, r, label, themeAngle, cText)
	actionHits = append(actionHits, hitRect{R: r, Key: "vault_theme"})
	return int(right) - 236
}

func drawVaultSettings(hdc uintptr, w, h int, st appStatus) {
	if identityVisible {
		drawVaultIdentity(hdc, w, h)
		return
	}
	title, intro := "Ajustes", "Selecciona una plataforma para conectarla o consultar sus pasos."
	if !vaultPrefs.SetupDone {
		title = "Configura Connectel"
		intro = "Elige tus plataformas. Selecciona un nombre para ver cómo conectarla."
	}
	drawVaultSettingsBack(hdc)
	text(hdc, title, rect{138, 20, int32(w - 270), 56}, fontTitle, cText, dtSingleLine|dtVCenter)
	drawVaultHeaderActions(hdc, w)
	text(hdc, intro, rect{28, 62, int32(w - 28), 88}, fontBody, cMuted, dtSingleLine|dtVCenter)
	left := int32(28)
	split := int32(w/2 - 36)
	right := int32(w - 28)
	drawGlassPanel(hdc, rect{left, 104, split, 570}, 22, 0)
	drawGlassPanel(hdc, rect{split + 16, 104, right, 570}, 22, 0)
	for i, source := range vaultSources {
		y := int32(116 + i*54)
		row := rect{left + 10, y, split - 10, y + 46}
		if settingsSource == source {
			roundFill(hdc, row, cPanel2, 12)
		}
		drawProviderIcon(hdc, rect{row.Left + 12, y + 12, row.Left + 34, y + 34}, source)
		text(hdc, providerLabel(source), rect{row.Left + 45, y, row.Right - 110, y + 46}, fontBody, cText, dtSingleLine|dtVCenter)
		actionHits = append(actionHits, hitRect{R: rect{row.Left, y, row.Right - 103, y + 46}, Key: "vault_info_" + source})
		label := "Desactivado"
		on := vaultSourceEnabled(source)
		if on {
			label = "✓ Activado"
		}
		drawSettingsButton(hdc, rect{row.Right - 100, y + 5, row.Right - 4, y + 41}, label, "vault_toggle_"+source, on)
	}
	activity := rect{left + 10, 508, split - 10, 548}
	if remoteServerURL != "" {
		activity.Right = (left+split)/2 - 4
		drawSettingsButton(hdc, rect{activity.Right + 8, 508, split - 10, 548}, "Privacidad", "vault_privacy", settingsSource == "privacy")
	}
	drawSettingsButton(hdc, activity, "Actividad reciente", "vault_playtime", settingsSource == "playtime")
	x := split + 36
	if settingsSource == "privacy" {
		drawPrivacySettings(hdc, x, right)
		drawVaultHomeButton(hdc, right, h)
		return
	}
	if settingsSource == "playtime" {
		text(hdc, "Jugados recientemente", rect{x, 117, right - 20, 151}, fontCard, cText, dtSingleLine|dtVCenter)
		text(hdc, "Connectel recuerda cuándo abriste un juego y detecta juegos conocidos que se ejecutan en este PC, incluso fuera de la aplicación.", rect{x, 161, right - 22, 245}, fontBody, cMuted, dtWordBreak)
		label := "✓ Detectar juegos abiertos"
		if vaultPrefs.DisablePlaytimeTracking {
			label = "Detección desactivada"
		}
		drawSettingsButton(hdc, rect{x, 273, right - 20, 312}, label, "vault_playtime_tracking", !vaultPrefs.DisablePlaytimeTracking)
		label = "Detectar al iniciar Windows"
		if vaultPrefs.PlaytimeAutostart {
			label = "✓ Detectar al iniciar Windows"
		}
		drawSettingsButton(hdc, rect{x, 327, right - 20, 366}, label, "vault_playtime_autostart", vaultPrefs.PlaytimeAutostart)
		text(hdc, "Los datos de procesos y sesiones permanecen en este ordenador.", rect{x, 390, right - 20, 435}, fontSmall, cMuted, dtWordBreak)
		drawVaultHomeButton(hdc, right, h)
		return
	}
	if settingsSource == "game_paths" {
		text(hdc, "Carpetas de juegos", rect{x, 117, right - 20, 151}, fontCard, cText, dtSingleLine|dtVCenter)
		download, portable, installed := gameLocations(vaultPrefs)
		for i, row := range [][3]string{
			{"Descargas de Telegram", download, "vault_path_download"},
			{"Juegos de carpeta (descomprimidos)", portable, "vault_path_portable"},
			{"Juegos instalados con instalador", installed, "vault_path_installed"},
		} {
			y := int32(166 + i*88)
			text(hdc, row[0], rect{x, y, right - 22, y + 25}, fontBody, cText, dtSingleLine)
			text(hdc, row[1], rect{x, y + 27, right - 130, y + 63}, fontSmall, cMuted, dtSingleLine|dtVCenter|0x4000) // DT_PATH_ELLIPSIS
			drawSettingsButton(hdc, rect{right - 120, y + 24, right - 20, y + 60}, "Cambiar…", row[2], false)
		}
		drawSettingsButton(hdc, rect{x, 444, right - 20, 480}, "Abrir carpeta de descargas", "folder", false)
		drawVaultHomeButton(hdc, right, h)
		return
	}
	if guideVisible {
		guide := vaultGuides[settingsSource]
		if vaultPrefs.Language == "en" {
			if steps := vaultGuidesEnglish[settingsSource]; len(steps) > 0 {
				guide.steps = steps
			}
		}
		drawSettingsButton(hdc, rect{x, 116, x + 95, 150}, "← Volver", "vault_guide_back", false)
		guideTitle := "Cómo conectar " + providerLabel(settingsSource)
		if settingsSource == "folders" {
			guideTitle = "Cómo organizar las carpetas"
		}
		text(hdc, guideTitle, rect{x + 105, 116, right - 15, 150}, fontCard, cText, dtSingleLine|dtVCenter|dtEndEllipsis)
		for i, step := range guide.steps {
			y := int32(158 + i*43)
			text(hdc, fmt.Sprintf("%d.", i+1), rect{x, y, x + 22, y + 39}, fontSmall, cAccent2, dtSingleLine)
			text(hdc, strings.ReplaceAll(step, "Vault", "Connectel"), rect{x + 24, y, right - 18, y + 41}, fontSmall, cText, dtWordBreak)
		}
		if guide.label != "" {
			linkY := int32(max(464, 158+len(guide.steps)*43))
			drawSettingsButton(hdc, rect{x, linkY, right - 20, linkY + 38}, guide.label, "vault_guide_link", true)
		}
		if settingsSource == "minecraft" {
			drawSettingsButton(hdc, rect{x, 520, right - 20, 556}, "Descargar Minecraft Launcher", "vault_minecraft_download", false)
		}
		drawVaultHomeButton(hdc, right, h)
		return
	}
	text(hdc, providerLabel(settingsSource), rect{x, 120, right - 15, 154}, fontCard, cText, dtSingleLine|dtVCenter)
	instructions := map[string]string{
		"telegram":  "Inicia sesión con tu QR; no hace falta Telegram Desktop. Connectel viene preparado para @connectel_telegram · tema juegos. Cada persona usa su propia sesión de Telegram.",
		"steam":     "Abre Steam e inicia sesión en tu cuenta. Vault detecta la instalación y consulta los datos de la biblioteca disponibles.",
		"epic":      "Inicia sesión en la página de Epic. Cuando se abra la página con el código, copia el valor de authorizationCode sin las comillas. Pégalo aquí y pulsa Confirmar código de Epic.",
		"ubisoft":   "Abre Ubisoft Connect, inicia sesión y entra en Biblioteca. Después pulsa Actualizar biblioteca.",
		"ea":        "Abre EA app con tu cuenta y pulsa Sincronizar EA app. Deja que EA cargue su biblioteca.",
		"microsoft": "Instala tus videojuegos desde Microsoft Store o Xbox en Windows. Vault detecta las instalaciones compatibles.",
		"minecraft": "Abre el launcher oficial para que Vault detecte Java y Bedrock. Para jugar Java desde Vault, configura tu cuenta y tus instancias en Prism Launcher.",
	}
	text(hdc, strings.ReplaceAll(instructions[settingsSource], "Vault", "Connectel"), rect{x, 161, right - 25, 233}, fontBody, cMuted, dtWordBreak)
	y := int32(240)
	button := func(label, key string, accent bool) {
		drawSettingsButton(hdc, rect{x, y, right - 20, y + 36}, label, key, accent)
		y += 44
	}
	if vaultSourceEnabled(settingsSource) {
		switch settingsSource {
		case "telegram":
			if st.User != "" {
				button("Sesión local detectada · Editar origen", "telegram_source", true)
			} else {
				button("Conectar Telegram", "telegram_auth", true)
				button("Elegir chat y tema", "telegram_source", false)
				if st.State == "needs_credentials" {
					button("Obtener API ID y hash", "vault_telegram_api", false)
				}
			}
			if st.User != "" {
				button("Motor nativo de descarga", "telegram_native_auth", false)
			}
			button("Diagnóstico Telegram", "telegram_diagnostic", false)
		case "steam":
			button("Detectar Steam", "vault_steam", true)
		case "epic":
			label := "Conectar Epic"
			if st.EpicConnected {
				label = "Reconectar Epic"
			}
			button(label, "epic_connect", true)
			if st.EpicAuthPending {
				y += 44
				button("Confirmar código de Epic", "epic_submit", true)
			}
		case "ubisoft":
			button("Actualizar biblioteca de Ubisoft", "refresh", true)
			button("Diagnóstico Ubisoft", "ubisoft_diagnostic", false)
		case "ea":
			button("Sincronizar EA app", "ea_sync", true)
			button("Diagnóstico EA", "ea_diagnostic", false)
		case "minecraft":
			button("Abrir Prism Launcher", "vault_prism", false)
		case "microsoft":
			button("Detectar juegos instalados", "refresh", true)
		}
	} else {
		button("Activar "+providerLabel(settingsSource), "vault_toggle_"+settingsSource, true)
	}
	button("Cómo conectar "+providerLabel(settingsSource), "vault_guide", false)
	_, updateMessage := updateState()
	if updateMessage != "" {
		text(hdc, updateMessage, rect{x, 464, right - 20, 513}, fontSmall, cMuted, dtWordBreak)
	}
	modeLabel := "Descarga rápida por Wi-Fi"
	if vaultPrefs.DownloadMode == "normal" {
		modeLabel = "Descarga clásica de Telegram"
	}
	// Keep both controls inside the right panel. The previous absolute left
	// coordinate covered the "Actividad reciente" row and stole its clicks.
	modeRight := x + (right-20-x)*57/100
	drawSettingsButton(hdc, rect{x, 520, modeRight, 556}, modeLabel+"  ▾", "vault_turbo", vaultPrefs.DownloadMode != "normal")
	drawSettingsButton(hdc, rect{modeRight + 8, 520, right - 20, 556}, "Actualizar · v"+appVersion, "vault_update_check", false)
	drawSettingsButton(hdc, rect{28, int32(h - 62), 198, int32(h - 20)}, "Actualizar biblioteca", "refresh", false)
	drawSettingsButton(hdc, rect{210, int32(h - 62), 390, int32(h - 20)}, "Carpetas de juegos", "vault_paths", false)
	drawSettingsButton(hdc, rect{402, int32(h - 62), int32(min(702, w-290)), int32(h - 20)}, closeModes[closeModeIndex()].button+"  ▾", "vault_close_mode", false)
	if w >= 1240 {
		drawSettingsButton(hdc, rect{714, int32(h - 62), 924, int32(h - 20)}, "Atajos de teclado · F1", "vault_shortcuts", false)
	}
	drawVaultHomeButton(hdc, right, h)
}

func drawVaultSettingsBack(hdc uintptr) {
	drawSettingsButton(hdc, rect{28, 20, 124, 58}, "← Atrás", "vault_done", false)
}

func drawVaultHomeButton(hdc uintptr, right int32, h int) {
	name, logo := vaultBrand()
	if name == connectelName && logo == "C" {
		button := rect{right - 250, int32(h - 62), right, int32(h - 20)}
		drawSettingsButton(hdc, button, "Connectel · Inicio", "vault_home", true)
		drawProviderIcon(hdc, rect{button.Left + 13, button.Top + 7, button.Left + 41, button.Bottom - 7}, "connectel")
		return
	}
	drawSettingsButton(hdc, rect{right - 250, int32(h - 62), right, int32(h - 20)}, logo+"   "+name+" · Inicio", "vault_home", true)
}

func drawVaultIdentity(hdc uintptr, w, h int) {
	drawVaultSettingsBack(hdc)
	left := int32(w/2 - 252)
	drawGlassPanel(hdc, rect{left, 120, left + 504, 420}, 24, 0)
	text(hdc, "Nombre y logo", rect{left + 24, 140, left + 480, 180}, fontTitle, cText, dtSingleLine|dtVCenter)
	text(hdc, "Nombre de la aplicación", rect{left + 24, 190, left + 480, 218}, fontBody, cText, dtSingleLine)
	text(hdc, "Logo de texto, hasta dos caracteres", rect{left + 24, 270, left + 480, 298}, fontBody, cText, dtSingleLine)
	drawSettingsButton(hdc, rect{left + 24, 350, left + 172, 391}, "Cancelar", "vault_done", false)
	drawSettingsButton(hdc, rect{left + 329, 350, left + 480, 391}, "Guardar", "vault_brand_save", true)
}

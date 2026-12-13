//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"
)

type minecraftProfile struct {
	ID, Name, Version, Loader string
	Instance                  string
}

var javaProfile minecraftProfile

func minecraftProfiles(root string) []minecraftProfile {
	var launcher struct {
		Profiles map[string]struct {
			Name          string
			Type          string
			LastVersionID string
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, "launcher_profiles.json"))
	if err != nil || json.Unmarshal(raw, &launcher) != nil {
		return nil
	}
	var manifest struct {
		Latest struct{ Release, Snapshot string }
	}
	if raw, err := os.ReadFile(filepath.Join(root, "versions", "version_manifest_v2.json")); err == nil {
		_ = json.Unmarshal(raw, &manifest)
	}
	var profiles []minecraftProfile
	for id, entry := range launcher.Profiles {
		p := minecraftProfile{ID: id, Name: entry.Name, Version: entry.LastVersionID}
		if p.Version == "" {
			p.Version = entry.Type
		}
		switch strings.ToLower(p.Version) {
		case "latest-release":
			if p.Name == "" {
				p.Name = "Última versión"
			}
			p.Version = manifest.Latest.Release
		case "latest-snapshot":
			if p.Name == "" {
				p.Name = "Última snapshot"
			}
			p.Version = manifest.Latest.Snapshot
		}
		kind := strings.ToLower(entry.LastVersionID + " " + p.Name)
		switch {
		case strings.Contains(kind, "neoforge") || strings.Contains(kind, "neo forge"):
			p.Loader = "NeoForge"
		case strings.Contains(kind, "fabric"):
			p.Loader = "Fabric"
		case strings.Contains(kind, "quilt"):
			p.Loader = "Quilt"
		case strings.Contains(kind, "forge"):
			p.Loader = "Forge"
		}
		if p.Name == "" {
			p.Name = p.Version
		}
		if p.Name != "" {
			profiles = append(profiles, p)
		}
	}
	sort.Slice(profiles, func(i, j int) bool {
		if profiles[i].Name == profiles[j].Name {
			return profiles[i].ID < profiles[j].ID
		}
		return strings.ToLower(profiles[i].Name) < strings.ToLower(profiles[j].Name)
	})
	return profiles
}

func availableJavaProfiles() []minecraftProfile {
	profiles := minecraftProfiles(filepath.Join(os.Getenv("APPDATA"), ".minecraft"))
	_, root := prismLocation()
	for _, instance := range prismInstances(root) {
		matched := false
		for i := range profiles {
			if strings.EqualFold(profiles[i].Name, instance.Name) && profiles[i].Instance == "" {
				profiles[i].Instance = instance.Instance
				matched = true
				break
			}
		}
		if !matched {
			profiles = append(profiles, instance)
		}
	}
	return profiles
}

func savedJavaProfilePath() string {
	return filepath.Join(os.Getenv("APPDATA"), "TelegramFileDownloader", "minecraft-java-profile.json")
}

func loadJavaProfile(path string, profiles []minecraftProfile) minecraftProfile {
	var saved struct{ ID string }
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &saved) != nil {
		return minecraftProfile{}
	}
	for _, profile := range profiles {
		if profile.ID == saved.ID {
			return profile
		}
	}
	return minecraftProfile{}
}

func saveJavaProfile(path string, profile minecraftProfile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "java-profile-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(struct{ ID string }{profile.ID})
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func selectJavaProfile(bounds rect) bool {
	profiles := availableJavaProfiles()
	if len(profiles) == 0 {
		setActionResult(nil, "No hay perfiles guardados en Minecraft Launcher.")
		return false
	}
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return false
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	appendItem := user32.NewProc("AppendMenuW")
	for i, p := range profiles {
		label := p.Name
		flags := uintptr(0)
		if p.ID == javaProfile.ID {
			flags = 8
		}
		appendItem.Call(menu, flags, uintptr(i+1), uintptr(unsafe.Pointer(utf16(strings.ReplaceAll(label, "&", "&&")))))
	}
	anchor := point{X: bounds.Left, Y: bounds.Bottom}
	user32.NewProc("ClientToScreen").Call(mainHWND, uintptr(unsafe.Pointer(&anchor)))
	chosen, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100, intptr32(anchor.X), intptr32(anchor.Y), 0, mainHWND, 0)
	if chosen > 0 && chosen <= uintptr(len(profiles)) {
		profile := profiles[chosen-1]
		if err := saveJavaProfile(savedJavaProfilePath(), profile); err != nil {
			setActionResult(err, "")
			return false
		}
		javaProfile = profile
		for key, card := range staticGameCards {
			if card.game.Source == "minecraft" && card.game.SourceID == "java" {
				card.surface.close()
				delete(staticGameCards, key)
			}
		}
		pInvalidateRect.Call(mainHWND, 0, 0)
		return true
	}
	return false
}

func intptr32(value int32) uintptr { return uintptr(int(value)) }

func prismLocation() (string, string) {
	root := filepath.Join(os.Getenv("APPDATA"), "PrismLauncher")
	if exe, err := exec.LookPath("prismlauncher.exe"); err == nil {
		return exe, root
	}
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs")} {
		if base == "" {
			continue
		}
		exe := filepath.Join(base, "PrismLauncher", "prismlauncher.exe")
		if info, err := os.Stat(exe); err == nil && info.Mode().IsRegular() {
			return exe, root
		}
	}
	return "", root
}

func prismInstances(root string) []minecraftProfile {
	entries, _ := os.ReadDir(filepath.Join(root, "instances"))
	var profiles []minecraftProfile
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, "instances", entry.Name(), "instance.cfg"))
		if err != nil {
			continue
		}
		name := entry.Name()
		for _, line := range strings.Split(string(raw), "\n") {
			if value, ok := strings.CutPrefix(strings.TrimSpace(line), "name="); ok && value != "" {
				name = value
				break
			}
		}
		profiles = append(profiles, minecraftProfile{ID: "prism:" + entry.Name(), Name: name, Instance: entry.Name()})
	}
	return profiles
}

func startJavaProfile(profile minecraftProfile) {
	exe, root := prismLocation()
	if exe == "" {
		setActionResult(errors.New("Para iniciar Java desde Connectel, instala Prism Launcher y conecta tu cuenta allí."), "")
		return
	}
	instance := ""
	matches := 0
	for _, candidate := range prismInstances(root) {
		if profile.Instance != "" && candidate.Instance == profile.Instance ||
			profile.Instance == "" && strings.EqualFold(profile.Name, candidate.Name) {
			instance = candidate.Instance
			matches++
		}
	}
	if matches != 1 {
		setActionResult(errors.New("Elige una instancia de Prism o crea allí una con el mismo nombre que tu perfil."), "")
		return
	}
	cmd := exec.Command(exe, "--dir", root, "--launch", instance)
	if err := cmd.Start(); err != nil {
		setActionResult(err, "")
		return
	}
	recordGamePlayed("Minecraft: Java Edition")
	closeAfterGameLaunch()
	_ = cmd.Wait()
}

func openPrismLauncher() {
	exe, root := prismLocation()
	if exe == "" {
		setActionResult(errors.New("Prism Launcher no está instalado en una ruta reconocida."), "")
		return
	}
	cmd := exec.Command(exe, "--dir", root)
	if err := cmd.Start(); err != nil {
		setActionResult(err, "")
		return
	}
	setActionResult(nil, "Abriendo Prism Launcher…")
	_ = cmd.Wait()
}

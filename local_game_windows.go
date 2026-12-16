//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type localGameFiles struct{ play, setup, folder string }

func localFolderTitle(title string) string {
	title = cleanGameTitle(title)
	switch normalizedGameTitle(title) {
	case "xgta6", "gta6", "gtavi", "grandtheftautovi", "grandtheftauto6":
		return "Grand Theft Auto VI"
	}
	if stem, suffix, ok := strings.Cut(title, " - "); ok && strings.EqualFold(strings.TrimSpace(suffix), "Kryoto") {
		return stem
	}
	return title
}

func similarExecutableScore(a, b string) int {
	if len(a) < 6 || len(b) < 6 || len(a) > 120 || len(b) > 120 {
		return 0
	}
	digits := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, s)
	}
	if digits(a) != digits(b) {
		return 0
	}
	left, right := []rune(a), []rune(b)
	row := make([]int, len(right)+1)
	for i := range row {
		row[i] = i
	}
	for i, x := range left {
		previous := row[0]
		row[0] = i + 1
		for j, y := range right {
			cost := 1
			if x == y {
				cost = 0
			}
			next := min(row[j+1]+1, min(row[j]+1, previous+cost))
			previous, row[j+1] = row[j+1], next
		}
	}
	size := max(len(left), len(right))
	if distance := row[len(right)]; distance*4 <= size {
		return 79 - distance*40/size
	}
	return 0
}

func localTitleKey(title string) string {
	words := strings.Fields(strings.ToLower(cleanGameTitle(title)))
	var significant []string
	for _, word := range words {
		switch word {
		case "a", "an", "the", "with", "of":
		default:
			significant = append(significant, word)
		}
	}
	return normalizedGameTitle(strings.Join(significant, " "))
}

func matchesLocalGameDirectory(title, folder string) bool {
	left := normalizedGameTitle(localFolderTitle(title))
	right := normalizedGameTitle(localFolderTitle(folder))
	return left != "" && (left == right || sameStoreGameTitle(localFolderTitle(title), localFolderTitle(folder)))
}

var localGameState = struct {
	sync.Mutex
	files       map[string]localGameFiles
	generation  uint64
	revision    uint64
	chosen      map[string]string
	roots       [2]string
	executables map[string]string // Immutable preference snapshot, replaced under the lock.
	libraryBusy bool
	libraryScan time.Time
}{files: map[string]localGameFiles{}, chosen: map[string]string{}}

func skipLocalGameDirectory(name string) bool {
	switch strings.ToLower(name) {
	case "__redist", "_commonredist", "_redist", "redist", "redistributables", "prerequisites", "support", "easyanticheat", "crack", "md5", "directx", "vcredist", "battleye", "dotnet", "mono", "monobleedingedge", "__installer":
		return true
	}
	return false
}

func auxiliaryExecutable(name string) bool {
	if strings.HasPrefix(name, "unwise") {
		return true
	}
	for _, part := range []string{"unins", "uninst", "desinstal", "setup", "redist", "crashreport", "crashhandler", "crashpad", "anticheat", "updater", "helper", "prereq", "installer", "quicksfv", "dxsetup", "unitybugreport", "vc_redist", "dotnet", "unitycrash", "unrealcefsubprocess"} {
		if strings.Contains(name, part) {
			return true
		}
	}
	switch name {
	case "install", "autorun", "unwise", "remove", "dxdiag", "7z", "7za", "unrar", "notificationhelper", "python", "pythonw", "unrealpak", "ffmpeg", "ffprobe", "config", "configurator", "configtool", "configuration", "benchmark", "shadercompileworker":
		return true
	}
	return false
}

// Positive signals for executable names unrelated to the store title.
func executableLayoutScore(path, rel, name string, depth int) int {
	stem := strings.TrimSuffix(path, filepath.Ext(path))
	if data, err := os.Stat(stem + "_Data"); err == nil && data.IsDir() {
		return 91 // Unity player with its own matching data directory.
	}
	if data, err := os.Stat(stem + ".pck"); err == nil && data.Mode().IsRegular() {
		return 90 // Godot executable beside its game package.
	}
	if strings.HasSuffix(name, "shipping") {
		return 74
	}
	dir := strings.ToLower(filepath.ToSlash(filepath.Dir(rel)))
	layout := "/" + dir + "/"
	switch {
	case strings.Contains(layout, "/win64/"), strings.Contains(layout, "/win_x64/"), strings.Contains(layout, "/x64/"):
		return 58
	case strings.Contains(layout, "/bin/"), strings.Contains(layout, "/binaries/"):
		return 52
	case name == "game" || name == "startgame" || name == "play" || name == "launcher":
		return 48
	}
	return 32 - min(depth, 12)
}

func scanLocalGame(root, title string) localGameFiles {
	if root == "" {
		return localGameFiles{}
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return localGameFiles{}
	}
	var result localGameFiles
	best, ties, installerCount := 0, 0, 0
	var largest, runnerUp int64
	title = localFolderTitle(title)
	wanted := normalizedGameTitle(title)
	shortTitle := localTitleKey(title)
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && skipLocalGameDirectory(d.Name()) {
				return fs.SkipDir
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), "_data") && path != root {
				player := path[:len(path)-len("_data")] + ".exe"
				if st, err := os.Stat(player); err == nil && !st.IsDir() {
					return fs.SkipDir // Assets and tools for a sibling Unity player.
				}
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".exe") || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		depth := strings.Count(rel, string(os.PathSeparator))
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !pathResolvesUnderRoot(root, resolvedRoot, path, resolved) {
			return nil
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() && info.Mode()&os.ModeIrregular == 0 {
			return nil
		}
		name := normalizedGameTitle(strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())))
		if name == "setup" || name == "install" || name == "installer" || name == "autorun" {
			installerCount++
			result.setup = path
			return nil
		}
		if auxiliaryExecutable(name) {
			return nil
		}
		base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, "win64shipping"), "win64"), "x64")
		score := 0
		// Run edit-distance matching only when the inexpensive checks fail.
		switch {
		case wanted == "grandtheftautovi" && strings.EqualFold(d.Name(), "game_scarlett_master.exe"):
			score = 130 // XSEmu's game binary; never launch the wrapper as the game.
		case strings.Contains(wanted, "beamng") && strings.EqualFold(d.Name(), "BeamNG.drive.x64.exe") && strings.EqualFold(filepath.Base(filepath.Dir(path)), "Bin64"):
			score = 120 // Documented game binary; the root launcher is a separate choice.
		case wanted != "" && base == wanted:
			score = 100 - min(depth, 4)
		case len(base) >= 5 && base == shortTitle:
			score = 95 - min(depth, 14)
		case len(wanted) >= 5 && strings.Contains(base, wanted):
			score = 80
		case len(base) >= 5 && strings.Contains(wanted, base):
			score = 65
		case depth == 0 && (name == "launcher" || name == "gamelauncher" || strings.HasSuffix(name, "launcher")):
			score = 72
		default:
			score = similarExecutableScore(base, wanted)
		}
		score = max(score, executableLayoutScore(path, rel, name, depth))
		if score > best {
			best, ties, result.play = score, 1, path
			largest, runnerUp = info.Size(), 0
		} else if score == best {
			ties++
			if info.Size() > largest {
				runnerUp, largest, result.play = largest, info.Size(), path
			} else if info.Size() > runnerUp {
				runnerUp = info.Size()
			}
		}
		return nil
	})
	if ties > 1 && !(largest >= 4<<20 && largest/4 >= runnerUp) {
		result.play = ""
	}
	if installerCount != 1 {
		result.setup = ""
	}
	return result
}

// Windows may canonicalize junctions in the ancestors of a configured root.
// Allow that canonicalization, while rejecting redirects inside the game tree.
func pathResolvesUnderRoot(root, resolvedRoot, path, resolved string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return false
	}
	return strings.EqualFold(filepath.Clean(resolved), filepath.Clean(filepath.Join(resolvedRoot, rel)))
}

func detectLocalGame(title string, parents []string) localGameFiles {
	var fallback localGameFiles
	wanted := normalizedGameTitle(localFolderTitle(title))
	if wanted == "" {
		return fallback
	}
	for _, parent := range parents {
		if parent == "" {
			continue
		}
		var play localGameFiles
		visited := 0
		filepath.WalkDir(parent, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() || path == parent {
				return nil
			}
			if skipLocalGameDirectory(d.Name()) {
				return fs.SkipDir
			}
			visited++
			if visited > 20000 {
				return fs.SkipAll
			}
			if matchesLocalGameDirectory(title, d.Name()) {
				found := scanLocalGame(path, title)
				if found.play != "" {
					found.folder = path
				}
				if found.play != "" {
					play = found
					return fs.SkipAll
				}
				if fallback.setup == "" && found.setup != "" {
					fallback = found
				}
				return fs.SkipDir
			}
			return nil
		})
		if play.play != "" {
			return play
		}
	}
	return fallback
}

// Deletion is limited to a named game directory below a configured game root.
// Refuse redirects, root folders and ambiguous names even if scanning found an exe.
func safeLocalGameRemoval(folder, title string, roots []string) bool {
	if folder == "" || normalizedGameTitle(localFolderTitle(filepath.Base(folder))) != normalizedGameTitle(localFolderTitle(title)) || normalizedGameTitle(localFolderTitle(title)) == "" {
		return false
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		return false
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return false
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		base, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		baseResolved, err := filepath.EvalSymlinks(base)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(base, abs)
		if err == nil && rel != "." && pathResolvesUnderRoot(base, baseResolved, abs, resolved) {
			return true
		}
	}
	return false
}

func uninstallLocalGame(g gameFolder) {
	local := localFiles(g)
	download, _, _ := gameLocations(vaultPrefs)
	localGameState.Lock()
	roots := localGameState.roots
	localGameState.Unlock()
	allowed := func() bool {
		for _, protected := range []string{download, roots[0], roots[1]} {
			if strings.EqualFold(filepath.Clean(local.folder), filepath.Clean(protected)) || insideFolder(local.folder, protected) {
				return false
			}
		}
		return safeLocalGameRemoval(local.folder, g.Name, roots[:])
	}
	if local.play == "" || !allowed() {
		setActionResult(errors.New("No se ha podido identificar con seguridad la carpeta del juego."), "")
		return
	}
	msg := "Se eliminará permanentemente esta carpeta y todo su contenido, incluidas las partidas que pueda contener:\n\n" + local.folder + "\n\n¿Quieres continuar?"
	answer, _, _ := pMessageBoxW.Call(mainHWND, uintptr(unsafe.Pointer(utf16(msg))), uintptr(unsafe.Pointer(utf16("Desinstalar juego"))), 0x134)
	if answer != 6 {
		return
	}
	go func() {
		if !allowed() {
			setActionResult(errors.New("La carpeta ha cambiado y no se ha eliminado."), "")
			return
		}
		if err := os.RemoveAll(local.folder); err != nil {
			setActionResult(err, "")
			return
		}
		localGameState.Lock()
		localGameState.generation++
		localGameState.revision++
		delete(localGameState.files, catalogKey(g))
		localGameState.Unlock()
		setActionResult(nil, "Carpeta del juego eliminada")
	}()
}

func refreshLocalGame(g gameFolder, chosen string) {
	key := catalogKey(g)
	localGameState.Lock()
	localGameState.generation++
	generation := localGameState.generation
	roots := localGameState.roots
	executable := localGameState.executables[key]
	if chosen != "" {
		localGameState.chosen[key] = chosen
	} else {
		chosen = localGameState.chosen[key]
	}
	localGameState.Unlock()
	go func() {
		var result localGameFiles
		if chosen == "" {
			result = detectLocalGame(g.Name, roots[:])
		} else {
			result = scanLocalGame(chosen, g.Name)
		}
		result = withChosenExecutable(result, executable)
		localGameState.Lock()
		if localGameState.generation == generation {
			localGameState.files[key] = result
			localGameState.revision++
		}
		localGameState.Unlock()
		pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
	}()
}

func refreshLocalLibrary(games []gameFolder) {
	if len(games) == 0 {
		return
	}
	localGameState.Lock()
	if localGameState.libraryBusy || time.Since(localGameState.libraryScan) < 15*time.Second {
		localGameState.Unlock()
		return
	}
	localGameState.libraryBusy = true
	localGameState.libraryScan = time.Now()
	roots, pinned := localGameState.roots, localGameState.executables
	scanGeneration := localGameState.generation
	localGameState.Unlock()
	go func() {
		changed := false
		results := make(map[string]localGameFiles)
		defer func() {
			localGameState.Lock()
			if scanGeneration == localGameState.generation {
				for key, found := range results {
					if localGameState.files[key] != found {
						localGameState.files[key] = found
						changed = true
					}
				}
				if changed {
					localGameState.revision++
				}
			}
			localGameState.libraryBusy = false
			localGameState.Unlock()
			if changed {
				pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
			}
		}()
		var automatic []string
		var keys []string
		for _, g := range games {
			if g.Source != "telegram" {
				continue
			}
			key := catalogKey(g)
			localGameState.Lock()
			chosen := localGameState.chosen[key]
			localGameState.Unlock()
			if chosen != "" {
				results[key] = scanLocalGame(chosen, g.Name)
			} else {
				automatic = append(automatic, g.Name)
				keys = append(keys, key)
			}
		}
		found := detectLocalLibrary(automatic, roots[:])
		for i, key := range keys {
			results[key] = found[automatic[i]]
		}
		for key, result := range results {
			results[key] = withChosenExecutable(result, pinned[key])
		}
	}()
}

// Discover candidate directories in root order once for the whole library.
// Individual detail views still use the targeted scanner.
func detectLocalLibrary(titles, roots []string) map[string]localGameFiles {
	result := make(map[string]localGameFiles, len(titles))
	wanted := make(map[string][]string)
	for _, title := range titles {
		if key := normalizedGameTitle(localFolderTitle(title)); key != "" {
			wanted[key] = append(wanted[key], title)
		}
	}
	for _, root := range roots {
		if root == "" || len(wanted) == 0 {
			continue
		}
		visited := 0
		capped := false
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() || path == root {
				return nil
			}
			if skipLocalGameDirectory(d.Name()) {
				return fs.SkipDir
			}
			visited++
			if visited > 20000 {
				capped = true
				return fs.SkipAll
			}
			key := normalizedGameTitle(localFolderTitle(d.Name()))
			names := wanted[key]
			if len(names) == 0 {
				for candidateKey, candidateNames := range wanted {
					if len(candidateNames) > 0 && matchesLocalGameDirectory(candidateNames[0], d.Name()) {
						key, names = candidateKey, candidateNames
						break
					}
				}
			}
			if len(names) == 0 {
				return nil
			}
			found := scanLocalGame(path, names[0])
			if found.play != "" {
				found.folder = path
			}
			for _, name := range names {
				if found.play != "" || (found.setup != "" && result[name].setup == "") {
					result[name] = found
				}
			}
			if found.play != "" {
				delete(wanted, key)
			}
			if len(wanted) == 0 {
				return fs.SkipAll
			}
			// Another requested game may be nested inside this folder.
			return nil
		})
		if capped {
			for _, names := range wanted {
				for _, name := range names {
					result[name] = detectLocalGame(name, roots)
				}
			}
			break
		}
	}
	return result
}

func localFiles(g gameFolder) localGameFiles {
	localGameState.Lock()
	defer localGameState.Unlock()
	return localGameState.files[catalogKey(g)]
}

func chooseLocalGameFolder(title string) string {
	shell := syscall.NewLazyDLL("shell32.dll")
	ole := syscall.NewLazyDLL("ole32.dll")
	status, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2)
	if int32(status) < 0 {
		return ""
	}
	defer ole.NewProc("CoUninitialize").Call()
	var display [260]uint16
	info := struct {
		owner, root     uintptr
		display, title  *uint16
		flags           uint32
		callback, param uintptr
		image           int32
	}{owner: mainHWND, display: &display[0], title: utf16(title), flags: 0x41}
	id, _, _ := shell.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&info)))
	if id == 0 {
		return ""
	}
	defer ole.NewProc("CoTaskMemFree").Call(id)
	var path [260]uint16
	ok, _, _ := shell.NewProc("SHGetPathFromIDListW").Call(id, uintptr(unsafe.Pointer(&path[0])))
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(path[:])
}

func launchLocalGame(path string) bool {
	return launchLocalGameWithArgs(path, nil)
}

func launchLocalGameWithArgs(path string, args []string) bool {
	return launchLocalGameWithEnvironment(path, args, nil)
}

func launchLocalGameWithEnvironment(path string, args, env []string) bool {
	if err := startLocalExecutableWithEnvironment(path, args, env, openLocalExecutable); err != nil {
		if errors.Is(err, syscall.Errno(1223)) { // ERROR_CANCELLED
			setActionResult(nil, "Inicio cancelado.")
			return false
		}
		message := localStartFailure(path, err)
		pMessageBoxW.Call(mainHWND, uintptr(unsafe.Pointer(utf16(message))),
			uintptr(unsafe.Pointer(utf16("Connectel · No se pudo abrir el ejecutable"))), 0x10)
		return false
	}
	return true
}

func startLocalExecutable(path string, shellOpen func(string) error) error {
	return startLocalExecutableWithArgs(path, nil, shellOpen)
}

func startLocalExecutableWithArgs(path string, args []string, shellOpen func(string) error) error {
	return startLocalExecutableWithEnvironment(path, args, nil, shellOpen)
}

func startLocalExecutableWithEnvironment(path string, args, env []string, shellOpen func(string) error) error {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".exe") || strings.ContainsRune(path, 0) {
		return errors.New("El juego no tiene una ruta válida a un archivo .exe. Revisa su carpeta en Connectel.")
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = filepath.Dir(path)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, syscall.Errno(740)) { // ERROR_ELEVATION_REQUIRED
			if len(args) == 0 {
				return shellOpen(path)
			}
			return openLocalExecutableWithArgs(path, args)
		}
		return err
	}
	go cmd.Wait()
	return nil
}

// Use the normal Explorer open action only when CreateProcess reports that the
// executable requires elevation. Windows owns the consent prompt.
func openLocalExecutable(path string) error {
	return openLocalExecutableWithArgs(path, nil)
}

func openLocalExecutableWithArgs(path string, args []string) error {
	ole := syscall.NewLazyDLL("ole32.dll")
	hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 6)
	if int32(hr) >= 0 {
		defer ole.NewProc("CoUninitialize").Call()
	}
	info := struct {
		Size, Mask                        uint32
		Owner                             uintptr
		Verb, File, Parameters, Directory *uint16
		Show                              int32
		Instance, IDList                  uintptr
		Class                             *uint16
		ClassKey                          uintptr
		HotKey                            uint32
		Icon, Process                     uintptr
	}{Mask: 0x400 | 0x100, Owner: mainHWND, Verb: utf16("open"), File: utf16(path),
		Directory: utf16(filepath.Dir(path)), Show: 1}
	if len(args) > 0 {
		info.Parameters = utf16(strings.Join(args, " "))
	}
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, err := syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return err
	}
	return nil
}

func localStartFailure(path string, err error) string {
	reason := err.Error()
	var code syscall.Errno
	if errors.As(err, &code) {
		reason = fmt.Sprintf("Windows %d · %s", uint32(code), strings.ReplaceAll(code.Error(), "%1", filepath.Base(path)))
	}
	return reason + "\n\nArchivo:\n" + path + "\n\nPuedes copiar este mensaje con Ctrl+C."
}

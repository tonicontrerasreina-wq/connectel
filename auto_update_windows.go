//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Set at build time with -ldflags '-X main.releaseManifestURL=https://...'.
// A public URL contains no credentials and is the same for every installation.
var releaseManifestURL string

type updateManifest struct {
	Version      string `json:"version"`
	URL          string `json:"url"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
	Channel      string `json:"channel"`
	Architecture string `json:"architecture"`
	Signature    string `json:"signature"`
}

// The private key is kept outside the repository and release artifacts.
// Compromising update.json alone cannot authorize arbitrary executable code.
var releasePublicKeyBase64 = "AebEOugzY8+VfOo5VtIg9DrHmy3v4EDW/sRpfDETwGw="

var updateHealthMarker string

// The helper only accepts a new build after its window and local backend start.
func confirmUpdateHealth() {
	if updateHealthMarker == "" {
		return
	}
	select {
	case <-backendReady:
	case <-uiStop:
		return
	}
	if backendStartError != nil {
		return
	}
	for i := 0; i < 300; i++ {
		if mainHWND != 0 {
			// Catch immediate startup crashes and confirm the local backend responds.
			select {
			case <-uiStop:
				return
			case <-time.After(5 * time.Second):
			}
			var status map[string]any
			if apiGet("/api/status", &status) == nil && mainHWND != 0 {
				_ = os.WriteFile(updateHealthMarker, []byte("ready"), 0600)
			}
			return
		}
		select {
		case <-uiStop:
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func updateManifestPayload(m updateManifest) []byte {
	return []byte(strings.Join([]string{m.Version, m.URL, m.SHA256,
		strconv.FormatInt(m.Size, 10), m.Channel, m.Architecture}, "\n") + "\n")
}

func verifyUpdateManifest(m updateManifest) error {
	if m.Channel != "stable" || m.Architecture != "windows-amd64" {
		return errors.New("canal o arquitectura de actualización no compatible")
	}
	pub, pubErr := base64.StdEncoding.DecodeString(releasePublicKeyBase64)
	sig, sigErr := base64.StdEncoding.DecodeString(m.Signature)
	if pubErr != nil || len(pub) != ed25519.PublicKeySize || sigErr != nil || len(sig) != ed25519.SignatureSize ||
		!ed25519.Verify(ed25519.PublicKey(pub), updateManifestPayload(m), sig) {
		return errors.New("firma de actualización inválida")
	}
	return nil
}

var autoUpdate struct {
	sync.Mutex
	state   string
	message string
	staged  string
	sha256  string
}

func updateState() (string, string) {
	autoUpdate.Lock()
	defer autoUpdate.Unlock()
	return autoUpdate.state, autoUpdate.message
}

func setUpdateState(state, message string) {
	autoUpdate.Lock()
	autoUpdate.state, autoUpdate.message = state, message
	autoUpdate.Unlock()
	if mainHWND != 0 {
		pInvalidateRect.Call(mainHWND, 0, 0)
	}
}

func versionParts(v string) ([3]int, error) {
	var result [3]int
	parts := strings.Split(strings.TrimSpace(strings.TrimPrefix(v, "v")), ".")
	if len(parts) != 3 {
		return result, fmt.Errorf("versión inválida: %q", v)
	}
	for i, part := range parts {
		if part == "" || len(part) > 5 {
			return result, fmt.Errorf("versión inválida: %q", v)
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return result, fmt.Errorf("versión inválida: %q", v)
		}
		result[i] = n
	}
	return result, nil
}

func isNewerVersion(candidate, current string) (bool, error) {
	a, err := versionParts(candidate)
	if err != nil {
		return false, err
	}
	b, err := versionParts(current)
	if err != nil {
		return false, err
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i], nil
		}
	}
	return false, nil
}

func requireHTTPS(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("la actualización requiere una URL HTTPS válida")
	}
	return nil
}

func updateHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 45 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 8 {
				return errors.New("demasiadas redirecciones")
			}
			return requireHTTPS(req.URL.String())
		},
	}
}

func fetchUpdateManifest(ctx context.Context, client *http.Client, manifestURL, current string) (updateManifest, bool, error) {
	var m updateManifest
	if err := requireHTTPS(manifestURL); err != nil {
		return m, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return m, false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return m, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m, false, fmt.Errorf("manifiesto: HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&m); err != nil {
		return m, false, fmt.Errorf("manifiesto: %w", err)
	}
	if err := verifyUpdateManifest(m); err != nil {
		return m, false, fmt.Errorf("manifiesto: %w", err)
	}
	newer, err := isNewerVersion(m.Version, current)
	if err != nil || !newer {
		return m, newer, err
	}
	if err := requireHTTPS(m.URL); err != nil {
		return m, false, err
	}
	if _, err := hex.DecodeString(m.SHA256); err != nil || len(m.SHA256) != 64 {
		return m, false, errors.New("SHA-256 del manifiesto inválido")
	}
	if m.Size <= 0 || m.Size > 1<<30 {
		return m, false, errors.New("tamaño del ejecutable inválido")
	}
	return m, true, nil
}

func downloadUpdate(ctx context.Context, client *http.Client, m updateManifest, dir string) (string, error) {
	return downloadUpdateWithProgress(ctx, client, m, dir, nil)
}

type updateProgressWriter struct {
	writer io.Writer
	current int64
	total int64
	last time.Time
	onProgress func(int64, int64)
}

func (w *updateProgressWriter) Write(data []byte) (int, error) {
	n, err := w.writer.Write(data)
	w.current += int64(n)
	if w.onProgress != nil && (w.current == w.total || time.Since(w.last) >= 250*time.Millisecond) {
		w.last = time.Now()
		w.onProgress(w.current, w.total)
	}
	return n, err
}

func downloadUpdateWithProgress(ctx context.Context, client *http.Client, m updateManifest, dir string, onProgress func(int64, int64)) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, "Connectel-"+m.Version+".exe")
	if file, err := os.Open(dest); err == nil {
		h := sha256.New()
		n, copyErr := io.Copy(h, file)
		_ = file.Close()
		if copyErr == nil && n == m.Size && strings.EqualFold(hex.EncodeToString(h.Sum(nil)), m.SHA256) {
			return dest, nil
		}
	}
	partial := dest + ".partial"
	var offset int64
	if stat, err := os.Stat(partial); err == nil {
		if stat.Size() > 0 && stat.Size() < m.Size {
			offset = stat.Size()
		} else {
			_ = os.Remove(partial)
		}
	}
	if onProgress != nil && offset > 0 {
		onProgress(offset, m.Size)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.URL, nil)
	if err != nil {
		return "", err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPartialContent {
		if resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, m.Size-1, m.Size) {
			return "", errors.New("el servidor devolvió un rango de actualización inválido")
		}
	} else if resp.StatusCode == http.StatusOK {
		offset = 0 // The server does not support ranges; restart safely.
	} else {
		return "", fmt.Errorf("ejecutable: HTTP %d", resp.StatusCode)
	}
	flags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(partial, flags, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if offset > 0 {
		previous, openErr := os.Open(partial)
		if openErr != nil {
			_ = file.Close()
			return "", openErr
		}
		_, hashErr := io.Copy(h, previous)
		_ = previous.Close()
		if hashErr != nil {
			_ = file.Close()
			return "", hashErr
		}
	}
	progress := &updateProgressWriter{writer: io.MultiWriter(file, h), current: offset, total: m.Size, onProgress: onProgress}
	n, copyErr := io.Copy(progress, io.LimitReader(resp.Body, m.Size-offset+1))
	syncErr := file.Sync()
	closeErr := file.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if syncErr != nil {
		return "", syncErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n+offset != m.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), m.SHA256) {
		_ = os.Remove(partial)
		return "", errors.New("la actualización no supera la verificación de tamaño y SHA-256")
	}
	if err := os.Rename(partial, dest); err != nil {
		return "", err
	}
	return dest, nil
}

func startAutomaticUpdateCheck() {
	autoUpdate.Lock()
	if autoUpdate.state == "checking" || autoUpdate.state == "downloading" || autoUpdate.state == "ready" || autoUpdate.state == "applying" {
		autoUpdate.Unlock()
		return
	}
	autoUpdate.state = "checking"
	autoUpdate.Unlock()
	if releaseManifestURL == "" {
		setUpdateState("unconfigured", "Actualizaciones pendientes de configurar: falta el repositorio público")
		return
	}
	go func() {
		setUpdateState("checking", "Buscando actualizaciones…")
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()
		client := updateHTTPClient()
		m, newer, err := fetchUpdateManifest(ctx, client, releaseManifestURL, appVersion)
		if err != nil {
			setUpdateState("error", "Actualizaciones: "+err.Error())
			return
		}
		if !newer {
			setUpdateState("current", "Connectel "+appVersion+" está actualizado")
			return
		}
		setUpdateState("downloading", "Descargando Connectel "+m.Version+"…")
		dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "Connectel", "updates")
		staged, err := downloadUpdateWithProgress(ctx, client, m, dir, func(current, total int64) {
			if total > 0 {
				setUpdateState("downloading", fmt.Sprintf("Descargando Connectel %s: %d%%", m.Version, current*100/total))
			}
		})
		if err != nil {
			setUpdateState("error", "Actualizaciones: "+err.Error())
			return
		}
		autoUpdate.Lock()
		autoUpdate.staged, autoUpdate.sha256 = staged, m.SHA256
		autoUpdate.Unlock()
		setUpdateState("ready", "Connectel "+m.Version+" está listo; se aplicará ahora")
		go applyReadyUpdateWhenIdle()
	}()
}

// Keep checking while the application is open. The first check is started
// separately during startup; subsequent checks never interrupt one in flight.
func pollAutomaticUpdates(done <-chan struct{}, interval time.Duration, check func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			check()
		}
	}
}

// Replacing a running Windows executable requires a short process restart.
// Wait until the backend can report its persistent jobs, so an update never
// interrupts a download that was already active before the window appeared.
func applyReadyUpdateWhenIdle() {
	select {
	case <-backendReady:
	case <-uiStop:
		return
	}
	ticker := time.NewTicker(750 * time.Millisecond)
	defer ticker.Stop()
	waitingForDownloads := false
	for {
		select {
		case <-uiStop:
			return
		case <-ticker.C:
		}
		// In the tray it waits: restarting would open a window by itself.
		if mainHWND == 0 || gameLaunchClosing.Load() || trayHidden.Load() {
			continue
		}
		var jobs struct {
			Jobs map[string]downloadJob `json:"jobs"`
		}
		if err := apiGet("/api/jobs", &jobs); err != nil {
			// If the backend could not start, no transfer can be running.
			if backendStartError == nil {
				continue
			}
		}
		active := false
		for _, job := range jobs.Jobs {
			if !downloadFinished(job) {
				active = true
				break
			}
		}
		if active {
			if !waitingForDownloads {
				setUpdateState("ready", "Actualización lista; esperando a que terminen las descargas")
				waitingForDownloads = true
			}
			continue
		}
		setUpdateState("applying", "Aplicando la actualización de Connectel…")
		pPostMessageW.Call(mainHWND, wmClose, closeForUpdate, 0)
		return
	}
}

func cleanupLegacyUpdateBackup() {
	target, err := os.Executable()
	if err != nil {
		return
	}
	cleanupUpdateBackups(target)
	cleanupReplaceFileTemps(target)
	cleanupUpdateArtifacts(filepath.Join(os.Getenv("LOCALAPPDATA"), "Connectel", "updates"), appVersion)
}

func cleanupReplaceFileTemps(target string) {
	// ReplaceFileW in older releases can leave ~RF*.TMP beside Connectel.exe.
	// Only remove that exact legacy pattern after the installed executable exists.
	if info, err := os.Stat(target); err != nil || !info.Mode().IsRegular() {
		return
	}
	paths, _ := filepath.Glob(target + "~RF*.TMP")
	for _, path := range paths {
		_ = os.Remove(path)
	}
}

// Keep incomplete downloads for HTTP range resumption after a restart.
func cleanupInterruptedUpdateFiles(dir string) {
	_ = os.Remove(dir) // Remove an empty cache folder; preserve nonempty ones.
	if parent := filepath.Dir(dir); strings.EqualFold(filepath.Base(parent), "Connectel") {
		_ = os.Remove(parent) // Do not keep an empty Connectel parent folder.
	}
}

func cleanupUpdateBackups(target string) {
	for _, suffix := range []string{".previous", ".update-backup", ".update"} {
		backup := target + suffix
		for attempt := 0; attempt < 20; attempt++ {
			if err := os.Remove(backup); err == nil || errors.Is(err, os.ErrNotExist) {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
}

func cleanupUpdateArtifacts(dir, currentVersion string) {
	// The helper cannot remove its own executable on Windows. The restarted
	// application removes it once that process exits, along with old staged
	// copies. Never touch a newer download another instance might be preparing.
	paths := []string{filepath.Join(dir, "Connectel-update-helper.exe")}
	staged, _ := filepath.Glob(filepath.Join(dir, "Connectel-*.exe"))
	partials, _ := filepath.Glob(filepath.Join(dir, "Connectel-*.exe.partial"))
	staged = append(staged, partials...)
	for _, path := range staged {
		version := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "Connectel-"), ".partial"), ".exe")
		newer, err := isNewerVersion(version, currentVersion)
		if err == nil && !newer {
			paths = append(paths, path)
		}
	}
	for _, path := range paths {
		for attempt := 0; attempt < 60; attempt++ {
			if err := os.Remove(path); err == nil || errors.Is(err, os.ErrNotExist) {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	_ = os.Remove(dir) // Succeeds only when every temporary file is gone.
	if parent := filepath.Dir(dir); strings.EqualFold(filepath.Base(parent), "Connectel") {
		_ = os.Remove(parent)
	}
}

func launchReadyUpdate(restart bool) error {
	autoUpdate.Lock()
	staged, expected := autoUpdate.staged, autoUpdate.sha256
	autoUpdate.Unlock()
	if staged == "" {
		return nil
	}
	target, err := os.Executable()
	if err != nil {
		return err
	}
	helper := filepath.Join(filepath.Dir(staged), "Connectel-update-helper.exe")
	input, err := os.Open(target)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(helper, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	args := []string{"--apply-update", target, staged, expected, strconv.Itoa(os.Getpid())}
	if !restart {
		args = append(args, "--no-restart")
	}
	command := exec.Command(helper, args...)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return command.Start()
}

func applyStagedUpdate(target, staged, expected, pidText string, restart bool) error {
	pid, err := strconv.Atoi(pidText)
	if err != nil || pid <= 0 {
		return errors.New("PID de actualización inválido")
	}
	if filepath.Ext(target) != ".exe" || filepath.Ext(staged) != ".exe" {
		return errors.New("rutas de actualización inválidas")
	}
	if len(expected) != 64 {
		return errors.New("SHA-256 inválido")
	}
	// Wait for the old UI and its backend to exit before touching its executable.
	kernel := syscall.NewLazyDLL("kernel32.dll")
	openProcess := kernel.NewProc("OpenProcess")
	waitForSingleObject := kernel.NewProc("WaitForSingleObject")
	closeHandle := kernel.NewProc("CloseHandle")
	handle, _, _ := openProcess.Call(0x00100000, 0, uintptr(pid))
	if handle != 0 {
		result, _, _ := waitForSingleObject.Call(handle, 90000)
		closeHandle.Call(handle)
		if result == 0x102 { // WAIT_TIMEOUT: never replace an active executable.
			return errors.New("Connectel anterior no terminó a tiempo")
		}
	}
	file, err := os.Open(staged)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, hashErr := io.Copy(h, file)
	_ = file.Close()
	if hashErr != nil || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expected) {
		return errors.New("el archivo descargado ha cambiado; actualización cancelada")
	}
	// The playtime watcher and session trackers are instances of the same exe.
	// Windows keeps that image locked even after the UI has exited. Ask current
	// workers to save and exit first; terminate only legacy workers that cannot
	// receive this signal.
	stopMarker := filepath.Join(os.Getenv("LOCALAPPDATA"), "Connectel", "updates", "stop-workers")
	if err := os.MkdirAll(filepath.Dir(stopMarker), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(stopMarker, nil, 0600); err != nil {
		return err
	}
	defer os.Remove(stopMarker)
	time.Sleep(3 * time.Second)
	if err := stopOldExecutableWorkers(target); err != nil {
		return err
	}
	backup := filepath.Join(filepath.Dir(staged), "Connectel-rollback.exe")
	if restart {
		if err := copyUpdateFile(target, backup); err != nil {
			return fmt.Errorf("no se pudo guardar la versión anterior: %w", err)
		}
	}
	// Replace directly from the private update cache when both files are on
	// the same volume. Only cross-volume installations need a brief sidecar.
	ready := staged
	if !strings.EqualFold(filepath.VolumeName(staged), filepath.VolumeName(target)) {
		ready = target + ".update"
		_ = os.Remove(ready)
		defer os.Remove(ready)
		in, openErr := os.Open(staged)
		if openErr != nil {
			return openErr
		}
		out, openErr := os.OpenFile(ready, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0700)
		if openErr != nil {
			_ = in.Close()
			return openErr
		}
		copyHash := sha256.New()
		_, copyErr := io.Copy(io.MultiWriter(out, copyHash), in)
		_ = in.Close()
		syncErr := out.Sync()
		closeErr := out.Close()
		if copyErr != nil || syncErr != nil || closeErr != nil {
			return errors.Join(copyErr, syncErr, closeErr)
		}
		if !strings.EqualFold(hex.EncodeToString(copyHash.Sum(nil)), expected) {
			return errors.New("no se pudo verificar la copia de la actualización")
		}
	}
	// MoveFileExW replaces the closed executable directly. ReplaceFileW can
	// leave a visible Connectel.exe~RF*.TMP on the Desktop even without a backup
	// argument; that is the artifact this update must avoid.
	moveFile := kernel.NewProc("MoveFileExW")
	targetUTF16, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	readyUTF16, err := syscall.UTF16PtrFromString(ready)
	if err != nil {
		return err
	}
	for i := 0; i < 30; i++ {
		ok, _, callErr := moveFile.Call(uintptr(unsafe.Pointer(readyUTF16)), uintptr(unsafe.Pointer(targetUTF16)), 0x1|0x8)
		if ok != 0 {
			err = nil
			break
		}
		err = callErr
		time.Sleep(time.Second)
	}
	if err != nil {
		return fmt.Errorf("no se pudo sustituir Connectel.exe: %w", err)
	}
	cleanupReplaceFileTemps(target)
	_ = os.Remove(filepath.Join(filepath.Dir(staged), "ultimo-error.txt"))
	if !restart {
		_ = os.Remove(staged)
		return nil
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return rollbackFailedUpdate(target, backup, err)
	}
	health := filepath.Join(filepath.Dir(staged), "health-"+hex.EncodeToString(nonce[:])+".txt")
	command := exec.Command(target, "--update-health", health)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := command.Start(); err != nil {
		return rollbackFailedUpdate(target, backup, fmt.Errorf("la nueva versión no arranca: %w", err))
	}
	defer os.Remove(health)
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(health); err == nil && string(data) == "ready" {
			_ = os.Remove(backup)
			_ = os.Remove(staged)
			return nil
		}
		if exited, _ := processExited(command.Process.Pid); exited {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = command.Process.Kill()
	_, _ = command.Process.Wait()
	return rollbackFailedUpdate(target, backup, errors.New("la nueva versión no inició su ventana y motor a tiempo"))
}

func copyUpdateFile(source, destination string) error {
	in, err := os.Open(source)
	if err != nil { return err }
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil { return err }
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	return errors.Join(copyErr, syncErr, closeErr)
}

func processExited(pid int) (bool, error) {
	kernel := syscall.NewLazyDLL("kernel32.dll")
	h, _, err := kernel.NewProc("OpenProcess").Call(0x00100000, 0, uintptr(pid))
	if h == 0 { return false, err }
	defer kernel.NewProc("CloseHandle").Call(h)
	result, _, err := kernel.NewProc("WaitForSingleObject").Call(h, 0)
	return result == 0, err
}

func rollbackFailedUpdate(target, backup string, cause error) error {
	if _, err := os.Stat(backup); err != nil { return errors.Join(cause, err) }
	if err := stopOldExecutableWorkers(target); err != nil { return errors.Join(cause, err) }
	move := syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")
	from, _ := syscall.UTF16PtrFromString(backup)
	to, _ := syscall.UTF16PtrFromString(target)
	var restoreErr error
	for i := 0; i < 30; i++ {
		if ok, _, err := move.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), 0x1|0x8); ok != 0 {
			restored := exec.Command(target)
			restored.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			if startErr := restored.Start(); startErr != nil { return errors.Join(cause, startErr) }
			return cause
		} else { restoreErr = err }
		time.Sleep(time.Second)
	}
	return errors.Join(cause, fmt.Errorf("no se pudo restaurar la versión anterior: %w", restoreErr))
}

func stopOldExecutableWorkers(target string) error {
	snapshot, _, callErr := pProcessSnapshot.Call(2, 0) // TH32CS_SNAPPROCESS
	if snapshot == 0 || snapshot == ^uintptr(0) {
		return fmt.Errorf("no se pudieron enumerar procesos de Connectel: %v", callErr)
	}
	defer pCloseHandle.Call(snapshot)
	var entry epicProcessEntry
	entry.Size = uint32(unsafe.Sizeof(entry))
	openProcess := syscall.NewLazyDLL("kernel32.dll").NewProc("OpenProcess")
	terminateProcess := syscall.NewLazyDLL("kernel32.dll").NewProc("TerminateProcess")
	waitForSingleObject := syscall.NewLazyDLL("kernel32.dll").NewProc("WaitForSingleObject")
	var buf [32768]uint16
	ok, _, _ := pProcessFirst.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	for ok != 0 {
		pid := entry.ProcessID
		if pid != uint32(os.Getpid()) && pid != 0 {
			// Query the full image path before opening any process for termination.
			query, _, _ := openProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
			if query != 0 {
				size := uint32(len(buf))
				found, _, _ := pProcessImagePath.Call(query, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
				pCloseHandle.Call(query)
				if found != 0 && strings.EqualFold(filepath.Clean(syscall.UTF16ToString(buf[:size])), filepath.Clean(target)) {
					process, _, openErr := openProcess.Call(0x0001|0x00100000, 0, uintptr(pid)) // TERMINATE | SYNCHRONIZE
					if process == 0 {
						return fmt.Errorf("no se pudo detener el proceso antiguo %d: %v", pid, openErr)
					}
					stopped, _, stopErr := terminateProcess.Call(process, 1)
					if stopped == 0 {
						pCloseHandle.Call(process)
						return fmt.Errorf("no se pudo detener el proceso antiguo %d: %v", pid, stopErr)
					}
					waitForSingleObject.Call(process, 10000)
					pCloseHandle.Call(process)
				}
			}
		}
		ok, _, _ = pProcessNext.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	}
	return nil
}

func writeUpdateError(err error) {
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "Connectel", "updates")
	_ = os.MkdirAll(dir, 0700)
	_ = os.WriteFile(filepath.Join(dir, "ultimo-error.txt"), []byte(time.Now().Format(time.RFC3339)+" "+err.Error()+"\n"), 0600)
}

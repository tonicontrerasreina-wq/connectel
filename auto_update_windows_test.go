//go:build windows

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAutomaticUpdatePollingStopsWithWindow(t *testing.T) {
	done := make(chan struct{})
	called := make(chan struct{}, 1)
	stopped := make(chan struct{})
	go func() {
		pollAutomaticUpdates(done, time.Millisecond, func() {
			select {
			case called <- struct{}{}:
			default:
			}
		})
		close(stopped)
	}()
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("no se volvió a comprobar la actualización")
	}
	close(done)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("la comprobación continuó después de cerrar la ventana")
	}
}

func TestVersionComparison(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		newer    bool
	}{
		{"4.154.0", "4.155.0", true},
		{"4.154.0", "4.154.0", false},
		{"4.154.0", "4.153.9", false},
		{"4.154.0", "5.0.0", true},
	} {
		got, err := isNewerVersion(tc.to, tc.from)
		if err != nil || got != tc.newer {
			t.Fatalf("%s → %s: got %v, %v", tc.from, tc.to, got, err)
		}
	}
	if _, err := isNewerVersion("latest", "4.154.0"); err == nil {
		t.Fatal("accepted an invalid version")
	}
}

func TestFetchAndDownloadVerifiedUpdate(t *testing.T) {
	asset := []byte("MZ-test-executable")
	hash := sha256.Sum256(asset)
	seed := sha256.Sum256([]byte("Connectel test publisher"))
	privateKey := ed25519.NewKeyFromSeed(seed[:])
	previousKey := releasePublicKeyBase64
	releasePublicKeyBase64 = base64.StdEncoding.EncodeToString(privateKey.Public().(ed25519.PublicKey))
	t.Cleanup(func() { releasePublicKeyBase64 = previousKey })
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/update.json" {
			m := updateManifest{
				Version: "4.155.0", URL: server.URL + "/Connectel.exe",
				SHA256: hex.EncodeToString(hash[:]), Size: int64(len(asset)),
				Channel: "stable", Architecture: "windows-amd64",
			}
			m.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, updateManifestPayload(m)))
			_ = json.NewEncoder(w).Encode(m)
			return
		}
		_, _ = w.Write(asset)
	}))
	defer server.Close()
	m, newer, err := fetchUpdateManifest(context.Background(), server.Client(), server.URL+"/update.json", "4.154.0")
	if err != nil || !newer {
		t.Fatalf("manifest: newer=%v err=%v", newer, err)
	}
	path, err := downloadUpdate(context.Background(), server.Client(), m, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(asset) {
		t.Fatalf("download: %q, %v", got, err)
	}
	m.SHA256 = hex.EncodeToString(make([]byte, 32))
	if _, err := downloadUpdate(context.Background(), server.Client(), m, t.TempDir()); err == nil {
		t.Fatal("accepted an asset with an invalid hash")
	}
	m.SHA256 = hex.EncodeToString(hash[:])
	m.URL = "https://example.com/changed.exe"
	if verifyUpdateManifest(m) == nil {
		t.Fatal("accepted a tampered signed manifest")
	}
}

func TestUpdateRejectsInsecureURLs(t *testing.T) {
	for _, raw := range []string{"http://example.com/update.json", "file:///update.json", "https://user:pass@example.com/update.json"} {
		if requireHTTPS(raw) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestInterruptedUpdateResumesVerifiedRange(t *testing.T) {
	asset := []byte("MZ-complete-update-binary")
	hash := sha256.Sum256(asset)
	var gotRange string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange = r.Header.Get("Range")
		w.Header().Set("Content-Range", "bytes 5-24/25")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(asset[5:])
	}))
	defer server.Close()
	dir := t.TempDir()
	m := updateManifest{Version: "4.175.0", URL: server.URL,
		SHA256: hex.EncodeToString(hash[:]), Size: int64(len(asset))}
	partial := filepath.Join(dir, "Connectel-4.175.0.exe.partial")
	if err := os.WriteFile(partial, asset[:5], 0600); err != nil {
		t.Fatal(err)
	}
	var progress []int64
	path, err := downloadUpdateWithProgress(context.Background(), server.Client(), m, dir, func(current, total int64) {
		if total != m.Size { t.Fatalf("incorrect total: %d", total) }
		progress = append(progress, current)
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotRange != "bytes=5-" {
		t.Fatalf("expected a resumed range, got %q", gotRange)
	}
	if len(progress) < 2 || progress[0] != 5 || progress[len(progress)-1] != m.Size {
		t.Fatalf("incorrect resume progress: %v", progress)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(asset) {
		t.Fatalf("resumed asset: %q, %v", got, err)
	}
}

func TestApplyStagedUpdateWithoutRestart(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Connectel.exe")
	staged := filepath.Join(dir, "new.exe")
	if err := os.WriteFile(target, []byte("previous build"), 0600); err != nil {
		t.Fatal(err)
	}
	asset := []byte("MZ-new build")
	if err := os.WriteFile(staged, asset, 0600); err != nil {
		t.Fatal(err)
	}
	legacyTemp := target + "~RF2cab2e.TMP"
	if err := os.WriteFile(legacyTemp, []byte("previous build"), 0600); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(asset)
	if err := applyStagedUpdate(target, staged, hex.EncodeToString(hash[:]), "2147483647", false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != string(asset) {
		t.Fatalf("updated file: %q, %v", got, err)
	}
	if _, err := os.Stat(target + ".update-backup"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary backup was not removed: %v", err)
	}
	if _, err := os.Stat(target + ".update"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary replacement was not removed: %v", err)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged binary was not removed: %v", err)
	}
	if _, err := os.Stat(legacyTemp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy ReplaceFileW temporary file was not removed: %v", err)
	}
}

func TestStopOldExecutableWorkers(t *testing.T) {
	if os.Getenv("CONNECTEL_TEST_UPDATE_WORKER") == "1" {
		_ = os.WriteFile(os.Getenv("CONNECTEL_TEST_READY"), []byte("ready"), 0600)
		time.Sleep(30 * time.Second)
		return
	}
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "Connectel.exe")
	if err := os.WriteFile(target, data, 0700); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(dir, "ready")
	cmd := exec.Command(target, "-test.run=^TestStopOldExecutableWorkers$")
	cmd.Env = append(os.Environ(), "CONNECTEL_TEST_UPDATE_WORKER=1", "CONNECTEL_TEST_READY="+ready)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not start")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := stopOldExecutableWorkers(target); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("worker was not stopped")
	}
}

func TestCleanupReplaceFileTempsOnlyTouchesConnectelArtifacts(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Connectel.exe")
	if err := os.WriteFile(target, []byte("current build"), 0600); err != nil {
		t.Fatal(err)
	}
	legacy := target + "~RF12345678.TMP"
	other := filepath.Join(dir, "Another.exe~RF12345678.TMP")
	for _, path := range []string{legacy, other} {
		if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cleanupReplaceFileTemps(target)
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy artifact remained: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unrelated file was removed: %v", err)
	}
}

func TestInvalidUpdateLeavesInstalledExecutableUntouched(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Connectel.exe")
	staged := filepath.Join(dir, "new.exe")
	if err := os.WriteFile(target, []byte("old build"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("bad download"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := applyStagedUpdate(target, staged, strings.Repeat("0", 64), "2147483647", false); err == nil {
		t.Fatal("accepted an invalid download")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "old build" {
		t.Fatalf("original executable changed: %q, %v", got, err)
	}
	for _, suffix := range []string{".previous", ".update-backup", ".update"} {
		if _, err := os.Stat(target + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("left a sidecar %s: %v", suffix, err)
		}
	}
}

func TestFailedStartupRestoresPreviousExecutable(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Connectel.exe")
	staged := filepath.Join(dir, "bad-new.exe")
	previous := []byte("previous working version")
	broken := []byte("invalid Windows executable")
	if err := os.WriteFile(target, previous, 0600); err != nil { t.Fatal(err) }
	if err := os.WriteFile(staged, broken, 0600); err != nil { t.Fatal(err) }
	hash := sha256.Sum256(broken)
	if err := applyStagedUpdate(target, staged, hex.EncodeToString(hash[:]), "2147483647", true); err == nil {
		t.Fatal("accepted an update which could not start")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != string(previous) {
		t.Fatalf("previous executable was not restored: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Connectel-rollback.exe")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rollback file remained: %v", err)
	}
}

func TestCleanupUpdateBackups(t *testing.T) {
	target := filepath.Join(t.TempDir(), "Connectel.exe")
	for _, path := range []string{target, target + ".previous", target + ".update-backup"} {
		if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cleanupUpdateBackups(target)
	for _, suffix := range []string{".previous", ".update-backup"} {
		if _, err := os.Stat(target + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("backup %s was not removed: %v", suffix, err)
		}
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("the installed executable was removed: %v", err)
	}
}

func TestCleanupUpdateArtifactsKeepsNewerDownload(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"Connectel-update-helper.exe", "Connectel-4.163.0.exe", "Connectel-4.164.0.exe", "Connectel-4.165.0.exe"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cleanupUpdateArtifacts(dir, "4.164.0")
	for _, name := range []string{"Connectel-update-helper.exe", "Connectel-4.163.0.exe", "Connectel-4.164.0.exe"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("left old update file %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "Connectel-4.165.0.exe")); err != nil {
		t.Fatalf("removed a newer staged version: %v", err)
	}
}

func TestUpdateCacheLeavesNoEmptyFolder(t *testing.T) {
	root := t.TempDir()
	updates := filepath.Join(root, "Connectel", "updates")
	if err := os.MkdirAll(updates, 0700); err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(updates, "Connectel-4.167.0.exe.partial")
	if err := os.WriteFile(partial, []byte("interrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	cleanupInterruptedUpdateFiles(updates)
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("interrupted update was not kept for resumption: %v", err)
	}
	if err := os.WriteFile(filepath.Join(updates, "Connectel-update-helper.exe"), []byte("old helper"), 0600); err != nil {
		t.Fatal(err)
	}
	cleanupUpdateArtifacts(updates, "4.167.0")
	if _, err := os.Stat(updates); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("successful update left its cache directory: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(updates)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("successful update left its parent directory: %v", err)
	}
}

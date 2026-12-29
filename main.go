package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	appVersion     = "4.213.0"
	runtimeVersion = "py3119-v2"
)

//go:embed telegram_downloader.py
var appSource []byte

//go:embed qrcode_bundle.zip
var qrBundle []byte

//go:embed ea_library_reader.exe
var eaLibraryReader []byte

//go:embed tdlib_download.py
var tdlibSource []byte

//go:embed tdjson.dll
var tdlibDLL []byte

type downloadSpec struct {
	Name   string
	URL    string
	SHA256 string
	Kind   string
}

var specs = []downloadSpec{
	{
		Name:   "Python 3.11.9 embeddable x64",
		URL:    "https://www.python.org/ftp/python/3.11.9/python-3.11.9-embed-amd64.zip",
		SHA256: "009d6bf7e3b2ddca3d784fa09f90fe54336d5b60f0e0f305c37f400bf83cfd3b",
		Kind:   "python",
	},
	{
		Name:   "Telethon 1.45.0",
		URL:    "https://files.pythonhosted.org/packages/92/ac/241c09e6905215f225d8088438ceb1f32cc4b4865f3f49068cb402debfd7/telethon-1.45.0-py3-none-any.whl",
		SHA256: "339e24c83aedc9f12cbe389264627edc49779e4289c535aa90aafc4ce62f7972",
		Kind:   "wheel",
	},
	{
		Name:   "RSA 4.9.1",
		URL:    "https://files.pythonhosted.org/packages/64/8d/0133e4eb4beed9e425d9a98ed6e081a55d195481b7632472be1af08d2f6b/rsa-4.9.1-py3-none-any.whl",
		SHA256: "68635866661c6836b8d39430f97a996acbd61bfa49406748ea243539fe239762",
		Kind:   "wheel",
	},
	{
		Name:   "pyasn1 0.6.4",
		URL:    "https://files.pythonhosted.org/packages/9a/3b/6163796d69c3977d1e4287bea4a6979161cbbdd170ebb430511e8e1999ce/pyasn1-0.6.4-py3-none-any.whl",
		SHA256: "deda9277cfd454080ec40b207fb6df82206a3a2688735233cdcd8d3d565f088b",
		Kind:   "wheel",
	},
	{
		Name:   "pyaes 1.6.1",
		URL:    "https://files.pythonhosted.org/packages/44/66/2c17bae31c906613795711fc78045c285048168919ace2220daa372c7d72/pyaes-1.6.1.tar.gz",
		SHA256: "02c1b1405c38d3c370b085fb952dd8bea3fadcee6411ad99f312cc129c536d8f",
		Kind:   "pyaes",
	},
}

// A Windows CPython 3.11 wheel of cryptg. Telethon uses this optional native
// extension for the CPU-intensive Telegram encryption/decryption routines.
// It is downloaded from PyPI with a pinned SHA-256, not from an arbitrary host.
const (
	cryptgURL    = "https://files.pythonhosted.org/packages/ba/d1/243944c4d22ae46d949442fa8e77f2c83b7f7ea66d5faf1b352b681ec724/cryptg-0.6.1-cp311-cp311-win_amd64.whl"
	cryptgSHA256 = "828473da40dd84e0113f9c4530f76e36f38478f07059cac5319ec82f6daaeabc"
)

func ensureFastCrypto(ctx context.Context, runtimeDir string) {
	sitePackages := filepath.Join(runtimeDir, "Lib", "site-packages")
	existing, _ := filepath.Glob(filepath.Join(sitePackages, "cryptg*.pyd"))
	if len(existing) > 0 {
		return
	}
	// Do not slow every launch if the optional PyPI host is unreachable.
	failedMarker := filepath.Join(runtimeDir, ".cryptg-retry")
	if info, err := os.Stat(failedMarker); err == nil && time.Since(info.ModTime()) < 24*time.Hour {
		return
	}
	wheelPath := filepath.Join(runtimeDir, "cryptg-download.whl")
	defer os.Remove(wheelPath)
	if err := downloadVerifiedWithTimeout(ctx, cryptgURL, cryptgSHA256, wheelPath, 12*time.Second); err != nil {
		if ctx.Err() == nil {
			_ = os.WriteFile(failedMarker, []byte(err.Error()), 0600)
		}
		return // Optional: the parallel download still works without cryptg.
	}
	if err := unzip(wheelPath, sitePackages); err != nil {
		_ = os.WriteFile(failedMarker, []byte(err.Error()), 0600)
		return
	}
	_ = os.Remove(failedMarker)
}

func main() {
	if (len(os.Args) == 6 || len(os.Args) == 7) && os.Args[1] == "--apply-update" {
		restart := len(os.Args) == 6 || os.Args[6] != "--no-restart"
		if err := applyStagedUpdate(os.Args[2], os.Args[3], os.Args[4], os.Args[5], restart); err != nil {
			writeUpdateError(err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--update-health" {
		updateHealthMarker = os.Args[2]
	}
	if len(os.Args) == 2 && os.Args[1] == "--watch-playtime" {
		runPlaytimeWatcher()
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "--epic-login" {
		runEpicLoginWindow(os.Args[2], os.Args[3])
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "--track-playtime" {
		runPlaytimeTracker(os.Args[2], os.Args[3])
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--turbo-controller" {
		if err := serveTurboController(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	setProcessAppUserModelID()
	if err := runNativeApp(); err != nil {
		showFatal(err)
	}
}

func installRuntime(ctx context.Context, runtimeDir string) error {
	parent := filepath.Dir(runtimeDir)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	tempDir := runtimeDir + ".tmp"
	_ = os.RemoveAll(tempDir)
	if err := os.MkdirAll(tempDir, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)

	cacheDir := filepath.Join(tempDir, "downloads")
	if err := os.MkdirAll(cacheDir, 0700); err != nil {
		return err
	}

	sitePackages := filepath.Join(tempDir, "Lib", "site-packages")
	if err := os.MkdirAll(sitePackages, 0700); err != nil {
		return err
	}

	// QR generation is bundled locally so login tokens never need to be sent to an external QR service.
	if err := unzipBytes(qrBundle, sitePackages); err != nil {
		return fmt.Errorf("qrcode integrado: %w", err)
	}

	for i, spec := range specs {
		ext := filepath.Ext(spec.URL)
		if strings.HasSuffix(spec.URL, ".tar.gz") {
			ext = ".tar.gz"
		}
		filePath := filepath.Join(cacheDir, fmt.Sprintf("pkg-%d%s", i, ext))
		fmt.Printf("  - %s\n", spec.Name)
		if err := downloadVerifiedWithTimeout(ctx, spec.URL, spec.SHA256, filePath, 15*time.Minute); err != nil {
			return fmt.Errorf("%s: %w", spec.Name, err)
		}

		switch spec.Kind {
		case "python":
			if err := unzip(filePath, tempDir); err != nil {
				return err
			}
		case "wheel":
			if err := unzip(filePath, sitePackages); err != nil {
				return err
			}
		case "pyaes":
			if err := extractPyaes(filePath, sitePackages); err != nil {
				return err
			}
		}
	}

	// Enable site-packages in the Windows embeddable Python distribution.
	pth := filepath.Join(tempDir, "python311._pth")
	pthContent := "python311.zip\r\n.\r\nLib\\site-packages\r\nimport site\r\n"
	if err := os.WriteFile(pth, []byte(pthContent), 0600); err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(tempDir, "telegram_downloader.py"), appSource, 0600); err != nil {
		return err
	}

	// Remove downloaded archives before publishing the runtime.
	if err := os.RemoveAll(cacheDir); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tempDir, ".ready"), []byte(appVersion), 0600); err != nil {
		return err
	}

	_ = os.RemoveAll(runtimeDir)
	if err := os.Rename(tempDir, runtimeDir); err != nil {
		return err
	}
	return nil
}

func downloadVerifiedWithTimeout(ctx context.Context, url, expectedSHA, dest string, timeout time.Duration) error {
	client := &http.Client{Timeout: timeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "TelegramFileDownloader/1.1")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %s", resp.Status)
	}

	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}

	actual := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actual, expectedSHA) {
		_ = os.Remove(dest)
		return fmt.Errorf("hash SHA-256 inválido: esperado %s, recibido %s", expectedSHA, actual)
	}
	return nil
}

func unzipBytes(data []byte, dest string) error {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}

	destClean := filepath.Clean(dest) + string(os.PathSeparator)
	for _, f := range r.File {
		target := filepath.Join(dest, filepath.FromSlash(f.Name))
		targetClean := filepath.Clean(target)
		if !strings.HasPrefix(targetClean+string(os.PathSeparator), destClean) && targetClean != filepath.Clean(dest) {
			return fmt.Errorf("ruta insegura en ZIP integrado: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			in.Close()
			return err
		}
		_, cErr := io.Copy(out, in)
		in.Close()
		oErr := out.Close()
		if cErr != nil {
			return cErr
		}
		if oErr != nil {
			return oErr
		}
	}
	return nil
}

func unzip(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()

	destClean := filepath.Clean(dest) + string(os.PathSeparator)
	for _, f := range r.File {
		target := filepath.Join(dest, filepath.FromSlash(f.Name))
		targetClean := filepath.Clean(target)
		if !strings.HasPrefix(targetClean+string(os.PathSeparator), destClean) && targetClean != filepath.Clean(dest) {
			return fmt.Errorf("ruta insegura en ZIP: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			in.Close()
			return err
		}
		_, cErr := io.Copy(out, in)
		in.Close()
		oErr := out.Close()
		if cErr != nil {
			return cErr
		}
		if oErr != nil {
			return oErr
		}
	}
	return nil
}

func extractPyaes(src, sitePackages string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	found := false
	prefix := "pyaes-1.6.1/pyaes/"
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.ToSlash(hdr.Name)
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rel := strings.TrimPrefix(name, "pyaes-1.6.1/")
		if rel == "" {
			continue
		}
		target := filepath.Join(sitePackages, filepath.FromSlash(rel))
		if hdr.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0700); err != nil {
				return err
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			return err
		}
		_, cErr := io.Copy(out, tr)
		oErr := out.Close()
		if cErr != nil {
			return cErr
		}
		if oErr != nil {
			return oErr
		}
		found = true
	}
	if !found {
		return fmt.Errorf("no se encontró el paquete pyaes dentro del archivo")
	}
	return nil
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "\nERROR:", err)
	fmt.Fprintln(os.Stderr, "Pulsa Enter para cerrar.")
	var dummy string
	fmt.Scanln(&dummy)
	os.Exit(1)
}

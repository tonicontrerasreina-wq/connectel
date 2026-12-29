package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	webview2 "github.com/jchv/go-webview2"
)

// The Epic login runs in its own process (--epic-login): a WebView2 window with
// the official page. Epic answers a finished login with a one-time code, which
// is handed to the parent through stdout, so the user never sees or copies it.
// The browser profile is temporary and is deleted when the window closes.

const (
	epicLoginOrigin  = "https://www.epicgames.com/"
	epicLoginProfile = "epic-login-"
)

var (
	epicLoginBusy atomic.Bool
	epicCodeField = regexp.MustCompile(`"authorizationCode"\s*:\s*"([A-Za-z0-9._~-]{16,256})"`)
)

const epicLoginScript = `(function () {
	if (window.top !== window || location.hostname !== 'www.epicgames.com' || location.pathname !== '/id/api/redirect') return;
	addEventListener('DOMContentLoaded', function () { epicLoginResult(document.documentElement.textContent); });
})()`

func epicCodeFromPage(page string) string {
	if m := epicCodeField.FindStringSubmatch(page); m != nil {
		return m[1]
	}
	return ""
}

// runEpicLoginWindow is the child process. Exit 0 without output: the user
// closed the window.
func runEpicLoginWindow(loginURL, profile string) {
	runtime.LockOSThread()
	setProcessAppUserModelID()
	pSetProcessDPIAware.Call()
	if !strings.HasPrefix(loginURL, epicLoginOrigin) {
		os.Exit(2)
	}
	go func() { // The parent holds stdin open; it closes when the app exits.
		_, _ = os.Stdin.Read(make([]byte, 1))
		os.Exit(0)
	}()
	dpi, _, _ := user32.NewProc("GetDpiForSystem").Call()
	screenH, _, _ := user32.NewProc("GetSystemMetrics").Call(1)
	scale := max(int(dpi), 96)
	view := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  profile,
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title:  "Epic Games",
			Width:  uint(560 * scale / 96),
			Height: uint(min(820*scale/96, int(screenH)*9/10)),
			IconId: 1,
			Center: true,
		},
	})
	if view == nil {
		os.Exit(3)
	}
	exitCode := 0
	err := view.Bind("epicLoginResult", func(page string) {
		if code := epicCodeFromPage(page); code != "" {
			fmt.Print(code)
		} else {
			exitCode = 4
		}
		view.Terminate()
	})
	if err != nil {
		os.Exit(3)
	}
	view.Init(epicLoginScript)
	view.Navigate(loginURL)
	view.Run()
	os.Exit(exitCode)
}

// askEpicCode opens the login window and waits. An empty code without error
// means the user closed it.
func askEpicCode(loginURL string) (string, error) {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), epicLoginProfile+"*"))
	for _, dir := range old { // Left behind if the app was closed mid-login.
		if info, err := os.Stat(dir); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(dir)
		}
	}
	profile, err := os.MkdirTemp("", epicLoginProfile)
	if err != nil {
		return "", err
	}
	defer func() {
		go func() { // WebView2 releases its files shortly after the window closes.
			for i := 0; i < 40 && os.RemoveAll(profile) != nil; i++ {
				time.Sleep(250 * time.Millisecond)
			}
		}()
	}()
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(exe, "--epic-login", loginURL, profile)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	defer stdin.Close()
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 4 {
		return "", errors.New("Epic no completó el inicio de sesión. Pulsa Conectar Epic otra vez.")
	}
	if err != nil {
		return "", errors.New("No se pudo abrir la ventana de Epic. Instala o actualiza Microsoft Edge WebView2 Runtime.")
	}
	return strings.TrimSpace(string(out)), nil
}

func connectEpic() {
	if !epicLoginBusy.CompareAndSwap(false, true) {
		return
	}
	defer epicLoginBusy.Store(false)
	var start struct {
		LoginURL string `json:"login_url"`
	}
	if err := apiPost("/api/providers/epic/connect", map[string]any{}, &start); err != nil {
		setActionResult(err, "")
		return
	}
	setActionResult(nil, "Inicia sesión en la ventana de Epic")
	code, err := askEpicCode(start.LoginURL)
	if err != nil || code == "" {
		setActionResult(err, "Conexión con Epic cancelada")
		return
	}
	var out map[string]any
	err = apiPost("/api/providers/epic/complete", map[string]any{"code": code}, &out)
	setActionResult(err, "Epic Games conectado; sincronizando biblioteca…")
}

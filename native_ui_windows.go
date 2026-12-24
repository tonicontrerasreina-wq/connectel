//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Native Windows UI. No browser/WebView is used.

const (
	wmCreate       = 0x0001
	wmDestroy      = 0x0002
	wmSize         = 0x0005
	wmPaint        = 0x000F
	wmClose        = 0x0010
	wmEraseBkgnd   = 0x0014
	wmCommand      = 0x0111
	wmTimer        = 0x0113
	wmVScroll      = 0x0115
	wmCtlColorEdit = 0x0133
	wmMouseWheel   = 0x020A
	wmLButtonDown  = 0x0201
	wmLButtonDbl   = 0x0203
	wmAppRefresh   = 0x8001
	wmAppNotifications = 0x8002
	wmAppJobs          = 0x8003

	wsOverlappedWindow = 0x00CF0000
	wsVScroll          = 0x00200000
	wsVisible          = 0x10000000
	wsChild            = 0x40000000
	wsTabStop          = 0x00010000
	esAutoHScroll      = 0x0080
	esPassword         = 0x0020
	wsExClientEdge     = 0x00000200

	swHide          = 0
	swShow          = 5
	swShowMaximized = 3

	csHRedraw = 0x0002
	csVRedraw = 0x0001
	csDblClks = 0x0008

	colorWindow = 5
	idcArrow    = 32512

	dtLeft        = 0x0000
	dtCenter      = 0x0001
	dtRight       = 0x0002
	dtVCenter     = 0x0004
	dtWordBreak   = 0x0010
	dtSingleLine  = 0x0020
	dtEndEllipsis = 0x8000

	transparent = 1
	srccopy     = 0x00CC0020
	psSolid     = 0

	swpNoZOrder = 0x0004
	swpShow     = 0x0040

	emSetCueBanner = 0x1501
	wmSetFont      = 0x0030
	enChange       = 0x0300

	sbLineUp        = 0
	sbLineDown      = 1
	sbPageUp        = 2
	sbPageDown      = 3
	sbThumbPosition = 4
	sbThumbTrack    = 5
	sbTop           = 6
	sbBottom        = 7

	sifRange    = 0x0001
	sifPage     = 0x0002
	sifPos      = 0x0004
	sifTrackPos = 0x0010
	sifAll      = sifRange | sifPage | sifPos | sifTrackPos

	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
	processTerminate                  = 0x0001
	processSetQuota                   = 0x0100
	processQueryLimitedInformation    = 0x1000
	stillActive                       = 259
	errorAlreadyExists                = 183

	idSearch      = 101
	idApiID       = 102
	idApiHash     = 103
	idPassword    = 104
	idEpicCode    = 105
	idSourceChat  = 106
	idSourceTopic = 107
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	pRegisterClassExW   = user32.NewProc("RegisterClassExW")
	pCreateWindowExW    = user32.NewProc("CreateWindowExW")
	pDefWindowProcW     = user32.NewProc("DefWindowProcW")
	pShowWindow         = user32.NewProc("ShowWindow")
	pUpdateWindow       = user32.NewProc("UpdateWindow")
	pGetMessageW        = user32.NewProc("GetMessageW")
	pTranslateMessage   = user32.NewProc("TranslateMessage")
	pDispatchMessageW   = user32.NewProc("DispatchMessageW")
	pPostQuitMessage    = user32.NewProc("PostQuitMessage")
	pDestroyWindow      = user32.NewProc("DestroyWindow")
	pLoadCursorW        = user32.NewProc("LoadCursorW")
	pGetClientRect      = user32.NewProc("GetClientRect")
	pInvalidateRect     = user32.NewProc("InvalidateRect")
	pSetTimer           = user32.NewProc("SetTimer")
	pKillTimer          = user32.NewProc("KillTimer")
	pBeginPaint         = user32.NewProc("BeginPaint")
	pEndPaint           = user32.NewProc("EndPaint")
	pSetWindowPos       = user32.NewProc("SetWindowPos")
	pShowWindowCtl      = user32.NewProc("ShowWindow")
	pGetWindowTextW     = user32.NewProc("GetWindowTextW")
	pSetWindowTextW     = user32.NewProc("SetWindowTextW")
	pSendMessageW       = user32.NewProc("SendMessageW")
	pPostMessageW       = user32.NewProc("PostMessageW")
	pSetProcessDPIAware = user32.NewProc("SetProcessDPIAware")
	pSetScrollInfo      = user32.NewProc("SetScrollInfo")
	pGetScrollInfo      = user32.NewProc("GetScrollInfo")
	pMessageBoxW        = user32.NewProc("MessageBoxW")

	pGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
	pCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	pSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	pAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	pOpenProcess              = kernel32.NewProc("OpenProcess")
	pGetExitCodeProcess       = kernel32.NewProc("GetExitCodeProcess")
	pCreateMutexW             = kernel32.NewProc("CreateMutexW")
	pCloseHandle              = kernel32.NewProc("CloseHandle")

	pCreateSolidBrush       = gdi32.NewProc("CreateSolidBrush")
	pDeleteObject           = gdi32.NewProc("DeleteObject")
	pFillRect               = user32.NewProc("FillRect")
	pCreatePen              = gdi32.NewProc("CreatePen")
	pSelectObject           = gdi32.NewProc("SelectObject")
	pRoundRect              = gdi32.NewProc("RoundRect")
	pSetTextColor           = gdi32.NewProc("SetTextColor")
	pSetBkColor             = gdi32.NewProc("SetBkColor")
	pSetBkMode              = gdi32.NewProc("SetBkMode")
	pCreateFontW            = gdi32.NewProc("CreateFontW")
	pSaveDC                 = gdi32.NewProc("SaveDC")
	pRestoreDC              = gdi32.NewProc("RestoreDC")
	pIntersectClipRect      = gdi32.NewProc("IntersectClipRect")
	pCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	pDeleteDC               = gdi32.NewProc("DeleteDC")
	pBitBlt                 = gdi32.NewProc("BitBlt")
	pDrawTextW              = user32.NewProc("DrawTextW")
	pGetTextExtentPoint32W  = gdi32.NewProc("GetTextExtentPoint32W")
)

type point struct{ X, Y int32 }
type minMaxInfo struct {
	Reserved, MaxSize, MaxPosition, MinTrackSize, MaxTrackSize point
}
type rect struct{ Left, Top, Right, Bottom int32 }
type paintStruct struct {
	Hdc        uintptr
	FErase     int32
	RcPaint    rect
	FRestore   int32
	FIncUpdate int32
	Reserved   [32]byte
}
type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}
type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type scrollInfo struct {
	CbSize    uint32
	FMask     uint32
	NMin      int32
	NMax      int32
	NPage     uint32
	NPos      int32
	NTrackPos int32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobExtendedLimitInformation struct {
	BasicLimitInformation jobBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type nativeHandshake struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

type appStatus struct {
	Version           string            `json:"version"`
	State             string            `json:"state"`
	Error             string            `json:"error"`
	User              string            `json:"user"`
	Chat              string            `json:"chat"`
	Topic             string            `json:"topic"`
	SourceChat        string            `json:"source_chat"`
	SourceTopic       string            `json:"source_topic"`
	ChatKind          string            `json:"chat_kind"`
	ChatCount         int               `json:"chat_count"`
	Scanning          bool              `json:"scanning"`
	ScannedMessages   int               `json:"scanned_messages"`
	FileCount         int               `json:"file_count"`
	GameCount         int               `json:"game_count"`
	LibraryGeneration int               `json:"library_generation"`
	QRState           string            `json:"qr_state"`
	PhoneLoginState   string            `json:"phone_login_state"`
	NativePairing     string            `json:"native_pairing_state"`
	NativeQR          []string          `json:"native_pairing_qr"`
	NativeError       string            `json:"native_pairing_error"`
	DownloadFolder    string            `json:"download_folder"`
	SteamCount        int               `json:"steam_count"`
	EpicCount         int               `json:"epic_count"`
	UbisoftCount      int               `json:"ubisoft_count"`
	EACount           int               `json:"ea_count"`
	SteamConnected    bool              `json:"steam_connected"`
	SteamAuthPending  bool              `json:"steam_auth_pending"`
	EpicConnected     bool              `json:"epic_connected"`
	EpicAuthPending   bool              `json:"epic_auth_pending"`
	ProviderSyncing   bool              `json:"provider_syncing"`
	ProviderMessages  map[string]string `json:"provider_messages"`
}

type fileItem struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Extension string `json:"extension"`
	Ext       string `json:"ext"`
	Category  string `json:"category"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	Date      string `json:"date"`
	Caption   string `json:"caption"`
	Game      string `json:"game"`
	Part      *int   `json:"part"`
}

type gameFolder struct {
	Metadata        *gameMetadata  `json:"metadata"`
	Key             string         `json:"key"`
	Name            string         `json:"name"`
	Source          string         `json:"source"`
	SourceID        string         `json:"source_id"`
	LauncherID      string         `json:"launcher_id"`
	Installed       *bool          `json:"installed"`
	Installing      bool           `json:"installing"`
	InstallProgress *float64       `json:"install_progress"`
	InstallPath     string         `json:"install_path"`
	PlaytimeMinutes *float64       `json:"playtime_minutes"`
	LastPlayed      *int64         `json:"last_played"`
	FileCount       int            `json:"file_count"`
	TotalSize       int64          `json:"total_size"`
	PartCount       int            `json:"part_count"`
	MinPart         *int           `json:"min_part"`
	MaxPart         *int           `json:"max_part"`
	MissingParts    []int          `json:"missing_parts"`
	LatestDate      string         `json:"latest_date"`
	Categories      map[string]int `json:"categories"`
}
type groupedFolder struct {
	gameFolder
	Variants     []gameFolder
	LocalPlay    string
	HasInstall   bool
	MultiActions bool
	ActionRows   int
}

func gameGroupingKey(g gameFolder) string {
	if edition := minecraftEdition(g); edition != "" {
		return "minecraft" + edition + "edition"
	}
	return normalizedGameTitle(g.Name)
}

type downloadJob struct {
	ID              string    `json:"id"`
	Status          string    `json:"status"`
	Current         int       `json:"current"`
	Total           int       `json:"total"`
	Percent         int       `json:"percent"`
	Progress        *float64  `json:"progress_percent"`
	SpeedMBps       float64   `json:"speed_mbps"`
	AverageMiB      float64   `json:"average_mib_s"`
	PeakMiB         float64   `json:"peak_mib_s"`
	Remaining       *float64  `json:"remaining_seconds"`
	SpeedHistory    []float64 `json:"speed_history"`
	Connections     int       `json:"connections"`
	PendingBlocks   int       `json:"pending_blocks"`
	PendingReads    int       `json:"pending_reads"`
	TransferMode    string    `json:"transfer_mode"`
	TransferBackend string    `json:"transfer_backend"`
	Stalled         bool      `json:"stalled"`
	Name            string    `json:"name"`
	Game            string    `json:"game"`
	Error           string    `json:"error"`
	Folder          string    `json:"folder"`
	CreatedAt       float64   `json:"created_at"`
}

type nativeState struct {
	sync.RWMutex
	Status       appStatus
	Folders      []gameFolder
	CurrentGame  string
	Items        []fileItem
	Jobs         map[string]downloadJob
	Selected     map[int64]bool
	Filter       string
	Query        string
	QRMatrix     []string
	ScrollY      int
	MaxScroll    int
	LastError    string
	Toast        string
	ToastError   bool
	ToastUntil   time.Time
	QRRefreshing bool
}

type hitRect struct {
	R           rect
	Key         string
	ID          int64
	Text        string
	SourceID    string
	Action      string
	LauncherID  string
	Installed   *bool
	InstallPath string
}

var (
	ns                = nativeState{Selected: map[int64]bool{}, Filter: "all", Jobs: map[string]downloadJob{}}
	mainHWND          uintptr
	searchHWND        uintptr
	apiIDHWND         uintptr
	apiHashHWND       uintptr
	passwordHWND      uintptr
	phoneHWND         uintptr
	phoneCodeHWND     uintptr
	epicCodeHWND      uintptr
	sourceChatHWND    uintptr
	sourceTopicHWND   uintptr
	telegramView      string
	telegramLoginMode string
	providerHits      []hitRect
	fontTitle         uintptr
	fontBody          uintptr
	fontSmall         uintptr
	fontCard          uintptr
	fontCardHi       uintptr
	fontSmallHi      uintptr
	editBrush         uintptr
	searchBrush       uintptr
	sidebarHits       []hitRect
	actionHits        []hitRect
	quickDownloadHits []hitRect
	folderHits        []hitRect
	cardHits          []hitRect
	uiStop            = make(chan struct{})
	backendReady      = make(chan struct{})
	jobsWake          = make(chan struct{}, 1)
	statusWake        = make(chan struct{}, 1)
	windowMinimized   atomic.Bool
	providerPlayBusy  atomic.Bool
	backendStartError error // Published once by closing backendReady.
	apiBase           string
	apiToken          string
	httpClient        = &http.Client{Timeout: 4 * time.Second}
	backendJob        uintptr
	scrollTarget      int
	scrollAnimating   bool
	scrollFrame       time.Time
	scrollPosition    float64
	scrollVelocity    float64
	frameBuffer       *glassSurface
)

func rgb(r, g, b byte) uintptr { return uintptr(r) | uintptr(g)<<8 | uintptr(b)<<16 }

var (
	cBG      = rgb(8, 10, 18)
	cSearch  = rgb(27, 31, 48)
	cSidebar = rgb(12, 14, 24)
	cPanel   = rgb(17, 20, 31)
	cPanel2  = rgb(31, 36, 55)
	cLine    = rgb(52, 60, 88)
	cText    = rgb(242, 245, 255)
	cMuted   = rgb(163, 172, 200)
	cAccent  = rgb(120, 134, 255)
	cAccent2 = rgb(175, 200, 255)
	cWarn    = rgb(255, 195, 112)
	cDanger  = rgb(255, 129, 145)
)

func utf16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func showFatal(err error) {
	if err == nil {
		return
	}
	pMessageBoxW.Call(0, uintptr(unsafe.Pointer(utf16(err.Error()))), uintptr(unsafe.Pointer(utf16(connectelName))), 0x10)
}

var instanceMutexName = "Local\\TelegramVaultNative-4"

func acquireSingleInstanceMutex() (uintptr, bool) {
	name := utf16(instanceMutexName)
	h, _, callErr := pCreateMutexW.Call(0, 1, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return 0, true // fail open: do not prevent the app from starting
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == errorAlreadyExists {
		pCloseHandle.Call(h)
		return 0, false
	}
	return h, true
}

func processAlive(pid int) bool {
	if pid <= 0 || pid == os.Getpid() {
		return pid == os.Getpid()
	}
	h, _, _ := pOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer pCloseHandle.Call(h)
	var exitCode uint32
	r, _, _ := pGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&exitCode)))
	return r != 0 && exitCode == stillActive
}

func activeNativeInstance(baseDir string) int {
	paths, _ := filepath.Glob(filepath.Join(baseDir, "native-*.json"))
	for _, path := range paths {
		base := filepath.Base(path)
		raw := strings.TrimSuffix(strings.TrimPrefix(base, "native-"), ".json")
		pid, err := strconv.Atoi(raw)
		if err == nil && pid != os.Getpid() && processAlive(pid) {
			return pid
		}
	}
	return 0
}

func friendlyBackendNetworkError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	low := strings.ToLower(text)
	if strings.Contains(low, "connection refused") || strings.Contains(low, "connectex") || strings.Contains(low, "actively refused") {
		return "El motor interno se ha detenido. Cierra Connectel y vuelve a abrirlo."
	}
	return text
}

func runNativeApp() error {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	baseDir := filepath.Join(localAppData, "TelegramFileDownloader")

	mutex, single := acquireSingleInstanceMutex()
	if !single {
		return fmt.Errorf("Connectel ya está abierto. Cierra la otra ventana antes de iniciar otra copia")
	}
	if mutex != 0 {
		defer pCloseHandle.Call(mutex)
	}
	// Older builds did not use the mutex. Never kill the backend of a still-open
	// older window: doing so leaves that UI showing raw 127.0.0.1 connection
	// errors. Ask the user to close it first instead.
	if pid := activeNativeInstance(baseDir); pid != 0 {
		return fmt.Errorf("Hay otra ventana de Connectel o Telegram Vault abierta (proceso %d). Ciérrala antes de abrir esta versión", pid)
	}
	// Remove remnants of an interrupted download before starting a new one.
	cleanupInterruptedUpdateFiles(filepath.Join(localAppData, "Connectel", "updates"))
	// Start the network check before the backend and other startup work.
	startAutomaticUpdateCheck()
	go pollAutomaticUpdates(uiStop, 2*time.Minute, startAutomaticUpdateCheck)
	go confirmUpdateHealth()
	ensurePlaytimeWatcher()
	prefsPath := vaultPreferencesPath()
	if _, err := os.Stat(prefsPath); errors.Is(err, os.ErrNotExist) {
		if err := saveVaultPreferences(prefsPath, loadVaultPreferences(prefsPath)); err != nil {
			return err
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runBackend(ctx, baseDir); err != nil {
			select {
			case <-backendReady:
			default:
				backendStartError = err
				close(backendReady)
			}
		}
	}()
	ns.Status.State = "starting"
	err := runNativeWindow()
	cancel()
	<-done
	if err == nil {
		if updateErr := launchReadyUpdate(!gameLaunchClosing.Load()); updateErr != nil {
			writeUpdateError(updateErr)
		}
	}
	return err
}

func runBackend(ctx context.Context, baseDir string) error {
	runtimeDir := filepath.Join(baseDir, "runtime", runtimeVersion)
	marker := filepath.Join(runtimeDir, ".ready")
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		if err := installRuntime(ctx, runtimeDir); err != nil {
			return fmt.Errorf("no se pudo preparar el runtime: %w", err)
		}
	}
	ensureFastCrypto(ctx, runtimeDir)
	if err := ctx.Err(); err != nil {
		return err
	}
	appPath := filepath.Join(runtimeDir, "telegram_downloader.py")
	if err := syncEmbeddedFile(appPath, appSource); err != nil {
		return err
	}
	if err := syncEmbeddedFile(filepath.Join(runtimeDir, "ea_library_reader.exe"), eaLibraryReader); err != nil {
		return err
	}
	if err := syncEmbeddedFile(filepath.Join(runtimeDir, "tdlib_download.py"), tdlibSource); err != nil {
		return err
	}
	tdlibPath := filepath.Join(runtimeDir, "tdjson.dll")
	markerPath := filepath.Join(runtimeDir, ".tdlib-"+appVersion)
	info, statErr := os.Stat(tdlibPath)
	if _, err := os.Stat(markerPath); err != nil || statErr != nil || info.Size() != int64(len(tdlibDLL)) {
		if err := os.WriteFile(tdlibPath, tdlibDLL, 0600); err != nil {
			return err
		}
		if err := os.WriteFile(markerPath, nil, 0600); err != nil {
			return err
		}
	}
	pythonExe := filepath.Join(runtimeDir, "pythonw.exe")
	if _, err := os.Stat(pythonExe); err != nil {
		pythonExe = filepath.Join(runtimeDir, "python.exe")
	}
	if _, err := os.Stat(pythonExe); err != nil {
		return fmt.Errorf("runtime incompleto: %w", err)
	}

	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return err
	}
	cleanupStaleBackends(baseDir)
	handshakePath := filepath.Join(baseDir, fmt.Sprintf("native-%d.json", os.Getpid()))
	_ = os.Remove(handshakePath)
	defer os.Remove(handshakePath)

	logPath := filepath.Join(baseDir, "native-backend.log")
	logFile, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if logFile != nil {
		defer logFile.Close()
	}

	cmd := exec.Command(pythonExe, appPath)
	executable, _ := os.Executable()
	cmd.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8", "TELEGRAM_NATIVE_HANDSHAKE="+handshakePath, "CONNECTEL_EXECUTABLE="+executable)
	if logFile != nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	backendJob = attachKillOnCloseJob(cmd.Process.Pid)
	if backendJob != 0 {
		defer func() { pCloseHandle.Call(backendJob); backendJob = 0 }()
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var hs nativeHandshake
	deadline := time.Now().Add(35 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(handshakePath); err == nil {
			if json.Unmarshal(data, &hs) == nil && hs.Port > 0 && hs.Token != "" {
				break
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return fmt.Errorf("el motor interno se cerró al iniciar. Revisa %s", logPath)
		case <-time.After(60 * time.Millisecond):
		}
	}
	if hs.Port == 0 || hs.Token == "" {
		return fmt.Errorf("el motor de Telegram no pudo iniciarse. Revisa %s", logPath)
	}
	apiBase = fmt.Sprintf("http://127.0.0.1:%d", hs.Port)
	apiToken = hs.Token
	close(backendReady)
	scheduleArtworkCleanup(filepath.Join(baseDir, "artwork"), 0)
	select {
	case <-done:
		return nil
	case <-ctx.Done():
	}
	var out map[string]any
	_ = apiPost("/api/shutdown", map[string]any{}, &out)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
	}
	return nil
}

// Stable mtimes also let Python reuse its bytecode cache across launches.
func syncEmbeddedFile(path string, data []byte) error {
	if info, err := os.Stat(path); err == nil && info.Size() == int64(len(data)) {
		if prior, err := os.ReadFile(path); err == nil && bytes.Equal(prior, data) {
			return nil
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".connectel-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func cleanupStaleBackends(baseDir string) {
	paths, _ := filepath.Glob(filepath.Join(baseDir, "native-*.json"))
	client := &http.Client{Timeout: 800 * time.Millisecond}
	requestedShutdown := false
	for _, path := range paths {
		base := filepath.Base(path)
		rawPID := strings.TrimSuffix(strings.TrimPrefix(base, "native-"), ".json")
		if pid, err := strconv.Atoi(rawPID); err == nil && processAlive(pid) {
			continue
		}
		data, err := os.ReadFile(path)
		if err == nil {
			var hs nativeHandshake
			if json.Unmarshal(data, &hs) == nil && hs.Port > 0 && hs.Token != "" {
				raw := bytes.NewReader([]byte("{}"))
				req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/shutdown", hs.Port), raw)
				if req != nil {
					req.Header.Set("X-App-Token", hs.Token)
					req.Header.Set("Content-Type", "application/json")
					if resp, err := client.Do(req); err == nil && resp != nil {
						requestedShutdown = resp.StatusCode == http.StatusOK || requestedShutdown
						io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
						resp.Body.Close()
					}
				}
			}
		}
		_ = os.Remove(path)
	}
	// Da tiempo al backend antiguo a desconectar la sesión SQLite antes de abrir una nueva.
	if requestedShutdown {
		time.Sleep(180 * time.Millisecond)
	}
}

func attachKillOnCloseJob(pid int) uintptr {
	job, _, _ := pCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return 0
	}
	info := jobExtendedLimitInformation{}
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	r, _, _ := pSetInformationJobObject.Call(job, jobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		pCloseHandle.Call(job)
		return 0
	}
	proc, _, _ := pOpenProcess.Call(processTerminate|processSetQuota, 0, uintptr(pid))
	if proc == 0 {
		pCloseHandle.Call(job)
		return 0
	}
	defer pCloseHandle.Call(proc)
	r, _, _ = pAssignProcessToJobObject.Call(job, proc)
	if r == 0 {
		pCloseHandle.Call(job)
		return 0
	}
	return job
}

func apiGet(path string, out any) error {
	if err := backendAvailability(); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodGet, apiBase+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-App-Token", apiToken)
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func apiPost(path string, body any, out any) error {
	if err := backendAvailability(); err != nil {
		return err
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, apiBase+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("X-App-Token", apiToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	if strings.HasPrefix(path, "/api/download") {
		select {
		case jobsWake <- struct{}{}:
		default:
		}
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func backendAvailability() error {
	select {
	case <-backendReady:
		return backendStartError
	default:
		return errors.New("Preparando el motor de Connectel…")
	}
}

func runNativeWindow() error {
	// A Win32 window and its message loop must stay on the same OS thread.
	// Without this, the Go scheduler may move the goroutine and Windows can
	// eventually mark the native window as "No responde" even while the
	// Telegram backend is healthy.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	vaultPrefs = loadVaultPreferences(vaultPreferencesPath())
	loadNotifications()
	updateLocalLocations(vaultPrefs)
	if cached := loadStartupLibrary(); len(cached) > 0 {
		seedNotificationsFromCachedGames(cached)
		ns.Lock()
		ns.Folders = cached
		ns.Unlock()
	}
	settingsVisible = !vaultPrefs.SetupDone
	javaProfile = loadJavaProfile(savedJavaProfilePath(), availableJavaProfiles())
	pSetProcessDPIAware.Call()
	hinst, _, _ := pGetModuleHandleW.Call(0)
	className := utf16("TelegramVaultNativeWindow")
	cursor, _, _ := pLoadCursorW.Call(0, idcArrow)
	icon, _, _ := user32.NewProc("LoadIconW").Call(hinst, 1)
	wc := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		Style:         csHRedraw | csVRedraw | csDblClks,
		LpfnWndProc:   syscall.NewCallback(windowProc),
		HInstance:     hinst,
		HIcon:         icon,
		HCursor:       cursor,
		HbrBackground: 0,
		LpszClassName: className,
	}
	atom, _, e := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return fmt.Errorf("no se pudo registrar la ventana: %v", e)
	}

	face := utf16("Segoe UI Variable Text")
	createDisplayFonts()
	fontCard, _, _ = pCreateFontW.Call(^uintptr(17-1), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	fontCardHi, _, _ = pCreateFontW.Call(^uintptr(34-1), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	fontBody, _, _ = pCreateFontW.Call(^uintptr(15-1), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	fontSmall, _, _ = pCreateFontW.Call(^uintptr(13-1), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	fontSmallHi, _, _ = pCreateFontW.Call(^uintptr(26-1), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	editBrush, _, _ = pCreateSolidBrush.Call(cPanel2)
	searchBrush, _, _ = pCreateSolidBrush.Call(cSearch)

	hwnd, _, e := pCreateWindowExW.Call(
		0x00000001, // WS_EX_DLGMODALFRAME hides the default caption icon.
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16(""))),
		wsOverlappedWindow,
		80, 60, 1280, 820,
		0, 0, hinst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("no se pudo crear la ventana: %v", e)
	}
	mainHWND = hwnd
	applyVaultTheme(hwnd)
	pShowWindow.Call(hwnd, swShowMaximized)
	pUpdateWindow.Call(hwnd)
	go cleanupLegacyUpdateBackup()

	go pollBackend()
	go pollDownloadJobs()

	var m msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if m.Message == 0x100 && m.WParam == 0x7a { // WM_KEYDOWN, VK_F11 (also from a focused edit).
			if m.LParam&(1<<30) == 0 {
				setAppFullscreen(hwnd, !appFullscreen.active)
			}
			continue
		}
		if m.Message == 0x100 && m.WParam == 0x1b {
			if sortMenuOpen {
				sortMenuOpen = false
				pInvalidateRect.Call(hwnd, 0, 0)
				continue
			}
			if detailGame != nil {
				closeGameDetails()
				continue
			}
			if settingsVisible {
				handleVaultSettingsAction("vault_done")
				continue
			}
		}
		if m.Message == 0x100 && detailGame != nil && (m.WParam == 0x25 || m.WParam == 0x27) {
			moveDetailImage(m.WParam == 0x27)
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	close(uiStop)
	disposeShelf()
	disposeGlass()
	for _, h := range []uintptr{fontTitle, fontHero, fontBig, fontSpine, fontCard, fontCardHi, fontBody, fontSmall, fontSmallHi, editBrush, searchBrush} {
		if h != 0 {
			pDeleteObject.Call(h)
		}
	}
	return nil
}

func windowProc(hwnd uintptr, message uint32, wparam, lparam uintptr) uintptr {
	switch message {
	case 0x001c: // WM_ACTIVATEAPP
		if wparam != 0 {
			go apiPost("/api/providers/refresh", map[string]any{"pending_only": true}, nil)
		}
	case 0x007e: // WM_DISPLAYCHANGE
		if appFullscreen.active {
			if bounds, ok := appMonitorBounds(hwnd); ok {
				positionAppWindow(hwnd, bounds)
			}
		}
	case 0x0200: // WM_MOUSEMOVE
		if vaultScrollDragging {
			moveVaultScroll(hwnd, int(int16((lparam>>16)&0xffff)))
			return 0
		}
		glassMouseMove(hwnd, int(int16(lparam&0xffff)), int(int16((lparam>>16)&0xffff)))
		return 0
	case 0x02A3: // WM_MOUSELEAVE
		glassTracking = false
		glassMouseMove(hwnd, -1000, -1000)
		glassTracking = false
		return 0
	case wmCreate:
		mainHWND = hwnd
		searchHWND = createEdit(hwnd, idSearch, false)
		brandNameHWND = createEdit(hwnd, 108, false)
		brandLogoHWND = createEdit(hwnd, 109, false)
		apiIDHWND = createEdit(hwnd, idApiID, false)
		apiHashHWND = createEdit(hwnd, idApiHash, false)
		passwordHWND = createEdit(hwnd, idPassword, true)
		phoneHWND = createEdit(hwnd, 110, false)
		phoneCodeHWND = createEdit(hwnd, 111, false)
		epicCodeHWND = createEdit(hwnd, idEpicCode, false)
		sourceChatHWND = createEdit(hwnd, idSourceChat, false)
		sourceTopicHWND = createEdit(hwnd, idSourceTopic, false)
		setCue(sourceChatHWND, "@usuario o enlace público t.me")
		setCue(sourceTopicHWND, "Nombre del tema")
		setCue(searchHWND, "Buscar en la biblioteca…")
		setCue(apiIDHWND, "Introduce tu API ID")
		setCue(apiHashHWND, "Introduce tu API Hash")
		setCue(passwordHWND, "Contraseña de verificación en dos pasos")
		setCue(phoneHWND, "Número con prefijo internacional, por ejemplo +34…")
		setCue(phoneCodeHWND, "Código recibido de Telegram")
		setCue(epicCodeHWND, "Pega aquí authorizationCode de Epic Games")
		layoutControls(hwnd)
		return 0
	case 0x0024: // WM_GETMINMAXINFO
		info := (*minMaxInfo)(unsafe.Pointer(lparam))
		if !appFullscreen.active {
			info.MinTrackSize = point{1040, 680}
		}
		return 0
	case wmSize:
		if wparam == 1 { // SIZE_MINIMIZED
			windowMinimized.Store(true)
			scrollAnimating = false
			stopWheelClock()
			return 0
		}
		if windowMinimized.Swap(false) {
			select {
			case statusWake <- struct{}{}:
			default:
			}
		}
		layoutControls(hwnd)
		pInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case 0x001A: // WM_SETTINGCHANGE
		wheelSystemSettings.valid = false
		pInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmEraseBkgnd:
		return 1
	case wmCtlColorEdit:
		hdc := wparam
		pSetTextColor.Call(hdc, cText)
		if lparam == searchHWND {
			pSetBkColor.Call(hdc, cSearch)
			return searchBrush
		}
		pSetBkColor.Call(hdc, cPanel2)
		return editBrush
	case wmCommand:
		id := int(wparam & 0xffff)
		code := int((wparam >> 16) & 0xffff)
		if id == idSearch && code == enChange {
			scrollAnimating = false
			ns.Lock()
			ns.Query = strings.ToLower(strings.TrimSpace(getWindowText(searchHWND)))
			ns.ScrollY = 0
			ns.Unlock()
			pInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmMouseWheel:
		if notificationPanelOpen && inRect(int(glassMouse.X), int(glassMouse.Y), notificationPanelBounds) {
			delta := int(int16((wparam >> 16) & 0xffff))
			if delta > 0 { notificationScroll = max(0, notificationScroll-1) }
			if delta < 0 { notificationScroll++ }
			pInvalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if sortMenuOpen {
			return 0
		}
		delta := int(int16((wparam >> 16) & 0xffff))
		if delta == 0 {
			return 0
		}
		distance, animate := wheelPreferences(vaultScrollPage)
		if distance <= 0 {
			return 0
		}
		step := float64(delta) * distance / 120
		ns.Lock()
		// Fine-grained precision-device deltas are already continuous. Preserve
		// their direct movement instead of adding another layer of inertia.
		if !animate || absInt(delta) < 120 {
			scrollAnimating = false
			ns.ScrollY = max(0, min(ns.MaxScroll, ns.ScrollY-fineWheelStep(step)))
			pos := ns.ScrollY
			ns.Unlock()
			pKillTimer.Call(hwnd, 3)
			stopWheelClock()
			setScrollPosition(hwnd, pos)
			pInvalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if !scrollAnimating {
			wheelFineRemainder = 0
			scrollTarget = ns.ScrollY
			scrollFrame = time.Now()
			scrollPosition = float64(ns.ScrollY)
			scrollVelocity = 0
		} else if (step > 0 && float64(scrollTarget) > scrollPosition) || (step < 0 && float64(scrollTarget) < scrollPosition) {
			// A direction reversal responds immediately rather than coasting on.
			scrollTarget = int(math.Round(scrollPosition))
			scrollVelocity = 0
		}
		scrollTarget = max(0, min(ns.MaxScroll, scrollTarget-int(math.Round(step))))
		limit := max(1, vaultScrollPage*2)
		scrollTarget = max(int(scrollPosition)-limit, min(int(scrollPosition)+limit, scrollTarget))
		ns.Unlock()
		if !scrollAnimating {
			scrollAnimating = true
			startWheelClock(hwnd)
		}
		return 0
	case wmVScroll:
		scrollAnimating = false
		code := int(wparam & 0xffff)
		ns.Lock()
		switch code {
		case sbLineUp:
			ns.ScrollY -= 48
		case sbLineDown:
			ns.ScrollY += 48
		case sbPageUp:
			ns.ScrollY -= 520
		case sbPageDown:
			ns.ScrollY += 520
		case sbTop:
			ns.ScrollY = 0
		case sbBottom:
			ns.ScrollY = ns.MaxScroll
		case sbThumbTrack, sbThumbPosition:
			var si scrollInfo
			si.CbSize = uint32(unsafe.Sizeof(si))
			si.FMask = sifTrackPos
			pGetScrollInfo.Call(hwnd, 1, uintptr(unsafe.Pointer(&si)))
			ns.ScrollY = int(si.NTrackPos)
		}
		clampScrollLocked()
		pos := ns.ScrollY
		ns.Unlock()
		setScrollPosition(hwnd, pos)
		pInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmLButtonDown:
		x := int(int16(lparam & 0xffff))
		y := int(int16((lparam >> 16) & 0xffff))
		if !beginVaultScroll(hwnd, x, y) {
			beforeDetail, beforeSettings, beforeView := detailGame, settingsVisible, telegramView
			ns.RLock()
			beforeFilter, beforeGame := ns.Filter, ns.CurrentGame
			ns.RUnlock()
			animateControlClick(hwnd, x, y)
			handleClick(x, y, false)
			ns.RLock()
			changed := beforeFilter != ns.Filter || beforeGame != ns.CurrentGame
			ns.RUnlock()
			if (changed || beforeDetail != detailGame || beforeSettings != settingsVisible || beforeView != telegramView) && clickAnimationKey != "vault_settings" && clickAnimationKey != "brand_home" {
				clickAnimationRect = rect{}
				clickAnimationKey = ""
				pKillTimer.Call(hwnd, 20)
			}
		}
		return 0
	case 0x0202: // WM_LBUTTONUP
		if vaultScrollDragging {
			vaultScrollDragging = false
			user32.NewProc("ReleaseCapture").Call()
			pInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case 0x0215: // WM_CAPTURECHANGED
		vaultScrollDragging = false
		return 0
	case wmLButtonDbl:
		x := int(int16(lparam & 0xffff))
		y := int(int16((lparam >> 16) & 0xffff))
		handleClick(x, y, true)
		return 0
	case wmAppRefresh:
		if telegramView == "auth" {
			ns.RLock()
			st := ns.Status
			ns.RUnlock()
			if telegramLoginMode != "phone" && st.State == "needs_login" && st.PhoneLoginState == "" && (st.QRState == "" || st.QRState == "expired") {
				requestQR(false)
			}
			if st.State == "ready" || st.State == "no_chat" {
				telegramView = ""
				ns.Lock()
				ns.Filter = "telegram"
				ns.Unlock()
			}
		}
		layoutControls(hwnd)
		pInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmAppJobs:
		if downloadsNeedRepaint() {
			pInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmAppNotifications:
		pSetTimer.Call(hwnd, notificationToastTimer, 3000, 0)
		pInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmTimer:
		if wparam == notificationBellTimer {
			if time.Since(notificationBellStarted) >= notificationBellDuration {
				pKillTimer.Call(hwnd, notificationBellTimer)
				notificationBellStarted = time.Time{}
			}
			pInvalidateRect.Call(hwnd, uintptr(unsafe.Pointer(&notificationBellBounds)), 0)
			return 0
		}
		if wparam == notificationToastTimer {
			pKillTimer.Call(hwnd, notificationToastTimer)
			pInvalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if wparam == downloadDismissTimer {
			pKillTimer.Call(hwnd, downloadDismissTimer)
			pInvalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if wparam == 20 {
			duration := 240 * time.Millisecond
			if clickAnimationKey == "vault_settings" || clickAnimationKey == "vault_theme" {
				duration = 400 * time.Millisecond
			}
			if time.Since(clickAnimationStart) >= duration {
				pKillTimer.Call(hwnd, 20)
				clickAnimationRect = rect{}
			}
			pInvalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if wparam == 19 {
			if time.Since(themeTransitionStart) >= 420*time.Millisecond {
				pKillTimer.Call(hwnd, 19)
				themeTransition.close()
				themeTransition = nil
				layoutControls(hwnd)
				pInvalidateRect.Call(searchHWND, 0, 1)
			}
			pInvalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if wparam == 3 {
			scrollFrameQueued.Store(false)
			if scrollAnimating {
				ns.Lock()
				scrollTarget = min(scrollTarget, ns.MaxScroll)
				old := ns.ScrollY
				now := time.Now()
				elapsed := now.Sub(scrollFrame).Seconds()
				scrollFrame = now
				scrollPosition, scrollVelocity = easeWheelScroll(scrollPosition, scrollVelocity, float64(scrollTarget), elapsed)
				ns.ScrollY = max(0, min(ns.MaxScroll, int(math.Round(scrollPosition))))
				if math.Abs(scrollPosition-float64(scrollTarget)) < 0.05 {
					ns.ScrollY = scrollTarget
					scrollAnimating = false
				}
				repaint := old != ns.ScrollY || !scrollAnimating
				ns.Unlock()
				if repaint {
					if !settingsVisible && detailGame == nil && telegramView == "" {
						var client rect
						pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client)))
						dirty := rect{210, 110, client.Right, client.Bottom}
						pInvalidateRect.Call(hwnd, uintptr(unsafe.Pointer(&dirty)), 0)
					} else {
						pInvalidateRect.Call(hwnd, 0, 0)
					}
				}
			}
			if !scrollAnimating {
				pKillTimer.Call(hwnd, 3)
				stopWheelClock()
			}
			return 0
		}
		if wparam == glassAnimationTimer {
			glassTimer(hwnd)
			return 0
		}
		if wparam == downloadAnimationTimer {
			if downloadBar.bounds != (rect{}) {
				pInvalidateRect.Call(hwnd, uintptr(unsafe.Pointer(&downloadBar.bounds)), 0)
			}
			if time.Since(downloadBar.started) >= downloadAnimationDuration {
				pKillTimer.Call(hwnd, downloadAnimationTimer)
			}
			return 0
		}
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 {
			if downloadBar.bounds != (rect{}) && ps.RcPaint == downloadBar.bounds {
				drawDownloadBar(hdc, ps.RcPaint, downloadBar.value(time.Now()))
			} else {
				drawWindow(hwnd, hdc, ps.RcPaint)
			}
			pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		}
		return 0
	case wmClose:
		pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		stopWheelClock()
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(message), wparam, lparam)
	return r
}

func createEdit(parent uintptr, id int, password bool) uintptr {
	style := uintptr(wsChild | wsTabStop | esAutoHScroll)
	if password {
		style |= esPassword
	}
	edge := uintptr(wsExClientEdge)
	if id == idSearch {
		edge = 0
	}
	h, _, _ := pCreateWindowExW.Call(edge, uintptr(unsafe.Pointer(utf16("EDIT"))), uintptr(unsafe.Pointer(utf16(""))), style,
		0, 0, 100, 32, parent, uintptr(id), 0, 0)
	pSendMessageW.Call(h, wmSetFont, fontBody, 1)
	pShowWindowCtl.Call(h, swHide)
	return h
}

func setCue(hwnd uintptr, text string) {
	pSendMessageW.Call(hwnd, emSetCueBanner, 1, uintptr(unsafe.Pointer(utf16(text))))
}

func getWindowText(hwnd uintptr) string {
	buf := make([]uint16, 2048)
	n, _, _ := pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:n])
}

func setWindowText(hwnd uintptr, text string) {
	pSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(utf16(text))))
}

func layoutControls(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	var rc rect
	pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	w := int(rc.Right - rc.Left)
	if identityVisible && settingsVisible && telegramView == "" {
		left := w/2 - 228
		pSetWindowPos.Call(brandNameHWND, 0, uintptr(left), 218, 456, 36, swpNoZOrder|swpShow)
		pSetWindowPos.Call(brandLogoHWND, 0, uintptr(left), 298, 130, 36, swpNoZOrder|swpShow)
	} else {
		pShowWindowCtl.Call(brandNameHWND, swHide)
		pShowWindowCtl.Call(brandLogoHWND, swHide)
	}
	ns.RLock()
	state := ns.Status.State
	qrState := ns.Status.QRState
	phoneLoginState := ns.Status.PhoneLoginState
	nativeState := ns.Status.NativePairing
	ns.RUnlock()
	if settingsVisible && telegramView == "" {
		pShowWindowCtl.Call(searchHWND, swHide)
		ns.RLock()
		pending := ns.Status.EpicAuthPending
		ns.RUnlock()
		if pending && settingsSource == "epic" && vaultSourceEnabled("epic") && !guideVisible && !identityVisible {
			x := w / 2
			pSetWindowPos.Call(epicCodeHWND, 0, uintptr(x), 284, uintptr(w-48-x), 36, swpNoZOrder|swpShow)
		} else {
			pShowWindowCtl.Call(epicCodeHWND, swHide)
		}
	} else if telegramView == "" && detailGame == nil && themeTransition == nil && ns.Filter != "offers" && ns.Filter != "downloads" {
		pShowWindowCtl.Call(epicCodeHWND, swHide)
		pShowWindowCtl.Call(searchHWND, swShow)
		pSetWindowPos.Call(searchHWND, 0, 271, 84, uintptr(max(260, min(420, w-610))-84), 21, swpNoZOrder|swpShow)
	} else {
		pShowWindowCtl.Call(searchHWND, swHide)
		pShowWindowCtl.Call(epicCodeHWND, swHide)
	}
	if telegramView == "source" {
		x := w/2 - 220
		pSetWindowPos.Call(sourceChatHWND, 0, uintptr(x), 250, 440, 40, swpNoZOrder|swpShow)
		pSetWindowPos.Call(sourceTopicHWND, 0, uintptr(x), 323, 440, 40, swpNoZOrder|swpShow)
	} else {
		pShowWindowCtl.Call(sourceChatHWND, swHide)
		pShowWindowCtl.Call(sourceTopicHWND, swHide)
	}
	if telegramView == "auth" && state == "needs_credentials" {
		pShowWindowCtl.Call(apiIDHWND, swShow)
		pShowWindowCtl.Call(apiHashHWND, swShow)
		x := max(260, w/2-220)
		pSetWindowPos.Call(apiIDHWND, 0, uintptr(x), 285, 440, 40, swpNoZOrder|swpShow)
		pSetWindowPos.Call(apiHashHWND, 0, uintptr(x), 345, 440, 40, swpNoZOrder|swpShow)
	} else {
		pShowWindowCtl.Call(apiIDHWND, swHide)
		pShowWindowCtl.Call(apiHashHWND, swHide)
	}
	if (telegramView == "auth" && state == "needs_login" && (qrState == "needs_password" || phoneLoginState == "password")) ||
		(telegramView == "native_auth" && nativeState == "password") {
		pShowWindowCtl.Call(passwordHWND, swShow)
		x := max(260, w/2-220)
		pSetWindowPos.Call(passwordHWND, 0, uintptr(x), 320, 440, 40, swpNoZOrder|swpShow)
	} else {
		pShowWindowCtl.Call(passwordHWND, swHide)
	}
	if telegramView == "auth" && state == "needs_login" && telegramLoginMode == "phone" {
		x := max(260, w/2-220)
		phoneState := phoneLoginState
		if phoneState == "" {
			pSetWindowPos.Call(phoneHWND, 0, uintptr(x), 335, 440, 40, swpNoZOrder|swpShow)
			pShowWindowCtl.Call(phoneCodeHWND, swHide)
		} else if phoneState == "code" {
			pShowWindowCtl.Call(phoneHWND, swHide)
			pSetWindowPos.Call(phoneCodeHWND, 0, uintptr(x), 335, 440, 40, swpNoZOrder|swpShow)
		} else {
			pShowWindowCtl.Call(phoneHWND, swHide)
			pShowWindowCtl.Call(phoneCodeHWND, swHide)
		}
	} else {
		pShowWindowCtl.Call(phoneHWND, swHide)
		pShowWindowCtl.Call(phoneCodeHWND, swHide)
	}
}

func pollBackend() {
	select {
	case <-backendReady:
	case <-uiStop:
		return
	}
	lastGeneration := -1
	lastFileCount := -1
	started := time.Now()
	ns.RLock()
	holdingStartup := len(ns.Folders) > 0
	ns.RUnlock()
	var pending []gameFolder
	var pendingValid bool
	var lastSnapshot time.Time
	var snapshotDirty bool
	var savedLocalRevision uint64
	var preloadCursor int
	for {
		changed := false
		ns.Lock()
		if ns.Toast != "" && time.Now().After(ns.ToastUntil) {
			ns.Toast = ""
			changed = true
		}
		ns.Unlock()
		var st appStatus
		if err := apiGet("/api/status", &st); err != nil {
			msg := friendlyBackendNetworkError(err)
			ns.Lock()
			if ns.LastError != msg {
				ns.LastError = msg
				changed = true
			}
			ns.Unlock()
		} else {
			ns.Lock()
			oldState, oldCount, oldScan, oldMsgs, oldQR, oldPhoneLogin := ns.Status.State, ns.Status.FileCount, ns.Status.Scanning, ns.Status.ScannedMessages, ns.Status.QRState, ns.Status.PhoneLoginState
			oldSteam, oldEpic, oldUbi, oldEA, oldProviderSync := ns.Status.SteamCount, ns.Status.EpicCount, ns.Status.UbisoftCount, ns.Status.EACount, ns.Status.ProviderSyncing
			oldSteamPending, oldSteamConnected := ns.Status.SteamAuthPending, ns.Status.SteamConnected
			oldEpicPending := ns.Status.EpicAuthPending
			if ns.Status.Error != st.Error || ns.Status.Topic != st.Topic || ns.Status.Chat != st.Chat || !reflect.DeepEqual(ns.Status.ProviderMessages, st.ProviderMessages) {
				changed = true
			}
			if ns.Status.NativePairing != st.NativePairing || ns.Status.NativeError != st.NativeError || !reflect.DeepEqual(ns.Status.NativeQR, st.NativeQR) {
				changed = true
			}
			ns.Status = st
			if ns.LastError != "" {
				changed = true
			}
			ns.LastError = ""
			if oldState != st.State || oldCount != st.FileCount || oldScan != st.Scanning || oldMsgs != st.ScannedMessages || oldQR != st.QRState || oldPhoneLogin != st.PhoneLoginState || oldSteam != st.SteamCount || oldEpic != st.EpicCount || oldUbi != st.UbisoftCount || oldEA != st.EACount || oldProviderSync != st.ProviderSyncing || oldSteamPending != st.SteamAuthPending || oldSteamConnected != st.SteamConnected || oldEpicPending != st.EpicAuthPending {
				changed = true
			}
			generationChanged := st.LibraryGeneration != lastGeneration
			if generationChanged {
				lastGeneration = st.LibraryGeneration
				// Provider libraries can finish at different times. Refresh the root
				// summaries without throwing the user out of an open Telegram game.
				lastFileCount = -1
				changed = true
			}
			currentGame := ns.CurrentGame
			ns.Unlock()

			// The library root only receives compact game-folder summaries. We never
			// copy every Telegram file into the native UI anymore. This keeps paint
			// and search work bounded even for very large chats.
			if st.FileCount != lastFileCount || generationChanged {
				var games struct {
					Games      []gameFolder `json:"games"`
					Total      int          `json:"total"`
					Generation int          `json:"generation"`
					FileCount  int          `json:"file_count"`
				}
				if err := apiGet("/api/games", &games); err == nil && games.Generation == lastGeneration {
					snapshotDirty = true
					if holdingStartup {
						pending, pendingValid = games.Games, true
					} else {
						ns.Lock()
						newGames := newlyDetectedGameFolders(ns.Folders, games.Games)
						ns.Folders = games.Games
						ns.Unlock()
						// Enqueue metadata as soon as the provider snapshot introduces a
						// game, instead of waiting for the normal visible-card preloader.
						for _, game := range newGames {
							requestGameMetadata(game)
						}
					}
					lastFileCount = st.FileCount
					changed = true
				}
				if currentGame != "" {
					if loadGameFiles(currentGame, false) == nil {
						changed = true
					}
				}
			}
			if holdingStartup && pendingValid {
				ready := !st.ProviderSyncing && !st.Scanning && st.State != "starting" && st.State != "connecting" && st.State != "locating_chat"
				if ready && time.Since(started) >= 2500*time.Millisecond {
					if len(pending) > 0 {
						ns.Lock()
						newGames := newlyDetectedGameFolders(ns.Folders, pending)
						ns.Folders = pending
						ns.Unlock()
						for _, game := range newGames {
							requestGameMetadata(game)
						}
						changed = true
					}
					holdingStartup = false
				} else if time.Since(started) >= 2500*time.Millisecond {
					ns.Lock()
					merged := mergeIncompleteStartupGames(ns.Folders, pending)
					newGames := newlyDetectedGameFolders(ns.Folders, merged)
					ns.Folders = merged
					ns.Unlock()
					for _, game := range newGames {
						requestGameMetadata(game)
					}
					if len(newGames) > 0 {
						changed = true
					}
				}
			}
			stable := !st.ProviderSyncing && !st.Scanning && st.State != "starting" && st.State != "connecting" && st.State != "locating_chat"
			if stable && !holdingStartup {
				ns.RLock()
				currentFolders := ns.Folders
				ns.RUnlock()
				recordLibraryNotifications(currentFolders)
			}
			localGameState.Lock()
			localRevision := localGameState.revision
			localGameState.Unlock()
			if !holdingStartup && stable && time.Since(started) > 3*time.Second && time.Since(lastSnapshot) > 15*time.Second && (snapshotDirty || localRevision != savedLocalRevision || time.Since(lastSnapshot) > 24*time.Hour) {
				ns.RLock()
				snapshot := ns.Folders
				ns.RUnlock()
				if len(snapshot) > 0 {
					lastSnapshot = time.Now()
					if saveStartupLibrary(snapshot) == nil {
						snapshotDirty = false
						savedLocalRevision = localRevision
					}
				}
			}
		}
		ns.RLock()
		library := ns.Folders
		ns.RUnlock()
		delay := 1200 * time.Millisecond
		if windowMinimized.Load() || providerPlayBusy.Load() {
			delay = 5 * time.Second
		} else {
			preloadCursor = preloadGameMetadata(library, preloadCursor)
			refreshLocalLibrary(library)
		}
		if changed && mainHWND != 0 {
			pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
		}
		select {
		case <-uiStop:
			return
		case <-statusWake:
		case <-time.After(delay):
		}
	}
}

func preloadGameMetadata(games []gameFolder, cursor int) int {
	if len(games) == 0 {
		return 0
	}
	cursor %= len(games)
	for n := 0; n < min(32, len(games)); n++ {
		if !requestGameMetadata(games[cursor]) {
			break
		}
		cursor = (cursor + 1) % len(games)
	}
	return cursor
}

func newlyDetectedGameFolders(previous, current []gameFolder) []gameFolder {
	known := make(map[string]struct{}, len(previous))
	for _, game := range previous {
		known[catalogKey(game)] = struct{}{}
	}
	seen := make(map[string]struct{}, len(current))
	added := make([]gameFolder, 0)
	for _, game := range current {
		key := catalogKey(game)
		if _, ok := known[key]; ok {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		added = append(added, game)
	}
	return added
}

func pollDownloadJobs() {
	active := false
	for {
		delay := 2 * time.Second
		if active {
			delay = 250 * time.Millisecond
		}
		select {
		case <-uiStop:
			return
		case <-jobsWake:
		case <-time.After(delay):
		}
		ns.RLock()
		ready := ns.Status.State == "ready"
		ns.RUnlock()
		if !ready && !active {
			continue
		}
		var jobs struct {
			Jobs map[string]downloadJob `json:"jobs"`
		}
		if apiGet("/api/jobs", &jobs) != nil {
			active = false
			continue
		}
		active = false
		for _, job := range jobs.Jobs {
			if !downloadFinished(job) {
				active = true
				break
			}
		}
		ns.Lock()
		changed := !reflect.DeepEqual(ns.Jobs, jobs.Jobs)
		if changed {
			ns.Jobs = jobs.Jobs
		}
		ns.Unlock()
		if changed {
			recordDownloadNotifications(jobs.Jobs)
		}
		if changed && mainHWND != 0 {
			pPostMessageW.Call(mainHWND, wmAppJobs, 0, 0)
		}
	}
}

func loadGameFiles(game string, notify bool) error {
	if strings.TrimSpace(game) == "" {
		return nil
	}
	var lib struct {
		Game       string     `json:"game"`
		Items      []fileItem `json:"items"`
		Total      int        `json:"total"`
		Generation int        `json:"generation"`
	}
	path := "/api/game-files?game=" + url.QueryEscape(game)
	if err := apiGet(path, &lib); err != nil {
		if notify {
			setActionResult(err, "")
		}
		return err
	}
	ns.Lock()
	if ns.CurrentGame == game {
		ns.Items = lib.Items
		// Remove selections that are no longer part of the folder.
		valid := make(map[int64]bool, len(lib.Items))
		for _, it := range lib.Items {
			valid[it.ID] = true
		}
		for id := range ns.Selected {
			if !valid[id] {
				delete(ns.Selected, id)
			}
		}
	}
	ns.Unlock()
	if notify && mainHWND != 0 {
		pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
	}
	return nil
}

func requestQR(userInitiated bool) {
	ns.Lock()
	if ns.QRRefreshing {
		ns.Unlock()
		return
	}
	ns.QRRefreshing = true
	ns.Unlock()
	go func() {
		defer func() { ns.Lock(); ns.QRRefreshing = false; ns.Unlock() }()
		var r struct {
			Authorized bool     `json:"authorized"`
			Matrix     []string `json:"matrix"`
		}
		err := apiPost("/api/qr", map[string]any{}, &r)
		ns.Lock()
		if err != nil {
			ns.LastError = err.Error()
		} else if !r.Authorized {
			ns.QRMatrix = r.Matrix
			ns.Toast = "QR listo. Escanéalo desde Telegram > Ajustes > Dispositivos."
			ns.ToastUntil = time.Now().Add(4 * time.Second)
		}
		ns.Unlock()
		if mainHWND != 0 {
			pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
		}
	}()
}

func handleClick(x, y int, dbl bool) {
	if handleNotificationClick(x, y) {
		return
	}
	if handleLibrarySortMenuClick(x, y) {
		return
	}
	if downloadPauseHit.job != "" && inRect(x, y, downloadPauseHit.bounds) {
		if !dbl {
			path, message := "/api/pause-download", "Pausando descarga…"
			if downloadPauseHit.paused {
				path, message = "/api/resume-download", "Reanudando descarga…"
			}
			go actionPost(path, map[string]any{"job_id": downloadPauseHit.job}, message)
		}
		return
	}
	if downloadCancelHit.job != "" && inRect(x, y, downloadCancelHit.bounds) {
		if !dbl {
			go actionPost("/api/cancel-download", map[string]any{"job_id": downloadCancelHit.job}, "Cancelando descarga…")
		}
		return
	}
	if downloadNoticeHit.job != "" && inRect(x, y, downloadNoticeHit.bounds) {
		if !dbl {
			applyDownloadNotice()
			pInvalidateRect.Call(mainHWND, 0, 0)
		}
		return
	}
	if inRect(x, y, downloadNoticeSurface) {
		return
	}
	if detailGame != nil {
		handleDetailClick(x, y, dbl)
		return
	}
	for _, hit := range providerHits {
		if !inRect(x, y, hit.R) {
			continue
		}
		if dbl {
			return
		}
		if hit.Key == "minecraft" && hit.Action == "java_play" {
			if javaProfile.ID != "" || selectJavaProfile(hit.R) {
				go startJavaProfile(javaProfile)
			}
			return
		}
		if hit.Key == "minecraft" && hit.Action == "java_profiles" {
			selectJavaProfile(hit.R)
			return
		}
		if hit.Action == "install" && chooseInstallPlatform(hit.Text, hit.R) {
			return
		}
		if hit.Action == "uninstall" {
			msg := fmt.Sprintf("¿Quieres abrir las opciones para desinstalar %s?", hit.Text)
			ret, _, _ := pMessageBoxW.Call(mainHWND, uintptr(unsafe.Pointer(utf16(msg))), uintptr(unsafe.Pointer(utf16("Confirmar desinstalación"))), 0x00000004|0x00000030|0x00000100)
			if ret != 6 {
				return
			}
		}
		go providerActionPost(hit.Key, hit.SourceID, hit.LauncherID, hit.Text, hit.Action)
		return
	}
	// Explicit download buttons take priority over their parent game/file cards.
	for _, h := range quickDownloadHits {
		if inRect(x, y, h.R) {
			if dbl {
				return
			}
			if h.Key == "download_game_quick" {
				quickDownloadGame(h.Text)
			} else if h.Key == "download_file_quick" {
				quickDownloadFile(h.ID)
			} else if h.Key == "local_play_quick" {
				ns.RLock()
				var game gameFolder
				for _, candidate := range ns.Folders {
					if candidate.Source == "telegram" && candidate.Name == h.Text {
						game = candidate
						break
					}
				}
				ns.RUnlock()
				if game.Name != "" && playLocalGame(game, h.R, false) {
					recordGamePlayed(game.Name)
					closeAfterGameLaunch()
				}
			} else if h.Key == "local_uninstall_quick" {
				ns.RLock()
				var game gameFolder
				for _, candidate := range ns.Folders {
					if candidate.Source == "telegram" && candidate.Name == h.Text {
						game = candidate
						break
					}
				}
				ns.RUnlock()
				if game.Name != "" {
					uninstallLocalGame(game)
				}
			}
			return
		}
	}
	for _, h := range sidebarHits {
		if inRect(x, y, h.R) {
			scrollAnimating = false
			ns.Lock()
			if h.Key == "brand_home" {
				ns.CurrentGame = ""
				ns.Filter = "all"
				ns.Query = ""
				ns.ScrollY = 0
				ns.Unlock()
				setWindowText(searchHWND, "")
				layoutControls(mainHWND)
				pInvalidateRect.Call(mainHWND, 0, 0)
				return
			}
			clearSearch := ns.CurrentGame == ""
			ns.Filter = h.Key
			ns.ScrollY = 0
			if clearSearch {
				ns.Query = ""
			}
			ns.Unlock()
			if clearSearch {
				setWindowText(searchHWND, "")
			}
			layoutControls(mainHWND)
			pInvalidateRect.Call(mainHWND, 0, 0)
			return
		}
	}
	for _, h := range actionHits {
		if inRect(x, y, h.R) {
			if handleShelfAction(h, dbl) {
				return
			}
			if h.Key == "search_clear" {
				scrollAnimating = false
				ns.Lock()
				ns.Query = ""
				ns.ScrollY = 0
				ns.Unlock()
				setWindowText(searchHWND, "")
				pInvalidateRect.Call(mainHWND, 0, 0)
				return
			}
			if h.Key == "search_home" {
				scrollAnimating = false
				ns.Lock()
				ns.Query = ""
				ns.Filter = "all"
				ns.ScrollY = 0
				ns.Unlock()
				setWindowText(searchHWND, "")
				pInvalidateRect.Call(mainHWND, 0, 0)
				return
			}
			if h.Key == "offer_url" {
				openDetailsURL(h.Text)
				return
			}
			if h.Key == "vault_sort" {
				chooseLibraryOrder(h.R)
				return
			}
			if h.Key == "vault_turbo" {
				chooseDownloadMode(h.R)
				return
			}
			if h.Key == "download_connections" || h.Key == "download_rate" {
				chooseDownloadOption(h.Key, h.R)
				return
			}
			if handleVaultSettingsAction(h.Key) {
				return
			}
			switch h.Key {
			case "telegram_source":
				ns.RLock()
				st := ns.Status
				ns.RUnlock()
				setWindowText(sourceChatHWND, st.SourceChat)
				setWindowText(sourceTopicHWND, st.SourceTopic)
				telegramView = "source"
				pSendMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
			case "telegram_auth":
				telegramView = "auth"
				telegramLoginMode = "qr"
				pSendMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
			case "telegram_native_auth":
				telegramView = "native_auth"
				pSendMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
				go actionPost("/api/telegram/native/pair", map[string]any{}, "Vinculación iniciada")
			case "telegram_native_password":
				password := getWindowText(passwordHWND)
				setWindowText(passwordHWND, "")
				go actionPost("/api/telegram/native/password", map[string]any{"password": password}, "Comprobando contraseña…")
			case "telegram_native_confirm":
				go actionPost("/api/telegram/native/confirm", map[string]any{}, "Confirmando la vinculación…")
			case "close_telegram":
				telegramView = ""
				pSendMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
			case "save_source":
				chat := strings.TrimSpace(getWindowText(sourceChatHWND))
				topic := strings.TrimSpace(getWindowText(sourceTopicHWND))
				if chat == "" {
					setActionResult(errors.New("Introduce el nombre del chat."), "")
					return
				}
				telegramView = ""
				ns.Lock()
				ns.CurrentGame = ""
				ns.Filter = "telegram"
				ns.Items = nil
				ns.Selected = map[int64]bool{}
				ns.Query = ""
				ns.ScrollY = 0
				ns.Unlock()
				setWindowText(searchHWND, "")
				pSendMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
				go actionPost("/api/telegram/source", map[string]any{"chat": chat, "topic": topic}, "Origen guardado")
			case "qr":
				requestQR(true)
			case "login_phone":
				telegramLoginMode = "phone"
				setWindowText(phoneHWND, "")
				setWindowText(phoneCodeHWND, "")
				pSendMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
			case "login_qr":
				telegramLoginMode = "qr"
				setWindowText(phoneHWND, "")
				setWindowText(phoneCodeHWND, "")
				pSendMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
			case "send_phone_code":
				phone := strings.TrimSpace(getWindowText(phoneHWND))
				go actionPost("/api/telegram/phone/send-code", map[string]any{"phone": phone}, "Solicitando código a Telegram…")
			case "submit_phone_code":
				code := strings.TrimSpace(getWindowText(phoneCodeHWND))
				setWindowText(phoneCodeHWND, "")
				go actionPost("/api/telegram/phone/sign-in", map[string]any{"code": code}, "Verificando código…")
			case "save_credentials":
				apiID := strings.TrimSpace(getWindowText(apiIDHWND))
				apiHash := strings.TrimSpace(getWindowText(apiHashHWND))
				go actionPost("/api/config", map[string]any{"api_id": apiID, "api_hash": apiHash}, "Configuración guardada")
			case "password":
				pwd := getWindowText(passwordHWND)
				go func() {
					var out map[string]any
					err := apiPost("/api/password", map[string]any{"password": pwd}, &out)
					if err == nil {
						setWindowText(passwordHWND, "")
					}
					setActionResult(err, "Sesión autorizada")
				}()
			case "refresh":
				go actionPost("/api/rescan", map[string]any{}, "Actualizando la biblioteca…")
			case "ea_diagnostic", "telegram_diagnostic":
				go func(key string) {
					filename := "ea_diagnostico.txt"
					if key == "telegram_diagnostic" {
						filename = "telegram_diagnostico.txt"
					}
					path := filepath.Join(os.Getenv("APPDATA"), "TelegramFileDownloader", filename)
					if _, err := os.Stat(path); err != nil {
						setActionResult(errors.New("No hay diagnóstico aún: para EA pulsa Actualizar; para Telegram completa una descarga"), "")
						return
					}
					err := exec.Command("notepad.exe", path).Start()
					setActionResult(err, "Diagnóstico abierto en el Bloc de notas")
				}(h.Key)
			case "ubisoft_diagnostic":
				go func() {
					path := filepath.Join(os.Getenv("APPDATA"), "TelegramFileDownloader", "ubisoft_diagnostico.txt")
					if _, err := os.Stat(path); err != nil {
						setActionResult(errors.New("Pulsa Actualizar para crear primero el informe de Ubisoft"), "")
						return
					}
					err := exec.Command("notepad.exe", path).Start()
					setActionResult(err, "Diagnóstico de Ubisoft abierto en el Bloc de notas")
				}()
			case "epic_connect":
				go actionPost("/api/providers/epic/connect", map[string]any{}, "Epic abierto: copia authorizationCode y pégalo en la aplicación")
			case "epic_submit":
				code := strings.TrimSpace(getWindowText(epicCodeHWND))
				go func() {
					var out map[string]any
					err := apiPost("/api/providers/epic/complete", map[string]any{"code": code}, &out)
					if err == nil {
						setWindowText(epicCodeHWND, "")
					}
					setActionResult(err, "Epic Games conectado; sincronizando biblioteca…")
				}()
			case "retry":
				go actionPost("/api/retry", map[string]any{"clear_chat": false}, "Reintentando conexión…")
			case "reselect":
				go actionPost("/api/retry", map[string]any{"clear_chat": true}, "Buscando el chat de videojuegos…")
			case "folder":
				ns.RLock()
				game := ns.CurrentGame
				ns.RUnlock()
				go actionPost("/api/open-folder", map[string]any{"game": game}, "Carpeta abierta")
			case "back":
				ns.Lock()
				ns.CurrentGame = ""
				ns.Items = nil
				ns.Selected = map[int64]bool{}
				ns.Filter = "all"
				ns.Query = ""
				ns.ScrollY = 0
				ns.Unlock()
				setWindowText(searchHWND, "")
				pInvalidateRect.Call(mainHWND, 0, 0)
			case "ea_library":
				go providerActionPost("ea", "", "", "", "library")
			case "ea_sync":
				go actionPost("/api/providers/ea/sync", map[string]any{}, "Abriendo Biblioteca de EA para sincronizar…")
			case "telegram_desktop":
				go telegramDesktopAction("/api/telegram/desktop")
			case "telegram_import":
				go telegramDesktopAction("/api/telegram/import-desktop")
			case "download":
				downloadSelected()
			case "download_game":
				downloadCurrentGame()
			case "clear_selection":
				ns.Lock()
				ns.Selected = map[int64]bool{}
				ns.Unlock()
				pInvalidateRect.Call(mainHWND, 0, 0)
			}
			return
		}
	}
	for _, h := range folderHits {
		if inRect(x, y, h.R) {
			ns.RLock()
			var selected gameFolder
			for _, g := range ns.Folders {
				if g.Name == h.Text && g.Source == h.Key && g.SourceID == h.SourceID {
					selected = g
					break
				}
			}
			ns.RUnlock()
			if selected.Name != "" {
				openGameDetails(selected)
				return
			}
			game := h.Text
			ns.Lock()
			ns.CurrentGame = game
			ns.Items = nil
			ns.Selected = map[int64]bool{}
			ns.Filter = "all"
			ns.Query = ""
			ns.ScrollY = 0
			ns.Unlock()
			setWindowText(searchHWND, "")
			pInvalidateRect.Call(mainHWND, 0, 0)
			go loadGameFiles(game, true)
			return
		}
	}
	for _, h := range cardHits {
		if inRect(x, y, h.R) {
			if dbl {
				go func(id int64) {
					var out map[string]any
					err := apiPost("/api/download", map[string]any{"ids": []int64{id}}, &out)
					setActionResult(err, "Descarga iniciada")
				}(h.ID)
			} else {
				ns.Lock()
				ns.Selected[h.ID] = !ns.Selected[h.ID]
				ns.Unlock()
				pInvalidateRect.Call(mainHWND, 0, 0)
			}
			return
		}
	}
}

func actionPost(path string, body any, ok string) {
	var out map[string]any
	err := apiPost(path, body, &out)
	setActionResult(err, ok)
}

func providerActionPost(source, sourceID, launcherID, name, action string) {
	if action == "play" {
		if !providerPlayBusy.CompareAndSwap(false, true) {
			return
		}
		defer providerPlayBusy.Store(false)
		setActionResult(nil, "Iniciando "+name+"…")
	}
	var out map[string]any
	err := apiPost("/api/providers/action", map[string]any{
		"source": source, "source_id": sourceID, "launcher_id": launcherID, "name": name, "action": action,
	}, &out)
	if err == nil && source == "steam" && action == "play" {
		path, _ := out["launch_steam"].(string)
		appid, _ := out["steam_appid"].(string)
		cmd, e := steamLaunchCommand(path, appid)
		if e == nil {
			e = cmd.Start()
		}
		if e != nil {
			setActionResult(e, "")
			return
		}
		go cmd.Wait()
		recordGamePlayed(name)
		closeAfterGameLaunch()
		return
	}
	if err == nil && action == "play" && source == "ea" {
		path, _ := out["launch_ea_exe"].(string)
		cmd, e := localProviderLaunchCommand(path)
		launcher, _ := out["launch_ea_launcher"].(string)
		if e == nil && launcher != "" {
			e = startEALauncherMinimized(launcher)
		}
		if e == nil {
			e = cmd.Start()
		}
		if e != nil {
			setActionResult(e, "")
			return
		}
		go cmd.Wait()
		recordGamePlayed(name)
		closeAfterGameLaunch()
		return
	}
	if err == nil && action == "play" && source == "ubisoft" {
		raw, _ := out["launch_ubisoft_id"].(string)
		id, e := strconv.ParseUint(raw, 10, 32)
		if e != nil || id == 0 {
			setActionResult(errors.New("No se pudo validar el identificador de Ubisoft."), "")
			return
		}
		uri := "uplay://launch/" + strconv.FormatUint(id, 10) + "/0"
		result, _, _ := pShellExecuteDetails.Call(mainHWND, uintptr(unsafe.Pointer(utf16("open"))), uintptr(unsafe.Pointer(utf16(uri))), 0, 0, 1)
		if result <= 32 {
			setActionResult(fmt.Errorf("Windows no pudo abrir Ubisoft Connect (código %d).", result), "")
			return
		}
		recordGamePlayed(name)
		closeAfterGameLaunch()
		return
	}
	if err == nil && action == "play" && source == "epic" {
		raw, _ := out["launch_epic_uri"].(string)
		if !validEpicLaunchURI(raw) {
			setActionResult(errors.New("No se pudo validar la orden de Epic Games."), "")
			return
		}
		directory, _ := out["launch_epic_dir"].(string)
		if e := beginEpicWait(); e != nil {
			setActionResult(e, "")
			return
		}
		result, _, _ := pShellExecuteDetails.Call(mainHWND, uintptr(unsafe.Pointer(utf16("open"))), uintptr(unsafe.Pointer(utf16(raw))), 0, 0, 1)
		if result <= 32 {
			endEpicWait()
			setActionResult(fmt.Errorf("Windows no pudo abrir Epic Games (código %d).", result), "")
			return
		}
		if !canWatchEpicFolder(directory) {
			setActionResult(nil, "Epic ha recibido la orden. No se ha podido localizar la carpeta para confirmar el arranque.")
			time.AfterFunc(5*time.Second, endEpicWait)
			return
		}
		if e := waitForEpicGame(directory, name); e != nil {
			setActionResult(e, "")
		}
		return
	}
	if err == nil && action == "play" && out["launched"] == true {
		recordGamePlayed(name)
		closeAfterGameLaunch()
		return
	}
	msg := "Orden enviada al launcher"
	if v, ok := out["message"].(string); ok && strings.TrimSpace(v) != "" {
		msg = v
	}
	setActionResult(err, msg)
}

func validEpicLaunchURI(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "com.epicgames.launcher" && u.Host == "apps" && u.User == nil && u.Path != "" && u.Query().Get("action") == "launch" && u.Query().Get("silent") == "true"
}

func startEALauncherMinimized(path string) error {
	name := strings.ToLower(filepath.Base(path))
	if !filepath.IsAbs(path) || (name != "ealauncher.exe" && name != "eadesktop.exe" && name != "origin.exe") {
		return errors.New("No se pudo validar EA app.")
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return errors.New("No se encontró EA app en el equipo.")
	}
	result, _, _ := pShellExecuteDetails.Call(mainHWND, uintptr(unsafe.Pointer(utf16("open"))), uintptr(unsafe.Pointer(utf16(path))), 0, uintptr(unsafe.Pointer(utf16(filepath.Dir(path)))), 7)
	if result <= 32 {
		return fmt.Errorf("Windows no pudo iniciar EA app (código %d).", result)
	}
	return nil
}

func localProviderLaunchCommand(path string) (*exec.Cmd, error) {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".exe") {
		return nil, errors.New("No se pudo validar el ejecutable del juego.")
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, errors.New("No se encontró el ejecutable del juego. Actualiza la biblioteca.")
	}
	cmd := exec.Command(path)
	cmd.Dir = filepath.Dir(path)
	return cmd, nil
}

func steamLaunchCommand(path, appid string) (*exec.Cmd, error) {
	id, err := strconv.ParseUint(appid, 10, 32)
	if err != nil || id == 0 || !strings.EqualFold(filepath.Base(path), "steam.exe") || !filepath.IsAbs(path) {
		return nil, errors.New("No se pudo validar el inicio de Steam.")
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, errors.New("No se encontró Steam en el equipo.")
	}
	cmd := exec.Command(path, "-silent", "-applaunch", strconv.FormatUint(id, 10))
	cmd.Dir = filepath.Dir(path)
	return cmd, nil
}

var gameLaunchClosing atomic.Bool

func closeAfterGameLaunch() {
	if mainHWND != 0 {
		gameLaunchClosing.Store(true)
		pPostMessageW.Call(mainHWND, wmClose, 0, 0)
	}
}
func setActionResult(err error, ok string) {
	ns.Lock()
	ns.Toast = ok
	ns.ToastError = err != nil
	ns.ToastUntil = time.Now().Add(5 * time.Second)
	if err != nil {
		ns.Toast = err.Error()
		ns.ToastUntil = time.Now().Add(9 * time.Second)
	}
	ns.Unlock()
	if mainHWND != 0 {
		pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
	}
}

func telegramDesktopAction(endpoint string) {
	ns.RLock()
	ids := make([]int64, 0, len(ns.Selected))
	for id, chosen := range ns.Selected {
		if chosen {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		for _, it := range ns.Items {
			ids = append(ids, it.ID)
		}
	}
	ns.RUnlock()
	if len(ids) == 0 {
		setActionResult(errors.New("No hay archivos de Telegram en esta carpeta"), "")
		return
	}
	var out map[string]any
	err := apiPost(endpoint, map[string]any{"ids": ids}, &out)
	message := "Operación completada"
	if v, ok := out["message"].(string); ok && v != "" {
		message = v
	}
	setActionResult(err, message)
}

func downloadSelected() {
	ns.RLock()
	ids := make([]int64, 0, len(ns.Selected))
	for id, on := range ns.Selected {
		if on {
			ids = append(ids, id)
		}
	}
	ns.RUnlock()
	if len(ids) == 0 {
		setActionResult(errors.New("Selecciona uno o más archivos de la biblioteca."), "")
		return
	}
	go func() {
		var out map[string]any
		err := apiPost("/api/download", map[string]any{"ids": ids}, &out)
		setActionResult(err, "Descarga iniciada")
	}()
}

func quickDownloadGame(game string) {
	if strings.TrimSpace(game) == "" {
		setActionResult(errors.New("Selecciona un juego de Telegram."), "")
		return
	}
	go func() {
		var out map[string]any
		err := apiPost("/api/download-game", map[string]any{"game": game}, &out)
		setActionResult(err, "Descarga de "+game+" iniciada en Connectel")
	}()
}

func quickDownloadFile(id int64) {
	go func() {
		var out map[string]any
		err := apiPost("/api/download", map[string]any{"ids": []int64{id}}, &out)
		setActionResult(err, "Descarga iniciada en Connectel")
	}()
}

func downloadCurrentGame() {
	ns.RLock()
	game := ns.CurrentGame
	ns.RUnlock()
	quickDownloadGame(game)
}

func drawWindow(hwnd, hdc uintptr, dirty rect) {
	var rc rect
	pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	w, h := int(rc.Right), int(rc.Bottom)
	if w <= 0 || h <= 0 {
		return
	}
	if frameBuffer == nil || frameBuffer.width != w || frameBuffer.height != h {
		dirty = rect{0, 0, int32(w), int32(h)}
		frameBuffer.close()
		frameBuffer = nil
		mem, _, _ := pCreateCompatibleDC.Call(hdc)
		if mem == 0 {
			return
		}
		bmp, _, _ := pCreateCompatibleBitmap.Call(hdc, uintptr(w), uintptr(h))
		if bmp == 0 {
			pDeleteDC.Call(mem)
			return
		}
		old, _, _ := pSelectObject.Call(mem, bmp)
		frameBuffer = &glassSurface{dc: mem, bitmap: bmp, old: old, width: w, height: h}
	}
	mem := frameBuffer.dc
	saved, _, _ := pSaveDC.Call(mem)
	pIntersectClipRect.Call(mem, uintptr(dirty.Left), uintptr(dirty.Top), uintptr(dirty.Right), uintptr(dirty.Bottom))
	defer pRestoreDC.Call(mem, saved)
	if detailGame != nil {
		ambient.target = gameCover(*detailGame)
	} else if settingsVisible || telegramView != "" {
		ambient.target = ""
	}
	refreshAmbient()
	drawGlassBackground(mem, w, h)
	ns.RLock()
	st := ns.Status
	lastErr := ns.LastError
	toast := ns.Toast
	toastError := ns.ToastError
	toastUntil := ns.ToastUntil
	ns.RUnlock()
	actionHits = nil
	quickDownloadHits = nil
	providerHits = nil
	sidebarHits = nil
	folderHits = nil
	cardHits = nil
	downloadNoticeHit = downloadControl{}
	downloadNoticeSurface = rect{}
	vaultScrollPage = 0
	notificationBellBounds = rect{int32(w-67), int32(h-69), int32(w-19), int32(h-21)}
	if notificationPanelOpen {
		notificationPanelBounds = notificationPanelRect(w, h)
	}
	mouse := glassMouse
	notificationSuppressBackgroundHover = notificationCoversPoint(int(mouse.X), int(mouse.Y))
	if notificationSuppressBackgroundHover {
		// The overlay owns this pointer position. Keep cards underneath from
		// growing or lighting up while drawing the library and details.
		glassMouse = point{-1000, -1000}
	}

	switch {
	case detailGame != nil:
		drawGameDetails(mem, w, h)
	case telegramView == "source":
		drawTelegramSource(mem, w, h)
	case telegramView == "auth":
		drawAuth(mem, w, h, st)
	case telegramView == "native_auth":
		drawNativePairing(mem, w, h, st)
	case settingsVisible:
		drawVaultSettings(mem, w, h, st)
	default:
		drawLibrary(mem, w, h, st)
	}
	drawVaultScrollbar(mem, w, h)
	drawLibrarySortMenu(mem, w, h)
	if downloadNoticeHit.job == "" {
		downloadCancelHit = downloadControl{}
		downloadPauseHit = downloadControl{}
		downloadBar.bounds = rect{}
		pKillTimer.Call(hwnd, downloadAnimationTimer)
	}
	if lastErr != "" {
		drawToast(mem, w, h, lastErr, cDanger)
	} else if toast != "" && time.Now().Before(toastUntil) {
		color := cAccent2
		if toastError {
			color = cDanger
		}
		drawToast(mem, w, h, toast, color)
	}
	drawControlClick(mem)
	glassMouse = mouse
	notificationSuppressBackgroundHover = false
	drawNotificationCenter(mem, w, h)
	if themeTransition != nil && themeTransition.width == w && themeTransition.height == h {
		t := math.Min(1, time.Since(themeTransitionStart).Seconds()/0.42)
		t = 1 - math.Pow(1-t, 3)
		x, y := int(transitionOrigin.X), int(transitionOrigin.Y)
		maxX := max(x, w-x)
		maxY := max(y, h-y)
		radius := int(math.Ceil(math.Hypot(float64(maxX), float64(maxY)) * t))
		saved, _, _ := pSaveDC.Call(mem)
		region, _, _ := pGlassEllipse.Call(uintptr(x-radius), uintptr(y-radius), uintptr(x+radius+1), uintptr(y+radius+1))
		if region != 0 {
			pGlassClip.Call(mem, region, 4)
			pDeleteObject.Call(region)
		}
		pBitBlt.Call(mem, 0, 0, uintptr(w), uintptr(h), themeTransition.dc, 0, 0, srccopy)
		pRestoreDC.Call(mem, saved)
	}
	if dirty.Right > dirty.Left && dirty.Bottom > dirty.Top {
		pBitBlt.Call(hdc, uintptr(dirty.Left), uintptr(dirty.Top), uintptr(dirty.Right-dirty.Left), uintptr(dirty.Bottom-dirty.Top), mem, uintptr(dirty.Left), uintptr(dirty.Top), srccopy)
	}
}

func drawLibrary(hdc uintptr, w, h int, st appStatus) {
	sidebarW := 210
	sidebarHits = append(sidebarHits, hitRect{R: rect{20, 24, 192, 76}, Key: "brand_home"})
	name, logo := vaultBrand()
	brandRect := func(r rect) rect {
		if clickAnimationKey != "brand_home" {
			return r
		}
		t := time.Since(clickAnimationStart).Seconds() / 0.24
		if t < 0 || t >= 1 {
			return r
		}
		s := 1 + 0.08*math.Sin(math.Pi*t)
		const cx, cy = 105.0, 48.0
		return rect{int32(math.Round(cx + (float64(r.Left)-cx)*s)), int32(math.Round(cy + (float64(r.Top)-cy)*s)), int32(math.Round(cx + (float64(r.Right)-cx)*s)), int32(math.Round(cy + (float64(r.Bottom)-cy)*s))}
	}
	if name == connectelName && logo == "C" {
		drawProviderIcon(hdc, brandRect(rect{29, 32, 62, 65}), "connectel")
		drawProviderIcon(hdc, brandRect(rect{66, 34, 181, 63}), "connectel-wordmark")
	} else {
		text(hdc, logo, rect{30, 26, 55, 71}, fontCard, cAccent2, dtCenter|dtVCenter|dtSingleLine)
		text(hdc, name, rect{57, 26, 180, 71}, fontCard, cText, dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
	}

	ns.RLock()
	currentGame := ns.CurrentGame
	currentFilter := ns.Filter
	query := ns.Query
	foldersCopy := visibleLibrarySources(ns.Folders)
	itemsCopy := ns.Items // Replaced as a complete snapshot by loadGameFiles.
	selectedCopy := make(map[int64]bool, len(ns.Selected))
	selectedCount := 0
	for id, v := range ns.Selected {
		if v {
			selectedCopy[id] = true
			selectedCount++
		}
	}
	scroll := ns.ScrollY
	ns.RUnlock()

	// Sidebar: at the root we only show game folders. Inside a game folder,
	// category filters apply to that folder's files only.
	y := 104
	if currentGame == "" {
		providers := []struct{ key, label string }{{"all", "Todos"}, {"telegram", "Telegram"}, {"steam", "Steam"}, {"epic", "Epic Games"}, {"ubisoft", "Ubisoft"}, {"ea", "EA app"}, {"microsoft", "Microsoft Store"}, {"minecraft", "Minecraft Launcher"}}
		counts := librarySourcesCache.counts
		for _, c := range providers {
			if !vaultSourceEnabled(c.key) {
				continue
			}
			r := rect{14, int32(y), 196, int32(y + 42)}
			if currentFilter == c.key {
				roundFill(hdc, r, cPanel2, 20)
				roundFill(hdc, rect{14, int32(y + 11), 18, int32(y + 31)}, cAction, 4)
			}
			labelColor := cMuted
			if currentFilter != c.key && glassHoverLevel(r) > 0 {
				drawGlassPanel(hdc, r, 16, 0)
			}
			if currentFilter == c.key {
				labelColor = cText
			}
			if c.key == "all" || c.key == "offers" {
				icon := "▦"
				if c.key == "offers" {
					icon = "%"
				}
				text(hdc, icon, rect{27, int32(y), 49, int32(y + 42)}, fontCard, labelColor, dtCenter|dtVCenter|dtSingleLine)
			} else {
				drawProviderIcon(hdc, rect{28, int32(y + 11), 48, int32(y + 31)}, c.key)
			}
			font := fontBody
			if c.key == "minecraft" || c.key == "microsoft" {
				font = fontSmall
			}
			text(hdc, c.label, rect{54, int32(y), 166, int32(y + 42)}, font, labelColor, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
			if c.key != "offers" {
				text(hdc, strconv.Itoa(counts[c.key]), rect{145, int32(y), 182, int32(y + 42)}, fontSmall, cMuted, dtRight|dtVCenter|dtSingleLine)
			}
			sidebarHits = append(sidebarHits, hitRect{R: r, Key: c.key})
			y += 48
		}
		r := rect{14, int32(max(y+8, h-62)), 196, int32(max(y+8, h-62) + 42)}
		color := cMuted
		if currentFilter == "downloads" {
			roundFill(hdc, r, cPanel2, 20)
			color = cText
		} else if glassHoverLevel(r) > 0 {
			drawGlassPanel(hdc, r, 16, 0)
		}
		text(hdc, "↓", rect{27, r.Top, 49, r.Bottom}, fontCard, color, dtCenter|dtVCenter|dtSingleLine)
		text(hdc, "Descargas", rect{54, r.Top, 160, r.Bottom}, fontBody, color, dtLeft|dtVCenter|dtSingleLine)
		if active := len(activeNotificationJobs()); active > 0 {
			badge := rect{160, r.Top + 10, 184, r.Top + 32}
			roundFill(hdc, badge, cSignal, 12)
			text(hdc, strconv.Itoa(active), badge, fontSmall, rgb(34, 4, 15), dtCenter|dtVCenter|dtSingleLine)
		}
		sidebarHits = append(sidebarHits, hitRect{R: r, Key: "downloads"})
	} else {
		cats := []struct{ key, label string }{
			{"all", "Todos"}, {"video", "Vídeos"}, {"image", "Imágenes"}, {"audio", "Audio"}, {"document", "Documentos"}, {"archive", "Comprimidos"}, {"app", "Aplicaciones"}, {"other", "Otros"},
		}
		counts := map[string]int{"all": len(itemsCopy)}
		for _, it := range itemsCopy {
			counts[it.Category]++
		}
		for _, c := range cats {
			r := rect{14, int32(y), 196, int32(y + 42)}
			if currentFilter == c.key {
				drawGlassPanel(hdc, r, 16, 2)
				fill(hdc, rect{14, int32(y + 8), 18, int32(y + 34)}, cAccent)
			}
			labelColor := cMuted
			if currentFilter == c.key {
				labelColor = cText
			}
			text(hdc, c.label, rect{30, int32(y), 142, int32(y + 42)}, fontBody, labelColor, dtLeft|dtVCenter|dtSingleLine)
			text(hdc, strconv.Itoa(counts[c.key]), rect{145, int32(y), 182, int32(y + 42)}, fontSmall, cMuted, dtRight|dtVCenter|dtSingleLine)
			sidebarHits = append(sidebarHits, hitRect{R: r, Key: c.key})
			y += 48
		}
	}

	if currentGame == "" && currentFilter == "downloads" {
		text(hdc, "Descargas", rect{236, 17, int32(w - 260), 50}, fontTitle, cText, dtLeft|dtVCenter|dtSingleLine)
		drawVaultHeaderActions(hdc, w)
		drawDownloadsPage(hdc, w, h)
		return
	}

	// Top bar / breadcrumb.
	titleX := 236
	if currentGame != "" {
		rBack := rect{236, 22, 326, 60}
		drawButton(hdc, rBack, "← Juegos", false)
		actionHits = append(actionHits, hitRect{R: rBack, Key: "back"})
		titleX = 342
		text(hdc, currentGame, rect{int32(titleX), 22, int32(w - 500), 50}, fontTitle, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	} else {
		if query != "" || currentFilter != "all" {
			back := rect{236, 17, 269, 50}
			text(hdc, "←", back, fontCard, glassMix(cText, cAccent2, glassHoverLevel(back)), dtCenter|dtVCenter|dtSingleLine)
			actionHits = append(actionHits, hitRect{R: back, Key: "search_home"})
			titleX = 276
		}
		tab := rect{int32(titleX), 17, int32(min(w-260, titleX+286)), 50}
		label := providerLabel(currentFilter)
		if currentFilter == "all" {
			label = "Biblioteca"
		}
		text(hdc, label, rect{tab.Left, tab.Top, tab.Right - 10, tab.Bottom}, fontTitle, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	}
	gameCount := 0
	if currentGame == "" {
		gameCount = len(prepareLibraryView(foldersCopy, query, currentFilter, true))
	}
	statusLine := fmt.Sprintf("%d juegos", gameCount)
	if currentFilter == "telegram" && st.Chat != "" {
		statusLine = st.Chat
		if st.Topic != "" {
			statusLine += " / " + st.Topic
		}
	}
	if st.ProviderSyncing && currentGame == "" {
		statusLine += " · Sincronizando…"
	}
	if currentGame != "" {
		statusLine = fmt.Sprintf("%d archivos dentro de esta carpeta", len(itemsCopy))
	}
	if st.Scanning && vaultSourceEnabled("telegram") && (currentGame != "" || currentFilter == "telegram") {
		if currentGame == "" {
			statusLine = fmt.Sprintf("%d juegos · %d archivos · analizando %d mensajes…", st.GameCount, st.FileCount, st.ScannedMessages)
		} else {
			statusLine += fmt.Sprintf(" · el chat sigue analizándose (%d mensajes)", st.ScannedMessages)
		}
	}
	statusX := 236
	if currentGame != "" {
		statusX = titleX
	}
	text(hdc, statusLine, rect{int32(statusX), 53, int32(w - 500), 72}, fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	{
		searchWidth := max(260, min(420, w-610))
		roundFill(hdc, rect{236, 74, int32(236 + searchWidth), 114}, cSearch, 18)
		text(hdc, "⌕", rect{245, 74, 267, 113}, fontCard, cMuted, dtCenter|dtVCenter|dtSingleLine)
		if currentGame == "" {
			sortLeft := int32(236 + searchWidth + 14)
			sortRight := sortLeft + 306
			if sortRight > int32(w-24) {
				sortRight = int32(w - 24)
			}
			if sortRight-sortLeft >= 120 {
				rSort := rect{sortLeft, 74, sortRight, 115}
				drawLibrarySortButton(hdc, rSort)
				actionHits = append(actionHits, hitRect{R: rSort, Key: "vault_sort"})
			}
		}
		if query != "" && currentGame == "" {
			x := int32(236 + max(260, min(420, w-610)))
			button := rect{x - 34, 77, x - 5, 111}
			text(hdc, "×", button, fontCard, cMuted, dtCenter|dtVCenter|dtSingleLine)
			actionHits = append(actionHits, hitRect{R: button, Key: "search_clear"})
		}
	}

	xRight := drawVaultHeaderActions(hdc, w)
	if currentGame == "" {
		drawViewSwitch(hdc, w-24-96-16)
	}
	if currentGame != "" && len(itemsCopy) > 0 && selectedCount == 0 {
		rGame := rect{int32(xRight - 170), 22, int32(xRight), 60}
		drawButton(hdc, rGame, "Descargar juego", true)
		actionHits = append(actionHits, hitRect{R: rGame, Key: "download_game"})
		xRight -= 180
	}
	if selectedCount > 0 {
		rDown := rect{int32(xRight - 170), 22, int32(xRight), 60}
		drawButton(hdc, rDown, fmt.Sprintf("Descargar (%d)", selectedCount), true)
		actionHits = append(actionHits, hitRect{R: rDown, Key: "download"})
		xRight -= 180
		rClear := rect{int32(xRight - 110), 22, int32(xRight), 60}
		drawButton(hdc, rClear, "Limpiar", false)
		actionHits = append(actionHits, hitRect{R: rClear, Key: "clear_selection"})
	}

	top := 128
	if currentGame == "" {
		message := st.ProviderMessages[currentFilter]
		if currentFilter == "telegram" {
			message = st.Error
		}
		if message != "" {
			text(hdc, message, rect{236, 119, int32(w - 24), 155}, fontSmall, cMuted, dtLeft|dtWordBreak|dtEndEllipsis)
			top = 163
		}
	}
	availW := w - sidebarW - 48
	cardW := 243
	gap := 16
	cols := max(1, (availW+gap)/(cardW+gap))
	cardW = (availW - gap*(cols-1)) / cols
	cardH := 150
	if currentGame == "" {
		cardH = 288
	}
	startX := sidebarW + 24
	footer := h - 16
	// Active downloads live inside the notification center.
	job, showProgress := downloadJob{}, false
	var notice rect
	if showProgress {
		notice = downloadNoticeBounds(w, h, downloadMinimized[job.ID] && !downloadFinished(job))
	}
	drawScrollableLayer(hdc, rect{int32(sidebarW), int32(top), int32(w), int32(footer)}, func() {
		if currentGame == "" {
			view := prepareLibraryView(foldersCopy, query, currentFilter, true)
			rows := (len(view) + cols - 1) / cols
			shelfH := 0
			if showsShelf(currentFilter, query, len(view)) {
				shelfH = shelfBlock
			}
			contentH := rows*(cardH+gap) + 12 + shelfH
			if showProgress && rows > 0 && contentH > int(notice.Top)-top {
				contentH += int(notice.Bottom-notice.Top) + 16
			}
			maxScroll := max(0, contentH-(footer-top))
			if scroll > maxScroll {
				scroll = maxScroll
			}
			ns.Lock()
			ns.ScrollY = scroll
			ns.MaxScroll = maxScroll
			ns.Unlock()
			setScrollRange(mainHWND, maxScroll, max(1, footer-top), scroll)
			if shelfH == 0 {
				ambient.target = ""
			} else if scroll < shelfH+12 {
				heading := "Todos los juegos"
				if currentFilter != "all" {
					heading = "Todo en " + providerLabel(currentFilter)
				}
				drawShelf(hdc, view, startX, top+12-scroll, availW, top, footer, heading)
			}
			firstRow := max(0, (scroll-shelfH)/(cardH+gap)-1)
			lastRow := min(rows, max(0, scroll-shelfH+h-top)/(cardH+gap)+2)
			for i := firstRow * cols; i < min(len(view), lastRow*cols); i++ {
				entry := view[i]
				g := entry.game
				row, col := i/cols, i%cols
				x := startX + col*(cardW+gap)
				yCard := top + 12 + shelfH + row*(cardH+gap) - scroll
				if yCard+cardH <= top || yCard >= footer {
					continue
				}
				r := rect{int32(x), int32(yCard), int32(x + cardW), int32(yCard + cardH)}
				telegramGame, installs, installedProviders := entry.telegram, entry.installs, entry.installed
				drawCachedGameCard(hdc, r, g)
				activateCardButtons(g.gameFolder, r)
				folderHits = append(folderHits, hitRect{R: visibleCardRect(r, top, footer), Key: g.Source, Text: g.Name, SourceID: g.SourceID})
				if telegramGame.Source == "telegram" {
					drawTelegramCardActions(hdc, r, top, footer, telegramGame, installs, installedProviders, entry.installing)
				} else {
					drawProviderActions(hdc, r, g.gameFolder, top, footer)
				}
				activeCardBounds, activeCardLevel = rect{}, 0
			}
			if len(view) == 0 {
				msg := "Todavía no se han encontrado videojuegos."
				if query != "" {
					msg = "No hay carpetas que coincidan con la búsqueda."
				} else if st.State == "starting" || st.ProviderSyncing || st.Scanning {
					msg = "Cargando la biblioteca…"
				}
				text(hdc, msg, rect{int32(sidebarW + 24), 150, int32(w - 24), 220}, fontBody, cMuted, dtCenter|dtVCenter|dtSingleLine)
			}
		} else {
			view := filteredItems(itemsCopy, currentFilter)
			rows := (len(view) + cols - 1) / cols
			contentH := rows * (cardH + gap)
			if showProgress && rows > 0 && contentH > int(notice.Top)-top {
				contentH += int(notice.Bottom-notice.Top) + 16
			}
			maxScroll := max(0, contentH-(footer-top))
			if scroll > maxScroll {
				scroll = maxScroll
			}
			ns.Lock()
			ns.ScrollY = scroll
			ns.MaxScroll = maxScroll
			ns.Unlock()
			setScrollRange(mainHWND, maxScroll, max(1, footer-top), scroll)
			firstRow := max(0, scroll/(cardH+gap)-1)
			lastRow := min(rows, (scroll+(h-top))/(cardH+gap)+2)
			for i := firstRow * cols; i < min(len(view), lastRow*cols); i++ {
				it := view[i]
				row, col := i/cols, i%cols
				x := startX + col*(cardW+gap)
				yCard := top + row*(cardH+gap) - scroll
				if yCard+cardH <= top || yCard >= footer {
					continue
				}
				r := rect{int32(x), int32(yCard), int32(x + cardW), int32(yCard + cardH)}
				drawFileCard(hdc, r, it, selectedCopy[it.ID])
				cardHits = append(cardHits, hitRect{R: visibleCardRect(r, top, footer), ID: it.ID})
				button := rect{r.Right - 118, r.Bottom - 42, r.Right - 12, r.Bottom - 10}
				quickDownloadHits = append(quickDownloadHits, hitRect{R: visibleCardRect(button, top, footer), Key: "download_file_quick", ID: it.ID})
			}
			if len(view) == 0 {
				text(hdc, "Esta carpeta no contiene archivos que coincidan con el filtro.", rect{int32(sidebarW + 24), 150, int32(w - 24), 220}, fontBody, cMuted, dtCenter|dtVCenter|dtSingleLine)
			}
		}
	})
	if showProgress {
		drawJobProgress(hdc, notice, job)
	}
}

func visibleCardRect(r rect, top, bottom int) rect {
	r.Top = int32(max(int(r.Top), top))
	r.Bottom = int32(min(int(r.Bottom), bottom))
	return r
}

func drawProviderActions(hdc uintptr, r rect, game gameFolder, top, bottom int) {
	if game.Installing {
		bounds := rect{r.Left + 14, r.Bottom - 46, r.Right - 14, r.Bottom - 12}
		drawButton(hdc, bounds, installProgressLabel(game), false)
		return
	}
	if game.Installed == nil {
		return
	}
	buttons := []struct{ label, action string }{{"Instalar", "install"}}
	if *game.Installed {
		buttons = []struct{ label, action string }{{"Jugar", "play"}, {"Desinstalar", "uninstall"}}
	}
	if game.Source == "microsoft" {
		buttons = buttons[:1]
	}
	if game.Source == "minecraft" && game.SourceID == "java" {
		buttons = []struct{ label, action string }{{"Jugar", "java_play"}, {"Cambiar perfil", "java_profiles"}}
	} else if game.Source == "minecraft" {
		buttons = buttons[:1]
	}
	left, right := r.Left+14, r.Right-14
	width := (right - left - int32(8*(len(buttons)-1))) / int32(len(buttons))
	for i, button := range buttons {
		bounds := rect{left, r.Bottom - 46, left + width, r.Bottom - 12}
		if i == 0 {
			drawGameActionButton(hdc, bounds, button.label)
		} else {
			drawButton(hdc, bounds, button.label, false)
		}
		providerHits = append(providerHits, hitRect{R: visibleCardRect(bounds, top, bottom),
			Key: game.Source, Text: game.Name, SourceID: game.SourceID, LauncherID: game.LauncherID, Action: button.action})
		left += width + 8
	}
}

func installProgressLabel(game gameFolder) string {
	if p := game.InstallProgress; p != nil && !math.IsNaN(*p) && !math.IsInf(*p, 0) && *p >= 0 && *p <= 100 {
		return fmt.Sprintf("Descargando · %.0f%%", *p)
	}
	return "Instalando o pendiente…"
}

func filteredFolders(folders []gameFolder, q, source string) []gameFolder {
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]gameFolder, 0, len(folders))
	for _, g := range folders {
		if source != "" && source != "all" && g.Source != source {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(g.Name+" "+gameDisplayName(g)), q) {
			continue
		}
		out = append(out, g)
	}
	return out
}

func groupedFolders(folders []gameFolder, q, source string) []groupedFolder {
	filtered := filteredFolders(folders, q, source)
	out := make([]groupedFolder, 0, len(filtered))
	by := map[string]int{}
	byArticle := map[string][]int{}
	for _, g := range filtered {
		key := gameGroupingKey(g)
		if key == "" {
			key = g.Source + "|" + g.SourceID
		}
		idx, ok := by[key]
		article := ""
		if !ok {
			article = articleTitleKey(g.Name)
			for _, i := range byArticle[article] {
				if out[i].Source != g.Source {
					idx, ok = i, true
					break
				}
			}
		}
		if !ok {
			if article != "" {
				byArticle[article] = append(byArticle[article], len(out))
			}
			by[key] = len(out)
			out = append(out, groupedFolder{gameFolder: g, Variants: []gameFolder{g}})
		} else {
			out[idx].Variants = append(out[idx].Variants, g)
			by[key] = idx
		}
	}
	order := vaultPrefs.SortOrder
	if order != "" && order != "original" {
		recentDates := map[string]int64{}
		playedDates := map[string]int64{}
		if order == "recent" || order == "last_played" {
			for _, group := range out {
				key := gameHistoryKey(group.Name)
				if order == "recent" {
					recentDates[key] = groupedGameRecent(group)
				} else {
					playedDates[key] = groupedGameLastPlayed(group)
				}
			}
		}
		recentPlayCutoff := time.Now().AddDate(0, 0, -30).UnixNano()
		counts := map[string]int{}
		if order == "platform" {
			for _, group := range out {
				seen := map[string]bool{}
				for _, variant := range group.Variants {
					if !seen[variant.Source] {
						counts[variant.Source]++
						seen[variant.Source] = true
					}
				}
			}
		}
		platform := func(g groupedFolder) string {
			best := g.Source
			for _, variant := range g.Variants {
				if counts[variant.Source] > counts[best] || counts[variant.Source] == counts[best] && providerLabel(variant.Source) < providerLabel(best) {
					best = variant.Source
				}
			}
			return best
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i], out[j]
			switch order {
			case "recent":
				if da, db := recentDates[gameHistoryKey(a.Name)], recentDates[gameHistoryKey(b.Name)]; da != db {
					return da > db
				}
			case "last_played":
				da, db := playedDates[gameHistoryKey(a.Name)], playedDates[gameHistoryKey(b.Name)]
				ra, rb := da >= recentPlayCutoff, db >= recentPlayCutoff
				if ra != rb {
					return ra
				}
				if ra && da != db {
					return da > db
				}
				if ia, ib := groupedGameInstalled(a), groupedGameInstalled(b); ia != ib {
					return ia
				}
				if da != db {
					return da > db
				}
			case "platform":
				sa, sb := platform(a), platform(b)
				if counts[sa] != counts[sb] {
					return counts[sa] > counts[sb]
				}
				pa, pb := strings.ToLower(providerLabel(sa)), strings.ToLower(providerLabel(sb))
				if pa != pb {
					return pa < pb
				}
			case "installed", "uninstalled":
				ia, ib := groupedGameInstalled(a), groupedGameInstalled(b)
				if ia != ib {
					if order == "installed" {
						return ia
					}
					return !ia
				}
			}
			return strings.ToLower(gameDisplayName(a.gameFolder)) < strings.ToLower(gameDisplayName(b.gameFolder))
		})
	}
	return out
}

func providerLabel(source string) string {
	switch source {
	case "all":
		return "Biblioteca"
	case "steam":
		return "Steam"
	case "epic":
		return "Epic Games"
	case "ubisoft":
		return "Ubisoft Connect"
	case "ea":
		return "EA app"
	case "microsoft":
		return "Microsoft Store"
	case "minecraft":
		return "Minecraft Launcher"
	case "telegram":
		return "Telegram"
	default:
		return "Biblioteca"
	}
}

func providerBadge(source string) string {
	switch source {
	case "steam":
		return "STEAM"
	case "epic":
		return "EPIC"
	case "ubisoft":
		return "UBI"
	case "ea":
		return "EA"
	case "telegram":
		return "TG"
	default:
		return "GAME"
	}
}

func drawGameFolderCard(hdc uintptr, r rect, g groupedFolder) {
	drawGameFolderCardScaled(hdc, r, g, 1)
}

func drawGameFolderCardScaled(hdc uintptr, r rect, g groupedFolder, scale int32) {
	baseWidth := int((r.Right - r.Left) / scale)
	coverTarget := groupedCardCover(g, baseWidth-4, 138)
	saved := glassClip(hdc, r, 24*scale)
	drawFrostedArtwork(hdc, r, coverTarget)
	drawGlassPanel(hdc, r, 24*scale, 0)
	cover := rect{r.Left + 2*scale, r.Top + 2*scale, r.Right - 2*scale, r.Top + 140*scale}
	if !drawRoundedArtworkMode(hdc, cover, coverTarget, false, coverCanFitWithoutCropping(coverTarget, int(cover.Right-cover.Left), int(cover.Bottom-cover.Top)), 22*scale) {
		fill(hdc, cover, cPanel2)
		font := fontCard
		if scale > 1 {
			font = fontCardHi
		}
		text(hdc, providerLabel(g.Source), cover, font, cMuted, dtCenter|dtVCenter|dtSingleLine)
	}
	pRestoreDC.Call(hdc, saved)
	strokeRound(hdc, r, glassMix(cLine, cText, 0.12+glassHoverLevel(r)*0.25), int(scale), 24*scale)
	base := g.gameFolder
	r.Top += 140 * scale
	cardFont, smallFont := fontCard, fontSmall
	if scale > 1 {
		cardFont, smallFont = fontCardHi, fontSmallHi
	}
	for i, variant := range g.Variants {
		drawProviderIcon(hdc, rect{r.Left + (14+int32(i*34))*scale, r.Top + 14*scale, r.Left + (42+int32(i*34))*scale, r.Top + 42*scale}, variant.Source)
	}
	hasTelegram := false
	telegramGame := base
	for _, variant := range g.Variants {
		if variant.Source == "telegram" {
			hasTelegram = true
			telegramGame = variant
			break
		}
	}
	titleLeft := r.Left + (14+int32(min(5, len(g.Variants))*34))*scale
	titleRight := r.Right - 14*scale
	baseTitleWidth := max(1, baseWidth-28-min(5, len(g.Variants))*34)
	// Identical layout at both resolutions keeps line breaks fixed while the
	// complete cached card is transformed as a single image.
	title := wrapCardTitle(hdc, gameDisplayName(base), baseTitleWidth)
	lines := min(3, strings.Count(title, "\n")+1)
	titleTop, titleBottom := r.Top+10*scale, r.Top+70*scale
	flags := uintptr(dtLeft | dtWordBreak | dtEndEllipsis)
	if lines == 1 {
		titleTop, titleBottom = r.Top+12*scale, r.Top+44*scale
		flags = dtLeft | dtVCenter | dtSingleLine | dtEndEllipsis
	} else if lines >= 3 {
		titleTop = r.Top + 4*scale
	}
	text(hdc, title, rect{titleLeft, titleTop, titleRight, titleBottom}, cardFont, cText, flags)
	if !hasTelegram {
		status, color := "Comprobando…", cMuted
		if g.Installing {
			status = "Instalación en curso o incompleta"
		} else if g.Installed != nil {
			status = "Disponible"
			if *g.Installed {
				status, color = "Instalado", cAccent2
			}
		}
		if base.Source == "minecraft" && base.SourceID == "java" && javaProfile.Name != "" {
			status = javaProfile.Name
		}
		labels := make([]string, 0, len(g.Variants))
		for _, variant := range g.Variants {
			labels = append(labels, providerLabel(variant.Source))
		}
		text(hdc, strings.Join(labels, "  ·  ")+"  ·  "+status, rect{r.Left + 14*scale, r.Top + 72*scale, r.Right - 14*scale, r.Top + 98*scale}, smallFont, color, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		return
	}
	meta := fileCountLabel(telegramGame.FileCount)
	if telegramGame.TotalSize > 0 {
		meta += "  ·  " + humanSize(telegramGame.TotalSize)
	}
	metaBottom := r.Bottom - (10+int32(max(1, g.ActionRows)*38)+4)*scale
	metaTop := metaBottom - 22*scale
	if metaTop >= r.Top+66*scale {
		text(hdc, meta, rect{r.Left + 16*scale, metaTop, r.Right - 16*scale, metaBottom}, smallFont, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	}
}

type cardTextExtent struct{ Width, Height int32 }

func cardTextWidth(hdc uintptr, label string) int32 {
	u, _ := syscall.UTF16FromString(label)
	if len(u) <= 1 {
		return 0
	}
	var extent cardTextExtent
	result, _, _ := pGetTextExtentPoint32W.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&extent)))
	if result == 0 {
		return 0
	}
	return extent.Width
}

func wrapCardTitle(hdc uintptr, title string, width int) string {
	words := strings.Fields(translateUI(title))
	if len(words) < 2 {
		return title
	}
	old, _, _ := pSelectObject.Call(hdc, fontCard)
	defer pSelectObject.Call(hdc, old)
	lines := make([]string, 0, 3)
	line := words[0]
	for _, word := range words[1:] {
		candidate := line + " " + word
		if cardTextWidth(hdc, candidate) > int32(width) {
			lines = append(lines, line)
			line = word
		} else {
			line = candidate
		}
	}
	return strings.Join(append(lines, line), "\n")
}

func clampScrollLocked() {
	if ns.ScrollY < 0 {
		ns.ScrollY = 0
	}
	if ns.ScrollY > ns.MaxScroll {
		ns.ScrollY = ns.MaxScroll
	}
}

// Exponential interpolation uses elapsed time, so accumulated wheel events
// continue toward the same target independently of the number of frames.
func easeWheelScroll(position, velocity, target, elapsed float64) (float64, float64) {
	const tau = 0.1
	decay := math.Exp(-math.Max(0, elapsed) / tau)
	next := target + (position-target)*decay
	return next, (target - next) / tau
}

func setScrollRange(hwnd uintptr, maxScroll, page, pos int) {
	vaultScrollPage = page
}

func setScrollPosition(hwnd uintptr, pos int) {
	if hwnd == 0 {
		return
	}
	var si scrollInfo
	si.CbSize = uint32(unsafe.Sizeof(si))
	si.FMask = sifPos
	si.NPos = int32(pos)
	pSetScrollInfo.Call(hwnd, 1, uintptr(unsafe.Pointer(&si)), 1)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func filteredItems(items []fileItem, filter string) []fileItem {
	ns.RLock()
	q := ns.Query
	ns.RUnlock()
	out := make([]fileItem, 0, len(items))
	for _, it := range items {
		if filter != "all" && it.Category != filter {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(it.Name+" "+it.Caption+" "+it.Extension+" "+it.Game), q) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func drawFileCard(hdc uintptr, r rect, it fileItem, selected bool) {
	roundFill(hdc, r, cPanel, 14)
	if selected {
		strokeRound(hdc, r, cAccent, 2, 14)
	} else {
		strokeRound(hdc, r, cLine, 1, 14)
	}
	badge := rect{r.Left + 16, r.Top + 16, r.Left + 66, r.Top + 66}
	roundFill(hdc, badge, categoryColor(it.Category), 12)
	label := categoryLabel(it)
	text(hdc, label, badge, fontSmall, cText, dtCenter|dtVCenter|dtSingleLine)
	text(hdc, it.Name, rect{r.Left + 80, r.Top + 15, r.Right - 14, r.Top + 61}, fontCard, cText, dtLeft|dtWordBreak|dtEndEllipsis)
	meta := humanSize(it.Size)
	if d := shortDate(it.Date); d != "" {
		meta += "  ·  " + d
	}
	text(hdc, meta, rect{r.Left + 16, r.Top + 83, r.Right - 16, r.Top + 107}, fontSmall, cMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	groupLine := it.Game
	if groupLine == "" {
		groupLine = "Sin agrupar"
	}
	if it.Part != nil {
		groupLine += fmt.Sprintf(" · Parte %d", *it.Part)
	}
	groupColor := cMuted
	if selected {
		groupColor = cAccent2
	}
	text(hdc, groupLine, rect{r.Left + 16, r.Top + 111, r.Right - 124, r.Bottom - 12}, fontSmall, groupColor, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	button := rect{r.Right - 118, r.Bottom - 42, r.Right - 12, r.Bottom - 10}
	drawButton(hdc, button, "Descargar", true)
}

func drawTelegramSource(hdc uintptr, w, h int) {
	center := int32(w / 2)
	panel := rect{center - 274, 145, center + 274, 500}
	roundFill(hdc, panel, cPanel, 18)
	strokeRound(hdc, panel, cLine, 1, 18)
	text(hdc, "Origen de Telegram", rect{panel.Left + 30, 169, panel.Right - 30, 211}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
	text(hdc, "Chat, @usuario o enlace público", rect{center - 220, 220, center + 220, 246}, fontBody, cText, dtLeft|dtVCenter|dtSingleLine)
	text(hdc, "Tema del grupo", rect{center - 220, 293, center + 220, 319}, fontBody, cText, dtLeft|dtVCenter|dtSingleLine)
	text(hdc, "No hace falta Telegram Desktop: inicia sesión en Connectel con el QR del móvil. Los canales públicos se pueden leer sin unirse.", rect{center - 220, 365, center + 220, 410}, fontSmall, cMuted, dtLeft|dtVCenter|dtWordBreak)
	cancel := rect{center - 220, 420, center - 32, 463}
	save := rect{center - 20, 420, center + 220, 463}
	drawButton(hdc, cancel, "Volver", false)
	drawButton(hdc, save, "Guardar origen", true)
	actionHits = append(actionHits, hitRect{R: cancel, Key: "close_telegram"}, hitRect{R: save, Key: "save_source"})
}

func drawNativePairing(hdc uintptr, w, h int, st appStatus) {
	center := int32(w / 2)
	panel := rect{center - 270, 145, center + 270, int32(min(h-60, 690))}
	roundFill(hdc, panel, cPanel, 18)
	strokeRound(hdc, panel, cLine, 1, 18)
	back := rect{24, 24, 146, 62}
	drawButton(hdc, back, "← Biblioteca", false)
	actionHits = append(actionHits, hitRect{R: back, Key: "close_telegram"})
	text(hdc, "Motor nativo de Telegram", rect{panel.Left + 28, 170, panel.Right - 28, 211}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)

	message := "Preparando la vinculación con Telegram…"
	switch st.NativePairing {
	case "qr":
		message = nonEmpty(st.NativeError, "Confirma con tu cuenta de Connectel o escanea el QR con Telegram en el móvil.")
		if len(st.NativeQR) != 0 {
			drawQR(hdc, st.NativeQR, int(center), 273, 220)
		}
		confirm := rect{center - 160, 509, center + 160, 550}
		drawButton(hdc, confirm, "Autorizar con mi cuenta de Connectel", true)
		actionHits = append(actionHits, hitRect{R: confirm, Key: "telegram_native_confirm"})
	case "password":
		message = nonEmpty(st.NativeError, "Introduce tu contraseña de verificación en dos pasos.")
		button := rect{center - 220, 381, center + 220, 427}
		drawButton(hdc, button, "Continuar", true)
		actionHits = append(actionHits, hitRect{R: button, Key: "telegram_native_password"})
	case "ready":
		message = "Motor vinculado. Connectel lo usará para los archivos grandes de Telegram."
	case "error":
		message = st.NativeError
		retry := rect{center - 220, 381, center + 220, 427}
		drawButton(hdc, retry, "Volver a intentar", true)
		actionHits = append(actionHits, hitRect{R: retry, Key: "telegram_native_auth"})
	}
	text(hdc, message, rect{panel.Left + 36, 217, panel.Right - 36, 273}, fontBody, cMuted, dtCenter|dtWordBreak)
}

func drawAuth(hdc uintptr, w, h int, st appStatus) {
	back := rect{24, 24, 146, 62}
	drawButton(hdc, back, "← Biblioteca", false)
	actionHits = append(actionHits, hitRect{R: back, Key: "close_telegram"})
	text(hdc, "TELEGRAM VAULT", rect{0, 45, int32(w), 82}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
	text(hdc, "Conexión con Telegram", rect{0, 80, int32(w), 106}, fontBody, cMuted, dtCenter|dtVCenter|dtSingleLine)
	cx := w / 2
	panel := rect{int32(cx - 270), 145, int32(cx + 270), int32(min(h-60, 690))}
	roundFill(hdc, panel, cPanel, 18)
	strokeRound(hdc, panel, cLine, 1, 18)
	switch st.State {
	case "needs_credentials":
		text(hdc, "Conecta tu cuenta", rect{panel.Left + 32, panel.Top + 32, panel.Right - 32, panel.Top + 68}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
		text(hdc, "Introduce tus credenciales de API de my.telegram.org. Se guardan únicamente en tu perfil local de Windows.", rect{panel.Left + 42, panel.Top + 75, panel.Right - 42, panel.Top + 112}, fontBody, cMuted, dtCenter|dtWordBreak)
		text(hdc, "API ID (solo números)", rect{panel.Left + 50, 260, panel.Right - 50, 282}, fontBody, cText, dtLeft|dtVCenter|dtSingleLine)
		text(hdc, "API Hash (letras y números)", rect{panel.Left + 50, 320, panel.Right - 50, 342}, fontBody, cText, dtLeft|dtVCenter|dtSingleLine)
		r := rect{panel.Left + 50, 410, panel.Right - 50, 456}
		drawButton(hdc, r, "Guardar y continuar", true)
		actionHits = append(actionHits, hitRect{R: r, Key: "save_credentials"})
	case "needs_login":
		if st.PhoneLoginState == "password" {
			text(hdc, "Verificación en dos pasos", rect{panel.Left + 32, panel.Top + 28, panel.Right - 32, panel.Top + 68}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
			text(hdc, "Telegram necesita la contraseña de verificación de tu cuenta para completar el acceso por teléfono.", rect{panel.Left + 45, panel.Top + 78, panel.Right - 45, panel.Top + 138}, fontBody, cMuted, dtCenter|dtWordBreak)
			r := rect{panel.Left + 50, 381, panel.Right - 50, 427}
			drawButton(hdc, r, "Continuar", true)
			actionHits = append(actionHits, hitRect{R: r, Key: "password"})
		} else if st.QRState == "needs_password" {
			text(hdc, "Verificación en dos pasos", rect{panel.Left + 32, panel.Top + 28, panel.Right - 32, panel.Top + 68}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
			text(hdc, "El QR ya fue aceptado. Introduce tu contraseña de Telegram para finalizar el acceso.", rect{panel.Left + 45, panel.Top + 78, panel.Right - 45, panel.Top + 138}, fontBody, cMuted, dtCenter|dtWordBreak)
			r := rect{panel.Left + 50, 381, panel.Right - 50, 427}
			drawButton(hdc, r, "Continuar", true)
			actionHits = append(actionHits, hitRect{R: r, Key: "password"})
		} else if telegramLoginMode == "phone" {
			text(hdc, "Inicia sesión con tu número", rect{panel.Left + 32, panel.Top + 24, panel.Right - 32, panel.Top + 62}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
			phoneState := st.PhoneLoginState
			if phoneState == "code" {
				text(hdc, "Telegram ha enviado un código. Escríbelo aquí; puede llegar por SMS, llamada, correo u otro método que Telegram permita para tu cuenta.", rect{panel.Left + 38, panel.Top + 80, panel.Right - 38, panel.Top + 153}, fontBody, cMuted, dtCenter|dtWordBreak)
				r := rect{panel.Left + 50, 410, panel.Right - 50, 456}
				drawButton(hdc, r, "Verificar código", true)
				actionHits = append(actionHits, hitRect{R: r, Key: "submit_phone_code"})
			} else {
				text(hdc, "No hace falta instalar Telegram en el móvil. Telegram decide dónde entrega el código; recibirlo por SMS no siempre está disponible en aplicaciones de terceros.", rect{panel.Left + 38, panel.Top + 76, panel.Right - 38, panel.Top + 145}, fontBody, cMuted, dtCenter|dtWordBreak)
				r := rect{panel.Left + 50, 410, panel.Right - 50, 456}
				drawButton(hdc, r, "Enviar código", true)
				actionHits = append(actionHits, hitRect{R: r, Key: "send_phone_code"})
			}
			back := rect{panel.Left + 50, 470, panel.Right - 50, 510}
			drawButton(hdc, back, "Volver al acceso con QR", false)
			actionHits = append(actionHits, hitRect{R: back, Key: "login_qr"})
		} else {
			text(hdc, "Inicia sesión con QR", rect{panel.Left + 32, panel.Top + 24, panel.Right - 32, panel.Top + 62}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
			text(hdc, "Telegram → Ajustes → Dispositivos → Vincular dispositivo", rect{panel.Left + 30, panel.Top + 62, panel.Right - 30, panel.Top + 94}, fontSmall, cMuted, dtCenter|dtVCenter|dtSingleLine)
			ns.RLock()
			matrix := append([]string(nil), ns.QRMatrix...)
			ns.RUnlock()
			if len(matrix) > 0 {
				drawQR(hdc, matrix, cx, panel.Top+102, 264)
				text(hdc, "Si el código caduca, se renovará automáticamente.", rect{panel.Left + 40, panel.Top + 384, panel.Right - 40, panel.Top + 414}, fontSmall, cMuted, dtCenter|dtWordBreak)
			} else {
				text(hdc, "Generando un QR seguro…", rect{panel.Left + 55, panel.Top + 195, panel.Right - 55, panel.Top + 235}, fontBody, cText, dtCenter|dtVCenter|dtSingleLine)
				text(hdc, "No depende de SMS ni del chat de servicio de Telegram.", rect{panel.Left + 55, panel.Top + 250, panel.Right - 55, panel.Top + 310}, fontBody, cMuted, dtCenter|dtWordBreak)
			}
			phone := rect{panel.Left + 50, panel.Top + 430, panel.Right - 50, panel.Top + 474}
			drawButton(hdc, phone, "Iniciar sesión con número de teléfono", false)
			actionHits = append(actionHits, hitRect{R: phone, Key: "login_phone"})
		}
	case "connecting":
		text(hdc, "Conectando con Telegram…", rect{panel.Left + 30, panel.Top + 120, panel.Right - 30, panel.Top + 165}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
		text(hdc, "La ventana seguirá respondiendo aunque Telegram tarde. Si falla, aparecerá un botón para reintentar.", rect{panel.Left + 45, panel.Top + 178, panel.Right - 45, panel.Top + 250}, fontBody, cMuted, dtCenter|dtWordBreak)
	case "loading_chat", "locating_chat":
		text(hdc, "Buscando tu chat de videojuegos…", rect{panel.Left + 30, panel.Top + 120, panel.Right - 30, panel.Top + 165}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
		text(hdc, "Solo se consulta la lista de chats necesaria para localizarlo; todavía no se está leyendo ningún otro historial.", rect{panel.Left + 40, panel.Top + 178, panel.Right - 40, panel.Top + 250}, fontBody, cMuted, dtCenter|dtWordBreak)
	case "no_chat":
		text(hdc, "No encontré el chat de videojuegos", rect{panel.Left + 30, panel.Top + 100, panel.Right - 30, panel.Top + 145}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
		text(hdc, nonEmpty(st.Error, "No se encontró un chat compatible."), rect{panel.Left + 45, panel.Top + 160, panel.Right - 45, panel.Top + 260}, fontBody, cMuted, dtCenter|dtWordBreak)
		r := rect{panel.Left + 90, panel.Top + 310, panel.Right - 90, panel.Top + 356}
		drawButton(hdc, r, "Buscar otra vez", true)
		actionHits = append(actionHits, hitRect{R: r, Key: "reselect"})
	case "error":
		text(hdc, "Telegram no respondió correctamente", rect{panel.Left + 30, panel.Top + 90, panel.Right - 30, panel.Top + 135}, fontTitle, cDanger, dtCenter|dtVCenter|dtSingleLine)
		text(hdc, nonEmpty(st.Error, "Error desconocido"), rect{panel.Left + 45, panel.Top + 150, panel.Right - 45, panel.Top + 280}, fontBody, cMuted, dtCenter|dtWordBreak)
		r := rect{panel.Left + 90, panel.Top + 320, panel.Right - 90, panel.Top + 366}
		drawButton(hdc, r, "Reintentar", true)
		actionHits = append(actionHits, hitRect{R: r, Key: "retry"})
	default:
		text(hdc, "Preparando Telegram…", rect{panel.Left + 30, panel.Top + 130, panel.Right - 30, panel.Top + 175}, fontTitle, cText, dtCenter|dtVCenter|dtSingleLine)
	}
}

func drawQR(hdc uintptr, m []string, cx int, top int32, maxSize int) {
	if len(m) == 0 {
		return
	}
	n := len(m)
	module := max(3, maxSize/n)
	size := module * n
	left := cx - size/2
	outer := rect{int32(left - 14), top - 14, int32(left + size + 14), top + int32(size) + 14}
	roundFill(hdc, outer, rgb(255, 255, 255), 16)
	for y, row := range m {
		for x, ch := range row {
			if ch == '1' {
				fill(hdc, rect{int32(left + x*module), top + int32(y*module), int32(left + (x+1)*module), top + int32((y+1)*module)}, rgb(0, 0, 0))
			}
		}
	}
}

func drawToast(hdc uintptr, w, h int, msg string, color uintptr) {
	r := rect{int32(w/2 - 220), int32(h - 64), int32(w/2 + 220), int32(h - 18)}
	roundFill(hdc, r, cPanel2, 12)
	strokeRound(hdc, r, color, 1, 12)
	text(hdc, msg, rect{r.Left + 16, r.Top + 8, r.Right - 16, r.Bottom - 8}, fontSmall, cText, dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
}

func drawButton(hdc uintptr, r rect, label string, accent bool) {
	if accent {
		drawGameActionButton(hdc, r, label)
		return
	}
	hover := glassHoverLevel(r)
	r = scaleCardButton(r)
	style := 1
	fg := cText
	if accent {
		style = 3
		fg = rgb(19, 21, 28)
	}
	drawGlassPanel(hdc, r, 18, style)
	if activeCardBounds != (rect{}) && hover > 0 {
		strokeRound(hdc, r, glassMix(cLine, cAccent2, cachedHoverLevel(hover)*0.65), 1, 18)
	}
	text(hdc, label, r, fontBody, fg, dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
}

// Primary game actions match the Connectel wordmark in each theme.
func drawGameActionButton(hdc uintptr, r rect, label string) {
	level := glassHoverLevel(r)
	r = scaleCardButton(r)
	if level > 0 && activeCardBounds == (rect{}) {
		_, animations := wheelPreferences(0)
		if animations {
			dx, dy := int32(3*level), int32(2*level)
			r.Left -= dx
			r.Right += dx
			r.Top -= dy
			r.Bottom += dy
		}
	}
	base, foreground := cAction, rgb(255, 255, 255)
	base = glassMix(base, rgb(20, 28, 190), cachedHoverLevel(level)*0.28)
	roundFill(hdc, r, base, 18)
	if activeCardBounds != (rect{}) && level > 0 {
		strokeRound(hdc, r, glassMix(base, cText, cachedHoverLevel(level)*0.75), 1, 18)
	}
	text(hdc, label, r, fontBody, foreground, dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
}

func fill(hdc uintptr, r rect, color uintptr) {
	b, _, _ := pCreateSolidBrush.Call(color)
	pFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), b)
	pDeleteObject.Call(b)
}
func roundFill(hdc uintptr, r rect, color uintptr, radius int32) {
	drawSmoothRoundedFill(hdc, r, color, radius)
}
func strokeRound(hdc uintptr, r rect, color uintptr, width int, radius int32) {
	drawSmoothRoundedStroke(hdc, r, color, width, radius)
}
func text(hdc uintptr, s string, r rect, font, color, flags uintptr) {
	s = translateUI(s)
	if s == "" {
		return
	}
	u, _ := syscall.UTF16FromString(s)
	if len(u) <= 1 {
		return
	}
	old, _, _ := pSelectObject.Call(hdc, font)
	pSetTextColor.Call(hdc, color)
	pSetBkMode.Call(hdc, transparent)
	pDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), flags)
	pSelectObject.Call(hdc, old)
}

func categoryColor(cat string) uintptr {
	switch cat {
	case "video":
		return rgb(121, 83, 255)
	case "image":
		return rgb(62, 154, 255)
	case "audio":
		return rgb(229, 88, 164)
	case "archive":
		return rgb(242, 162, 54)
	case "app":
		return rgb(41, 194, 142)
	case "document":
		return rgb(91, 116, 158)
	default:
		return rgb(96, 104, 123)
	}
}
func categoryLabel(it fileItem) string {
	if it.Extension != "" && len(it.Extension) <= 5 {
		return it.Extension
	}
	switch it.Category {
	case "video":
		return "VID"
	case "image":
		return "IMG"
	case "audio":
		return "AUD"
	case "archive":
		return "ZIP"
	case "app":
		return "APP"
	case "document":
		return "DOC"
	default:
		return "FILE"
	}
}
func humanSize(n int64) string {
	if n <= 0 {
		return "Tamaño desconocido"
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for q := n / unit; q >= unit; q /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
func shortDate(s string) string {
	if len(s) < 10 {
		return ""
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05Z07:00", s)
		if err != nil {
			return s[:10]
		}
	}
	return t.Local().Format("02/01/2006")
}
func inRect(x, y int, r rect) bool {
	return x >= int(r.Left) && x < int(r.Right) && y >= int(r.Top) && y < int(r.Bottom)
}
func nonEmpty(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

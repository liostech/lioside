package ide

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	rdebug "runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
	"github.com/egoist/mygo/ui/editor"

	"github.com/liostech/lioside/internal/acp"
	"github.com/liostech/lioside/internal/config"
	"github.com/liostech/lioside/internal/debug"
	"github.com/liostech/lioside/internal/lang"
	"github.com/liostech/lioside/internal/lsp"
	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/procutil"
	"github.com/liostech/lioside/internal/serial"
	"github.com/liostech/lioside/internal/sim"
	"github.com/liostech/lioside/pkg/ext"
)

const (
	SidebarExplorer   = 0
	SidebarPlatformIO = 1
	SidebarProblems   = 2
	SidebarExtensions = 3
)

const (
	PIOTabBoards    = 0
	PIOTabPlatforms = 1
	PIOTabLibraries = 2
	PIOTabDevices   = 3
)

const (
	BottomOutput    = 0
	BottomSerial    = 1
	BottomDebug     = 2
	BottomTests     = 3
	BottomProblems  = 4
	BottomSimulator = 5
)

// TaskActivity tracks any long-running background task (build, upload, install, compiledb)
// so the titlebar, output dock, sidebar, and status bar show live progress feedback.
type TaskActivity struct {
	Active     bool
	Kind       string  // "build", "upload", "clean", "compiledb", "install-platform", "uninstall-platform", "install-library", "create-project"
	Target     string  // e.g. board env, platform name, or library spec
	Title      string  // e.g. "Installing espressif32"
	Detail     string  // live stage text e.g. "Downloading package (60%)"
	Progress   float64 // -1 for indeterminate, 0..1 for determinate percentage
	StartedAt  time.Time
	ElapsedSec int
}

// FormattedElapsed returns elapsed time as "12s" or "1m 05s".
func (t TaskActivity) FormattedElapsed() string {
	sec := t.ElapsedSec
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
}

// SetupStepStatus tracks a single step of project provisioning.
type SetupStepStatus int

const (
	StepPending SetupStepStatus = iota
	StepRunning
	StepDone
	StepFailed
)

// SetupStep describes one stage of new-project provisioning.
type SetupStep struct {
	Title  string
	Detail string
	Status SetupStepStatus
}

// ProjectSetupState drives the live Project Provisioning progress modal and mirrors into Activity.
type ProjectSetupState struct {
	ModalOpen     bool
	Running       bool
	Done          bool
	Failed        bool
	ErrMsg        string
	ProjectDir    string
	ProjectName   string
	Board         string
	Platform      string
	Framework     string
	Env           string
	Steps         [4]SetupStep
	CurrentPkg    string
	CurrentAction string
	Progress      float64 // -1 indeterminate, 0..1 exact percent
	InstalledPkgs []string
	RecentLogs    []string
	recentPartial bool
}

// PIOInstallState tracks the 1-click PlatformIO Core installation wizard.
type PIOInstallState struct {
	ModalOpen        bool
	Running          bool
	Done             bool
	Failed           bool
	ErrMsg           string
	CustomPathMode   bool
	CustomPath       string
	PreflightLoading bool
	Preflight        pio.PreflightInfo
	Steps            [3]SetupStep
	Progress         float64
	Logs             []string
	cancel           context.CancelFunc
}

// ClangdInstallState tracks optional clangd C/C++ language server installation & status.
type ClangdInstallState struct {
	Status     lsp.ClangdInfo
	Installing bool
	Stage      string
	DoneBytes  int64
	TotalBytes int64
	Error      string
	CustomPath string
	cancel     context.CancelFunc
}

// OpenTab holds a live file buffer, editor state, diff state, and debug breakpoints.
type OpenTab struct {
	Path          string
	RelPath       string
	Name          string
	Original      *editor.Buffer
	Editor        *editor.State
	Diff          *editor.DiffState
	LastSyncedVer uint64
	Breakpoints   map[int]bool // 0-based lines
}

// App is the central controller and state for lioside.
type App struct {
	Win          *mygo.Window
	themeApplied bool
	bootOnce     sync.Once

	// Core services
	PIO      *pio.Client
	Serial   *serial.Monitor
	Debug    *debug.Session
	LSP      *lsp.Client
	Registry *ext.Registry

	PIOVersion   string
	PIOAvailable bool
	LSPStatus    string

	// Project & workspace
	ProjectDir   string
	ProjectName  string
	Config       *pio.ProjectConfig
	EnvNames     []string
	ActiveEnv    string
	Files        []*pio.FileNode
	ExpandedDirs map[string]bool
	SelectedFile string

	// Editor & tabs
	Tabs        []*OpenTab
	ActiveTab   string
	ShowDiff    bool
	ShowMinimap bool
	SoftWrap    bool
	DiffLayout  int // 0 split, 1 unified

	// Hardware port & baud speed
	Ports            []serial.PortInfo
	PortOptions      []string
	SelectedPort     string
	BaudOptions      []string
	SelectedBaud     string
	SerialConnected  bool
	SerialSimMode    bool
	SerialStatus     string
	SerialLines      []serial.Line
	SerialInput      string
	SerialLineEnding string
	SerialShowTime   bool
	SerialShowHex    bool
	SerialPaused     bool
	SerialScroll     ui.ScrollState

	// Linux 1-Click USB Port Permission Auto-Fix dialog state
	USBPermOpen   bool
	USBPermPort   string
	USBPermAction string // "upload", "serial", or ""
	USBPermReason string
	USBPermFixing bool
	USBPermError  string

	// Native MyGo Auto-Updater state (github.com/egoist/mygo/plugins/updater/native)
	UpdaterActive          bool
	UpdateAvailableVersion string
	UpdateAutoCheck        bool
	UpdateAutoDownload     bool

	// PlatformIO Manager
	SidebarMode      int
	PIOTab           int
	BoardQuery       string
	Boards           []pio.BoardInfo
	Platforms        []pio.PlatformInfo
	LibQuery         string
	lastLibQuery     string
	libSearchGen     uint64
	focusLibSearch   bool
	focusBoardSearch bool
	Libraries        []pio.LibraryInfo
	Devices          []pio.DeviceInfo
	CatalogLoading   bool
	CatalogStatus    string

	// Build / Output / Live Task Activity
	BuildRunning     bool
	BuildCancel      context.CancelFunc
	BuildStatus      string
	Activity         TaskActivity
	activityStopTick chan struct{}
	OutputLines      []string
	outputHasPartial bool
	OutputScroll     ui.ScrollState

	// Debug
	DebugRunning bool
	DebugStatus  string
	DebugLines   []string
	DebugInput   string
	DebugScroll  ui.ScrollState

	// PlatformIO Unit Tests
	TestSuites  []string
	TestSummary pio.TestSummary
	TestLogs    []string
	TestShowLog bool
	TestScroll  ui.ScrollState

	// Diagnostics: source -> cleanFilePath -> diagnostics
	diagMu        sync.RWMutex
	DiagsBySource map[string]map[string][]ext.Diagnostic

	// Layout
	ShowSidebar     bool
	SidebarWidth    float32
	ShowBottom      bool
	BottomHeight    float32
	BottomTab       int
	ShowAgentPanel  bool
	AgentPanelWidth float32

	// AI Assistant (ACP v1 + LiteLLM Gateway)
	Agent *AgentState

	// Lioslab 2D WASM Simulator
	Sim *SimState

	// Persisted user preferences & recent projects
	Prefs               config.AppState
	SettingsOpen        bool
	SettingsTab         int    // 0 = General, 1 = Keybindings, 2 = Tools & LSP
	RecordingShortcutID string // non-empty while capturing a new key combo
	ShortcutFilter      string

	// Overlays / Modals & Lioslab Cloud (Account, AI Credits, Share, Store)
	Cloud            *LioslabCloudState
	Palette          command.State
	PIOInstall       PIOInstallState
	ClangdInstall    ClangdInstallState
	NewProjOpen      bool
	NewProjName      string
	NewProjParent    string
	NewProjBoard     string
	NewProjFramework string
	NewProjTemplate  string
	NewProjBaud      string
	Setup            ProjectSetupState

	NewFileOpen      bool
	NewFileName      string
	NewFolderOpen    bool
	NewFolderName    string
	RenameOpen       bool
	RenameTargetPath string
	RenameIsDir      bool
	RenameNewName    string
	DeleteOpen       bool
	DeleteTargetPath string
	DeleteIsDir      bool

	// Toast queue for background goroutines
	toastMu      sync.Mutex
	pendingToast []ui.Toast

	// Real-time workspace file monitor (File Manager, open tabs, platformio.ini, lioslab.json)
	watcher *workspaceWatcher
}

// NewApp initializes lioside services, restores persisted preferences/state, and starts extension host.
func NewApp() *App {
	home, _ := os.UserHomeDir()
	pioClient := pio.NewClient()
	prefs := config.Load("")
	if prefs.PIOPath != "" {
		if st, err := os.Stat(prefs.PIOPath); err == nil && !st.IsDir() {
			pioClient.SetBinary(prefs.PIOPath)
		}
	}

	baudOpts := make([]string, len(serial.CommonBaudRates))
	for i, b := range serial.CommonBaudRates {
		baudOpts[i] = strconv.Itoa(b)
	}

	a := &App{
		PIO:              pioClient,
		PIOAvailable:     pioClient.Available(),
		LSPStatus:        "LSP: idle",
		ExpandedDirs:     map[string]bool{"src": true, "include": true, "lib": true},
		SelectedPort:     prefs.LastPort,
		PortOptions:      []string{"auto", SimPortLabel},
		BaudOptions:      baudOpts,
		SelectedBaud:     prefs.LastBaud,
		SerialStatus:     "Disconnected",
		SerialLineEnding: prefs.SerialLineEnding,
		SerialShowTime:   prefs.SerialShowTime,
		SerialShowHex:    prefs.SerialShowHex,
		Boards:           pio.PopularBoards(),
		Platforms:        pio.PopularPlatforms(),
		Libraries:        pio.PopularLibraries(),
		BuildStatus:      "Ready",
		DebugStatus:      "Idle",
		DiagsBySource:    make(map[string]map[string][]ext.Diagnostic),
		ShowSidebar:      prefs.ShowSidebar,
		SidebarWidth:     prefs.SidebarWidth,
		ShowBottom:       prefs.ShowBottom,
		BottomHeight:     prefs.BottomHeight,
		BottomTab:        prefs.BottomTab,
		ShowAgentPanel:   prefs.ShowAgentPanel,
		AgentPanelWidth:  prefs.AgentPanelWidth,
		SoftWrap:         prefs.SoftWrap,
		ShowMinimap:      prefs.RelativeLines,
		Prefs:            prefs,
		NewProjName:      "my-embedded-app",
		NewProjParent:    filepath.Join(home, "Documents", "lioside"),
		NewProjBoard:     "esp32dev",
		NewProjFramework: "arduino",
		NewProjTemplate:  "blink",
		NewProjBaud:      "115200",
		Palette: command.State{
			Label:       "lioside Command Palette",
			Placeholder: "Type a command, board action, or recent project…",
			Width:       580,
			Height:      340,
		},
	}

	a.Cloud = newLioslabCloudState(prefs.LioslabLabOrigin, prefs.LioslabStoreOrigin, prefs.LioslabToken)
	a.Agent = newAgentState(acp.PresetConfig{
		CustomCommand:        prefs.CustomACPCommand,
		CustomArgs:           prefs.CustomACPArgs,
		GatewayBaseURL:       prefs.GatewayBaseURL,
		GatewayAPIKey:        prefs.GatewayAPIKey,
		GatewayModel:         prefs.GatewayModel,
		GatewayThinkingLevel: prefs.GatewayThinkingLevel,
		GatewayTopUpURL:      prefs.GatewayTopUpURL,
		LioslabBaseURL:       a.Cloud.Client.AIBaseURL(),
		LioslabToken:         prefs.LioslabToken,
		LioslabModel:         prefs.LioslabAIModel,
		LioslabTopUpURL:      a.Cloud.Client.TopUpURL(),
	}, prefs.ActiveAgentID)
	a.Sim = newSimState()
	a.Sim.Layout = prefs.SimLayout
	a.Sim.SplitWidth = prefs.SimSplitWidth
	a.Sim.Zoom = prefs.SimZoom
	if prefs.SimSpeed != "" {
		a.Sim.SpeedLabel = prefs.SimSpeed
	}

	a.Serial = serial.NewMonitor(pioClient)
	a.Debug = debug.NewSession(pioClient)
	a.LSP = lsp.NewClient(
		func(filePath string, diags []ext.Diagnostic) {
			a.PublishDiagnostics("clangd", filePath, diags)
		},
		func(status string) {
			a.updateUI(func() {
				a.LSPStatus = status
			})
		},
	)
	a.LSP.SetCustomPath(prefs.ClangdPath)
	a.ClangdInstall.CustomPath = prefs.ClangdPath
	a.Registry = ext.NewRegistry(hostBridge{app: a})
	a.Registry.OnChange(func() {
		a.invalidateUI()
	})
	return a
}

// StartBootstrap begins asynchronous PIO/port/clangd/agent discovery safely after the native window is created.
func (a *App) StartBootstrap() {
	a.bootOnce.Do(func() {
		go a.bootstrapAsync()
	})
}

func (a *App) bootstrapAsync() {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	if a.PIO.Available() {
		if ver, err := a.PIO.Version(ctx); err == nil {
			a.updateUI(func() {
				a.PIOAvailable = true
				a.PIOVersion = ver
			})
		}
		if plats, err := a.PIO.ListPlatforms(ctx); err == nil && len(plats) > 0 {
			a.updateUI(func() {
				a.Platforms = plats
			})
		}
	} else {
		// Automatically surface the 1-click PlatformIO Core installer on fresh devices!
		pre := pio.CheckInstallPreflight()
		a.updateUI(func() {
			a.PIOAvailable = false
			a.PIOInstall.Preflight = pre
			a.PIOInstall.ModalOpen = true
		})
	}
	a.RefreshPorts()
	a.RefreshLioslabAccountAsync()
	clangdInfo := lsp.CheckClangdStatus(a.Prefs.ClangdPath)
	a.updateUI(func() {
		a.ClangdInstall.Status = clangdInfo
	})
	if a.ShowAgentPanel && a.Agent != nil {
		a.updateUI(func() {
			a.ConnectAgentAsync()
		})
	}
}

// Shutdown cleanly persists state and stops serial monitor, debugger, clangd LSP, and extensions.
func (a *App) Shutdown() {
	a.SaveAppState()
	a.stopWorkspaceWatcher()
	if a.BuildCancel != nil {
		a.BuildCancel()
	}
	if a.PIOInstall.cancel != nil {
		a.PIOInstall.cancel()
	}
	if a.ClangdInstall.cancel != nil {
		a.ClangdInstall.cancel()
	}
	a.CancelLioslabLogin()
	if a.Agent != nil {
		a.DisconnectAgent()
	}
	if a.Sim != nil {
		a.CloseSim3D()
		a.StopSimulation()
		if a.Sim.Bench != nil && a.Sim.Bench.Net != nil {
			a.Sim.Bench.Net.Close()
		}
	}
	if a.Serial != nil {
		a.Serial.Disconnect()
	}
	if a.Debug != nil {
		a.Debug.Stop()
	}
	if a.LSP != nil {
		a.LSP.Stop()
	}
	if a.Registry != nil {
		a.Registry.Shutdown()
	}
}

// SaveAppState snapshots current preferences, layout, tabs, and recent projects to disk.
func (a *App) SaveAppState() {
	a.Prefs.ShowSidebar = a.ShowSidebar
	a.Prefs.SidebarWidth = a.SidebarWidth
	a.Prefs.ShowBottom = a.ShowBottom
	a.Prefs.BottomHeight = a.BottomHeight
	a.Prefs.BottomTab = a.BottomTab
	a.Prefs.ShowAgentPanel = a.ShowAgentPanel
	a.Prefs.AgentPanelWidth = a.AgentPanelWidth
	if a.Sim != nil {
		a.Prefs.SimLayout = a.Sim.Layout
		a.Prefs.SimSplitWidth = a.Sim.SplitWidth
		a.Prefs.SimZoom = a.Sim.Zoom
		a.Prefs.SimSpeed = a.Sim.SpeedLabel
	}
	if a.Agent != nil && a.Agent.ActiveID != "" {
		a.Prefs.ActiveAgentID = a.Agent.ActiveID
	}
	a.Prefs.SoftWrap = a.SoftWrap
	a.Prefs.RelativeLines = a.ShowMinimap
	a.Prefs.LastEnv = a.ActiveEnv
	a.Prefs.LastPort = a.SelectedPort
	a.Prefs.LastBaud = a.SelectedBaud
	a.Prefs.SerialShowTime = a.SerialShowTime
	a.Prefs.SerialShowHex = a.SerialShowHex
	a.Prefs.SerialLineEnding = a.SerialLineEnding
	if a.ProjectDir != "" {
		a.Prefs.LastProject = a.ProjectDir
		var openPaths []string
		for _, t := range a.Tabs {
			openPaths = append(openPaths, t.Path)
		}
		a.Prefs.LastOpenTabs = openPaths
		a.Prefs.LastActiveTab = a.ActiveTab
	}
	_ = config.Save("", a.Prefs)
}

// ShortcutLabel returns the formatted platform glyph string for actionID (e.g. "⌘B").
func (a *App) ShortcutLabel(actionID string) string {
	return config.DisplayShortcut(a.Prefs.ShortcutSpec(actionID))
}

// TipWithShortcut appends "(⌘B)" to a tooltip description if actionID has a binding.
func (a *App) TipWithShortcut(desc, actionID string) string {
	if lbl := a.ShortcutLabel(actionID); lbl != "" {
		return desc + " (" + lbl + ")"
	}
	return desc
}

// CmdShortcut returns the command.Shortcut struct for Command Palette rendering.
func (a *App) CmdShortcut(actionID string) command.Shortcut {
	mods, key, ok := a.Prefs.Shortcut(actionID)
	if !ok {
		return command.Shortcut{}
	}
	return command.Shortcut{Mods: mods, Key: key}
}

// MonoFont returns the active monospace font family for code, logs, and terminal output.
func (a *App) MonoFont() string {
	if a.Prefs.EditorFont == "" {
		return "JetBrains Mono"
	}
	return a.Prefs.EditorFont
}

// ApplyEditorPrefs updates font family, font size, line height, tab size, and UI font live.
func (a *App) ApplyEditorPrefs() {
	a.Prefs.Clamp()
	a.SoftWrap = a.Prefs.SoftWrap
	a.ShowMinimap = a.Prefs.RelativeLines
	fontFam := a.MonoFont()
	for _, tab := range a.Tabs {
		if tab.Editor != nil {
			tab.Editor.Font = ui.Font{Family: fontFam, Size: a.Prefs.EditorFontSize}
			tab.Editor.LineHeight = a.Prefs.LineHeight
			tab.Editor.TabSize = a.Prefs.TabSize
			tab.Editor.SoftWrap = a.SoftWrap
		}
		if tab.Diff != nil {
			tab.Diff.Wrap = a.SoftWrap
		}
	}
	a.themeApplied = false // reapply UI theme font size on next frame
	a.SaveAppState()
}

// RestoreLastSession reopens the last project and open tabs if AutoOpenLast is enabled.
func (a *App) RestoreLastSession() {
	if !a.Prefs.AutoOpenLast || a.Prefs.LastProject == "" {
		return
	}
	if st, err := os.Stat(a.Prefs.LastProject); err != nil || !st.IsDir() {
		return
	}
	savedTabs := append([]string(nil), a.Prefs.LastOpenTabs...)
	savedActive := a.Prefs.LastActiveTab
	savedEnv := a.Prefs.LastEnv

	a.OpenProject(a.Prefs.LastProject)
	if savedEnv != "" && slices.Contains(a.EnvNames, savedEnv) && a.ActiveEnv != savedEnv {
		a.ActiveEnv = savedEnv
		a.SyncSimDiagramForWorkspace()
	}
	if len(savedTabs) > 0 {
		openedAny := false
		for _, p := range savedTabs {
			if _, err := os.Stat(p); err == nil {
				a.OpenFile(p)
				openedAny = true
			}
		}
		if openedAny && savedActive != "" {
			for _, t := range a.Tabs {
				if t.Path == savedActive {
					a.ActiveTab = savedActive
					a.SelectedFile = savedActive
					break
				}
			}
		}
	}
}

func (a *App) updateUI(fn func()) {
	if a.Win != nil {
		a.Win.Update(fn)
		return
	}
	fn()
}

// updateUISync schedules fn on the UI thread and waits for completion so synchronous callers
// (such as MCP tool handlers) can read results mutated by fn without racing.
func (a *App) updateUISync(ctx context.Context, fn func()) {
	if a.Win == nil {
		fn()
		return
	}
	done := make(chan struct{})
	a.Win.Update(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
	}
}

func (a *App) invalidateUI() {
	if a.Win != nil {
		a.Win.Update(func() {})
	}
}

func (a *App) queueToast(title, desc string, isErr bool) {
	t := ui.Toast{
		Title:       title,
		Description: desc,
	}
	if isErr {
		t.Type = "error"
	}
	a.toastMu.Lock()
	a.pendingToast = append(a.pendingToast, t)
	a.toastMu.Unlock()
	a.invalidateUI()
}

func (a *App) flushToasts(c *ui.Context) {
	a.toastMu.Lock()
	if len(a.pendingToast) == 0 {
		a.toastMu.Unlock()
		return
	}
	list := a.pendingToast
	a.pendingToast = nil
	a.toastMu.Unlock()
	for _, t := range list {
		c.AddToast(t)
	}
}

// hostBridge adapts *App to ext.HostServices cleanly without field/method name collisions.
type hostBridge struct {
	app *App
}

func (h hostBridge) ProjectDir() string { return h.app.ProjectDir }
func (h hostBridge) ActiveEnv() string  { return h.app.ActiveEnv }
func (h hostBridge) ActivePort() string { return h.app.SelectedPort }
func (h hostBridge) ActiveBaud() int    { return h.app.ActiveBaud() }
func (h hostBridge) RunPIO(ctx context.Context, args ...string) (string, error) {
	return h.app.PIO.Run(ctx, h.app.ProjectDir, args...)
}
func (h hostBridge) LogOutput(line string)                   { h.app.appendOutput(line) }
func (h hostBridge) Notify(title, detail string, isErr bool) { h.app.queueToast(title, detail, isErr) }
func (h hostBridge) PublishDiagnostics(source, filePath string, diags []ext.Diagnostic) {
	h.app.PublishDiagnostics(source, filePath, diags)
}

func (a *App) ActiveBaud() int {
	n, err := strconv.Atoi(a.SelectedBaud)
	if err != nil || n <= 0 {
		return 115200
	}
	return n
}

func (a *App) PublishDiagnostics(source, filePath string, diags []ext.Diagnostic) {
	clean := filepath.Clean(filePath)
	a.diagMu.Lock()
	if a.DiagsBySource[source] == nil {
		a.DiagsBySource[source] = make(map[string][]ext.Diagnostic)
	}
	if len(diags) == 0 {
		delete(a.DiagsBySource[source], clean)
	} else {
		a.DiagsBySource[source][clean] = diags
	}
	a.diagMu.Unlock()

	a.updateUI(func() {
		for _, tab := range a.Tabs {
			if filepath.Clean(tab.Path) == clean {
				a.syncDiagnosticsToTab(tab)
			}
		}
	})
	a.Registry.Events().Emit(ext.EventDiagnosticsUpdated, map[string]any{
		"source": source,
		"file":   clean,
		"count":  len(diags),
	})
}

func (a *App) clearSourceDiagnostics(source string) {
	a.diagMu.Lock()
	delete(a.DiagsBySource, source)
	a.diagMu.Unlock()
	a.updateUI(func() {
		for _, tab := range a.Tabs {
			a.syncDiagnosticsToTab(tab)
		}
	})
}

// AllDiagnostics returns a flat sorted snapshot of diagnostics across all sources.
func (a *App) AllDiagnostics() []ext.Diagnostic {
	a.diagMu.RLock()
	var out []ext.Diagnostic
	for _, byFile := range a.DiagsBySource {
		for _, list := range byFile {
			out = append(out, list...)
		}
	}
	a.diagMu.RUnlock()

	slices.SortFunc(out, func(x, y ext.Diagnostic) int {
		if x.Severity != y.Severity {
			return int(x.Severity) - int(y.Severity)
		}
		if x.File != y.File {
			return strings.Compare(x.File, y.File)
		}
		return x.Line - y.Line
	})
	return out
}

// DiagCounts returns total error and warning counts.
func (a *App) DiagCounts() (errs, warns int) {
	a.diagMu.RLock()
	defer a.diagMu.RUnlock()
	for _, byFile := range a.DiagsBySource {
		for _, list := range byFile {
			for _, d := range list {
				switch d.Severity {
				case ext.SeverityError:
					errs++
				case ext.SeverityWarning:
					warns++
				}
			}
		}
	}
	return errs, warns
}

func (a *App) diagnosticsForFile(filePath string) []ext.Diagnostic {
	clean := filepath.Clean(filePath)
	a.diagMu.RLock()
	defer a.diagMu.RUnlock()
	var out []ext.Diagnostic
	for _, byFile := range a.DiagsBySource {
		out = append(out, byFile[clean]...)
	}
	return out
}

func (a *App) syncDiagnosticsToTab(tab *OpenTab) {
	if tab == nil || tab.Editor == nil || tab.Editor.Buffer == nil {
		return
	}
	buf := tab.Editor.Buffer
	lineCount := buf.LineCount()
	raw := a.diagnosticsForFile(tab.Path)
	edDiags := make([]editor.Diagnostic, 0, len(raw))
	for _, d := range raw {
		ln := d.Line
		if ln < 0 {
			ln = 0
		}
		if ln >= lineCount {
			ln = max(0, lineCount-1)
		}
		lineText := buf.Line(ln)
		col := min(max(0, d.Col), len(lineText))
		endLn := d.EndLine
		if endLn < ln {
			endLn = ln
		}
		if endLn >= lineCount {
			endLn = max(0, lineCount-1)
		}
		endLineText := buf.Line(endLn)
		endCol := d.EndCol
		if endCol <= col && endLn == ln {
			endCol = len(lineText)
		}
		if endCol > len(endLineText) {
			endCol = len(endLineText)
		}
		startOff := buf.Offset(editor.Pos{Line: ln, Col: col})
		endOff := buf.Offset(editor.Pos{Line: endLn, Col: endCol})
		if endOff <= startOff && startOff < buf.Len() {
			endOff = min(buf.Len(), startOff+1)
		}

		sev := editor.SeverityInfo
		switch d.Severity {
		case ext.SeverityError:
			sev = editor.SeverityError
		case ext.SeverityWarning:
			sev = editor.SeverityWarning
		case ext.SeverityHint:
			sev = editor.SeverityHint
		}
		edDiags = append(edDiags, editor.Diagnostic{
			Start:    startOff,
			End:      endOff,
			Severity: sev,
			Source:   d.Source,
			Message:  d.Message,
		})
	}
	tab.Editor.SetDiagnostics(buf.Version(), edDiags)
}

// --- Project & File Operations ---

// OpenProject loads a PlatformIO workspace directory.
func (a *App) OpenProject(dir string) {
	dir = filepath.Clean(dir)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		a.queueToast("Cannot Open Folder", dir, true)
		return
	}

	a.ProjectDir = dir
	a.ProjectName = filepath.Base(dir)
	a.Prefs.AddRecent(dir)
	a.Tabs = nil
	a.ActiveTab = ""
	a.ExpandedDirs = map[string]bool{"src": true, "include": true, "lib": true}
	a.diagMu.Lock()
	a.DiagsBySource = make(map[string]map[string][]ext.Diagnostic)
	a.diagMu.Unlock()

	a.ReloadWorkspace()
	a.SyncSimDiagramForWorkspace()
	a.startWorkspaceWatcher(dir)
	a.appendOutput("=== Opened workspace: " + dir + " ===")

	// Re-anchor ACP / AI session strictly to the newly opened project directory.
	if a.Agent != nil {
		a.DisconnectAgent()
		if a.ShowAgentPanel {
			a.ConnectAgentAsync()
		}
	}

	// Auto-open main source or platformio.ini
	candidates := []string{
		filepath.Join(dir, "src", "main.cpp"),
		filepath.Join(dir, "src", "main.c"),
		filepath.Join(dir, "src", "main.ino"),
		filepath.Join(dir, "platformio.ini"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			a.OpenFile(c)
			break
		}
	}
	a.SaveAppState()

	// Start clangd LSP in background (sanitize existing compile_commands.json first if present)
	go func(root string) {
		_ = pio.SanitizeCompileDB(root)
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		_ = a.LSP.Start(ctx, root)
		a.updateUI(func() {
			for _, tab := range a.Tabs {
				if lang.IsCCPP(tab.Path) {
					a.LSP.DidOpen(tab.Path, lang.LSPID(tab.Path), int(tab.Editor.Buffer.Version()), tab.Editor.Buffer.String())
				}
			}
		})
	}(dir)

	a.Registry.Events().Emit(ext.EventProjectOpened, map[string]any{
		"dir":  dir,
		"name": a.ProjectName,
		"env":  a.ActiveEnv,
	})
}

// ReloadWorkspace rescans files and re-parses platformio.ini.
func (a *App) ReloadWorkspace() {
	if a.ProjectDir == "" {
		return
	}
	files, _ := pio.ScanWorkspaceFiles(a.ProjectDir)
	a.Files = files
	a.TestSuites = pio.DiscoverTestSuites(a.ProjectDir)

	iniPath := filepath.Join(a.ProjectDir, "platformio.ini")
	if cfg, err := pio.ParseINI(iniPath); err == nil {
		a.Config = cfg
		a.EnvNames = nil
		for _, e := range cfg.Envs {
			a.EnvNames = append(a.EnvNames, e.Name)
		}
		if len(a.EnvNames) > 0 && !slices.Contains(a.EnvNames, a.ActiveEnv) {
			a.ActiveEnv = a.EnvNames[0]
			if len(cfg.DefaultEnvs) > 0 && slices.Contains(a.EnvNames, cfg.DefaultEnvs[0]) {
				a.ActiveEnv = cfg.DefaultEnvs[0]
			}
		}
		// Sync monitor_speed from active env if configured
		for _, e := range cfg.Envs {
			if e.Name == a.ActiveEnv {
				if e.MonitorSpeed > 0 {
					speedStr := strconv.Itoa(e.MonitorSpeed)
					if slices.Contains(a.BaudOptions, speedStr) {
						a.SelectedBaud = speedStr
					}
				}
				if e.UploadPort != "" && a.SelectedPort == "auto" {
					a.SelectedPort = e.UploadPort
				}
			}
		}
	} else {
		a.Config = nil
		a.EnvNames = nil
		a.ActiveEnv = ""
	}
}

// OpenFolderDialog opens the native OS directory picker and loads the selected workspace.
func (a *App) OpenFolderDialog() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.Win,
			Title:             "Open Embedded Project Folder",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.updateUI(func() {
			a.OpenProject(paths[0])
		})
	}()
}

// OpenFile opens (or focuses) a file in an editor tab.
func (a *App) OpenFile(path string) *OpenTab {
	clean := filepath.Clean(path)
	for _, tab := range a.Tabs {
		if tab.Path == clean {
			a.ActiveTab = clean
			a.SelectedFile = clean
			return tab
		}
	}

	raw, err := os.ReadFile(clean)
	if err != nil {
		a.queueToast("Failed to Read File", err.Error(), true)
		return nil
	}
	text := string(raw)
	rel := filepath.Base(clean)
	if a.ProjectDir != "" {
		if r, err := filepath.Rel(a.ProjectDir, clean); err == nil {
			rel = r
		}
	}

	l := lang.LanguageForFile(clean, text)
	orig := editor.NewBuffer(text)
	buf := editor.NewBuffer(text)
	orig.SetLanguage(l)
	buf.SetLanguage(l)

	edState := &editor.State{
		Buffer:         buf,
		DiffBase:       orig,
		WrapGuides:     []int{100},
		TabSize:        a.Prefs.TabSize,
		SoftWrap:       a.SoftWrap,
		ScrollMargin:   4,
		GutterDigits:   3,
		KeepScrollbars: true,
		LineHeight:     a.Prefs.LineHeight,
		Font:           ui.Font{Family: a.MonoFont(), Size: a.Prefs.EditorFontSize},
	}
	diffState := &editor.DiffState{
		Old:           orig,
		New:           buf,
		Editable:      true,
		HunkActions:   true,
		LineSelection: true,
	}

	tab := &OpenTab{
		Path:        clean,
		RelPath:     rel,
		Name:        filepath.Base(clean),
		Original:    orig,
		Editor:      edState,
		Diff:        diffState,
		Breakpoints: make(map[int]bool),
	}
	a.wireEditorHooks(tab)

	a.Tabs = append(a.Tabs, tab)
	a.ActiveTab = clean
	a.SelectedFile = clean

	// Initial local + extension diagnostics & LSP sync
	a.runBufferDiagnostics(tab)
	if lang.IsCCPP(clean) {
		a.LSP.DidOpen(clean, lang.LSPID(clean), int(buf.Version()), text)
	}
	tab.LastSyncedVer = buf.Version()
	a.Registry.Events().Emit(ext.EventFileOpened, map[string]any{"file": clean})
	return tab
}

// OpenFileAt opens a file and moves the editor cursor to 0-based line and column.
func (a *App) OpenFileAt(path string, line, col int) {
	tab := a.OpenFile(path)
	if tab == nil {
		return
	}
	a.ShowDiff = false
	if line < 0 {
		line = 0
	}
	if line >= tab.Editor.Buffer.LineCount() {
		line = max(0, tab.Editor.Buffer.LineCount()-1)
	}
	if col < 0 {
		col = 0
	}
	tab.Editor.GoTo(editor.Pos{Line: line, Col: col})
	tab.Editor.ScrollTo(max(0, line-4))
}

// CurrentTab returns the active OpenTab or nil.
func (a *App) CurrentTab() *OpenTab {
	for _, t := range a.Tabs {
		if t.Path == a.ActiveTab {
			return t
		}
	}
	if len(a.Tabs) > 0 {
		a.ActiveTab = a.Tabs[0].Path
		return a.Tabs[0]
	}
	return nil
}

// CloseTab closes an editor tab by file path.
func (a *App) CloseTab(path string) {
	idx := -1
	for i, t := range a.Tabs {
		if t.Path == path {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	a.Tabs = append(a.Tabs[:idx], a.Tabs[idx+1:]...)
	if a.ActiveTab == path {
		if len(a.Tabs) == 0 {
			a.ActiveTab = ""
		} else if idx < len(a.Tabs) {
			a.ActiveTab = a.Tabs[idx].Path
		} else {
			a.ActiveTab = a.Tabs[len(a.Tabs)-1].Path
		}
	}
}

// SaveActiveFile writes the active editor buffer to disk, notifies LSP & extensions,
// and automatically syncs dependencies if platformio.ini changed.
func (a *App) SaveActiveFile() {
	a.saveActiveFile(true)
}

func (a *App) saveActiveFile(autoSyncINI bool) {
	tab := a.CurrentTab()
	if tab == nil {
		return
	}
	content := tab.Editor.Buffer.String()
	if err := os.WriteFile(tab.Path, []byte(content), 0o644); err != nil {
		a.queueToast("Save Failed", err.Error(), true)
		return
	}
	tab.Editor.Buffer.MarkSaved()
	tab.Original.Reset(content)

	if strings.EqualFold(tab.Name, "platformio.ini") {
		prevSig := iniDepsSignature(a.Config, a.ActiveEnv)
		a.ReloadWorkspace()
		newSig := iniDepsSignature(a.Config, a.ActiveEnv)
		if autoSyncINI && prevSig != newSig && a.PIO.Available() && !a.BuildRunning {
			a.SyncProjectDepsAsync()
		}
	} else if strings.EqualFold(tab.Name, "lioslab.json") {
		a.reloadSimDiagramFromDisk()
		a.triggerWorkspaceScan()
	} else if strings.EqualFold(tab.Name, "board.json") {
		sim.LoadCustomBoards(a.ProjectDir)
		a.invalidateSimCanvas()
	}
	if lang.IsCCPP(tab.Path) {
		a.PublishDiagnostics("compiler", tab.Path, nil)
		a.LSP.DidSave(tab.Path, content)
	}
	a.runBufferDiagnostics(tab)
	a.Registry.Events().Emit(ext.EventFileSaved, map[string]any{"file": tab.Path})
	a.queueToast("Saved", tab.RelPath, false)
}

// SaveAllDirtyFiles flushes all unsaved open editor tabs to disk before building or simulating.
func (a *App) SaveAllDirtyFiles() int {
	saved := 0
	for _, tab := range a.Tabs {
		if tab == nil || tab.Editor == nil || tab.Editor.Buffer == nil || !tab.Editor.Buffer.Modified() {
			continue
		}
		content := tab.Editor.Buffer.String()
		if err := os.WriteFile(tab.Path, []byte(content), 0o644); err != nil {
			continue
		}
		tab.Editor.Buffer.MarkSaved()
		tab.Original.Reset(content)
		if lang.IsCCPP(tab.Path) {
			a.LSP.DidSave(tab.Path, content)
		}
		saved++
	}
	return saved
}

func iniDepsSignature(cfg *pio.ProjectConfig, envName string) string {
	if cfg == nil {
		return ""
	}
	for _, e := range cfg.Envs {
		if envName == "" || e.Name == envName {
			return strings.Join([]string{
				e.Platform, e.Board, e.Framework,
				strings.Join(e.LibDeps, "|"),
				strings.Join(e.BuildFlags, "|"),
			}, "::")
		}
	}
	return ""
}

func (a *App) reloadINIBufferFromDisk(iniPath string) {
	clean := filepath.Clean(iniPath)
	data, err := os.ReadFile(clean)
	if err != nil {
		return
	}
	a.updateUI(func() {
		a.ReloadWorkspace()
		for _, tab := range a.Tabs {
			if filepath.Clean(tab.Path) == clean {
				tab.Editor.Buffer.Reset(string(data))
				tab.Original.Reset(string(data))
				tab.Editor.Buffer.MarkSaved()
			}
		}
	})
}

// ensureLVGLIfNeeded downloads LVGL if needed and auto-scaffolds include/lv_conf.h + build_flags.
func (a *App) ensureLVGLIfNeeded(ctx context.Context, dir, env string) {
	if dir == "" || !pio.HasLVGLDep(a.Config, env) {
		return
	}
	lvConfPath := filepath.Join(dir, "include", "lv_conf.h")
	_, statErr := os.Stat(lvConfPath)
	needsConf := os.IsNotExist(statErr)
	needsFlag := !pio.HasLVGLBuildFlag(a.Config, env)
	if !needsConf && !needsFlag {
		return
	}

	// Ensure LVGL package is downloaded before copying lv_conf_template.h
	if needsConf {
		if matches, _ := filepath.Glob(filepath.Join(dir, ".pio", "libdeps", "*", "lvgl*", "lv_conf_template.h")); len(matches) == 0 {
			pkgArgs := []string{"pkg", "install", "-d", dir}
			if env != "" {
				pkgArgs = append(pkgArgs, "-e", env)
			}
			a.handleStreamLine("Fetching LVGL package before configuring lv_conf.h…")
			_, _ = a.PIO.RunStreamingProgress(ctx, dir, pkgArgs, a.handleStreamLine, a.handleStreamPartial)
		}
	}

	if created, err := pio.EnsureLVGLConfig(dir, env); err == nil {
		if created {
			a.handleStreamLine("Auto-configured include/lv_conf.h + -DLV_CONF_INCLUDE_SIMPLE for LVGL")
		} else if needsFlag {
			a.handleStreamLine("Added -DLV_CONF_INCLUDE_SIMPLE & -Iinclude to platformio.ini for LVGL")
		}
		a.reloadINIBufferFromDisk(filepath.Join(dir, "platformio.ini"))
	}
}

// SyncProjectDepsAsync installs updated platformio.ini dependencies, auto-configures LVGL if present,
// and refreshes compile_commands.json + clangd LSP.
func (a *App) SyncProjectDepsAsync() {
	dir := a.ProjectDir
	env := a.ActiveEnv
	if dir == "" {
		return
	}
	a.startPIOTask("sync-deps", env, "Syncing platformio.ini", "Installing dependencies & updating LSP…", false, func(ctx context.Context) (string, error) {
		pkgArgs := []string{"pkg", "install", "-d", dir}
		if env != "" {
			pkgArgs = append(pkgArgs, "-e", env)
		}
		a.handleStreamLine("$ pio " + strings.Join(pkgArgs, " "))
		out, err := a.PIO.RunStreamingProgress(ctx, dir, pkgArgs, a.handleStreamLine, a.handleStreamPartial)
		if err != nil {
			return out, err
		}
		a.ensureLVGLIfNeeded(ctx, dir, env)

		cdbArgs := []string{"run", "-t", "compiledb"}
		if env != "" {
			cdbArgs = append(cdbArgs, "-e", env)
		}
		a.handleStreamLine("Updating compile_commands.json for clangd…")
		_, _ = a.PIO.RunStreamingProgress(ctx, dir, cdbArgs, a.handleStreamLine, a.handleStreamPartial)
		_ = pio.SanitizeCompileDB(dir)
		return out, nil
	}, func(_ string, err error) {
		if err != nil {
			a.queueToast("Dependency Sync Failed", err.Error(), true)
			return
		}
		a.updateUI(func() { a.ReloadWorkspace() })
		go a.restartLSPAndSync(dir)
		a.queueToast("Dependencies Synced", "Packages & clangd autocomplete updated.", false)
	})
}

func (a *App) iniLSPContext() lsp.INIContext {
	return lsp.INIContext{
		ProjectDir: a.ProjectDir,
		EnvName:    a.ActiveEnv,
		Boards:     a.Boards,
		Platforms:  a.Platforms,
		Libraries:  a.Libraries,
		Ports:      a.PortOptions,
	}
}

func (a *App) wireEditorHooks(tab *OpenTab) {
	st := tab.Editor
	st.OnCompletion = func(r editor.CompletionRequest) {
		if lsp.IsPlatformIOINI(tab.Path) {
			start, items := lsp.CompletePlatformIOINI(st.Buffer, r.Offset, a.iniLSPContext())
			if len(items) > 0 {
				st.ShowCompletions(start, items)
			}
			return
		}
		start := r.Offset - len(r.Prefix)
		pos := st.Buffer.Pos(r.Offset)
		if lang.IsCCPP(tab.Path) && a.LSP.Ready() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
				defer cancel()
				items, err := a.LSP.Complete(ctx, tab.Path, pos.Line, pos.Col)
				var comps []editor.Completion
				if err == nil && len(items) > 0 {
					comps = lsp.ConvertLSPCompletions(items)
				} else {
					comps = lsp.FallbackCompletions(st.Buffer, r.Prefix)
				}
				a.updateUI(func() {
					st.ShowCompletions(start, comps)
				})
			}()
			return
		}
		st.ShowCompletions(start, lsp.FallbackCompletions(st.Buffer, r.Prefix))
	}

	st.OnHover = func(r editor.HoverRequest) {
		if lsp.IsPlatformIOINI(tab.Path) {
			if doc, hStart, hEnd, ok := lsp.HoverPlatformIOINI(st.Buffer, r.Offset, a.iniLSPContext()); ok {
				st.ShowHover(hStart, hEnd, doc, nil)
			}
			return
		}
		word, wStart, wEnd := wordAtOffset(st.Buffer, r.Offset)
		pos := st.Buffer.Pos(r.Offset)
		if lang.IsCCPP(tab.Path) && a.LSP.Ready() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
				defer cancel()
				if doc, ok := a.LSP.Hover(ctx, tab.Path, pos.Line, pos.Col); ok {
					a.updateUI(func() {
						st.ShowHover(wStart, wEnd, doc, nil)
					})
					return
				}
				if doc, ok := lsp.FallbackHover(word); ok {
					a.updateUI(func() {
						st.ShowHover(wStart, wEnd, doc, nil)
					})
				}
			}()
			return
		}
		if doc, ok := lsp.FallbackHover(word); ok {
			st.ShowHover(wStart, wEnd, doc, nil)
		}
	}

	st.OnDefinition = func(offset int) {
		if lsp.IsPlatformIOINI(tab.Path) {
			if targetFile, ln, col, ok := lsp.DefinitionPlatformIOINI(st.Buffer, offset, a.iniLSPContext()); ok {
				a.OpenFileAt(targetFile, ln, col)
			}
			return
		}
		if !lang.IsCCPP(tab.Path) || !a.LSP.Ready() {
			return
		}
		pos := st.Buffer.Pos(offset)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
			defer cancel()
			if targetFile, ln, col, ok := a.LSP.Definition(ctx, tab.Path, pos.Line, pos.Col); ok {
				a.updateUI(func() {
					a.OpenFileAt(targetFile, ln, col)
				})
			}
		}()
	}

	st.OnGutterClick = func(line int) {
		a.ToggleBreakpoint(tab, line)
	}
}

func (a *App) runBufferDiagnostics(tab *OpenTab) {
	if tab == nil {
		return
	}
	text := tab.Editor.Buffer.String()
	// Local quick diagnostics for C/C++
	if lang.IsCCPP(tab.Path) {
		a.PublishDiagnostics("local", tab.Path, lsp.QuickLocalDiagnostics(tab.Path, text))
	}
	// Extension diagnostic providers (e.g. platformio.ini linter)
	extDiags := a.Registry.CollectDiagnostics(tab.Path, text)
	a.PublishDiagnostics("extensions", tab.Path, extDiags)
}

// SyncActiveTabEdits propagates buffer changes to clangd and local/extension analyzers.
func (a *App) SyncActiveTabEdits(tab *OpenTab) {
	if tab == nil {
		return
	}
	ver := tab.Editor.Buffer.Version()
	if ver == tab.LastSyncedVer {
		return
	}
	tab.LastSyncedVer = ver
	text := tab.Editor.Buffer.String()
	if lang.IsCCPP(tab.Path) && a.LSP.Ready() {
		a.LSP.DidChange(tab.Path, int(ver), text)
	}
	a.runBufferDiagnostics(tab)
}

// ToggleBreakpoint toggles a hardware debugger breakpoint on 0-based line.
func (a *App) ToggleBreakpoint(tab *OpenTab, line int) {
	if tab == nil {
		return
	}
	if tab.Breakpoints[line] {
		delete(tab.Breakpoints, line)
		if a.DebugRunning {
			_ = a.Debug.ClearBreak(tab.Path, line+1)
		}
	} else {
		tab.Breakpoints[line] = true
		if a.DebugRunning {
			_ = a.Debug.SetBreak(tab.Path, line+1)
		}
	}
	var marks []editor.GutterMark
	for ln := range tab.Breakpoints {
		marks = append(marks, editor.GutterMark{Line: ln, Color: Colors.Danger})
	}
	tab.Editor.GutterMarks = marks
	a.SyncSimBreakpoints()
}

func (a *App) allBreakpoints() []debug.Breakpoint {
	var out []debug.Breakpoint
	for _, tab := range a.Tabs {
		for ln := range tab.Breakpoints {
			out = append(out, debug.Breakpoint{File: tab.Path, Line: ln + 1})
		}
	}
	return out
}

// --- Build, Upload, Clean, CompileDB, & Live Activity Tracking ---

func (a *App) beginActivity(kind, target, title, detail string, cancel context.CancelFunc) {
	if a.activityStopTick != nil {
		close(a.activityStopTick)
		a.activityStopTick = nil
	}
	stopCh := make(chan struct{})
	a.activityStopTick = stopCh

	a.BuildRunning = true
	a.BuildCancel = cancel
	a.BuildStatus = title + "…"
	a.Activity = TaskActivity{
		Active:     true,
		Kind:       kind,
		Target:     target,
		Title:      title,
		Detail:     detail,
		Progress:   -1,
		StartedAt:  time.Now(),
		ElapsedSec: 0,
	}

	go func(started time.Time, stop <-chan struct{}) {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				sec := int(time.Since(started).Seconds())
				a.updateUI(func() {
					if a.Activity.Active {
						a.Activity.ElapsedSec = sec
					}
				})
			}
		}
	}(a.Activity.StartedAt, stopCh)
}

func (a *App) endActivity(status string) {
	if a.activityStopTick != nil {
		close(a.activityStopTick)
		a.activityStopTick = nil
	}
	a.BuildRunning = false
	a.BuildCancel = nil
	a.BuildStatus = status
	a.Activity.Active = false
	a.outputHasPartial = false
}

func (a *App) appendOutput(line string) {
	a.handleStreamLine(line)
}

func (a *App) handleStreamLine(line string) {
	prog, hasProg := pio.ParseProgress(line)
	a.updateUI(func() {
		if a.outputHasPartial && len(a.OutputLines) > 0 {
			a.OutputLines = a.OutputLines[:len(a.OutputLines)-1]
			a.outputHasPartial = false
		}
		for _, l := range strings.Split(strings.TrimRight(line, "\n"), "\n") {
			a.OutputLines = append(a.OutputLines, l)
		}
		if len(a.OutputLines) > 2000 {
			const keep = 1500
			copy(a.OutputLines, a.OutputLines[len(a.OutputLines)-keep:])
			clear(a.OutputLines[keep:])
			a.OutputLines = a.OutputLines[:keep]
		}
		if hasProg && a.Activity.Active {
			if prog.Package != "" {
				a.Activity.Detail = prog.Stage
			} else if a.Setup.Running && a.Setup.CurrentPkg != "" && (prog.Action == "Downloading" || prog.Action == "Unpacking") {
				a.Activity.Detail = fmt.Sprintf("%s %s", prog.Stage, a.Setup.CurrentPkg)
			} else {
				a.Activity.Detail = prog.Stage
			}
			if prog.HasPercent {
				a.Activity.Progress = prog.Progress
			}
		}
		a.applySetupLog(line, false, prog, hasProg)
		a.OutputScroll.Y = math.MaxFloat32
	})
}

func (a *App) handleStreamPartial(partial string) {
	prog, hasProg := pio.ParseProgress(partial)
	a.updateUI(func() {
		if a.outputHasPartial && len(a.OutputLines) > 0 {
			a.OutputLines[len(a.OutputLines)-1] = partial
		} else {
			a.OutputLines = append(a.OutputLines, partial)
			a.outputHasPartial = true
		}
		if hasProg && a.Activity.Active {
			if a.Setup.Running && a.Setup.CurrentPkg != "" && (prog.Action == "Downloading" || prog.Action == "Unpacking") {
				a.Activity.Detail = fmt.Sprintf("%s %s", prog.Stage, a.Setup.CurrentPkg)
			} else {
				a.Activity.Detail = prog.Stage
			}
			if prog.HasPercent {
				a.Activity.Progress = prog.Progress
			}
		}
		a.applySetupLog(partial, true, prog, hasProg)
		a.OutputScroll.Y = math.MaxFloat32
	})
}

func (a *App) applySetupLog(text string, isPartial bool, prog pio.ProgressUpdate, hasProg bool) {
	if !a.Setup.Running {
		return
	}
	trimmed := strings.TrimSpace(text)
	if trimmed != "" {
		if isPartial {
			if a.Setup.recentPartial && len(a.Setup.RecentLogs) > 0 {
				a.Setup.RecentLogs[len(a.Setup.RecentLogs)-1] = trimmed
			} else {
				a.Setup.RecentLogs = append(a.Setup.RecentLogs, trimmed)
				a.Setup.recentPartial = true
			}
		} else {
			if a.Setup.recentPartial && len(a.Setup.RecentLogs) > 0 {
				a.Setup.RecentLogs[len(a.Setup.RecentLogs)-1] = trimmed
				a.Setup.recentPartial = false
			} else {
				a.Setup.RecentLogs = append(a.Setup.RecentLogs, trimmed)
			}
		}
		if len(a.Setup.RecentLogs) > 8 {
			a.Setup.RecentLogs = a.Setup.RecentLogs[len(a.Setup.RecentLogs)-8:]
		}
	}
	if !hasProg {
		return
	}
	if prog.Package != "" {
		a.Setup.CurrentPkg = prog.Package
		a.Setup.CurrentAction = prog.Action
		a.Setup.Progress = -1
	}
	if prog.Action == "Downloading" || prog.Action == "Unpacking" || prog.Action == "Resolving" {
		a.Setup.CurrentAction = prog.Action
	}
	if prog.HasPercent {
		a.Setup.Progress = prog.Progress
	}
	if prog.PackageDone != "" {
		if !slices.Contains(a.Setup.InstalledPkgs, prog.PackageDone) {
			a.Setup.InstalledPkgs = append(a.Setup.InstalledPkgs, prog.PackageDone)
		}
		a.Setup.CurrentPkg = ""
		a.Setup.CurrentAction = "Installed"
	}
}

// RefreshPIOPreflightAsync probes Python 3 / Homebrew availability off the UI thread.
func (a *App) RefreshPIOPreflightAsync() {
	a.PIOInstall.PreflightLoading = true
	go func() {
		pre := pio.CheckInstallPreflight()
		a.updateUI(func() {
			a.PIOInstall.Preflight = pre
			a.PIOInstall.PreflightLoading = false
		})
	}()
}

// OpenPIOInstaller opens the 1-click PlatformIO Core installer / runtime manager modal without blocking the UI thread.
func (a *App) OpenPIOInstaller() {
	if a.PIOInstall.CustomPath == "" {
		a.PIOInstall.CustomPath = a.PIO.Binary()
	}
	a.PIOInstall.ModalOpen = true
	if !a.PIOInstall.Running {
		a.RefreshPIOPreflightAsync()
	}
}

// StartPIOInstall launches the seamless 1-click PlatformIO Core install flow.
func (a *App) StartPIOInstall() {
	if a.PIOInstall.Running {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	prevPreflight := a.PIOInstall.Preflight
	step0Title := "Download official PlatformIO installer"
	step0Detail := "get-platformio.py"
	initActivityDetail := "Downloading official installer…"
	if !prevPreflight.HasPython && prevPreflight.CanAutoPython {
		step0Title = "Install Portable Python 3.12 & installer"
		step0Detail = "~/.platformio/python3 (isolated)"
		initActivityDetail = "Installing Portable Python 3.12…"
	}
	a.PIOInstall = PIOInstallState{
		ModalOpen: true,
		Running:   true,
		Preflight: prevPreflight,
		Progress:  -1,
		cancel:    cancel,
		Steps: [3]SetupStep{
			{Title: step0Title, Detail: step0Detail, Status: StepRunning},
			{Title: "Install isolated PlatformIO Core", Detail: "~/.platformio/penv (no sudo)", Status: StepPending},
			{Title: "Verify CLI & refresh IDE", Detail: "pio --version", Status: StepPending},
		},
	}
	a.beginActivity("install-pio", "platformio", "Installing PlatformIO Core", initActivityDetail, cancel)

	go func() {
		// Batch streaming installer logs (~20Hz max) so high-volume pip output never floods
		// the Win32/macOS UI message queue or freezes the window.
		var logMu sync.Mutex
		var pendingLogs []string
		flushLogs := func() {
			logMu.Lock()
			if len(pendingLogs) == 0 {
				logMu.Unlock()
				return
			}
			batch := pendingLogs
			pendingLogs = nil
			logMu.Unlock()

			a.updateUI(func() {
				if a.outputHasPartial && len(a.OutputLines) > 0 {
					a.OutputLines = a.OutputLines[:len(a.OutputLines)-1]
					a.outputHasPartial = false
				}
				for _, line := range batch {
					a.OutputLines = append(a.OutputLines, line)
					a.PIOInstall.Logs = append(a.PIOInstall.Logs, line)
				}
				if len(a.OutputLines) > 2000 {
					const keep = 1500
					copy(a.OutputLines, a.OutputLines[len(a.OutputLines)-keep:])
					clear(a.OutputLines[keep:])
					a.OutputLines = a.OutputLines[:keep]
				}
				if len(a.PIOInstall.Logs) > 8 {
					a.PIOInstall.Logs = a.PIOInstall.Logs[len(a.PIOInstall.Logs)-8:]
				}
				a.OutputScroll.Y = math.MaxFloat32
			})
		}

		stopFlush := make(chan struct{})
		flushDone := make(chan struct{})
		go func() {
			defer close(flushDone)
			ticker := time.NewTicker(60 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stopFlush:
					flushLogs()
					return
				case <-ticker.C:
					flushLogs()
				}
			}
		}()

		bin, ver, err := a.PIO.InstallCore(ctx, pio.InstallCallbacks{
			OnStep: func(idx int, detail string, prog float64) {
				a.updateUI(func() {
					for i := 0; i < idx && i < len(a.PIOInstall.Steps); i++ {
						a.PIOInstall.Steps[i].Status = StepDone
					}
					if idx >= 0 && idx < len(a.PIOInstall.Steps) {
						a.PIOInstall.Steps[idx].Status = StepRunning
						a.PIOInstall.Steps[idx].Detail = detail
					}
					a.PIOInstall.Progress = prog
					a.Activity.Detail = detail
					a.Activity.Progress = prog
				})
			},
			OnLog: func(line string) {
				logMu.Lock()
				pendingLogs = append(pendingLogs, line)
				logMu.Unlock()
			},
		})
		close(stopFlush)
		<-flushDone

		a.updateUI(func() {
			a.PIOInstall.Running = false
			a.PIOInstall.cancel = nil
			if err != nil {
				for i := range a.PIOInstall.Steps {
					if a.PIOInstall.Steps[i].Status == StepRunning {
						a.PIOInstall.Steps[i].Status = StepFailed
						a.PIOInstall.Steps[i].Detail = err.Error()
						break
					}
				}
				a.PIOInstall.Failed = true
				a.PIOInstall.ErrMsg = err.Error()
				a.endActivity("PlatformIO install failed")
				return
			}
			for i := range a.PIOInstall.Steps {
				a.PIOInstall.Steps[i].Status = StepDone
			}
			a.PIOInstall.Done = true
			a.PIOInstall.Progress = 1.0
			a.PIOAvailable = true
			a.PIOVersion = ver
			a.PIOInstall.CustomPath = bin
			a.endActivity("PlatformIO Core ready")
			a.queueToast("PlatformIO Core Installed", ver+" is ready to use!", false)
		})
		if err == nil {
			a.RefreshPlatformsAsync()
			a.RefreshPorts()
		}
	}()
}

// CancelPIOInstall stops an in-progress PlatformIO Core installation.
func (a *App) CancelPIOInstall() {
	if a.PIOInstall.cancel != nil {
		a.PIOInstall.cancel()
	}
}

// ApplyCustomPIOPath validates and saves a user-supplied PlatformIO CLI binary path asynchronously.
func (a *App) ApplyCustomPIOPath() {
	p := strings.TrimSpace(a.PIOInstall.CustomPath)
	if p == "" {
		return
	}
	go func() {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			a.queueToast("Invalid PIO Path", "File does not exist: "+p, true)
			return
		}
		prev := a.PIO.Binary()
		a.PIO.SetBinary(p)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		ver, err := a.PIO.Version(ctx)
		cancel()
		if err != nil {
			a.PIO.SetBinary(prev)
			a.queueToast("Invalid PIO Binary", err.Error(), true)
			return
		}
		a.updateUI(func() {
			a.PIOAvailable = true
			a.PIOVersion = ver
			a.Prefs.PIOPath = p
			a.SaveAppState()
			a.PIOInstall.Done = true
			a.PIOInstall.Failed = false
			a.PIOInstall.ModalOpen = false
		})
		a.queueToast("PlatformIO Connected", ver, false)
		a.RefreshPlatformsAsync()
	}()
}

func (a *App) startPIOTask(kind, target, title, detail string, requireProject bool, fn func(ctx context.Context) (string, error), onDone func(out string, err error)) {
	if !a.PIO.Available() && kind != "install-pio" {
		a.OpenPIOInstaller()
		return
	}
	if a.BuildRunning {
		a.queueToast("Task Already Running", "Wait for \""+a.Activity.Title+"\" or click Stop first.", true)
		return
	}
	if requireProject && a.ProjectDir == "" {
		a.queueToast("No Project Open", "Create or open a PlatformIO project first.", true)
		return
	}
	if requireProject {
		a.saveActiveFile(false)
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.beginActivity(kind, target, title, detail, cancel)
	a.ShowBottom = true
	a.BottomTab = BottomOutput
	a.outputHasPartial = false
	a.OutputLines = append(a.OutputLines, fmt.Sprintf("─── %s (%s) ───", title, time.Now().Format("15:04:05")))
	a.OutputScroll.Y = math.MaxFloat32

	go func() {
		out, err := fn(ctx)
		a.updateUI(func() {
			if err != nil {
				a.endActivity(title + " failed")
				a.OutputLines = append(a.OutputLines, "[FAILED] "+err.Error())
			} else {
				a.endActivity(title + " succeeded")
				a.OutputLines = append(a.OutputLines, "[OK] "+title+" completed")
			}
			a.OutputScroll.Y = math.MaxFloat32
		})
		if onDone != nil {
			onDone(out, err)
		}
	}()
}

// StopTask cancels the running PlatformIO CLI task.
func (a *App) StopTask() {
	if a.BuildCancel != nil {
		a.BuildCancel()
		a.handleStreamLine("[STOPPED] Task canceled by user")
	}
}

// RunBuild compiles the active PlatformIO environment and maps compiler errors to editor diagnostics.
func (a *App) RunBuild() {
	env := a.ActiveEnv
	dir := a.ProjectDir
	a.clearSourceDiagnostics("compiler")
	a.Registry.Events().Emit(ext.EventBuildStarted, map[string]any{"dir": dir, "env": env})

	title := "Building " + env
	if env == "" {
		title = "Building firmware"
	}
	a.startPIOTask("build", env, title, "Preparing PlatformIO build…", true, func(ctx context.Context) (string, error) {
		_ = a.Registry.RunHook(ctx, ext.HookPreBuild)
		a.ensureLVGLIfNeeded(ctx, dir, env)
		args := []string{"run"}
		if env != "" {
			args = append(args, "-e", env)
		}
		return a.PIO.RunStreamingProgress(ctx, dir, args, a.handleStreamLine, a.handleStreamPartial)
	}, func(out string, err error) {
		diags := pio.ParseCompilerDiagnostics(dir, out)
		byFile := map[string][]ext.Diagnostic{}
		for _, d := range diags {
			byFile[d.File] = append(byFile[d.File], d)
		}
		for f, list := range byFile {
			a.PublishDiagnostics("compiler", f, list)
		}
		_ = a.Registry.RunHook(context.Background(), ext.HookPostBuild)
		a.Registry.Events().Emit(ext.EventBuildFinished, map[string]any{
			"dir":     dir,
			"env":     env,
			"success": err == nil,
			"output":  out,
		})
		if err != nil {
			a.queueToast("Build Failed", fmt.Sprintf("%d compiler diagnostic(s)", len(diags)), true)
		} else {
			a.queueToast("Build Succeeded", "Target: "+env, false)
		}
	})
}

// RunUpload flashes the board on the selected serial port (or builds & flashes the Lioslab 2D Simulator when Simulator port is selected).
func (a *App) RunUpload() {
	a.SaveAllDirtyFiles()
	env := a.ActiveEnv
	dir := a.ProjectDir
	port := a.SelectedPort

	// Virtual Simulator Upload: compile fresh firmware with `pio run`, then flash & boot directly in Lioslab WASM Simulator!
	if a.IsSimulatorPort() {
		a.clearSourceDiagnostics("compiler")
		a.Registry.Events().Emit(ext.EventUploadStarted, map[string]any{"dir": dir, "env": env, "port": port})
		title := fmt.Sprintf("Build & Flash Simulator (%s)", env)
		if env == "" {
			title = "Build & Flash Simulator"
		}
		a.startPIOTask("upload", env, title, "Compiling firmware for Lioslab Simulator…", true, func(ctx context.Context) (string, error) {
			_ = a.Registry.RunHook(ctx, ext.HookPreBuild)
			a.ensureLVGLIfNeeded(ctx, dir, env)
			args := []string{"run"}
			if env != "" {
				args = append(args, "-e", env)
			}
			return a.PIO.RunStreamingProgress(ctx, dir, args, a.handleStreamLine, a.handleStreamPartial)
		}, func(out string, err error) {
			diags := pio.ParseCompilerDiagnostics(dir, out)
			byFile := map[string][]ext.Diagnostic{}
			for _, d := range diags {
				byFile[d.File] = append(byFile[d.File], d)
			}
			for f, list := range byFile {
				a.PublishDiagnostics("compiler", f, list)
			}
			_ = a.Registry.RunHook(context.Background(), ext.HookPostUpload)
			a.Registry.Events().Emit(ext.EventUploadFinished, map[string]any{
				"dir":     dir,
				"env":     env,
				"port":    port,
				"success": err == nil,
				"output":  out,
			})
			if err != nil {
				a.queueToast("Simulator Build Failed", fmt.Sprintf("%d compiler diagnostic(s)", len(diags)), true)
				return
			}
			a.updateUI(func() {
				a.queueToast("Flashed to Simulator", fmt.Sprintf("%s → %s", env, SimPortLabel), false)
				a.OpenSimulator()
				a.FlashAndRunSimulator()
				// Connect virtual UART0 automatically so Serial output streams cleanly
				a.Serial.Disconnect()
				a.SerialSimMode = true
				a.SerialConnected = true
				a.SerialStatus = "Connected · Simulator UART0"
			})
		})
		return
	}

	// Pre-flight Linux USB permission check before invoking PlatformIO upload
	if serial.CanFixLinuxUSBPermissions() && port != "" && port != "auto" && serial.CheckPortPermission(port) {
		a.openUSBPermDialog(port, "upload", fmt.Sprintf("Permission denied accessing %s. Your Linux user needs udev / dialout access.", port))
		return
	}

	wasMonitoring := a.SerialConnected
	if wasMonitoring {
		a.Serial.Disconnect()
		a.SerialSimMode = false
		a.SerialConnected = false
		a.SerialStatus = "Paused for upload"
	}
	a.Registry.Events().Emit(ext.EventUploadStarted, map[string]any{"dir": dir, "env": env, "port": port})

	title := fmt.Sprintf("Uploading %s", env)
	detail := fmt.Sprintf("Connecting to %s…", port)
	a.startPIOTask("upload", env, title, detail, true, func(ctx context.Context) (string, error) {
		_ = a.Registry.RunHook(ctx, ext.HookPreUpload)
		a.ensureLVGLIfNeeded(ctx, dir, env)
		args := []string{"run", "-t", "upload"}
		if env != "" {
			args = append(args, "-e", env)
		}
		if port != "" && port != "auto" {
			args = append(args, "--upload-port", port)
		}
		return a.PIO.RunStreamingProgress(ctx, dir, args, a.handleStreamLine, a.handleStreamPartial)
	}, func(out string, err error) {
		_ = a.Registry.RunHook(context.Background(), ext.HookPostUpload)
		a.Registry.Events().Emit(ext.EventUploadFinished, map[string]any{
			"dir":     dir,
			"env":     env,
			"port":    port,
			"success": err == nil,
			"output":  out,
		})
		if err != nil {
			if serial.CanFixLinuxUSBPermissions() && serial.IsPortPermissionError(out, err) {
				targetPort := port
				if targetPort == "" || targetPort == "auto" {
					for _, p := range a.Ports {
						if p.PermissionDenied {
							targetPort = p.Path
							break
						}
					}
				}
				a.updateUI(func() {
					a.openUSBPermDialog(targetPort, "upload", "PlatformIO could not open the USB serial device (Permission denied).")
				})
				return
			}
			a.queueToast("Upload Failed", err.Error(), true)
		} else {
			a.queueToast("Firmware Flashed", fmt.Sprintf("%s → %s", env, port), false)
			if wasMonitoring {
				a.updateUI(func() { a.ConnectSerial() })
			}
		}
	})
}

// isNativeEnv reports whether envName targets PlatformIO's host `native` platform.
func (a *App) isNativeEnv(envName string) bool {
	if strings.EqualFold(strings.TrimSpace(envName), "native") {
		return true
	}
	if a.Config != nil {
		for _, e := range a.Config.Envs {
			if e.Name == envName && strings.EqualFold(strings.TrimSpace(e.Platform), "native") {
				return true
			}
		}
	}
	return false
}

// RunTests executes `pio test` for the active environment (optionally filtered to a single suite).
// Automatically runs native host tests directly, hardware tests via --upload-port/--test-port,
// or compiles & executes embedded Unity tests inside the Lioslab WASM Simulator when Port = Simulator (Lioslab)!
func (a *App) RunTests(suite string) {
	if a.ProjectDir == "" {
		a.queueToast("No Project Open", "Open or create a PlatformIO project first.", true)
		return
	}
	a.SaveAllDirtyFiles()
	env := a.ActiveEnv
	dir := a.ProjectDir
	port := a.SelectedPort
	nativeEnv := a.isNativeEnv(env)
	useSim := a.IsSimulatorPort() && !nativeEnv

	// Pre-flight Linux USB permission check before invoking PlatformIO upload
	if serial.CanFixLinuxUSBPermissions() && port != "" && port != "auto" && serial.CheckPortPermission(port) {
		a.openUSBPermDialog(port, "upload", fmt.Sprintf("Permission denied accessing %s. Your Linux user needs udev / dialout access.", port))
		return
	}

	wasMonitoring := a.SerialConnected && !a.SerialSimMode
	if wasMonitoring {
		a.Serial.Disconnect()
		a.SerialConnected = false
		a.SerialStatus = "Paused for tests"
	}

	a.clearSourceDiagnostics("pio-test")
	a.TestSummary = pio.TestSummary{}
	a.TestLogs = nil
	a.ShowBottom = true
	a.BottomTab = BottomTests

	title := "Running Tests"
	if suite != "" && suite != "*" {
		title = "Testing " + suite
	} else if env != "" {
		title = "Testing " + env
	}
	if useSim {
		title += " (Simulator)"
	}
	a.Registry.Events().Emit(ext.EventTestStarted, map[string]any{"dir": dir, "env": env, "suite": suite})

	appendTestLog := func(line string) {
		a.handleStreamLine(line)
		a.updateUI(func() {
			a.TestLogs = append(a.TestLogs, line)
			if len(a.TestLogs) > 1500 {
				const keep = 1000
				copy(a.TestLogs, a.TestLogs[len(a.TestLogs)-keep:])
				clear(a.TestLogs[keep:])
				a.TestLogs = a.TestLogs[:keep]
			}
			a.TestScroll.Y = math.MaxFloat32
		})
	}

	a.startPIOTask("test", suite, title, "Executing pio test…", true, func(ctx context.Context) (string, error) {
		a.updateUI(func() {
			a.ShowBottom = true
			a.BottomTab = BottomTests
		})

		// Mode 1: Compile & execute embedded Unity test firmware inside Lioslab WASM Simulator!
		if useSim {
			return a.runTestsInSimulator(ctx, dir, env, suite, appendTestLog)
		}

		// Mode 2: Native host (`platform = native`) or physical USB hardware board
		args := []string{"test"}
		if env != "" {
			args = append(args, "-e", env)
		}
		if suite != "" && suite != "*" {
			args = append(args, "-f", suite)
		}
		if !nativeEnv && port != "" && port != "auto" && port != SimPortLabel {
			args = append(args, "--upload-port", port, "--test-port", port)
		}
		appendTestLog("$ pio " + strings.Join(args, " "))
		return a.PIO.RunStreamingProgress(ctx, dir, args, appendTestLog, a.handleStreamPartial)
	}, func(out string, err error) {
		summary, diags := pio.ParseTestOutput(dir, out)
		byFile := map[string][]ext.Diagnostic{}
		for _, d := range diags {
			byFile[d.File] = append(byFile[d.File], d)
		}
		for f, list := range byFile {
			a.PublishDiagnostics("pio-test", f, list)
		}
		a.updateUI(func() {
			a.TestSummary = summary
			a.TestSuites = pio.DiscoverTestSuites(dir)
			if len(summary.Cases) == 0 {
				a.TestShowLog = true
			}
		})
		a.Registry.Events().Emit(ext.EventTestFinished, map[string]any{
			"dir":     dir,
			"env":     env,
			"suite":   suite,
			"passed":  summary.Passed,
			"failed":  summary.Failed,
			"ignored": summary.Ignored,
			"success": err == nil && summary.Failed == 0,
		})
		if err != nil || summary.Failed > 0 {
			a.queueToast("Tests Failed", fmt.Sprintf("%d passed · %d failed", summary.Passed, summary.Failed), true)
		} else {
			a.queueToast("Tests Passed", fmt.Sprintf("%d passed · %d ignored", summary.Passed, summary.Ignored), false)
		}
		if wasMonitoring {
			a.updateUI(func() { a.ConnectSerial() })
		}
	})
}

// runTestsInSimulator compiles embedded Unity test firmware(s) with PlatformIO (`--without-uploading --without-testing`),
// boots each suite inside a headless Lioslab WASM engine, and streams UART0 Unity results back into the Tests tab.
func (a *App) runTestsInSimulator(ctx context.Context, dir, env, suite string, logFn func(string)) (string, error) {
	var suites []string
	if suite != "" && suite != "*" {
		suites = []string{suite}
	} else {
		for _, s := range pio.DiscoverTestSuites(dir) {
			if s != "" && s != "*" {
				suites = append(suites, s)
			}
		}
		if len(suites) == 0 {
			suites = []string{"*"}
		}
	}

	var allOut strings.Builder
	var lastErr error

	for _, st := range suites {
		if ctx.Err() != nil {
			return allOut.String(), ctx.Err()
		}
		args := []string{"test", "--without-uploading", "--without-testing"}
		if env != "" {
			args = append(args, "-e", env)
		}
		if st != "" && st != "*" {
			args = append(args, "-f", st)
		}
		header := fmt.Sprintf("─── Compiling test suite %s (%s) for Lioslab Simulator ───", st, env)
		logFn(header)
		allOut.WriteString(header + "\n")
		logFn("$ pio " + strings.Join(args, " "))

		buildOut, err := a.PIO.RunStreamingProgress(ctx, dir, args, logFn, a.handleStreamPartial)
		allOut.WriteString(buildOut)
		allOut.WriteByte('\n')
		if err != nil {
			lastErr = err
			continue
		}

		fwPath, fwErr := sim.FindPlatformIOFirmware(dir, env)
		if fwErr != nil {
			lastErr = fwErr
			logFn("[sim-test] " + fwErr.Error())
			continue
		}

		boardID := sim.DetectFirmwareBoardID(fwPath)
		if boardID == "" && a.Config != nil {
			for _, e := range a.Config.Envs {
				if e.Name == env && e.Board != "" {
					boardID = sim.MapPlatformIOBoard(e.Board)
					break
				}
			}
		}
		if boardID == "" && a.Sim != nil && a.Sim.Bench != nil && a.Sim.Bench.Board != nil {
			boardID = a.Sim.Bench.Board.ID
		}
		board := sim.BoardByID(boardID)

		cache := sim.DefaultCache()
		if a.Sim != nil && a.Sim.Cache != nil {
			cache = a.Sim.Cache
		}
		wasmBytes, romBytes, bootBytes, aErr := cache.EnsureBoardAssets(ctx, board, nil)
		if aErr != nil {
			lastErr = aErr
			logFn("[sim-test] Engine error: " + aErr.Error())
			continue
		}

		var lineBuf strings.Builder
		unityDone := false
		sawSummary := false
		var suiteFailed bool

		flushLine := func(ln string) {
			ln = strings.TrimRight(ln, "\r")
			logFn(ln)
			allOut.WriteString(ln + "\n")
			if strings.Contains(ln, "Tests") && strings.Contains(ln, "Failures") && strings.Contains(ln, "Ignored") {
				sawSummary = true
				if !strings.Contains(ln, "0 Failures") {
					suiteFailed = true
				}
			} else if sawSummary && (strings.TrimSpace(ln) == "OK" || strings.TrimSpace(ln) == "FAIL") {
				unityDone = true
				if strings.TrimSpace(ln) == "FAIL" {
					suiteFailed = true
				}
			}
		}

		hooks := sim.EngineHooks{
			OnUART: func(uart uint32, b byte, _ uint64) {
				if uart != 0 {
					return
				}
				if b == '\n' {
					flushLine(lineBuf.String())
					lineBuf.Reset()
					return
				}
				lineBuf.WriteByte(b)
			},
		}
		eng, eErr := sim.NewEngine(ctx, wasmBytes, board.Variant, hooks)
		wasmBytes = nil
		if eErr != nil {
			lastErr = eErr
			logFn("[sim-test] WASM init failed: " + eErr.Error())
			continue
		}
		if lErr := sim.LoadFirmware(ctx, eng, board, fwPath, romBytes, bootBytes); lErr != nil {
			_ = eng.Close(ctx)
			lastErr = lErr
			logFn("[sim-test] Firmware load failed: " + lErr.Error())
			continue
		}
		romBytes, bootBytes = nil, nil

		logFn(fmt.Sprintf("─── Running %s inside Lioslab Simulator (%s) ───", st, board.Name))
		hz := float64(eng.ClockHz())
		if hz <= 0 {
			hz = 16_000_000
		}
		slice := hz * 0.1 // 100ms virtual time per slice
		if slice > 12_000_000 {
			slice = 12_000_000
		}
		startWall := time.Now()
		for !unityDone && ctx.Err() == nil && time.Since(startWall) < 12*time.Second && eng.TimeUs(ctx) < 25_000_000 {
			if _, rErr := eng.Run(ctx, slice); rErr != nil {
				lastErr = rErr
				logFn("[sim-test] Halted: " + rErr.Error())
				break
			}
		}
		if lineBuf.Len() > 0 {
			flushLine(lineBuf.String())
			lineBuf.Reset()
		}
		_ = eng.Close(ctx)
		go rdebug.FreeOSMemory()

		if !unityDone {
			logFn("[sim-test] Timed out waiting for Unity UNITY_END() summary on UART0.")
		}
		if suiteFailed {
			lastErr = fmt.Errorf("test suite %s reported failures", st)
		}
	}
	return allOut.String(), lastErr
}

// CreateStarterTestFile generates test/test_basic/test_main.cpp and opens it in the editor.
func (a *App) CreateStarterTestFile() {
	if a.ProjectDir == "" {
		a.queueToast("No Project Open", "Open or create a PlatformIO project first.", true)
		return
	}
	fw := "arduino"
	if a.Config != nil {
		for _, e := range a.Config.Envs {
			if e.Name == a.ActiveEnv && e.Framework != "" {
				fw = e.Framework
				break
			}
		}
	}
	p, err := pio.CreateStarterTest(a.ProjectDir, fw)
	if err != nil {
		a.queueToast("Create Test Failed", err.Error(), true)
		return
	}
	a.ReloadWorkspace()
	a.ExpandedDirs["test"] = true
	a.ExpandedDirs["test/test_basic"] = true
	a.OpenFile(p)
	a.queueToast("Starter Test Ready", "Created test/test_basic/test_main.cpp — press ⌘T to run!", false)
}

// RunClean removes PlatformIO build outputs.
func (a *App) RunClean() {
	env := a.ActiveEnv
	dir := a.ProjectDir
	a.startPIOTask("clean", env, "Cleaning build", "Removing .pio artifacts…", true, func(ctx context.Context) (string, error) {
		args := []string{"run", "-t", "clean"}
		if env != "" {
			args = append(args, "-e", env)
		}
		return a.PIO.RunStreamingProgress(ctx, dir, args, a.handleStreamLine, a.handleStreamPartial)
	}, func(_ string, err error) {
		if err == nil {
			a.queueToast("Clean Complete", "Build directory cleared.", false)
		}
	})
}

// RunCompileDB generates compile_commands.json and restarts clangd for full embedded IntelliSense.
func (a *App) RunCompileDB() {
	env := a.ActiveEnv
	dir := a.ProjectDir
	a.clearSourceDiagnostics("compiler")
	a.startPIOTask("compiledb", env, "Indexing LSP (CompileDB)", "Generating compile_commands.json…", true, func(ctx context.Context) (string, error) {
		args := []string{"run", "-t", "compiledb"}
		if env != "" {
			args = append(args, "-e", env)
		}
		out, err := a.PIO.RunStreamingProgress(ctx, dir, args, a.handleStreamLine, a.handleStreamPartial)
		if err == nil {
			a.handleStreamLine("Sanitizing compile_commands.json for clangd cross-compiler headers…")
			_ = pio.SanitizeCompileDB(dir)
		}
		return out, err
	}, func(_ string, err error) {
		if err == nil {
			a.restartLSPAndSync(dir)
			a.queueToast("LSP Indexed", "compile_commands.json sanitized — autocomplete ready.", false)
		}
	})
}

func (a *App) restartLSPAndSync(dir string) {
	a.clearSourceDiagnostics("clangd")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = a.LSP.Start(ctx, dir)
	a.updateUI(func() {
		for _, tab := range a.Tabs {
			if lang.IsCCPP(tab.Path) {
				a.LSP.DidOpen(tab.Path, lang.LSPID(tab.Path), int(tab.Editor.Buffer.Version()), tab.Editor.Buffer.String())
			}
		}
	})
}

// --- Optional clangd C/C++ Language Server Installer ---

// OpenClangdSettings opens Settings directly on the Tools & LSP tab and refreshes clangd status.
func (a *App) OpenClangdSettings() {
	a.RecordingShortcutID = ""
	a.SettingsTab = 2
	a.SettingsOpen = true
	a.RefreshClangdStatusAsync()
}

// RefreshClangdStatusAsync probes system & managed clangd installations in the background (never downloads).
func (a *App) RefreshClangdStatusAsync() {
	customPath := a.Prefs.ClangdPath
	go func() {
		st := lsp.CheckClangdStatus(customPath)
		a.updateUI(func() {
			a.ClangdInstall.Status = st
		})
	}()
}

// InstallClangdAsync downloads and installs the official LLVM clangd binary for macOS, Linux, or Windows into lioside's managed tools dir.
func (a *App) InstallClangdAsync() {
	if a.ClangdInstall.Installing {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	a.ClangdInstall.Installing = true
	a.ClangdInstall.Stage = "Checking latest official LLVM clangd release…"
	a.ClangdInstall.DoneBytes = 0
	a.ClangdInstall.TotalBytes = 0
	a.ClangdInstall.Error = ""
	a.ClangdInstall.cancel = cancel

	projDir := a.ProjectDir
	go func() {
		defer cancel()
		binPath, err := lsp.InstallClangd(ctx, func(stage string, done, total int64) {
			a.updateUI(func() {
				a.ClangdInstall.Stage = stage
				a.ClangdInstall.DoneBytes = done
				a.ClangdInstall.TotalBytes = total
			})
		})
		if err != nil {
			a.updateUI(func() {
				a.ClangdInstall.Installing = false
				a.ClangdInstall.cancel = nil
				if ctx.Err() == context.Canceled {
					a.ClangdInstall.Stage = "Cancelled"
					a.ClangdInstall.Error = ""
				} else {
					a.ClangdInstall.Error = err.Error()
				}
			})
			if ctx.Err() != context.Canceled {
				a.queueToast("clangd Install Failed", err.Error(), true)
			}
			return
		}

		// Clear any stale custom path override so the newly installed managed clangd is active.
		st := lsp.CheckClangdStatus("")
		a.updateUI(func() {
			a.ClangdInstall.Installing = false
			a.ClangdInstall.cancel = nil
			a.ClangdInstall.Stage = ""
			a.ClangdInstall.Error = ""
			a.ClangdInstall.CustomPath = ""
			a.ClangdInstall.Status = st
			a.Prefs.ClangdPath = ""
			a.LSP.SetCustomPath("")
			a.SaveAppState()
		})

		if projDir != "" {
			a.restartLSPAndSync(projDir)
		}
		a.queueToast("clangd Installed", "C/C++ autocomplete & go-to-definition enabled ("+filepath.Base(binPath)+").", false)
	}()
}

// CancelClangdInstall aborts an in-progress optional clangd download.
func (a *App) CancelClangdInstall() {
	if a.ClangdInstall.cancel != nil {
		a.ClangdInstall.cancel()
	}
	a.CancelLioslabLogin()
}

// UninstallClangdAsync removes lioside's managed clangd binary and switches back to system clangd or built-in fallback.
func (a *App) UninstallClangdAsync() {
	if a.ClangdInstall.Installing {
		return
	}
	projDir := a.ProjectDir
	customPath := a.Prefs.ClangdPath
	go func() {
		if a.LSP != nil {
			a.LSP.Stop()
		}
		if err := lsp.UninstallManagedClangd(""); err != nil {
			a.updateUI(func() {
				a.ClangdInstall.Error = err.Error()
			})
			a.queueToast("Remove clangd Failed", err.Error(), true)
			return
		}
		st := lsp.CheckClangdStatus(customPath)
		a.updateUI(func() {
			a.ClangdInstall.Error = ""
			a.ClangdInstall.Status = st
		})
		if projDir != "" {
			a.restartLSPAndSync(projDir)
		}
		a.queueToast("Managed clangd Removed", "Reverted to system clangd or built-in fallback.", false)
	}()
}

// ApplyCustomClangdPath validates and saves a user-provided clangd binary path (or clears it when empty).
func (a *App) ApplyCustomClangdPath() {
	p := strings.TrimSpace(a.ClangdInstall.CustomPath)
	if p != "" {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			a.ClangdInstall.Error = "File not found: " + p
			return
		}
	}
	a.ClangdInstall.Error = ""
	a.ClangdInstall.CustomPath = p
	a.Prefs.ClangdPath = p
	a.LSP.SetCustomPath(p)
	a.SaveAppState()

	projDir := a.ProjectDir
	go func() {
		st := lsp.CheckClangdStatus(p)
		a.updateUI(func() {
			a.ClangdInstall.Status = st
		})
		if projDir != "" {
			a.restartLSPAndSync(projDir)
		}
		if p == "" {
			a.queueToast("clangd Path Cleared", "Using automatic clangd discovery.", false)
		} else {
			a.queueToast("clangd Path Applied", p, false)
		}
	}()
}

// RestartLSPAsync restarts clangd for the active workspace and re-syncs open C/C++ buffers.
func (a *App) RestartLSPAsync() {
	if a.ProjectDir == "" {
		a.RefreshClangdStatusAsync()
		return
	}
	dir := a.ProjectDir
	go func() {
		a.restartLSPAndSync(dir)
		a.queueToast("LSP Restarted", a.LSPStatus, false)
	}()
}

// --- Serial Monitor ---

// RefreshPorts rescans USB/UART devices natively and via PlatformIO CLI, always keeping Simulator (Lioslab) available.
func (a *App) RefreshPorts() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		ports := serial.DiscoverPorts(ctx, a.PIO)
		opts := make([]string, 0, len(ports)+2)
		opts = append(opts, "auto", SimPortLabel)
		devs := make([]pio.DeviceInfo, 0, len(ports))
		for _, p := range ports {
			opts = append(opts, p.Path)
			devs = append(devs, pio.DeviceInfo{Port: p.Path, Description: p.Description, HWID: p.HWID})
		}
		a.updateUI(func() {
			a.Ports = ports
			a.PortOptions = opts
			a.Devices = devs
			if a.SelectedPort == "auto" && len(ports) > 0 && ports[0].Preferred {
				a.SelectedPort = ports[0].Path
			}
		})
	}()
}

// ToggleSerial connects or disconnects the Serial Monitor (hardware USB or Lioslab Simulator virtual UART0).
func (a *App) ToggleSerial() {
	if a.SerialConnected {
		if !a.SerialSimMode {
			a.Serial.Disconnect()
		}
		a.SerialSimMode = false
		a.SerialConnected = false
		a.SerialStatus = "Disconnected"
		if a.Sim != nil {
			a.takeSimUARTChunk() // discard unread buffer while disconnected
			a.Sim.uartPartial = false
		}
		return
	}
	a.ConnectSerial()
}

// ConnectSerial opens the selected port at the selected baud speed (or attaches to Lioslab Simulator virtual UART0).
func (a *App) ConnectSerial() {
	a.ShowBottom = true
	a.BottomTab = BottomSerial
	port := a.SelectedPort
	baud := a.ActiveBaud()

	if a.IsSimulatorPort() {
		a.Serial.Disconnect()
		a.SerialSimMode = true
		a.SerialConnected = true
		a.SerialStatus = "Connected · Simulator UART0"
		if a.Sim != nil {
			a.Sim.uartPartial = false
		}
		a.SerialLines = append(a.SerialLines, serial.Line{
			Timestamp: time.Now(),
			Text:      "--- Connected to Lioslab Simulator virtual UART0 ---",
			Direction: "sys",
		})
		a.SerialScroll.Y = math.MaxFloat32
		if a.Sim != nil {
			if chunk := a.takeSimUARTChunk(); chunk != "" {
				a.appendSimUARTChunk(chunk)
			}
			if !a.Sim.Running && !a.Sim.Loading {
				a.StartSimulation()
			}
		}
		return
	}

	// Pre-flight Linux USB permission check before opening hardware serial port
	if serial.CanFixLinuxUSBPermissions() && port != "" && port != "auto" && serial.CheckPortPermission(port) {
		a.openUSBPermDialog(port, "serial", fmt.Sprintf("Permission denied opening %s for Serial Monitor.", port))
		return
	}

	a.SerialSimMode = false
	err := a.Serial.Connect(port, baud,
		func(line serial.Line) {
			a.updateUI(func() {
				if a.SerialPaused {
					return
				}
				a.SerialLines = append(a.SerialLines, line)
				if len(a.SerialLines) > 1500 {
					const keep = 1000
					copy(a.SerialLines, a.SerialLines[len(a.SerialLines)-keep:])
					clear(a.SerialLines[keep:])
					a.SerialLines = a.SerialLines[:keep]
				}
				a.SerialScroll.Y = math.MaxFloat32
			})
			a.Registry.Events().Emit(ext.EventSerialLine, map[string]any{"text": line.Text, "dir": line.Direction})
		},
		func(connected bool, status string) {
			a.updateUI(func() {
				a.SerialConnected = connected
				a.SerialStatus = status
			})
		},
	)
	if err != nil {
		if serial.CanFixLinuxUSBPermissions() && serial.IsPortPermissionError("", err) {
			a.openUSBPermDialog(port, "serial", err.Error())
			return
		}
		a.queueToast("Serial Connect Failed", err.Error(), true)
	}
}

// SelectedPortInfo returns metadata (including auto-detected USB hardware & Linux permission status)
// for the currently selected hardware port.
func (a *App) SelectedPortInfo() (serial.PortInfo, bool) {
	for _, p := range a.Ports {
		if p.Path == a.SelectedPort {
			return p, true
		}
	}
	return serial.PortInfo{}, false
}

func (a *App) openUSBPermDialog(port, action, reason string) {
	a.USBPermPort = port
	a.USBPermAction = action
	a.USBPermReason = reason
	a.USBPermError = ""
	a.USBPermFixing = false
	a.USBPermOpen = true
}

// EnableUpdater marks the MyGo native updater plugin as registered for this process.
func (a *App) EnableUpdater() {
	a.UpdaterActive = true
}

// SyncUpdaterState reads the latest MyGo updater preferences & available version into App state.
func (a *App) SyncUpdaterState() {
	if !a.UpdaterActive {
		return
	}
	avail := updater.AvailableVersion()
	autoCheck := updater.AutomaticChecks()
	autoDown := updater.AutomaticDownloads()
	apply := func() {
		a.UpdateAvailableVersion = avail
		a.UpdateAutoCheck = autoCheck
		a.UpdateAutoDownload = autoDown
	}
	if a.Win != nil {
		a.updateUI(apply)
	} else {
		apply()
	}
}

// CheckForUpdates opens MyGo's native Sparkle-style update window and checks for new releases.
func (a *App) CheckForUpdates() {
	if !a.UpdaterActive {
		a.queueToast("Updater Unavailable", "Auto-updater plugin is only active in full desktop builds.", false)
		return
	}
	updater.CheckForUpdates()
}

// SetUpdateAutoCheck updates MyGo's persisted automatic background update check preference.
func (a *App) SetUpdateAutoCheck(on bool) {
	a.UpdateAutoCheck = on
	if a.UpdaterActive {
		updater.SetAutomaticChecks(on)
	}
}

// SetUpdateAutoDownload updates MyGo's persisted automatic download/install preference.
func (a *App) SetUpdateAutoDownload(on bool) {
	a.UpdateAutoDownload = on
	if a.UpdaterActive {
		updater.SetAutomaticDownloads(on)
	}
}

// RunLinuxUSBPermFix installs udev rules via pkexec (native Polkit prompt), refreshes ports,
// and automatically retries the blocked Upload or Serial Connect action.
func (a *App) RunLinuxUSBPermFix() {
	if a.USBPermFixing {
		return
	}
	port := a.USBPermPort
	action := a.USBPermAction
	a.USBPermFixing = true
	a.USBPermError = ""

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, err := serial.FixLinuxUSBPermissions(ctx, port)
		a.updateUI(func() {
			a.USBPermFixing = false
			if err != nil {
				a.USBPermError = err.Error()
				return
			}
			a.USBPermOpen = false
			a.RefreshPorts()
			a.queueToast("USB Permissions Fixed", "Installed 99-lioside-udev.rules & granted immediate port access.", false)
			switch action {
			case "upload":
				a.RunUpload()
			case "serial":
				a.ConnectSerial()
			}
		})
	}()
}

// SendSerial transmits SerialInput with the configured line ending.
func (a *App) SendSerial() {
	txt := a.SerialInput
	ending := "\n"
	switch a.SerialLineEnding {
	case "CRLF (\\r\\n)":
		ending = "\r\n"
	case "CR (\\r)":
		ending = "\r"
	case "None":
		ending = ""
	}
	// Route directly to virtual UART0 when Serial Monitor is connected in Simulator mode.
	if a.SerialConnected && a.SerialSimMode {
		if a.Sim == nil || a.Sim.Bench == nil || a.Sim.Bench.Engine == nil {
			a.queueToast("Simulator Not Running", "Click Run in the Simulator first.", true)
			return
		}
		payload := []byte(txt + ending)
		ctx := context.Background()
		for _, ch := range payload {
			a.Sim.Bench.Engine.SendUartRX(ctx, 0, ch)
		}
		a.Sim.uartPartial = false
		a.SerialLines = append(a.SerialLines, serial.Line{
			Timestamp: time.Now(),
			Text:      "[sim] > " + txt,
			Direction: "tx",
		})
		a.SerialScroll.Y = math.MaxFloat32
		a.SerialInput = ""
		return
	}
	if !a.SerialConnected {
		a.queueToast("Serial Disconnected", "Click Connect in Serial Monitor first.", true)
		return
	}
	if err := a.Serial.Send(txt, ending); err != nil {
		a.queueToast("Serial Write Failed", err.Error(), true)
		return
	}
	a.SerialLines = append(a.SerialLines, serial.Line{
		Timestamp: time.Now(),
		Text:      "> " + txt,
		Direction: "tx",
	})
	a.SerialScroll.Y = math.MaxFloat32
	a.SerialInput = ""
}

// ResetBoard pulses hardware DTR/RTS (or resets the simulated MCU when in Simulator mode).
func (a *App) ResetBoard() {
	if a.SerialSimMode || a.IsSimulatorPort() {
		a.ResetSimulation()
		a.SerialLines = append(a.SerialLines, serial.Line{
			Timestamp: time.Now(),
			Text:      "--- Reset Lioslab Simulator MCU ---",
			Direction: "sys",
		})
		a.SerialScroll.Y = math.MaxFloat32
		return
	}
	if err := a.Serial.ResetBoard(); err != nil {
		a.queueToast("Reset Board", err.Error(), true)
		return
	}
	a.SerialLines = append(a.SerialLines, serial.Line{
		Timestamp: time.Now(),
		Text:      "--- Sent RTS/DTR hardware reset ---",
		Direction: "sys",
	})
}

// --- Debug Runner ---

// ToggleDebug starts or stops a PlatformIO GDB hardware debug session (or opens Simulator DWARF CPU debug mode).
func (a *App) ToggleDebug() {
	if a.IsSimulatorPort() && a.Sim != nil {
		a.OpenSimulator()
		a.Sim.InspectorTab = 1
		a.SyncSimBreakpoints()
		if a.Sim.Running {
			a.PauseSimulation()
		} else {
			a.StartSimulation()
		}
		return
	}
	if a.DebugRunning {
		a.Debug.Stop()
		a.DebugRunning = false
		a.DebugStatus = "Idle"
		return
	}
	a.ShowBottom = true
	a.BottomTab = BottomDebug
	err := a.Debug.Start(a.ProjectDir, a.ActiveEnv, a.allBreakpoints(),
		func(line string) {
			a.updateUI(func() {
				a.DebugLines = append(a.DebugLines, line)
				if len(a.DebugLines) > 1500 {
					const keep = 1000
					copy(a.DebugLines, a.DebugLines[len(a.DebugLines)-keep:])
					clear(a.DebugLines[keep:])
					a.DebugLines = a.DebugLines[:keep]
				}
				a.DebugScroll.Y = math.MaxFloat32
			})
		},
		func(running bool, status string) {
			a.updateUI(func() {
				a.DebugRunning = running
				a.DebugStatus = status
			})
		},
	)
	if err != nil {
		a.queueToast("Debug Error", err.Error(), true)
	}
}

// SendDebugCommand sends an interactive GDB command to the running debugger.
func (a *App) SendDebugCommand() {
	cmd := strings.TrimSpace(a.DebugInput)
	if cmd == "" {
		return
	}
	a.DebugLines = append(a.DebugLines, "(gdb) "+cmd)
	if err := a.Debug.Send(cmd); err != nil {
		a.DebugLines = append(a.DebugLines, "[error] "+err.Error())
	}
	a.DebugInput = ""
}

// --- PlatformIO Managers (Boards, Platforms, Libraries) ---

func (a *App) SearchBoardsAsync() {
	q := a.BoardQuery
	a.CatalogLoading = true
	a.CatalogStatus = "Searching boards…"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		boards, err := a.PIO.SearchBoards(ctx, q)
		a.updateUI(func() {
			a.CatalogLoading = false
			a.Boards = boards
			if err != nil {
				a.CatalogStatus = "Showing offline catalog (" + err.Error() + ")"
			} else {
				a.CatalogStatus = fmt.Sprintf("%d board(s)", len(boards))
			}
		})
	}()
}

func (a *App) AddBoardEnv(b pio.BoardInfo) {
	if a.ProjectDir == "" {
		a.NewProjBoard = b.ID
		a.NewProjOpen = true
		return
	}
	if slices.Contains(a.EnvNames, b.ID) {
		a.ActiveEnv = b.ID
		a.queueToast("Environment Active", fmt.Sprintf("[env:%s] already exists — switched to it.", b.ID), false)
		return
	}
	fw := "arduino"
	if len(b.Frameworks) > 0 {
		fw = b.Frameworks[0]
	}
	iniPath := filepath.Join(a.ProjectDir, "platformio.ini")
	err := pio.AppendEnv(iniPath, pio.EnvConfig{
		Name:         b.ID,
		Platform:     b.Platform,
		Board:        b.ID,
		Framework:    fw,
		MonitorSpeed: a.ActiveBaud(),
	})
	if err != nil {
		a.queueToast("Failed to Add Board", err.Error(), true)
		return
	}
	a.ReloadWorkspace()
	a.ActiveEnv = b.ID
	// Reload open platformio.ini buffer if currently open
	for _, tab := range a.Tabs {
		if filepath.Clean(tab.Path) == filepath.Clean(iniPath) {
			if data, err := os.ReadFile(iniPath); err == nil {
				tab.Editor.Buffer.Reset(string(data))
				tab.Original.Reset(string(data))
			}
		}
	}
	a.queueToast("Board Added", fmt.Sprintf("[env:%s] added to platformio.ini", b.ID), false)
}

func (a *App) RefreshPlatformsAsync() {
	a.CatalogLoading = true
	a.CatalogStatus = "Loading platforms…"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		plats, _ := a.PIO.ListPlatforms(ctx)
		a.updateUI(func() {
			a.CatalogLoading = false
			a.Platforms = plats
			a.CatalogStatus = fmt.Sprintf("%d platform(s)", len(plats))
		})
	}()
}

func (a *App) InstallPlatformAsync(name string) {
	a.startPIOTask("install-platform", name, "Installing platform "+name, "Fetching "+name+" & toolchains…", false, func(ctx context.Context) (string, error) {
		a.handleStreamLine("$ pio pkg install -g -p " + name)
		return a.PIO.RunStreamingProgress(ctx, "", []string{"pkg", "install", "-g", "-p", name}, a.handleStreamLine, a.handleStreamPartial)
	}, func(_ string, err error) {
		if err != nil {
			a.queueToast("Platform Install Failed", err.Error(), true)
		} else {
			a.queueToast("Platform Installed", name, false)
			a.RefreshPlatformsAsync()
		}
	})
}

func (a *App) UninstallPlatformAsync(name string) {
	a.startPIOTask("uninstall-platform", name, "Removing platform "+name, "Uninstalling "+name+"…", false, func(ctx context.Context) (string, error) {
		a.handleStreamLine("$ pio pkg uninstall -g -p " + name)
		return a.PIO.RunStreamingProgress(ctx, "", []string{"pkg", "uninstall", "-g", "-p", name}, a.handleStreamLine, a.handleStreamPartial)
	}, func(_ string, err error) {
		if err != nil {
			a.queueToast("Platform Remove Failed", err.Error(), true)
		} else {
			a.queueToast("Platform Removed", name, false)
			a.RefreshPlatformsAsync()
		}
	})
}

// OpenLibrariesQuick jumps directly to the Library Manager with the search input focused.
func (a *App) OpenLibrariesQuick() {
	a.ShowSidebar = true
	a.SidebarMode = SidebarPlatformIO
	a.PIOTab = PIOTabLibraries
	a.focusLibSearch = true
}

// OpenBoardsQuick jumps directly to the Board Manager with the search input focused.
func (a *App) OpenBoardsQuick() {
	a.ShowSidebar = true
	a.SidebarMode = SidebarPlatformIO
	a.PIOTab = PIOTabBoards
	a.focusBoardSearch = true
}

// ScheduleLibSearch debounces live typing in the Library Manager so results load automatically.
func (a *App) ScheduleLibSearch() {
	q := strings.TrimSpace(a.LibQuery)
	if q == a.lastLibQuery {
		return
	}
	a.lastLibQuery = q
	a.libSearchGen++
	gen := a.libSearchGen

	if q == "" {
		a.Libraries = pio.PopularLibraries()
		a.CatalogLoading = false
		a.CatalogStatus = ""
		return
	}
	go func(myGen uint64) {
		time.Sleep(320 * time.Millisecond)
		a.updateUI(func() {
			if a.libSearchGen == myGen {
				a.SearchLibrariesAsync()
			}
		})
	}(gen)
}

func (a *App) SearchLibrariesAsync() {
	q := a.LibQuery
	a.CatalogLoading = true
	a.CatalogStatus = "Searching registry…"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		libs, err := a.PIO.SearchLibraries(ctx, q)
		a.updateUI(func() {
			a.CatalogLoading = false
			a.Libraries = libs
			if err != nil {
				a.CatalogStatus = "Offline catalog (" + err.Error() + ")"
			} else {
				a.CatalogStatus = fmt.Sprintf("%d library result(s)", len(libs))
			}
		})
	}()
}

func (a *App) InstallLibraryAsync(lib pio.LibraryInfo) {
	spec := lib.Spec()
	dir := a.ProjectDir
	env := a.ActiveEnv

	if dir != "" {
		iniPath := filepath.Join(dir, "platformio.ini")
		if err := pio.AddLibDep(iniPath, env, spec); err == nil {
			a.ReloadWorkspace()
			for _, tab := range a.Tabs {
				if filepath.Clean(tab.Path) == filepath.Clean(iniPath) {
					if data, err := os.ReadFile(iniPath); err == nil {
						tab.Editor.Buffer.Reset(string(data))
						tab.Original.Reset(string(data))
					}
				}
			}
		}
	}

	args := []string{"pkg", "install", "-l", spec}
	if dir == "" {
		args = []string{"pkg", "install", "-g", "-l", spec}
	} else if env != "" {
		args = append(args, "-e", env)
	}
	a.startPIOTask("install-library", spec, "Installing "+lib.Name, "Downloading "+spec+"…", false, func(ctx context.Context) (string, error) {
		a.handleStreamLine("$ pio " + strings.Join(args, " "))
		out, err := a.PIO.RunStreamingProgress(ctx, dir, args, a.handleStreamLine, a.handleStreamPartial)
		if err == nil && dir != "" {
			// Auto-scaffold include/lv_conf.h & build_flags when LVGL is installed!
			if strings.Contains(strings.ToLower(spec), "lvgl") {
				if created, _ := pio.EnsureLVGLConfig(dir, env); created {
					a.handleStreamLine("Auto-configured include/lv_conf.h + -DLV_CONF_INCLUDE_SIMPLE for LVGL")
				}
			}
			// Refresh compile_commands.json and clangd so the new library's headers autocomplete immediately.
			cdbArgs := []string{"run", "-t", "compiledb"}
			if env != "" {
				cdbArgs = append(cdbArgs, "-e", env)
			}
			a.handleStreamLine("Refreshing clangd index for " + lib.Name + "…")
			_, _ = a.PIO.RunStreamingProgress(ctx, dir, cdbArgs, a.handleStreamLine, a.handleStreamPartial)
			_ = pio.SanitizeCompileDB(dir)
		}
		return out, err
	}, func(_ string, err error) {
		if err != nil {
			a.queueToast("Library Install Failed", err.Error(), true)
		} else {
			a.updateUI(func() { a.ReloadWorkspace() })
			if dir != "" {
				go a.restartLSPAndSync(dir)
			}
			a.queueToast("Library Installed", spec+" — headers indexed for autocomplete.", false)
		}
	})
}

func (a *App) UninstallLibraryAsync(lib pio.LibraryInfo) {
	spec := lib.Spec()
	dir := a.ProjectDir
	env := a.ActiveEnv

	if dir != "" {
		iniPath := filepath.Join(dir, "platformio.ini")
		if err := pio.RemoveLibDep(iniPath, env, spec, lib.Name); err == nil {
			a.ReloadWorkspace()
			for _, tab := range a.Tabs {
				if filepath.Clean(tab.Path) == filepath.Clean(iniPath) {
					if data, err := os.ReadFile(iniPath); err == nil {
						tab.Editor.Buffer.Reset(string(data))
						tab.Original.Reset(string(data))
					}
				}
			}
		}
	}

	args := []string{"pkg", "uninstall", "-l", spec}
	if dir == "" {
		args = []string{"pkg", "uninstall", "-g", "-l", spec}
	} else if env != "" {
		args = append(args, "-e", env)
	}
	a.startPIOTask("uninstall-library", spec, "Removing "+lib.Name, "Uninstalling "+spec+"…", false, func(ctx context.Context) (string, error) {
		a.handleStreamLine("$ pio " + strings.Join(args, " "))
		out, err := a.PIO.RunStreamingProgress(ctx, dir, args, a.handleStreamLine, a.handleStreamPartial)
		if dir != "" {
			cdbArgs := []string{"run", "-t", "compiledb"}
			if env != "" {
				cdbArgs = append(cdbArgs, "-e", env)
			}
			_, _ = a.PIO.RunStreamingProgress(ctx, dir, cdbArgs, a.handleStreamLine, a.handleStreamPartial)
			_ = pio.SanitizeCompileDB(dir)
		}
		return out, err
	}, func(_ string, err error) {
		a.updateUI(func() { a.ReloadWorkspace() })
		if dir != "" {
			go a.restartLSPAndSync(dir)
		}
		if err != nil {
			a.queueToast("Library Removed from Config", spec+" removed from platformio.ini.", false)
		} else {
			a.queueToast("Library Uninstalled", spec, false)
		}
	})
}

// CreateProjectFromModal creates a new embedded project and runs the full 4-step provisioning
// pipeline (scaffold -> download platform/compiler/framework -> compiledb -> clangd LSP index)
// with live percentage & package progress.
func (a *App) CreateProjectFromModal() {
	if a.BuildRunning {
		a.queueToast("Task Already Running", "Wait for \""+a.Activity.Title+"\" or click Stop first.", true)
		return
	}
	baud, _ := strconv.Atoi(a.NewProjBaud)
	if baud <= 0 {
		baud = 115200
	}
	board := strings.TrimSpace(a.NewProjBoard)
	if board == "" {
		board = "esp32dev"
	}
	platform := pio.InferPlatformForBoard(board)
	opts := pio.CreateProjectOptions{
		Name:         strings.TrimSpace(a.NewProjName),
		ParentDir:    strings.TrimSpace(a.NewProjParent),
		Board:        board,
		Platform:     platform,
		Framework:    a.NewProjFramework,
		Template:     a.NewProjTemplate,
		MonitorSpeed: baud,
	}
	if opts.Name == "" {
		a.queueToast("Project Name Required", "Please enter a name for the project.", true)
		return
	}

	a.NewProjOpen = false
	a.Setup = ProjectSetupState{
		ModalOpen:   true,
		Running:     true,
		ProjectName: opts.Name,
		Board:       board,
		Platform:    platform,
		Framework:   opts.Framework,
		Progress:    -1,
		Steps: [4]SetupStep{
			{Title: "Create project files", Detail: "platformio.ini, src/main, .clangd", Status: StepRunning},
			{Title: "Install platform, compiler & framework", Detail: platform + " (" + board + ")", Status: StepPending},
			{Title: "Generate compile_commands.json", Detail: "Extract exact compiler & SDK include paths", Status: StepPending},
			{Title: "Start clangd & index headers", Detail: "Enable autocomplete, hover & diagnostics", Status: StepPending},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.beginActivity("create-project", board, "Setting up "+opts.Name, "Creating project files…", cancel)
	a.ShowBottom = true
	a.BottomTab = BottomOutput
	a.OutputLines = append(a.OutputLines, fmt.Sprintf("─── Provisioning %s (%s · %s) ───", opts.Name, board, platform))
	a.OutputScroll.Y = math.MaxFloat32

	go a.runProjectProvisioning(ctx, opts, "")
}

// RetryProjectSetup resumes provisioning (Steps 2-4) on the project currently in Setup state.
func (a *App) RetryProjectSetup() {
	if a.BuildRunning || a.Setup.ProjectDir == "" {
		return
	}
	dir := a.Setup.ProjectDir
	board := a.Setup.Board
	platform := a.Setup.Platform
	a.Setup.Running = true
	a.Setup.Done = false
	a.Setup.Failed = false
	a.Setup.ErrMsg = ""
	a.Setup.Progress = -1
	a.Setup.Steps[0].Status = StepDone
	a.Setup.Steps[1].Status = StepPending
	a.Setup.Steps[2].Status = StepPending
	a.Setup.Steps[3].Status = StepPending

	ctx, cancel := context.WithCancel(context.Background())
	a.beginActivity("create-project", board, "Setting up "+a.Setup.ProjectName, "Retrying dependency install…", cancel)
	go a.runProjectProvisioning(ctx, pio.CreateProjectOptions{
		Name:      a.Setup.ProjectName,
		Board:     board,
		Platform:  platform,
		Framework: a.Setup.Framework,
	}, dir)
}

func (a *App) runProjectProvisioning(ctx context.Context, opts pio.CreateProjectOptions, existingDir string) {
	failStep := func(stepIdx int, err error) {
		msg := err.Error()
		a.updateUI(func() {
			a.Setup.Steps[stepIdx].Status = StepFailed
			a.Setup.Steps[stepIdx].Detail = msg
			a.Setup.Running = false
			a.Setup.Failed = true
			a.Setup.ErrMsg = msg
			a.endActivity("Setup failed")
			a.OutputLines = append(a.OutputLines, "[FAILED] "+msg)
			a.OutputScroll.Y = math.MaxFloat32
		})
		a.queueToast("Project Setup Incomplete", msg, true)
	}

	// Step 1: Scaffold files (skipped if retrying on existingDir)
	projectDir := existingDir
	if projectDir == "" {
		var err error
		projectDir, err = a.PIO.CreateProject(ctx, opts, a.handleStreamLine)
		if err != nil {
			failStep(0, err)
			return
		}
		a.updateUI(func() {
			a.Setup.ProjectDir = projectDir
			a.Setup.Steps[0].Status = StepDone
			a.OpenProject(projectDir)
			a.Setup.Env = a.ActiveEnv
		})
		a.Registry.Events().Emit(ext.EventProjectCreated, map[string]any{"dir": projectDir, "board": opts.Board})
	}

	env := a.ActiveEnv
	if env == "" {
		env = a.Setup.Env
	}

	// If PlatformIO CLI is unavailable, finish cleanly after scaffold
	if !a.PIO.Available() {
		a.updateUI(func() {
			a.Setup.Steps[1].Status = StepFailed
			a.Setup.Steps[1].Detail = "PlatformIO CLI not found"
			a.Setup.Running = false
			a.Setup.Failed = true
			a.Setup.ErrMsg = "Project files created, but PlatformIO CLI (pio) was not found."
			a.endActivity("Project created (no PIO)")
		})
		return
	}

	// Step 2: Download platform, compiler toolchain & framework SDK
	a.updateUI(func() {
		a.Setup.Steps[1].Status = StepRunning
		a.Setup.CurrentAction = "Resolving"
		a.Setup.CurrentPkg = opts.Platform + " toolchain & SDK"
		a.Setup.Progress = -1
		a.Activity.Title = "Installing " + opts.Platform
		a.Activity.Detail = "Resolving compiler & framework packages…"
		a.Activity.Progress = -1
	})
	pkgArgs := []string{"pkg", "install", "-d", projectDir}
	if env != "" {
		pkgArgs = append(pkgArgs, "-e", env)
	}
	a.handleStreamLine("$ pio " + strings.Join(pkgArgs, " "))
	if _, err := a.PIO.RunStreamingProgress(ctx, projectDir, pkgArgs, a.handleStreamLine, a.handleStreamPartial); err != nil {
		failStep(1, err)
		return
	}
	a.updateUI(func() {
		a.Setup.Steps[1].Status = StepDone
		if n := len(a.Setup.InstalledPkgs); n > 0 {
			a.Setup.Steps[1].Detail = fmt.Sprintf("%d package(s) installed", n)
		} else {
			a.Setup.Steps[1].Detail = "Platform, compiler & framework up to date"
		}
	})
	a.RefreshPlatformsAsync()

	// Step 3: Generate compile_commands.json for clangd
	a.updateUI(func() {
		a.Setup.Steps[2].Status = StepRunning
		a.Setup.CurrentAction = "Generating"
		a.Setup.CurrentPkg = "compile_commands.json"
		a.Setup.Progress = -1
		a.Activity.Title = "Indexing " + opts.Name
		a.Activity.Detail = "Generating compile_commands.json…"
		a.Activity.Progress = -1
	})
	_ = pio.EnsureClangdConfig(projectDir)
	cdbArgs := []string{"run", "-t", "compiledb"}
	if env != "" {
		cdbArgs = append(cdbArgs, "-e", env)
	}
	a.handleStreamLine("$ pio " + strings.Join(cdbArgs, " "))
	if _, err := a.PIO.RunStreamingProgress(ctx, projectDir, cdbArgs, a.handleStreamLine, a.handleStreamPartial); err != nil {
		failStep(2, err)
		return
	}
	a.handleStreamLine("Sanitizing compile_commands.json for clangd…")
	_ = pio.SanitizeCompileDB(projectDir)
	a.updateUI(func() {
		a.Setup.Steps[2].Status = StepDone
		a.Setup.Steps[2].Detail = "compile_commands.json ready"
	})

	// Step 4: Restart clangd with full include paths and sync open buffers
	a.updateUI(func() {
		a.Setup.Steps[3].Status = StepRunning
		a.Setup.CurrentAction = "Indexing"
		a.Setup.CurrentPkg = "clangd language server"
		a.Setup.Progress = -1
		a.Activity.Detail = "Starting clangd IntelliSense…"
	})
	a.restartLSPAndSync(projectDir)

	a.updateUI(func() {
		a.Setup.Steps[3].Status = StepDone
		a.Setup.Steps[3].Detail = a.LSPStatus
		a.Setup.Running = false
		a.Setup.Done = true
		a.Setup.Progress = 1.0
		a.Setup.CurrentPkg = ""
		a.Setup.CurrentAction = "Ready"
		a.endActivity(opts.Name + " ready")
		a.OutputLines = append(a.OutputLines, "[OK] Project "+opts.Name+" is ready — compiler, framework & autocomplete active!")
		a.OutputScroll.Y = math.MaxFloat32
	})
	a.queueToast("Project Ready!", opts.Name+" ("+opts.Board+") — compiler & autocomplete active.", false)
}

// PromptNewFileIn opens the New File modal pre-scoped to dirRel (or workspace root).
func (a *App) PromptNewFileIn(dirRel string) {
	if a.ProjectDir == "" {
		return
	}
	dirRel = strings.Trim(filepath.ToSlash(strings.TrimSpace(dirRel)), "/")
	if dirRel == "" || dirRel == "." {
		a.NewFileName = ""
	} else {
		a.NewFileName = dirRel + "/"
	}
	a.NewFileOpen = true
}

// PromptNewFolderIn opens the New Folder modal pre-scoped to dirRel (or workspace root).
func (a *App) PromptNewFolderIn(dirRel string) {
	if a.ProjectDir == "" {
		return
	}
	dirRel = strings.Trim(filepath.ToSlash(strings.TrimSpace(dirRel)), "/")
	if dirRel == "" || dirRel == "." {
		a.NewFolderName = ""
	} else {
		a.NewFolderName = dirRel + "/"
	}
	a.NewFolderOpen = true
}

func (a *App) resolveInsideProject(rel string) (string, bool) {
	if a.ProjectDir == "" {
		return "", false
	}
	root := filepath.Clean(a.ProjectDir)
	target := filepath.Clean(filepath.Join(root, filepath.FromSlash(strings.TrimSpace(rel))))
	if target == root || !strings.HasPrefix(target, root+string(filepath.Separator)) {
		return "", false
	}
	return target, true
}

// CreateFileFromModal creates a new source/header file inside the active workspace.
func (a *App) CreateFileFromModal() {
	name := strings.TrimSpace(a.NewFileName)
	if name == "" || a.ProjectDir == "" {
		a.NewFileOpen = false
		return
	}
	if strings.HasSuffix(name, "/") || strings.HasSuffix(name, "\\") {
		a.queueToast("Invalid File Name", "Enter a file name after the folder path.", true)
		return
	}
	target, ok := a.resolveInsideProject(name)
	if !ok {
		a.queueToast("Invalid File Path", "Path must stay inside the workspace folder.", true)
		return
	}
	if st, err := os.Stat(target); err == nil && st.IsDir() {
		a.queueToast("Path Is a Folder", shortRelPath(a.ProjectDir, target)+" is an existing folder.", true)
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		a.queueToast("Create File Failed", err.Error(), true)
		return
	}
	if _, err := os.Stat(target); os.IsNotExist(err) {
		if err := os.WriteFile(target, []byte(""), 0o644); err != nil {
			a.queueToast("Create File Failed", err.Error(), true)
			return
		}
	}
	a.NewFileOpen = false
	a.NewFileName = ""
	a.expandAncestors(target)
	a.ReloadWorkspace()
	a.OpenFile(target)
}

// CreateFolderFromModal creates a new directory inside the active workspace.
func (a *App) CreateFolderFromModal() {
	name := strings.TrimSpace(a.NewFolderName)
	if name == "" || a.ProjectDir == "" {
		a.NewFolderOpen = false
		return
	}
	target, ok := a.resolveInsideProject(name)
	if !ok {
		a.queueToast("Invalid Folder Path", "Path must stay inside the workspace folder.", true)
		return
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		a.queueToast("Create Folder Failed", err.Error(), true)
		return
	}
	a.NewFolderOpen = false
	a.NewFolderName = ""
	a.expandAncestors(target)
	if rel, err := filepath.Rel(a.ProjectDir, target); err == nil {
		a.ExpandedDirs[rel] = true
	}
	a.ReloadWorkspace()
	a.queueToast("Folder Created", shortRelPath(a.ProjectDir, target), false)
}

// PromptRename opens the Rename dialog for a file or folder.
func (a *App) PromptRename(path string, isDir bool) {
	a.RenameTargetPath = filepath.Clean(path)
	a.RenameIsDir = isDir
	a.RenameNewName = shortRelPath(a.ProjectDir, path)
	a.RenameOpen = true
}

// RenameFromModal renames/moves a file or folder and updates open tabs, syntax, and LSP.
func (a *App) RenameFromModal() {
	oldPath := filepath.Clean(a.RenameTargetPath)
	newRel := strings.TrimSpace(a.RenameNewName)
	if oldPath == "" || newRel == "" || a.ProjectDir == "" {
		a.RenameOpen = false
		return
	}
	newPath, ok := a.resolveInsideProject(newRel)
	if !ok {
		a.queueToast("Invalid Path", "Destination must stay inside the workspace folder.", true)
		return
	}
	if newPath == oldPath {
		a.RenameOpen = false
		return
	}
	if newInfo, err := os.Stat(newPath); err == nil {
		oldInfo, oldErr := os.Stat(oldPath)
		if oldErr != nil || !os.SameFile(oldInfo, newInfo) {
			a.queueToast("Already Exists", shortRelPath(a.ProjectDir, newPath)+" already exists.", true)
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		a.queueToast("Rename Failed", err.Error(), true)
		return
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		a.queueToast("Rename Failed", err.Error(), true)
		return
	}

	// Update any open tabs affected by file or folder rename
	sep := string(filepath.Separator)
	for _, tab := range a.Tabs {
		prevPath := tab.Path
		var updated string
		if prevPath == oldPath {
			updated = newPath
		} else if a.RenameIsDir && strings.HasPrefix(prevPath, oldPath+sep) {
			updated = newPath + strings.TrimPrefix(prevPath, oldPath)
		}
		if updated != "" {
			if a.ActiveTab == prevPath {
				a.ActiveTab = updated
			}
			if a.SelectedFile == prevPath {
				a.SelectedFile = updated
			}
			a.PublishDiagnostics("clangd", prevPath, nil)
			a.PublishDiagnostics("compiler", prevPath, nil)
			a.PublishDiagnostics("local", prevPath, nil)
			a.PublishDiagnostics("extensions", prevPath, nil)
			tab.Path = updated
			tab.Name = filepath.Base(updated)
			tab.RelPath = shortRelPath(a.ProjectDir, updated)
			l := lang.LanguageForFile(updated, tab.Editor.Buffer.String())
			tab.Editor.Buffer.SetLanguage(l)
			tab.Original.SetLanguage(l)
			a.runBufferDiagnostics(tab)
			if lang.IsCCPP(updated) && a.LSP.Ready() {
				a.LSP.DidOpen(updated, lang.LSPID(updated), int(tab.Editor.Buffer.Version()), tab.Editor.Buffer.String())
			}
		}
	}

	a.RenameOpen = false
	a.expandAncestors(newPath)
	a.ReloadWorkspace()
	a.SaveAppState()
	a.queueToast("Renamed", shortRelPath(a.ProjectDir, newPath), false)
}

// DuplicateFile copies a file beside itself as <name>_copy<ext> and opens it.
func (a *App) DuplicateFile(srcPath string) {
	srcPath = filepath.Clean(srcPath)
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		a.queueToast("Duplicate Failed", err.Error(), true)
		return
	}
	dir := filepath.Dir(srcPath)
	extName := filepath.Ext(srcPath)
	stem := strings.TrimSuffix(filepath.Base(srcPath), extName)
	dest := filepath.Join(dir, stem+"_copy"+extName)
	for i := 2; i < 100; i++ {
		if _, err := os.Stat(dest); os.IsNotExist(err) {
			break
		}
		dest = filepath.Join(dir, fmt.Sprintf("%s_copy%d%s", stem, i, extName))
	}
	if err := os.WriteFile(dest, raw, 0o644); err != nil {
		a.queueToast("Duplicate Failed", err.Error(), true)
		return
	}
	a.ReloadWorkspace()
	a.OpenFile(dest)
	a.queueToast("Duplicated", shortRelPath(a.ProjectDir, dest), false)
}

// PromptDelete opens the delete confirmation dialog for a file or folder.
func (a *App) PromptDelete(path string, isDir bool) {
	a.DeleteTargetPath = filepath.Clean(path)
	a.DeleteIsDir = isDir
	a.DeleteOpen = true
}

// ConfirmDelete deletes the confirmed file or folder and closes any affected open tabs.
func (a *App) ConfirmDelete() {
	target := filepath.Clean(a.DeleteTargetPath)
	a.DeleteOpen = false
	if target == "" || a.ProjectDir == "" {
		return
	}
	root := filepath.Clean(a.ProjectDir)
	if target == root || !strings.HasPrefix(target, root+string(filepath.Separator)) {
		a.queueToast("Delete Blocked", "Cannot delete workspace root or external path.", true)
		return
	}
	if err := os.RemoveAll(target); err != nil {
		a.queueToast("Delete Failed", err.Error(), true)
		return
	}

	// Close affected tabs and drop diagnostics for deleted files
	sep := string(filepath.Separator)
	var toClose []string
	for _, tab := range a.Tabs {
		if tab.Path == target || strings.HasPrefix(tab.Path, target+sep) {
			toClose = append(toClose, tab.Path)
		}
	}
	for _, p := range toClose {
		a.CloseTab(p)
		a.PublishDiagnostics("clangd", p, nil)
		a.PublishDiagnostics("compiler", p, nil)
		a.PublishDiagnostics("local", p, nil)
		a.PublishDiagnostics("extensions", p, nil)
	}

	a.ReloadWorkspace()
	a.SaveAppState()
	a.queueToast("Deleted", shortRelPath(a.ProjectDir, target), false)
}

// CopyRelPath copies a file or folder's workspace-relative path to the system clipboard.
func (a *App) CopyRelPath(path string) {
	rel := shortRelPath(a.ProjectDir, path)
	mygo.Clipboard.WriteText(rel)
	a.queueToast("Copied Path", rel, false)
}

// openExternalURL opens an http/https URL in the system default browser asynchronously.
func openExternalURL(u string) {
	u = strings.TrimSpace(u)
	if u == "" {
		return
	}
	go func() {
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", u)
		case "linux":
			cmd = exec.Command("xdg-open", u)
		case "windows":
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
		default:
			return
		}
		procutil.HideWindow(cmd)
		_ = cmd.Start()
	}()
}

// RevealInFileManager opens Finder / system file manager highlighting path.
func (a *App) RevealInFileManager(path string) {
	clean := filepath.Clean(path)
	go func() {
		switch runtime.GOOS {
		case "darwin":
			_ = exec.Command("open", "-R", clean).Run()
		case "linux":
			dir := clean
			if st, err := os.Stat(clean); err == nil && !st.IsDir() {
				dir = filepath.Dir(clean)
			}
			_ = exec.Command("xdg-open", dir).Run()
		case "windows":
			cmd := exec.Command("explorer", "/select,"+clean)
			procutil.HideWindow(cmd)
			_ = cmd.Start()
		}
	}()
}

func (a *App) expandAncestors(absPath string) {
	if a.ProjectDir == "" {
		return
	}
	rel, err := filepath.Rel(a.ProjectDir, filepath.Dir(absPath))
	if err != nil || rel == "." {
		return
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := ""
	for _, p := range parts {
		if cur == "" {
			cur = p
		} else {
			cur = cur + "/" + p
		}
		a.ExpandedDirs[cur] = true
	}
}

func wordAtOffset(b *editor.Buffer, off int) (string, int, int) {
	if b == nil || b.Len() == 0 {
		return "", 0, 0
	}
	if off < 0 {
		off = 0
	}
	if off > b.Len() {
		off = b.Len()
	}
	p := b.Pos(off)
	line := b.Line(p.Line)
	isWord := func(r byte) bool {
		return r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
	}
	a, z := p.Col, p.Col
	for a > 0 && isWord(line[a-1]) {
		a--
	}
	for z < len(line) && isWord(line[z]) {
		z++
	}
	start := off - (p.Col - a)
	return line[a:z], start, start + (z - a)
}

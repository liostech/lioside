package ide

import (
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/liostech/lioside/internal/serial"
	"github.com/liostech/lioside/internal/sim"
	"github.com/liostech/lioside/internal/sim3d"
)

// SimPortLabel is the virtual port name exposed in the IDE Port & Serial Monitor dropdowns.
const SimPortLabel = "Simulator (Lioslab)"

// Simulator layout modes (switchable in 1 click from the Simulator toolbar).
const (
	SimLayoutDock = iota // Bottom dock tab below code editor
	SimLayoutSide        // Side-by-Side: Code Editor (+ Serial/Output) on left | 2D Simulator on right
	SimLayoutFull        // Dedicated full-workspace 2D Simulator page
)

// IsSimulatorPort reports whether the user selected the virtual Lioslab Simulator port.
func (a *App) IsSimulatorPort() bool {
	return a.SelectedPort == SimPortLabel
}

// SimState manages the Lioslab Rust->WASM 2D Workbench Simulator inside lioside.
type SimState struct {
	mu               sync.Mutex
	Cache            *sim.AssetCache
	Bench            *sim.Bench
	Running          bool
	Loading          bool
	Status           string
	FirmwarePath     string
	FirmwareMtime    time.Time
	SpeedLabel       string // "0.5x", "1x", "2x", "Max"
	VirtualTimeUs    float64
	SelectedPart     string
	SelectedBoard    bool
	SelectionMode    string // "", "info", "config" (Lioslab web floating pill & expandable popover)
	AddModalOpen     bool
	PinoutModalOpen  bool
	PinoutFilter     string
	PartSearch       string
	PartCategory     string
	PartGrid         ui.GridState
	partFilterKey    string
	BoardPickerOpen  bool
	BoardSearch      string
	BoardScroll      ui.ScrollState
	focusBoardPicker bool
	CPUPopoverOpen   bool
	ToolsPopoverOpen bool
	NetPopoverOpen   bool
	BTPopoverOpen    bool
	AudioPopoverOpen bool
	CamPopoverOpen   bool
	SDPopoverOpen    bool
	ShowLogicStrip   bool // toggled from toolbar (default false so canvas gets maximum room)
	ShowLevels       bool // voltage-colored wires toggle (matching Lioslab web showLevels)
	InspectorTab     int  // kept for backwards state compatibility

	// Virtual Wi-Fi, Bluetooth, Audio, Camera & SD Card popover form state
	WifiSSID         string
	WifiPassword     string
	WifiAPPassword   string
	WifiBridgeHost   bool
	NetHTTPMethod    string
	NetHTTPPath      string
	NetHTTPPort      string
	NetHTTPBody      string
	NetUDPPort       string
	NetUDPPayload    string
	NetEspNowPayload string
	NetEspNowEcho    bool
	NetFwdHostPort   string
	NetFwdBoardPort  string
	NetFwdLANExpose  bool
	BTWritePayload   string
	AudioMicFreq     string
	AudioVol         float64
	CamPatternShift  int
	camPreviewBmp    *ui.Bitmap
	camPreviewSrc    *image.RGBA

	// Layout & 2D Viewport Zoom/Pan state
	Layout     int     // SimLayoutDock, SimLayoutSide, SimLayoutFull
	SplitWidth float32 // Editor pane width in SimLayoutSide
	Zoom       float32 // 0.35 .. 3.0 (default 1.0)
	PanX       float32
	PanY       float32
	Panning    bool

	// Optional 3D Studio (lazy-loaded WebView + localhost SSE bridge; 0 MB when SimView2D)
	ViewMode      int // SimView2D (default), SimViewSplit, SimView3D
	View3DServer  *sim3d.Server
	View3DWebView *mygo.WebView
	View3DURL     string
	View3DError   string
	Scene3D       *sim3d.SceneData

	// Direct 2D canvas interaction state (drag-and-drop, orthogonal wire segment/waypoint dragging & manual bends)
	HoverTerminal        string
	WiringFrom           string
	WiringVia            []sim.Pt
	WiringFlip           bool
	NextWireColorIdx     int
	DraggingPart         string
	DraggingWire         int      // >= 0 while sliding a wire segment 90°
	DraggingWireSeg      int      // segment index being dragged
	DraggingWireAxis     string   // "h" or "v"
	DraggingWireBase     []sim.Pt // polyline snapshot at drag start
	DraggingWaypointWire int      // >= 0 while dragging a waypoint handle
	DraggingWaypointIdx  int      // index into w.Via
	DragMoved            bool
	WasPressed           bool
	MouseX               float32
	MouseY               float32
	MouseInside          bool
	SelectedWire         int
	HoverWire            int
	HoverWireSeg         int
	HoverWireAxis        string
	HoverWaypointIdx     int
	WireColor            string // optional chosen color from sim.WirePalette
	LastCanvasW          float32
	LastCanvasH          float32
	DraggingBoard        bool
	ActiveBoardBtn       string
	TouchingScreen       bool
	lastLockToastAt      time.Time

	// DWARF source-line breakpoints & live CPU registers
	LineMap   *sim.LineMap
	Registers []sim.RegValue
	SyncedBPs int

	// Live GPU display bitmaps (updated lazily when peripheral Dirty == true)
	oledRGBA *image.RGBA
	oledBmp  *ui.Bitmap
	tftBmp   *ui.Bitmap

	// Native MyGo 60 FPS GPU paint-only state, Retina static Canvas cache & cached wire routes
	lastAnimTime    time.Time
	animState       map[string]float32
	wireCacheKey    string
	cachedWires     [][]sim.Pt
	staticCanvas    *ui.Canvas
	staticCanvasKey string

	// Virtual UART chunk buffer -> flushed every 16.7ms frame into Serial Monitor (supports partial lines without \n!)
	uartBuf     strings.Builder
	uartPartial bool

	cancelLoop context.CancelFunc
}

func (s *SimState) virtualTimeUs() float64 {
	s.mu.Lock()
	v := s.VirtualTimeUs
	s.mu.Unlock()
	return v
}

func (s *SimState) setVirtualTimeUs(v float64) {
	s.mu.Lock()
	s.VirtualTimeUs = v
	s.mu.Unlock()
}

func newSimState() *SimState {
	d := sim.DefaultDiagram("uno")
	b := sim.NewBench(d)
	return &SimState{
		Cache:                sim.DefaultCache(),
		Bench:                b,
		Status:               "Idle — click Run to simulate built firmware",
		SpeedLabel:           "1x",
		SelectedWire:         -1,
		HoverWire:            -1,
		HoverWireSeg:         -1,
		HoverWaypointIdx:     -1,
		DraggingWire:         -1,
		DraggingWireSeg:      -1,
		DraggingWaypointWire: -1,
		DraggingWaypointIdx:  -1,
		Layout:               SimLayoutDock,
		SplitWidth:           540,
		Zoom:                 1.0,
		WifiSSID:             "lioslab-wpa",
		WifiPassword:         "lioslab123",
		WifiAPPassword:       "12345678",
		WifiBridgeHost:       true,
		NetHTTPMethod:        "GET",
		NetHTTPPath:          "/",
		NetHTTPPort:          "80",
		NetUDPPort:           "1234",
		NetUDPPayload:        "hello",
		NetFwdHostPort:       "8080",
		NetFwdBoardPort:      "80",
		NetFwdLANExpose:      true,
		BTWritePayload:       "ping",
		AudioMicFreq:         "440",
		AudioVol:             80,
	}
}

func (s *SimState) clearSelection() {
	s.SelectedPart = ""
	s.SelectedWire = -1
	s.SelectedBoard = false
	s.SelectionMode = ""
}

func (s *SimState) selectPart(id string) {
	if s.SelectedPart != id || s.SelectedBoard || s.SelectedWire >= 0 {
		s.SelectionMode = ""
	}
	s.SelectedPart = id
	s.SelectedWire = -1
	s.SelectedBoard = false
}

func (s *SimState) selectWire(idx int) {
	if s.SelectedWire != idx || s.SelectedBoard || s.SelectedPart != "" {
		s.SelectionMode = ""
	}
	s.SelectedWire = idx
	s.SelectedPart = ""
	s.SelectedBoard = false
}

func (s *SimState) selectBoard() {
	if !s.SelectedBoard || s.SelectedPart != "" || s.SelectedWire >= 0 {
		s.SelectionMode = ""
	}
	s.SelectedBoard = true
	s.SelectedPart = ""
	s.SelectedWire = -1
}

func (s *SimState) cancelWiring() {
	s.WiringFrom = ""
	s.WiringVia = nil
	s.WiringFlip = false
}

// resetSimTransientState clears interactive hover/wire/drag/debug/display caches when switching projects or boards.
func (a *App) resetSimTransientState() {
	if a.Sim == nil {
		return
	}
	a.Sim.setVirtualTimeUs(0)
	a.Sim.FirmwarePath = ""
	a.Sim.FirmwareMtime = time.Time{}
	a.Sim.HoverTerminal = ""
	a.Sim.cancelWiring()
	a.Sim.clearSelection()
	a.Sim.DraggingPart = ""
	a.Sim.DraggingWire = -1
	a.Sim.DraggingWireSeg = -1
	a.Sim.DraggingWireAxis = ""
	a.Sim.DraggingWireBase = nil
	a.Sim.DraggingWaypointWire = -1
	a.Sim.DraggingWaypointIdx = -1
	a.Sim.DragMoved = false
	a.Sim.Panning = false
	a.Sim.HoverWire = -1
	a.Sim.HoverWireSeg = -1
	a.Sim.HoverWireAxis = ""
	a.Sim.HoverWaypointIdx = -1
	a.Sim.BoardPickerOpen = false
	a.Sim.CPUPopoverOpen = false
	a.Sim.ToolsPopoverOpen = false
	a.Sim.LineMap = nil
	a.Sim.Registers = nil
	a.Sim.SyncedBPs = 0
	a.Sim.oledRGBA = nil
	a.Sim.oledBmp = nil
	a.Sim.tftBmp = nil
	a.Sim.animState = nil
	a.Sim.lastAnimTime = time.Time{}
	a.Sim.wireCacheKey = ""
	a.Sim.cachedWires = nil
	a.Sim.staticCanvas = nil
	a.Sim.staticCanvasKey = ""
	a.Sim.mu.Lock()
	a.Sim.uartBuf.Reset()
	a.Sim.mu.Unlock()
	a.Sim.uartPartial = false
}

// releaseGPUResources drops the offscreen simulator RenderTexture2D and display bitmaps when the
// simulator canvas is hidden so Metal/GPU memory is returned immediately.
func (s *SimState) releaseGPUResources() {
	if s == nil {
		return
	}
	s.staticCanvas = nil
	s.staticCanvasKey = ""
	s.oledBmp = nil
	s.oledRGBA = nil
	s.tftBmp = nil
}

// activeProjectPIOBoard returns the `board = ...` value of the active PlatformIO environment, if any.
func (a *App) activeProjectPIOBoard() string {
	if a.Config == nil {
		return ""
	}
	for _, e := range a.Config.Envs {
		if e.Name == a.ActiveEnv && strings.TrimSpace(e.Board) != "" {
			return strings.TrimSpace(e.Board)
		}
	}
	return ""
}

// simBoardCompat returns the Lioslab simulator board compatibility set for the active PlatformIO env.
func (a *App) simBoardCompat() sim.BoardCompatibility {
	return sim.ResolvePlatformIOBoard(a.activeProjectPIOBoard())
}

// SyncSimDiagramForWorkspace loads <project>/lioslab.json or auto-selects the matching Lioslab board from platformio.ini.
func (a *App) SyncSimDiagramForWorkspace() {
	if a.Sim == nil {
		return
	}
	a.StopSimulation()
	a.resetSimTransientState()
	sim.LoadCustomBoards(a.ProjectDir)
	compat := a.simBoardCompat()
	fallback := compat.DefaultBoardID
	if fallback == "" {
		fallback = "uno"
	}
	d := sim.LoadDiagram(a.ProjectDir, fallback)
	// Enforce MCU compatibility when active PlatformIO env specifies a supported board
	if compat.PlatformIOBoard != "" && compat.Supported && compat.DefaultBoardID != "" {
		curBoard := sim.BoardByID(d.Board)
		targetBoard := sim.BoardByID(compat.DefaultBoardID)
		if !curBoard.SameMCU(targetBoard) {
			d.Board = targetBoard.ID
		}
	}
	a.Sim.Bench = sim.NewBench(d)
	a.Sim.Bench.OnUARTByte = a.handleSimUARTByte
	if len(d.Parts) > 0 {
		a.Sim.SelectedPart = d.Parts[0].ID
	} else {
		a.Sim.SelectedPart = ""
	}
	if compat.PlatformIOBoard != "" && !compat.Supported {
		a.Sim.Status = "No Sim Support · " + compat.ChipLabel
	} else {
		a.Sim.Status = "Ready · " + a.Sim.Bench.Board.SummaryLabel()
	}
}

// OpenSimulator makes the 2D Simulator Workbench visible in its current layout (Dock, Split, or Full).
func (a *App) OpenSimulator() {
	if a.Sim == nil {
		return
	}
	if a.Sim.Bench == nil {
		a.SyncSimDiagramForWorkspace()
	}
	if a.Sim.Layout == SimLayoutDock {
		a.ShowBottom = true
		a.BottomTab = BottomSimulator
		if a.BottomHeight < 340 {
			a.BottomHeight = 380
		}
	}
}

// SetSimLayout switches between Dock (bottom), Split (side-by-side with code), and Full (dedicated page).
func (a *App) SetSimLayout(layout int) {
	if a.Sim == nil {
		return
	}
	a.Sim.Layout = layout
	switch layout {
	case SimLayoutDock:
		a.ShowBottom = true
		a.BottomTab = BottomSimulator
		if a.BottomHeight < 340 {
			a.BottomHeight = 380
		}
	case SimLayoutSide:
		// If bottom dock was showing Simulator, switch it to Serial Monitor so user sees Code + Serial + Simulator together!
		if a.BottomTab == BottomSimulator {
			a.BottomTab = BottomSerial
		}
	case SimLayoutFull:
		// Dedicated full-workspace view
	}
	a.SaveAppState()
}

// blockSimEditIfRunning enforces Lioslab web's edit lock while the simulation is actively running
// (live controls like buttons/sliders/selection stay interactive; pause to edit layout or wires).
func (a *App) blockSimEditIfRunning() bool {
	if a.Sim == nil || !a.Sim.Running {
		return false
	}
	now := time.Now()
	if now.Sub(a.Sim.lastLockToastAt) > 2500*time.Millisecond {
		a.Sim.lastLockToastAt = now
		a.queueToast("Simulation Running", "Pause the simulation to edit parts or wires (controls stay active).", false)
	}
	return true
}

// ZoomSim adjusts the 2D canvas zoom level clamped cleanly between 0.35x and 3.0x.
func (a *App) ZoomSim(delta float32) {
	if a.Sim == nil {
		return
	}
	z := a.Sim.Zoom + delta
	if z < 0.35 {
		z = 0.35
	}
	if z > 3.0 {
		z = 3.0
	}
	a.Sim.Zoom = float32(math.Round(float64(z)*20.0) / 20.0)
	a.SaveAppState()
}

// zoomSimAt scales the 2D canvas around canvas-local point (cx, cy) so the world point under cursor stays fixed.
func (a *App) zoomSimAt(factor, cx, cy float32) {
	if a.Sim == nil || factor <= 0 {
		return
	}
	const padX float32 = 22
	const padY float32 = 20
	oldZ := a.Sim.Zoom
	if oldZ < 0.35 || oldZ > 3.0 {
		oldZ = 1.0
	}
	newZ := oldZ * factor
	if newZ < 0.35 {
		newZ = 0.35
	} else if newZ > 3.0 {
		newZ = 3.0
	}
	if math.Abs(float64(newZ-oldZ)) < 0.0005 {
		return
	}
	ox := padX + a.Sim.PanX
	oy := padY + a.Sim.PanY
	ratio := newZ / oldZ
	newOx := cx - (cx-ox)*ratio
	newOy := cy - (cy-oy)*ratio
	a.Sim.Zoom = newZ
	a.Sim.PanX = newOx - padX
	a.Sim.PanY = newOy - padY
}

// ResetSimView resets 2D canvas zoom to 100% and clears pan offset.
func (a *App) ResetSimView() {
	if a.Sim == nil {
		return
	}
	a.Sim.Zoom = 1.0
	a.Sim.PanX = 0
	a.Sim.PanY = 0
	a.SaveAppState()
}

// RotateSimSelection rotates the currently selected part or board clockwise by 90°.
func (a *App) RotateSimSelection() {
	if a.Sim == nil || a.Sim.Bench == nil || a.Sim.Bench.Diagram == nil || a.blockSimEditIfRunning() {
		return
	}
	d := a.Sim.Bench.Diagram
	if a.Sim.SelectedBoard {
		d.BoardRotate = (d.BoardRotate + 90) % 360
		a.Sim.Bench.MarkDirty()
		_ = sim.SaveDiagram(a.ProjectDir, d)
		return
	}
	if a.Sim.SelectedPart != "" {
		for _, inst := range d.Parts {
			if inst.ID == a.Sim.SelectedPart {
				inst.Rotate = (inst.Rotate + 90) % 360
				a.Sim.Bench.MarkDirty()
				_ = sim.SaveDiagram(a.ProjectDir, d)
				return
			}
		}
	}
}

// DuplicateSimSelection duplicates the currently selected part cleanly onto the 10px grid.
func (a *App) DuplicateSimSelection() {
	if a.Sim == nil || a.Sim.Bench == nil || a.Sim.Bench.Diagram == nil || a.Sim.SelectedPart == "" || a.blockSimEditIfRunning() {
		return
	}
	d := a.Sim.Bench.Diagram
	if cp, ok := d.DuplicatePart(a.Sim.SelectedPart); ok {
		a.Sim.selectPart(cp.ID)
		a.Sim.Bench.MarkDirty()
		_ = sim.SaveDiagram(a.ProjectDir, d)
	}
}

// FlashAndRunSimulator stops any active engine, reloads the freshly built firmware binary, and boots immediately.
func (a *App) FlashAndRunSimulator() {
	a.StopSimulation()
	a.StartSimulation()
}

// ToggleSimulate opens the Simulator panel and starts/pauses the Lioslab WASM simulation.
func (a *App) ToggleSimulate() {
	a.OpenSimulator()
	if a.Sim.Running {
		a.PauseSimulation()
	} else {
		a.StartSimulation()
	}
}

// SwitchSimBoard changes the simulated board on the 2D workbench and saves lioslab.json.
// When the active PlatformIO environment specifies a supported MCU, switching is restricted to
// boards that share that exact MCU silicon so firmware binaries remain 100% compatible.
func (a *App) SwitchSimBoard(boardID string) {
	b := sim.BoardByID(boardID)
	compat := a.simBoardCompat()
	if compat.PlatformIOBoard != "" && compat.Supported && compat.DefaultBoardID != "" {
		ref := sim.BoardByID(compat.DefaultBoardID)
		if !b.SameMCU(ref) {
			a.queueToast("Incompatible Board",
				fmt.Sprintf("%s (%s) does not match active env board %q (%s).", b.Name, strings.ToUpper(b.Chip), compat.PlatformIOBoard, compat.ChipLabel),
				true)
			return
		}
	}
	a.StopSimulation()
	a.resetSimTransientState()
	d := a.Sim.Bench.Diagram
	if d == nil {
		d = sim.DefaultDiagram(b.ID)
	} else {
		d.Board = b.ID
	}
	a.Sim.Bench = sim.NewBench(d)
	a.Sim.Bench.OnUARTByte = a.handleSimUARTByte
	a.Sim.Status = "Switched to " + b.Name
	_ = sim.SaveDiagram(a.ProjectDir, d)
	a.notifySim3DProjectChanged()
}

// AddSimComponent places a new 2D component on the workbench and opens its floating action pill.
func (a *App) AddSimComponent(partType string) {
	if a.Sim.Bench == nil || a.Sim.Bench.Diagram == nil || a.blockSimEditIfRunning() {
		return
	}
	if inst, ok := a.Sim.Bench.Diagram.AddPart(partType); ok {
		a.Sim.selectPart(inst.ID)
		a.Sim.AddModalOpen = false
		a.Sim.Bench.MarkDirty()
		_ = sim.SaveDiagram(a.ProjectDir, a.Sim.Bench.Diagram)
		a.notifySim3DProjectChanged()
		a.queueToast("Component Added", fmt.Sprintf("%s (%s) — click pins to wire or click the gear icon to configure.", inst.Label, inst.ID), false)
	}
}

// RemoveSimComponent removes a placed component and its wires.
func (a *App) RemoveSimComponent(partID string) {
	if a.Sim.Bench == nil || a.Sim.Bench.Diagram == nil || a.blockSimEditIfRunning() {
		return
	}
	a.Sim.Bench.Diagram.RemovePart(partID)
	if a.Sim.SelectedPart == partID {
		a.Sim.clearSelection()
	}
	a.Sim.Bench.MarkDirty()
	_ = sim.SaveDiagram(a.ProjectDir, a.Sim.Bench.Diagram)
	a.notifySim3DProjectChanged()
}

// SaveSimDiagram persists the current 2D board, parts, and wires to lioslab.json.
func (a *App) SaveSimDiagram() {
	if a.ProjectDir == "" || a.Sim.Bench == nil {
		return
	}
	if err := sim.SaveDiagram(a.ProjectDir, a.Sim.Bench.Diagram); err != nil {
		a.queueToast("Save Circuit Failed", err.Error(), true)
		return
	}
	a.ReloadWorkspace()
	a.queueToast("Circuit Saved", "Saved 2D bench layout to lioslab.json", false)
}

// ExportSimVCD writes recorded Logic Analyzer pin waveforms to <project>/sim_trace.vcd.
func (a *App) ExportSimVCD() {
	if a.Sim.Bench == nil || len(a.Sim.Bench.Samples) == 0 {
		a.queueToast("No Waveforms Yet", "Run the simulator first to capture pin transitions.", true)
		return
	}
	vcd := sim.ExportVCD(a.Sim.Bench.Board.Name, a.Sim.Bench.WatchedPins, a.Sim.Bench.Samples)
	outPath := "sim_trace.vcd"
	if a.ProjectDir != "" {
		outPath = filepath.Join(a.ProjectDir, "sim_trace.vcd")
	}
	if err := os.WriteFile(outPath, []byte(vcd), 0o644); err != nil {
		a.queueToast("VCD Export Failed", err.Error(), true)
		return
	}
	a.ReloadWorkspace()
	a.queueToast("VCD Exported", shortRelPath(a.ProjectDir, outPath), false)
}

// StartSimulation downloads/caches the target Lioslab WASM engine on demand, loads built firmware, and runs smoothly at 30 FPS.
func (a *App) StartSimulation() {
	if a.Sim.Loading {
		return
	}
	// Check if existing loaded firmware is still up to date; if a newer build exists on disk, reload fresh!
	if a.Sim.Bench != nil && a.Sim.Bench.Engine != nil && !a.Sim.Running {
		fresh := false
		if fwPath, err := sim.FindPlatformIOFirmware(a.ProjectDir, a.ActiveEnv); err == nil {
			if st, serr := os.Stat(fwPath); serr == nil {
				if fwPath != a.Sim.FirmwarePath || st.ModTime().After(a.Sim.FirmwareMtime) {
					fresh = true
				}
			}
		}
		if !fresh {
			a.launchSimLoop()
			return
		}
		a.StopSimulation()
	}

	if compat := a.simBoardCompat(); compat.PlatformIOBoard != "" && !compat.Supported {
		a.Sim.Status = "Unsupported board · " + compat.ChipLabel
		a.queueToast("Simulator Unsupported", compat.Reason, true)
		return
	}

	board := a.Sim.Bench.Board
	if board == nil {
		board = sim.BoardByID("uno")
	}
	a.Sim.Loading = true
	a.Sim.Status = "Preparing " + board.EngineFile + "…"

	go func() {
		ctx := context.Background()
		fwPath, fwErr := sim.FindPlatformIOFirmware(a.ProjectDir, a.ActiveEnv)
		if fwErr != nil && a.ProjectDir != "" && a.PIOAvailable {
			// Auto-build firmware first if none exists yet!
			a.updateUI(func() {
				a.SaveAllDirtyFiles()
				a.Sim.Status = "Building firmware before simulating…"
			})
			args := []string{"run"}
			if a.ActiveEnv != "" {
				args = append(args, "-e", a.ActiveEnv)
			}
			_, buildErr := a.PIO.RunStreaming(ctx, a.ProjectDir, args, func(ln string) {
				a.appendOutput(ln)
			})
			if buildErr == nil {
				fwPath, fwErr = sim.FindPlatformIOFirmware(a.ProjectDir, a.ActiveEnv)
			}
		}

		// Auto-match ESP32 board chip ID from firmware.bin header ONLY when the selected board has a different MCU
		// (preserving same-MCU variant boards such as esp32cyd, esp32cam, m5stack-cardputer, xiao-esp32s3-sense!).
		if fwErr == nil && fwPath != "" {
			if detectedID := sim.DetectFirmwareBoardID(fwPath); detectedID != "" {
				matched := sim.BoardByID(detectedID)
				if matched != nil && matched.ID == detectedID && !board.SameMCU(matched) {
					prevName := board.Name
					board = matched
					a.updateUI(func() {
						d := a.Sim.Bench.Diagram
						if d == nil {
							d = sim.DefaultDiagram(matched.ID)
						} else {
							d.Board = matched.ID
						}
						a.Sim.Bench = sim.NewBench(d)
						a.Sim.Bench.OnUARTByte = a.handleSimUARTByte
						_ = sim.SaveDiagram(a.ProjectDir, d)
						a.queueToast("Board Auto-Matched", fmt.Sprintf("Switched simulator %s → %s to match firmware", prevName, matched.Name), false)
					})
				}
			}
		}

		var fwMtime time.Time
		if fwErr == nil && fwPath != "" {
			if st, serr := os.Stat(fwPath); serr == nil {
				fwMtime = st.ModTime()
			}
		}

		needWasm := !sim.NativeBackendAvailable(board.Family)
		wasmBytes, romBytes, bootBytes, err := a.Sim.Cache.EnsureBoardRuntimeAssets(ctx, board, needWasm, func(rel string, done, total int64) {
			a.updateUI(func() {
				if total > 0 {
					a.Sim.Status = fmt.Sprintf("Downloading %s (%d%%)…", rel, int(done*100/total))
				} else {
					a.Sim.Status = fmt.Sprintf("Downloading %s (%d KB)…", rel, done/1024)
				}
			})
		})
		if err != nil {
			a.updateUI(func() {
				a.Sim.Loading = false
				a.Sim.Status = "Engine download failed: " + err.Error()
				a.queueToast("Simulator Engine Error", err.Error(), true)
			})
			return
		}

		a.Sim.Bench.OnUARTByte = a.handleSimUARTByte
		eng, err := sim.NewAutoEngine(ctx, board.Family, wasmBytes, board.Variant, a.Sim.Bench.EngineHooks())
		wasmBytes = nil // release transient WASM file buffer immediately
		if err != nil {
			a.updateUI(func() {
				a.Sim.Loading = false
				a.Sim.Status = "WASM init error: " + err.Error()
				a.queueToast("Simulator Error", err.Error(), true)
			})
			return
		}

		if fwErr == nil && fwPath != "" {
			if err := sim.LoadFirmware(ctx, eng, board, fwPath, romBytes, bootBytes); err != nil {
				_ = eng.Close(ctx)
				a.updateUI(func() {
					a.Sim.Loading = false
					a.Sim.Status = "Firmware load failed: " + err.Error()
					a.queueToast("Firmware Load Error", err.Error(), true)
				})
				return
			}
		} else {
			// Boot blank board with ROM if available so user can still inspect bench & test UI
			if len(romBytes) > 0 {
				_ = eng.WriteRegion(ctx, sim.RegionROM, 0, romBytes)
			}
			_ = eng.Reset(ctx)
		}
		romBytes, bootBytes = nil, nil
		go debug.FreeOSMemory()

		a.updateUI(func() {
			a.Sim.Bench.AttachEngine(eng)
			a.Sim.Bench.CaptureSnapshot()
			a.Sim.FirmwarePath = fwPath
			a.Sim.FirmwareMtime = fwMtime
			a.Sim.Loading = false

			// Load DWARF debug info lazily (only if user has active breakpoints or CPU popover is open)
			// and filter strictly to project source files (saves ~25-50 MB on ESP32 firmware.elf!).
			a.Sim.LineMap = nil
			if a.hasAnyBreakpoints() || a.Sim.CPUPopoverOpen {
				a.ensureSimDWARFLoaded()
			}
			a.SyncSimBreakpoints()
			a.Sim.Registers = sim.ReadRegisters(context.Background(), eng, board)

			if fwPath != "" {
				a.Sim.Status = fmt.Sprintf("Running (%s) · %s", eng.BackendName(), filepath.Base(fwPath))
			} else {
				a.Sim.Status = fmt.Sprintf("Running (%s, no firmware built yet)", eng.BackendName())
			}
			a.launchSimLoop()
		})
	}()
}

func (a *App) launchSimLoop() {
	if a.Sim.cancelLoop != nil {
		a.Sim.cancelLoop()
	}
	a.Sim.cancelWiring()
	a.Sim.DraggingPart = ""
	a.Sim.DraggingWire = -1
	a.Sim.DraggingWaypointWire = -1
	ctx, cancel := context.WithCancel(context.Background())
	a.Sim.cancelLoop = cancel
	a.Sim.Running = true

	go func() {
		// Real-time 60 Hz (16.67ms) WASM sync tick with wall-clock dt pacing (exact 1.0x board clock):
		// - Keeps LEDs, buttons, potentiometers, UART, OLED & TFT responsive at true 60 FPS like the browser!
		// - Moving mechanical parts (motor/servo/stepper/pot/switch) animate on MyGo's zero-glyph 60 FPS GPU paintPart fast path.
		// - Non-canvas IDE UI (a.updateUI) only wakes for UART output, CPU registers (4 Hz), halts, or 1 Hz toolbar clock.
		ticker := time.NewTicker(16667 * time.Microsecond)
		defer ticker.Stop()
		snapCounter := 0
		lastTick := time.Now()
		var lastVisHash uint64
		var lastSampleCount int
		var wasSpinning bool
		for {
			select {
			case <-ctx.Done():
				return
			case tickNow := <-ticker.C:
				eng := a.Sim.Bench.Engine
				if eng == nil {
					return
				}
				dtSec := tickNow.Sub(lastTick).Seconds()
				lastTick = tickNow
				if dtSec < 0.001 {
					dtSec = 0.001
				} else if dtSec > 0.05 {
					dtSec = 0.05
				}
				hz := float64(eng.ClockHz())
				if hz <= 0 {
					hz = 16_000_000
				}
				mult := 1.0
				budget := 8 * time.Millisecond
				switch a.Sim.SpeedLabel {
				case "0.5x":
					mult = 0.5
					budget = 5 * time.Millisecond
				case "2x":
					mult = 2.0
					budget = 12 * time.Millisecond
				case "Max":
					mult = 4.0
					budget = 15 * time.Millisecond
				}
				// Execute each 60 Hz cycle slice in 1 wazevo JIT call (exact board ClockHz * elapsed wall dt)
				target := hz * dtSec * mult
				chunk := 12_000_000.0
				if target < chunk {
					chunk = target
				}
				tickStart := time.Now()
				remaining := target
				var stopCode uint32
				var err error
				for remaining > 0 {
					step := chunk
					if step > remaining {
						step = remaining
					}
					stopCode, err = a.Sim.Bench.SyncStep(ctx, step)
					if err != nil || stopCode == sim.StopBreakpoint || stopCode == sim.StopBkpt {
						break
					}
					remaining -= step
					if time.Since(tickStart) >= budget {
						break
					}
				}
				if err != nil {
					a.updateUI(func() {
						a.Sim.Running = false
						a.Sim.Status = "Halted: " + err.Error()
					})
					return
				}
				if stopCode == sim.StopBreakpoint || stopCode == sim.StopBkpt {
					regs := sim.ReadRegisters(ctx, eng, a.Sim.Bench.Board)
					tUs := eng.TimeUs(ctx)
					a.Sim.setVirtualTimeUs(tUs)
					a.updateUI(func() {
						a.Sim.Running = false
						a.Sim.Registers = regs
						a.Sim.CPUPopoverOpen = true
						a.Sim.Status = "Paused at Breakpoint"
						if len(regs) > 0 && a.Sim.LineMap != nil {
							if loc, ok := a.Sim.LineMap.LineForAddr(regs[0].Value); ok {
								a.Sim.Status = fmt.Sprintf("Breakpoint · %s:%d", filepath.Base(loc.File), loc.Line)
								a.OpenFileAt(loc.File, loc.Line-1, 0)
							}
						}
						a.queueToast("Simulator Breakpoint Hit", a.Sim.Status, false)
					})
					return
				}
				snapCounter++
				// Sparse CoW snapshot every ~3s (16 KB dirty pages only, capped at 8 MB total)
				if snapCounter%180 == 0 {
					a.Sim.Bench.CaptureSnapshot()
				}
				tUs := eng.TimeUs(ctx)
				a.Sim.setVirtualTimeUs(tUs)
				// Stream live actuator/display state to optional 3D Studio only when connected (zero overhead when off).
				if a.Sim.View3DServer != nil && a.Sim.View3DServer.HasClients() {
					a.pushSim3DBenchTick(tUs/1000.0, snapCounter%3 == 0)
				}
				uartChunk := a.takeSimUARTChunk()
				var regs []sim.RegValue
				if snapCounter%15 == 0 && a.Sim.CPUPopoverOpen {
					regs = sim.ReadRegisters(ctx, eng, a.Sim.Bench.Board)
				}
				simVisible := a.Sim.Layout != SimLayoutDock || (a.ShowBottom && a.BottomTab == BottomSimulator)
				visHash, spinning := a.Sim.Bench.VisualHash()
				var sampleCount int
				a.Sim.Bench.WithReadLock(func() {
					sampleCount = len(a.Sim.Bench.Samples)
				})
				visChanged := visHash != lastVisHash || sampleCount != lastSampleCount
				spinStarted := spinning && !wasSpinning
				wasSpinning = spinning
				if visChanged {
					lastVisHash = visHash
					lastSampleCount = sampleCount
				}
				// Only wake the full IDE UI tree when non-canvas state changes:
				// UART output (immediate, <=16.7ms latency), CPU registers (4 Hz when CPU tab open), or toolbar clock (1 Hz).
				// When visual state changes (or a motor just started spinning), trigger a lightweight repaint!
				if uartChunk != "" || len(regs) > 0 || (simVisible && snapCounter%60 == 0) {
					a.updateUI(func() {
						if uartChunk != "" {
							a.appendSimUARTChunk(uartChunk)
						}
						if len(regs) > 0 {
							a.Sim.Registers = regs
						}
					})
				} else if simVisible && (visChanged && !spinning || spinStarted) && a.Win != nil {
					a.Win.Invalidate()
				}
			}
		}
	}()
}

// PauseSimulation pauses the virtual CPU loop while keeping MCU state intact.
func (a *App) PauseSimulation() {
	if a.Sim.cancelLoop != nil {
		a.Sim.cancelLoop()
		a.Sim.cancelLoop = nil
	}
	a.Sim.Running = false
	a.Sim.lastAnimTime = time.Time{}
	a.Sim.Status = "Paused"
}

// StopSimulation halts the loop, powers off the simulated MCU, resets virtual time to 0,
// clears live component outputs, and releases the native/WASM runtime memory back to the OS.
func (a *App) StopSimulation() {
	if a.Sim == nil {
		return
	}
	a.PauseSimulation()
	a.Sim.setVirtualTimeUs(0)
	a.Sim.animState = nil
	a.Sim.lastAnimTime = time.Time{}
	a.Sim.Registers = nil
	a.Sim.mu.Lock()
	a.Sim.uartBuf.Reset()
	a.Sim.mu.Unlock()
	a.Sim.uartPartial = false
	if a.Sim.Bench != nil {
		if a.Sim.Bench.Engine != nil {
			_ = a.Sim.Bench.Engine.Close(context.Background())
			a.Sim.Bench.AttachEngine(nil)
			go debug.FreeOSMemory()
		}
		a.Sim.Bench.ResetLiveState()
	}
	a.Sim.Status = "Stopped"
	a.notifySim3DClear()
}

func (a *App) hasAnyBreakpoints() bool {
	for _, tab := range a.Tabs {
		if len(tab.Breakpoints) > 0 {
			return true
		}
	}
	return false
}

func (a *App) ensureSimDWARFLoaded() {
	if a.Sim == nil || a.Sim.LineMap != nil || a.Sim.FirmwarePath == "" {
		return
	}
	elfPath := filepath.Join(filepath.Dir(a.Sim.FirmwarePath), "firmware.elf")
	if lm, derr := sim.LoadDWARFLineMapFiltered(elfPath, a.ProjectDir); derr == nil && len(lm.Entries) > 0 {
		a.Sim.LineMap = lm
		go debug.FreeOSMemory()
	}
}

// SyncSimBreakpoints maps open editor gutter breakpoints via DWARF to Lioslab WASM PCs.
func (a *App) SyncSimBreakpoints() {
	if a.Sim == nil || a.Sim.Bench == nil || a.Sim.Bench.Engine == nil {
		return
	}
	if a.hasAnyBreakpoints() {
		a.ensureSimDWARFLoaded()
	}
	ctx := context.Background()
	a.Sim.Bench.Engine.ClearBreakpoints(ctx)
	count := 0
	if a.Sim.LineMap != nil {
		for _, tab := range a.Tabs {
			for ln := range tab.Breakpoints {
				if addr, ok := a.Sim.LineMap.AddrForLine(tab.Path, ln+1); ok {
					if a.Sim.Bench.Engine.AddBreakpoint(ctx, addr) {
						count++
					}
				}
			}
		}
	}
	a.Sim.SyncedBPs = count
}

// StepSimulation executes a small virtual time step (1ms) while paused.
func (a *App) StepSimulation() {
	if a.Sim.Bench == nil || a.Sim.Bench.Engine == nil {
		a.StartSimulation()
		return
	}
	a.PauseSimulation()
	ctx := context.Background()
	hz := float64(a.Sim.Bench.Engine.ClockHz())
	if hz <= 0 {
		hz = 16_000_000
	}
	a.Sim.Bench.CaptureSnapshot()
	_, _ = a.Sim.Bench.SyncStep(ctx, hz/1000.0)
	if chunk := a.takeSimUARTChunk(); chunk != "" {
		a.appendSimUARTChunk(chunk)
	}
	a.Sim.setVirtualTimeUs(a.Sim.Bench.Engine.TimeUs(ctx))
	a.Sim.Registers = sim.ReadRegisters(ctx, a.Sim.Bench.Engine, a.Sim.Bench.Board)
	a.Sim.Status = fmt.Sprintf("Stepped · %.2f ms", a.Sim.virtualTimeUs()/1000.0)
}

// RewindSimulation restores the previous linear-memory time-travel snapshot.
func (a *App) RewindSimulation() {
	a.PauseSimulation()
	if a.Sim.Bench != nil && a.Sim.Bench.Rewind() {
		if a.Sim.Bench.Engine != nil {
			a.Sim.setVirtualTimeUs(a.Sim.Bench.Engine.TimeUs(context.Background()))
		}
		a.Sim.Status = fmt.Sprintf("Rewound · %.2f ms", a.Sim.virtualTimeUs()/1000.0)
	} else {
		a.queueToast("No Earlier Snapshot", "Run the simulator briefly to record checkpoints.", false)
	}
}

// ResetSimulation resets the simulated MCU back to power-on and clears live component outputs.
func (a *App) ResetSimulation() {
	if a.Sim == nil || a.Sim.Bench == nil {
		return
	}
	if a.Sim.Bench.Engine != nil {
		_ = a.Sim.Bench.Engine.Reset(context.Background())
	}
	a.Sim.setVirtualTimeUs(0)
	a.Sim.Bench.ResetLiveState()
	a.Sim.animState = nil
	a.Sim.lastAnimTime = time.Time{}
	a.Sim.mu.Lock()
	a.Sim.uartBuf.Reset()
	a.Sim.mu.Unlock()
	a.Sim.uartPartial = false
	a.Sim.Status = "Reset"
	a.notifySim3DClear()
}

func (a *App) handleSimUARTByte(uart uint32, b byte) {
	// Only capture primary UART0 (ESP32-S3 ROM also mirrors boot logs onto USB-Serial-JTAG uart != 0,
	// which would otherwise interleave duplicate characters into the same stream).
	if uart != 0 {
		return
	}
	a.Sim.mu.Lock()
	a.Sim.uartBuf.WriteByte(b)
	a.Sim.mu.Unlock()
}

func (a *App) takeSimUARTChunk() string {
	a.Sim.mu.Lock()
	defer a.Sim.mu.Unlock()
	if a.Sim.uartBuf.Len() == 0 {
		return ""
	}
	s := a.Sim.uartBuf.String()
	a.Sim.uartBuf.Reset()
	return s
}

// appendSimUARTChunk streams UART0 bytes into SerialLines immediately when Serial Monitor is connected
// to Simulator UART0 — including partial prints from Serial.print / Serial.printf without '\n'.
func (a *App) appendSimUARTChunk(chunk string) {
	if !a.SerialConnected || !a.SerialSimMode || a.SerialPaused || chunk == "" {
		return
	}
	chunk = strings.ReplaceAll(chunk, "\r\n", "\n")
	chunk = strings.ReplaceAll(chunk, "\r", "")
	if chunk == "" {
		return
	}
	now := time.Now()
	parts := strings.Split(chunk, "\n")
	for i, seg := range parts {
		isLast := i == len(parts)-1
		if seg != "" {
			if a.Sim.uartPartial && len(a.SerialLines) > 0 && a.SerialLines[len(a.SerialLines)-1].Direction == "rx" &&
				len(a.SerialLines[len(a.SerialLines)-1].Text)+len(seg) <= 160 {
				a.SerialLines[len(a.SerialLines)-1].Text += seg
			} else {
				a.SerialLines = append(a.SerialLines, serial.Line{
					Timestamp: now,
					Text:      "[sim] " + seg,
					Direction: "rx",
				})
			}
			a.Sim.uartPartial = isLast
		} else if !isLast {
			// Explicit newline finished the previous partial line (or emitted a blank line)
			if !a.Sim.uartPartial {
				a.SerialLines = append(a.SerialLines, serial.Line{
					Timestamp: now,
					Text:      "[sim] ",
					Direction: "rx",
				})
			}
			a.Sim.uartPartial = false
		} else {
			// Chunk ended cleanly on '\n'
			a.Sim.uartPartial = false
		}
	}
	if len(a.SerialLines) > 1500 {
		const keep = 1000
		copy(a.SerialLines, a.SerialLines[len(a.SerialLines)-keep:])
		clear(a.SerialLines[keep:])
		a.SerialLines = a.SerialLines[:keep]
	}
	a.SerialScroll.Y = math.MaxFloat32
}

// --- 2D Interactive Simulator Panel UI ---

func (a *App) renderSimulatorTab(c *ui.Context) {
	if a.Sim == nil || a.Sim.Bench == nil {
		return
	}
	b := a.Sim.Bench
	d := b.Diagram

	isSide := a.Sim.Layout == SimLayoutSide

	renderTransportControls := func() {
		if a.Sim.Loading {
			ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label("Loading engine")
		} else if a.Sim.Running {
			if zedGhostBtn(c, icPause, "Pause", true).Tooltip("Pause Simulation (keeps MCU state, unlocks circuit editing)").Clicked() {
				a.PauseSimulation()
			}
		} else {
			runLabel := "Run"
			if b.Engine != nil {
				runLabel = "Resume"
			}
			runBtn := ui.ButtonBase(c).
				Height(22).Padding(0, 9).Gap(5).Radius(4).
				Background(Colors.SuccessBg).Border(1, Colors.Success).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Tooltip(a.TipWithShortcut("Run Firmware in Lioslab Simulator", "pio.simulate"))
			runBtn.Children(func() {
				ui.Icon(c, icPlay).FontSize(11).TextColor(Colors.Success)
				ui.Text(c, runLabel).FontSize(11).FontWeight(600).TextColor(Colors.Success)
			})
			if runBtn.Clicked() {
				a.StartSimulation()
			}
		}

		// Actual Stop button: powers off MCU, resets virtual time & LEDs/motors, and releases engine RAM!
		hasActiveSim := a.Sim.Running || b.Engine != nil
		stopBtn := ui.ButtonBase(c).
			Height(22).Padding(0, 7).Gap(4).Radius(4).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).
			Tooltip("Stop Simulation (power off MCU & release simulator RAM)")
		if hasActiveSim {
			stopBtn.Background(ui.RGBA(224, 108, 117, 0.14)).Border(1, ui.RGBA(224, 108, 117, 0.55))
			if stopBtn.Hovered() {
				stopBtn.Background(ui.RGBA(224, 108, 117, 0.26))
			}
		} else {
			stopBtn.Background(Colors.Surface).Border(1, Colors.BorderSub)
		}
		stopCol := Colors.TextDim
		if hasActiveSim {
			stopCol = Colors.Danger
		}
		stopBtn.Children(func() {
			ui.Icon(c, icStop).FontSize(10.5).TextColor(stopCol)
			if !isSide {
				ui.Text(c, "Stop").FontSize(11).FontWeight(500).TextColor(stopCol)
			}
		})
		if stopBtn.Clicked() && hasActiveSim {
			a.StopSimulation()
		}

		if zedIconBtn(c, icRefresh, "Reset Simulated MCU", false).Clicked() {
			a.ResetSimulation()
		}

		// Searchable Board Selector Popover (filtered to active PlatformIO MCU compatibility)
		a.renderSimBoardPicker(c, b)

		// Board Pinout Reference Diagram button (color-coded per-pin capabilities for every board)
		if zedGhostBtn(c, icPinout, "Pinout", a.Sim.PinoutModalOpen).Tooltip("Open Interactive Color-Coded Board Pinout Reference").Clicked() {
			a.Sim.PinoutModalOpen = !a.Sim.PinoutModalOpen
			if a.Sim.PinoutFilter == "" {
				a.Sim.PinoutFilter = "All"
			}
		}

		// + Add Component button
		if zedGhostBtn(c, icPlus, "Part", a.Sim.AddModalOpen).Tooltip("Add 2D Component (LED, Button, Pot, OLED, TFT, Sensor…)").Clicked() {
			if !a.blockSimEditIfRunning() {
				a.Sim.AddModalOpen = true
			}
		}
	}

	renderToolsAndLayoutControls := func() {
		// Compact Lioslab web popover triggers & view toggles
		if zedIconBtn(c, icZap, "Color Wires by Live Voltage Levels", a.Sim.ShowLevels).Clicked() {
			a.Sim.ShowLevels = !a.Sim.ShowLevels
		}
		if zedIconBtn(c, icActivity, "Toggle Logic Analyzer Strip", a.Sim.ShowLogicStrip).Clicked() {
			a.Sim.ShowLogicStrip = !a.Sim.ShowLogicStrip
		}
		a.renderSimCPUPopover(c, b)
		a.renderSimNetPopover(c, b)
		a.renderSimBTPopover(c, b)
		a.renderSimAudioPopover(c, b)
		a.renderSimCameraPopover(c, b)
		a.renderSimSDPopover(c, b)
		a.renderSimToolsPopover(c)

		ui.Box(c).Grow(1)

		// Virtual time & subtle status telemetry (Split mode already displays virtual time in row 1)
		if !isSide {
			ui.Text(c, fmt.Sprintf("%.1f ms", a.Sim.virtualTimeUs()/1000.0)).
				Font("monospace").FontSize(11).TextColor(Colors.Accent).NoWrap()
			if a.Sim.Status != "" {
				ui.Text(c, a.Sim.Status).FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
			}
		}

		// Compact Zoom pill (− / 100% / +)
		ui.Row(c).Gap(1).AlignItems(ui.Center).
			Background(Colors.Surface).Radius(4).Padding(1, 2).
			Border(1, Colors.BorderSub).Shrink(0).
			Children(func() {
				if zedGhostBtn(c, nil, "−", false).Tooltip("Zoom Out").Clicked() {
					a.ZoomSim(-0.15)
				}
				zPct := fmt.Sprintf("%d%%", int(math.Round(float64(a.Sim.Zoom)*100)))
				if zedGhostBtn(c, nil, zPct, a.Sim.Zoom != 1.0 || a.Sim.PanX != 0 || a.Sim.PanY != 0).Tooltip("Reset Zoom & Pan to 100%").Clicked() {
					a.ResetSimView()
				}
				if zedGhostBtn(c, nil, "+", false).Tooltip("Zoom In").Clicked() {
					a.ZoomSim(0.15)
				}
			})

		// Optional 2D / 2D+3D / 3D Studio Mode Switcher (3D WebView is lazy-loaded and destroyed on return to 2D)
		ui.Row(c).Gap(1).AlignItems(ui.Center).
			Background(Colors.Surface).Radius(4).Padding(1, 2).
			Border(1, Colors.BorderSub).Shrink(0).
			Children(func() {
				if zedGhostBtn(c, nil, "2D", a.Sim.ViewMode == SimView2D).Tooltip("Pure 2D Workbench (0 MB WebView overhead)").Clicked() {
					a.SetSimViewMode(SimView2D)
				}
				if zedGhostBtn(c, nil, "2D+3D", a.Sim.ViewMode == SimViewSplit).Tooltip("Side-by-Side 2D Circuit + Optional 3D Studio").Clicked() {
					a.SetSimViewMode(SimViewSplit)
				}
				if zedGhostBtn(c, nil, "3D", a.Sim.ViewMode == SimView3D).Tooltip("Full Optional 3D Studio (Three.js + scene.tsx)").Clicked() {
					a.SetSimViewMode(SimView3D)
				}
				if a.Sim.ViewMode != SimView2D {
					if zedGhostBtn(c, nil, "↗", false).Tooltip("Pop Out 3D Studio in System Browser").Clicked() {
						a.OpenSim3DInBrowser()
					}
				}
			})

		// 3-Way Simulator Layout Switcher: Dock | Split | Full
		ui.Row(c).Gap(1).AlignItems(ui.Center).
			Background(Colors.Surface).Radius(4).Padding(1, 2).
			Border(1, Colors.BorderSub).Shrink(0).
			Children(func() {
				if zedGhostBtn(c, nil, "Dock", a.Sim.Layout == SimLayoutDock).Tooltip("Dock Simulator in Bottom Panel").Clicked() {
					a.SetSimLayout(SimLayoutDock)
				}
				if zedGhostBtn(c, nil, "Split", a.Sim.Layout == SimLayoutSide).Tooltip("Side-by-Side: Code Editor on Left | Simulator on Right").Clicked() {
					a.SetSimLayout(SimLayoutSide)
				}
				if zedGhostBtn(c, nil, "Full", a.Sim.Layout == SimLayoutFull).Tooltip("Full-Page Simulator Workbench").Clicked() {
					a.SetSimLayout(SimLayoutFull)
				}
			})
	}

	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Background(Colors.Dock).Children(func() {
		// 1. Minimal Lioslab-style Top Toolbar (aligned 30px Row 1 + 26px Row 2 across all IDE panels)
		if isSide {
			ui.Row(c).
				FillWidth().Height(30).Padding(0, 8).Gap(5).
				AlignItems(ui.Center).
				Background(Colors.TabBar).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
				Shrink(0).
				Children(func() {
					renderTransportControls()
					ui.Box(c).Grow(1)
					ui.Text(c, fmt.Sprintf("%.1f ms", a.Sim.virtualTimeUs()/1000.0)).
						Font("monospace").FontSize(10.5).TextColor(Colors.Accent).NoWrap()
				})
			ui.Row(c).
				FillWidth().Height(26).Padding(0, 8).Gap(5).
				AlignItems(ui.Center).
				Background(Colors.Dock).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
				Shrink(0).
				Children(renderToolsAndLayoutControls)
		} else {
			ui.Row(c).
				FillWidth().Height(30).Padding(0, 10).Gap(6).
				AlignItems(ui.Center).
				Background(Colors.TabBar).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
				Shrink(0).
				Children(func() {
					renderTransportControls()
					renderToolsAndLayoutControls()
				})
		}

		// 2. Simulator Viewport: Pure 2D (default), 2D+3D Split, or Full Optional 3D Studio
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			switch a.Sim.ViewMode {
			case SimView3D:
				a.renderSim3DPane(c)
			case SimViewSplit:
				ui.Row(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
					ui.Column(c).Grow(45).FillHeight().MinWidth(0).MinHeight(0).
						BorderWidth(0, 1, 0, 0).BorderColor(Colors.Border).
						Children(func() {
							a.renderSimBenchCanvas(c, b, d)
						})
					ui.Column(c).Grow(55).FillHeight().MinWidth(0).MinHeight(0).
						Children(func() {
							a.renderSim3DPane(c)
						})
				})
			default:
				a.renderSimBenchCanvas(c, b, d)
			}
			if a.Sim.ShowLogicStrip {
				a.renderSimLogicStrip(c, b)
			}
		})
	})
}

// renderSimCPUPopover renders live CPU Registers, DWARF Breakpoints, and Active Pins inside a toolbar popover.
func (a *App) renderSimCPUPopover(c *ui.Context, b *sim.Bench) {
	bpLbl := "CPU"
	if a.Sim.SyncedBPs > 0 {
		bpLbl = fmt.Sprintf("CPU (%d)", a.Sim.SyncedBPs)
	}
	trigger := zedGhostBtn(c, icCpu, bpLbl, a.Sim.CPUPopoverOpen).Tooltip("CPU Registers, DWARF Breakpoints & Pin States")
	if trigger.Clicked() {
		a.Sim.CPUPopoverOpen = !a.Sim.CPUPopoverOpen
		if a.Sim.CPUPopoverOpen {
			a.ensureSimDWARFLoaded()
			a.SyncSimBreakpoints()
			if b.Engine != nil {
				a.Sim.Registers = sim.ReadRegisters(context.Background(), b.Engine, b.Board)
			}
		}
	}
	ui.PopoverBase(c, trigger, &a.Sim.CPUPopoverOpen, func(panel ui.Element) {
		panel.
			Width(310).
			MaxHeight(380).
			Padding(10).
			Gap(8).
			Radius(8).
			Background(Colors.Surface).
			Border(1, Colors.Border).
			Shadow(0, 12, 30, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, "CPU & Breakpoints").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if zedGhostBtn(c, icRefresh, "Sync BPs", false).Tooltip("Sync editor breakpoints via DWARF").Clicked() {
						a.SyncSimBreakpoints()
						if b.Engine != nil {
							a.Sim.Registers = sim.ReadRegisters(context.Background(), b.Engine, b.Board)
						}
					}
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.CPUPopoverOpen = false
					}
				})
				ui.Scroll(c).FillWidth().MaxHeight(320).Children(func() {
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, "REGISTERS").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim)
						if len(a.Sim.Registers) == 0 {
							ui.Text(c, "Run or Step the simulator to inspect live CPU registers.").FontSize(11).TextColor(Colors.TextDim)
						} else {
							for _, rv := range a.Sim.Registers {
								ui.Row(c).FillWidth().Padding(3, 6).Radius(4).Background(Colors.Dock).AlignItems(ui.Center).Children(func() {
									ui.Text(c, rv.Name).Font("monospace").FontSize(10.5).FontWeight(600).TextColor(Colors.Accent).Width(56)
									ui.Text(c, fmt.Sprintf("0x%08X", rv.Value)).Font("monospace").FontSize(10.5).TextColor(Colors.Text)
								})
							}
						}
						ui.Text(c, "DWARF BREAKPOINTS").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim).PaddingTop(4)
						if a.Sim.LineMap == nil {
							ui.Text(c, "Click any editor line gutter to set breakpoints.").FontSize(10.5).TextColor(Colors.TextDim)
						} else {
							ui.Text(c, fmt.Sprintf("%d source lines mapped · %d active BP(s).", len(a.Sim.LineMap.Entries), a.Sim.SyncedBPs)).FontSize(10.5).TextColor(Colors.Success)
						}
						ui.Text(c, "ACTIVE BOARD PINS").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim).PaddingTop(4)
						var pinRows []string
						b.WithReadLock(func() {
							for _, bp := range b.Board.Pins {
								if bp.Pad >= 0 && bp.Pad < len(b.PinSnap) {
									ps := b.PinSnap[bp.Pad]
									if ps.Mode == sim.ModeOutput || ps.Level == sim.LevelHigh || ps.Fault != sim.FaultNone {
										lvl := "LOW"
										if ps.Level == sim.LevelHigh {
											lvl = "HIGH"
										}
										pinRows = append(pinRows, fmt.Sprintf("%-8s %s  %.2fV", bp.Name, lvl, float64(ps.Millivolts)/1000.0))
									}
								}
							}
						})
						if len(pinRows) == 0 {
							ui.Text(c, "No driven pins yet.").FontSize(10.5).TextColor(Colors.TextDim)
						} else {
							for _, pr := range pinRows {
								ui.Text(c, pr).Font("monospace").FontSize(10.5).TextColor(Colors.TextMuted)
							}
						}
					})
				})
			})
	})
}

// renderSimToolsPopover holds secondary simulator controls (Speed, Step, Rewind, Save, Export VCD) in a clean popover.
func (a *App) renderSimToolsPopover(c *ui.Context) {
	trigger := zedIconBtn(c, icFileConfig, "Simulation Settings & Tools (Speed, Step, Rewind, Save, VCD)", a.Sim.ToolsPopoverOpen)
	if trigger.Clicked() {
		a.Sim.ToolsPopoverOpen = !a.Sim.ToolsPopoverOpen
	}
	ui.PopoverBase(c, trigger, &a.Sim.ToolsPopoverOpen, func(panel ui.Element) {
		panel.
			Width(244).
			Padding(10).
			Gap(8).
			Radius(8).
			Background(Colors.Surface).
			Border(1, Colors.Border).
			Shadow(0, 12, 30, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Simulator Controls").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.ToolsPopoverOpen = false
					}
				})
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, "Speed").FontSize(11).TextColor(Colors.TextMuted).Grow(1)
					for _, sp := range []string{"0.5x", "1x", "2x", "Max"} {
						spd := sp
						if zedGhostBtn(c, nil, spd, a.Sim.SpeedLabel == spd).Clicked() {
							a.Sim.SpeedLabel = spd
							a.SaveAppState()
						}
					}
				})
				ui.Row(c).FillWidth().Gap(4).Children(func() {
					if zedGhostBtn(c, nil, "Step 1ms", false).Tooltip("Step 1 ms of virtual time").Clicked() {
						a.StepSimulation()
					}
					if zedGhostBtn(c, nil, "Rewind", false).Tooltip("Time-travel rewind to previous snapshot").Clicked() {
						a.RewindSimulation()
					}
					if zedGhostBtn(c, icFit, "Reset View", false).Tooltip("Reset zoom & pan to 100%").Clicked() {
						a.ResetSimView()
					}
				})
				ui.Row(c).FillWidth().Gap(4).Children(func() {
					if zedGhostBtn(c, nil, "Save lioslab.json", false).Clicked() {
						a.SaveSimDiagram()
						a.Sim.ToolsPopoverOpen = false
					}
					if zedGhostBtn(c, nil, "Export VCD", false).Clicked() {
						a.ExportSimVCD()
						a.Sim.ToolsPopoverOpen = false
					}
				})
				ui.Text(c, "Tip: Scroll/pinch to zoom · Drag wire segments 90° · Double-click wire to add bend · R to rotate").
					FontSize(10).TextColor(Colors.TextDim)
			})
	})
}

// renderSimNetPopover renders Virtual Wi-Fi AP/STA settings, live IP/traffic status,
// real Go host network bridging, and an interactive HTTP / UDP tester popover.
func (a *App) renderSimNetPopover(c *ui.Context, b *sim.Bench) {
	if b == nil || b.Net == nil {
		return
	}
	st := b.Net.Status()
	active := a.Sim.NetPopoverOpen || st.Station || st.AccessPoint || len(st.Forwards) > 0
	tip := "Virtual Wi-Fi, LAN Port Forwarder & Network Bridge (DHCP, DNS, TCP/UDP, HTTP)"
	if st.Address != "" {
		tip = fmt.Sprintf("Virtual Wi-Fi · %s (%d forward)", st.Address, len(st.Forwards))
	} else if len(st.Forwards) > 0 {
		tip = fmt.Sprintf("Virtual Wi-Fi · %d LAN forward(s) active", len(st.Forwards))
	}
	trigger := zedIconBtn(c, icWifi, tip, active)
	if trigger.Clicked() {
		a.Sim.NetPopoverOpen = !a.Sim.NetPopoverOpen
		if a.Sim.NetPopoverOpen {
			cfg := b.Net.Settings()
			a.Sim.WifiSSID = cfg.SSID
			a.Sim.WifiPassword = cfg.Password
			a.Sim.WifiAPPassword = cfg.APPassword
			a.Sim.WifiBridgeHost = cfg.BridgeHostNet
		}
	}

	ui.PopoverBase(c, trigger, &a.Sim.NetPopoverOpen, func(panel ui.Element) {
		panel.
			Width(368).
			Padding(10).
			Gap(8).
			Radius(8).
			Background(Colors.Chrome).
			Border(1, Colors.Border).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, icWifi).FontSize(12.5).TextColor(Colors.Accent)
					ui.Text(c, "Virtual Wi-Fi & LAN Bridge").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if st.Station || st.AccessPoint {
						lbl := "Linked"
						if st.Address != "" {
							lbl = st.Address
						}
						statusChip(c, lbl, Colors.SuccessBg, Colors.Success)
					} else {
						statusChip(c, "Idle", Colors.Surface, Colors.TextDim)
					}
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.NetPopoverOpen = false
					}
				})

				ui.Scroll(c).FillWidth().MaxHeight(500).Children(func() {
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						// Live link telemetry
						ui.Column(c).FillWidth().Padding(6, 8).Gap(3).Radius(5).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
							ui.Text(c, fmt.Sprintf("Open AP: \"lioslab\"  ·  WPA2: %q", a.Sim.WifiSSID)).Font("monospace").FontSize(10).TextColor(Colors.TextMuted)
							addrTxt := "No DHCP lease yet"
							if st.Address != "" {
								addrTxt = fmt.Sprintf("Board IP: %s  ·  GW: %s", st.Address, st.Gateway)
							}
							ui.Text(c, fmt.Sprintf("%s  ·  TX %d / RX %d", addrTxt, st.TxPackets, st.RxPackets)).
								Font("monospace").FontSize(10).TextColor(Colors.Accent)
						})

						// Wi-Fi AP Settings & Host Bridge toggle
						ui.Row(c).FillWidth().Gap(6).Children(func() {
							ui.Column(c).Grow(1).Gap(2).Children(func() {
								ui.Text(c, "WPA2 SSID").FontSize(10).TextColor(Colors.TextMuted)
								ui.TextInput(c, &a.Sim.WifiSSID).Placeholder("lioslab-wpa").FillWidth()
							})
							ui.Column(c).Grow(1).Gap(2).Children(func() {
								ui.Text(c, "WPA2 Password").FontSize(10).TextColor(Colors.TextMuted)
								ui.TextInput(c, &a.Sim.WifiPassword).Placeholder("lioslab123").FillWidth()
							})
						})
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Column(c).Grow(1).Children(func() {
								ui.Text(c, "Real Host Network Bridge").FontSize(11).FontWeight(500).TextColor(Colors.Text)
								ui.Text(c, "Allow board to reach your LAN & internet via DNS/TCP/UDP").FontSize(10).TextColor(Colors.TextDim)
							})
							if ui.Switch(c, &a.Sim.WifiBridgeHost).Changed() {
								a.applySimWifiSettings(b)
							}
							if zedGhostBtn(c, icCheck, "Apply", false).Clicked() {
								a.applySimWifiSettings(b)
							}
						})

						// LAN Port Forwarder (Host 0.0.0.0:port -> Board :port for HTTP, WebSocket, SSE, raw TCP)
						ui.Column(c).FillWidth().Padding(6, 8).Gap(5).Radius(5).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, "LAN PORT FORWARDING").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim).Grow(1)
								ui.Text(c, "Host LAN: "+st.HostLANIP).Font("monospace").FontSize(9.5).TextColor(Colors.Accent)
							})
							ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "Host").FontSize(10).TextColor(Colors.TextMuted)
								ui.TextInput(c, &a.Sim.NetFwdHostPort).Placeholder("8080").Width(54)
								ui.Text(c, "→").FontSize(11).TextColor(Colors.TextDim)
								ui.Text(c, "Board").FontSize(10).TextColor(Colors.TextMuted)
								ui.TextInput(c, &a.Sim.NetFwdBoardPort).Placeholder("80").Width(46)
								scopeLbl := "Local"
								scopeTip := "Bind 127.0.0.1 only (click to expose on Wi-Fi LAN 0.0.0.0)"
								if a.Sim.NetFwdLANExpose {
									scopeLbl = "LAN"
									scopeTip = "Bind 0.0.0.0 so phones/laptops on same Wi-Fi LAN can connect"
								}
								if zedGhostBtn(c, nil, scopeLbl, a.Sim.NetFwdLANExpose).Tooltip(scopeTip).Clicked() {
									a.Sim.NetFwdLANExpose = !a.Sim.NetFwdLANExpose
								}
								if zedGhostBtn(c, icPlus, "Add", false).Tooltip("Start TCP Port Forwarder (HTTP / WebSocket / Raw TCP)").Clicked() {
									hp, herr := strconv.Atoi(strings.TrimSpace(a.Sim.NetFwdHostPort))
									bp, berr := strconv.Atoi(strings.TrimSpace(a.Sim.NetFwdBoardPort))
									if herr != nil || hp < 1 || hp > 65535 || berr != nil || bp < 1 || bp > 65535 {
										a.queueToast("Invalid Port", "Use host & board ports between 1 and 65535.", true)
									} else if actual, err := b.Net.AddPortForward(uint16(hp), uint16(bp), a.Sim.NetFwdLANExpose); err != nil {
										a.queueToast("Port Forward Failed", err.Error(), true)
									} else {
										hostDisp := "127.0.0.1"
										if a.Sim.NetFwdLANExpose {
											hostDisp = st.HostLANIP
										}
										a.queueToast("LAN Forward Ready", fmt.Sprintf("http://%s:%d → board :%d", hostDisp, actual, bp), false)
										// Auto-increment default host port for quick multi-port setup (8080 -> 8081)
										a.Sim.NetFwdHostPort = strconv.Itoa(int(actual) + 1)
									}
								}
							})

							if len(st.Forwards) == 0 {
								ui.Text(c, "Forward any board TCP/WebServer/WebSocket port (e.g. :8080 → :80) so your browser or phone on the same Wi-Fi can open it.").
									FontSize(9.5).TextColor(Colors.TextDim)
							} else {
								for _, fw := range st.Forwards {
									f := fw
									hostDisp := "127.0.0.1"
									if f.LANExpose {
										hostDisp = st.HostLANIP
									}
									urlStr := fmt.Sprintf("http://%s:%d", hostDisp, f.HostPort)
									ui.Row(c).Key(int(f.HostPort)).FillWidth().Padding(3, 5).Gap(4).Radius(4).Background(Colors.Dock).Border(1, Colors.BorderSub).AlignItems(ui.Center).Children(func() {
										ui.Box(c).Width(6).Height(6).Radius(3).Background(Colors.Success)
										ui.Text(c, fmt.Sprintf("%s:%d → :%d", hostDisp, f.HostPort, f.BoardPort)).
											Font("monospace").FontSize(9.5).TextColor(Colors.Text).NoWrap().Grow(1)
										if f.ActiveConns > 0 {
											statusChip(c, fmt.Sprintf("%d", f.ActiveConns), Colors.AccentBg, Colors.Accent)
										}
										if zedGhostBtn(c, nil, "Open", false).Tooltip("Open " + urlStr + " in browser").Clicked() {
											a.openMarkdownLink(urlStr)
										}
										if zedIconBtn(c, icCopy, "Copy "+urlStr, false).Clicked() {
											mygo.Clipboard.WriteText(urlStr)
											a.queueToast("Copied LAN URL", urlStr, false)
										}
										if zedIconBtn(c, icClose, "Stop Forward", false).Clicked() {
											b.Net.RemovePortForward(f.HostPort)
										}
									})
								}
							}
						})

						// Interactive HTTP / UDP Board Tester
						ui.Column(c).FillWidth().Padding(6, 8).Gap(5).Radius(5).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
							ui.Text(c, "BOARD HTTP TESTER").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim)
							ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
								zedSelect(c, &a.Sim.NetHTTPMethod, []string{"GET", "POST", "PUT"}, nil, "HTTP Method")
								ui.TextInput(c, &a.Sim.NetHTTPPath).Placeholder("/").Grow(1)
								ui.TextInput(c, &a.Sim.NetHTTPPort).Placeholder("80").Width(44)
								if zedGhostBtn(c, icSend, "Send", false).Tooltip("Send HTTP request to simulated board").Clicked() {
									pNum := uint16(80)
									if n, err := strconv.Atoi(strings.TrimSpace(a.Sim.NetHTTPPort)); err == nil && n > 0 && n < 65536 {
										pNum = uint16(n)
									}
									if err := b.Net.SendHTTP(a.Sim.NetHTTPMethod, a.Sim.NetHTTPPath, a.Sim.NetHTTPBody, pNum); err != nil {
										a.queueToast("Virtual Wi-Fi", err.Error(), true)
									}
								}
							})
							if st.LastHTTPStatus != "" {
								ui.Text(c, st.LastHTTPStatus).Font("monospace").FontSize(10).TextColor(Colors.Success)
							}
							if st.LastHTTPBody != "" {
								preview := st.LastHTTPBody
								if len(preview) > 220 {
									preview = preview[:220] + "…"
								}
								ui.Text(c, preview).Font("monospace").FontSize(10).TextColor(Colors.TextMuted)
							}
						})

						// UDP Injector
						ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "UDP").FontSize(10.5).TextColor(Colors.TextMuted)
							ui.TextInput(c, &a.Sim.NetUDPPort).Placeholder("1234").Width(52)
							ui.TextInput(c, &a.Sim.NetUDPPayload).Placeholder("payload…").Grow(1)
							if zedGhostBtn(c, nil, "Inject", false).Tooltip("Inject UDP datagram into board").Clicked() {
								pNum := uint16(1234)
								if n, err := strconv.Atoi(strings.TrimSpace(a.Sim.NetUDPPort)); err == nil && n > 0 && n < 65536 {
									pNum = uint16(n)
								}
								if err := b.Net.SendUDP(pNum, []byte(a.Sim.NetUDPPayload)); err != nil {
									a.queueToast("Virtual Wi-Fi", err.Error(), true)
								}
							}
						})

						// ESP-NOW Peer Simulator (802.11 Action Frame TX/RX without AP association)
						ui.Column(c).FillWidth().Padding(6, 8).Gap(5).Radius(5).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, "ESP-NOW PEER").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim).Grow(1)
								ui.Text(c, fmt.Sprintf("TX %d · RX %d", st.EspNowTx, st.EspNowRx)).Font("monospace").FontSize(9.5).TextColor(Colors.TextMuted).NoWrap()
							})
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, "Echo TX back as peer 02:4c:49:4f:00:e0").FontSize(10).TextColor(Colors.TextMuted).Grow(1)
								a.Sim.NetEspNowEcho = st.EspNowEcho
								if ui.Switch(c, &a.Sim.NetEspNowEcho).Changed() {
									b.Net.SetEspNowEcho(a.Sim.NetEspNowEcho)
								}
							})
							ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
								ui.TextInput(c, &a.Sim.NetEspNowPayload).Placeholder("ESP-NOW payload…").Grow(1)
								if zedGhostBtn(c, icSend, "Inject", false).Tooltip("Inject ESP-NOW packet into board (works without Wi-Fi AP)").Clicked() {
									payload := []byte(a.Sim.NetEspNowPayload)
									if len(payload) == 0 {
										payload = []byte("ping")
									}
									b.Net.SendEspNow(sim.VirtualEspNowPeerMAC, [6]byte{}, payload)
								}
							})
						})

						// Compact Network Event Log
						if len(st.Log) > 0 {
							ui.Scroll(c).FillWidth().MaxHeight(96).Padding(4, 6).Radius(4).Background(Colors.EditorBg).Border(1, Colors.BorderSub).Children(func() {
								ui.Column(c).FillWidth().Gap(2).Children(func() {
									start := max(0, len(st.Log)-20)
									for i := start; i < len(st.Log); i++ {
										ui.Text(c, st.Log[i]).Key(i).Font("monospace").FontSize(9.5).TextColor(Colors.TextMuted)
									}
								})
							})
						}
					})
				})
			})
	})
}

func (a *App) applySimWifiSettings(b *sim.Bench) {
	if b == nil || b.Net == nil {
		return
	}
	cfg := sim.WifiSettings{
		SSID:          strings.TrimSpace(a.Sim.WifiSSID),
		Password:      a.Sim.WifiPassword,
		APPassword:    a.Sim.WifiAPPassword,
		BridgeHostNet: a.Sim.WifiBridgeHost,
	}
	b.Net.UpdateSettings(cfg)
	if b.Engine != nil {
		b.Engine.SetWifiSSID(cfg.SSID)
	}
}

// renderSimBTPopover renders Virtual Bluetooth / BLE HCI status, Virtual Phone Connect/Disconnect,
// discovered GATT services & characteristics (Read/Write/Notify), and HCI log.
func (a *App) renderSimBTPopover(c *ui.Context, b *sim.Bench) {
	if b == nil || b.BT == nil {
		return
	}
	st := b.BT.Status()
	active := a.Sim.BTPopoverOpen || st.Advertising || st.PhoneState == "connected"
	tip := "Virtual Bluetooth / BLE (Virtual Phone, GATT Read/Write/Notify)"
	if st.PhoneState == "connected" {
		tip = "Virtual BLE · Phone Connected"
	} else if st.Advertising {
		tip = "Virtual BLE · Advertising " + st.AdvName
	}
	trigger := zedIconBtn(c, icBluetooth, tip, active)
	if trigger.Clicked() {
		a.Sim.BTPopoverOpen = !a.Sim.BTPopoverOpen
	}

	ui.PopoverBase(c, trigger, &a.Sim.BTPopoverOpen, func(panel ui.Element) {
		panel.
			Width(340).
			Padding(10).
			Gap(8).
			Radius(8).
			Background(Colors.Chrome).
			Border(1, Colors.Border).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, icBluetooth).FontSize(12.5).TextColor(Colors.Accent)
					ui.Text(c, "Virtual Bluetooth / BLE").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if st.PhoneState == "connected" {
						statusChip(c, "Connected", Colors.SuccessBg, Colors.Success)
					} else if st.Advertising {
						statusChip(c, "Advertising", Colors.AccentBg, Colors.Accent)
					} else if st.On {
						statusChip(c, "HCI Ready", Colors.Surface, Colors.TextMuted)
					} else {
						statusChip(c, "Off", Colors.Surface, Colors.TextDim)
					}
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.BTPopoverOpen = false
					}
				})

				// Radio & Virtual Phone controls
				ui.Column(c).FillWidth().Padding(6, 8).Gap(4).Radius(5).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
					advLabel := "Not advertising yet"
					if st.Advertising {
						advLabel = fmt.Sprintf("Adv: %q (%s)", st.AdvName, st.Address)
					} else if st.On {
						advLabel = fmt.Sprintf("BLE MAC: %s (idle)", st.Address)
					}
					ui.Text(c, advLabel).Font("monospace").FontSize(10).TextColor(Colors.TextMuted)
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						if st.PhoneState == "connected" {
							if zedGhostBtn(c, icStop, "Disconnect Virtual Phone", true).Clicked() {
								b.BT.DisconnectPhone()
							}
						} else {
							if accentPill(c, "Connect Virtual Phone", Colors.AccentBg, Colors.Accent, !st.On).Clicked() {
								b.BT.ConnectPhone()
							}
						}
					})
				})

				// GATT Write payload input + discovered Services & Characteristics
				if st.PhoneState == "connected" {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Write Value").FontSize(10.5).TextColor(Colors.TextMuted)
						ui.TextInput(c, &a.Sim.BTWritePayload).Placeholder("UTF-8 payload…").Grow(1)
					})
					if len(st.Services) == 0 {
						ui.Text(c, "Discovering GATT services & characteristics…").FontSize(10.5).TextColor(Colors.TextDim)
					} else {
						ui.Scroll(c).FillWidth().MaxHeight(150).Children(func() {
							ui.Column(c).FillWidth().Gap(6).Children(func() {
								for _, svc := range st.Services {
									s := svc
									ui.Column(c).Key(s.UUID).FillWidth().Padding(5, 7).Gap(3).Radius(4).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
										ui.Text(c, "Service "+s.UUID).Font("monospace").FontSize(10).FontWeight(600).TextColor(Colors.Accent)
										for _, ch := range s.Chars {
											cItem := ch
											ui.Row(c).Key(int(cItem.ValueHandle)).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
												ui.Column(c).Grow(1).MinWidth(0).Children(func() {
													ui.Text(c, fmt.Sprintf("%s (0x%04x)", cItem.UUID, cItem.ValueHandle)).Font("monospace").FontSize(9.5).TextColor(Colors.Text).NoWrap()
													if cItem.LastValue != "" {
														ui.Text(c, cItem.LastValue).Font("monospace").FontSize(9.5).TextColor(Colors.Success).NoWrap()
													}
												})
												if cItem.Props&0x02 != 0 { // Read
													if zedGhostBtn(c, nil, "Read", false).Clicked() {
														b.BT.ReadCharacteristic(cItem.ValueHandle)
													}
												}
												if cItem.Props&(0x04|0x08) != 0 { // Write / WriteNR
													if zedGhostBtn(c, nil, "Write", false).Clicked() {
														b.BT.WriteCharacteristic(cItem.ValueHandle, []byte(a.Sim.BTWritePayload))
													}
												}
											})
										}
									})
								}
							})
						})
					}
				}

				if len(st.Log) > 0 {
					ui.Scroll(c).FillWidth().MaxHeight(90).Padding(4, 6).Radius(4).Background(Colors.EditorBg).Border(1, Colors.BorderSub).Children(func() {
						ui.Column(c).FillWidth().Gap(2).Children(func() {
							start := max(0, len(st.Log)-20)
							for i := start; i < len(st.Log); i++ {
								ui.Text(c, st.Log[i]).Key(i).Font("monospace").FontSize(9.5).TextColor(Colors.TextMuted)
							}
						})
					})
				}
			})
	})
}

// renderSimAudioPopover renders I2S Speaker (MAX98357A / Buzzer) and I2S Mic (INMP441) controls + live VU meters.
func (a *App) renderSimAudioPopover(c *ui.Context, b *sim.Bench) {
	if b == nil || b.Audio == nil {
		return
	}
	st := b.Audio.Snapshot(b.Engine)
	active := a.Sim.AudioPopoverOpen || st.SpeakerVU > 10 || st.MicMode == sim.MicModeLive
	trigger := zedIconBtn(c, icVolume, "Virtual Audio: I2S Speaker (MAX98357A / Buzzer) & Mic (INMP441)", active)
	if trigger.Clicked() {
		a.Sim.AudioPopoverOpen = !a.Sim.AudioPopoverOpen
		if a.Sim.AudioPopoverOpen {
			a.Sim.AudioVol = float64(st.SpeakerVol)
			a.Sim.AudioMicFreq = strconv.Itoa(int(st.MicFreqHz))
		}
	}

	ui.PopoverBase(c, trigger, &a.Sim.AudioPopoverOpen, func(panel ui.Element) {
		panel.
			Width(340).
			Padding(10).
			Gap(8).
			Radius(8).
			Background(Colors.Chrome).
			Border(1, Colors.Border).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, icVolume).FontSize(12.5).TextColor(Colors.Accent)
					ui.Text(c, "I2S Audio (Speaker & Mic)").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if st.SpeakerMuted {
						statusChip(c, "Muted", Colors.WarningBg, Colors.Warning)
					} else {
						statusChip(c, fmt.Sprintf("%d%%", st.SpeakerVol), Colors.SuccessBg, Colors.Success)
					}
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.AudioPopoverOpen = false
					}
				})

				// Speaker section (MAX98357A + Buzzer)
				ui.Column(c).FillWidth().Padding(6, 8).Gap(5).Radius(5).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, fmt.Sprintf("SPEAKER OUT · %d Hz", st.TxRate)).Font("monospace").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim).Grow(1)
						muteLbl := "Mute"
						if st.SpeakerMuted {
							muteLbl = "Unmute"
						}
						if zedGhostBtn(c, nil, muteLbl, st.SpeakerMuted).Clicked() {
							b.Audio.SetSpeaker(b.Engine, !st.SpeakerMuted, uint32(a.Sim.AudioVol))
						}
					})
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, "Vol").FontSize(10).TextColor(Colors.TextMuted)
						if ui.Slider(c, &a.Sim.AudioVol, 0, 100).Grow(1).Changed() {
							b.Audio.SetSpeaker(b.Engine, st.SpeakerMuted, uint32(a.Sim.AudioVol))
						}
						ui.Text(c, fmt.Sprintf("%d%%", int(a.Sim.AudioVol))).Font("monospace").FontSize(10).TextColor(Colors.TextMuted).Width(32)
					})
					// Speaker VU meter bar
					spkW := float32(st.SpeakerVU) / 1000.0
					if spkW > 1 {
						spkW = 1
					}
					ui.Box(c).FillWidth().Height(5).Radius(3).Background(Colors.EditorBg).Clip().Children(func() {
						if spkW > 0.01 {
							ui.Box(c).Width(304 * spkW).FillHeight().Background(Colors.Success)
						}
					})
				})

				// Microphone section (INMP441)
				ui.Column(c).FillWidth().Padding(6, 8).Gap(5).Radius(5).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
					ui.Text(c, fmt.Sprintf("MICROPHONE IN (INMP441) · %d Hz", st.RxRate)).Font("monospace").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim)
					modes := []struct {
						id    uint32
						label string
					}{
						{sim.MicModeOff, "Off"},
						{sim.MicModeTone, "Tone"},
						{sim.MicModeNoise, "Noise"},
						{sim.MicModeLive, "Live Mic"},
						{sim.MicModeWAV, "WAV"},
					}
					ui.Row(c).FillWidth().Gap(3).Wrap().Children(func() {
						for _, m := range modes {
							mode := m
							if zedGhostBtn(c, nil, mode.label, st.MicMode == mode.id).Clicked() {
								freq := uint32(440)
								if n, err := strconv.Atoi(strings.TrimSpace(a.Sim.AudioMicFreq)); err == nil && n >= 50 && n <= 8000 {
									freq = uint32(n)
								}
								b.Audio.SetMicMode(b.Engine, mode.id, freq)
							}
						}
					})
					if st.MicMode == sim.MicModeTone {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "Tone Hz").FontSize(10).TextColor(Colors.TextMuted)
							ui.TextInput(c, &a.Sim.AudioMicFreq).Placeholder("440").Width(72)
							if zedGhostBtn(c, icCheck, "Set", false).Clicked() {
								if n, err := strconv.Atoi(strings.TrimSpace(a.Sim.AudioMicFreq)); err == nil && n >= 50 && n <= 8000 {
									b.Audio.SetMicMode(b.Engine, sim.MicModeTone, uint32(n))
								}
							}
						})
					}
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						if zedGhostBtn(c, icOpenFolder, "Load .WAV…", false).Tooltip("Load a 8/16-bit PCM .wav clip to feed into the simulated I2S microphone").Clicked() {
							a.pickSimAudioWAV(b)
						}
						if st.WavName != "" {
							ui.Text(c, fmt.Sprintf("%s (%.1fs)", st.WavName, st.WavDuration)).Font("monospace").FontSize(9.5).TextColor(Colors.Accent).NoWrap().Grow(1)
						}
					})
					// Mic VU meter bar
					micW := float32(st.MicVU) / 1000.0
					if micW > 1 {
						micW = 1
					}
					ui.Box(c).FillWidth().Height(5).Radius(3).Background(Colors.EditorBg).Clip().Children(func() {
						if micW > 0.01 {
							ui.Box(c).Width(304 * micW).FillHeight().Background(Colors.Accent)
						}
					})
				})
			})
	})
}

func (a *App) pickSimAudioWAV(b *sim.Bench) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.Win,
			Title:  "Select PCM .wav Audio Clip for Virtual Microphone",
		})
		if err != nil || len(paths) == 0 {
			return
		}
		err = b.Audio.LoadWAVFile(b.Engine, paths[0])
		a.updateUI(func() {
			if err != nil {
				a.queueToast("WAV Load Failed", err.Error(), true)
				return
			}
			a.queueToast("Virtual Mic WAV Loaded", filepath.Base(paths[0]), false)
		})
	}()
}

// renderSimCameraPopover renders OV2640 Camera Module controls, photo/pattern frame feed, and live preview.
func (a *App) renderSimCameraPopover(c *ui.Context, b *sim.Bench) {
	if b == nil || b.Camera == nil {
		return
	}
	st := b.Camera.Snapshot()
	active := a.Sim.CamPopoverOpen || st.Enabled
	trigger := zedIconBtn(c, icCamera, "Virtual Camera (OV2640 SCCB 0x30 + ESP32 LCD_CAM JPEG Feed)", active)
	if trigger.Clicked() {
		a.Sim.CamPopoverOpen = !a.Sim.CamPopoverOpen
	}

	ui.PopoverBase(c, trigger, &a.Sim.CamPopoverOpen, func(panel ui.Element) {
		panel.
			Width(320).
			Padding(10).
			Gap(8).
			Radius(8).
			Background(Colors.Chrome).
			Border(1, Colors.Border).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, icCamera).FontSize(12.5).TextColor(Colors.Accent)
					ui.Text(c, "OV2640 Camera Module").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if st.Enabled {
						statusChip(c, "0x30 Ready", Colors.SuccessBg, Colors.Success)
					} else {
						statusChip(c, "Off", Colors.Surface, Colors.TextDim)
					}
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.CamPopoverOpen = false
					}
				})

				// Enable toggle (also auto-enabled for ESP32-CAM / XIAO Sense / placed OV2640 part)
				camOn := st.Enabled
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Column(c).Grow(1).Children(func() {
						ui.Text(c, "OV2640 SCCB Sensor (I2C 0x30)").FontSize(11).FontWeight(500).TextColor(Colors.Text)
						ui.Text(c, "PID 0x2642 · 320×240 JPEG frame DMA").FontSize(9.5).TextColor(Colors.TextDim)
					})
					if ui.Switch(c, &camOn).Changed() {
						b.Camera.SetEnabled(b.Engine, camOn)
					}
				})

				// Live 160x120 preview frame
				if st.Preview != nil {
					if a.Sim.camPreviewSrc != st.Preview || a.Sim.camPreviewBmp == nil {
						a.Sim.camPreviewBmp = ui.NewBitmap(st.Preview)
						a.Sim.camPreviewSrc = st.Preview
					}
					ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(6).Radius(5).Background(Colors.EditorBg).Border(1, Colors.BorderSub).Gap(4).Children(func() {
						ui.Box(c).Width(160).Height(120).Draw(func(p *ui.Painter, r ui.Rect) {
							p.Image(a.Sim.camPreviewBmp, r, 1)
						})
						meta := st.SourceName
						if st.FrameBytes > 0 {
							meta = fmt.Sprintf("%s · %.1f KB JPEG", st.SourceName, float64(st.FrameBytes)/1024.0)
						}
						ui.Text(c, meta).Font("monospace").FontSize(9.5).TextColor(Colors.TextMuted)
					})
				}

				ui.Row(c).FillWidth().Gap(5).Wrap().Children(func() {
					if zedGhostBtn(c, icOpenFolder, "Load Photo…", false).Tooltip("Load a .jpg or .png photo (auto-resized to 320×240 JPEG <= 64 KB)").Clicked() {
						a.pickSimCameraImage(b)
					}
					if zedGhostBtn(c, icRefresh, "Cycle Bars", false).Tooltip("Push a new shifted color-bar JPEG frame").Clicked() {
						a.Sim.CamPatternShift++
						b.Camera.SetEnabled(b.Engine, true)
						_ = b.Camera.GenerateGradientFrame(b.Engine, a.Sim.CamPatternShift)
					}
					if zedGhostBtn(c, nil, "SMPTE", false).Tooltip("Revert to built-in SMPTE color-bars JPEG").Clicked() {
						b.Camera.ResetPattern(b.Engine)
					}
				})
			})
	})
}

func (a *App) pickSimCameraImage(b *sim.Bench) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.Win,
			Title:  "Select Image (.jpg / .png) for OV2640 Camera Feed",
		})
		if err != nil || len(paths) == 0 {
			return
		}
		b.Camera.SetEnabled(b.Engine, true)
		err = b.Camera.LoadImageFile(b.Engine, paths[0])
		a.updateUI(func() {
			if err != nil {
				a.queueToast("Camera Image Error", err.Error(), true)
				return
			}
			a.queueToast("Camera Frame Loaded", filepath.Base(paths[0])+" pushed to OV2640", false)
		})
	}()
}

// renderSimSDPopover renders Folder-Mounted FAT16 microSD Card controls & live root file browser.
func (a *App) renderSimSDPopover(c *ui.Context, b *sim.Bench) {
	if b == nil || b.SD == nil {
		return
	}
	st := b.SD.Snapshot()
	active := a.Sim.SDPopoverOpen || st.MountedDir != "" || st.Enabled
	tip := "Virtual microSD Card (FAT16 · Mount any local folder)"
	if st.MountedDir != "" {
		tip = "Virtual SD Card · Mounted: " + filepath.Base(st.MountedDir)
	}
	trigger := zedIconBtn(c, icSDCard, tip, active)
	if trigger.Clicked() {
		a.Sim.SDPopoverOpen = !a.Sim.SDPopoverOpen
	}

	ui.PopoverBase(c, trigger, &a.Sim.SDPopoverOpen, func(panel ui.Element) {
		panel.
			Width(340).
			Padding(10).
			Gap(8).
			Radius(8).
			Background(Colors.Chrome).
			Border(1, Colors.Border).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, icSDCard).FontSize(12.5).TextColor(Colors.Accent)
					ui.Text(c, "microSD Card (FAT16 · 16 MB)").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if st.MountedDir != "" {
						statusChip(c, "Folder Linked", Colors.SuccessBg, Colors.Success)
					} else if st.Enabled {
						statusChip(c, "In-Memory", Colors.AccentBg, Colors.Accent)
					} else {
						statusChip(c, "Off", Colors.Surface, Colors.TextDim)
					}
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.SDPopoverOpen = false
					}
				})

				// Mounted folder status & native OS folder picker
				ui.Column(c).FillWidth().Padding(6, 8).Gap(5).Radius(5).Background(Colors.Surface).Border(1, Colors.BorderSub).Children(func() {
					dirLbl := "No host folder mounted (using in-memory FAT16)"
					if st.MountedDir != "" {
						dirLbl = st.MountedDir
					}
					ui.Text(c, dirLbl).Font("monospace").FontSize(9.5).TextColor(Colors.TextMuted)
					ui.Row(c).FillWidth().Gap(5).Wrap().Children(func() {
						if accentPill(c, "Mount Folder…", Colors.AccentBg, Colors.Accent, false).Tooltip("Mount any local folder onto the virtual FAT16 microSD card (two-way sync)").Clicked() {
							a.pickSimSDFolder(b)
						}
						if st.MountedDir != "" {
							if zedGhostBtn(c, icRefresh, "Reload", false).Tooltip("Re-read files from mounted folder into SD card").Clicked() {
								if err := b.SD.MountFolder(b.Engine, st.MountedDir, b.SDCardCSPad()); err != nil {
									a.queueToast("SD Reload Failed", err.Error(), true)
								}
							}
							if zedGhostBtn(c, icClose, "Unmount", false).Clicked() {
								b.SD.UnmountFolder(b.Engine, b.HasSDCard(), b.SDCardCSPad())
							}
						}
					})
				})

				// Live root files on the virtual SD card
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprintf("CARD FILES (%d)", len(st.Files))).FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim).Grow(1)
						if st.Writes > 0 {
							ui.Text(c, fmt.Sprintf("%d sector writes synced", st.Writes)).Font("monospace").FontSize(9.5).TextColor(Colors.Success)
						}
					})
					ui.Scroll(c).FillWidth().MaxHeight(130).Padding(4, 6).Radius(4).Background(Colors.EditorBg).Border(1, Colors.BorderSub).Children(func() {
						ui.Column(c).FillWidth().Gap(2).Children(func() {
							if len(st.Files) == 0 {
								ui.Text(c, "(empty card)").Font("monospace").FontSize(10).TextColor(Colors.TextDim)
							} else {
								for _, f := range st.Files {
									ui.Row(c).Key(f.Name).FillWidth().AlignItems(ui.Center).Children(func() {
										ui.Text(c, f.Name).Font("monospace").FontSize(10).TextColor(Colors.Text).Grow(1).NoWrap()
										ui.Text(c, fmt.Sprintf("%d B", f.Size)).Font("monospace").FontSize(9.5).TextColor(Colors.TextDim).NoWrap()
									})
								}
							}
						})
					})
				})
			})
	})
}

func (a *App) pickSimSDFolder(b *sim.Bench) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.Win,
			Title:             "Choose Folder to Mount as Virtual microSD Card (FAT16)",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		err = b.SD.MountFolder(b.Engine, paths[0], b.SDCardCSPad())
		a.updateUI(func() {
			if err != nil {
				a.queueToast("SD Mount Failed", err.Error(), true)
				return
			}
			a.queueToast("SD Card Mounted", filepath.Base(paths[0])+" linked to virtual microSD", false)
		})
	}()
}

// renderSimBoardPicker renders a fixed-height searchable dropdown filtered strictly to
// simulator boards compatible with the active PlatformIO environment's MCU (or all boards when no project is open).
func (a *App) renderSimBoardPicker(c *ui.Context, b *sim.Bench) {
	compat := a.simBoardCompat()
	tip := "Switch Simulated Board"
	if compat.PlatformIOBoard != "" {
		if compat.Supported {
			tip = fmt.Sprintf("Compatible %s boards for %s (%d available)", compat.ChipLabel, compat.PlatformIOBoard, len(compat.Boards))
		} else {
			tip = compat.Reason
		}
	}
	trigger := ui.ButtonBase(c).
		Height(24).Padding(0, 6).Gap(5).Radius(4).
		AlignItems(ui.Center).Cursor(ui.CursorPointer).
		Label("Change Simulated Board").
		Tooltip(tip)
	if trigger.Hovered() || a.Sim.BoardPickerOpen {
		trigger.Background(Colors.SurfaceHov)
	}
	trigger.Children(func() {
		ui.Icon(c, icCpu).FontSize(12).TextColor(Colors.TextMuted)
		lbl := b.Board.Name
		if compat.PlatformIOBoard != "" && !compat.Supported {
			lbl = compat.PlatformIOBoard + " (No Sim)"
		}
		ui.Text(c, lbl).FontSize(11.5).TextColor(Colors.Text).NoWrap()
		ui.Icon(c, icChevronDown).FontSize(10).TextColor(Colors.TextDim)
	})
	if trigger.Clicked() {
		a.Sim.BoardPickerOpen = !a.Sim.BoardPickerOpen
		if a.Sim.BoardPickerOpen {
			a.Sim.BoardSearch = ""
			a.Sim.BoardScroll.Y = 0
			a.Sim.focusBoardPicker = true
		}
	}

	ui.PopoverBase(c, trigger, &a.Sim.BoardPickerOpen, func(panel ui.Element) {
		panel.
			Width(310).
			Height(328).
			Padding(8).
			Gap(6).
			Radius(8).
			Background(Colors.Surface).
			Border(1, Colors.Border).
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.52)).
			Clip().
			Children(func() {
				// Compatibility banner when an active PlatformIO board restricts MCU target
				if compat.PlatformIOBoard != "" {
					if compat.Supported {
						ui.Row(c).FillWidth().Padding(4, 7).Radius(4).Background(Colors.Dock).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Box(c).Grow(1).MinWidth(0).Clip().Children(func() {
								ui.Text(c, fmt.Sprintf("Compatible with %s", compat.PlatformIOBoard)).
									FontSize(10.5).TextColor(Colors.TextMuted).NoWrap().Ellipsis("…")
							})
							ui.Box(c).Padding(1, 5).Radius(3).Background(Colors.Selected).Shrink(0).Children(func() {
								ui.Text(c, compat.ChipLabel).Font("monospace").FontSize(9.5).TextColor(Colors.Accent).NoWrap()
							})
						})
					} else {
						ui.Column(c).FillWidth().Padding(8, 9).Radius(5).Background(Colors.DangerBg).Border(1, Colors.Danger).Gap(4).Shrink(0).Children(func() {
							ui.Text(c, "Board Not Supported in Simulator").FontSize(11).FontWeight(600).TextColor(Colors.Danger)
							ui.Text(c, compat.Reason).FontSize(10.5).TextColor(Colors.TextMuted)
							ui.Text(c, "Switch active env in platformio.ini to a supported MCU (ESP32, C3, S3, C6, H2, P4, Uno/Nano/Mega/ATtiny85, Pico/Pico2, STM32F103/F411, micro:bit).").
								FontSize(10).TextColor(Colors.TextDim)
						})
						return
					}
				}

				boards := compat.Boards
				if len(boards) == 0 {
					boards = sim.BoardCatalog()
				}
				q := strings.ToLower(strings.TrimSpace(a.Sim.BoardSearch))
				filtered := make([]*sim.BoardDef, 0, len(boards))
				for _, bd := range boards {
					if q == "" || strings.Contains(strings.ToLower(bd.Name+" "+bd.ID+" "+bd.Family+" "+bd.Chip), q) {
						filtered = append(filtered, bd)
					}
				}

				// Search bar row
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ph := "Search boards (esp32, uno, pico, stm32…)"
					if compat.PlatformIOBoard != "" {
						ph = fmt.Sprintf("Filter %s compatible boards…", compat.ChipLabel)
					}
					inp := ui.TextInput(c, &a.Sim.BoardSearch).
						Placeholder(ph).
						Grow(1).MinWidth(0)
					if a.Sim.focusBoardPicker {
						inp.AutoFocus()
						a.Sim.focusBoardPicker = false
					}
					if inp.Submitted() && len(filtered) > 0 {
						a.SwitchSimBoard(filtered[0].ID)
						a.Sim.BoardPickerOpen = false
						return
					}
					ui.Text(c, fmt.Sprintf("%d", len(filtered))).
						Font("monospace").FontSize(10).TextColor(Colors.TextDim).NoWrap()
				})

				// Fixed-height scrollable board list (strictly clipped inside the popover)
				ui.Scroll(c).TrackScroll(&a.Sim.BoardScroll).Grow(1).FillWidth().MinHeight(0).Clip().Children(func() {
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						if len(filtered) == 0 {
							ui.Box(c).FillWidth().Padding(14, 8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, fmt.Sprintf("No boards matching %q", a.Sim.BoardSearch)).
									FontSize(11).TextColor(Colors.TextMuted)
							})
							return
						}
						for _, bd := range filtered {
							board := bd
							active := board.ID == b.Board.ID
							row := ui.ButtonBase(c).
								Key(board.ID).
								FillWidth().
								Padding(5, 8).
								Gap(6).
								Radius(5).
								AlignItems(ui.Center).
								Justify(ui.Start).
								Cursor(ui.CursorPointer)
							fg := Colors.Text
							if active {
								row.Background(Colors.Selected)
								fg = Colors.Accent
							} else if row.Hovered() {
								row.Background(Colors.SurfaceHov)
							}
							row.Children(func() {
								ui.Box(c).Grow(1).MinWidth(0).Clip().Children(func() {
									ui.Text(c, board.Name).FontSize(11.5).FontWeight(map[bool]int{true: 600, false: 400}[active]).TextColor(fg).NoWrap().Ellipsis("…")
								})
								chipLbl := strings.ToUpper(board.Chip)
								if chipLbl == "" {
									chipLbl = strings.ToUpper(board.Family)
								}
								ui.Box(c).Padding(1, 5).Radius(3).Background(Colors.Dock).Shrink(0).Children(func() {
									ui.Text(c, chipLbl).Font("monospace").FontSize(9).TextColor(Colors.TextDim).NoWrap()
								})
							})
							if row.Clicked() {
								a.SwitchSimBoard(board.ID)
								a.Sim.BoardPickerOpen = false
							}
						}
					})
				})
			})
	})
}

// buildRoundedWirePath builds a smooth Lioslab-web orthogonal SVG path (MoveTo/LineTo/QuadTo radius=4)
// for crisp GPU rendering via MyGo's Painter.StrokePath with round caps and joins.
func buildRoundedWirePath(pts []sim.Pt, cornerRadius float32, tx, ty func(float32) float32) *ui.Path {
	p := (&ui.Path{}).Cap(ui.RoundCap).Join(ui.RoundJoin)
	if len(pts) == 0 {
		return p
	}
	p.MoveTo(tx(pts[0].X), ty(pts[0].Y))
	for i := 1; i < len(pts)-1; i++ {
		prev, cur, next := pts[i-1], pts[i], pts[i+1]
		px, py := tx(prev.X), ty(prev.Y)
		cx, cy := tx(cur.X), ty(cur.Y)
		nx, ny := tx(next.X), ty(next.Y)
		d1 := float32(math.Hypot(float64(cx-px), float64(cy-py)))
		d2 := float32(math.Hypot(float64(nx-cx), float64(ny-cy)))
		r := min(cornerRadius, min(d1*0.45, d2*0.45))
		if r > 0.5 && d1 > 0.01 && d2 > 0.01 {
			x1 := cx - ((cx-px)/d1)*r
			y1 := cy - ((cy-py)/d1)*r
			x2 := cx + ((nx-cx)/d2)*r
			y2 := cy + ((ny-cy)/d2)*r
			p.LineTo(x1, y1).QuadTo(cx, cy, x2, y2)
		} else {
			p.LineTo(cx, cy)
		}
	}
	end := pts[len(pts)-1]
	p.LineTo(tx(end.X), ty(end.Y))
	return p
}

// voltageColorForMV matches Lioslab web's live wire voltage coloring (warm orange-red HIGH, cool blue LOW, grey floating).
func voltageColorForMV(mv int, ok bool, vccMV int) ui.Color {
	if !ok {
		return ui.RGB(138, 138, 146)
	}
	if vccMV <= 0 {
		vccMV = 3300
	}
	ratio := float32(mv) / float32(vccMV)
	if ratio > 0.5 {
		return ui.RGB(239, 98, 68)
	}
	return ui.RGB(72, 152, 238)
}

func (a *App) renderSimBenchCanvas(c *ui.Context, b *sim.Bench, d *sim.Diagram) {
	// Ensure OLED/TFT peripheral structs exist lazily ONLY when such a display is on the bench.
	hasOLED := b.HasOLED()
	hasTFT := b.HasTFT()
	if hasOLED {
		b.WithReadLock(func() {
			if b.OLED == nil {
				b.OLED = sim.NewSSD1306(0x3C)
			}
		})
	} else if a.Sim.oledBmp != nil {
		a.Sim.oledRGBA = nil
		a.Sim.oledBmp = nil
	}
	if hasTFT {
		b.WithReadLock(func() {
			if b.TFT == nil {
				b.TFT = sim.NewSPITFT(240, 240)
			}
		})
	} else if a.Sim.tftBmp != nil {
		a.Sim.tftBmp = nil
	}

	const padX float32 = 22
	const padY float32 = 20
	z := a.Sim.Zoom
	if z < 0.35 || z > 3.0 {
		z = 1.0
		a.Sim.Zoom = 1.0
	}
	ox := padX + a.Sim.PanX
	oy := padY + a.Sim.PanY
	toWorld := func(cx, cy float32) (float32, float32) {
		return (cx - ox) / z, (cy - oy) / z
	}
	toCanvas := func(wx, wy float32) (float32, float32) {
		return ox + wx*z, oy + wy*z
	}

	// Keyboard controls matching Lioslab web (Esc, Backspace/Delete, R rotate/flip, Space flip)
	if c.KeyDown(ui.KeyEscape) {
		if a.Sim.WiringFrom != "" {
			a.Sim.cancelWiring()
		} else if a.Sim.SelectionMode != "" {
			a.Sim.SelectionMode = ""
		} else {
			a.Sim.clearSelection()
		}
	}
	if c.KeyDown(ui.KeyBackspace) || c.KeyDown(ui.KeyDelete) {
		if a.Sim.WiringFrom != "" {
			if len(a.Sim.WiringVia) > 0 {
				a.Sim.WiringVia = a.Sim.WiringVia[:len(a.Sim.WiringVia)-1]
				a.Sim.WiringFlip = false
			} else {
				a.Sim.cancelWiring()
			}
		} else if a.Sim.SelectedWire >= 0 && a.Sim.SelectedWire < len(d.Wires) {
			if !a.blockSimEditIfRunning() {
				d.Wires = append(d.Wires[:a.Sim.SelectedWire], d.Wires[a.Sim.SelectedWire+1:]...)
				a.Sim.clearSelection()
				b.MarkDirty()
				_ = sim.SaveDiagram(a.ProjectDir, d)
			}
		} else if a.Sim.SelectedPart != "" {
			a.RemoveSimComponent(a.Sim.SelectedPart)
		}
	}
	if c.KeyDown(ui.KeyR) {
		if a.Sim.WiringFrom != "" {
			a.Sim.WiringFlip = !a.Sim.WiringFlip
		} else if a.Sim.SelectedPart != "" || a.Sim.SelectedBoard {
			a.RotateSimSelection()
		}
	}
	if a.Sim.WiringFrom != "" && c.KeyDown(ui.KeySpace) {
		a.Sim.WiringFlip = !a.Sim.WiringFlip
	}

	// Build obstacle rects & terminal lookup in pure WORLD coordinates (accounting for board position & 90° rotation!)
	bd := b.Board
	boardBounds := sim.RotatedBounds(d.BoardX, d.BoardY, bd.Width, bd.Height, d.BoardRotate)
	obstacles := make([]sim.Rect, 0, len(d.Parts)+1)
	obstacles = append(obstacles, sim.Rect{X: boardBounds.X + 4, Y: boardBounds.Y + 4, W: max(4, boardBounds.W-8), H: max(4, boardBounds.H-8)})
	for _, inst := range d.Parts {
		if spec, ok := sim.PartSpecByType(inst.Type); ok {
			rb := sim.RotatedBounds(inst.X, inst.Y, spec.Width, spec.Height, inst.Rotate)
			obstacles = append(obstacles, sim.Rect{X: rb.X + 3, Y: rb.Y + 3, W: max(4, rb.W-6), H: max(4, rb.H-6)})
		}
	}

	worldTerm := func(term string) (sim.Pt, sim.Pt, string, bool) {
		if strings.HasPrefix(term, "board.") {
			if bp, ok := bd.FindPin(strings.TrimPrefix(term, "board.")); ok {
				px, py := sim.RotatePinPos(bp.X, bp.Y, bd.Width, bd.Height, d.BoardRotate)
				out := sim.RotateOutVec(sim.OutVector(bp.Side), d.BoardRotate)
				return sim.Pt{X: d.BoardX + px, Y: d.BoardY + py}, out, string(bp.Kind), true
			}
			return sim.Pt{}, sim.Pt{}, "", false
		}
		parts := strings.SplitN(term, ".", 2)
		if len(parts) != 2 {
			return sim.Pt{}, sim.Pt{}, "", false
		}
		for _, inst := range d.Parts {
			if inst.ID == parts[0] {
				if spec, ok := sim.PartSpecByType(inst.Type); ok {
					for _, pp := range spec.Pins {
						if pp.Name == parts[1] {
							lx, ly := sim.RotatePinPos(pp.X, pp.Y, spec.Width, spec.Height, inst.Rotate)
							cx, cy := spec.Width*0.5, spec.Height*0.5
							nx := (pp.X - cx) / max(cx, 1)
							ny := (pp.Y - cy) / max(cy, 1)
							var rawOut sim.Pt
							if math.Abs(float64(nx)) >= math.Abs(float64(ny)) {
								if nx >= 0 {
									rawOut = sim.Pt{X: 1, Y: 0}
								} else {
									rawOut = sim.Pt{X: -1, Y: 0}
								}
							} else {
								if ny >= 0 {
									rawOut = sim.Pt{X: 0, Y: 1}
								} else {
									rawOut = sim.Pt{X: 0, Y: -1}
								}
							}
							out := sim.RotateOutVec(rawOut, inst.Rotate)
							return sim.Pt{X: inst.X + lx, Y: inst.Y + ly}, out, pp.Kind, true
						}
					}
				}
			}
		}
		return sim.Pt{}, sim.Pt{}, "", false
	}

	// Route wires using Lioslab web's 2-pass router: manually-bent wires (`Via`) first, then auto-routed wires with parallel lanes!
	var keyB strings.Builder
	fmt.Fprintf(&keyB, "%s@%.0f,%.0f:%d", bd.ID, d.BoardX, d.BoardY, d.BoardRotate)
	for _, inst := range d.Parts {
		fmt.Fprintf(&keyB, "|%s:%s:%.0f,%.0f@%d", inst.ID, inst.Type, inst.X, inst.Y, inst.Rotate)
	}
	for _, w := range d.Wires {
		fmt.Fprintf(&keyB, ";%s>%s", w.From, w.To)
		for _, vp := range w.Via {
			fmt.Fprintf(&keyB, ",%.0f:%.0f", vp.X, vp.Y)
		}
	}
	cacheKey := keyB.String()
	routedWires := a.Sim.cachedWires
	if cacheKey != a.Sim.wireCacheKey || len(routedWires) != len(d.Wires) {
		routedWires = make([][]sim.Pt, len(d.Wires))
		var occupied []sim.WireSegment
		// Pass 1: register manually-bent wires first so auto-routed wires stay clear of them
		for i, w := range d.Wires {
			if len(w.Via) == 0 {
				continue
			}
			p0, _, _, ok0 := worldTerm(w.From)
			p1, _, _, ok1 := worldTerm(w.To)
			if !ok0 || !ok1 {
				continue
			}
			pts := make([]sim.Pt, 0, len(w.Via)+2)
			pts = append(pts, p0)
			pts = append(pts, w.Via...)
			pts = append(pts, p1)
			routedWires[i] = pts
			occupied = append(occupied, sim.SegmentsOf(pts)...)
		}
		// Pass 2: auto-route remaining wires with Lioslab parallel lane fanning per owner pair
		pairCount := map[string]int{}
		laneFor := func(from, to string) float32 {
			oa, ob := from, to
			if idx := strings.IndexByte(oa, '.'); idx >= 0 {
				oa = oa[:idx]
			}
			if idx := strings.IndexByte(ob, '.'); idx >= 0 {
				ob = ob[:idx]
			}
			key := oa + "|" + ob
			if ob < oa {
				key = ob + "|" + oa
			}
			n := pairCount[key]
			pairCount[key] = n + 1
			if n == 0 {
				return 0
			}
			step := float32((n+1)/2) * 7.0
			if n%2 == 1 {
				return -step
			}
			return step
		}
		for i, w := range d.Wires {
			if len(w.Via) > 0 {
				continue
			}
			p0, out0, _, ok0 := worldTerm(w.From)
			p1, out1, _, ok1 := worldTerm(w.To)
			if !ok0 || !ok1 {
				continue
			}
			lane := laneFor(w.From, w.To)
			pts := sim.RouteWireWithVecs(p0, out0, p1, out1, obstacles, lane, occupied)
			routedWires[i] = pts
			occupied = append(occupied, sim.SegmentsOf(pts)...)
		}
		a.Sim.wireCacheKey = cacheKey
		a.Sim.cachedWires = routedWires
	}

	// Dynamic cursor shape matching Lioslab web
	canvasCursor := ui.CursorGrab
	if a.Sim.Panning || a.Sim.DraggingBoard || a.Sim.DraggingPart != "" || a.Sim.DraggingWire >= 0 || a.Sim.DraggingWaypointWire >= 0 {
		canvasCursor = ui.CursorGrabbing
	} else if a.Sim.WiringFrom != "" {
		canvasCursor = ui.CursorCrosshair
	} else if a.Sim.HoverTerminal != "" || a.Sim.HoverWaypointIdx >= 0 {
		canvasCursor = ui.CursorPointer
	} else if a.Sim.HoverWire >= 0 && !a.Sim.Running {
		if a.Sim.HoverWireAxis == "h" {
			canvasCursor = ui.CursorResizeNS
		} else if a.Sim.HoverWireAxis == "v" {
			canvasCursor = ui.CursorResizeEW
		} else {
			canvasCursor = ui.CursorPointer
		}
	}

	// Relative stage container hosting BOTH the interactive 2D GPU canvas and the floating Lioslab selection pill/popover!
	stage := ui.Box(c).Grow(1).FillWidth().MinHeight(180)
	stage.Children(func() {
		canvas := ui.Box(c).
			Fill().
			Background(ui.RGB(25, 27, 32)).
			Cursor(canvasCursor).
			HandleInput(func(ev ui.InputEvent) bool {
				switch {
				case ev.Kind == ui.InputZoom:
					a.zoomSimAt(ev.Scale, ev.X, ev.Y)
					return true
				case ev.Kind == ui.InputScroll && (!ev.Precise || ev.Mods&(ui.Ctrl|ui.Cmd) != 0):
					f := float32(math.Exp(float64(-ev.DY) * 0.003))
					a.zoomSimAt(f, ev.X, ev.Y)
					return true
				case ev.Kind == ui.InputScroll:
					a.Sim.PanX -= ev.DX
					a.Sim.PanY -= ev.DY
					return true
				default:
					return false
				}
			})

		// Hit-testing priority: 1. Pins -> 2. Waypoints -> 3. Wires -> 4. Parts -> 5. Board -> 6. Backdrop
		mx, my, over := canvas.PointerPosition()
		wmx, wmy := toWorld(mx, my)
		a.Sim.MouseX, a.Sim.MouseY, a.Sim.MouseInside = wmx, wmy, over
		hitR := float32(10.0) / z
		if hitR < 7 {
			hitR = 7
		} else if hitR > 16 {
			hitR = 16
		}
		hitTerminal := func(x, y float32) string {
			for _, bp := range bd.Pins {
				px, py := sim.RotatePinPos(bp.X, bp.Y, bd.Width, bd.Height, d.BoardRotate)
				dx, dy := x-(d.BoardX+px), y-(d.BoardY+py)
				if dx*dx+dy*dy <= hitR*hitR {
					return "board." + bp.Name
				}
			}
			for i := len(d.Parts) - 1; i >= 0; i-- {
				inst := d.Parts[i]
				spec, ok := sim.PartSpecByType(inst.Type)
				if !ok {
					continue
				}
				for _, pp := range spec.Pins {
					lx, ly := sim.RotatePinPos(pp.X, pp.Y, spec.Width, spec.Height, inst.Rotate)
					dx, dy := x-(inst.X+lx), y-(inst.Y+ly)
					if dx*dx+dy*dy <= hitR*hitR {
						return inst.ID + "." + pp.Name
					}
				}
			}
			return ""
		}
		hitWaypoint := func(x, y float32) (int, int) {
			if a.Sim.SelectedWire < 0 || a.Sim.SelectedWire >= len(d.Wires) || a.Sim.Running {
				return -1, -1
			}
			w := d.Wires[a.Sim.SelectedWire]
			wr := max(float32(7.0)/z, 6.0)
			for k, pt := range w.Via {
				dx, dy := x-pt.X, y-pt.Y
				if dx*dx+dy*dy <= wr*wr {
					return a.Sim.SelectedWire, k
				}
			}
			return -1, -1
		}
		hitWire := func(x, y float32) (int, int, string) {
			tol := float32(6.5) / z
			if tol < 4.5 {
				tol = 4.5
			}
			for i := len(routedWires) - 1; i >= 0; i-- {
				if len(routedWires[i]) >= 2 {
					segIdx, dist := sim.NearestSegment(routedWires[i], sim.Pt{X: x, Y: y})
					if segIdx >= 0 && dist <= tol {
						return i, segIdx, sim.SegmentAxis(routedWires[i], segIdx)
					}
				}
			}
			return -1, -1, ""
		}
		hitPart := func(x, y float32) *sim.PartInstance {
			for i := len(d.Parts) - 1; i >= 0; i-- {
				inst := d.Parts[i]
				spec, ok := sim.PartSpecByType(inst.Type)
				if !ok {
					continue
				}
				rb := sim.RotatedBounds(inst.X, inst.Y, spec.Width, spec.Height, inst.Rotate)
				if x >= rb.X && x <= rb.X+rb.W && y >= rb.Y && y <= rb.Y+rb.H {
					return inst
				}
			}
			return nil
		}
		hitBoard := func(x, y float32) bool {
			return x >= boardBounds.X && x <= boardBounds.X+boardBounds.W && y >= boardBounds.Y && y <= boardBounds.Y+boardBounds.H
		}

		if over {
			a.Sim.HoverTerminal = hitTerminal(wmx, wmy)
			_, wpIdx := hitWaypoint(wmx, wmy)
			a.Sim.HoverWaypointIdx = wpIdx
			if a.Sim.HoverTerminal == "" && wpIdx < 0 {
				a.Sim.HoverWire, a.Sim.HoverWireSeg, a.Sim.HoverWireAxis = hitWire(wmx, wmy)
			} else {
				a.Sim.HoverWire = -1
				a.Sim.HoverWireSeg = -1
				a.Sim.HoverWireAxis = ""
			}
		} else {
			a.Sim.HoverTerminal = ""
			a.Sim.HoverWaypointIdx = -1
			a.Sim.HoverWire = -1
			a.Sim.HoverWireSeg = -1
			a.Sim.HoverWireAxis = ""
		}

		// Right-click: cancel active wire OR remove hovered waypoint handle
		if canvas.RightClicked() && over {
			if a.Sim.WiringFrom != "" {
				a.Sim.cancelWiring()
			} else if wi, ki := hitWaypoint(wmx, wmy); wi >= 0 && ki >= 0 {
				if !a.blockSimEditIfRunning() {
					w := &d.Wires[wi]
					w.Via = append(w.Via[:ki], w.Via[ki+1:]...)
					if len(w.Via) == 0 {
						w.Via = nil
					}
					_ = sim.SaveDiagram(a.ProjectDir, d)
				}
			}
		}

		// Double-click: remove waypoint handle OR insert new orthogonal bend waypoint on wire!
		if canvas.DoubleClicked() && over && a.Sim.WiringFrom == "" {
			if wi, ki := hitWaypoint(wmx, wmy); wi >= 0 && ki >= 0 {
				if !a.blockSimEditIfRunning() {
					w := &d.Wires[wi]
					w.Via = append(w.Via[:ki], w.Via[ki+1:]...)
					if len(w.Via) == 0 {
						w.Via = nil
					}
					_ = sim.SaveDiagram(a.ProjectDir, d)
				}
			} else if wi, _, _ := hitWire(wmx, wmy); wi >= 0 && wi < len(d.Wires) {
				if !a.blockSimEditIfRunning() {
					w := &d.Wires[wi]
					if p0, _, _, ok0 := worldTerm(w.From); ok0 {
						if p1, _, _, ok1 := worldTerm(w.To); ok1 {
							baseVia := w.Via
							if len(baseVia) == 0 && len(routedWires[wi]) > 2 {
								baseVia = append([]sim.Pt(nil), routedWires[wi][1:len(routedWires[wi])-1]...)
							}
							pt := sim.Pt{X: sim.SnapGrid(wmx, 10), Y: sim.SnapGrid(wmy, 10)}
							w.Via = sim.InsertWaypoint(p0, p1, baseVia, pt)
							a.Sim.selectWire(wi)
							_ = sim.SaveDiagram(a.ProjectDir, d)
						}
					}
				}
			}
		}

		// Start press: pin -> waypoint -> wire (segment drag!) -> part -> board -> backdrop (bend or pan)
		pressed := canvas.Pressed()
		if pressed && !a.Sim.WasPressed && over {
			if term := hitTerminal(wmx, wmy); term != "" {
				a.Sim.Panning = false
				if a.Sim.WiringFrom == "" {
					if !a.blockSimEditIfRunning() {
						a.Sim.clearSelection()
						a.Sim.WiringFrom = term
						a.Sim.WiringVia = nil
						a.Sim.WiringFlip = false
					}
				} else if a.Sim.WiringFrom == term {
					a.Sim.cancelWiring()
				} else {
					src, dst := a.Sim.WiringFrom, term
					p0, out0, kindA, ok0 := worldTerm(src)
					p1, _, kindB, ok1 := worldTerm(dst)
					var via []sim.Pt
					if ok0 && ok1 && len(a.Sim.WiringVia) > 0 {
						via = sim.FinishOrthogonalWire(p0, out0, a.Sim.WiringVia, p1, a.Sim.WiringFlip)
					}
					col := a.Sim.WireColor
					if col == "" {
						col = sim.AutoWireColor(kindA, kindB, a.Sim.NextWireColorIdx)
						a.Sim.NextWireColorIdx++
					}
					a.Sim.cancelWiring()
					if d.AddWireWithVia(src, dst, col, via) {
						b.MarkDirty()
						_ = sim.SaveDiagram(a.ProjectDir, d)
						a.queueToast("Wire Connected", src+" ↔ "+dst, false)
					}
				}
			} else if wi, ki := hitWaypoint(wmx, wmy); wi >= 0 && ki >= 0 {
				a.Sim.DraggingWaypointWire = wi
				a.Sim.DraggingWaypointIdx = ki
				a.Sim.DragMoved = false
				a.Sim.Panning = false
			} else if wi, segIdx, axis := hitWire(wmx, wmy); wi >= 0 {
				if a.Sim.WiringFrom != "" {
					if p0, out0, _, ok0 := worldTerm(a.Sim.WiringFrom); ok0 {
						bend := sim.Pt{X: sim.SnapGrid(wmx, 10), Y: sim.SnapGrid(wmy, 10)}
						a.Sim.WiringVia = sim.CommitOrthogonalClick(p0, out0, a.Sim.WiringVia, bend, a.Sim.WiringFlip)
						a.Sim.WiringFlip = false
					}
				} else {
					a.Sim.selectWire(wi)
					a.Sim.Panning = false
					if !a.Sim.Running && axis != "" && len(routedWires[wi]) >= 2 {
						a.Sim.DraggingWire = wi
						a.Sim.DraggingWireSeg = segIdx
						a.Sim.DraggingWireAxis = axis
						a.Sim.DraggingWireBase = append([]sim.Pt(nil), routedWires[wi]...)
						a.Sim.DragMoved = false
					}
				}
			} else if inst := hitPart(wmx, wmy); inst != nil {
				if a.Sim.WiringFrom != "" {
					a.Sim.cancelWiring()
				}
				a.Sim.selectPart(inst.ID)
				a.Sim.DraggingPart = inst.ID
				a.Sim.DragMoved = false
				a.Sim.Panning = false
			} else if hitBoard(wmx, wmy) {
				if a.Sim.WiringFrom != "" {
					a.Sim.cancelWiring()
				}
				// Transform world click to unrotated board-local coordinates for onboard buttons & touchscreen (active while running)
				blx, bly := sim.RotatePinPos(wmx-d.BoardX, wmy-d.BoardY, bd.Width, bd.Height, (360-d.BoardRotate)%360)
				hitOnboardInteractive := false
				if a.Sim.Running {
					for _, btn := range b.Onboard.Buttons {
						if blx >= btn.X && blx <= btn.X+btn.W && bly >= btn.Y && bly <= btn.Y+btn.H {
							b.SetBoardButton(btn.ID, true)
							a.Sim.ActiveBoardBtn = btn.ID
							hitOnboardInteractive = true
							break
						}
					}
					if !hitOnboardInteractive && b.Onboard.Display != nil && b.Onboard.Display.TouchCSPad >= 0 {
						disp := b.Onboard.Display
						if blx >= disp.X && blx <= disp.X+disp.W && bly >= disp.Y && bly <= disp.Y+disp.H {
							nx := (blx - disp.X) / max(1, disp.W)
							ny := (bly - disp.Y) / max(1, disp.H)
							b.SetTouch(true, nx, ny)
							a.Sim.TouchingScreen = true
							hitOnboardInteractive = true
						}
					}
				}
				if !hitOnboardInteractive {
					a.Sim.selectBoard()
					a.Sim.DraggingBoard = true
					a.Sim.DragMoved = false
				}
				a.Sim.Panning = false
			} else {
				if a.Sim.WiringFrom != "" {
					a.Sim.Panning = true
					a.Sim.DragMoved = false
				} else {
					a.Sim.clearSelection()
					a.Sim.Panning = true
					a.Sim.DragMoved = false
				}
			}
		}

		if dx, dy, dragging := canvas.Dragged(); dragging {
			if math.Abs(float64(dx)) > 0.4 || math.Abs(float64(dy)) > 0.4 {
				a.Sim.DragMoved = true
			}
			if a.Sim.DraggingWaypointWire >= 0 && a.Sim.DraggingWaypointWire < len(d.Wires) {
				w := &d.Wires[a.Sim.DraggingWaypointWire]
				if a.Sim.DraggingWaypointIdx >= 0 && a.Sim.DraggingWaypointIdx < len(w.Via) {
					w.Via[a.Sim.DraggingWaypointIdx] = sim.Pt{
						X: sim.SnapGrid(wmx, 10),
						Y: sim.SnapGrid(wmy, 10),
					}
				}
			} else if a.Sim.DraggingWire >= 0 && a.Sim.DraggingWire < len(d.Wires) && len(a.Sim.DraggingWireBase) >= 2 {
				target := sim.SnapGrid(wmx, 10)
				if a.Sim.DraggingWireAxis == "h" {
					target = sim.SnapGrid(wmy, 10)
				}
				if nextVia, ok := sim.DragOrthogonalSegment(a.Sim.DraggingWireBase, a.Sim.DraggingWireSeg, target); ok {
					d.Wires[a.Sim.DraggingWire].Via = nextVia
				}
			} else if a.Sim.DraggingPart != "" {
				if a.Sim.DragMoved && a.Sim.Running {
					a.blockSimEditIfRunning()
					a.Sim.DraggingPart = ""
				} else if !a.Sim.Running {
					for _, inst := range d.Parts {
						if inst.ID == a.Sim.DraggingPart {
							inst.X = max(-100, inst.X+dx/z)
							inst.Y = max(-100, inst.Y+dy/z)
							break
						}
					}
				}
			} else if a.Sim.DraggingBoard {
				if a.Sim.DragMoved && a.Sim.Running {
					a.blockSimEditIfRunning()
					a.Sim.DraggingBoard = false
				} else if !a.Sim.Running {
					d.BoardX += dx / z
					d.BoardY += dy / z
				}
			} else if a.Sim.TouchingScreen && b.Onboard.Display != nil {
				blx, bly := sim.RotatePinPos(wmx-d.BoardX, wmy-d.BoardY, bd.Width, bd.Height, (360-d.BoardRotate)%360)
				disp := b.Onboard.Display
				nx := (blx - disp.X) / max(1, disp.W)
				ny := (bly - disp.Y) / max(1, disp.H)
				b.SetTouch(true, nx, ny)
			} else if a.Sim.Panning {
				a.Sim.PanX += dx
				a.Sim.PanY += dy
			}
		}

		if !pressed && a.Sim.WasPressed {
			if a.Sim.ActiveBoardBtn != "" {
				b.SetBoardButton(a.Sim.ActiveBoardBtn, false)
				a.Sim.ActiveBoardBtn = ""
			}
			if a.Sim.TouchingScreen {
				b.SetTouch(false, 0, 0)
				a.Sim.TouchingScreen = false
			}
			if a.Sim.DraggingWaypointWire >= 0 {
				if a.Sim.DragMoved {
					_ = sim.SaveDiagram(a.ProjectDir, d)
				}
				a.Sim.DraggingWaypointWire = -1
				a.Sim.DraggingWaypointIdx = -1
				a.Sim.DragMoved = false
			}
			if a.Sim.DraggingWire >= 0 {
				if a.Sim.DragMoved {
					_ = sim.SaveDiagram(a.ProjectDir, d)
				}
				a.Sim.DraggingWire = -1
				a.Sim.DraggingWireSeg = -1
				a.Sim.DraggingWireAxis = ""
				a.Sim.DraggingWireBase = nil
				a.Sim.DragMoved = false
			}
			if a.Sim.DraggingBoard {
				if a.Sim.DragMoved && !a.Sim.Running {
					d.BoardX = sim.SnapGrid(d.BoardX, 10)
					d.BoardY = sim.SnapGrid(d.BoardY, 10)
					b.MarkDirty()
					_ = sim.SaveDiagram(a.ProjectDir, d)
				}
				a.Sim.DraggingBoard = false
				a.Sim.DragMoved = false
			}
			if a.Sim.DraggingPart != "" {
				for _, inst := range d.Parts {
					if inst.ID == a.Sim.DraggingPart {
						if a.Sim.DragMoved && !a.Sim.Running {
							inst.X = sim.SnapGrid(inst.X, 10)
							inst.Y = sim.SnapGrid(inst.Y, 10)
							_ = sim.SaveDiagram(a.ProjectDir, d)
						} else if !a.Sim.DragMoved && (inst.Type == "button" || inst.Type == "switch" || inst.Type == "slide-switch" ||
							inst.Type == "pir" || inst.Type == "touch" || inst.Type == "obstacle" || inst.Type == "tilt" || inst.Type == "dip-switch") {
							inst.Pressed = !inst.Pressed
							b.MarkDirty()
						}
						break
					}
				}
				a.Sim.DraggingPart = ""
				a.Sim.DragMoved = false
			}
			if a.Sim.Panning {
				if !a.Sim.DragMoved && a.Sim.WiringFrom != "" && over {
					if p0, out0, _, ok0 := worldTerm(a.Sim.WiringFrom); ok0 {
						bend := sim.Pt{X: sim.SnapGrid(wmx, 10), Y: sim.SnapGrid(wmy, 10)}
						a.Sim.WiringVia = sim.CommitOrthogonalClick(p0, out0, a.Sim.WiringVia, bend, a.Sim.WiringFlip)
						a.Sim.WiringFlip = false
					}
				}
				a.Sim.Panning = false
				a.Sim.DragMoved = false
			}
		}
		a.Sim.WasPressed = pressed

		boardSVG := sim.BoardSVG(bd)

		// Adaptive GPU cache policy:
		// Bake Retina staticCanvas RenderTexture2D ONLY for animated mechanical parts or dense circuits (>6 parts / >10 wires).
		// Lean static circuits (LED + resistor) paint directly on the GPU with 0 MB offscreen texture RAM!
		useStaticCache := len(d.Parts) > 6 || len(d.Wires) > 10
		if !useStaticCache {
			for _, inst := range d.Parts {
				if layer := sim.PartAnimatedLayers(inst.Type); layer != nil && layer.MovingSVG != nil {
					useStaticCache = true
					break
				}
			}
		}
		if a.Sim.ShowLevels || a.Sim.DraggingBoard || a.Sim.DraggingWire >= 0 || a.Sim.DraggingWaypointWire >= 0 || a.Sim.DraggingPart != "" {
			useStaticCache = false
		}
		if !useStaticCache && a.Sim.staticCanvas != nil {
			a.Sim.staticCanvas = nil
			a.Sim.staticCanvasKey = ""
		}

		// Build static layer signature (invariant across 60 FPS animated frames)
		var staticKeyB strings.Builder
		staticKeyB.WriteString(cacheKey)
		fmt.Fprintf(&staticKeyB, "|z:%.3f|o:%.1f,%.1f|sb:%v|sel:%s|sw:%d|hw:%d", z, ox, oy, a.Sim.SelectedBoard, a.Sim.SelectedPart, a.Sim.SelectedWire, a.Sim.HoverWire)
		for _, w := range d.Wires {
			staticKeyB.WriteByte('|')
			staticKeyB.WriteString(w.Color)
		}
		for _, inst := range d.Parts {
			if col := inst.Props["color"]; col != "" {
				staticKeyB.WriteByte('|')
				staticKeyB.WriteString(inst.ID)
				staticKeyB.WriteByte('=')
				staticKeyB.WriteString(col)
			}
		}
		staticKeyPrefix := staticKeyB.String()
		reduceMotion := c.Preferences().ReduceMotion

		paintStaticLayer := func(cp *ui.Painter, baseX, baseY, drawScale, wPx, hPx float32, wireColors []ui.Color) {
			cs := z * drawScale
			cox := baseX + ox*drawScale
			coy := baseY + oy*drawScale
			csx := func(wx float32) float32 { return cox + wx*cs }
			csy := func(wy float32) float32 { return coy + wy*cs }

			// 1a. Lioslab-style subtle dot grid
			dotCol := ui.RGBA(255, 255, 255, 0.085)
			step := 20 * cs
			if step < 12*drawScale {
				step = 12 * drawScale
			}
			startX := float32(math.Mod(float64(cox-baseX), float64(step)))
			if startX < 0 {
				startX += step
			}
			startY := float32(math.Mod(float64(coy-baseY), float64(step)))
			if startY < 0 {
				startY += step
			}
			dotSz := max(1.0, 1.3*drawScale)
			for gx := baseX + startX; gx < baseX+wPx; gx += step {
				for gy := baseY + startY; gy < baseY+hPx; gy += step {
					cp.Fill(ui.Rect{X: gx, Y: gy, W: dotSz, H: dotSz}, dotCol, dotSz*0.5)
				}
			}

			// 1b. Official Lioslab Vector PCB SVG (with draggable position, 90° rotation + selection ring)
			if boardSVG != nil {
				br := ui.Rect{X: csx(d.BoardX), Y: csy(d.BoardY), W: bd.Width * cs, H: bd.Height * cs}
				bcx, bcy := br.X+br.W*0.5, br.Y+br.H*0.5
				drawBoard := func() {
					cp.Image(boardSVG, br, ui.Contain)
					if a.Sim.SelectedBoard {
						cp.Stroke(ui.Rect{X: br.X - 4*drawScale, Y: br.Y - 4*drawScale, W: br.W + 8*drawScale, H: br.H + 8*drawScale}, Colors.Accent, 6*drawScale, 1.5*drawScale)
					}
				}
				if d.BoardRotate != 0 {
					cp.Transform(ui.Rotation(float32(d.BoardRotate)), bcx, bcy, drawBoard)
				} else {
					drawBoard()
				}
			}

			// 1c. Smooth Rounded Orthogonal Wires (exact Lioslab web 4px quadratic corners + dark casing + glow)
			for idx, pts := range routedWires {
				if len(pts) < 2 || idx >= len(d.Wires) {
					continue
				}
				w := d.Wires[idx]
				wc := parseHexColor(w.Color, Colors.Success)
				if idx < len(wireColors) && wireColors[idx].A > 0 {
					wc = wireColors[idx]
				}
				wirePath := buildRoundedWirePath(pts, 4.0*cs, csx, csy)
				isSel := idx == a.Sim.SelectedWire
				isHov := idx == a.Sim.HoverWire
				if isSel || isHov {
					glow := ui.RGBA(97, 175, 239, 0.45)
					if isHov && !isSel {
						glow = ui.RGBA(255, 255, 255, 0.22)
					}
					cp.StrokePath(wirePath, 6.8*cs, glow)
				}
				cp.StrokePath(wirePath, 4.4*cs, ui.RGBA(10, 12, 16, 0.78))
				cp.StrokePath(wirePath, 2.6*cs, wc)
				p0, pn := pts[0], pts[len(pts)-1]
				dotR := 2.8 * cs
				cp.Fill(ui.Rect{X: csx(p0.X) - dotR, Y: csy(p0.Y) - dotR, W: dotR * 2, H: dotR * 2}, wc, dotR)
				cp.Fill(ui.Rect{X: csx(pn.X) - dotR, Y: csy(pn.Y) - dotR, W: dotR * 2, H: dotR * 2}, wc, dotR)
			}

			// 1d. Static Component Base SVGs (with 90° rotation, selection rings & labels)
			for _, inst := range d.Parts {
				spec, ok := sim.PartSpecByType(inst.Type)
				if !ok {
					continue
				}
				cr := ui.Rect{X: csx(inst.X), Y: csy(inst.Y), W: spec.Width * cs, H: spec.Height * cs}
				pcx, pcy := cr.X+cr.W*0.5, cr.Y+cr.H*0.5
				drawPartArt := func() {
					if layer := sim.PartAnimatedLayers(inst.Type); layer != nil && layer.BaseSVG != nil && layer.MovingSVG != nil {
						cp.Image(layer.BaseSVG, cr, ui.Contain)
					} else {
						partSVG := sim.PartSVG(inst.Type, inst.Props["color"])
						cp.Image(partSVG, cr, ui.Contain)
					}
					if inst.ID == a.Sim.SelectedPart {
						cp.Stroke(ui.Rect{X: cr.X - 3*drawScale, Y: cr.Y - 3*drawScale, W: cr.W + 6*drawScale, H: cr.H + 6*drawScale}, Colors.Accent, 6*drawScale, 1.4*drawScale)
					}
				}
				if inst.Rotate != 0 {
					cp.Transform(ui.Rotation(float32(inst.Rotate)), pcx, pcy, drawPartArt)
				} else {
					drawPartArt()
				}
				rb := sim.RotatedBounds(inst.X, inst.Y, spec.Width, spec.Height, inst.Rotate)
				cp.Text(csx(rb.X)+2*drawScale, csy(rb.Y)-11*cs, inst.ID, max(7.5, 9*z)*drawScale, Colors.TextMuted)
			}

			// 1e. Subtle idle footer hint
			cp.Text(baseX+10*drawScale, baseY+hPx-15*drawScale, "Click part/wire/board to configure · Drag wire segments 90° · Double-click wire to bend · R to rotate · Scroll to zoom", 9.2*drawScale, Colors.TextDim)
		}

		canvas.Draw(func(p *ui.Painter, r ui.Rect) {
			a.Sim.LastCanvasW = r.W
			a.Sim.LastCanvasH = r.H
			sx := func(wx float32) float32 { return r.X + ox + wx*z }
			sy := func(wy float32) float32 { return r.Y + oy + wy*z }

			p.Clip(r, 0, func() {

				// 1. Static Layer: cached RenderTexture2D (when animated/dense) or direct GPU paint (0 MB offscreen RAM!)
				if useStaticCache {
					const maxStaticPixels = 1_600_000.0
					scale := p.Scale()
					if scale <= 0 {
						scale = 1
					}
					if area := float64(r.W) * float64(r.H) * float64(scale) * float64(scale); area > maxStaticPixels && r.W > 1 && r.H > 1 {
						scale = float32(math.Sqrt(maxStaticPixels / (float64(r.W) * float64(r.H))))
						if scale < 1 {
							scale = 1
						}
					}
					pw := int(math.Round(float64(r.W * scale)))
					ph := int(math.Round(float64(r.H * scale)))
					if pw > 2560 {
						scale = 2560.0 / max(r.W, 1)
						pw = 2560
						ph = int(math.Round(float64(r.H * scale)))
					}
					if ph > 2560 {
						scale = 2560.0 / max(r.H, 1)
						ph = 2560
						pw = int(math.Round(float64(r.W * scale)))
					}
					staticKey := fmt.Sprintf("%s|sz:%dx%d@%.2f", staticKeyPrefix, pw, ph, scale)
					if pw > 1 && ph > 1 && (a.Sim.staticCanvas == nil || a.Sim.staticCanvasKey != staticKey) {
						if a.Sim.staticCanvas == nil {
							a.Sim.staticCanvas = ui.NewCanvas(pw, ph)
						} else if cw, ch := a.Sim.staticCanvas.Size(); cw != pw || ch != ph {
							a.Sim.staticCanvas = ui.NewCanvas(pw, ph)
						}
						a.Sim.staticCanvas.Draw(p, func(cp *ui.Painter) {
							paintStaticLayer(cp, 0, 0, scale, float32(pw), float32(ph), nil)
						})
						a.Sim.staticCanvasKey = staticKey
					}
					if a.Sim.staticCanvas != nil {
						p.Image(a.Sim.staticCanvas.Bitmap(), r, ui.FillBox)
					}
				} else {
					var levelCols []ui.Color
					if a.Sim.ShowLevels && len(d.Wires) > 0 {
						levelCols = make([]ui.Color, len(d.Wires))
						b.WithReadLock(func() {
							vcc := int(bd.VCCmV)
							for i, w := range d.Wires {
								mv, ok := b.TerminalMillivoltsLocked(w.From)
								if !ok {
									mv, ok = b.TerminalMillivoltsLocked(w.To)
								}
								levelCols[i] = voltageColorForMV(mv, ok, vcc)
							}
						})
					}
					paintStaticLayer(p, r.X, r.Y, 1.0, r.W, r.H, levelCols)
				}

				// 1f. Selected wire manual waypoint handles (wire-node circles)
				if !a.Sim.Running && a.Sim.SelectedWire >= 0 && a.Sim.SelectedWire < len(d.Wires) {
					for k, pt := range d.Wires[a.Sim.SelectedWire].Via {
						wx, wy := sx(pt.X), sy(pt.Y)
						hr := float32(4.5) * max(z, 0.85)
						fill := Colors.Chrome
						if k == a.Sim.HoverWaypointIdx || (a.Sim.DraggingWaypointWire == a.Sim.SelectedWire && a.Sim.DraggingWaypointIdx == k) {
							fill = Colors.Accent
						}
						p.Fill(ui.Rect{X: wx - hr, Y: wy - hr, W: hr * 2, H: hr * 2}, fill, hr)
						p.Stroke(ui.Rect{X: wx - hr, Y: wy - hr, W: hr * 2, H: hr * 2}, Colors.Accent, hr, 1.6)
					}
				}

				// 2. Dynamic 60 FPS GPU Overlay Pass (race-free under Bench read lock)
				now := p.Now()
				var dt float32
				if !a.Sim.lastAnimTime.IsZero() {
					dt = float32(now.Sub(a.Sim.lastAnimTime).Seconds())
					if dt < 0 {
						dt = 0
					} else if dt > 0.05 {
						dt = 0.05
					}
				}
				a.Sim.lastAnimTime = now
				if a.Sim.animState == nil {
					a.Sim.animState = map[string]float32{}
				}
				needsAnim := false
				lerpAngle := func(id string, target float32) float32 {
					if reduceMotion {
						a.Sim.animState[id] = target
						return target
					}
					cur, ok := a.Sim.animState[id]
					if !ok {
						a.Sim.animState[id] = target
						return target
					}
					diff := target - cur
					if math.Abs(float64(diff)) < 0.2 {
						a.Sim.animState[id] = target
						return target
					}
					step := diff * min(1.0, dt*18.0)
					if dt == 0 {
						step = diff * 0.25
					}
					cur += step
					a.Sim.animState[id] = cur
					needsAnim = true
					return cur
				}

				b.WithReadLock(func() {
					if hasOLED && b.OLED != nil && (b.OLED.Dirty || a.Sim.oledBmp == nil) {
						a.Sim.oledRGBA = b.OLED.RenderRGBA(a.Sim.oledRGBA)
						if a.Sim.oledBmp == nil {
							a.Sim.oledBmp = ui.NewBitmap(a.Sim.oledRGBA).Pixelated()
						} else {
							a.Sim.oledBmp.Update(a.Sim.oledRGBA)
						}
					}
					if hasTFT && b.TFT != nil && (b.TFT.Dirty || a.Sim.tftBmp == nil) {
						if a.Sim.tftBmp == nil {
							a.Sim.tftBmp = ui.NewBitmap(b.TFT.Pixels).Pixelated()
						} else {
							a.Sim.tftBmp.Update(b.TFT.Pixels)
						}
						b.TFT.Dirty = false
					}

					// 2a. Integrated onboard board overlays (TFT/e-paper screen, micro:bit 5x5 matrix, CYD RGB LED, status LED, pressed buttons)
					br := ui.Rect{X: sx(d.BoardX), Y: sy(d.BoardY), W: bd.Width * z, H: bd.Height * z}
					bcx, bcy := br.X+br.W*0.5, br.Y+br.H*0.5
					drawBoardOverlays := func() {
						if disp := b.Onboard.Display; disp != nil {
							dr := ui.Rect{X: sx(d.BoardX + disp.X), Y: sy(d.BoardY + disp.Y), W: disp.W * z, H: disp.H * z}
							switch disp.Kind {
							case "ili9341", "st7789", "epaper":
								if a.Sim.tftBmp != nil {
									p.Image(a.Sim.tftBmp, dr, ui.Contain)
								} else {
									p.Fill(dr, ui.RGB(10, 14, 20), 2*z)
								}
								// Dim display when backlight pin is explicitly LOW during active run
								if a.Sim.Running && disp.BLPad >= 0 && disp.BLPad < len(b.PinSnap) && b.PinSnap[disp.BLPad].Level == sim.LevelLow {
									p.Fill(dr, ui.RGBA(0, 0, 0, 0.72), 2*z)
								}
								// Touch contact ripple indicator on resistive touchscreens (e.g. CYD)
								if b.Touch.Touching {
									tx := dr.X + b.Touch.NormX*dr.W
									ty := dr.Y + b.Touch.NormY*dr.H
									p.Fill(ui.Rect{X: tx - 6*z, Y: ty - 6*z, W: 12 * z, H: 12 * z}, ui.RGBA(97, 175, 239, 0.35), 6*z)
									p.Stroke(ui.Rect{X: tx - 5*z, Y: ty - 5*z, W: 10 * z, H: 10 * z}, Colors.Accent, 5*z, 1.4)
								}
							case "matrix5x5":
								cellW := dr.W / 5.0
								cellH := dr.H / 5.0
								for r := 0; r < 5; r++ {
									for col := 0; col < 5; col++ {
										cx := dr.X + (float32(col)+0.5)*cellW
										cy := dr.Y + (float32(r)+0.5)*cellH
										if b.BoardMatrix5x5[r*5+col] {
											p.Fill(ui.Rect{X: cx - 4.5*z, Y: cy - 4.5*z, W: 9 * z, H: 9 * z}, ui.RGBA(255, 59, 48, 0.4), 4.5*z)
											p.Fill(ui.Rect{X: cx - 2.4*z, Y: cy - 2.4*z, W: 4.8 * z, H: 4.8 * z}, ui.RGB(255, 75, 65), 2.4*z)
										} else {
											p.Fill(ui.Rect{X: cx - 1.8*z, Y: cy - 1.8*z, W: 3.6 * z, H: 3.6 * z}, ui.RGBA(120, 40, 40, 0.35), 1.8*z)
										}
									}
								}
							}
						}

						// Onboard RGB LED glow (CYD active-low R/G/B or ESP32-S3/C3/C6 NeoPixel)
						if rgb := b.Onboard.RGB; rgb != nil && (b.BoardRGB[0] > 0.05 || b.BoardRGB[1] > 0.05 || b.BoardRGB[2] > 0.05) {
							rr := uint8(min(255, int(b.BoardRGB[0]*255)))
							gg := uint8(min(255, int(b.BoardRGB[1]*255)))
							bb := uint8(min(255, int(b.BoardRGB[2]*255)))
							rx, ry := sx(d.BoardX+rgb.X), sy(d.BoardY+rgb.Y)
							p.Fill(ui.Rect{X: rx - 7*z, Y: ry - 7*z, W: 14 * z, H: 14 * z}, ui.RGBA(rr, gg, bb, 0.42), 7*z)
							p.Fill(ui.Rect{X: rx - 3*z, Y: ry - 3*z, W: 6 * z, H: 6 * z}, ui.RGB(rr, gg, bb), 3*z)
						}

						// Onboard status LED_BUILTIN / Flash LED glow at exact board position
						ledLit := b.BuiltInLEDBrightnessLocked()
						if ledLit > 0.05 {
							lx, ly := bd.Width-28, float32(26)
							if b.Onboard.LEDX > 0 || b.Onboard.LEDY > 0 {
								lx, ly = b.Onboard.LEDX, b.Onboard.LEDY
							}
							col := parseHexColor(b.Onboard.LEDColor, ui.RGB(246, 229, 155))
							ledX, ledY := sx(d.BoardX+lx), sy(d.BoardY+ly)
							p.Fill(ui.Rect{X: ledX - 8*z, Y: ledY - 8*z, W: 16 * z, H: 16 * z}, ui.RGBA(col.R, col.G, col.B, 0.45*ledLit), 8*z)
							p.Fill(ui.Rect{X: ledX - 3*z, Y: ledY - 3*z, W: 6 * z, H: 6 * z}, col, 3*z)
						}

						// Highlight pressed onboard buttons (BOOT, A, B, C, KEY, UP, DN)
						for _, btn := range b.Onboard.Buttons {
							if b.BoardBtnPressed[btn.ID] {
								p.Stroke(ui.Rect{X: sx(d.BoardX + btn.X), Y: sy(d.BoardY + btn.Y), W: btn.W * z, H: btn.H * z}, Colors.Accent, 3*z, 1.8)
							}
						}
					}
					if d.BoardRotate != 0 {
						p.Transform(ui.Rotation(float32(d.BoardRotate)), bcx, bcy, drawBoardOverlays)
					} else {
						drawBoardOverlays()
					}

					// 2b. Live logic rings & interactive pin hover highlights over rotated Lioslab SVG pads
					for _, bp := range bd.Pins {
						rx, ry := sim.RotatePinPos(bp.X, bp.Y, bd.Width, bd.Height, d.BoardRotate)
						px, py := sx(d.BoardX+rx), sy(d.BoardY+ry)
						termID := "board." + bp.Name
						hovered := a.Sim.HoverTerminal == termID || a.Sim.WiringFrom == termID
						if hovered {
							p.Fill(ui.Rect{X: px - 6*z, Y: py - 6*z, W: 12 * z, H: 12 * z}, ui.RGBA(97, 175, 239, 0.35), 6*z)
							p.Stroke(ui.Rect{X: px - 5.5*z, Y: py - 5.5*z, W: 11 * z, H: 11 * z}, Colors.Accent, 5.5*z, 1.5)
						} else if bp.Pad >= 0 && bp.Pad < len(b.PinSnap) && b.PinSnap[bp.Pad].Level == sim.LevelHigh {
							p.Stroke(ui.Rect{X: px - 5.5*z, Y: py - 5.5*z, W: 11 * z, H: 11 * z}, Colors.Success, 5.5*z, 1.4)
						}
					}

					// 2c. Animated SVG moving layers + live dynamic simulation overlays (respecting 90° part rotation)
					for _, inst := range d.Parts {
						spec, ok := sim.PartSpecByType(inst.Type)
						if !ok {
							continue
						}
						cr := ui.Rect{X: sx(inst.X), Y: sy(inst.Y), W: spec.Width * z, H: spec.Height * z}
						pcx, pcy := cr.X+cr.W*0.5, cr.Y+cr.H*0.5

						drawDynamic := func() {
							if layer := sim.PartAnimatedLayers(inst.Type); layer != nil && layer.BaseSVG != nil && layer.MovingSVG != nil {
								mRect := cr
								if layer.MovingRect[2] > 0 && layer.MovingRect[3] > 0 {
									mRect = ui.Rect{
										X: cr.X + layer.MovingRect[0]*z,
										Y: cr.Y + layer.MovingRect[1]*z,
										W: layer.MovingRect[2] * z,
										H: layer.MovingRect[3] * z,
									}
								}
								pivX := cr.X + layer.PivotX*z
								pivY := cr.Y + layer.PivotY*z

								switch inst.Type {
								case "motor":
									ang := a.Sim.animState[inst.ID]
									if a.Sim.Running && inst.Speed != 0 {
										ang += inst.Speed * 420.0 * dt
										for ang >= 360 {
											ang -= 360
										}
										for ang < 0 {
											ang += 360
										}
										a.Sim.animState[inst.ID] = ang
										needsAnim = true
									}
									p.Transform(ui.Rotation(ang), pivX, pivY, func() {
										p.Image(layer.MovingSVG, mRect, ui.Contain)
									})
								case "servo":
									ang := lerpAngle(inst.ID, inst.Value-90.0)
									p.Transform(ui.Rotation(ang), pivX, pivY, func() {
										p.Image(layer.MovingSVG, mRect, ui.Contain)
									})
								case "stepper", "a4988":
									ang := lerpAngle(inst.ID, inst.Value)
									p.Transform(ui.Rotation(ang), pivX, pivY, func() {
										p.Image(layer.MovingSVG, mRect, ui.Contain)
									})
								case "potentiometer":
									ang := lerpAngle(inst.ID, -135.0+inst.Value/100.0*270.0)
									p.Transform(ui.Rotation(ang), pivX, pivY, func() {
										p.Image(layer.MovingSVG, mRect, ui.Contain)
									})
								case "slide-switch":
									targetX := float32(0)
									if inst.Pressed {
										targetX = 7.7
									}
									dx := lerpAngle(inst.ID, targetX)
									p.Transform(ui.Translation(dx*z, 0), cr.X, cr.Y, func() {
										p.Image(layer.MovingSVG, mRect, ui.Contain)
									})
								}
							}

							if inst.ID != a.Sim.SelectedPart && inst.Warning != "" {
								p.Stroke(ui.Rect{X: cr.X - 2, Y: cr.Y - 2, W: cr.W + 4, H: cr.H + 4}, Colors.Danger, 7, 1.5)
							}

							switch inst.Type {
							case "led":
								if inst.Brightness > 0.04 {
									ledCol := ledColorForProp(inst.Props["color"])
									cx, cy := cr.X+cr.W/2, cr.Y+24*z
									p.Fill(ui.Rect{X: cx - 18*z, Y: cy - 18*z, W: 36 * z, H: 36 * z}, ui.RGBA(ledCol.R, ledCol.G, ledCol.B, 0.35*inst.Brightness), 18*z)
									p.Fill(ui.Rect{X: cx - 10*z, Y: cy - 10*z, W: 20 * z, H: 20 * z}, ui.RGBA(ledCol.R, ledCol.G, ledCol.B, 0.85*inst.Brightness), 10*z)
								}
							case "rgb-led":
								if inst.Brightness > 0.04 {
									rCol := uint8(min(255, int(inst.R*255)))
									gCol := uint8(min(255, int(inst.G*255)))
									bCol := uint8(min(255, int(inst.B*255)))
									cx, cy := cr.X+cr.W/2, cr.Y+24*z
									p.Fill(ui.Rect{X: cx - 20*z, Y: cy - 20*z, W: 40 * z, H: 40 * z}, ui.RGBA(rCol, gCol, bCol, 0.38*inst.Brightness), 20*z)
									p.Fill(ui.Rect{X: cx - 11*z, Y: cy - 11*z, W: 22 * z, H: 22 * z}, ui.RGBA(rCol, gCol, bCol, 0.88*inst.Brightness), 11*z)
								}
							case "traffic-light":
								cx := cr.X + 42*z
								lamps := []struct {
									y   float32
									val float32
									col ui.Color
								}{
									{cr.Y + 27*z, inst.R, ui.RGB(255, 59, 48)},
									{cr.Y + 75*z, inst.B, ui.RGB(255, 204, 0)},
									{cr.Y + 123*z, inst.G, ui.RGB(52, 199, 89)},
								}
								for _, lm := range lamps {
									if lm.val > 0.05 {
										p.Fill(ui.Rect{X: cx - 20*z, Y: lm.y - 20*z, W: 40 * z, H: 40 * z}, ui.RGBA(lm.col.R, lm.col.G, lm.col.B, 0.35), 20*z)
										p.Fill(ui.Rect{X: cx - 15.5*z, Y: lm.y - 15.5*z, W: 31 * z, H: 31 * z}, ui.RGBA(lm.col.R, lm.col.G, lm.col.B, 0.90), 15.5*z)
									}
								}
							case "led-bar":
								for i := 0; i < 10; i++ {
									if (inst.SegMask & (1 << uint(i))) != 0 {
										bx := cr.X + (7+float32(i)*10)*z
										p.Fill(ui.Rect{X: bx, Y: cr.Y + 10*z, W: 6 * z, H: 20 * z}, ui.RGB(255, 59, 48), 1*z)
									}
								}
							case "seven-segment":
								segCol := ui.RGB(248, 68, 68)
								sx0, sy0 := cr.X+13*z, cr.Y+14.5*z
								sw, sh, st := 28.8*z, 25.8*z, 3.8*z
								if (inst.SegMask & (1 << 0)) != 0 {
									p.Fill(ui.Rect{X: sx0 + 4*z, Y: sy0, W: sw - 8*z, H: st}, segCol, 1.5*z)
								}
								if (inst.SegMask & (1 << 1)) != 0 {
									p.Fill(ui.Rect{X: sx0 + sw - st, Y: sy0 + 2*z, W: st, H: sh - 3*z}, segCol, 1.5*z)
								}
								if (inst.SegMask & (1 << 2)) != 0 {
									p.Fill(ui.Rect{X: sx0 + sw - st, Y: sy0 + sh + 2*z, W: st, H: sh - 3*z}, segCol, 1.5*z)
								}
								if (inst.SegMask & (1 << 3)) != 0 {
									p.Fill(ui.Rect{X: sx0 + 4*z, Y: sy0 + 2*sh - st, W: sw - 8*z, H: st}, segCol, 1.5*z)
								}
								if (inst.SegMask & (1 << 4)) != 0 {
									p.Fill(ui.Rect{X: sx0 + 2*z, Y: sy0 + sh + 2*z, W: st, H: sh - 3*z}, segCol, 1.5*z)
								}
								if (inst.SegMask & (1 << 5)) != 0 {
									p.Fill(ui.Rect{X: sx0 + 2*z, Y: sy0 + 2*z, W: st, H: sh - 3*z}, segCol, 1.5*z)
								}
								if (inst.SegMask & (1 << 6)) != 0 {
									p.Fill(ui.Rect{X: sx0 + 4*z, Y: sy0 + sh - st/2, W: sw - 8*z, H: st}, segCol, 1.5*z)
								}
								if (inst.SegMask & (1 << 7)) != 0 {
									p.Fill(ui.Rect{X: sx0 + 31.5*z, Y: sy0 + 48*z, W: 5 * z, H: 5 * z}, segCol, 2.5*z)
								}
							case "stepper":
								ledYs := [4]float32{34, 52, 70, 88}
								for i, ly := range ledYs {
									if (inst.SegMask & (1 << uint(i))) != 0 {
										p.Fill(ui.Rect{X: cr.X + (119-5.5)*z, Y: cr.Y + (ly-5.5)*z, W: 11 * z, H: 11 * z}, ui.RGBA(239, 68, 68, 0.9), 5.5*z)
									}
								}
							case "relay":
								ledCol := Colors.Danger
								lbl := "NC"
								if inst.Pressed {
									ledCol = Colors.Success
									lbl = "NO"
								}
								p.Fill(ui.Rect{X: cr.X + 28*z, Y: cr.Y + 10*z, W: 8 * z, H: 8 * z}, ledCol, 4*z)
								p.Text(cr.X+40*z, cr.Y+9*z, lbl, max(7.5, 8.5*z), ledCol)
							case "button":
								if inst.Pressed {
									p.Fill(ui.Rect{X: cr.X + 8.4*z, Y: cr.Y + 8.4*z, W: 13.2 * z, H: 13.2 * z}, ui.RGBA(229, 192, 123, 0.8), 6.6*z)
								}
							case "pir", "touch", "obstacle", "tilt", "dip-switch":
								if inst.Pressed {
									p.Stroke(ui.Rect{X: cr.X + 2*z, Y: cr.Y + 2*z, W: cr.W - 4*z, H: cr.H - 4*z}, Colors.Success, 6*z, 2*z)
									p.Text(cr.X+6*z, cr.Y+6*z, "ACTIVE", max(7.5, 8.5*z), Colors.Success)
								}
							case "ssd1306", "sh1106":
								if a.Sim.oledBmp != nil {
									p.Image(a.Sim.oledBmp, ui.Rect{X: cr.X + 8*z, Y: cr.Y + 22*z, W: (spec.Width - 16) * z, H: (spec.Height - 40) * z}, ui.Contain)
								}
							case "st7789", "st7789-320", "ili9341", "ili9341-touch", "st7735":
								if a.Sim.tftBmp != nil {
									p.Image(a.Sim.tftBmp, ui.Rect{X: cr.X + 10*z, Y: cr.Y + 20*z, W: (spec.Width - 20) * z, H: (spec.Height - 40) * z}, ui.Contain)
								}
							case "buzzer":
								if inst.ActiveHz > 0 {
									p.Stroke(ui.Rect{X: cr.X + 4*z, Y: cr.Y + 4*z, W: cr.W - 8*z, H: cr.H - 8*z}, Colors.Warning, 22*z, 1.8)
								}
							case "logic-probe":
								lbl, col := "Z", Colors.TextMuted
								if inst.ProbeLevel == sim.LevelHigh {
									lbl, col = "HIGH", Colors.Success
								} else if inst.ProbeLevel == sim.LevelLow {
									lbl, col = "LOW", Colors.Accent
								}
								p.Text(cr.X+12*z, cr.Y+14*z, lbl, max(8, 10*z), col)
							case "multimeter":
								p.Text(cr.X+12*z, cr.Y+20*z, fmt.Sprintf("%.2fV", float64(inst.ProbeMV)/1000.0), max(8, 10.5*z), Colors.Success)
							case "hc-sr04", "hcsr04":
								p.Text(cr.X+28*z, cr.Y+42*z, fmt.Sprintf("%.0fcm", inst.Value), max(7.5, 9*z), Colors.Warning)
							case "dht22", "dht11":
								p.Text(cr.X+12*z, cr.Y+42*z, fmt.Sprintf("%.1f°C", inst.Value), max(7.5, 9*z), ui.RGB(28, 34, 44))
							case "bme280", "bmp280":
								p.Text(cr.X+8*z, cr.Y+26*z, fmt.Sprintf("%.1f°C", inst.Value), max(7.5, 9*z), Colors.Warning)
							case "lcd1602", "lcd1602-i2c", "lcd2004-i2c":
								p.Text(cr.X+18*z, cr.Y+28*z, inst.Props["line1"], max(7.5, 9.5*z), ui.RGB(18, 36, 16))
								p.Text(cr.X+18*z, cr.Y+42*z, inst.Props["line2"], max(7.5, 9.5*z), ui.RGB(18, 36, 16))
							case "ws2812", "neopixel", "neoring", "neomatrix":
								if inst.Brightness > 0.05 {
									palette := []ui.Color{Colors.Danger, Colors.Warning, Colors.Success, Colors.Accent, Colors.Purple}
									for i := 0; i < 8; i++ {
										p.Fill(ui.Rect{X: cr.X + (12+float32(i)*16)*z, Y: cr.Y + 16*z, W: 9 * z, H: 9 * z}, palette[i%len(palette)], 4.5*z)
									}
								}
							}
						}
						if inst.Rotate != 0 {
							p.Transform(ui.Rotation(float32(inst.Rotate)), pcx, pcy, drawDynamic)
						} else {
							drawDynamic()
						}

						// Component pin hover highlights (rotated world coordinates!)
						for _, pp := range spec.Pins {
							lx, ly := sim.RotatePinPos(pp.X, pp.Y, spec.Width, spec.Height, inst.Rotate)
							px, py := sx(inst.X+lx), sy(inst.Y+ly)
							termID := inst.ID + "." + pp.Name
							if a.Sim.HoverTerminal == termID || a.Sim.WiringFrom == termID {
								p.Fill(ui.Rect{X: px - 6*z, Y: py - 6*z, W: 12 * z, H: 12 * z}, ui.RGBA(97, 175, 239, 0.35), 6*z)
								p.Stroke(ui.Rect{X: px - 5.5*z, Y: py - 5.5*z, W: 11 * z, H: 11 * z}, Colors.Accent, 5.5*z, 1.5)
							}
						}
					}
				})

				// 3. Adaptive 60 FPS GPU Paint-Only Fast Path (MyGo paintPart):
				if needsAnim {
					p.AnimationFrameRate(60)
				}

				// 4. Subtle live indicator dot (pure GPU fill, zero CoreText glyphs)
				if a.Sim.Running && r.W > 60 {
					p.Fill(ui.Rect{X: r.X + r.W - 18, Y: r.Y + 10, W: 8, H: 8}, ui.RGBA(152, 195, 121, 0.25), 4)
					p.Fill(ui.Rect{X: r.X + r.W - 16, Y: r.Y + 12, W: 4, H: 4}, Colors.Success, 2)
				}

				// 5. Live Lioslab-web rounded orthogonal wire preview + bend dots + pin/wire tooltips
				if a.Sim.WiringFrom != "" {
					if sp, sOut, _, ok := worldTerm(a.Sim.WiringFrom); ok && a.Sim.MouseInside {
						var target sim.Pt
						if a.Sim.HoverTerminal != "" && a.Sim.HoverTerminal != a.Sim.WiringFrom {
							if tp, _, _, tok := worldTerm(a.Sim.HoverTerminal); tok {
								target = tp
							} else {
								target = sim.Pt{X: sim.SnapGrid(a.Sim.MouseX, 10), Y: sim.SnapGrid(a.Sim.MouseY, 10)}
							}
						} else {
							target = sim.Pt{X: sim.SnapGrid(a.Sim.MouseX, 10), Y: sim.SnapGrid(a.Sim.MouseY, 10)}
						}
						previewPts := sim.PreviewOrthogonal(sp, sOut, a.Sim.WiringVia, target, a.Sim.WiringFlip)
						pCol := Colors.Accent
						if a.Sim.WireColor != "" {
							pCol = parseHexColor(a.Sim.WireColor, Colors.Accent)
						}
						if len(previewPts) >= 2 {
							prevPath := buildRoundedWirePath(previewPts, 4.0*z, sx, sy)
							p.StrokePath(prevPath, 4.2*z, ui.RGBA(10, 12, 16, 0.72))
							p.StrokePath(prevPath, 2.5*z, pCol)
						}
						p.Fill(ui.Rect{X: sx(sp.X) - 4.5*z, Y: sy(sp.Y) - 4.5*z, W: 9 * z, H: 9 * z}, pCol, 4.5*z)
						for _, bp := range a.Sim.WiringVia {
							p.Fill(ui.Rect{X: sx(bp.X) - 3.2*z, Y: sy(bp.Y) - 3.2*z, W: 6.4 * z, H: 6.4 * z}, Colors.Warning, 3.2*z)
						}
					}
					p.Fill(ui.Rect{X: r.X + 6, Y: r.Y + r.H - 20, W: min(r.W-12, 540), H: 18}, ui.RGBA(25, 27, 32, 0.94), 3)
					p.Text(r.X+10, r.Y+r.H-16, "Wiring "+a.Sim.WiringFrom+" — click pin to finish · click canvas to bend · R/Space flip · Backspace undo · Esc cancel", 9.8, Colors.Accent)
				} else if a.Sim.HoverTerminal != "" {
					var voltStr string
					b.WithReadLock(func() {
						if mv, ok := b.TerminalMillivoltsLocked(a.Sim.HoverTerminal); ok {
							voltStr = fmt.Sprintf(" · %.2f V", float64(mv)/1000.0)
						}
					})
					tip := a.Sim.HoverTerminal + voltStr + " — click to wire"
					p.Fill(ui.Rect{X: r.X + 6, Y: r.Y + r.H - 20, W: min(r.W-12, 360), H: 18}, ui.RGBA(25, 27, 32, 0.94), 3)
					p.Text(r.X+10, r.Y+r.H-16, tip, 9.8, Colors.Warning)
				} else if a.Sim.HoverWire >= 0 && a.Sim.HoverWire < len(d.Wires) {
					hw := d.Wires[a.Sim.HoverWire]
					p.Fill(ui.Rect{X: r.X + 6, Y: r.Y + r.H - 20, W: min(r.W-12, 500), H: 18}, ui.RGBA(25, 27, 32, 0.94), 3)
					p.Text(r.X+10, r.Y+r.H-16, "Wire: "+hw.From+" ↔ "+hw.To+" — drag segment 90° · double-click to bend · click to configure", 9.8, Colors.Accent)
				}
			}) // end p.Clip(r, 0, ...)
		})

		// 6. Lioslab Web Floating Action Pill & Expandable Info/Configure Popover anchored below selected Board/Part/Wire!
		a.renderSimSelectionOverlay(c, b, d, routedWires, boardBounds, toCanvas)
	})
}

// renderSimSelectionOverlay renders Lioslab web's floating icon pill anchored right under the selected
// board, part, or wire, expanding on click into a compact Info / Configure popover without stealing canvas space.
func (a *App) renderSimSelectionOverlay(
	c *ui.Context,
	b *sim.Bench,
	d *sim.Diagram,
	routedWires [][]sim.Pt,
	boardBounds sim.Rect,
	toCanvas func(float32, float32) (float32, float32),
) {
	if a.Sim == nil || a.Sim.WiringFrom != "" || a.Sim.DraggingBoard || a.Sim.DraggingPart != "" || a.Sim.DraggingWire >= 0 || a.Sim.DraggingWaypointWire >= 0 {
		return
	}
	hasBoard := a.Sim.SelectedBoard
	var selPart *sim.PartInstance
	var selSpec sim.PartSpec
	if a.Sim.SelectedPart != "" {
		for _, p := range d.Parts {
			if p.ID == a.Sim.SelectedPart {
				if sp, ok := sim.PartSpecByType(p.Type); ok {
					selPart = p
					selSpec = sp
				}
				break
			}
		}
	}
	hasWire := a.Sim.SelectedWire >= 0 && a.Sim.SelectedWire < len(d.Wires)
	if !hasBoard && selPart == nil && !hasWire {
		return
	}

	// Compute selection bounding box in canvas-local pixel coordinates
	var boxL, boxT, boxR, boxB float32
	switch {
	case hasBoard:
		boxL, boxT = toCanvas(boardBounds.X, boardBounds.Y)
		boxR, boxB = toCanvas(boardBounds.X+boardBounds.W, boardBounds.Y+boardBounds.H)
	case selPart != nil:
		rb := sim.RotatedBounds(selPart.X, selPart.Y, selSpec.Width, selSpec.Height, selPart.Rotate)
		boxL, boxT = toCanvas(rb.X, rb.Y)
		boxR, boxB = toCanvas(rb.X+rb.W, rb.Y+rb.H)
	case hasWire:
		pts := routedWires[a.Sim.SelectedWire]
		if len(pts) >= 2 {
			mid := pts[len(pts)/2]
			cx, cy := toCanvas(mid.X, mid.Y)
			boxL, boxR = cx-24, cx+24
			boxT, boxB = cy-10, cy+10
		} else {
			boxL, boxT, boxR, boxB = 60, 60, 120, 90
		}
	}

	cw := a.Sim.LastCanvasW
	ch := a.Sim.LastCanvasH
	if cw < 120 {
		cw = 800
	}
	if ch < 120 {
		ch = 360
	}

	expanded := a.Sim.SelectionMode != ""
	estW := float32(148)
	estH := float32(34)
	if expanded {
		estW = 296
		estH = 260
		if hasWire {
			estW = 268
			estH = 185
		}
	}
	const pad float32 = 10
	cx := (boxL + boxR) * 0.5
	left := max(pad, min(cw-estW-pad, cx-estW*0.5))
	top := boxB + 8
	if top+estH > ch-24 {
		if expanded && boxR+12+estW <= cw-pad {
			left = boxR + 12
			top = max(pad, min(ch-estH-24, boxT))
		} else if expanded && boxL-12-estW >= pad {
			left = boxL - 12 - estW
			top = max(pad, min(ch-estH-24, boxT))
		} else if boxT-estH-8 >= pad {
			top = boxT - estH - 8
		} else {
			top = max(pad, ch-estH-24)
		}
	}

	toggleMode := func(mode string) {
		if a.Sim.SelectionMode == mode {
			a.Sim.SelectionMode = ""
		} else {
			a.Sim.SelectionMode = mode
		}
	}

	ui.Column(c).
		Absolute().Left(left).Top(top).ZIndex(20).Gap(6).
		Children(func() {
			// 1. Compact Floating Icon Pill (matches Lioslab web .sel-pill)
			ui.Row(c).
				Height(30).Padding(0, 6).Gap(3).Radius(8).
				AlignItems(ui.Center).
				Background(Colors.Chrome).
				Border(1, Colors.Border).
				Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.50)).
				Children(func() {
					switch {
					case hasBoard:
						if zedIconBtn(c, icInfo, "Board Info & Pinout", a.Sim.SelectionMode == "info").Clicked() {
							toggleMode("info")
						}
						if zedIconBtn(c, icFileConfig, "Configure Board", a.Sim.SelectionMode == "config").Clicked() {
							toggleMode("config")
						}
						if zedIconBtn(c, icRotateCW, "Rotate Board 90° (R)", false).Clicked() {
							a.RotateSimSelection()
						}
					case selPart != nil:
						if zedIconBtn(c, icInfo, "Part Info & Pins", a.Sim.SelectionMode == "info").Clicked() {
							toggleMode("info")
						}
						if zedIconBtn(c, icFileConfig, "Configure Part & Controls", a.Sim.SelectionMode == "config").Clicked() {
							toggleMode("config")
						}
						if zedIconBtn(c, icRotateCW, "Rotate 90° (R)", false).Clicked() {
							a.RotateSimSelection()
						}
						if zedIconBtn(c, icCopy, "Duplicate Part", false).Clicked() {
							a.DuplicateSimSelection()
						}
						if zedIconBtn(c, icTrash, "Remove Part (Delete)", false).Clicked() {
							a.RemoveSimComponent(selPart.ID)
						}
					case hasWire:
						w := &d.Wires[a.Sim.SelectedWire]
						if zedIconBtn(c, icFileConfig, "Configure Wire & Color", a.Sim.SelectionMode == "config").Clicked() {
							toggleMode("config")
						}
						if len(w.Via) > 0 {
							if zedGhostBtn(c, nil, "Auto", false).Tooltip("Clear manual bends and auto-route").Clicked() {
								if !a.blockSimEditIfRunning() {
									w.Via = nil
									_ = sim.SaveDiagram(a.ProjectDir, d)
								}
							}
						}
						if zedIconBtn(c, icTrash, "Remove Wire (Delete)", false).Clicked() {
							if !a.blockSimEditIfRunning() {
								d.Wires = append(d.Wires[:a.Sim.SelectedWire], d.Wires[a.Sim.SelectedWire+1:]...)
								a.Sim.clearSelection()
								b.MarkDirty()
								_ = sim.SaveDiagram(a.ProjectDir, d)
							}
						}
					}
				})

			if a.Sim.SelectionMode == "" {
				return
			}

			// 2. Expanded Info / Configure Popover (matches Lioslab web .sel-popover)
			ui.Column(c).
				Width(estW).MaxHeight(max(160, ch-top-48)).
				Padding(10).Gap(8).Radius(8).
				Background(Colors.Surface).
				Border(1, Colors.Border).
				Shadow(0, 14, 34, 0, ui.RGBA(0, 0, 0, 0.58)).
				Children(func() {
					switch {
					case hasBoard:
						a.renderBoardPopoverBody(c, b, d)
					case selPart != nil:
						a.renderPartPopoverBody(c, b, d, selPart, selSpec)
					case hasWire && a.Sim.SelectedWire < len(d.Wires):
						a.renderWirePopoverBody(c, b, d, a.Sim.SelectedWire)
					}
				})
		})
}

func (a *App) renderBoardPopoverBody(c *ui.Context, b *sim.Bench, d *sim.Diagram) {
	bd := b.Board
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, bd.Name).FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1).NoWrap()
		if zedGhostBtn(c, nil, "Info", a.Sim.SelectionMode == "info").Clicked() {
			a.Sim.SelectionMode = "info"
		}
		if zedGhostBtn(c, nil, "Config", a.Sim.SelectionMode == "config").Clicked() {
			a.Sim.SelectionMode = "config"
		}
		if zedIconBtn(c, icClose, "Close", false).Clicked() {
			a.Sim.SelectionMode = ""
		}
	})
	if a.Sim.SelectionMode == "info" {
		ioCount := 0
		for _, p := range bd.Pins {
			if p.Pad >= 0 {
				ioCount++
			}
		}
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			specRow := func(k, v string) {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, k).FontSize(10.5).TextColor(Colors.TextMuted).Width(78)
					ui.Text(c, v).Font("monospace").FontSize(10.5).TextColor(Colors.Text)
				})
			}
			specRow("MCU", bd.Chip)
			specRow("Family", strings.ToUpper(bd.Family))
			specRow("Voltage", fmt.Sprintf("%.1f V", float64(bd.VCCmV)/1000.0))
			specRow("I/O Pins", fmt.Sprintf("%d", ioCount))
			if bd.LEDName != "" {
				specRow("LED Pin", bd.LEDName)
			}
			ui.Box(c).Height(2)
			if zedGhostBtn(c, icPinout, "View Full Pinout Diagram", false).Tooltip("Open interactive color-coded GPIO/SPI/I2C/UART/ADC pinout sheet").Clicked() {
				a.Sim.SelectionMode = ""
				a.Sim.PinoutFilter = "All"
				a.Sim.PinoutModalOpen = true
			}
		})
	} else {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
				if zedGhostBtn(c, icRotateCW, fmt.Sprintf("Rotate (%d°)", d.BoardRotate), false).Clicked() {
					a.RotateSimSelection()
				}
				if zedGhostBtn(c, icCpu, "Change Board…", false).Clicked() {
					a.Sim.SelectionMode = ""
					a.Sim.BoardPickerOpen = true
				}
				if zedGhostBtn(c, icPinout, "Pinout", false).Clicked() {
					a.Sim.SelectionMode = ""
					a.Sim.PinoutFilter = "All"
					a.Sim.PinoutModalOpen = true
				}
			})
			if a.Sim.Running {
				ui.Text(c, "Pause the simulation to rotate or swap boards.").FontSize(10).TextColor(Colors.TextDim)
			}
		})
	}
}

func (a *App) renderWirePopoverBody(c *ui.Context, b *sim.Bench, d *sim.Diagram, idx int) {
	w := &d.Wires[idx]
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, "Wire").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
		if zedIconBtn(c, icClose, "Close", false).Clicked() {
			a.Sim.SelectionMode = ""
		}
	})
	ui.Text(c, fmt.Sprintf("%s  →  %s", w.From, w.To)).Font("monospace").FontSize(10.5).TextColor(Colors.Accent)
	ui.Text(c, "Drag any segment 90°, double-click wire to add a bend, or drag/right-click bend dots.").FontSize(10).TextColor(Colors.TextDim)
	ui.Row(c).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
		for _, sw := range sim.WirePalette {
			swatch := sw
			col := parseHexColor(swatch.Hex, Colors.Success)
			btn := ui.ButtonBase(c).Width(17).Height(17).Radius(9).Background(col).Cursor(ui.CursorPointer).Tooltip(swatch.Name)
			if strings.EqualFold(w.Color, swatch.Hex) {
				btn.Border(2, Colors.Text)
			}
			if btn.Clicked() {
				if !a.blockSimEditIfRunning() {
					w.Color = swatch.Hex
					a.Sim.WireColor = swatch.Hex
					_ = sim.SaveDiagram(a.ProjectDir, d)
				}
			}
		}
	})
	ui.Row(c).FillWidth().Gap(6).Children(func() {
		if len(w.Via) > 0 {
			if zedGhostBtn(c, nil, fmt.Sprintf("Clear Bends (%d)", len(w.Via)), false).Clicked() {
				if !a.blockSimEditIfRunning() {
					w.Via = nil
					_ = sim.SaveDiagram(a.ProjectDir, d)
				}
			}
		}
		if zedGhostBtn(c, icTrash, "Remove Wire", false).Clicked() {
			if !a.blockSimEditIfRunning() {
				d.Wires = append(d.Wires[:idx], d.Wires[idx+1:]...)
				a.Sim.clearSelection()
				b.MarkDirty()
				_ = sim.SaveDiagram(a.ProjectDir, d)
			}
		}
	})
}

func (a *App) renderPartPopoverBody(c *ui.Context, b *sim.Bench, d *sim.Diagram, sel *sim.PartInstance, spec sim.PartSpec) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
		ui.Text(c, spec.Name).FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1).NoWrap()
		ui.Text(c, sel.ID).Font("monospace").FontSize(10).TextColor(Colors.TextDim).NoWrap()
		if zedGhostBtn(c, nil, "Info", a.Sim.SelectionMode == "info").Clicked() {
			a.Sim.SelectionMode = "info"
		}
		if zedGhostBtn(c, nil, "Config", a.Sim.SelectionMode == "config").Clicked() {
			a.Sim.SelectionMode = "config"
		}
		if zedIconBtn(c, icClose, "Close", false).Clicked() {
			a.Sim.SelectionMode = ""
		}
	})

	ui.Scroll(c).FillWidth().MaxHeight(220).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			if a.Sim.SelectionMode == "info" {
				ui.Text(c, fmt.Sprintf("Type: %s · Category: %s · Rotation: %d°", spec.Type, spec.Category, sel.Rotate)).
					Font("monospace").FontSize(10).TextColor(Colors.TextMuted)
				ui.Text(c, fmt.Sprintf("PINS (%d)", len(spec.Pins))).FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim)
				for _, pp := range spec.Pins {
					term := sel.ID + "." + pp.Name
					peer := d.ConnectedBoardPin(term)
					if peer == "" {
						peer = "unwired"
					}
					var vStr string
					b.WithReadLock(func() {
						if mv, ok := b.TerminalMillivoltsLocked(term); ok {
							vStr = fmt.Sprintf(" · %.2fV", float64(mv)/1000.0)
						}
					})
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, pp.Name).Font("monospace").FontSize(10.5).FontWeight(600).TextColor(Colors.Accent).Width(48)
						ui.Text(c, "→ "+peer+vStr).Font("monospace").FontSize(10.5).TextColor(Colors.TextMuted).Grow(1).NoWrap()
					})
				}
				return
			}

			// Interactive Controls (always live even while Running!)
			switch sel.Type {
			case "button", "slide-switch", "switch", "pir", "touch", "obstacle", "tilt", "dip-switch":
				lbl := "Trigger / Latch ON"
				if sel.Pressed {
					lbl = "Release (Active ON)"
				}
				if zedGhostBtn(c, nil, lbl, sel.Pressed).Clicked() {
					sel.Pressed = !sel.Pressed
					b.MarkDirty()
				}
			case "potentiometer", "photoresistor", "thermistor", "tmp36", "soil", "mq2", "flame", "sound", "microphone", "rain", "hall", "joystick":
				val := float64(sel.Value)
				ui.Text(c, fmt.Sprintf("Level: %.0f%% (%.2fV)", sel.Value, float64(b.Board.VCCmV)/1000.0*val/100.0)).FontSize(11).TextColor(Colors.TextMuted)
				if ui.Slider(c, &val, 0, 100).FillWidth().Changed() {
					sel.Value = float32(val)
					b.MarkDirty()
				}
			case "motor":
				state := "Stopped"
				if sel.Speed > 0 {
					state = fmt.Sprintf("Spinning CW · %.0f%%", sel.Speed*100)
				} else if sel.Speed < 0 {
					state = fmt.Sprintf("Spinning CCW · %.0f%%", -sel.Speed*100)
				}
				ui.Text(c, "Motor: "+state).FontSize(11).TextColor(Colors.Accent)
			case "relay":
				state := "De-energized (COM ↔ NC)"
				if sel.Pressed {
					state = "Energized (COM ↔ NO)"
				}
				ui.Text(c, "Relay: "+state).FontSize(11).TextColor(Colors.Success)
			case "hc-sr04", "hcsr04":
				val := float64(sel.Value)
				ui.Text(c, fmt.Sprintf("Distance: %.0f cm", sel.Value)).FontSize(11).TextColor(Colors.TextMuted)
				if ui.Slider(c, &val, 2, 400).FillWidth().Changed() {
					sel.Value = float32(val)
					b.MarkDirty()
				}
			case "dht22", "dht11", "bme280", "bmp280":
				val := float64(sel.Value)
				ui.Text(c, fmt.Sprintf("Temperature: %.1f °C", sel.Value)).FontSize(11).TextColor(Colors.TextMuted)
				if ui.Slider(c, &val, 0, 50).FillWidth().Changed() {
					sel.Value = float32(val)
					b.MarkDirty()
				}
			case "led":
				if sel.Props == nil {
					sel.Props = map[string]string{}
				}
				ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
					for _, col := range []string{"green", "red", "blue", "yellow", "white"} {
						if zedGhostBtn(c, nil, col, sel.Props["color"] == col).Clicked() {
							if !a.blockSimEditIfRunning() {
								sel.Props["color"] = col
								_ = sim.SaveDiagram(a.ProjectDir, d)
							}
						}
					}
				})
			}

			// Quick Pin Wiring Dropdowns
			if len(spec.Pins) > 0 && len(spec.Pins) <= 16 {
				ui.Text(c, "PIN WIRING").FontSize(9.5).FontWeight(600).TextColor(Colors.TextDim)
				targetPinOpts := make([]string, 0, len(b.Board.Pins)+len(d.Parts)*4+1)
				targetPinOpts = append(targetPinOpts, "Unwired")
				for _, bp := range b.Board.Pins {
					targetPinOpts = append(targetPinOpts, "board."+bp.Name)
				}
				for _, other := range d.Parts {
					if other.ID == sel.ID {
						continue
					}
					if oSpec, ok := sim.PartSpecByType(other.Type); ok {
						for _, op := range oSpec.Pins {
							targetPinOpts = append(targetPinOpts, other.ID+"."+op.Name)
						}
					}
				}
				for _, pp := range spec.Pins {
					partTerm := sel.ID + "." + pp.Name
					cur := d.ConnectedBoardPin(partTerm)
					if cur == "" {
						cur = "Unwired"
					}
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, pp.Name).Font("monospace").FontSize(10.5).TextColor(Colors.Text).Width(42)
						if zedSelect(c, &cur, targetPinOpts, nil, "Assign wire for "+partTerm).Changed() {
							if !a.blockSimEditIfRunning() {
								if cur == "Unwired" {
									d.SetWire(partTerm, "", "")
								} else {
									d.SetWire(partTerm, cur, "")
								}
								b.MarkDirty()
								_ = sim.SaveDiagram(a.ProjectDir, d)
							}
						}
					})
				}
			}

			// Actions row
			ui.Row(c).FillWidth().Gap(5).Wrap().Children(func() {
				if zedGhostBtn(c, icRotateCW, "Rotate", false).Clicked() {
					a.RotateSimSelection()
				}
				if zedGhostBtn(c, icCopy, "Duplicate", false).Clicked() {
					a.DuplicateSimSelection()
				}
				if zedGhostBtn(c, icTrash, "Remove", false).Clicked() {
					a.RemoveSimComponent(sel.ID)
				}
			})
			if a.Sim.Running {
				ui.Text(c, "Pause simulation to edit wiring or layout (controls above remain live).").FontSize(10).TextColor(Colors.TextDim)
			}
		})
	})
}

func (a *App) renderSimLogicStrip(c *ui.Context, b *sim.Bench) {
	ui.Box(c).
		FillWidth().Height(58).Shrink(0).
		Background(ui.RGB(22, 25, 31)).
		BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
		Draw(func(p *ui.Painter, r ui.Rect) {
			p.Text(r.X+8, r.Y+4, "LOGIC ANALYZER", 8.5, Colors.TextDim)
			b.WithReadLock(func() {
				pins := b.WatchedPins
				if len(pins) > 3 {
					pins = pins[:3]
				}
				for i, pinName := range pins {
					rowY := r.Y + 18 + float32(i)*13
					p.Text(r.X+8, rowY-2, pinName, 9, Colors.TextMuted)
					xStart := r.X + 56
					w := r.W - 66
					if w < 20 {
						continue
					}
					p.Line(xStart, rowY+6, xStart+w, rowY+6, 1, ui.RGBA(255, 255, 255, 0.08))
					// Plot recent transitions for pinName
					col := Colors.Success
					if i == 1 {
						col = Colors.Accent
					} else if i == 2 {
						col = Colors.Warning
					}
					var pts []sim.LogicSample
					for _, s := range b.Samples {
						if s.Pin == pinName {
							pts = append(pts, s)
						}
					}
					if len(pts) < 2 {
						continue
					}
					if len(pts) > 80 {
						pts = pts[len(pts)-80:]
					}
					tMin := pts[0].TimeUs
					tSpan := pts[len(pts)-1].TimeUs - tMin
					if tSpan == 0 {
						tSpan = 1
					}
					prevX := xStart
					prevY := rowY + 6
					if pts[0].Level != 0 {
						prevY = rowY
					}
					for _, s := range pts[1:] {
						nx := xStart + float32(s.TimeUs-tMin)/float32(tSpan)*w
						ny := rowY + 6
						if s.Level != 0 {
							ny = rowY
						}
						p.Line(prevX, prevY, nx, prevY, 1.3, col)
						p.Line(nx, prevY, nx, ny, 1.3, col)
						prevX, prevY = nx, ny
					}
					p.Line(prevX, prevY, xStart+w, prevY, 1.3, col)
				}
			})
		})
}

var (
	simPartMetaOnce  sync.Once
	simPartCats      []string
	simPartCatCounts map[string]int
)

func simPartCategory(sp sim.PartSpec) string {
	if sp.Category == "" {
		return "Other"
	}
	return sp.Category
}

func simPartCatalogMeta() ([]string, map[string]int) {
	simPartMetaOnce.Do(func() {
		simPartCatCounts = map[string]int{}
		for _, sp := range sim.PartCatalog() {
			cat := simPartCategory(sp)
			if _, ok := simPartCatCounts[cat]; !ok {
				simPartCats = append(simPartCats, cat)
			}
			simPartCatCounts[cat]++
		}
		slices.Sort(simPartCats)
	})
	return simPartCats, simPartCatCounts
}

// renderAddSimComponentDialog lets the user add any 2D component to the simulator workbench.
// Parts render in a fixed-height virtualized thumbnail grid so only the visible cards are built and painted.
func (a *App) renderAddSimComponentDialog(c *ui.Context) {
	if a.Sim == nil || !a.Sim.AddModalOpen {
		return
	}
	catalog := sim.PartCatalog()
	q := strings.ToLower(strings.TrimSpace(a.Sim.PartSearch))
	cat := a.Sim.PartCategory
	filtered := make([]sim.PartSpec, 0, len(catalog))
	for _, sp := range catalog {
		if cat != "" && simPartCategory(sp) != cat {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(sp.Name+" "+sp.Type+" "+sp.Category), q) {
			continue
		}
		filtered = append(filtered, sp)
	}
	filterKey := cat + "\x00" + q
	if a.Sim.partFilterKey != filterKey {
		a.Sim.partFilterKey = filterKey
		a.Sim.PartGrid.ScrollTo(0, ui.Start)
	}
	cats, counts := simPartCatalogMeta()

	ui.DialogBase(c, &a.Sim.AddModalOpen, func(backdrop ui.Element, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.55)).AlignItems(ui.Center).Justify(ui.Center)
		panel.
			Width(720).
			Height(600).
			Background(Colors.Dock).
			Border(1, Colors.Border).
			Radius(8).
			Padding(14).
			Gap(10).
			Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, "Add Lioslab Component").FontSize(14).FontWeight(600).TextColor(Colors.Text).Grow(1)
					ui.Text(c, fmt.Sprintf("%d of %d parts", len(filtered), len(catalog))).
						Font("monospace").FontSize(10.5).TextColor(Colors.TextDim).NoWrap()
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.AddModalOpen = false
					}
				})
				ui.TextInput(c, &a.Sim.PartSearch).Placeholder("Search LED, button, OLED, TFT, breadboard, servo, sensor…").FillWidth()

				ui.Row(c).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
					renderCatChip := func(label, value string, count int) {
						active := a.Sim.PartCategory == value
						chip := ui.ButtonBase(c).Key("pc-"+value).
							Padding(3, 8).Radius(4).Cursor(ui.CursorPointer).
							Label("Filter " + label)
						fg := Colors.TextMuted
						if active {
							chip.Background(Colors.Selected).Border(1, Colors.Accent)
							fg = Colors.Accent
						} else {
							chip.Background(Colors.Surface).Border(1, Colors.BorderSub)
						}
						chip.Children(func() {
							ui.Text(c, fmt.Sprintf("%s (%d)", label, count)).
								FontSize(10.5).FontWeight(map[bool]int{true: 600, false: 400}[active]).
								TextColor(fg).NoWrap()
						})
						if chip.Clicked() {
							a.Sim.PartCategory = value
						}
					}
					renderCatChip("All", "", len(catalog))
					for _, name := range cats {
						renderCatChip(name, name, counts[name])
					}
				})

				if len(filtered) == 0 {
					ui.Column(c).FillWidth().MinHeight(160).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
						ui.Text(c, fmt.Sprintf("No components match %q", strings.TrimSpace(a.Sim.PartSearch))).
							FontSize(12).TextColor(Colors.TextMuted)
						if zedGhostBtn(c, nil, "Clear Filters", false).Clicked() {
							a.Sim.PartSearch = ""
							a.Sim.PartCategory = ""
						}
					})
					return
				}

				ui.GridView(c, &a.Sim.PartGrid, len(filtered), 132, 124, func(i int) {
					sp := filtered[i]
					svg := sim.PartSVG(sp.Type, "")
					pinNames := make([]string, 0, len(sp.Pins))
					for _, pp := range sp.Pins {
						pinNames = append(pinNames, pp.Name)
					}
					pinSummary := strings.Join(pinNames, ", ")
					if pinSummary == "" {
						pinSummary = "No pins"
					}
					card := ui.ButtonBase(c).
						Column().FillWidth().Grow(1).MinHeight(0).
						Padding(7).Gap(4).Radius(6).
						Background(Colors.Surface).Border(1, Colors.BorderSub).
						AlignItems(ui.Stretch).Cursor(ui.CursorPointer).
						Label("Add " + sp.Name).
						Tooltip(fmt.Sprintf("%s · %s · Pins: %s", sp.Category, sp.Type, pinSummary))
					if card.Hovered() {
						card.Background(Colors.SurfaceHov).Border(1, Colors.Accent)
					}
					card.Children(func() {
						ui.Box(c).FillWidth().Height(62).Padding(4).Radius(4).
							Background(Colors.EditorBg).Border(1, Colors.BorderSub).
							AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							if svg != nil {
								ui.Image(c, svg).FillWidth().Height(54).Fit(ui.Contain)
							} else {
								ui.Icon(c, icCpu).FontSize(18).TextColor(Colors.TextDim)
							}
						})
						ui.Text(c, sp.Name).FontSize(11.5).FontWeight(500).TextColor(Colors.Text).NoWrap().Ellipsis("…")
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
							ui.Box(c).Grow(1).MinWidth(0).Clip().Children(func() {
								ui.Text(c, pinSummary).
									Font("monospace").FontSize(9.5).TextColor(Colors.TextDim).NoWrap().Ellipsis("…")
							})
							ui.Text(c, "+ Add").FontSize(9.5).FontWeight(500).TextColor(Colors.Accent).NoWrap()
						})
					})
					if card.Clicked() {
						a.AddSimComponent(sp.Type)
					}
				}).Grow(1).FillWidth().MinHeight(0).Clip()
			})
	})
}

func (z ZedColors) PanelBgCompat() ui.Color { return z.Dock }

func ledColorForProp(name string) ui.Color {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "red":
		return ui.RGB(239, 68, 68)
	case "blue":
		return ui.RGB(97, 175, 239)
	case "yellow", "amber":
		return ui.RGB(246, 229, 155)
	case "white":
		return ui.RGB(240, 244, 248)
	default:
		return ui.RGB(152, 195, 121)
	}
}

func parseHexColor(hexStr string, fallback ui.Color) ui.Color {
	h := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	if len(h) != 6 {
		return fallback
	}
	var r, g, b uint8
	if _, err := fmt.Sscanf(h, "%02x%02x%02x", &r, &g, &b); err != nil {
		return fallback
	}
	return ui.RGB(r, g, b)
}

func pinoutTagStyle(kind sim.PinTagKind) (bg, fg ui.Color) {
	switch kind {
	case sim.TagPower:
		return ui.RGBA(224, 108, 117, 0.24), ui.RGB(252, 165, 165) // Red/coral power
	case sim.TagGND:
		return ui.RGBA(100, 116, 139, 0.28), ui.RGB(203, 213, 225) // Slate ground
	case sim.TagI2C:
		return ui.RGBA(56, 189, 248, 0.22), ui.RGB(125, 211, 252) // Cyan I2C
	case sim.TagSPI:
		return ui.RGBA(74, 222, 128, 0.22), ui.RGB(134, 239, 172) // Green SPI
	case sim.TagUART:
		return ui.RGBA(250, 204, 21, 0.22), ui.RGB(253, 224, 71) // Yellow UART
	case sim.TagADC:
		return ui.RGBA(148, 163, 184, 0.22), ui.RGB(226, 232, 240) // Cool gray-blue ADC
	case sim.TagPWM:
		return ui.RGBA(192, 132, 252, 0.22), ui.RGB(216, 180, 254) // Purple PWM
	case sim.TagDAC:
		return ui.RGBA(251, 146, 60, 0.24), ui.RGB(253, 186, 116) // Orange DAC
	case sim.TagTouch:
		return ui.RGBA(244, 114, 182, 0.22), ui.RGB(249, 168, 212) // Pink Touch
	case sim.TagUSB:
		return ui.RGBA(96, 165, 250, 0.22), ui.RGB(147, 197, 253) // Blue USB
	case sim.TagOnboard:
		return ui.RGBA(45, 212, 191, 0.22), ui.RGB(94, 234, 212) // Teal Onboard
	case sim.TagWarn:
		return ui.RGBA(245, 158, 11, 0.24), ui.RGB(252, 211, 77) // Amber Warning
	default:
		return Colors.Surface, Colors.TextMuted
	}
}

// renderBoardPinoutDialog displays a RandomNerdTutorials-style color-coded pinout reference sheet
// for any of the 30 built-in Lioslab boards (plus custom board.json boards).
func (a *App) renderBoardPinoutDialog(c *ui.Context) {
	if a.Sim == nil || !a.Sim.PinoutModalOpen || a.Sim.Bench == nil || a.Sim.Bench.Board == nil {
		return
	}
	bd := a.Sim.Bench.Board
	pinout := sim.PinoutForBoard(bd)
	if a.Sim.PinoutFilter == "" {
		a.Sim.PinoutFilter = "All"
	}

	renderTagPill := func(tag sim.PinTag) {
		bg, fg := pinoutTagStyle(tag.Kind)
		ui.Box(c).Padding(2, 5).Radius(3).Background(bg).Shrink(0).Children(func() {
			ui.Text(c, tag.Label).Font("monospace").FontSize(9.5).FontWeight(600).TextColor(fg).NoWrap()
		})
	}

	renderPinBadge := func(p sim.BoardPin) {
		bg := Colors.Surface
		fg := Colors.Text
		if p.Kind == sim.PinVCC {
			bg = ui.RGB(185, 28, 28)
			fg = ui.RGB(255, 255, 255)
		} else if p.Kind == sim.PinGND {
			bg = ui.RGB(30, 34, 42)
			fg = ui.RGB(226, 232, 240)
		}
		ui.Box(c).MinWidth(46).Padding(2, 6).Radius(3).Background(bg).Border(1, Colors.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, p.Name).Font("monospace").FontSize(10).FontWeight(700).TextColor(fg).NoWrap()
		})
	}

	ui.DialogBase(c, &a.Sim.PinoutModalOpen, func(backdrop ui.Element, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.62)).AlignItems(ui.Center).Justify(ui.Center)
		panel.
			Width(880).
			MaxHeight(640).
			Background(Colors.Dock).
			Border(1, Colors.Border).
			Radius(10).
			Padding(16).
			Gap(10).
			Shadow(0, 18, 44, 0, ui.RGBA(0, 0, 0, 0.6)).
			Children(func() {
				// Header row
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
					ui.Icon(c, icCpu).FontSize(15).TextColor(Colors.Accent)
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, bd.Name+" — Pinout Reference").FontSize(14).FontWeight(700).TextColor(Colors.Text).NoWrap().Ellipsis("…")
						ui.Text(c, fmt.Sprintf("%s · %s · %.1fV · %d pins",
							strings.ToUpper(bd.Chip), strings.ToUpper(bd.Family), float64(bd.VCCmV)/1000.0, len(bd.Pins))).
							Font("monospace").FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
					})
					if zedIconBtn(c, icClose, "Close Pinout", false).Clicked() {
						a.Sim.PinoutModalOpen = false
					}
				})

				// Interactive capability filter chips
				filters := []string{"All", "I2C", "SPI", "UART", "ADC", "PWM", "Touch", "Power", "Onboard"}
				ui.Row(c).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
					for _, flt := range filters {
						f := flt
						active := strings.EqualFold(a.Sim.PinoutFilter, f)
						chip := ui.ButtonBase(c).Key("pf-"+f).Padding(3, 8).Radius(4).Cursor(ui.CursorPointer)
						fg := Colors.TextMuted
						if active {
							chip.Background(Colors.Selected).Border(1, Colors.Accent)
							fg = Colors.Accent
						} else {
							chip.Background(Colors.Surface).Border(1, Colors.BorderSub)
						}
						chip.Children(func() {
							ui.Text(c, f).FontSize(10.5).FontWeight(map[bool]int{true: 600, false: 400}[active]).TextColor(fg).NoWrap()
						})
						if chip.Clicked() {
							a.Sim.PinoutFilter = f
						}
					}
				})

				// Scrollable Visual Pinout Diagram + Notes
				ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Clip().Children(func() {
					ui.Column(c).FillWidth().Gap(12).Children(func() {
						// Main 3-column visual layout: Left Pins | Board SVG | Right Pins
						ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							if len(pinout.Left) > 0 {
								ui.Column(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.End).Children(func() {
									for i, entry := range pinout.Left {
										if !entry.MatchesFilter(a.Sim.PinoutFilter) {
											continue
										}
										ui.Row(c).Key(fmt.Sprintf("L-%d-%s", i, entry.Pin.Name)).Gap(4).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(func() {
											for j := len(entry.Tags) - 1; j >= 0; j-- {
												renderTagPill(entry.Tags[j])
											}
											renderPinBadge(entry.Pin)
										})
									}
								})
							}

							// Center Vector PCB Preview
							boardSVG := sim.BoardSVG(bd)
							maxW, maxH := float32(250), float32(340)
							if len(pinout.Left) == 0 || len(pinout.Right) == 0 {
								maxW = 340
							}
							scale := min(maxW/max(bd.Width, 1), maxH/max(bd.Height, 1))
							if scale > 1.4 {
								scale = 1.4
							}
							pw, ph := bd.Width*scale, bd.Height*scale
							ui.Box(c).Width(pw+12).Height(ph+12).Padding(6).Radius(8).
								Background(Colors.EditorBg).Border(1, Colors.BorderSub).
								AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
								Children(func() {
									if boardSVG != nil {
										ui.Box(c).Width(pw).Height(ph).Draw(func(p *ui.Painter, r ui.Rect) {
											p.Image(boardSVG, r, ui.Contain)
										})
									}
								})

							if len(pinout.Right) > 0 {
								ui.Column(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Start).Children(func() {
									for i, entry := range pinout.Right {
										if !entry.MatchesFilter(a.Sim.PinoutFilter) {
											continue
										}
										ui.Row(c).Key(fmt.Sprintf("R-%d-%s", i, entry.Pin.Name)).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
											renderPinBadge(entry.Pin)
											for _, tag := range entry.Tags {
												renderTagPill(tag)
											}
										})
									}
								})
							}
						})

						// Top & Bottom headers (for horizontal boards such as Arduino Uno / Nano / Mega)
						if len(pinout.Top) > 0 || len(pinout.Bottom) > 0 {
							ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Start).Children(func() {
								renderSideList := func(title string, list []sim.PinoutEntry) {
									if len(list) == 0 {
										return
									}
									ui.Column(c).Grow(1).MinWidth(0).Padding(8).Radius(6).Background(Colors.Surface).Border(1, Colors.BorderSub).Gap(4).Children(func() {
										ui.Text(c, title).FontSize(10).FontWeight(600).TextColor(Colors.TextDim)
										for i, entry := range list {
											if !entry.MatchesFilter(a.Sim.PinoutFilter) {
												continue
											}
											ui.Row(c).Key(fmt.Sprintf("%s-%d-%s", title, i, entry.Pin.Name)).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
												renderPinBadge(entry.Pin)
												for _, tag := range entry.Tags {
													renderTagPill(tag)
												}
											})
										}
									})
								}
								renderSideList("TOP HEADER", pinout.Top)
								renderSideList("BOTTOM HEADER", pinout.Bottom)
							})
						}

						// Onboard Peripherals Summary (Displays, Touch, Audio, SD, RGB, Camera)
						if len(pinout.OnboardNotes) > 0 {
							ui.Column(c).FillWidth().Padding(8, 10).Radius(6).Background(Colors.Surface).Border(1, Colors.BorderSub).Gap(3).Children(func() {
								ui.Text(c, "ONBOARD INTEGRATED PERIPHERALS").FontSize(9.5).FontWeight(700).TextColor(Colors.Accent)
								for _, note := range pinout.OnboardNotes {
									ui.Text(c, "• "+note).Font("monospace").FontSize(10).TextColor(Colors.Text)
								}
							})
						}

						// Hardware Warnings (SPI flash pins, input-only GPIOs, strapping pins)
						if len(pinout.Warnings) > 0 {
							ui.Column(c).FillWidth().Padding(8, 10).Radius(6).Background(Colors.WarningBg).Border(1, Colors.Warning).Gap(3).Children(func() {
								for _, w := range pinout.Warnings {
									ui.Text(c, w).FontSize(10.5).TextColor(Colors.Warning)
								}
							})
						}
					})
				})
			})
	})
}

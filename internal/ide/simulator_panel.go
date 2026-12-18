package ide

import (
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/liostech/lioside/internal/serial"
	"github.com/liostech/lioside/internal/sim"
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
	AddModalOpen     bool
	PartSearch       string
	BoardPickerOpen  bool
	BoardSearch      string
	BoardScroll      ui.ScrollState
	focusBoardPicker bool
	InspectorTab     int // 0 = Components & Wiring, 1 = CPU Registers & Breakpoints

	// Layout & 2D Viewport Zoom/Pan state
	Layout     int     // SimLayoutDock, SimLayoutSide, SimLayoutFull
	SplitWidth float32 // Editor pane width in SimLayoutSide
	Zoom       float32 // 0.5 .. 2.0 (default 1.0)
	PanX       float32
	PanY       float32
	Panning    bool

	// Direct 2D canvas interaction state (drag-and-drop & click pin-to-pin wiring)
	HoverTerminal string
	WiringFrom    string
	DraggingPart  string
	DragMoved     bool
	WasPressed    bool
	MouseX        float32
	MouseY        float32
	MouseInside   bool
	SelectedWire  int
	HoverWire     int
	WireColor     string // optional chosen color from sim.WirePalette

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
	sel := ""
	if len(d.Parts) > 0 {
		sel = d.Parts[0].ID
	}
	return &SimState{
		Cache:        sim.DefaultCache(),
		Bench:        b,
		Status:       "Idle — click Run to simulate built firmware",
		SpeedLabel:   "1x",
		SelectedPart: sel,
		SelectedWire: -1,
		HoverWire:    -1,
		Layout:       SimLayoutDock,
		SplitWidth:   540,
		Zoom:         1.0,
	}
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
	a.Sim.WiringFrom = ""
	a.Sim.DraggingPart = ""
	a.Sim.DragMoved = false
	a.Sim.Panning = false
	a.Sim.SelectedWire = -1
	a.Sim.HoverWire = -1
	a.Sim.BoardPickerOpen = false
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

// SyncSimDiagramForWorkspace loads <project>/lioslab.json or auto-selects the matching Lioslab board from platformio.ini.
func (a *App) SyncSimDiagramForWorkspace() {
	if a.Sim == nil {
		return
	}
	a.StopSimulation()
	a.resetSimTransientState()
	fallback := "uno"
	if a.Config != nil {
		for _, e := range a.Config.Envs {
			if e.Name == a.ActiveEnv && e.Board != "" {
				fallback = sim.MapPlatformIOBoard(e.Board)
				break
			}
		}
	}
	d := sim.LoadDiagram(a.ProjectDir, fallback)
	a.Sim.Bench = sim.NewBench(d)
	a.Sim.Bench.OnUARTByte = a.handleSimUARTByte
	if len(d.Parts) > 0 {
		a.Sim.SelectedPart = d.Parts[0].ID
	} else {
		a.Sim.SelectedPart = ""
	}
	a.Sim.Status = "Ready · " + a.Sim.Bench.Board.SummaryLabel()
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

// ZoomSim adjusts the 2D canvas zoom level clamped cleanly between 0.5x and 2.0x.
func (a *App) ZoomSim(delta float32) {
	if a.Sim == nil {
		return
	}
	z := a.Sim.Zoom + delta
	if z < 0.5 {
		z = 0.5
	}
	if z > 2.0 {
		z = 2.0
	}
	a.Sim.Zoom = float32(math.Round(float64(z)*20.0) / 20.0)
	a.SaveAppState()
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
func (a *App) SwitchSimBoard(boardID string) {
	a.StopSimulation()
	a.resetSimTransientState()
	b := sim.BoardByID(boardID)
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
}

// AddSimComponent places a new 2D component on the workbench and selects it in the inspector.
func (a *App) AddSimComponent(partType string) {
	if a.Sim.Bench == nil || a.Sim.Bench.Diagram == nil {
		return
	}
	if inst, ok := a.Sim.Bench.Diagram.AddPart(partType); ok {
		a.Sim.SelectedPart = inst.ID
		a.Sim.AddModalOpen = false
		_ = sim.SaveDiagram(a.ProjectDir, a.Sim.Bench.Diagram)
		a.queueToast("Component Added", fmt.Sprintf("%s (%s) — assign its pins in the Inspector.", inst.Label, inst.ID), false)
	}
}

// RemoveSimComponent removes a placed component and its wires.
func (a *App) RemoveSimComponent(partID string) {
	if a.Sim.Bench == nil || a.Sim.Bench.Diagram == nil {
		return
	}
	a.Sim.Bench.Diagram.RemovePart(partID)
	if a.Sim.SelectedPart == partID {
		a.Sim.SelectedPart = ""
		if len(a.Sim.Bench.Diagram.Parts) > 0 {
			a.Sim.SelectedPart = a.Sim.Bench.Diagram.Parts[0].ID
		}
	}
	_ = sim.SaveDiagram(a.ProjectDir, a.Sim.Bench.Diagram)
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

		// Auto-match ESP32 board chip ID from firmware.bin header so mismatched lioslab.json never prints "invalid header"!
		if fwErr == nil && fwPath != "" {
			if detectedID := sim.DetectFirmwareBoardID(fwPath); detectedID != "" && detectedID != board.ID {
				matched := sim.BoardByID(detectedID)
				if matched != nil && matched.ID == detectedID {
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

			// Load DWARF debug info lazily (only if user has active breakpoints or is viewing CPU tab)
			// and filter strictly to project source files (saves ~25-50 MB on ESP32 firmware.elf!).
			a.Sim.LineMap = nil
			if a.hasAnyBreakpoints() || a.Sim.InspectorTab == 1 {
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
						a.Sim.InspectorTab = 1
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
				uartChunk := a.takeSimUARTChunk()
				var regs []sim.RegValue
				if snapCounter%15 == 0 && a.Sim.InspectorTab == 1 {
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
	a.Sim.Status = "Paused"
}

// StopSimulation halts the loop and releases the active WASM runtime and snapshots.
func (a *App) StopSimulation() {
	if a.Sim == nil {
		return
	}
	a.PauseSimulation()
	if a.Sim.Bench != nil && a.Sim.Bench.Engine != nil {
		_ = a.Sim.Bench.Engine.Close(context.Background())
		a.Sim.Bench.AttachEngine(nil)
		go debug.FreeOSMemory()
	}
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

// ResetSimulation resets the simulated MCU back to power-on.
func (a *App) ResetSimulation() {
	if a.Sim.Bench != nil && a.Sim.Bench.Engine != nil {
		_ = a.Sim.Bench.Engine.Reset(context.Background())
		a.Sim.setVirtualTimeUs(0)
		a.Sim.Bench.WithReadLock(func() {
			a.Sim.Bench.Samples = nil
		})
		a.Sim.mu.Lock()
		a.Sim.uartBuf.Reset()
		a.Sim.mu.Unlock()
		a.Sim.uartPartial = false
		a.Sim.Status = "Reset"
	}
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
			ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label("Loading WASM engine")
		} else if a.Sim.Running {
			if zedGhostBtn(c, icStop, "Pause", true).Tooltip("Pause Simulation").Clicked() {
				a.PauseSimulation()
			}
		} else {
			runBtn := ui.ButtonBase(c).
				Height(22).Padding(0, 9).Gap(5).Radius(4).
				Background(Colors.SuccessBg).Border(1, Colors.Success).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Tooltip(a.TipWithShortcut("Run Firmware in Lioslab WASM Simulator", "pio.simulate"))
			runBtn.Children(func() {
				ui.Icon(c, icPlay).FontSize(11).TextColor(Colors.Success)
				ui.Text(c, "Run").FontSize(11).FontWeight(600).TextColor(Colors.Success)
			})
			if runBtn.Clicked() {
				a.StartSimulation()
			}
		}

		if zedGhostBtn(c, nil, "Step", false).Tooltip("Step 1 ms of virtual time").Clicked() {
			a.StepSimulation()
		}
		if zedGhostBtn(c, nil, "Rewind", false).Tooltip("Time-travel rewind to previous snapshot").Clicked() {
			a.RewindSimulation()
		}
		if zedIconBtn(c, icRefresh, "Reset Simulated MCU", false).Clicked() {
			a.ResetSimulation()
		}

		// Speed selector
		speedOpts := []string{"0.5x", "1x", "2x", "Max"}
		if zedSelect(c, &a.Sim.SpeedLabel, speedOpts, nil, "Simulation Speed").Changed() {
			a.SaveAppState()
		}

		// Searchable Fixed-Height Board Selector Dropdown (30 official Lioslab boards)
		a.renderSimBoardPicker(c, b)
	}

	renderZoomAndLayoutControls := func() {
		// + Add Component button
		if zedGhostBtn(c, icPlus, "Part", a.Sim.AddModalOpen).Tooltip("Add 2D Component (LED, Button, Pot, OLED, TFT, Sensor…)").Clicked() {
			a.Sim.AddModalOpen = true
		}

		// 2D Canvas Zoom Controls (- / 100% / +)
		ui.Row(c).Gap(1).AlignItems(ui.Center).
			Background(Colors.Surface).Radius(4).Padding(1, 2).
			Border(1, Colors.BorderSub).Shrink(0).
			Children(func() {
				if zedGhostBtn(c, nil, "−", false).Tooltip("Zoom Out Simulator Canvas").Clicked() {
					a.ZoomSim(-0.15)
				}
				zPct := fmt.Sprintf("%d%%", int(math.Round(float64(a.Sim.Zoom)*100)))
				if zedGhostBtn(c, nil, zPct, a.Sim.Zoom != 1.0 || a.Sim.PanX != 0 || a.Sim.PanY != 0).Tooltip("Reset Zoom & Pan to 100%").Clicked() {
					a.ResetSimView()
				}
				if zedGhostBtn(c, nil, "+", false).Tooltip("Zoom In Simulator Canvas").Clicked() {
					a.ZoomSim(0.15)
				}
			})

		ui.Box(c).Grow(1)

		// Status & virtual time telemetry
		ui.Text(c, fmt.Sprintf("%.1f ms", a.Sim.virtualTimeUs()/1000.0)).
			Font("monospace").FontSize(11).TextColor(Colors.Accent).NoWrap()
		if !isSide {
			ui.Text(c, a.Sim.Status).FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
		}

		if zedGhostBtn(c, nil, "Save", false).Tooltip("Save board, parts & wires to lioslab.json").Clicked() {
			a.SaveSimDiagram()
		}
		if zedGhostBtn(c, nil, "VCD", false).Tooltip("Export Logic Analyzer waveform as sim_trace.vcd").Clicked() {
			a.ExportSimVCD()
		}

		// 3-Way Simulator Layout Switcher: Dock (Bottom) | Split (Side-by-Side with Code) | Full (Dedicated Page)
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
		// 1. Compact Workbench Transport, Zoom & Layout Controls (2 clean rows in Split mode, 1 row in Dock/Full)
		if isSide {
			ui.Row(c).
				FillWidth().Height(30).Padding(0, 8).Gap(5).
				AlignItems(ui.Center).
				Background(Colors.Chrome).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
				Shrink(0).
				Children(func() {
					renderTransportControls()
					ui.Box(c).Grow(1)
					ui.Text(c, a.Sim.Status).FontSize(10).TextColor(Colors.TextMuted).NoWrap()
				})
			ui.Row(c).
				FillWidth().Height(30).Padding(0, 8).Gap(5).
				AlignItems(ui.Center).
				Background(Colors.TabBar).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
				Shrink(0).
				Children(renderZoomAndLayoutControls)
		} else {
			ui.Row(c).
				FillWidth().Height(32).Padding(0, 10).Gap(6).
				AlignItems(ui.Center).
				Background(Colors.Chrome).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
				Shrink(0).
				Children(func() {
					renderTransportControls()
					renderZoomAndLayoutControls()
				})
		}

		// 2. Main Split: vertical stack in Side-by-Side mode so canvas stays wide; horizontal in Dock & Full modes
		if isSide {
			ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
				a.renderSimBenchCanvas(c, b, d)
				a.renderSimLogicStrip(c, b)
				a.renderSimInspector(c, b, d, true)
			})
		} else {
			ui.Row(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
				ui.Column(c).Grow(1).FillHeight().MinWidth(0).Children(func() {
					a.renderSimBenchCanvas(c, b, d)
					a.renderSimLogicStrip(c, b)
				})
				a.renderSimInspector(c, b, d, false)
			})
		}
	})
}

// renderSimBoardPicker renders a fixed-height searchable dropdown for all 30 official Lioslab boards.
func (a *App) renderSimBoardPicker(c *ui.Context, b *sim.Bench) {
	trigger := ui.ButtonBase(c).
		Height(24).Padding(0, 6).Gap(5).Radius(4).
		AlignItems(ui.Center).Cursor(ui.CursorPointer).
		Label("Change Simulated Board").
		Tooltip("Search & Switch Simulated Board (30 Lioslab boards)")
	if trigger.Hovered() || a.Sim.BoardPickerOpen {
		trigger.Background(Colors.SurfaceHov)
	}
	trigger.Children(func() {
		ui.Icon(c, icCpu).FontSize(12).TextColor(Colors.TextMuted)
		ui.Text(c, b.Board.Name).FontSize(11.5).TextColor(Colors.Text).NoWrap()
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
			Width(296).
			Height(316).
			Padding(8).
			Gap(6).
			Radius(8).
			Background(Colors.Surface).
			Border(1, Colors.Border).
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.52)).
			Clip().
			Children(func() {
				boards := sim.BoardCatalog()
				q := strings.ToLower(strings.TrimSpace(a.Sim.BoardSearch))
				filtered := make([]*sim.BoardDef, 0, len(boards))
				for _, bd := range boards {
					if q == "" || strings.Contains(strings.ToLower(bd.Name+" "+bd.ID+" "+bd.Family), q) {
						filtered = append(filtered, bd)
					}
				}

				// Search bar row
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					inp := ui.TextInput(c, &a.Sim.BoardSearch).
						Placeholder("Search boards (esp32, uno, pico, stm32…)").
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
								Cursor(ui.CursorPointer)
							fg := Colors.Text
							if active {
								row.Background(Colors.Selected)
								fg = Colors.Accent
							} else if row.Hovered() {
								row.Background(Colors.SurfaceHov)
							}
							row.Children(func() {
								ui.Text(c, board.Name).FontSize(11.5).FontWeight(map[bool]int{true: 600, false: 400}[active]).TextColor(fg).Grow(1).NoWrap()
								ui.Box(c).Padding(1, 5).Radius(3).Background(Colors.Dock).Shrink(0).Children(func() {
									ui.Text(c, strings.ToUpper(board.Family)).Font("monospace").FontSize(9).TextColor(Colors.TextDim).NoWrap()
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
	if z < 0.5 || z > 2.0 {
		z = 1.0
		a.Sim.Zoom = 1.0
	}
	ox := padX + a.Sim.PanX
	oy := padY + a.Sim.PanY
	toWorld := func(cx, cy float32) (float32, float32) {
		return (cx - ox) / z, (cy - oy) / z
	}

	// Escape cancels active pin-to-pin wiring or wire selection; Backspace/Delete deletes selected wire
	if c.KeyDown(ui.KeyEscape) {
		a.Sim.WiringFrom = ""
		a.Sim.SelectedWire = -1
	}
	if a.Sim.SelectedWire >= 0 && a.Sim.SelectedWire < len(d.Wires) && (c.KeyDown(ui.KeyBackspace) || c.KeyDown(ui.KeyDelete)) {
		d.Wires = append(d.Wires[:a.Sim.SelectedWire], d.Wires[a.Sim.SelectedWire+1:]...)
		a.Sim.SelectedWire = -1
		_ = sim.SaveDiagram(a.ProjectDir, d)
	}

	// Build obstacle rects & terminal lookup in pure WORLD coordinates (board origin at 0,0) so zoom/pan are invariant!
	bd := b.Board
	obstacles := make([]sim.Rect, 0, len(d.Parts)+1)
	obstacles = append(obstacles, sim.Rect{X: 4, Y: 4, W: bd.Width - 8, H: bd.Height - 8})
	for _, inst := range d.Parts {
		if spec, ok := sim.PartSpecByType(inst.Type); ok {
			obstacles = append(obstacles, sim.Rect{X: inst.X + 3, Y: inst.Y + 3, W: spec.Width - 6, H: spec.Height - 6})
		}
	}
	worldTerm := func(term string) (sim.Pt, string, bool) {
		if strings.HasPrefix(term, "board.") {
			if bp, ok := bd.FindPin(strings.TrimPrefix(term, "board.")); ok {
				return sim.Pt{X: bp.X, Y: bp.Y}, bp.Side, true
			}
			return sim.Pt{}, "", false
		}
		parts := strings.SplitN(term, ".", 2)
		if len(parts) != 2 {
			return sim.Pt{}, "", false
		}
		for _, inst := range d.Parts {
			if inst.ID == parts[0] {
				if spec, ok := sim.PartSpecByType(inst.Type); ok {
					for _, pp := range spec.Pins {
						if pp.Name == parts[1] {
							side := "bottom"
							if pp.X <= 12 {
								side = "left"
							} else if pp.X >= spec.Width-12 {
								side = "right"
							}
							return sim.Pt{X: inst.X + pp.X, Y: inst.Y + pp.Y}, side, true
						}
					}
				}
			}
		}
		return sim.Pt{}, "", false
	}

	// Route wires using Lioslab's obstacle-avoiding Manhattan router ONLY when layout/wires changed!
	var keyB strings.Builder
	keyB.WriteString(bd.ID)
	for _, inst := range d.Parts {
		fmt.Fprintf(&keyB, "|%s:%s:%.0f,%.0f", inst.ID, inst.Type, inst.X, inst.Y)
	}
	for _, w := range d.Wires {
		fmt.Fprintf(&keyB, ";%s>%s", w.From, w.To)
	}
	cacheKey := keyB.String()
	routedWires := a.Sim.cachedWires
	if cacheKey != a.Sim.wireCacheKey || len(routedWires) != len(d.Wires) {
		routedWires = make([][]sim.Pt, len(d.Wires))
		var occupied []sim.WireSegment
		for i, w := range d.Wires {
			p0, s0, ok0 := worldTerm(w.From)
			p1, s1, ok1 := worldTerm(w.To)
			if !ok0 || !ok1 {
				continue
			}
			pts := sim.RouteWire(p0, s0, p1, s1, obstacles, occupied)
			routedWires[i] = pts
			occupied = append(occupied, sim.SegmentsOf(pts)...)
		}
		a.Sim.wireCacheKey = cacheKey
		a.Sim.cachedWires = routedWires
	}

	canvas := ui.Box(c).
		Grow(1).FillWidth().MinHeight(180).
		Background(ui.RGB(28, 31, 38)).
		Cursor(ui.CursorPointer)

	// Direct interactive hit-testing in world coordinates: pin -> component -> wire -> pan background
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
			dx, dy := x-bp.X, y-bp.Y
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
				dx, dy := x-(inst.X+pp.X), y-(inst.Y+pp.Y)
				if dx*dx+dy*dy <= hitR*hitR {
					return inst.ID + "." + pp.Name
				}
			}
		}
		return ""
	}
	hitWire := func(x, y float32) int {
		tol := float32(6.5) / z
		if tol < 4.5 {
			tol = 4.5
		}
		for i := len(routedWires) - 1; i >= 0; i-- {
			if len(routedWires[i]) >= 2 && sim.HitTestWire(x, y, routedWires[i], tol) {
				return i
			}
		}
		return -1
	}
	hitPart := func(x, y float32) *sim.PartInstance {
		for i := len(d.Parts) - 1; i >= 0; i-- {
			inst := d.Parts[i]
			spec, ok := sim.PartSpecByType(inst.Type)
			if !ok {
				continue
			}
			if x >= inst.X && x <= inst.X+spec.Width && y >= inst.Y && y <= inst.Y+spec.Height {
				return inst
			}
		}
		return nil
	}

	if over {
		a.Sim.HoverTerminal = hitTerminal(wmx, wmy)
		if a.Sim.HoverTerminal == "" {
			a.Sim.HoverWire = hitWire(wmx, wmy)
		} else {
			a.Sim.HoverWire = -1
		}
	} else {
		a.Sim.HoverTerminal = ""
		a.Sim.HoverWire = -1
	}

	// Start press: pin (click-to-wire) -> component (select/drag/toggle) -> wire (select) -> empty background (pan!)
	pressed := canvas.Pressed()
	if pressed && !a.Sim.WasPressed && over {
		if term := hitTerminal(wmx, wmy); term != "" {
			a.Sim.SelectedWire = -1
			a.Sim.Panning = false
			if a.Sim.WiringFrom == "" {
				a.Sim.WiringFrom = term
			} else if a.Sim.WiringFrom == term {
				a.Sim.WiringFrom = ""
			} else {
				src, dst := a.Sim.WiringFrom, term
				if d.AddWire(src, dst, a.Sim.WireColor) {
					_ = sim.SaveDiagram(a.ProjectDir, d)
					a.queueToast("Wire Connected", src+" ↔ "+dst, false)
				}
				a.Sim.WiringFrom = ""
			}
		} else if inst := hitPart(wmx, wmy); inst != nil {
			a.Sim.WiringFrom = ""
			a.Sim.SelectedWire = -1
			a.Sim.SelectedPart = inst.ID
			a.Sim.DraggingPart = inst.ID
			a.Sim.DragMoved = false
			a.Sim.Panning = false
		} else if wi := hitWire(wmx, wmy); wi >= 0 {
			a.Sim.WiringFrom = ""
			a.Sim.SelectedWire = wi
			a.Sim.Panning = false
		} else {
			a.Sim.WiringFrom = ""
			a.Sim.SelectedWire = -1
			a.Sim.Panning = true
		}
	}

	if dx, dy, dragging := canvas.Dragged(); dragging {
		if a.Sim.DraggingPart != "" {
			if math.Abs(float64(dx)) > 0.2 || math.Abs(float64(dy)) > 0.2 {
				a.Sim.DragMoved = true
			}
			for _, inst := range d.Parts {
				if inst.ID == a.Sim.DraggingPart {
					inst.X = max(-100, inst.X+dx/z)
					inst.Y = max(-100, inst.Y+dy/z)
					break
				}
			}
		} else if a.Sim.Panning {
			a.Sim.PanX += dx
			a.Sim.PanY += dy
		}
	}

	if !pressed && a.Sim.WasPressed {
		if a.Sim.DraggingPart != "" {
			for _, inst := range d.Parts {
				if inst.ID == a.Sim.DraggingPart {
					if a.Sim.DragMoved {
						inst.X = float32(math.Round(float64(inst.X)/10.0) * 10.0)
						inst.Y = float32(math.Round(float64(inst.Y)/10.0) * 10.0)
						_ = sim.SaveDiagram(a.ProjectDir, d)
					} else if inst.Type == "button" || inst.Type == "switch" || inst.Type == "slide-switch" ||
						inst.Type == "pir" || inst.Type == "touch" || inst.Type == "obstacle" || inst.Type == "tilt" || inst.Type == "dip-switch" {
						inst.Pressed = !inst.Pressed
					}
					break
				}
			}
			a.Sim.DraggingPart = ""
			a.Sim.DragMoved = false
		}
		a.Sim.Panning = false
	}
	a.Sim.WasPressed = pressed

	boardSVG := sim.BoardSVG(bd)

	// Build static layer signature (everything that stays identical across 60 FPS simulation frames)
	var staticKeyB strings.Builder
	staticKeyB.WriteString(cacheKey)
	fmt.Fprintf(&staticKeyB, "|z:%.3f|o:%.1f,%.1f|sel:%s|sw:%d|hw:%d", z, ox, oy, a.Sim.SelectedPart, a.Sim.SelectedWire, a.Sim.HoverWire)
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

	canvas.Draw(func(p *ui.Painter, r ui.Rect) {
		sx := func(wx float32) float32 { return r.X + ox + wx*z }
		sy := func(wy float32) float32 { return r.Y + oy + wy*z }

		// 1. Static GPU RenderTexture2D Layer (Retina-crisp, memory-bounded):
		// Bakes grid + Board PCB SVG + routed wires + static base component SVGs + part/pin labels
		// ONCE whenever layout/zoom/pan/selection/size changes -> 1 GPU texture blit per 60 FPS frame!
		// Cap total texture area to ~1.6M px (~6.4 MB RGBA max) so 4K/5K fullscreen windows stay lean.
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
			cs := z * scale
			cox := ox * scale
			coy := oy * scale
			csx := func(wx float32) float32 { return cox + wx*cs }
			csy := func(wy float32) float32 { return coy + wy*cs }
			wPx := float32(pw)
			hPx := float32(ph)

			a.Sim.staticCanvas.Draw(p, func(cp *ui.Painter) {
				// 1a. Engineering grid lines
				gridCol := ui.RGBA(255, 255, 255, 0.045)
				step := 32 * cs
				if step < 16*scale {
					step = 16 * scale
				}
				startX := float32(math.Mod(float64(cox), float64(step)))
				if startX < 0 {
					startX += step
				}
				startY := float32(math.Mod(float64(coy), float64(step)))
				if startY < 0 {
					startY += step
				}
				for gx := startX; gx < wPx; gx += step {
					cp.Line(gx, 0, gx, hPx, scale, gridCol)
				}
				for gy := startY; gy < hPx; gy += step {
					cp.Line(0, gy, wPx, gy, scale, gridCol)
				}

				// 1b. Official Lioslab Vector PCB SVG
				if boardSVG != nil {
					cp.Image(boardSVG, ui.Rect{X: csx(0), Y: csy(0), W: bd.Width * cs, H: bd.Height * cs}, ui.Contain)
				}

				// 1c. Obstacle-Aware Orthogonal Routed Wires (with selection/hover glow)
				for idx, pts := range routedWires {
					if len(pts) < 2 || idx >= len(d.Wires) {
						continue
					}
					w := d.Wires[idx]
					wc := parseHexColor(w.Color, Colors.Success)
					isSel := idx == a.Sim.SelectedWire
					isHov := idx == a.Sim.HoverWire
					if isSel || isHov {
						glow := ui.RGBA(97, 175, 239, 0.45)
						if isHov && !isSel {
							glow = ui.RGBA(255, 255, 255, 0.25)
						}
						for i := 0; i < len(pts)-1; i++ {
							cp.Line(csx(pts[i].X), csy(pts[i].Y), csx(pts[i+1].X), csy(pts[i+1].Y), 6.0*cs, glow)
						}
					}
					for i := 0; i < len(pts)-1; i++ {
						cp.Line(csx(pts[i].X), csy(pts[i].Y), csx(pts[i+1].X), csy(pts[i+1].Y), 3.6*cs, ui.RGBA(12, 15, 20, 0.7))
					}
					for i := 0; i < len(pts)-1; i++ {
						cp.Line(csx(pts[i].X), csy(pts[i].Y), csx(pts[i+1].X), csy(pts[i+1].Y), 2.2*cs, wc)
					}
					p0, pn := pts[0], pts[len(pts)-1]
					dotR := 3 * cs
					cp.Fill(ui.Rect{X: csx(p0.X) - dotR, Y: csy(p0.Y) - dotR, W: dotR * 2, H: dotR * 2}, wc, dotR)
					cp.Fill(ui.Rect{X: csx(pn.X) - dotR, Y: csy(pn.Y) - dotR, W: dotR * 2, H: dotR * 2}, wc, dotR)
				}

				// 1d. Static Component Base SVGs, selection rings, part ID labels & pin name labels
				for _, inst := range d.Parts {
					spec, ok := sim.PartSpecByType(inst.Type)
					if !ok {
						continue
					}
					cr := ui.Rect{X: csx(inst.X), Y: csy(inst.Y), W: spec.Width * cs, H: spec.Height * cs}
					if layer := sim.PartAnimatedLayers(inst.Type); layer != nil && layer.BaseSVG != nil && layer.MovingSVG != nil {
						cp.Image(layer.BaseSVG, cr, ui.Contain)
					} else {
						partSVG := sim.PartSVG(inst.Type, inst.Props["color"])
						cp.Image(partSVG, cr, ui.Contain)
					}
					if inst.ID == a.Sim.SelectedPart {
						cp.Stroke(ui.Rect{X: cr.X - 2*scale, Y: cr.Y - 2*scale, W: cr.W + 4*scale, H: cr.H + 4*scale}, Colors.Accent, 7*scale, 1.4*scale)
					}
					cp.Text(cr.X+2*scale, cr.Y-11*cs, inst.ID, max(7.5, 9*z)*scale, Colors.TextMuted)
					for _, pp := range spec.Pins {
						px, py := csx(inst.X+pp.X), csy(inst.Y+pp.Y)
						cp.Text(px-6*cs, py-14*cs, pp.Name, max(7, 8*z)*scale, ui.RGBA(230, 236, 244, 0.85))
					}
				}
				// 1e. Static idle footer hint baked once (0 CoreText shaping during 60 FPS animation!)
				cp.Text(10*scale, hPx-16*scale, "Drag parts · Drag background to pan · −/+ to zoom · Click 2 pins to wire · Click wire to recolor/delete", 9.5*scale, Colors.TextDim)
			})
			a.Sim.staticCanvasKey = staticKey
		}

		if a.Sim.staticCanvas != nil {
			p.Image(a.Sim.staticCanvas.Bitmap(), r, ui.FillBox)
		}

		// 2. Dynamic 60 FPS GPU Overlay Pass (race-free under Bench read lock):
		// Paints ONLY live changing state (onboard LED, HIGH pin rings, rotating/sliding SVG layers,
		// glowing LEDs/7-seg/OLED/TFT/motors/relays/sensors) with zero IDE view rebuilds!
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
			// Refresh OLED/TFT GPU bitmaps lazily ONLY when pixels changed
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

			// 2a. Onboard LED_BUILTIN dynamic glow overlay
			ledLit := b.BuiltInLEDBrightnessLocked()
			if ledLit > 0.05 {
				ledX := sx(bd.Width - 28)
				ledY := sy(26)
				p.Fill(ui.Rect{X: ledX - 6*z, Y: ledY - 6*z, W: 18 * z, H: 18 * z}, ui.RGBA(246, 229, 155, 0.45*ledLit), 9*z)
				p.Fill(ui.Rect{X: ledX, Y: ledY, W: 6 * z, H: 6 * z}, ui.RGB(246, 229, 155), 3*z)
			}

			// 2b. Live logic rings & interactive pin hover highlights over exact Lioslab SVG pads
			for _, bp := range bd.Pins {
				px, py := sx(bp.X), sy(bp.Y)
				termID := "board." + bp.Name
				hovered := a.Sim.HoverTerminal == termID || a.Sim.WiringFrom == termID
				if hovered {
					p.Fill(ui.Rect{X: px - 6*z, Y: py - 6*z, W: 12 * z, H: 12 * z}, ui.RGBA(97, 175, 239, 0.35), 6*z)
					p.Stroke(ui.Rect{X: px - 5.5*z, Y: py - 5.5*z, W: 11 * z, H: 11 * z}, Colors.Accent, 5.5*z, 1.5)
				} else if bp.Pad >= 0 && bp.Pad < len(b.PinSnap) && b.PinSnap[bp.Pad].Level == sim.LevelHigh {
					p.Stroke(ui.Rect{X: px - 5.5*z, Y: py - 5.5*z, W: 11 * z, H: 11 * z}, Colors.Success, 5.5*z, 1.4)
				}
			}

			// 2c. Animated SVG moving layers + live dynamic simulation overlays
			for _, inst := range d.Parts {
				spec, ok := sim.PartSpecByType(inst.Type)
				if !ok {
					continue
				}
				cr := ui.Rect{X: sx(inst.X), Y: sy(inst.Y), W: spec.Width * z, H: spec.Height * z}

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
						if inst.Speed != 0 {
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

				// Dynamic simulation state overlays on top of static SVG (exact SVG coordinates, scaled by z)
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
					// Exact SVG lamp centers: R=(42,27), Y=(42,75), G=(42,123), r=15.7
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
					// Exact SVG bars: x = 7 + i*10, y = 10, w = 6, h = 20
					for i := 0; i < 10; i++ {
						if (inst.SegMask & (1 << uint(i))) != 0 {
							bx := cr.X + (7+float32(i)*10)*z
							col := ui.RGB(255, 59, 48)
							p.Fill(ui.Rect{X: bx, Y: cr.Y + 10*z, W: 6 * z, H: 20 * z}, col, 1*z)
						}
					}
				case "seven-segment":
					// Exact SVG transform translate(13 14.5) scale(.9 .86)
					segCol := ui.RGB(248, 68, 68)
					sx0, sy0 := cr.X+13*z, cr.Y+14.5*z
					sw, sh, st := 28.8*z, 25.8*z, 3.8*z
					if (inst.SegMask & (1 << 0)) != 0 { // A
						p.Fill(ui.Rect{X: sx0 + 4*z, Y: sy0, W: sw - 8*z, H: st}, segCol, 1.5*z)
					}
					if (inst.SegMask & (1 << 1)) != 0 { // B
						p.Fill(ui.Rect{X: sx0 + sw - st, Y: sy0 + 2*z, W: st, H: sh - 3*z}, segCol, 1.5*z)
					}
					if (inst.SegMask & (1 << 2)) != 0 { // C
						p.Fill(ui.Rect{X: sx0 + sw - st, Y: sy0 + sh + 2*z, W: st, H: sh - 3*z}, segCol, 1.5*z)
					}
					if (inst.SegMask & (1 << 3)) != 0 { // D
						p.Fill(ui.Rect{X: sx0 + 4*z, Y: sy0 + 2*sh - st, W: sw - 8*z, H: st}, segCol, 1.5*z)
					}
					if (inst.SegMask & (1 << 4)) != 0 { // E
						p.Fill(ui.Rect{X: sx0 + 2*z, Y: sy0 + sh + 2*z, W: st, H: sh - 3*z}, segCol, 1.5*z)
					}
					if (inst.SegMask & (1 << 5)) != 0 { // F
						p.Fill(ui.Rect{X: sx0 + 2*z, Y: sy0 + 2*z, W: st, H: sh - 3*z}, segCol, 1.5*z)
					}
					if (inst.SegMask & (1 << 6)) != 0 { // G
						p.Fill(ui.Rect{X: sx0 + 4*z, Y: sy0 + sh - st/2, W: sw - 8*z, H: st}, segCol, 1.5*z)
					}
					if (inst.SegMask & (1 << 7)) != 0 { // DP
						p.Fill(ui.Rect{X: sx0 + 31.5*z, Y: sy0 + 48*z, W: 5 * z, H: 5 * z}, segCol, 2.5*z)
					}
				case "stepper":
					// Glow the 4 exact ULN2003AN coil LEDs A/B/C/D at (119, 34/52/70/88)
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

				// Component pin hover highlights
				for _, pp := range spec.Pins {
					px, py := sx(inst.X+pp.X), sy(inst.Y+pp.Y)
					termID := inst.ID + "." + pp.Name
					if a.Sim.HoverTerminal == termID || a.Sim.WiringFrom == termID {
						p.Fill(ui.Rect{X: px - 6*z, Y: py - 6*z, W: 12 * z, H: 12 * z}, ui.RGBA(97, 175, 239, 0.35), 6*z)
						p.Stroke(ui.Rect{X: px - 5.5*z, Y: py - 5.5*z, W: 11 * z, H: 11 * z}, Colors.Accent, 5.5*z, 1.5)
					}
				}
			}
		})

		// 3. Adaptive 60 FPS GPU Paint-Only Fast Path (MyGo paintPart):
		// Only request continuous 60 FPS frames when a component is actively moving (motor/servo/stepper/pot/switch)!
		// When only LEDs/pins/OLEDs are present, launchSimLoop calls Win.Invalidate() ONLY when VisualHash changes -> ~0% idle GPU!
		if needsAnim {
			p.AnimationFrameRate(60)
		}

		// 4. Subtle live indicator dot (pure GPU fill, zero CoreText glyphs so repaintParts never overflows!)
		if a.Sim.Running && r.W > 60 {
			p.Fill(ui.Rect{X: r.X + r.W - 18, Y: r.Y + 10, W: 8, H: 8}, ui.RGBA(152, 195, 121, 0.25), 4)
			p.Fill(ui.Rect{X: r.X + r.W - 16, Y: r.Y + 12, W: 4, H: 4}, Colors.Success, 2)
		}

		// 5. Live routed rubber-band wire preview & contextual hover status (idle hint is baked into staticCanvas!)
		if a.Sim.WiringFrom != "" {
			if sp, sSide, ok := worldTerm(a.Sim.WiringFrom); ok && a.Sim.MouseInside {
				previewPts := sim.RouteWire(sp, sSide, sim.Pt{X: a.Sim.MouseX, Y: a.Sim.MouseY}, "left", nil, nil)
				pCol := Colors.Accent
				if a.Sim.WireColor != "" {
					pCol = parseHexColor(a.Sim.WireColor, Colors.Accent)
				}
				for i := 0; i < len(previewPts)-1; i++ {
					p.Line(sx(previewPts[i].X), sy(previewPts[i].Y), sx(previewPts[i+1].X), sy(previewPts[i+1].Y), 2.4*z, pCol)
				}
				p.Fill(ui.Rect{X: sx(sp.X) - 5*z, Y: sy(sp.Y) - 5*z, W: 10 * z, H: 10 * z}, pCol, 5*z)
			}
			p.Fill(ui.Rect{X: r.X + 6, Y: r.Y + r.H - 20, W: min(r.W-12, 460), H: 18}, ui.RGBA(28, 31, 38, 0.92), 3)
			p.Text(r.X+10, r.Y+r.H-16, "Wiring from "+a.Sim.WiringFrom+" — click destination pin (Esc to cancel)", 10, Colors.Accent)
		} else if a.Sim.HoverTerminal != "" {
			p.Fill(ui.Rect{X: r.X + 6, Y: r.Y + r.H - 20, W: min(r.W-12, 340), H: 18}, ui.RGBA(28, 31, 38, 0.92), 3)
			p.Text(r.X+10, r.Y+r.H-16, "Pin: "+a.Sim.HoverTerminal+" — click to route wire", 10, Colors.Warning)
		} else if a.Sim.HoverWire >= 0 && a.Sim.HoverWire < len(d.Wires) {
			hw := d.Wires[a.Sim.HoverWire]
			p.Fill(ui.Rect{X: r.X + 6, Y: r.Y + r.H - 20, W: min(r.W-12, 420), H: 18}, ui.RGBA(28, 31, 38, 0.92), 3)
			p.Text(r.X+10, r.Y+r.H-16, "Wire: "+hw.From+" ↔ "+hw.To+" — click to recolor or delete", 10, Colors.Accent)
		}
	})

	// Selected Wire quick bar (recolor with Lioslab 8-color palette or Delete wire)
	if a.Sim.SelectedWire >= 0 && a.Sim.SelectedWire < len(d.Wires) {
		w := &d.Wires[a.Sim.SelectedWire]
		ui.Row(c).
			FillWidth().Height(26).Padding(0, 10).Gap(6).AlignItems(ui.Center).
			Background(Colors.TabBar).BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).Shrink(0).
			Children(func() {
				ui.Text(c, fmt.Sprintf("Wire: %s ↔ %s", w.From, w.To)).Font("monospace").FontSize(10.5).TextColor(Colors.Text).NoWrap()
				ui.Box(c).Grow(1)
				for _, sw := range sim.WirePalette {
					swatch := sw
					col := parseHexColor(swatch.Hex, Colors.Success)
					btn := ui.ButtonBase(c).Width(15).Height(15).Radius(8).Background(col).Cursor(ui.CursorPointer).Tooltip("Wire Color: " + swatch.Name)
					if strings.EqualFold(w.Color, swatch.Hex) {
						btn.Border(2, Colors.Text)
					}
					if btn.Clicked() {
						w.Color = swatch.Hex
						a.Sim.WireColor = swatch.Hex
						_ = sim.SaveDiagram(a.ProjectDir, d)
					}
				}
				if zedGhostBtn(c, icTrash, "Delete Wire", false).Tooltip("Remove wire (Backspace/Delete)").Clicked() {
					d.Wires = append(d.Wires[:a.Sim.SelectedWire], d.Wires[a.Sim.SelectedWire+1:]...)
					a.Sim.SelectedWire = -1
					_ = sim.SaveDiagram(a.ProjectDir, d)
				}
			})
	}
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

func (a *App) renderSimInspector(c *ui.Context, b *sim.Bench, d *sim.Diagram, stacked bool) {
	col := ui.Column(c).
		Shrink(0).
		Background(Colors.PanelBgCompat())
	if stacked {
		col.FillWidth().Height(205).BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border)
	} else {
		col.Width(268).FillHeight().BorderWidth(0, 0, 0, 1).BorderColor(Colors.Border)
	}
	col.Children(func() {
		// Inspector Tabs: Components & Wiring | CPU Registers & DWARF Breakpoints
		ui.Row(c).FillWidth().Height(26).Padding(0, 6).Gap(4).AlignItems(ui.Center).
			Background(Colors.TabBar).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
			Children(func() {
				if zedGhostBtn(c, nil, fmt.Sprintf("Parts (%d)", len(d.Parts)), a.Sim.InspectorTab == 0).Clicked() {
					a.Sim.InspectorTab = 0
				}
				bpLbl := "CPU"
				if a.Sim.SyncedBPs > 0 {
					bpLbl = fmt.Sprintf("CPU (%d BP)", a.Sim.SyncedBPs)
				}
				if zedGhostBtn(c, nil, bpLbl, a.Sim.InspectorTab == 1).Tooltip("Live CPU Registers & DWARF Source Breakpoints").Clicked() {
					a.Sim.InspectorTab = 1
					a.ensureSimDWARFLoaded()
					a.SyncSimBreakpoints()
					if b.Engine != nil {
						a.Sim.Registers = sim.ReadRegisters(context.Background(), b.Engine, b.Board)
					}
				}
				ui.Box(c).Grow(1)
				if zedIconBtn(c, icPlus, "Add Component to 2D Bench", false).Clicked() {
					a.Sim.AddModalOpen = true
				}
			})

		if a.Sim.InspectorTab == 1 {
			ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Padding(8).Children(func() {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, "CPU REGISTERS").FontSize(10).FontWeight(600).TextColor(Colors.TextDim).Grow(1)
						if zedGhostBtn(c, icRefresh, "Sync BPs", false).Tooltip("Sync editor gutter breakpoints via DWARF").Clicked() {
							a.SyncSimBreakpoints()
							if b.Engine != nil {
								a.Sim.Registers = sim.ReadRegisters(context.Background(), b.Engine, b.Board)
							}
						}
					})
					if len(a.Sim.Registers) == 0 {
						ui.Text(c, "Run or Step the simulator to inspect live CPU registers.").FontSize(11).TextColor(Colors.TextDim)
					} else {
						for _, rv := range a.Sim.Registers {
							ui.Row(c).FillWidth().Padding(3, 6).Radius(4).Background(Colors.Surface).AlignItems(ui.Center).Children(func() {
								ui.Text(c, rv.Name).Font("monospace").FontSize(11).FontWeight(600).TextColor(Colors.Accent).Width(56)
								ui.Text(c, fmt.Sprintf("0x%08X", rv.Value)).Font("monospace").FontSize(11).TextColor(Colors.Text)
							})
						}
					}
					ui.Text(c, "DWARF BREAKPOINTS").FontSize(10).FontWeight(600).TextColor(Colors.TextDim).PaddingTop(6)
					if a.Sim.LineMap == nil {
						ui.Text(c, "Click any editor line gutter to set breakpoints. Build firmware.elf with debug info to auto-sync.").FontSize(10.5).TextColor(Colors.TextDim)
					} else {
						ui.Text(c, fmt.Sprintf("Loaded %d DWARF line entries · %d active BP(s).", len(a.Sim.LineMap.Entries), a.Sim.SyncedBPs)).FontSize(10.5).TextColor(Colors.Success)
					}
				})
			})
			return
		}

		ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Padding(8).Children(func() {
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				// Component pills
				ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
					for _, p := range d.Parts {
						part := p
						active := part.ID == a.Sim.SelectedPart
						if zedGhostBtn(c, nil, part.ID, active).Tooltip(part.Label).Clicked() {
							a.Sim.SelectedPart = part.ID
						}
					}
				})

				// Selected component details & Pin Wiring Assignment
				var sel *sim.PartInstance
				for _, p := range d.Parts {
					if p.ID == a.Sim.SelectedPart {
						sel = p
						break
					}
				}
				if sel == nil {
					ui.Text(c, "Click + Component to add LEDs, buttons, potentiometers, OLED/TFT displays, or sensors.").FontSize(11).TextColor(Colors.TextDim)
					return
				}
				spec, ok := sim.PartSpecByType(sel.Type)
				if !ok {
					return
				}

				// Header & Remove
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, spec.Name).FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if zedIconBtn(c, icTrash, "Remove Component & Wires", false).Clicked() {
						a.RemoveSimComponent(sel.ID)
						return
					}
				})

				// Position nudge controls on 2D bench
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Position").FontSize(10.5).TextColor(Colors.TextMuted).Grow(1)
					if zedGhostBtn(c, nil, "←", false).Clicked() {
						sel.X = max(0, sel.X-20)
					}
					if zedGhostBtn(c, nil, "→", false).Clicked() {
						sel.X += 20
					}
					if zedGhostBtn(c, nil, "↑", false).Clicked() {
						sel.Y = max(0, sel.Y-20)
					}
					if zedGhostBtn(c, nil, "↓", false).Clicked() {
						sel.Y += 20
					}
				})

				// Interactive controls by part type
				switch sel.Type {
				case "button", "slide-switch", "switch", "pir", "touch", "obstacle", "tilt", "dip-switch":
					lbl := "Trigger / Latch ON"
					if sel.Pressed {
						lbl = "Release (Active ON)"
					}
					if zedGhostBtn(c, nil, lbl, sel.Pressed).Clicked() {
						sel.Pressed = !sel.Pressed
					}
				case "potentiometer", "photoresistor", "thermistor", "tmp36", "soil", "mq2", "flame", "sound", "microphone", "rain", "hall", "joystick":
					val := float64(sel.Value)
					ui.Text(c, fmt.Sprintf("Level: %.0f%% (%.2fV)", sel.Value, float64(b.Board.VCCmV)/1000.0*val/100.0)).FontSize(11).TextColor(Colors.TextMuted)
					if ui.Slider(c, &val, 0, 100).FillWidth().Changed() {
						sel.Value = float32(val)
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
					}
				case "dht22", "dht11", "bme280", "bmp280":
					val := float64(sel.Value)
					ui.Text(c, fmt.Sprintf("Temperature: %.1f °C", sel.Value)).FontSize(11).TextColor(Colors.TextMuted)
					if ui.Slider(c, &val, 0, 50).FillWidth().Changed() {
						sel.Value = float32(val)
					}
				case "led":
					if sel.Props == nil {
						sel.Props = map[string]string{}
					}
					ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
						for _, col := range []string{"green", "red", "blue", "yellow", "white"} {
							if zedGhostBtn(c, nil, col, sel.Props["color"] == col).Clicked() {
								sel.Props["color"] = col
							}
						}
					})
				}

				// Pin Wiring Assignment dropdowns (supports board pins AND any other component's pins!)
				ui.Text(c, "PIN WIRING").FontSize(10).FontWeight(600).TextColor(Colors.TextDim).PaddingTop(4)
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
						ui.Text(c, pp.Name).Font("monospace").FontSize(11).TextColor(Colors.Text).Width(42)
						if zedSelect(c, &cur, targetPinOpts, nil, "Assign wire for "+partTerm+" (board or component pin)").Changed() {
							if cur == "Unwired" {
								d.SetWire(partTerm, "", "")
							} else {
								d.SetWire(partTerm, cur, "")
							}
							_ = sim.SaveDiagram(a.ProjectDir, d)
						}
					})
				}
			})
		})
	})
}

// renderAddSimComponentDialog lets the user add any 2D component to the simulator workbench.
func (a *App) renderAddSimComponentDialog(c *ui.Context) {
	if a.Sim == nil || !a.Sim.AddModalOpen {
		return
	}
	ui.DialogBase(c, &a.Sim.AddModalOpen, func(backdrop ui.Element, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.55)).AlignItems(ui.Center).Justify(ui.Center)
		panel.
			Width(480).
			MaxHeight(520).
			Background(Colors.Dock).
			Border(1, Colors.Border).
			Radius(8).
			Padding(14).
			Gap(10).
			Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf("Add Lioslab Component (%d parts)", len(sim.PartCatalog()))).FontSize(14).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.AddModalOpen = false
					}
				})
				ui.TextInput(c, &a.Sim.PartSearch).Placeholder("Search LED, button, OLED, TFT, breadboard, servo, sensor…").FillWidth()
				q := strings.ToLower(strings.TrimSpace(a.Sim.PartSearch))
				ui.Scroll(c).FillWidth().MaxHeight(390).Children(func() {
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						shown := 0
						for _, spec := range sim.PartCatalog() {
							sp := spec
							if q != "" && !strings.Contains(strings.ToLower(sp.Name+" "+sp.Type+" "+sp.Category), q) {
								continue
							}
							shown++
							if shown > 50 {
								break
							}
							row := ui.ButtonBase(c).
								FillWidth().Padding(7, 10).Gap(8).Radius(5).
								Background(Colors.Surface).Border(1, Colors.BorderSub).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if row.Hovered() {
								row.Background(Colors.SurfaceHov).Border(1, Colors.Border)
							}
							row.Children(func() {
								ui.Column(c).Grow(1).MinWidth(0).Children(func() {
									ui.Text(c, sp.Name).FontSize(12).FontWeight(500).TextColor(Colors.Text)
									var pinNames []string
									for _, pp := range sp.Pins {
										pinNames = append(pinNames, pp.Name)
									}
									pinSummary := strings.Join(pinNames, ", ")
									if len(pinSummary) > 48 {
										pinSummary = pinSummary[:48] + "…"
									}
									ui.Text(c, fmt.Sprintf("%s · %s · %s", sp.Category, sp.Type, pinSummary)).
										Font("monospace").FontSize(10).TextColor(Colors.TextDim)
								})
								ui.Text(c, "+ Add").FontSize(11).FontWeight(500).TextColor(Colors.Accent)
							})
							if row.Clicked() {
								a.AddSimComponent(sp.Type)
							}
						}
					})
				})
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

package ide

import (
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/liostech/lioside/internal/serial"
	"github.com/liostech/lioside/internal/sim"
)

// SimState manages the Lioslab Rust->WASM 2D Workbench Simulator inside lioside.
type SimState struct {
	mu            sync.Mutex
	Cache         *sim.AssetCache
	Bench         *sim.Bench
	Running       bool
	Loading       bool
	Status        string
	FirmwarePath  string
	SpeedLabel    string // "0.5x", "1x", "2x", "Max"
	VirtualTimeUs float64
	SelectedPart  string
	AddModalOpen  bool
	InspectorTab  int // 0 = Components & Wiring, 1 = CPU Registers & Breakpoints

	// Direct 2D canvas interaction state (drag-and-drop & click pin-to-pin wiring)
	HoverTerminal string
	WiringFrom    string
	DraggingPart  string
	DragMoved     bool
	WasPressed    bool
	MouseX        float32
	MouseY        float32
	MouseInside   bool

	// DWARF source-line breakpoints & live CPU registers
	LineMap   *sim.LineMap
	Registers []sim.RegValue
	SyncedBPs int

	// Live GPU display bitmaps (updated lazily when peripheral Dirty == true)
	oledRGBA *image.RGBA
	oledBmp  *ui.Bitmap
	tftBmp   *ui.Bitmap

	// Virtual UART line assembler -> pipes into Serial Monitor
	uartBuf strings.Builder

	cancelLoop context.CancelFunc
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
	}
}

// SyncSimDiagramForWorkspace loads <project>/lioslab.json or auto-selects the matching Lioslab board from platformio.ini.
func (a *App) SyncSimDiagramForWorkspace() {
	if a.Sim == nil {
		return
	}
	a.StopSimulation()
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
	a.Sim.VirtualTimeUs = 0
	a.Sim.Status = "Ready · " + a.Sim.Bench.Board.SummaryLabel()
}

// OpenSimulator opens the bottom dock on the 2D Simulator Workbench tab (expanding height for comfort).
func (a *App) OpenSimulator() {
	a.ShowBottom = true
	a.BottomTab = BottomSimulator
	if a.BottomHeight < 340 {
		a.BottomHeight = 380
	}
	if a.Sim.Bench == nil {
		a.SyncSimDiagramForWorkspace()
	}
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
	b := sim.BoardByID(boardID)
	d := a.Sim.Bench.Diagram
	if d == nil {
		d = sim.DefaultDiagram(b.ID)
	} else {
		d.Board = b.ID
	}
	a.Sim.Bench = sim.NewBench(d)
	a.Sim.Bench.OnUARTByte = a.handleSimUARTByte
	a.Sim.VirtualTimeUs = 0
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

// StartSimulation downloads/caches the target Lioslab WASM engine on demand, loads built firmware, and runs at 60Hz.
func (a *App) StartSimulation() {
	if a.Sim.Loading {
		return
	}
	// If already loaded and merely paused, resume loop immediately
	if a.Sim.Bench != nil && a.Sim.Bench.Engine != nil && !a.Sim.Running {
		a.launchSimLoop()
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

		wasmBytes, romBytes, bootBytes, err := a.Sim.Cache.EnsureBoardAssets(ctx, board, func(rel string, done, total int64) {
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
		eng, err := sim.NewEngine(ctx, wasmBytes, board.Variant, a.Sim.Bench.EngineHooks())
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

		a.updateUI(func() {
			a.Sim.Bench.AttachEngine(eng)
			a.Sim.Bench.CaptureSnapshot()
			a.Sim.FirmwarePath = fwPath
			a.Sim.Loading = false

			// Load DWARF debug info from sibling firmware.elf if present for source-line breakpoints
			a.Sim.LineMap = nil
			if fwPath != "" {
				elfPath := filepath.Join(filepath.Dir(fwPath), "firmware.elf")
				if lm, derr := sim.LoadDWARFLineMap(elfPath); derr == nil && len(lm.Entries) > 0 {
					a.Sim.LineMap = lm
				}
			}
			a.SyncSimBreakpoints()
			a.Sim.Registers = sim.ReadRegisters(context.Background(), eng, board)

			if fwPath != "" {
				a.Sim.Status = "Running · " + filepath.Base(fwPath)
			} else {
				a.Sim.Status = "Running (no firmware built yet — click Build first)"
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
		ticker := time.NewTicker(16 * time.Millisecond) // ~60 FPS
		defer ticker.Stop()
		snapCounter := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				eng := a.Sim.Bench.Engine
				if eng == nil {
					return
				}
				hz := float64(eng.ClockHz())
				if hz <= 0 {
					hz = 16_000_000
				}
				// Scale slice cycles conservatively for responsive 60Hz pure-Go wazero execution
				mult := 1.0
				switch a.Sim.SpeedLabel {
				case "0.5x":
					mult = 0.5
				case "2x":
					mult = 2.0
				case "Max":
					mult = 4.0
				}
				slice := (hz / 60.0) * mult
				if slice > 1_200_000 {
					slice = 1_200_000 * mult
				}
				stopCode, err := a.Sim.Bench.SyncStep(ctx, slice)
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
					a.updateUI(func() {
						a.Sim.Running = false
						a.Sim.VirtualTimeUs = tUs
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
				if snapCounter%30 == 0 {
					a.Sim.Bench.CaptureSnapshot()
				}
				tUs := eng.TimeUs(ctx)
				var regs []sim.RegValue
				if snapCounter%10 == 0 && a.Sim.InspectorTab == 1 {
					regs = sim.ReadRegisters(ctx, eng, a.Sim.Bench.Board)
				}
				a.updateUI(func() {
					a.Sim.VirtualTimeUs = tUs
					if len(regs) > 0 {
						a.Sim.Registers = regs
					}
				})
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

// StopSimulation halts the loop and releases the active WASM runtime.
func (a *App) StopSimulation() {
	if a.Sim == nil {
		return
	}
	a.PauseSimulation()
	if a.Sim.Bench != nil && a.Sim.Bench.Engine != nil {
		_ = a.Sim.Bench.Engine.Close(context.Background())
		a.Sim.Bench.AttachEngine(nil)
	}
}

// SyncSimBreakpoints maps open editor gutter breakpoints via DWARF to Lioslab WASM PCs.
func (a *App) SyncSimBreakpoints() {
	if a.Sim == nil || a.Sim.Bench == nil || a.Sim.Bench.Engine == nil {
		return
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
	a.Sim.VirtualTimeUs = a.Sim.Bench.Engine.TimeUs(ctx)
	a.Sim.Registers = sim.ReadRegisters(ctx, a.Sim.Bench.Engine, a.Sim.Bench.Board)
	a.Sim.Status = fmt.Sprintf("Stepped · %.2f ms", a.Sim.VirtualTimeUs/1000.0)
}

// RewindSimulation restores the previous linear-memory time-travel snapshot.
func (a *App) RewindSimulation() {
	a.PauseSimulation()
	if a.Sim.Bench != nil && a.Sim.Bench.Rewind() {
		if a.Sim.Bench.Engine != nil {
			a.Sim.VirtualTimeUs = a.Sim.Bench.Engine.TimeUs(context.Background())
		}
		a.Sim.Status = fmt.Sprintf("Rewound · %.2f ms", a.Sim.VirtualTimeUs/1000.0)
	} else {
		a.queueToast("No Earlier Snapshot", "Run the simulator briefly to record checkpoints.", false)
	}
}

// ResetSimulation resets the simulated MCU back to power-on.
func (a *App) ResetSimulation() {
	if a.Sim.Bench != nil && a.Sim.Bench.Engine != nil {
		_ = a.Sim.Bench.Engine.Reset(context.Background())
		a.Sim.VirtualTimeUs = 0
		a.Sim.Bench.Samples = nil
		a.Sim.Status = "Reset"
	}
}

func (a *App) handleSimUARTByte(_ uint32, b byte) {
	a.Sim.mu.Lock()
	if b == '\n' {
		line := strings.TrimRight(a.Sim.uartBuf.String(), "\r")
		a.Sim.uartBuf.Reset()
		a.Sim.mu.Unlock()
		a.updateUI(func() {
			a.SerialLines = append(a.SerialLines, serial.Line{
				Timestamp: time.Now(),
				Text:      "[sim] " + line,
				Direction: "rx",
			})
			if len(a.SerialLines) > 1500 {
				a.SerialLines = a.SerialLines[len(a.SerialLines)-1200:]
			}
		})
		return
	}
	a.Sim.uartBuf.WriteByte(b)
	a.Sim.mu.Unlock()
}

// --- 2D Interactive Simulator Panel UI ---

func (a *App) renderSimulatorTab(c *ui.Context) {
	if a.Sim == nil || a.Sim.Bench == nil {
		return
	}
	b := a.Sim.Bench
	d := b.Diagram

	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Background(Colors.Dock).Children(func() {
		// 1. Compact Workbench Transport & Board Controls
		ui.Row(c).
			FillWidth().Height(32).Padding(0, 10).Gap(6).
			AlignItems(ui.Center).
			Background(Colors.Chrome).
			BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
			Shrink(0).
			Children(func() {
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
				zedSelect(c, &a.Sim.SpeedLabel, speedOpts, nil, "Simulation Speed")

				// Board selector (all Lioslab boards)
				boards := sim.BoardCatalog()
				boardNames := make([]string, 0, len(boards))
				nameToID := make(map[string]string, len(boards))
				curBoardName := b.Board.Name
				for _, bd := range boards {
					boardNames = append(boardNames, bd.Name)
					nameToID[bd.Name] = bd.ID
				}
				if zedSelect(c, &curBoardName, boardNames, icCpu, "Change Simulated Board").Changed() {
					if id, ok := nameToID[curBoardName]; ok {
						a.SwitchSimBoard(id)
					}
				}

				// + Add Component button
				if zedGhostBtn(c, icPlus, "Component", a.Sim.AddModalOpen).Tooltip("Add 2D Component (LED, Button, Pot, OLED, TFT, Sensor…)").Clicked() {
					a.Sim.AddModalOpen = true
				}

				ui.Box(c).Grow(1)

				// Status & virtual time telemetry
				ui.Text(c, fmt.Sprintf("%.1f ms", a.Sim.VirtualTimeUs/1000.0)).
					Font("monospace").FontSize(11).TextColor(Colors.Accent).NoWrap()
				ui.Text(c, a.Sim.Status).FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()

				if zedGhostBtn(c, nil, "Save", false).Tooltip("Save board, parts & wires to lioslab.json").Clicked() {
					a.SaveSimDiagram()
				}
				if zedGhostBtn(c, nil, "VCD", false).Tooltip("Export Logic Analyzer waveform as sim_trace.vcd").Clicked() {
					a.ExportSimVCD()
				}
			})

		// 2. Main Split: 2D Visual Bench + Logic Analyzer (left) | Component & Pin Wiring Inspector (right)
		ui.Row(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			// Left: 2D Interactive Bench + Logic Analyzer strip
			ui.Column(c).Grow(1).FillHeight().MinWidth(0).Children(func() {
				a.renderSimBenchCanvas(c, b, d)
				a.renderSimLogicStrip(c, b)
			})

			// Right: Component & Pin Assignment Inspector
			a.renderSimInspector(c, b, d)
		})
	})
}

func (a *App) renderSimBenchCanvas(c *ui.Context, b *sim.Bench, d *sim.Diagram) {
	// Update GPU bitmaps for SSD1306 OLED / ST7789 TFT if dirty
	if b.OLED != nil && (b.OLED.Dirty || a.Sim.oledBmp == nil) {
		a.Sim.oledRGBA = b.OLED.RenderRGBA(a.Sim.oledRGBA)
		if a.Sim.oledBmp == nil {
			a.Sim.oledBmp = ui.NewBitmap(a.Sim.oledRGBA).Pixelated()
		} else {
			a.Sim.oledBmp.Update(a.Sim.oledRGBA)
		}
	}
	if b.TFT != nil && (b.TFT.Dirty || a.Sim.tftBmp == nil) {
		if a.Sim.tftBmp == nil {
			a.Sim.tftBmp = ui.NewBitmap(b.TFT.Pixels).Pixelated()
		} else {
			a.Sim.tftBmp.Update(b.TFT.Pixels)
		}
		b.TFT.Dirty = false
	}

	const padX float32 = 22
	const padY float32 = 20

	// Escape cancels active pin-to-pin wiring
	if a.Sim.WiringFrom != "" && c.KeyDown(ui.KeyEscape) {
		a.Sim.WiringFrom = ""
	}

	canvas := ui.Box(c).
		Grow(1).FillWidth().MinHeight(180).
		Background(ui.RGB(28, 31, 38)).
		Cursor(ui.CursorPointer)

	// Direct interactive hit-testing, drag-and-drop components, click pin-to-pin wiring, and button toggle
	mx, my, over := canvas.PointerPosition()
	a.Sim.MouseX, a.Sim.MouseY, a.Sim.MouseInside = mx, my, over
	hitTerminal := func(x, y float32) string {
		const hitR float32 = 10
		for _, bp := range b.Board.Pins {
			dx, dy := x-(padX+bp.X), y-(padY+bp.Y)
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
				dx, dy := x-(padX+inst.X+pp.X), y-(padY+inst.Y+pp.Y)
				if dx*dx+dy*dy <= hitR*hitR {
					return inst.ID + "." + pp.Name
				}
			}
		}
		return ""
	}
	hitPart := func(x, y float32) *sim.PartInstance {
		for i := len(d.Parts) - 1; i >= 0; i-- {
			inst := d.Parts[i]
			spec, ok := sim.PartSpecByType(inst.Type)
			if !ok {
				continue
			}
			px, py := padX+inst.X, padY+inst.Y
			if x >= px && x <= px+spec.Width && y >= py && y <= py+spec.Height {
				return inst
			}
		}
		return nil
	}

	if over {
		a.Sim.HoverTerminal = hitTerminal(mx, my)
	} else {
		a.Sim.HoverTerminal = ""
	}

	// Start press: check pin first (for click-to-wire), else part body (for select/drag)
	pressed := canvas.Pressed()
	if pressed && !a.Sim.WasPressed && over {
		if term := hitTerminal(mx, my); term != "" {
			if a.Sim.WiringFrom == "" {
				a.Sim.WiringFrom = term
			} else if a.Sim.WiringFrom == term {
				a.Sim.WiringFrom = ""
			} else {
				// Connect board <-> component pin
				src, dst := a.Sim.WiringFrom, term
				if strings.HasPrefix(src, "board.") && !strings.HasPrefix(dst, "board.") {
					d.SetWire(dst, src, "")
					_ = sim.SaveDiagram(a.ProjectDir, d)
					a.queueToast("Wire Connected", src+" ↔ "+dst, false)
				} else if !strings.HasPrefix(src, "board.") && strings.HasPrefix(dst, "board.") {
					d.SetWire(src, dst, "")
					_ = sim.SaveDiagram(a.ProjectDir, d)
					a.queueToast("Wire Connected", dst+" ↔ "+src, false)
				} else {
					a.queueToast("Wire Hint", "Connect a board pin to a component pin.", false)
				}
				a.Sim.WiringFrom = ""
			}
		} else if inst := hitPart(mx, my); inst != nil {
			a.Sim.WiringFrom = ""
			a.Sim.SelectedPart = inst.ID
			a.Sim.DraggingPart = inst.ID
			a.Sim.DragMoved = false
		} else {
			a.Sim.WiringFrom = ""
		}
	}

	if dx, dy, dragging := canvas.Dragged(); dragging && a.Sim.DraggingPart != "" {
		if math.Abs(float64(dx)) > 0.2 || math.Abs(float64(dy)) > 0.2 {
			a.Sim.DragMoved = true
		}
		for _, inst := range d.Parts {
			if inst.ID == a.Sim.DraggingPart {
				inst.X = max(0, inst.X+dx)
				inst.Y = max(0, inst.Y+dy)
				break
			}
		}
	}

	if !pressed && a.Sim.WasPressed && a.Sim.DraggingPart != "" {
		for _, inst := range d.Parts {
			if inst.ID == a.Sim.DraggingPart {
				if a.Sim.DragMoved {
					// Snap to 10px engineering grid on drop
					inst.X = float32(math.Round(float64(inst.X)/10.0) * 10.0)
					inst.Y = float32(math.Round(float64(inst.Y)/10.0) * 10.0)
					_ = sim.SaveDiagram(a.ProjectDir, d)
				} else if inst.Type == "button" || inst.Type == "switch" {
					// Quick click without dragging toggles push-button / slide-switch directly on canvas!
					inst.Pressed = !inst.Pressed
				}
				break
			}
		}
		a.Sim.DraggingPart = ""
		a.Sim.DragMoved = false
	}
	a.Sim.WasPressed = pressed

	canvas.Draw(func(p *ui.Painter, r ui.Rect) {
		// 1. Subtle 20px engineering dot grid
		dotCol := ui.RGBA(255, 255, 255, 0.08)
		for gx := r.X + 16; gx < r.X+r.W; gx += 20 {
			for gy := r.Y + 16; gy < r.Y+r.H; gy += 20 {
				p.Fill(ui.Rect{X: gx, Y: gy, W: 1.5, H: 1.5}, dotCol, 1)
			}
		}

		bx := r.X + padX
		by := r.Y + padY
		bd := b.Board

		// 2. Draw 2D PCB Board
		pcbCol := ui.RGB(bd.PCBColor[0], bd.PCBColor[1], bd.PCBColor[2])
		pcbRect := ui.Rect{X: bx, Y: by, W: bd.Width, H: bd.Height}
		p.Fill(pcbRect, pcbCol, 8)
		p.Stroke(pcbRect, ui.RGBA(255, 255, 255, 0.22), 8, 1.5)

		// USB connector tab
		usbRect := ui.Rect{X: bx - 6, Y: by + bd.Height/2 - 18, W: 16, H: 36}
		p.Fill(usbRect, ui.RGB(170, 178, 190), 3)
		p.Stroke(usbRect, ui.RGB(90, 96, 108), 3, 1)

		// Central MCU silicon package
		mcuW := bd.Width * 0.34
		mcuH := bd.Height * 0.28
		mcuRect := ui.Rect{X: bx + (bd.Width-mcuW)/2, Y: by + (bd.Height-mcuH)/2, W: mcuW, H: mcuH}
		p.Fill(mcuRect, ui.RGB(26, 29, 35), 4)
		p.Stroke(mcuRect, ui.RGB(95, 102, 116), 4, 1)
		p.Text(mcuRect.X+6, mcuRect.Y+6, bd.Name, 10, ui.RGB(235, 240, 248))
		p.Text(mcuRect.X+6, mcuRect.Y+20, strings.ToUpper(bd.Family), 9, ui.RGB(145, 153, 168))

		// Onboard LED_BUILTIN glow indicator
		ledLit := b.BuiltInLEDBrightness()
		ledX := bx + bd.Width - 36
		ledY := by + 28
		if ledLit > 0.05 {
			p.Fill(ui.Rect{X: ledX - 5, Y: ledY - 5, W: 18, H: 18}, ui.RGBA(246, 229, 155, 0.35*ledLit), 9)
			p.Fill(ui.Rect{X: ledX, Y: ledY, W: 8, H: 8}, ui.RGB(246, 229, 155), 4)
		} else {
			p.Fill(ui.Rect{X: ledX, Y: ledY, W: 8, H: 8}, ui.RGB(62, 68, 80), 4)
		}
		p.Text(ledX-4, ledY+10, "LED", 8, ui.RGB(210, 218, 230))

		// Helper: lookup absolute canvas coordinate of any terminal "board.<pin>" or "<partID>.<pin>"
		termPos := func(term string) (float32, float32, bool) {
			if strings.HasPrefix(term, "board.") {
				pinName := strings.TrimPrefix(term, "board.")
				if bp, ok := bd.FindPin(pinName); ok {
					return bx + bp.X, by + bp.Y, true
				}
				return 0, 0, false
			}
			parts := strings.SplitN(term, ".", 2)
			if len(parts) != 2 {
				return 0, 0, false
			}
			for _, inst := range d.Parts {
				if inst.ID == parts[0] {
					if spec, ok := sim.PartSpecByType(inst.Type); ok {
						for _, pp := range spec.Pins {
							if pp.Name == parts[1] {
								return bx + inst.X + pp.X, by + inst.Y + pp.Y, true
							}
						}
					}
				}
			}
			return 0, 0, false
		}

		// 3. Draw Board Header Pins with live logic state ring
		for _, bp := range bd.Pins {
			px, py := bx+bp.X, by+bp.Y
			pinCol := ui.RGB(216, 194, 122) // gold pad
			if bp.Kind == sim.PinVCC {
				pinCol = ui.RGB(224, 108, 117)
			} else if bp.Kind == sim.PinGND {
				pinCol = ui.RGB(92, 99, 112)
			} else if bp.Pad >= 0 && bp.Pad < len(b.PinSnap) && b.PinSnap[bp.Pad].Level == sim.LevelHigh {
				pinCol = ui.RGB(152, 195, 121) // live HIGH
			}
			p.Fill(ui.Rect{X: px - 4, Y: py - 4, W: 8, H: 8}, pinCol, 4)
			p.Fill(ui.Rect{X: px - 1.5, Y: py - 1.5, W: 3, H: 3}, ui.RGB(24, 28, 34), 1.5)
			// Tiny silkscreen label
			lblX, lblY := px-6, py+6
			if bp.Side == "bottom" {
				lblY = py - 14
			} else if bp.Side == "left" {
				lblX, lblY = px+7, py-5
			} else if bp.Side == "right" {
				lblX, lblY = px-34, py-5
			}
			p.Text(lblX, lblY, bp.Name, 8, ui.RGBA(230, 236, 244, 0.85))
		}

		// 4. Draw Colored Orthogonal Routed Wires
		for idx, w := range d.Wires {
			x0, y0, ok0 := termPos(w.From)
			x1, y1, ok1 := termPos(w.To)
			if !ok0 || !ok1 {
				continue
			}
			wc := parseHexColor(w.Color, Colors.Success)
			midX := x0 + (x1-x0)*0.5 + float32((idx%5)-2)*6
			p.Line(x0, y0, midX, y0, 2.0, wc)
			p.Line(midX, y0, midX, y1, 2.0, wc)
			p.Line(midX, y1, x1, y1, 2.0, wc)
			p.Fill(ui.Rect{X: x0 - 2.5, Y: y0 - 2.5, W: 5, H: 5}, wc, 2.5)
			p.Fill(ui.Rect{X: x1 - 2.5, Y: y1 - 2.5, W: 5, H: 5}, wc, 2.5)
		}

		// 5. Draw Placed 2D Components
		for _, inst := range d.Parts {
			spec, ok := sim.PartSpecByType(inst.Type)
			if !ok {
				continue
			}
			cr := ui.Rect{X: bx + inst.X, Y: by + inst.Y, W: spec.Width, H: spec.Height}
			selected := inst.ID == a.Sim.SelectedPart
			p.Fill(cr, Colors.Surface, 6)
			borderCol := Colors.Border
			borderW := float32(1)
			if selected {
				borderCol = Colors.Accent
				borderW = 1.6
			}
			if inst.Warning != "" {
				borderCol = Colors.Danger
				borderW = 1.6
			}
			p.Stroke(cr, borderCol, 6, borderW)
			p.Text(cr.X+6, cr.Y+4, inst.ID, 9.5, Colors.Text)

			// Component-specific visual body
			switch inst.Type {
			case "led", "rgb-led":
				ledCol := ledColorForProp(inst.Props["color"])
				cx, cy := cr.X+cr.W/2, cr.Y+30
				if inst.Brightness > 0.04 {
					p.Fill(ui.Rect{X: cx - 15, Y: cy - 15, W: 30, H: 30}, ui.RGBA(ledCol.R, ledCol.G, ledCol.B, 0.35*inst.Brightness), 15)
					p.Fill(ui.Rect{X: cx - 9, Y: cy - 9, W: 18, H: 18}, ledCol, 9)
				} else {
					p.Fill(ui.Rect{X: cx - 9, Y: cy - 9, W: 18, H: 18}, ui.RGBA(ledCol.R, ledCol.G, ledCol.B, 0.22), 9)
					p.Stroke(ui.Rect{X: cx - 9, Y: cy - 9, W: 18, H: 18}, ledCol, 9, 1)
				}
			case "button", "switch":
				capCol := ui.RGB(72, 80, 96)
				if inst.Pressed {
					capCol = Colors.Accent
				}
				p.Fill(ui.Rect{X: cr.X + 16, Y: cr.Y + 20, W: cr.W - 32, H: 22}, capCol, 5)
				lbl := "OFF"
				if inst.Pressed {
					lbl = "ON"
				}
				p.Text(cr.X+cr.W/2-8, cr.Y+26, lbl, 9.5, Colors.Text)
			case "potentiometer":
				cx, cy := cr.X+cr.W/2, cr.Y+34
				p.Fill(ui.Rect{X: cx - 14, Y: cy - 14, W: 28, H: 28}, ui.RGB(42, 47, 58), 14)
				p.Stroke(ui.Rect{X: cx - 14, Y: cy - 14, W: 28, H: 28}, Colors.Accent, 14, 1.4)
				ang := (-2.3 + float64(inst.Value)/100.0*4.6)
				p.Line(cx, cy, cx+float32(math.Sin(ang)*11), cy-float32(math.Cos(ang)*11), 2, Colors.Warning)
				p.Text(cr.X+10, cr.Y+48, fmt.Sprintf("%.0f%%", inst.Value), 8.5, Colors.TextMuted)
			case "ssd1306":
				scr := ui.Rect{X: cr.X + 12, Y: cr.Y + 18, W: 128, H: 64}
				p.Stroke(scr, Colors.Border, 2, 1)
				if a.Sim.oledBmp != nil {
					p.Image(a.Sim.oledBmp, scr, ui.Contain)
				}
			case "st7789":
				scr := ui.Rect{X: cr.X + 10, Y: cr.Y + 18, W: 140, H: 140}
				p.Stroke(scr, Colors.Border, 2, 1)
				if a.Sim.tftBmp != nil {
					p.Image(a.Sim.tftBmp, scr, ui.Contain)
				}
			case "servo":
				cx, cy := cr.X+cr.W/2, cr.Y+34
				ang := (float64(inst.Value) - 90.0) * math.Pi / 180.0
				p.Fill(ui.Rect{X: cx - 10, Y: cy - 10, W: 20, H: 20}, Colors.Chrome, 10)
				p.Line(cx, cy, cx+float32(math.Sin(ang)*18), cy-float32(math.Cos(ang)*18), 3, Colors.Warning)
				p.Text(cr.X+8, cr.Y+44, fmt.Sprintf("%.0f°", inst.Value), 8.5, Colors.TextMuted)
			case "buzzer":
				col := Colors.TextDim
				if inst.ActiveHz > 0 {
					col = Colors.Warning
				}
				p.Fill(ui.Rect{X: cr.X + 18, Y: cr.Y + 20, W: 28, H: 28}, ui.RGB(28, 31, 38), 14)
				p.Stroke(ui.Rect{X: cr.X + 18, Y: cr.Y + 20, W: 28, H: 28}, col, 14, 1.5)
			case "hcsr04":
				p.Text(cr.X+8, cr.Y+24, fmt.Sprintf("%.0f cm", inst.Value), 11, Colors.Accent)
			case "dht22":
				p.Text(cr.X+8, cr.Y+24, fmt.Sprintf("%.1f °C", inst.Value), 11, Colors.Success)
			case "bme280":
				p.Text(cr.X+8, cr.Y+20, fmt.Sprintf("%.1f °C", inst.Value), 10, Colors.Success)
				p.Text(cr.X+8, cr.Y+34, "1013 hPa", 9, Colors.TextMuted)
			case "lcd1602":
				scr := ui.Rect{X: cr.X + 8, Y: cr.Y + 18, W: cr.W - 16, H: 36}
				p.Fill(scr, ui.RGB(62, 118, 52), 3)
				p.Stroke(scr, ui.RGB(36, 68, 30), 3, 1)
				p.Text(scr.X+6, scr.Y+5, inst.Props["line1"], 9.5, ui.RGB(18, 36, 16))
				p.Text(scr.X+6, scr.Y+19, inst.Props["line2"], 9.5, ui.RGB(18, 36, 16))
			case "neopixel":
				for i := 0; i < 8; i++ {
					lx := cr.X + 12 + float32(i)*16
					ly := cr.Y + 22
					col := ui.RGB(48, 54, 66)
					if inst.Brightness > 0.05 {
						palette := []ui.Color{Colors.Danger, Colors.Warning, Colors.Success, Colors.Accent, Colors.Purple}
						col = palette[i%len(palette)]
					}
					p.Fill(ui.Rect{X: lx, Y: ly, W: 11, H: 11}, col, 3)
				}
			default:
				p.Text(cr.X+8, cr.Y+18, inst.Props["ohms"]+"Ω", 10, Colors.Warning)
			}

			// Component pins (highlighted on hover or active wire)
			for _, pp := range spec.Pins {
				px, py := cr.X+pp.X, cr.Y+pp.Y
				termID := inst.ID + "." + pp.Name
				pinR := float32(3.5)
				pinCol := ui.RGB(216, 194, 122)
				if a.Sim.HoverTerminal == termID || a.Sim.WiringFrom == termID {
					pinR = 5.5
					pinCol = Colors.Accent
				}
				p.Fill(ui.Rect{X: px - pinR, Y: py - pinR, W: pinR * 2, H: pinR * 2}, pinCol, pinR)
				p.Text(px-6, py-14, pp.Name, 8, Colors.TextMuted)
			}
		}

		// 6. Live rubber-band wire preview while clicking pin-to-pin + canvas hint
		if a.Sim.WiringFrom != "" {
			if sx, sy, ok := termPos(a.Sim.WiringFrom); ok && a.Sim.MouseInside {
				ex, ey := r.X+a.Sim.MouseX, r.Y+a.Sim.MouseY
				midX := sx + (ex-sx)*0.5
				p.Line(sx, sy, midX, sy, 2.2, Colors.Accent)
				p.Line(midX, sy, midX, ey, 2.2, Colors.Accent)
				p.Line(midX, ey, ex, ey, 2.2, Colors.Accent)
				p.Fill(ui.Rect{X: sx - 5, Y: sy - 5, W: 10, H: 10}, Colors.Accent, 5)
			}
			p.Text(r.X+10, r.Y+r.H-16, "Wiring from "+a.Sim.WiringFrom+" — click destination pin (Esc to cancel)", 10, Colors.Accent)
		} else if a.Sim.HoverTerminal != "" {
			p.Text(r.X+10, r.Y+r.H-16, "Pin: "+a.Sim.HoverTerminal+" — click to start wire · drag parts to move", 10, Colors.Warning)
		} else {
			p.Text(r.X+10, r.Y+r.H-16, "Tip: Drag components to arrange · Click any 2 pins to wire · Click button to toggle", 9.5, Colors.TextDim)
		}
	})
}

func (a *App) renderSimLogicStrip(c *ui.Context, b *sim.Bench) {
	ui.Box(c).
		FillWidth().Height(58).Shrink(0).
		Background(ui.RGB(22, 25, 31)).
		BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
		Draw(func(p *ui.Painter, r ui.Rect) {
			p.Text(r.X+8, r.Y+4, "LOGIC ANALYZER", 8.5, Colors.TextDim)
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
}

func (a *App) renderSimInspector(c *ui.Context, b *sim.Bench, d *sim.Diagram) {
	ui.Column(c).
		Width(268).FillHeight().Shrink(0).
		Background(Colors.PanelBgCompat()).
		BorderWidth(0, 0, 0, 1).BorderColor(Colors.Border).
		Children(func() {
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
					case "button", "switch":
						lbl := "Press / Latch ON"
						if sel.Pressed {
							lbl = "Release (Active ON)"
						}
						if zedGhostBtn(c, nil, lbl, sel.Pressed).Clicked() {
							sel.Pressed = !sel.Pressed
						}
					case "potentiometer":
						val := float64(sel.Value)
						ui.Text(c, fmt.Sprintf("Knob: %.0f%% (%.2fV)", sel.Value, float64(b.Board.VCCmV)/1000.0*val/100.0)).FontSize(11).TextColor(Colors.TextMuted)
						if ui.Slider(c, &val, 0, 100).FillWidth().Changed() {
							sel.Value = float32(val)
						}
					case "hcsr04":
						val := float64(sel.Value)
						ui.Text(c, fmt.Sprintf("Distance: %.0f cm", sel.Value)).FontSize(11).TextColor(Colors.TextMuted)
						if ui.Slider(c, &val, 2, 400).FillWidth().Changed() {
							sel.Value = float32(val)
						}
					case "dht22":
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

					// Pin Wiring Assignment dropdowns
					ui.Text(c, "PIN WIRING").FontSize(10).FontWeight(600).TextColor(Colors.TextDim).PaddingTop(4)
					boardPinOpts := make([]string, 0, len(b.Board.Pins)+1)
					boardPinOpts = append(boardPinOpts, "Unwired")
					for _, bp := range b.Board.Pins {
						boardPinOpts = append(boardPinOpts, "board."+bp.Name)
					}
					for _, pp := range spec.Pins {
						partTerm := sel.ID + "." + pp.Name
						cur := d.ConnectedBoardPin(partTerm)
						if cur == "" {
							cur = "Unwired"
						}
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, pp.Name).Font("monospace").FontSize(11).TextColor(Colors.Text).Width(42)
							if zedSelect(c, &cur, boardPinOpts, nil, "Assign board pin for "+partTerm).Changed() {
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
					ui.Text(c, "Add 2D Simulator Component").FontSize(14).FontWeight(600).TextColor(Colors.Text).Grow(1)
					if zedIconBtn(c, icClose, "Close", false).Clicked() {
						a.Sim.AddModalOpen = false
					}
				})
				ui.Scroll(c).FillWidth().MaxHeight(420).Children(func() {
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						for _, spec := range sim.PartCatalog() {
							sp := spec
							row := ui.ButtonBase(c).
								FillWidth().Padding(8, 10).Gap(8).Radius(5).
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
									ui.Text(c, fmt.Sprintf("%s · Pins: %s", sp.Category, strings.Join(pinNames, ", "))).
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

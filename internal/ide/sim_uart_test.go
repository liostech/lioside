package ide

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSimUARTFilterAndPartialFlush(t *testing.T) {
	a := &App{
		Sim:             newSimState(),
		SerialConnected: true,
		SerialSimMode:   true,
	}

	// Interleaved uart=1 bytes must be ignored (only UART0 captured)
	for _, b := range []byte("ready\r\n") {
		a.handleSimUARTByte(0, b)
		a.handleSimUARTByte(1, 'X')
	}
	a.appendSimUARTChunk(a.takeSimUARTChunk())
	if len(a.SerialLines) != 1 || a.SerialLines[0].Text != "[sim] ready" {
		t.Fatalf("unexpected UART0 line: %+v", a.SerialLines)
	}

	// Partial print without '\n' must appear immediately on flush
	for _, b := range []byte("[tick 1] LED ON ") {
		a.handleSimUARTByte(0, b)
	}
	a.appendSimUARTChunk(a.takeSimUARTChunk())
	if len(a.SerialLines) != 2 || a.SerialLines[1].Text != "[sim] [tick 1] LED ON " {
		t.Fatalf("expected immediate partial line, got %+v", a.SerialLines)
	}

	// Follow-up chunk appends to the same partial line until '\n'
	for _, b := range []byte("SimpleEsp\nnext") {
		a.handleSimUARTByte(0, b)
	}
	a.appendSimUARTChunk(a.takeSimUARTChunk())
	if len(a.SerialLines) != 3 {
		t.Fatalf("expected 3 lines, got %+v", a.SerialLines)
	}
	if a.SerialLines[1].Text != "[sim] [tick 1] LED ON SimpleEsp" {
		t.Fatalf("expected combined line, got %q", a.SerialLines[1].Text)
	}
	if a.SerialLines[2].Text != "[sim] next" {
		t.Fatalf("expected new trailing partial line, got %q", a.SerialLines[2].Text)
	}

	// Disconnecting Serial Monitor must stop appending simulator UART lines
	a.ToggleSerial()
	for _, b := range []byte("should-not-appear\n") {
		a.handleSimUARTByte(0, b)
	}
	a.appendSimUARTChunk(a.takeSimUARTChunk())
	if len(a.SerialLines) != 3 {
		t.Fatalf("expected no new lines while disconnected, got %d", len(a.SerialLines))
	}
}

func TestSimCanvas60FPSPaintOnlyAndStaticCache(t *testing.T) {
	a := &App{
		Sim: newSimState(),
	}
	viewBuilds := 0
	view := func(c *ui.Context) {
		viewBuilds++
		ui.Column(c).Fill().Children(func() {
			a.renderSimBenchCanvas(c, a.Sim.Bench, a.Sim.Bench.Diagram)
			a.renderSimLogicStrip(c, a.Sim.Bench)
		})
	}
	tt := ui.NewTester(view, 800, 420)
	tt.SetScale(2.0)
	tt.Frame()
	// Lean static bench (LED + resistor, no moving mechanical parts) uses direct GPU paint (0 MB offscreen staticCanvas!)
	if a.Sim.staticCanvas != nil {
		t.Fatalf("expected lean static LED bench to skip offscreen staticCanvas allocation (0 MB GPU cache)")
	}

	// When paused/idle, no animation frame should be pending
	if tt.FramePending() {
		t.Fatalf("expected no animation frame requested while simulator is idle")
	}

	// When running without any moving mechanical parts, no continuous 60 FPS GPU loop is wasted!
	a.Sim.Running = true
	a.Sim.setVirtualTimeUs(42_500)
	tt.Frame()
	if tt.FramePending() {
		t.Fatalf("expected 0 continuous GPU animation frames when only static LEDs/pins are present")
	}

	// When a spinning motor is present, canvas bakes Retina staticCanvas RenderTexture2D and enters zero-glyph 60 FPS paint-only fast path!
	motor, ok := a.Sim.Bench.Diagram.AddPart("motor")
	if !ok {
		t.Fatalf("failed to add motor part")
	}
	motor.Speed = 1.0
	tt.Frame()
	if a.Sim.staticCanvas == nil {
		t.Fatalf("expected Retina staticCanvas RenderTexture2D to be baked when animated motor is present")
	}
	if !tt.FramePending() {
		t.Fatalf("expected 60 FPS paint-only frame pending while motor is spinning")
	}
	motorCanvas := a.Sim.staticCanvas
	motorKey := a.Sim.staticCanvasKey
	buildsBefore := viewBuilds
	tt.Advance(100 * time.Millisecond)
	if viewBuilds != buildsBefore {
		t.Fatalf("expected 0 view rebuilds during 100ms of 60 FPS motor animation, got %d", viewBuilds-buildsBefore)
	}
	if a.Sim.staticCanvas != motorCanvas || a.Sim.staticCanvasKey != motorKey {
		t.Fatalf("expected staticCanvas to be reused across 60 FPS frames without rebaking")
	}

	// Pausing/stopping simulation must immediately freeze spinning motor and stop requesting 60 FPS frames!
	a.PauseSimulation()
	tt.Frame()
	if tt.FramePending() {
		t.Fatalf("expected motor animation to freeze immediately when paused/stopped")
	}

	// Resetting simulation must clear live component outputs (motor speed & LED brightness -> 0)
	a.ResetSimulation()
	if motor.Speed != 0 {
		t.Fatalf("expected ResetSimulation to clear motor.Speed to 0, got %.2f", motor.Speed)
	}
}

func TestSimFloatingPopoverAndScrollZoom(t *testing.T) {
	a := &App{
		Sim: newSimState(),
	}
	// Selecting a part opens floating pill + expandable Configure popover without panicking
	if len(a.Sim.Bench.Diagram.Parts) == 0 {
		t.Fatalf("expected starter diagram parts")
	}
	a.Sim.selectPart(a.Sim.Bench.Diagram.Parts[0].ID)
	a.Sim.SelectionMode = "config"
	view := func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			a.renderSimulatorTab(c)
		})
	}
	tt := ui.NewTester(view, 960, 480)
	tt.Frame()

	// Mouse wheel zoom over open canvas (outside popover) scales zoom cleanly around cursor
	zBefore := a.Sim.Zoom
	tt.Wheel(750, 250, 0, -60)
	tt.Frame()
	if a.Sim.Zoom <= zBefore {
		t.Fatalf("expected mouse wheel up over canvas to zoom in (before=%.2f after=%.2f)", zBefore, a.Sim.Zoom)
	}

	// Pinch zoom over open canvas scales smoothly
	zMid := a.Sim.Zoom
	tt.Pinch(750, 250, 1.2)
	tt.Frame()
	if a.Sim.Zoom <= zMid {
		t.Fatalf("expected pinch zoom to increase zoom (before=%.2f after=%.2f)", zMid, a.Sim.Zoom)
	}

	// Rotating selection rotates part by 90° when paused, and is locked when running
	a.RotateSimSelection()
	if a.Sim.Bench.Diagram.Parts[0].Rotate != 90 {
		t.Fatalf("expected part rotation=90°, got %d", a.Sim.Bench.Diagram.Parts[0].Rotate)
	}
	a.Sim.Running = true
	a.RotateSimSelection()
	if a.Sim.Bench.Diagram.Parts[0].Rotate != 90 {
		t.Fatalf("expected edit lock to block rotation while simulation is running, got %d", a.Sim.Bench.Diagram.Parts[0].Rotate)
	}
}

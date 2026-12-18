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
	if a.Sim.staticCanvas == nil {
		t.Fatalf("expected Retina staticCanvas RenderTexture2D to be baked on first paint")
	}
	firstCanvas := a.Sim.staticCanvas
	firstKey := a.Sim.staticCanvasKey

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

	// When a spinning motor is present, canvas enters zero-glyph 60 FPS paint-only fast path (ZERO view rebuilds!)
	motor, ok := a.Sim.Bench.Diagram.AddPart("motor")
	if !ok {
		t.Fatalf("failed to add motor part")
	}
	motor.Speed = 1.0
	tt.Frame()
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
	_ = firstCanvas
	_ = firstKey
}

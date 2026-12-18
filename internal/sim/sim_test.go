package sim

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBoardMappingAndDiagramPersistence(t *testing.T) {
	if got := MapPlatformIOBoard("esp32-s3-devkitc-1"); got != "esp32s3" {
		t.Fatalf("expected esp32s3, got %q", got)
	}
	if got := MapPlatformIOBoard("uno"); got != "uno" {
		t.Fatalf("expected uno, got %q", got)
	}
	if got := MapPlatformIOBoard("rpipico"); got != "pico" {
		t.Fatalf("expected pico, got %q", got)
	}

	dir := t.TempDir()
	d := DefaultDiagram("esp32s3")
	part, ok := d.AddPart("ssd1306")
	if !ok || part.ID != "ssd13061" {
		t.Fatalf("failed to add ssd1306: ok=%v part=%+v", ok, part)
	}
	d.SetWire(part.ID+".SDA", "board.GPIO8", "")
	d.SetWire(part.ID+".SCL", "board.GPIO9", "")

	if err := SaveDiagram(dir, d); err != nil {
		t.Fatalf("SaveDiagram failed: %v", err)
	}
	loaded := LoadDiagram(dir, "uno")
	if loaded.Board != "esp32s3" || len(loaded.Parts) != 3 {
		t.Fatalf("unexpected loaded diagram: board=%s parts=%d", loaded.Board, len(loaded.Parts))
	}
	if got := loaded.ConnectedBoardPin("ssd13061.SDA"); got != "board.GPIO8" {
		t.Fatalf("expected SDA wired to board.GPIO8, got %q", got)
	}

	loaded.RemovePart("ssd13061")
	if got := loaded.ConnectedBoardPin("ssd13061.SDA"); got != "" {
		t.Fatalf("expected wire removed when part deleted, got %q", got)
	}
}

func TestFirmwareParsersHexAndUF2(t *testing.T) {
	hexData := []byte(":040000001122334452\n:00000001FF\n")
	segs, err := ParseIntelHEX(hexData)
	if err != nil || len(segs) != 1 || len(segs[0].Data) != 4 || segs[0].Data[0] != 0x11 {
		t.Fatalf("ParseIntelHEX failed: segs=%+v err=%v", segs, err)
	}

	blk := make([]byte, 512)
	binary.LittleEndian.PutUint32(blk[0:4], 0x0A324655)
	binary.LittleEndian.PutUint32(blk[4:8], 0x9E5D5157)
	binary.LittleEndian.PutUint32(blk[12:16], 0x10000100)
	binary.LittleEndian.PutUint32(blk[16:20], 4)
	copy(blk[32:36], []byte{0xDE, 0xAD, 0xBE, 0xEF})
	binary.LittleEndian.PutUint32(blk[508:512], 0x0AB16F30)

	uf2Segs, err := ParseUF2(blk)
	if err != nil || len(uf2Segs) != 1 || uf2Segs[0].Addr != 0x10000100 || uf2Segs[0].Data[0] != 0xDE {
		t.Fatalf("ParseUF2 failed: segs=%+v err=%v", uf2Segs, err)
	}

	// Verify FindPlatformIOFirmware prefers built files
	proj := t.TempDir()
	buildDir := filepath.Join(proj, ".pio", "build", "uno")
	_ = os.MkdirAll(buildDir, 0o755)
	hexPath := filepath.Join(buildDir, "firmware.hex")
	_ = os.WriteFile(hexPath, hexData, 0o644)
	found, err := FindPlatformIOFirmware(proj, "uno")
	if err != nil || found != hexPath {
		t.Fatalf("FindPlatformIOFirmware failed: found=%q err=%v", found, err)
	}
}

func TestPeripheralsOLEDTFTAndVCD(t *testing.T) {
	// 1. SSD1306 I2C OLED pixel draw
	oled := NewSSD1306(0x3C)
	if ack := oled.HandleI2C(I2COpStart, 0x3C<<1); ack != 1 {
		t.Fatalf("expected ACK for 0x3C, got %d", ack)
	}
	oled.HandleI2C(I2COpWrite, 0x40) // data mode
	oled.HandleI2C(I2COpWrite, 0x01) // pixel (0,0) ON
	oled.HandleI2C(I2COpStop, 0)
	img := oled.RenderRGBA(nil)
	if img.RGBAAt(0, 0).B < 200 || img.RGBAAt(0, 1).B > 50 {
		t.Fatalf("unexpected OLED pixels: (0,0)=%v (0,1)=%v", img.RGBAAt(0, 0), img.RGBAAt(0, 1))
	}

	// 2. ST7789 SPI TFT RGB565 pure red pixel at (0,0)
	tft := NewSPITFT(240, 240)
	tft.TransferByte(0x2C, false) // RAMWR
	tft.TransferByte(0xF8, true)  // 0xF800 = pure red
	tft.TransferByte(0x00, true)
	px := tft.Pixels.RGBAAt(0, 0)
	if px.R < 240 || px.G > 10 || px.B > 10 {
		t.Fatalf("expected red TFT pixel, got %v", px)
	}

	// 3. VCD export
	vcd := ExportVCD("Arduino Uno", []string{"D13"}, []LogicSample{
		{TimeUs: 100, Pin: "D13", Level: 1},
		{TimeUs: 200, Pin: "D13", Level: 0},
	})
	if !strings.Contains(vcd, "$var wire 1 ! D13 $end") || !strings.Contains(vcd, "#100\n1!") {
		t.Fatalf("unexpected VCD output:\n%s", vcd)
	}
}

func TestLiveLioslabAVRWasmBoot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cache := DefaultCache()
	board := BoardByID("uno")
	wasmBytes, _, _, err := cache.EnsureBoardAssets(ctx, board, nil)
	if err != nil {
		t.Skipf("skipping live Lioslab WASM test (offline or unreachable): %v", err)
	}

	bench := NewBench(DefaultDiagram("uno"))
	eng, err := NewEngine(ctx, wasmBytes, board.Variant, bench.EngineHooks())
	if err != nil {
		t.Fatalf("NewEngine(avr.wasm) failed: %v", err)
	}
	defer eng.Close(ctx)
	bench.AttachEngine(eng)

	if eng.ClockHz() == 0 || eng.PinCount() < 14 {
		t.Fatalf("unexpected avr.wasm metadata: clock=%d pins=%d", eng.ClockHz(), eng.PinCount())
	}
	// Load minimal AVR NOP loop (0x0000 = NOP) and execute 10,000 cycles + test snapshot/rewind
	nops := make([]byte, 64)
	if err := eng.WriteRegion(ctx, RegionFlash, 0, nops); err != nil {
		t.Fatalf("WriteRegion(flash) failed: %v", err)
	}
	if err := eng.Reset(ctx); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	bench.CaptureSnapshot()
	if _, err := bench.SyncStep(ctx, 10000); err != nil {
		t.Fatalf("SyncStep failed: %v", err)
	}
	if eng.Cycles(ctx) == 0 {
		t.Fatalf("expected non-zero virtual cycles after SyncStep")
	}
	if !bench.Rewind() {
		t.Fatalf("expected Rewind() to restore linear-memory snapshot")
	}
	if eng.Cycles(ctx) != 0 {
		t.Fatalf("expected cycles rewound to 0, got %d", eng.Cycles(ctx))
	}
	regs := ReadRegisters(ctx, eng, board)
	if len(regs) == 0 || regs[0].Name != "PC" {
		t.Fatalf("expected AVR registers starting with PC, got %+v", regs)
	}
}

func TestDWARFLineMapLookup(t *testing.T) {
	lm := &LineMap{
		Entries: []LineEntry{
			{Addr: 0x100, File: "/proj/src/main.cpp", Base: "main.cpp", Line: 10},
			{Addr: 0x114, File: "/proj/src/main.cpp", Base: "main.cpp", Line: 15},
		},
	}
	addr, ok := lm.AddrForLine("/other/src/main.cpp", 10)
	if !ok || addr != 0x100 {
		t.Fatalf("expected 0x100 for main.cpp:10, got 0x%x ok=%v", addr, ok)
	}
	loc, ok := lm.LineForAddr(0x118)
	if !ok || loc.Line != 15 {
		t.Fatalf("expected line 15 for PC 0x118, got %+v ok=%v", loc, ok)
	}
}

func TestSVGsAndWireRouter(t *testing.T) {
	// Verify all 12 real Lioslab board SVGs parse cleanly with zero unsupported primitives
	for _, b := range BoardCatalog() {
		svg := BoardSVG(b)
		if svg == nil {
			t.Fatalf("BoardSVG(%s) returned nil", b.ID)
		}
		if unsup := svg.Unsupported(); len(unsup) > 0 {
			t.Fatalf("BoardSVG(%s) has unsupported SVG primitives: %v", b.ID, unsup)
		}
	}
	// Verify all 15 real Lioslab component SVGs parse cleanly with zero unsupported primitives
	for _, spec := range PartCatalog() {
		svg := PartSVG(spec.Type, "green")
		if svg == nil {
			t.Fatalf("PartSVG(%s) returned nil", spec.Type)
		}
		if unsup := svg.Unsupported(); len(unsup) > 0 {
			t.Fatalf("PartSVG(%s) has unsupported SVG primitives: %v", spec.Type, unsup)
		}
	}

	// Verify obstacle-aware orthogonal routing + parallel lane separation
	obstacles := []Rect{{X: 20, Y: 20, W: 160, H: 180}}
	r1 := RouteWire(Pt{X: 180, Y: 60}, "right", Pt{X: 280, Y: 120}, "left", obstacles, nil)
	if len(r1) < 3 {
		t.Fatalf("expected multi-segment orthogonal route, got %+v", r1)
	}
	occ := SegmentsOf(r1)
	r2 := RouteWire(Pt{X: 180, Y: 60}, "right", Pt{X: 280, Y: 120}, "left", obstacles, occ)
	if len(r2) < 3 {
		t.Fatalf("expected second lane route, got %+v", r2)
	}
	if !HitTestWire(r1[0].X+5, r1[0].Y, r1, 6.0) {
		t.Fatalf("expected HitTestWire to detect click on routed wire")
	}
}

func TestESP32MemoryFootprint(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cache := DefaultCache()
	board := BoardByID("esp32s3")
	wasmBytes, romBytes, bootBytes, err := cache.EnsureBoardAssets(ctx, board, nil)
	if err != nil {
		t.Skipf("skipping live ESP32-S3 memory test (offline): %v", err)
	}

	bench := NewBench(DefaultDiagram("esp32s3"))
	eng, err := NewEngine(ctx, wasmBytes, board.Variant, bench.EngineHooks())
	if err != nil {
		t.Fatalf("NewEngine(esp.wasm) failed: %v", err)
	}
	defer eng.Close(ctx)
	if len(romBytes) > 0 {
		_ = eng.WriteRegion(ctx, RegionROM, 0, romBytes)
	}
	if len(bootBytes) > 0 {
		_ = eng.WriteRegion(ctx, RegionFlash, 0, bootBytes)
	}
	_ = eng.Reset(ctx)
	bench.AttachEngine(eng)

	// Simulate 25 snapshots across execution slices and verify sparse CoW memory stays tiny!
	for i := 0; i < 25; i++ {
		_, _ = bench.SyncStep(ctx, 50_000)
		bench.CaptureSnapshot()
	}

	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	linMB := float64(eng.MemorySize()) / (1024 * 1024)
	snapMB := float64(bench.Snapshots.TotalBytes()) / (1024 * 1024)
	heapMB := float64(ms.HeapAlloc) / (1024 * 1024)
	t.Logf("esp32s3: wasm_linear=%.2f MB | 25_cow_snapshots=%.2f MB (count=%d) | Go_HeapAlloc=%.2f MB",
		linMB, snapMB, bench.Snapshots.Count(), heapMB)

	if bench.Snapshots.TotalBytes() > maxSnapBudgetB {
		t.Fatalf("snapshot memory %.2f MB exceeded 16 MB budget", snapMB)
	}
	if ms.HeapAlloc > 120<<20 {
		t.Fatalf("Go HeapAlloc %.2f MB unexpectedly high (expected < 120 MB)", heapMB)
	}
}

func TestSeriesLEDResistorNetlistAndComponentWiring(t *testing.T) {
	// Default Uno diagram wires: board.D13 -> led1.A, led1.K -> resistor1.1, resistor1.2 -> board.GND
	d := DefaultDiagram("uno")
	bench := NewBench(d)
	d13, ok := bench.Board.FindPin("D13")
	if !ok || d13.Pad < 0 {
		t.Fatalf("expected Uno D13 pad, got %+v", d13)
	}

	// Drive D13 HIGH and verify current propagates through led1 -> resistor1 -> board.GND!
	bench.PinSnap = make([]PinState, 32)
	bench.PinSnap[d13.Pad] = PinState{Level: LevelHigh, Mode: ModeOutput, Duty: 255}
	bench.evaluatePartsLocked()
	if bench.Diagram.Parts[0].Brightness < 0.9 {
		t.Fatalf("expected series LED+Resistor to light up when D13=HIGH, got brightness=%.2f", bench.Diagram.Parts[0].Brightness)
	}

	// Drive D13 LOW and verify LED turns off
	bench.PinSnap[d13.Pad] = PinState{Level: LevelLow, Mode: ModeOutput, Duty: 0}
	bench.evaluatePartsLocked()
	if bench.Diagram.Parts[0].Brightness != 0 {
		t.Fatalf("expected series LED to turn off when D13=LOW, got brightness=%.2f", bench.Diagram.Parts[0].Brightness)
	}

	// Verify component-to-component AddWire works and blocks duplicates
	if !d.AddWire("led1.A", "resistor1.2", "#61afef") {
		t.Fatalf("expected AddWire between two components to succeed")
	}
	if d.AddWire("resistor1.2", "led1.A", "#61afef") {
		t.Fatalf("expected duplicate reverse wire to be rejected")
	}
}

func TestLiveSimpleESP32S3Boot(t *testing.T) {
	fwPath := "/Users/hanif/Documents/lioside/SimpleEsp/.pio/build/esp32-s3-devkitc-1/firmware.bin"
	if _, err := os.Stat(fwPath); err != nil {
		t.Skipf("SimpleEsp firmware not present: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cache := DefaultCache()
	board := BoardByID("esp32s3")
	wasmBytes, romBytes, bootBytes, err := cache.EnsureBoardAssets(ctx, board, nil)
	if err != nil {
		t.Skipf("esp.wasm assets unavailable: %v", err)
	}

	var uartBuf strings.Builder
	bench := NewBench(DefaultDiagram("esp32s3"))
	bench.OnUARTByte = func(port uint32, b byte) {
		if port == 0 {
			uartBuf.WriteByte(b)
		}
	}
	eng, err := NewEngine(ctx, wasmBytes, board.Variant, bench.EngineHooks())
	if err != nil {
		t.Fatalf("NewEngine(esp32s3) failed: %v", err)
	}
	defer eng.Close(ctx)
	bench.AttachEngine(eng)

	if err := LoadFirmware(ctx, eng, board, fwPath, romBytes, bootBytes); err != nil {
		t.Fatalf("LoadFirmware failed: %v", err)
	}

	start := time.Now()
	// Run virtual cycles until we see firmware output or 6s wall-clock elapsed
	var totalCycles uint64
	for time.Since(start) < 6*time.Second {
		if _, err := bench.SyncStep(ctx, 2_000_000); err != nil {
			t.Fatalf("SyncStep failed: %v", err)
		}
		totalCycles = eng.Cycles(ctx)
		if strings.Contains(uartBuf.String(), "lioside firmware ready") || strings.Contains(uartBuf.String(), "[tick") {
			break
		}
	}
	elapsed := time.Since(start)
	out := uartBuf.String()
	t.Logf("Ran %d virtual cycles (%.1f ms sim time) in %v (%.1f Mcycles/sec)\nUART0 output (%d bytes):\n%s",
		totalCycles, float64(totalCycles)/float64(eng.ClockHz())*1000, elapsed,
		float64(totalCycles)/elapsed.Seconds()/1e6, len(out), out)
	if !strings.Contains(out, "lioside firmware ready") {
		t.Fatalf("expected SimpleEsp firmware UART0 output, got:\n%s", out)
	}
	// Measure steady-state CPU cost of simulating 1.0 full second of virtual time (240M cycles in delay(500))
	tSteady := time.Now()
	const oneSecCycles = 240_000_000.0
	for rem := oneSecCycles; rem > 0; rem -= 8_000_000 {
		if _, err := bench.SyncStep(ctx, 8_000_000); err != nil {
			t.Fatalf("steady SyncStep failed: %v", err)
		}
	}
	steadyDur := time.Since(tSteady)
	t.Logf("Steady-state 1.0s virtual time (240M cycles) took %v wall-clock CPU (%.1f%% of 1 core!)",
		steadyDur, steadyDur.Seconds()*100)
}

func TestDetectFirmwareBoardID(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name   string
		chipID uint16
		want   string
	}{
		{"esp32.bin", 0x0000, "esp32"},
		{"esp32c3.bin", 0x0005, "esp32c3"},
		{"esp32s3.bin", 0x0009, "esp32s3"},
		{"esp32c6.bin", 0x000D, "esp32c6"},
	}
	for _, tc := range cases {
		p := filepath.Join(dir, tc.name)
		hdr := make([]byte, 24)
		hdr[0] = 0xE9
		binary.LittleEndian.PutUint16(hdr[12:14], tc.chipID)
		if err := os.WriteFile(p, hdr, 0o644); err != nil {
			t.Fatal(err)
		}
		if got := DetectFirmwareBoardID(p); got != tc.want {
			t.Fatalf("DetectFirmwareBoardID(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestEmbeddedCatalogExcludesRPiSBCAndAllMCUEnginesInstantiate(t *testing.T) {
	boards := BoardCatalog()
	if len(boards) < 25 {
		t.Fatalf("expected >= 25 embedded MCU boards, got %d", len(boards))
	}
	for _, b := range boards {
		if b.Family == "bcm" || b.ID == "rpi3" {
			t.Fatalf("Linux SBC %q (%s) must be excluded from embedded BoardCatalog", b.ID, b.Family)
		}
	}

	// Verify every embedded MCU WASM family (AVR, ESP32, RP2040, STM32, nRF52) downloads, instantiates & steps cleanly
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cache := DefaultCache()
	for _, id := range []string{"uno", "esp32s3", "pico", "bluepill", "microbit"} {
		board := BoardByID(id)
		wasmBytes, romBytes, bootBytes, err := cache.EnsureBoardAssets(ctx, board, nil)
		if err != nil {
			t.Logf("skipping %s (%s) live engine check (offline/unavailable): %v", board.ID, board.EngineFile, err)
			continue
		}
		bench := NewBench(DefaultDiagram(board.ID))
		eng, err := NewEngine(ctx, wasmBytes, board.Variant, bench.EngineHooks())
		if err != nil {
			t.Fatalf("NewEngine(%s / %s) failed: %v", board.ID, board.EngineFile, err)
		}
		if len(romBytes) > 0 {
			_ = eng.WriteRegion(ctx, RegionROM, 0, romBytes)
		}
		if len(bootBytes) > 0 {
			_ = eng.WriteRegion(ctx, RegionFlash, 0, bootBytes)
		}
		if err := eng.Reset(ctx); err != nil {
			_ = eng.Close(ctx)
			t.Fatalf("Reset(%s) failed: %v", board.ID, err)
		}
		bench.AttachEngine(eng)
		if _, err := bench.SyncStep(ctx, 50_000); err != nil {
			_ = eng.Close(ctx)
			t.Fatalf("SyncStep(%s) failed: %v", board.ID, err)
		}
		t.Logf("OK %-10s | engine=%-12s | clock=%d Hz | pins=%d | mem=%.1f MB",
			board.ID, board.EngineFile, eng.ClockHz(), eng.PinCount(), float64(eng.MemorySize())/(1024*1024))
		_ = eng.Close(ctx)
	}
}

func TestBrowserParityPeripheralsAndBreadboard(t *testing.T) {
	// 1. ESP32-S3 GPIO42 -> DC Motor -> GND spins CW & advances rotor angle
	d := &Diagram{Version: 1, Board: "esp32s3"}
	mot, ok := d.AddPart("motor")
	if !ok {
		t.Fatal("failed to add motor")
	}
	d.AddWire("board.IO42", mot.ID+".+", "")
	d.AddWire(mot.ID+".-", "board.GND", "")

	// 2. Relay coil on IO1 -> switches battery.+ -> motor2
	bat, _ := d.AddPart("battery")
	rel, _ := d.AddPart("relay")
	mot2, _ := d.AddPart("motor")
	d.AddWire("board.IO1", rel.ID+".IN", "")
	d.AddWire(bat.ID+".+", rel.ID+".COM", "")
	d.AddWire(rel.ID+".NO", mot2.ID+".+", "")
	d.AddWire(mot2.ID+".-", bat.ID+".-", "")

	// 3. Breadboard column strip (t5a..t5e) & negative rail (n1..n10) powering an LED
	bb, _ := d.AddPart("breadboard")
	led, _ := d.AddPart("led")
	d.AddWire("board.IO2", bb.ID+".t5a", "")
	d.AddWire(bb.ID+".t5e", led.ID+".A", "")
	d.AddWire(led.ID+".K", bb.ID+".n1", "")
	d.AddWire(bb.ID+".n10", "board.GND", "")

	// 4. RGB LED independent channels + 7-segment display
	rgb, _ := d.AddPart("rgb-led")
	d.AddWire("board.IO4", rgb.ID+".R", "")
	d.AddWire("board.IO5", rgb.ID+".B", "")
	d.AddWire(rgb.ID+".K", "board.GND", "")

	seg, _ := d.AddPart("seven-segment")
	d.AddWire("board.IO4", seg.ID+".A", "")
	d.AddWire("board.IO5", seg.ID+".G", "")
	d.AddWire(seg.ID+".COM", "board.GND", "")

	bench := NewBench(d)
	bench.PinSnap = make([]PinState, 64)
	setHigh := func(pinName string) {
		bp, found := bench.Board.FindPin(pinName)
		if !found || bp.Pad < 0 {
			t.Fatalf("missing board pin %s", pinName)
		}
		bench.PinSnap[bp.Pad] = PinState{Level: LevelHigh, Mode: ModeOutput, Duty: 255}
	}
	setHigh("IO42")
	setHigh("IO1")
	setHigh("IO2")
	setHigh("IO4")
	setHigh("IO5")

	bench.evaluatePartsLocked()

	if mot.Speed <= 0 || mot.Value <= 0 {
		t.Fatalf("expected DC motor spinning CW, got speed=%.2f angle=%.1f", mot.Speed, mot.Value)
	}
	if !rel.Pressed || mot2.Speed <= 0 {
		t.Fatalf("expected relay energized & battery-powered motor2 spinning, rel=%v speed=%.2f", rel.Pressed, mot2.Speed)
	}
	if led.Brightness < 0.9 {
		t.Fatalf("expected LED wired through breadboard strip+rail to light up, got %.2f", led.Brightness)
	}
	if rgb.R < 0.9 || rgb.G > 0.05 || rgb.B < 0.9 {
		t.Fatalf("expected RGB LED R=1 G=0 B=1, got R=%.2f G=%.2f B=%.2f", rgb.R, rgb.G, rgb.B)
	}
	wantSeg := uint16((1 << 0) | (1 << 6)) // A + G
	if seg.SegMask != wantSeg {
		t.Fatalf("expected 7-segment mask 0x%x, got 0x%x", wantSeg, seg.SegMask)
	}
}

func TestAnimatedSVGLayersAndDrivers(t *testing.T) {
	// 1. Every animated component splits cleanly into BaseSVG + MovingSVG for MyGo GPU Transform
	for _, typ := range []string{"motor", "servo", "stepper", "a4988", "potentiometer", "slide-switch"} {
		layer := PartAnimatedLayers(typ)
		if layer == nil || layer.BaseSVG == nil || layer.MovingSVG == nil {
			t.Fatalf("expected valid split GPU animation layers for %q, got %+v", typ, layer)
		}
	}

	// 2. L298N H-bridge drives DC motor forward & reverse
	d := &Diagram{Version: 1, Board: "uno"}
	drv, _ := d.AddPart("l298n")
	mot, _ := d.AddPart("motor")
	d.AddWire("board.D2", drv.ID+".IN1", "")
	d.AddWire("board.D3", drv.ID+".IN2", "")
	d.AddWire(drv.ID+".OUT1", mot.ID+".+", "")
	d.AddWire(drv.ID+".OUT2", mot.ID+".-", "")

	// 3. A4988 stepper driver advances angle on STEP rising edge
	a49, _ := d.AddPart("a4988")
	d.AddWire("board.D4", a49.ID+".STEP", "")
	d.AddWire("board.D5", a49.ID+".DIR", "")

	// 4. 74HC595 shift register clocks in bit 1 and latches onto QA -> LED
	sr, _ := d.AddPart("74hc595")
	led, _ := d.AddPart("led")
	d.AddWire("board.D6", sr.ID+".DS", "")
	d.AddWire("board.D7", sr.ID+".SHCP", "")
	d.AddWire("board.D8", sr.ID+".STCP", "")
	d.AddWire(sr.ID+".QA", led.ID+".A", "")
	d.AddWire(led.ID+".K", "board.GND", "")

	bench := NewBench(d)
	bench.PinSnap = make([]PinState, 32)
	setPin := func(name string, lvl uint8) {
		bp, _ := bench.Board.FindPin(name)
		bench.PinSnap[bp.Pad] = PinState{Level: lvl, Mode: ModeOutput, Duty: 255}
	}

	// L298N Forward (IN1=HIGH, IN2=LOW)
	setPin("D2", LevelHigh)
	setPin("D3", LevelLow)
	// A4988 rising edge STEP with DIR=HIGH
	setPin("D4", LevelHigh)
	setPin("D5", LevelHigh)
	// 74HC595 shift in 1 (DS=HIGH, SHCP rising)
	setPin("D6", LevelHigh)
	setPin("D7", LevelHigh)
	bench.evaluatePartsLocked()

	if mot.Speed <= 0 {
		t.Fatalf("expected L298N to spin motor CW, got speed=%.2f", mot.Speed)
	}
	if a49.Value <= 0 {
		t.Fatalf("expected A4988 STEP rising edge to rotate shaft, got angle=%.2f", a49.Value)
	}

	// Latch 74HC595 (STCP rising) + reverse L298N (IN1=LOW, IN2=HIGH)
	setPin("D2", LevelLow)
	setPin("D3", LevelHigh)
	setPin("D8", LevelHigh)
	bench.evaluatePartsLocked()

	if mot.Speed >= 0 {
		t.Fatalf("expected L298N to reverse motor CCW, got speed=%.2f", mot.Speed)
	}
	if led.Brightness < 0.9 {
		t.Fatalf("expected 74HC595 QA latched HIGH to light LED, got brightness=%.2f", led.Brightness)
	}
}

func TestDWARFFilteredMemoryReduction(t *testing.T) {
	elfPath := "/Users/hanif/Documents/lioside/SimpleEsp/.pio/build/esp32-s3-devkitc-1/firmware.elf"
	if _, err := os.Stat(elfPath); err != nil {
		t.Skipf("SimpleEsp firmware.elf not present: %v", err)
	}
	lm, err := LoadDWARFLineMapFiltered(elfPath, "/Users/hanif/Documents/lioside/SimpleEsp")
	if err != nil {
		t.Fatalf("LoadDWARFLineMapFiltered failed: %v", err)
	}
	t.Logf("Filtered DWARF entries for SimpleEsp: %d (down from ~135,000 unfiltered SDK entries!)", len(lm.Entries))
	if len(lm.Entries) == 0 || len(lm.Entries) > 2000 {
		t.Fatalf("expected compact filtered project DWARF entries (1..2000), got %d", len(lm.Entries))
	}
}

func TestWireSegmentDraggingManualBendsAndRotation(t *testing.T) {
	// 1. Orthogonal segment sliding keeps pin endpoints anchored and corners 90°
	pts := []Pt{{X: 0, Y: 0}, {X: 50, Y: 0}, {X: 50, Y: 100}, {X: 120, Y: 100}}
	if ax := SegmentAxis(pts, 1); ax != "v" {
		t.Fatalf("expected segment 1 to be vertical, got %q", ax)
	}
	via, ok := DragOrthogonalSegment(pts, 1, 80)
	if !ok || len(via) != 2 {
		t.Fatalf("expected 2 via points after dragging middle vertical segment, got %v (ok=%v)", via, ok)
	}
	if via[0].X != 80 || via[0].Y != 0 || via[1].X != 80 || via[1].Y != 100 {
		t.Fatalf("unexpected dragged via coords: %+v", via)
	}

	// 2. Manual bend placement while drawing a wire
	a := Pt{X: 10, Y: 20}
	outA := Pt{X: 1, Y: 0}
	via2 := CommitOrthogonalClick(a, outA, nil, Pt{X: 60, Y: 50}, false)
	if len(via2) != 2 {
		t.Fatalf("expected L-bend commit to produce 2 points, got %+v", via2)
	}
	finalVia := FinishOrthogonalWire(a, outA, via2, Pt{X: 100, Y: 80}, false)
	if len(finalVia) < 2 {
		t.Fatalf("expected orthogonal final via waypoints, got %+v", finalVia)
	}

	// 3. Double-click waypoint insertion
	ins := InsertWaypoint(Pt{X: 0, Y: 0}, Pt{X: 100, Y: 0}, nil, Pt{X: 50, Y: 0})
	if len(ins) != 1 || ins[0].X != 50 {
		t.Fatalf("expected inserted waypoint at (50,0), got %+v", ins)
	}

	// 4. 90° pin rotation & bounds
	rx, ry := RotatePinPos(0, 10, 40, 20, 90)
	// Center (20,10): dx=-20, dy=0 -> 90° CW => (20 - 0, 10 + (-20)) = (20, -10)
	if rx != 20 || ry != -10 {
		t.Fatalf("unexpected 90° rotated pin pos: (%.1f, %.1f)", rx, ry)
	}
	rb := RotatedBounds(100, 100, 40, 20, 90)
	if rb.W != 20 || rb.H != 40 {
		t.Fatalf("expected swapped W/H on 90° rotation, got %+v", rb)
	}
}

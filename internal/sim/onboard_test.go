package sim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAllOnboardBoardsAndCYDHardware(t *testing.T) {
	// 1. ESP32 CYD: onboard 320x240 ILI9341 TFT, XPT2046 touch, active-low RGB LED, microSD CS=5
	cyd := NewBench(DefaultDiagram("esp32cyd"))
	if !cyd.HasTFT() || cyd.TFT == nil || cyd.TFT.Width != 320 || cyd.TFT.Height != 240 {
		t.Fatalf("expected esp32cyd onboard 320x240 TFT, got hasTFT=%v tft=%+v", cyd.HasTFT(), cyd.TFT)
	}
	if cyd.SDCardCSPad() != 5 {
		t.Fatalf("expected esp32cyd SDCardCSPad=5, got %d", cyd.SDCardCSPad())
	}
	if cyd.Onboard.Display == nil || cyd.Onboard.Display.DCPad != 2 || cyd.Onboard.Display.TouchCSPad != 33 {
		t.Fatalf("unexpected esp32cyd display config: %+v", cyd.Onboard.Display)
	}

	// Verify XPT2046 resistive touch ADC values match Lioslab cyd.test.ts (200 + norm*3700)
	cyd.SetTouch(true, 0.75, 0.25)
	rxX := cyd.Touch.TransferSlice([]byte{0xD0, 0x00, 0x00})
	adcX := (uint16(rxX[1]&0x7F) << 5) | (uint16(rxX[2]) >> 3)
	if adcX < 2955 || adcX > 2995 {
		t.Fatalf("expected XPT2046 X ~2975, got %d", adcX)
	}
	rxY := cyd.Touch.TransferSlice([]byte{0x90, 0x00, 0x00})
	adcY := (uint16(rxY[1]&0x7F) << 5) | (uint16(rxY[2]) >> 3)
	if adcY < 1105 || adcY > 1145 {
		t.Fatalf("expected XPT2046 Y ~1125, got %d", adcY)
	}

	// Verify CYD SummaryForAI exposes onboard display, touch, RGB, microSD
	sum := cyd.SummaryForAI(1000)
	for _, want := range []string{"Onboard Hardware:", "ili9341(320x240", "XPT2046", "microSD(CS=5)"} {
		if !strings.Contains(sum, want) {
			t.Fatalf("expected %q in CYD SummaryForAI, got:\n%s", want, sum)
		}
	}

	// 2. M5Stack Core & Cardputer & Badger 2350 onboard displays & SD CS
	m5 := NewBench(DefaultDiagram("m5stack-core"))
	if !m5.HasTFT() || m5.SDCardCSPad() != 4 || len(m5.Onboard.Buttons) != 3 {
		t.Fatalf("m5stack-core onboard mismatch: tft=%v sd=%d btns=%d", m5.HasTFT(), m5.SDCardCSPad(), len(m5.Onboard.Buttons))
	}
	cp := NewBench(DefaultDiagram("m5stack-cardputer"))
	if !cp.HasTFT() || cp.TFT.Width != 240 || cp.TFT.Height != 135 || cp.SDCardCSPad() != 12 {
		t.Fatalf("cardputer onboard mismatch: tft=%+v sd=%d", cp.TFT, cp.SDCardCSPad())
	}
	cam := NewBench(DefaultDiagram("esp32cam"))
	if !cam.HasCamera() || cam.SDCardCSPad() != 13 {
		t.Fatalf("esp32cam onboard mismatch: cam=%v sd=%d", cam.HasCamera(), cam.SDCardCSPad())
	}

	// 3. micro:bit 5x5 LED matrix evaluates live from GPIO row/col pads
	mb := NewBench(DefaultDiagram("microbit"))
	mb.PinSnap = make([]PinState, 48)
	mb.PinSnap[21] = PinState{Mode: ModeOutput, Level: LevelHigh} // R0 HIGH
	mb.PinSnap[28] = PinState{Mode: ModeOutput, Level: LevelLow}  // C0 LOW
	mb.PinSnap[11] = PinState{Mode: ModeOutput, Level: LevelHigh} // C1 HIGH (off)
	mb.evaluatePartsLocked()
	if !mb.BoardMatrix5x5[0] || mb.BoardMatrix5x5[1] {
		t.Fatalf("expected micro:bit LED (0,0)=true and (0,1)=false, got %v, %v", mb.BoardMatrix5x5[0], mb.BoardMatrix5x5[1])
	}
}

func TestCustomBoardJSONLoadAndLookup(t *testing.T) {
	dir := t.TempDir()
	customJSON := `{
		"id": "my-custom-esp32-board",
		"name": "My Custom ESP32 Board",
		"chip": "esp32s3",
		"width": 160,
		"height": 220,
		"pins": [
			{"name": "3V3", "x": 10, "y": 20, "pad": -1, "railMv": 3300, "kind": "vcc"},
			{"name": "GND", "x": 10, "y": 30, "pad": -1, "railMv": 0, "kind": "gnd"},
			{"name": "IO4", "x": 10, "y": 40, "pad": 4, "kind": "io"}
		],
		"onboard": {
			"sdCsPad": 10,
			"speakerPad": 7
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "board.json"), []byte(customJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded := LoadCustomBoards(dir)
	if len(loaded) != 1 || loaded[0] != "my-custom-esp32-board" {
		t.Fatalf("expected custom board loaded, got %v", loaded)
	}
	bd := BoardByID("my-custom-esp32-board")
	if !bd.Custom || bd.Family != "esp" || bd.SVG == "" {
		t.Fatalf("unexpected custom board def: %+v", bd)
	}
	bench := NewBench(DefaultDiagram("my-custom-esp32-board"))
	if bench.SDCardCSPad() != 10 || bench.Onboard.SpeakerPad != 7 {
		t.Fatalf("expected custom board onboard SD=10 & speaker=7, got sd=%d spk=%d", bench.SDCardCSPad(), bench.Onboard.SpeakerPad)
	}
}

func TestAllBoardsAndPartsSVGParseCleanly(t *testing.T) {
	for _, b := range BoardCatalog() {
		if strings.Contains(b.SVG, "{{") || strings.Contains(b.SVG, "<image") {
			t.Errorf("board %s SVG has unexpanded template or <image> placeholder", b.ID)
		}
		if BoardSVG(b) == nil {
			t.Errorf("BoardSVG(%s) returned nil", b.ID)
		}
	}

	// Spot-check composited fixed onboard parts on all-in-one boards
	cyd := BoardByID("esp32cyd")
	for _, needle := range []string{"#17191c", "#b88b35", "#c97a3a", ">SD<"} {
		if !strings.Contains(cyd.SVG, needle) {
			t.Errorf("esp32cyd SVG missing composited fixed onboard element %q", needle)
		}
	}
	if !strings.Contains(BoardByID("esp32cam").SVG, "#172554") {
		t.Errorf("esp32cam SVG missing composited OV2640 camera lens")
	}
	if len(BoardByID("m5stack-cardputer").SVG) < 10000 {
		t.Errorf("m5stack-cardputer SVG missing composited 56-key keyboard")
	}

	for _, p := range PartCatalog() {
		if strings.Contains(p.SVG, "{{") || strings.Contains(p.SVG, "<image") {
			t.Errorf("part %s SVG has unexpanded template or <image> placeholder", p.Type)
		}
		if PartSVG(p.Type, "") == nil {
			t.Errorf("PartSVG(%s) returned nil", p.Type)
		}
	}
}

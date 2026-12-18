package sim

import "testing"

func TestResolvePlatformIOBoardCompatibilityGroups(t *testing.T) {
	// 1. ESP32-S3 project must ONLY return ESP32-S3-compatible boards
	s3 := ResolvePlatformIOBoard("esp32-s3-devkitc-1")
	if !s3.Supported || s3.DefaultBoardID != "esp32s3" {
		t.Fatalf("expected supported esp32s3, got %+v", s3)
	}
	wantS3 := map[string]bool{
		"esp32s3":            true,
		"esp32s3cyd":         true,
		"xiao-esp32s3":       true,
		"xiao-esp32s3-sense": true,
		"nano-esp32":         true,
		"m5stack-cardputer":  true,
	}
	if len(s3.Boards) < len(wantS3) {
		t.Fatalf("expected at least %d ESP32-S3 boards, got %d", len(wantS3), len(s3.Boards))
	}
	for _, b := range s3.Boards {
		if b.Chip != "esp32s3" || b.Family != "esp" || b.Variant != 2 {
			t.Fatalf("incompatible board %q (%s/%d) leaked into ESP32-S3 list", b.ID, b.Chip, b.Variant)
		}
		delete(wantS3, b.ID)
	}
	if len(wantS3) != 0 {
		t.Fatalf("missing expected ESP32-S3 boards: %v", wantS3)
	}

	// 2. Classic ESP32 project must ONLY return classic ESP32 boards (esp32, esp32cyd, esp32cam, m5stack-core)
	esp := ResolvePlatformIOBoard("esp32dev")
	if !esp.Supported || esp.DefaultBoardID != "esp32" {
		t.Fatalf("expected supported esp32, got %+v", esp)
	}
	for _, b := range esp.Boards {
		if b.Chip != "esp32" || b.Variant != 0 {
			t.Fatalf("incompatible board %q leaked into classic ESP32 list", b.ID)
		}
	}

	// 3. SameMCU keeps variant boards intact (e.g. esp32s3 <-> m5stack-cardputer, esp32 <-> esp32cyd)
	if !BoardByID("m5stack-cardputer").SameMCU(BoardByID("esp32s3")) {
		t.Fatalf("expected m5stack-cardputer and esp32s3 to share SameMCU")
	}
	if !BoardByID("esp32cyd").SameMCU(BoardByID("esp32")) {
		t.Fatalf("expected esp32cyd and esp32 to share SameMCU")
	}
	if BoardByID("esp32s3").SameMCU(BoardByID("esp32")) {
		t.Fatalf("expected esp32s3 and esp32 NOT to share SameMCU")
	}

	// 4. Explicitly unsupported MCUs must return Supported=false (never fall back to uno/esp32)
	for _, bad := range []string{"nodemcuv2", "d1_mini", "esp32-s2-saola-1", "teensy41", "nucleo_f401re", "adafruit_feather_nrf52840"} {
		res := ResolvePlatformIOBoard(bad)
		if res.Supported {
			t.Fatalf("expected %q to be unsupported, got %+v", bad, res)
		}
		if res.Reason == "" {
			t.Fatalf("expected non-empty unsupported reason for %q", bad)
		}
	}

	// 5. LCDWIKI ES3C28P resolves to esp32s3cyd with FT6336G I2C capacitive touch + pinout reference
	es3 := ResolvePlatformIOBoard("es3c28p")
	if !es3.Supported || es3.DefaultBoardID != "esp32s3cyd" {
		t.Fatalf("expected es3c28p -> esp32s3cyd, got %+v", es3)
	}
	s3cyd := BoardByID("esp32s3cyd")
	hw := OnboardSpecForBoard(s3cyd)
	if hw.Display == nil || hw.Display.CSPad != 10 || hw.Display.DCPad != 46 || hw.Display.BLPad != 45 || hw.Display.TouchI2CAddr != 0x38 || hw.Display.TouchIRQ != 17 {
		t.Fatalf("unexpected esp32s3cyd display spec: %+v", hw.Display)
	}
	// Verify FT6336G I2C touch registers respond cleanly on 0x38
	var touch XPT2046
	touch.Touching = true
	touch.NormX = 0.5
	touch.NormY = 0.25
	if ack, ok := touch.FT6336HandleI2C(0x38, I2COpStart, 0x38<<1, 320, 240); !ok || ack != 1 {
		t.Fatalf("FT6336G I2C write start failed")
	}
	touch.FT6336HandleI2C(0x38, I2COpWrite, 0x02, 320, 240)
	touch.FT6336HandleI2C(0x38, I2COpStart, (0x38<<1)|1, 320, 240)
	tdStatus, _ := touch.FT6336HandleI2C(0x38, I2COpRead, 1, 320, 240)
	xh, _ := touch.FT6336HandleI2C(0x38, I2COpRead, 1, 320, 240)
	xl, _ := touch.FT6336HandleI2C(0x38, I2COpRead, 1, 320, 240)
	yh, _ := touch.FT6336HandleI2C(0x38, I2COpRead, 1, 320, 240)
	yl, _ := touch.FT6336HandleI2C(0x38, I2COpRead, 1, 320, 240)
	if tdStatus != 1 {
		t.Fatalf("expected FT6336G TD_STATUS=1, got %d", tdStatus)
	}
	gotX := ((xh & 0x0F) << 8) | xl
	gotY := ((yh & 0x0F) << 8) | yl
	if gotX != 160 || gotY != 60 {
		t.Fatalf("expected FT6336G (160,60), got (%d,%d)", gotX, gotY)
	}

	// 6. PinoutForBoard generates valid categorized pinouts for ALL 30 boards in catalog
	for _, b := range BoardCatalog() {
		p := PinoutForBoard(b)
		total := len(p.Left) + len(p.Right) + len(p.Top) + len(p.Bottom)
		if total != len(b.Pins) {
			t.Fatalf("board %s pinout total=%d != len(Pins)=%d", b.ID, total, len(b.Pins))
		}
	}
	espPinout := PinoutForBoard(BoardByID("esp32"))
	if len(espPinout.Warnings) == 0 {
		t.Fatalf("expected ESP32 flash/input-only warnings in pinout")
	}
	s3cydPinout := PinoutForBoard(s3cyd)
	if len(s3cydPinout.OnboardNotes) < 4 {
		t.Fatalf("expected LCDWIKI ES3C28P onboard peripheral notes, got %v", s3cydPinout.OnboardNotes)
	}
}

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
}

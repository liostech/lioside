package sim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateAndFixCircuitERC(t *testing.T) {
	d := &Diagram{
		Version: 1,
		Board:   "esp32",
		Parts: []*PartInstance{
			{ID: "led1", Type: "led", X: 100, Y: 100},
			{ID: "btn1", Type: "button", X: 200, Y: 100},
		},
		Wires: []Wire{
			// Typos + missing resistor on LED + shorted tactile button 1a/1b + reserved flash pin IO6
			{From: "board.GPIO6", To: "led1.+"},
			{From: "led1.-", To: "board.ground"},
			{From: "board.GPIO4", To: "btn1.1a"},
			{From: "btn1.1b", To: "board.GND"},
			// Duplicate wire
			{From: "board.GPIO4", To: "btn1.1a"},
		},
	}

	rep := ValidateAndFixCircuit(d, true)
	if len(rep.Fixed) < 4 {
		t.Fatalf("expected >=4 auto-fixes (aliases, duplicate, button short), got %v", rep.Fixed)
	}
	// Verify button 1b was moved to 2a
	found2a := false
	for _, w := range d.Wires {
		if w.From == "btn1.2a" || w.To == "btn1.2a" {
			found2a = true
		}
	}
	if !found2a {
		t.Fatalf("expected button short auto-fixed to btn1.2a, wires=%+v", d.Wires)
	}
	// Should still warn about LED missing series resistor and ESP32 SPI flash pin IO6
	joined := strings.Join(rep.Warnings, "\n")
	if !strings.Contains(joined, "resistor") {
		t.Fatalf("expected missing LED resistor warning, got %v", rep.Warnings)
	}
	if !strings.Contains(joined, "SPI Flash") {
		t.Fatalf("expected ESP32 SPI Flash warning on IO6, got %v", rep.Warnings)
	}
}

func TestValidateFirmwareCodePinAndWifiCheck(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "src"), 0o755)
	cpp := `#include <Arduino.h>
#include <WiFi.h>
constexpr int SERVO_PIN = 18;
void setup() {
  pinMode(5, OUTPUT);
  WiFi.begin("MyHomeSSID", "secret123");
}
void loop() { digitalWrite(5, HIGH); }
`
	_ = os.WriteFile(filepath.Join(dir, "src", "main.cpp"), []byte(cpp), 0o644)
	d := &Diagram{
		Version: 1,
		Board:   "esp32s3",
		Parts:   []*PartInstance{{ID: "led1", Type: "led"}},
		Wires:   []Wire{{From: "board.IO4", To: "led1.A"}},
	}

	rep := ValidateFirmwareCode(dir, d, "lioslab-wpa", "lioslab123")
	if rep.OK {
		t.Fatalf("expected pin mismatch + Wi-Fi warning, got OK")
	}
	joined := strings.Join(rep.Warnings, "\n")
	if !strings.Contains(joined, "pin 5") || !strings.Contains(joined, "pin 18") {
		t.Fatalf("expected GPIO 5 and constexpr pin 18 unwired warnings, got %v", rep.Warnings)
	}
	if !strings.Contains(joined, "MyHomeSSID") {
		t.Fatalf("expected Wi-Fi SSID mismatch warning, got %v", rep.Warnings)
	}
}

package lsp

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
	"github.com/liostech/lioside/internal/pio"
)

func TestPlatformIOINICompletions(t *testing.T) {
	ctx := INIContext{
		Boards:    pio.PopularBoards(),
		Platforms: pio.PopularPlatforms(),
		Libraries: pio.PopularLibraries(),
		Ports:     []string{"auto", "/dev/cu.usbserial-0001"},
	}

	// 1. Key completion inside [env:esp32]
	buf := editor.NewBuffer("[env:esp32]\nmon")
	_, items := CompletePlatformIOINI(buf, buf.Len(), ctx)
	foundMonitor := false
	for _, it := range items {
		if it.Label == "monitor_speed" {
			foundMonitor = true
		}
	}
	if !foundMonitor {
		t.Fatalf("expected monitor_speed key completion, got %d items", len(items))
	}

	// 2. Board value completion filtered by platform = espressif32
	buf2 := editor.NewBuffer("[env:esp32]\nplatform = espressif32\nboard = ")
	_, items2 := CompletePlatformIOINI(buf2, buf2.Len(), ctx)
	foundESP := false
	foundUno := false
	for _, it := range items2 {
		if it.Label == "esp32dev" {
			foundESP = true
		}
		if it.Label == "uno" {
			foundUno = true
		}
	}
	if !foundESP || foundUno {
		t.Fatalf("expected espressif32 boards only (esp32dev=%v, uno=%v)", foundESP, foundUno)
	}

	// 3. Port completion
	buf3 := editor.NewBuffer("[env:esp32]\nupload_port = ")
	_, items3 := CompletePlatformIOINI(buf3, buf3.Len(), ctx)
	if len(items3) != 1 || items3[0].Label != "/dev/cu.usbserial-0001" {
		t.Fatalf("expected detected port completion, got %+v", items3)
	}

	// 4. Indented multi-line build_flags completion
	buf4 := editor.NewBuffer("[env:esp32]\nbuild_flags =\n    -D")
	_, items4 := CompletePlatformIOINI(buf4, buf4.Len(), ctx)
	foundLVGL := false
	for _, it := range items4 {
		if it.Label == "-DLV_CONF_INCLUDE_SIMPLE" {
			foundLVGL = true
		}
	}
	if !foundLVGL {
		t.Fatalf("expected build_flags continuation completion, got %+v", items4)
	}
}

func TestPlatformIOINIHoverAndDiagnostics(t *testing.T) {
	ctx := INIContext{Boards: pio.PopularBoards(), Platforms: pio.PopularPlatforms()}
	src := "[env:esp32]\nplatform = espressif32\nboard = esp32-s3-devkitc-1\nmonitor_speed = 115200\n"
	buf := editor.NewBuffer(src)

	// Hover on board value
	boardOff := strings.Index(src, "esp32-s3-devkitc-1") + 4
	doc, _, _, ok := HoverPlatformIOINI(buf, boardOff, ctx)
	if !ok || !strings.Contains(doc, "ESP32S3") {
		t.Fatalf("expected ESP32S3 board hover, got ok=%v doc=%q", ok, doc)
	}

	// Hover on option key
	keyOff := strings.Index(src, "monitor_speed") + 2
	doc2, _, _, ok2 := HoverPlatformIOINI(buf, keyOff, ctx)
	if !ok2 || !strings.Contains(doc2, "UART baud rate") {
		t.Fatalf("expected monitor_speed key hover, got ok=%v doc=%q", ok2, doc2)
	}

	// Diagnostics: typo suggestion, invalid enum, and valid native env
	bad := `[env:demo]
platform = espressif32
board = esp32dev
moniter_speed = 115200
build_type = turbo

[env:desktop]
platform = native
`
	diags := DiagnosePlatformIOINI("/tmp/platformio.ini", bad)
	foundTypo := false
	foundEnum := false
	for _, d := range diags {
		if strings.Contains(d.Message, "did you mean 'monitor_speed'") {
			foundTypo = true
		}
		if strings.Contains(d.Message, "Unexpected value \"turbo\"") {
			foundEnum = true
		}
		if strings.Contains(d.Message, "[env:desktop]") {
			t.Fatalf("platform = native should not require board: %+v", d)
		}
	}
	if !foundTypo || !foundEnum {
		t.Fatalf("expected typo + enum diagnostics, got %+v", diags)
	}
}

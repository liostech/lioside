package ide

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestE2EFullIDEWorkflow drives the real lioside MyGo UI view end-to-end across welcome state,
// PIO installer modal, workspace open, editor, simulator layouts, board picker, pinout modal,
// command palette, AI assistant panel, and settings to catch panics, layout bugs, and UI freezes.
func TestE2EFullIDEWorkflow(t *testing.T) {
	a := NewApp()
	defer a.Shutdown()

	tester := ui.NewTester(a.View, 1280, 820)
	pump := func(step string, frames int) {
		t.Helper()
		for i := 0; i < frames; i++ {
			start := time.Now()
			tester.Frame()
			if elapsed := time.Since(start); elapsed > 2*time.Second {
				t.Fatalf("E2E step %q frame %d took %v (possible UI freeze)", step, i, elapsed)
			}
		}
	}

	// 1. Fresh launch (Welcome screen) + non-blocking PIO Installer modal lifecycle
	pump("welcome", 3)
	openStart := time.Now()
	a.OpenPIOInstaller()
	if elapsed := time.Since(openStart); elapsed > 200*time.Millisecond {
		t.Fatalf("OpenPIOInstaller blocked UI thread for %v (must run preflight asynchronously)", elapsed)
	}
	pump("pio-install-preflight", 2)

	// Simulate active PlatformIO installation with streaming logs & progress bar
	a.PIOInstall.Running = true
	a.PIOInstall.Progress = 0.45
	a.PIOInstall.Steps = [3]SetupStep{
		{Title: "Download official PlatformIO installer", Detail: "get-platformio.py", Status: StepDone},
		{Title: "Install isolated PlatformIO Core", Detail: "Installing packages…", Status: StepRunning},
		{Title: "Verify CLI & refresh IDE", Detail: "pio --version", Status: StepPending},
	}
	a.PIOInstall.Logs = []string{
		"Downloading get-platformio.py (10240 bytes)",
		"Creating virtual environment in ~/.platformio/penv",
		"Installing PlatformIO Core packages...",
	}
	pump("pio-install-running", 3)

	// Failed & Done states
	a.PIOInstall.Running = false
	a.PIOInstall.Failed = true
	a.PIOInstall.ErrMsg = "simulated network timeout"
	pump("pio-install-failed", 2)
	a.PIOInstall.Failed = false
	a.PIOInstall.Done = true
	pump("pio-install-done", 2)
	a.PIOInstall.Done = false
	a.PIOInstall.ModalOpen = false
	pump("pio-install-close", 2)

	// 1b. AI Agent Panel opened before any project shows the "Open or Create a Project First" gate
	a.ShowAgentPanel = true
	pump("agent-no-project-gate", 2)
	a.ShowAgentPanel = false

	// 2. Open a real ESP32-S3 workspace on disk
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	ini := "[env:esp32-s3-devkitc-1]\nplatform = espressif32\nboard = esp32-s3-devkitc-1\nframework = arduino\n"
	if err := os.WriteFile(filepath.Join(dir, "platformio.ini"), []byte(ini), 0o644); err != nil {
		t.Fatal(err)
	}
	mainCPP := "#include <Arduino.h>\nvoid setup() { Serial.begin(115200); }\nvoid loop() { delay(500); }\n"
	if err := os.WriteFile(filepath.Join(dir, "src", "main.cpp"), []byte(mainCPP), 0o644); err != nil {
		t.Fatal(err)
	}
	a.OpenProject(dir)
	pump("workspace-open", 3)

	if a.Sim == nil || a.Sim.Bench == nil || a.Sim.Bench.Board == nil {
		t.Fatalf("expected simulator bench initialized on OpenProject")
	}
	if a.Sim.Bench.Board.ID != "esp32s3" {
		t.Fatalf("expected esp32s3 board for esp32-s3-devkitc-1 workspace, got %s", a.Sim.Bench.Board.ID)
	}

	// 3. Switch simulator layouts (Dock -> Split -> Full -> Dock) & compatible board (esp32s3cyd)
	a.OpenSimulator()
	pump("sim-dock", 2)
	a.SwitchSimBoard("esp32s3cyd")
	if a.Sim.Bench.Board.ID != "esp32s3cyd" {
		t.Fatalf("expected compatible switch to esp32s3cyd, got %s", a.Sim.Bench.Board.ID)
	}
	a.SetSimLayout(SimLayoutSide)
	pump("sim-split", 2)
	a.SetSimLayout(SimLayoutFull)
	pump("sim-full", 2)
	a.SetSimLayout(SimLayoutDock)
	pump("sim-dock-return", 2)

	// 3b. Optional 3D Studio lazy lifecycle: 0 overhead in 2D, lazy start in 2D+3D / 3D, full teardown back to 2D
	if a.Sim.ViewMode != SimView2D || a.Sim.View3DServer != nil || a.Sim.View3DWebView != nil {
		t.Fatalf("expected default 2D mode with zero 3D server/webview allocated")
	}
	a.SetSimViewMode(SimViewSplit)
	if a.Sim.View3DServer == nil || a.Sim.View3DURL == "" {
		t.Fatalf("expected optional 3D localhost bridge started in SimViewSplit")
	}
	pump("sim-2d-3d-split", 2)
	a.SetSimViewMode(SimView3D)
	pump("sim-3d-full", 2)
	a.SetSimViewMode(SimView2D)
	if a.Sim.View3DServer != nil || a.Sim.View3DURL != "" {
		t.Fatalf("expected optional 3D bridge torn down when returning to SimView2D")
	}
	pump("sim-2d-return", 1)

	// 4. Open Board Picker + Pinout Reference Modal + filter capabilities
	a.Sim.BoardPickerOpen = true
	pump("board-picker", 2)
	a.Sim.BoardPickerOpen = false
	a.Sim.PinoutModalOpen = true
	for _, flt := range []string{"All", "I2C", "SPI", "Onboard"} {
		a.Sim.PinoutFilter = flt
		pump("pinout-"+flt, 1)
	}
	a.Sim.PinoutModalOpen = false

	// 5. Command Palette, Settings Modal, Lioslab Cloud Modals, and AI Agent Panel
	a.Palette.Open = true
	pump("command-palette", 2)
	a.Palette.Open = false
	a.SettingsOpen = true
	pump("settings-modal", 2)
	a.SettingsOpen = false
	a.ShowAgentPanel = true
	pump("agent-panel", 2)

	// 6. Lioslab Account, Share Project, and Store (Browse / Library / Publish) modals
	a.Cloud.AccountModalOpen = true
	pump("lioslab-account-modal", 2)
	a.Cloud.AccountModalOpen = false
	a.Cloud.ShareModalOpen = true
	pump("lioslab-share-modal", 2)
	a.Cloud.ShareModalOpen = false
	a.Cloud.StoreModalOpen = true
	for tab := 0; tab < 3; tab++ {
		a.Cloud.StoreTab = tab
		pump("lioslab-store-tab", 2)
	}
	a.Cloud.StoreModalOpen = false
}

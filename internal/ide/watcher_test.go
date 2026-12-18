package ide

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liostech/lioside/internal/sim"
)

func TestWorkspaceWatcherRefreshesTreeTabsSimAndINI(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(srcDir, "main.cpp")
	if err := os.WriteFile(mainPath, []byte("void setup() {}\nvoid loop() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	iniPath := filepath.Join(dir, "platformio.ini")
	if err := os.WriteFile(iniPath, []byte("[env:esp32dev]\nplatform = espressif32\nboard = esp32dev\nframework = arduino\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := NewApp()
	defer a.Shutdown()
	a.OpenProject(dir)
	// Stop background ticker so test deterministically exercises snapshot -> diff -> apply
	a.stopWorkspaceWatcher()

	prev := snapshotWorkspace(dir)

	// 1. External edit (AI / human) creates a new header, modifies main.cpp, adds a new env in platformio.ini,
	//    and writes a wired buzzer directly into lioslab.json.
	hdrPath := filepath.Join(srcDir, "buzzer.h")
	if err := os.WriteFile(hdrPath, []byte("#define BUZZER_PIN 4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	updatedMain := "#include \"buzzer.h\"\nvoid setup() { pinMode(BUZZER_PIN, OUTPUT); }\nvoid loop() {}\n"
	if err := os.WriteFile(mainPath, []byte(updatedMain), 0o644); err != nil {
		t.Fatal(err)
	}
	updatedINI := "[env:esp32dev]\nplatform = espressif32\nboard = esp32dev\nframework = arduino\n\n[env:esp32s3]\nplatform = espressif32\nboard = esp32-s3-devkitc-1\nframework = arduino\n"
	if err := os.WriteFile(iniPath, []byte(updatedINI), 0o644); err != nil {
		t.Fatal(err)
	}

	d := sim.DefaultDiagram("esp32")
	buz, ok := d.AddPart("buzzer")
	if !ok {
		t.Fatal("expected AddPart(buzzer) to succeed")
	}
	d.AddWire("board.IO4", buz.ID+".+", "#98c379")
	d.AddWire("board.GND", buz.ID+".-", "#6b7280")
	if err := sim.SaveDiagram(dir, d); err != nil {
		t.Fatal(err)
	}

	cur := snapshotWorkspace(dir)
	diff := diffSnapshots(dir, prev, cur)
	if !diff.treeChanged || !diff.iniChanged || !diff.diagramChanged {
		t.Fatalf("expected tree/ini/diagram changes detected, got %+v", diff)
	}

	a.applyWorkspaceChanges(dir, diff)

	// Verify open clean tab reloaded seamlessly
	tab := a.CurrentTab()
	if tab == nil || tab.Editor.Buffer.String() != updatedMain {
		t.Fatalf("expected main.cpp tab to reload cleanly, got %q", tab.Editor.Buffer.String())
	}
	if tab.Editor.Buffer.Modified() {
		t.Fatalf("expected reloaded tab to stay unmodified")
	}

	// Verify File Manager tree includes the new src/buzzer.h file
	foundHdr := false
	for _, n := range a.Files {
		if n.Name == "src" {
			for _, ch := range n.Kids {
				if ch.Name == "buzzer.h" {
					foundHdr = true
				}
			}
		}
	}
	if !foundHdr {
		t.Fatalf("expected File Manager tree to reflect newly created src/buzzer.h")
	}

	// Verify platformio.ini envs reloaded
	if len(a.EnvNames) != 2 {
		t.Fatalf("expected 2 envs after platformio.ini reload, got %v", a.EnvNames)
	}

	// Verify 2D Simulator diagram hot-reloaded with buzzer1 and wires
	hasBuzzer := false
	hasBuzzerWire := false
	a.Sim.Bench.WithReadLock(func() {
		for _, p := range a.Sim.Bench.Diagram.Parts {
			if p.ID == "buzzer1" {
				hasBuzzer = true
			}
		}
		for _, w := range a.Sim.Bench.Diagram.Wires {
			if w.From == "board.IO4" && w.To == "buzzer1.+" {
				hasBuzzerWire = true
			}
		}
	})
	if !hasBuzzer || !hasBuzzerWire {
		t.Fatalf("expected simulator to hot-reload buzzer1 & wiring, hasBuzzer=%v hasBuzzerWire=%v", hasBuzzer, hasBuzzerWire)
	}

	// 2. Verify dirty tab preserves user's unsaved local edits when disk changes externally
	tab.Editor.Buffer.Set("// unsaved local edit\n" + tab.Editor.Buffer.String())
	if !tab.Editor.Buffer.Modified() {
		t.Fatalf("expected buffer to be marked modified after local edit")
	}
	prev2 := snapshotWorkspace(dir)
	diskV3 := "// external v3 edit from AI\n" + updatedMain
	if err := os.WriteFile(mainPath, []byte(diskV3), 0o644); err != nil {
		t.Fatal(err)
	}
	cur2 := snapshotWorkspace(dir)
	a.applyWorkspaceChanges(dir, diffSnapshots(dir, prev2, cur2))

	if !strings.HasPrefix(tab.Editor.Buffer.String(), "// unsaved local edit\n") {
		t.Fatalf("expected unsaved local edits to be preserved, got %q", tab.Editor.Buffer.String())
	}
	if tab.Original.String() != diskV3 {
		t.Fatalf("expected tab.Original diff base to update to diskV3")
	}
}

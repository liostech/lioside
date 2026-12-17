package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveLoadAndRecentProjects(t *testing.T) {
	tmp := t.TempDir()
	projA := filepath.Join(tmp, "projA")
	projB := filepath.Join(tmp, "projB")
	_ = os.MkdirAll(projA, 0o755)
	_ = os.MkdirAll(projB, 0o755)

	cfgPath := filepath.Join(tmp, "state.json")
	st := DefaultState()
	st.EditorFont = "JetBrains Mono"
	st.EditorFontSize = 15
	st.TabSize = 2
	st.AddRecent(projA)
	st.AddRecent(projB)
	st.AddRecent(projA) // should move projA to front without duplicating

	if err := Save(cfgPath, st); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	loaded := Load(cfgPath)
	if loaded.EditorFont != "JetBrains Mono" || loaded.EditorFontSize != 15 || loaded.TabSize != 2 {
		t.Fatalf("unexpected font settings: %+v", loaded)
	}
	if len(loaded.RecentProjects) != 2 || loaded.RecentProjects[0] != projA || loaded.RecentProjects[1] != projB {
		t.Fatalf("unexpected recent projects: %+v", loaded.RecentProjects)
	}
}

func TestKeybindingsParseFormatAndPersist(t *testing.T) {
	mods, key, ok := ParseShortcut("Cmd+Shift+M")
	if !ok || mods == 0 {
		t.Fatalf("failed to parse Cmd+Shift+M: mods=%v key=%v ok=%v", mods, key, ok)
	}
	spec, ok := FormatShortcutSpec(mods, key)
	if !ok || spec != "Cmd+Shift+M" {
		t.Fatalf("expected round-trip Cmd+Shift+M, got %q ok=%v", spec, ok)
	}

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "state.json")
	st := DefaultState()
	st.SetShortcut("pio.build", "F5")
	if err := Save(cfgPath, st); err != nil {
		t.Fatal(err)
	}
	loaded := Load(cfgPath)
	if got := loaded.ShortcutSpec("pio.build"); got != "F5" {
		t.Fatalf("expected persisted F5 shortcut, got %q", got)
	}
	loaded.ResetShortcut("pio.build")
	if got := loaded.ShortcutSpec("pio.build"); got != "Cmd+B" {
		t.Fatalf("expected default Cmd+B after reset, got %q", got)
	}
}

func TestSimulatorAndDockStatePersistAndClamp(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "state.json")
	st := DefaultState()
	st.BottomTab = 4
	st.SimLayout = 1
	st.SimSplitWidth = 620
	st.SimZoom = 1.3
	st.SimSpeed = "2x"
	st.LastPort = "Simulator (Lioslab)"

	if err := Save(cfgPath, st); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	got := Load(cfgPath)
	if got.BottomTab != 4 || got.SimLayout != 1 || got.SimSplitWidth != 620 || got.SimZoom != 1.3 || got.SimSpeed != "2x" || got.LastPort != "Simulator (Lioslab)" {
		t.Fatalf("unexpected persisted simulator state: %+v", got)
	}

	// Out-of-range values clamp cleanly back to safe defaults
	got.SimLayout = 99
	got.SimZoom = 9.0
	got.SimSpeed = "invalid"
	got.Clamp()
	if got.SimLayout != 0 || got.SimZoom != 1.0 || got.SimSpeed != "1x" {
		t.Fatalf("Clamp failed on invalid simulator values: %+v", got)
	}
}

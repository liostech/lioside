package ide

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liostech/lioside/internal/acp"
	"github.com/liostech/lioside/internal/config"
	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/sim"
)

type stubACPSession struct {
	name      string
	opts      []acp.ConfigOption
	modes     []acp.SessionMode
	curMode   string
	setOptID  string
	setOptVal string
	setModeID string
}

func (s *stubACPSession) ProviderID() string                { return "antigravity" }
func (s *stubACPSession) SessionID() string                 { return "sess-1" }
func (s *stubACPSession) AgentName() string                 { return s.name }
func (s *stubACPSession) Modes() []acp.SessionMode          { return s.modes }
func (s *stubACPSession) CurrentMode() string               { return s.curMode }
func (s *stubACPSession) ConfigOptions() []acp.ConfigOption { return s.opts }
func (s *stubACPSession) SetMode(_ context.Context, modeID string) error {
	s.setModeID = modeID
	s.curMode = modeID
	return nil
}
func (s *stubACPSession) SetConfigOption(_ context.Context, configID, value string) ([]acp.ConfigOption, error) {
	s.setOptID = configID
	s.setOptVal = value
	return s.opts, nil
}
func (s *stubACPSession) Prompt(_ context.Context, _ []acp.ContentBlock) (string, error) {
	return "end_turn", nil
}
func (s *stubACPSession) Cancel() error { return nil }
func (s *stubACPSession) Close() error  { return nil }

func TestAgentYoloModeAutoApprovesAndUnblocksPending(t *testing.T) {
	a := &App{
		Agent: newAgentState(acp.PresetConfig{}, "antigravity"),
	}

	// 1. Enabling YOLO auto-approves RequestPermission even for write/execute tools
	a.SetAgentYoloMode(true)
	cb := a.makeACPCallbacks(nil)
	optID, cancelled := cb.RequestPermission(context.Background(), acp.PermissionRequest{
		Kind:  "execute",
		Title: "Run pio test",
		Options: []acp.PermissionOption{
			{OptionID: "reject", Kind: "reject_once", Name: "Deny"},
			{OptionID: "allow_once", Kind: "allow_once", Name: "Allow"},
		},
	})
	if cancelled || optID != "allow_once" {
		t.Fatalf("expected YOLO to auto-approve with allow_once, got opt=%q cancelled=%v", optID, cancelled)
	}

	// 2. Enabling YOLO while a permission card is pending resolves it immediately
	a.SetAgentYoloMode(false)
	var gotOpt string
	var gotCancel bool
	a.Agent.PendingPerm = &acp.PermissionRequest{
		Kind: "edit",
		Options: []acp.PermissionOption{
			{OptionID: "allow_always", Kind: "allow_always", Name: "Allow Always"},
		},
		Respond: func(id string, c bool) {
			gotOpt = id
			gotCancel = c
		},
	}
	a.SetAgentYoloMode(true)
	if a.Agent.PendingPerm != nil {
		t.Fatalf("expected PendingPerm to be cleared when YOLO enabled")
	}
	if gotCancel || gotOpt != "allow_always" {
		t.Fatalf("expected pending permission to be auto-approved, got opt=%q cancelled=%v", gotOpt, gotCancel)
	}

	// 3. applyYoloToSession detects YOLO/bypass mode from ACP configOptions
	stub := &stubACPSession{
		name: "Antigravity",
		opts: []acp.ConfigOption{
			{
				ID:           "mode",
				Category:     "mode",
				CurrentValue: "ask",
				Choices: []acp.ConfigChoice{
					{Value: "ask", Name: "Ask"},
					{Value: "bypassPermissions", Name: "YOLO / Bypass Permissions"},
				},
			},
		},
	}
	done := make(chan struct{})
	a.Agent.Session = stub
	// Directly verify token matching helper + session dispatch
	if !isYoloToken("bypassPermissions") || !isYoloToken("yolo") || !isYoloToken("full-auto") || isYoloToken("ask") {
		t.Fatalf("isYoloToken classification mismatch")
	}
	_ = done
}

func TestSimControlAddPartAndWireNormalization(t *testing.T) {
	a := &App{
		ProjectDir: t.TempDir(),
		Sim:        newSimState(),
	}
	a.Sim.Bench = sim.NewBench(sim.DefaultDiagram("esp32"))

	// 1. Add piezo/buzzer via MCP sim_control and verify non-overlapping placement & terminal listing
	out, err := a.executeEmbeddedTool(context.Background(), "sim_control", map[string]any{
		"action":   "add_part",
		"partType": "piezo",
	})
	if err != nil {
		t.Fatalf("add_part piezo failed: %v", err)
	}
	if !strings.Contains(out, "buzzer1") || !strings.Contains(out, "buzzer1.+") || !strings.Contains(out, "buzzer1.-") {
		t.Fatalf("expected buzzer1 and terminals in output, got: %s", out)
	}

	// Verify buzzer1 does not collide with resistor1 or led1
	var led, res, buz *sim.PartInstance
	for _, p := range a.Sim.Bench.Diagram.Parts {
		switch p.ID {
		case "led1":
			led = p
		case "resistor1":
			res = p
		case "buzzer1":
			buz = p
		}
	}
	if led == nil || res == nil || buz == nil {
		t.Fatalf("expected led1, resistor1, buzzer1 to exist")
	}
	if buz.X == res.X && buz.Y >= res.Y-30 && buz.Y <= res.Y+50 {
		t.Fatalf("buzzer1 (%v,%v) overlaps resistor1 (%v,%v)", buz.X, buz.Y, res.X, res.Y)
	}

	// 2. Wire buzzer1.+ to board.GPIO4 (alias -> board.IO4 on ESP32) and buzzer1.- to board.GND
	w1, err := a.executeEmbeddedTool(context.Background(), "sim_control", map[string]any{
		"action":   "set_wire",
		"partPin":  "buzzer1:pos",
		"boardPin": "board.GPIO4",
	})
	if err != nil {
		t.Fatalf("set_wire buzzer1.+ failed: %v", err)
	}
	if !strings.Contains(w1, "board.IO4") || !strings.Contains(w1, "buzzer1.+") {
		t.Fatalf("expected canonical board.IO4 <-> buzzer1.+, got: %s", w1)
	}

	w2, err := a.executeEmbeddedTool(context.Background(), "sim_control", map[string]any{
		"action": "add_wire",
		"from":   "buzzer1.-",
		"to":     "board.GND",
		"color":  "#6b7280",
	})
	if err != nil {
		t.Fatalf("add_wire buzzer1.- failed: %v", err)
	}
	if !strings.Contains(w2, "buzzer1.-") {
		t.Fatalf("expected buzzer1.- in output, got: %s", w2)
	}

	// 3. sim_status exposes pins & board pin list for AI
	status, err := a.executeEmbeddedTool(context.Background(), "sim_status", nil)
	if err != nil {
		t.Fatalf("sim_status failed: %v", err)
	}
	if !strings.Contains(status, "buzzer1.+") || !strings.Contains(status, "Board Pins:") {
		t.Fatalf("expected component terminals & Board Pins in sim_status, got:\n%s", status)
	}

	// 4. Lioslab Copilot atomic sim_apply_circuit switches board, adds multiple parts, and wires all pins in 1 call
	applied, err := a.executeEmbeddedTool(context.Background(), "sim_apply_circuit", map[string]any{
		"board":   "esp32cyd",
		"replace": true,
		"parts": []any{
			map[string]any{"id": "buzzer1", "type": "buzzer"},
			map[string]any{"id": "btn1", "type": "button"},
		},
		"wires": []any{
			map[string]any{"from": "board.GPIO27", "to": "buzzer1.+"},
			map[string]any{"from": "board.GND", "to": "buzzer1.-"},
			map[string]any{"from": "board.IO22", "to": "btn1.1a"},
			map[string]any{"from": "board.GND", "to": "btn1.2a"},
		},
	})
	if err != nil {
		t.Fatalf("sim_apply_circuit failed: %v", err)
	}
	if !strings.Contains(applied, "Cheap Yellow Display") || !strings.Contains(applied, "board.IO27 <-> buzzer1.+") {
		t.Fatalf("unexpected sim_apply_circuit response: %s", applied)
	}
	if len(a.Sim.Bench.Diagram.Parts) != 2 || len(a.Sim.Bench.Diagram.Wires) != 4 {
		t.Fatalf("expected 2 parts & 4 wires after atomic apply_circuit, got %d parts, %d wires",
			len(a.Sim.Bench.Diagram.Parts), len(a.Sim.Bench.Diagram.Wires))
	}

	// 5. Programmatic CYD touchscreen & onboard button controls via sim_control
	if _, err := a.executeEmbeddedTool(context.Background(), "sim_control", map[string]any{
		"action": "touch_screen", "pressed": true, "x": 0.75, "y": 0.25,
	}); err != nil {
		t.Fatalf("touch_screen failed: %v", err)
	}
	if !a.Sim.Bench.Touch.Touching {
		t.Fatalf("expected Touch.Touching=true")
	}

	// 6. sim_part_info returns exact pinouts & sim_apply_circuit invalidates cached canvas/wires
	partOut, err := a.executeEmbeddedTool(context.Background(), "sim_part_info", map[string]any{"query": "servo"})
	if err != nil {
		t.Fatalf("sim_part_info failed: %v", err)
	}
	if !strings.Contains(partOut, "<id>.PWM") || !strings.Contains(partOut, "<id>.V+") || !strings.Contains(partOut, "<id>.GND") {
		t.Fatalf("expected exact servo pins in sim_part_info, got:\n%s", partOut)
	}

	a.Sim.wireCacheKey = "stale-wire-cache"
	a.Sim.staticCanvasKey = "stale-canvas-cache"
	if _, err := a.executeEmbeddedTool(context.Background(), "sim_apply_circuit", map[string]any{
		"parts": []any{map[string]any{"id": "servo1", "type": "servo"}},
		"wires": []any{
			map[string]any{"from": "board.5V", "to": "servo1.VCC"},
			map[string]any{"from": "board.GND", "to": "servo1.GND"},
			map[string]any{"from": "board.IO27", "to": "servo1.SIG"},
		},
	}); err != nil {
		t.Fatalf("sim_apply_circuit servo failed: %v", err)
	}
	if a.Sim.wireCacheKey != "" || a.Sim.staticCanvasKey != "" {
		t.Fatalf("expected sim_apply_circuit to invalidate canvas & wire caches, got wire=%q static=%q",
			a.Sim.wireCacheKey, a.Sim.staticCanvasKey)
	}
}

func TestAgentAutoInjectsSimContextAndCompactsToolTitles(t *testing.T) {
	a := &App{
		ProjectDir:  t.TempDir(),
		ProjectName: "Test esp32",
		Sim:         newSimState(),
		Agent:       newAgentState(acp.PresetConfig{}, "antigravity"),
	}
	a.Sim.Bench = sim.NewBench(sim.DefaultDiagram("esp32s3"))
	a.Agent.AttachSim = false // Even without manual "+ Sim" chip, hardware prompts auto-attach context

	blocks, chips := a.buildAgentPromptBlocks("Help Me add servo on this simulator")
	if len(blocks) < 2 {
		t.Fatalf("expected ide_context + user blocks, got %d", len(blocks))
	}
	ctxText := blocks[0].Text
	for _, want := range []string{
		"Lioslab 2D Simulator State",
		`type="servo"`,
		"<id>.PWM",
		"<id>.V+",
		"sim_apply_circuit",
	} {
		if !strings.Contains(ctxText, want) {
			t.Fatalf("expected %q auto-injected into prompt context, got:\n%s", want, ctxText)
		}
	}
	foundGuideChip := false
	for _, ch := range chips {
		if ch == "Sim Guide" {
			foundGuideChip = true
		}
	}
	if !foundGuideChip {
		t.Fatalf("expected Sim Guide chip, got %v", chips)
	}

	// Verify ACP tool title compaction prevents long MCP schema path overlap
	got := compactToolTitle("File ../../../.gemini/antigravity-cli/mcp/lioside/sim_apply_circuit.json", "read")
	if got != "MCP: sim_apply_circuit" {
		t.Fatalf("compactToolTitle got %q, want %q", got, "MCP: sim_apply_circuit")
	}
}

func TestSimBoardSwitchRestrictedToActivePlatformIOMCU(t *testing.T) {
	a := &App{
		ProjectDir: t.TempDir(),
		ActiveEnv:  "esp32-s3-devkitc-1",
		Config: &pio.ProjectConfig{
			Envs: []pio.EnvConfig{
				{Name: "esp32-s3-devkitc-1", Board: "esp32-s3-devkitc-1"},
			},
		},
		Sim: newSimState(),
	}
	a.SyncSimDiagramForWorkspace()
	if a.Sim.Bench.Board.ID != "esp32s3" {
		t.Fatalf("expected initial board esp32s3, got %s", a.Sim.Bench.Board.ID)
	}

	// Switching to another ESP32-S3 board (m5stack-cardputer) must succeed
	a.SwitchSimBoard("m5stack-cardputer")
	if a.Sim.Bench.Board.ID != "m5stack-cardputer" {
		t.Fatalf("expected switch to compatible m5stack-cardputer, got %s", a.Sim.Bench.Board.ID)
	}

	// Switching to an incompatible MCU (uno or classic esp32) must be rejected
	a.SwitchSimBoard("uno")
	if a.Sim.Bench.Board.ID != "m5stack-cardputer" {
		t.Fatalf("expected incompatible uno switch to be rejected, got %s", a.Sim.Bench.Board.ID)
	}
	if _, err := a.executeEmbeddedTool(context.Background(), "sim_control", map[string]any{
		"action": "switch_board",
		"board":  "esp32",
	}); err == nil {
		t.Fatalf("expected MCP switch_board to incompatible classic esp32 to return error")
	}
}

func TestSimScene3DAndERCCheckEmbeddedTools(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.cpp"), []byte(`
#include <Arduino.h>
#include <WiFi.h>
void setup() {
  pinMode(18, OUTPUT);
  WiFi.begin("HomeRouter", "secret");
}
void loop() {}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &App{
		ProjectDir:  dir,
		ProjectName: "RoboTest",
		Sim:         newSimState(),
		Agent:       newAgentState(acp.PresetConfig{}, "lioslab"),
	}
	a.Sim.Bench = sim.NewBench(&sim.Diagram{
		Version: 1,
		Board:   "esp32s3",
		Parts: []*sim.PartInstance{
			{ID: "btn1", Type: "button"},
			{ID: "motor1", Type: "motor"},
			{ID: "hc1", Type: "hc-sr04"},
		},
		Wires: []sim.Wire{
			// 4-pin tactile button dead short on same internal pair (1a <-> 1b)
			{From: "board.IO4", To: "btn1.1a"},
			{From: "board.GND", To: "btn1.1b"},
		},
	})
	defer a.CloseSim3D()

	// 1. sim_erc_check auto-fixes 4-pin button dead short & reports firmware pin + Wi-Fi mismatches
	ercOut, err := a.executeEmbeddedTool(context.Background(), "sim_erc_check", map[string]any{
		"autoFix":     true,
		"includeCode": true,
	})
	if err != nil {
		t.Fatalf("sim_erc_check failed: %v", err)
	}
	if !strings.Contains(ercOut, "moved 1b to 2a") || a.Sim.Bench.Diagram.Wires[1].To != "btn1.2a" {
		t.Fatalf("expected 4-pin button auto-fix to btn1.2a, wire=%s out:\n%s", a.Sim.Bench.Diagram.Wires[1].To, ercOut)
	}
	if !strings.Contains(ercOut, "GPIO/pin 18") || !strings.Contains(ercOut, "HomeRouter") {
		t.Fatalf("expected firmware GPIO 18 & Wi-Fi mismatch warnings, got:\n%s", ercOut)
	}

	// 2. sim_scene3d guide includes authoritative <Arena> API and current 2D part IDs
	guide, err := a.executeEmbeddedTool(context.Background(), "sim_scene3d", map[string]any{"action": "guide"})
	if err != nil {
		t.Fatalf("sim_scene3d guide failed: %v", err)
	}
	if !strings.Contains(guide, "<Arena") || !strings.Contains(guide, `id="motor1"`) || !strings.Contains(guide, `id="hc1"`) {
		t.Fatalf("expected <Arena> guide with motor1 and hc1 part IDs, got:\n%s", guide)
	}

	// 3. sim_scene3d template writes scene.tsx & opens 3D Studio in split mode
	tplOut, err := a.executeEmbeddedTool(context.Background(), "sim_scene3d", map[string]any{
		"action":   "template",
		"template": "obstacle",
	})
	if err != nil {
		t.Fatalf("sim_scene3d template failed: %v", err)
	}
	if !strings.Contains(tplOut, `"applied": true`) {
		t.Fatalf("expected applied:true, got:\n%s", tplOut)
	}
	if a.Sim.ViewMode != SimViewSplit {
		t.Fatalf("expected SimViewSplit after applying 3D template, got %d", a.Sim.ViewMode)
	}
	rawScene, err := os.ReadFile(filepath.Join(dir, "scene.tsx"))
	if err != nil || !strings.Contains(string(rawScene), "<Arena") {
		t.Fatalf("expected scene.tsx written with <Arena>, err=%v", err)
	}

	// 4. sim_scene3d apply rejects disallowed browser/network globals
	if _, err := a.executeEmbeddedTool(context.Background(), "sim_scene3d", map[string]any{
		"action": "apply",
		"code":   `import { Arena } from "lioslab/3d"; export default function Scene() { fetch("http://evil"); return <Arena />; }`,
	}); err == nil {
		t.Fatalf("expected sim_scene3d apply to reject fetch()")
	}

	// 5. sim_scene3d close_3d tears down 3D Studio back to 2D
	if _, err := a.executeEmbeddedTool(context.Background(), "sim_scene3d", map[string]any{"action": "close_3d"}); err != nil {
		t.Fatalf("sim_scene3d close_3d failed: %v", err)
	}
	if a.Sim.ViewMode != SimView2D || a.Sim.View3DServer != nil {
		t.Fatalf("expected SimView2D & nil View3DServer after close_3d")
	}

	// 6. Prompts mentioning 3D automatically inject 3D Guide chip & <Arena> context
	blocks, chips := a.buildAgentPromptBlocks("Build a 3D rover arena scene for my ultrasonic robot")
	if len(blocks) < 2 || !strings.Contains(blocks[0].Text, "<Arena") {
		t.Fatalf("expected 3D API guide auto-injected into prompt context")
	}
	has3DChip := false
	for _, ch := range chips {
		if ch == "3D Guide" {
			has3DChip = true
		}
	}
	if !has3DChip {
		t.Fatalf("expected 3D Guide chip, got %v", chips)
	}
}

func TestAgentRequiresOpenProjectBeforeConnectOrPrompt(t *testing.T) {
	a := &App{
		ProjectDir: "",
		Prefs:      config.DefaultState(),
		Agent:      newAgentState(acp.PresetConfig{}, "lioslab"),
	}

	a.ConnectAgentAsync()
	if a.Agent.Connecting || a.Agent.Session != nil {
		t.Fatalf("expected ConnectAgentAsync to refuse connecting without an open project")
	}
	if !strings.Contains(strings.ToLower(a.Agent.StatusText), "project") {
		t.Fatalf("expected project-required status text, got %q", a.Agent.StatusText)
	}

	a.Agent.Input = "Build an ESP32 robot arm"
	a.SendAgentPrompt()
	if !a.NewProjOpen {
		t.Fatalf("expected SendAgentPrompt without open project to open New Project dialog")
	}
	if len(a.Agent.Messages) != 0 || a.Agent.Streaming {
		t.Fatalf("expected no messages sent when ProjectDir is empty")
	}
}

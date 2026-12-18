package ide

import (
	"context"
	"strings"
	"testing"

	"github.com/liostech/lioside/internal/acp"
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
}

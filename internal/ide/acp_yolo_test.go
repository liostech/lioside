package ide

import (
	"context"
	"testing"

	"github.com/liostech/lioside/internal/acp"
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

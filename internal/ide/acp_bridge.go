package ide

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui/markdown"

	"github.com/liostech/lioside/internal/acp"
	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/procutil"
	"github.com/liostech/lioside/internal/serial"
	"github.com/liostech/lioside/internal/sim"
	"github.com/liostech/lioside/internal/sim3d"
	"github.com/liostech/lioside/pkg/ext"
)

// AgentMessage represents one chat entry in the AI Assistant panel.
type AgentMessage struct {
	ID           string
	Role         string // "user", "assistant", "system", "error"
	Text         string
	Thought      string
	ShowThought  bool
	ToolCalls    []*acp.ToolCallState
	Plan         []acp.PlanEntry
	ContextChips []string
	CreatedAt    time.Time
}

// managedTerm backs ACP terminal/* requests safely inside the workspace.
type managedTerm struct {
	id     string
	cmd    *exec.Cmd
	mu     sync.Mutex
	buf    bytes.Buffer
	limit  int
	trunc  bool
	done   chan struct{}
	exitSt *acp.TerminalExitStatus
}

// AgentState holds all UI & runtime state for the ACP / LiteLLM AI Assistant panel.
type AgentState struct {
	Providers       []acp.ProviderProfile
	ActiveID        string
	Session         acp.Session
	Connected       bool
	Connecting      bool
	Streaming       bool
	StatusText      string
	Messages        []*AgentMessage
	Input           string
	SettingsOpen    bool
	GatewayModels   []string
	FetchingModels  bool
	AutoAllowAlways bool

	// Embedded context chips attached to the next prompt
	AttachFile     bool
	AttachProblems bool
	AttachINI      bool
	AttachSerial   bool
	AttachSim      bool

	// Active permission prompt awaiting user click
	PendingPerm *acp.PermissionRequest

	// Live ACP session config options (Model, Thinking Level, Mode, etc.)
	ConfigOptions []acp.ConfigOption

	// Embedded loopback MCP server exposing PIO/Serial/Simulator tools to ACP agents
	MCPServer *acp.MCPServer

	// Shared MyGo Markdown renderer options (cached across frames for zero-flicker streaming)
	MarkdownOpts *markdown.Options

	// Managed ACP terminals
	termMu sync.Mutex
	terms  map[string]*managedTerm
	termN  int

	// Background auto-connect generation + completion signal
	connectGen  uint64
	connectDone chan struct{}
}

func newAgentState(prefs acp.PresetConfig, activeID string) *AgentState {
	providers := acp.DiscoverProviders(prefs)
	if activeID == "" {
		activeID = "lioslab"
	}
	return &AgentState{
		Providers:  providers,
		ActiveID:   activeID,
		StatusText: "Disconnected",
		AttachFile: true,
		terms:      make(map[string]*managedTerm),
	}
}

func (a *App) agentPresetConfig() acp.PresetConfig {
	liosBase := "https://lioslab.dev/api/ai/v1"
	liosTopUp := "https://lioslab.dev/pricing"
	if a.Cloud != nil && a.Cloud.Client != nil {
		liosBase = a.Cloud.Client.AIBaseURL()
		liosTopUp = a.Cloud.Client.TopUpURL()
	}
	return acp.PresetConfig{
		CustomCommand:        a.Prefs.CustomACPCommand,
		CustomArgs:           a.Prefs.CustomACPArgs,
		GatewayBaseURL:       a.Prefs.GatewayBaseURL,
		GatewayAPIKey:        a.Prefs.GatewayAPIKey,
		GatewayModel:         a.Prefs.GatewayModel,
		GatewayThinkingLevel: a.Prefs.GatewayThinkingLevel,
		GatewayTopUpURL:      a.Prefs.GatewayTopUpURL,
		LioslabBaseURL:       liosBase,
		LioslabToken:         a.Prefs.LioslabToken,
		LioslabModel:         a.Prefs.LioslabAIModel,
		LioslabTopUpURL:      liosTopUp,
	}
}

// RefreshAgentProviders re-scans PATH for Antigravity, Claude Code, Codex, Custom ACP, and LiteLLM config.
func (a *App) RefreshAgentProviders() {
	a.Agent.Providers = acp.DiscoverProviders(a.agentPresetConfig())
	if a.Agent.ActiveID == "" {
		a.Agent.ActiveID = a.Prefs.ActiveAgentID
	}
}

// ToggleAgentPanel opens or closes the right-side Zed-style AI Assistant panel.
func (a *App) ToggleAgentPanel() {
	a.ShowAgentPanel = !a.ShowAgentPanel
	a.Prefs.ShowAgentPanel = a.ShowAgentPanel
	if a.ShowAgentPanel {
		a.RefreshAgentProviders()
		a.ConnectAgentAsync()
	}
	a.SaveAppState()
}

// SelectAgentProvider switches the active AI backend, resets the current session,
// and immediately connects in the background so ACP Model / Thinking options populate right away.
func (a *App) SelectAgentProvider(id string) {
	if id == a.Agent.ActiveID && (a.Agent.Session != nil || a.Agent.Connecting) {
		return
	}
	a.DisconnectAgent()
	a.Agent.ActiveID = id
	a.Prefs.ActiveAgentID = id
	a.Agent.AutoAllowAlways = false
	a.RefreshAgentProviders()
	a.SaveAppState()
	if a.ShowAgentPanel {
		a.ConnectAgentAsync()
	}
}

// DisconnectAgent closes any running ACP process or LiteLLM session.
func (a *App) DisconnectAgent() {
	a.Agent.connectGen++
	if a.Agent.connectDone != nil {
		select {
		case <-a.Agent.connectDone:
		default:
			close(a.Agent.connectDone)
		}
		a.Agent.connectDone = nil
	}
	if a.Agent.Session != nil {
		_ = a.Agent.Session.Close()
		a.Agent.Session = nil
	}
	if a.Agent.MCPServer != nil {
		_ = a.Agent.MCPServer.Close()
		a.Agent.MCPServer = nil
	}
	a.Agent.Connected = false
	a.Agent.Connecting = false
	a.Agent.Streaming = false
	a.Agent.PendingPerm = nil
	a.Agent.ConfigOptions = nil
	a.Agent.StatusText = "Disconnected"
	a.releaseAllAgentTerminals()
}

// SetAgentYoloMode enables or disables YOLO auto-approval for ACP tool calls, edits, and shell commands.
func (a *App) SetAgentYoloMode(enabled bool) {
	a.Prefs.AgentYoloMode = enabled
	a.SaveAppState()
	if enabled {
		// Unblock any permission card currently waiting on the user.
		if a.Agent.PendingPerm != nil && a.Agent.PendingPerm.Respond != nil {
			optID := pickAllowOption(a.Agent.PendingPerm.Options)
			respond := a.Agent.PendingPerm.Respond
			a.Agent.PendingPerm = nil
			respond(optID, false)
		}
		if a.Agent.Session != nil {
			a.applyYoloToSession(a.Agent.Session)
		}
	}
}

// ToggleAgentYoloMode flips YOLO mode on or off.
func (a *App) ToggleAgentYoloMode() {
	a.SetAgentYoloMode(!a.Prefs.AgentYoloMode)
}

func isYoloToken(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.Contains(s, "yolo") ||
		strings.Contains(s, "bypass") ||
		strings.Contains(s, "full-auto") ||
		strings.Contains(s, "full_auto") ||
		strings.Contains(s, "dontask") ||
		strings.Contains(s, "allow_all") ||
		s == "auto"
}

// applyYoloToSession requests a YOLO / bypass-permissions mode on the ACP agent if advertised.
func (a *App) applyYoloToSession(sess acp.Session) {
	if sess == nil {
		return
	}
	// 1. Check ACP v1 configOptions for a mode / approval / permission option
	for _, opt := range sess.ConfigOptions() {
		cat := strings.ToLower(opt.Category)
		id := strings.ToLower(opt.ID)
		name := strings.ToLower(opt.Name)
		if cat == "mode" || strings.Contains(id, "mode") || strings.Contains(id, "approval") || strings.Contains(id, "permission") || strings.Contains(name, "mode") {
			for _, ch := range opt.Choices {
				if isYoloToken(ch.Value) || isYoloToken(ch.Name) {
					if opt.CurrentValue != ch.Value {
						a.SetAgentConfigOption(opt.ID, ch.Value)
					}
					return
				}
			}
		}
	}
	// 2. Fallback to legacy ACP session modes list
	for _, m := range sess.Modes() {
		if isYoloToken(m.ID) || isYoloToken(m.Name) {
			if sess.CurrentMode() != m.ID {
				modeID := m.ID
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					defer cancel()
					_ = sess.SetMode(ctx, modeID)
				}()
			}
			return
		}
	}
}

// ConnectAgentAsync spawns and initializes the active ACP or LiteLLM session in the background
// so Model, Thinking Level, and Mode selectors are ready immediately when the panel opens.
func (a *App) ConnectAgentAsync() {
	if a.Agent == nil || a.Agent.Session != nil || a.Agent.Connecting {
		return
	}
	a.RefreshAgentProviders()
	profile := acp.FindProvider(a.Agent.Providers, a.Agent.ActiveID)
	if !profile.Available {
		a.Agent.StatusText = profile.StatusNote
		return
	}
	if strings.TrimSpace(a.ProjectDir) == "" {
		a.Agent.StatusText = "Open or create a project first"
		return
	}
	cwd := a.ProjectDir

	a.Agent.connectGen++
	gen := a.Agent.connectGen
	done := make(chan struct{})
	a.Agent.connectDone = done
	a.Agent.Connecting = true
	a.Agent.Connected = false
	a.Agent.StatusText = "Connecting to " + profile.Name + "…"

	go func() {
		defer func() {
			select {
			case <-done:
			default:
				close(done)
			}
		}()

		var (
			sess acp.Session
			err  error
		)
		callbacks := a.makeACPCallbacks(nil)
		if profile.Kind == acp.ProviderLiteLLM {
			gw, gerr := acp.StartGatewaySession(profile, callbacks)
			if gerr == nil && len(a.Agent.GatewayModels) > 0 {
				gw.SetAvailableModels(a.Agent.GatewayModels)
			}
			sess, err = gw, gerr
		} else {
			profile.MCPServers = a.ensureAgentMCPServer()
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			sess, err = acp.StartStdioSession(ctx, profile, cwd, callbacks)
			cancel()
		}

		if err != nil {
			a.updateUI(func() {
				if a.Agent.connectGen != gen {
					return
				}
				a.Agent.Connecting = false
				a.Agent.Connected = false
				a.Agent.StatusText = "Connect failed"
				a.appendOutput("[acp] auto-connect error: " + err.Error())
			})
			return
		}

		a.updateUI(func() {
			if a.Agent.connectGen != gen {
				// User switched provider or disconnected while connecting; discard cleanly.
				go func() { _ = sess.Close() }()
				return
			}
			a.Agent.Session = sess
			a.Agent.ConfigOptions = sess.ConfigOptions()
			a.Agent.Connecting = false
			a.Agent.Connected = true
			a.Agent.StatusText = "Ready · " + sess.AgentName()
			if a.Prefs.AgentYoloMode {
				a.applyYoloToSession(sess)
			}
		})
	}()
}

// SetAgentConfigOption updates an ACP v1 session config option (Model, Thinking Level, Mode) live.
func (a *App) SetAgentConfigOption(configID, value string) {
	if configID == "model" && a.Agent.ActiveID == "litellm" {
		a.Prefs.GatewayModel = value
		a.SaveAppState()
	}
	if configID == "thought_level" && a.Agent.ActiveID == "litellm" {
		a.Prefs.GatewayThinkingLevel = value
		a.SaveAppState()
	}
	if a.Agent.Session == nil {
		return
	}
	sess := a.Agent.Session
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		opts, err := sess.SetConfigOption(ctx, configID, value)
		a.updateUI(func() {
			if err != nil {
				a.queueToast("Config Update Failed", err.Error(), true)
				return
			}
			a.Agent.ConfigOptions = opts
		})
	}()
}

// ensureAgentMCPServer starts lioside's loopback MCP server so ACP agents get pio/serial/simulator tools.
func (a *App) ensureAgentMCPServer() []json.RawMessage {
	if a.Agent.MCPServer == nil {
		srv, err := acp.StartMCPServer(a.executeEmbeddedTool)
		if err != nil {
			return nil
		}
		a.Agent.MCPServer = srv
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return nil
	}
	raw, err := json.Marshal(acp.MCPServerStdio{
		Name:    "lioside",
		Command: exe,
		Args:    []string{"--mcp-bridge", a.Agent.MCPServer.URL()},
		Env:     []acp.EnvVar{},
	})
	if err != nil {
		return nil
	}
	return []json.RawMessage{raw}
}

// NewAgentThread clears the conversation and starts a fresh session.
func (a *App) NewAgentThread() {
	a.DisconnectAgent()
	a.Agent.Messages = nil
	a.Agent.AutoAllowAlways = false
	a.Agent.StatusText = "New thread ready"
	if a.ShowAgentPanel {
		a.ConnectAgentAsync()
	}
}

// CancelAgentTurn stops an in-flight streaming response.
func (a *App) CancelAgentTurn() {
	if a.Agent.PendingPerm != nil && a.Agent.PendingPerm.Respond != nil {
		a.Agent.PendingPerm.Respond("", true)
		a.Agent.PendingPerm = nil
	}
	if a.Agent.Session != nil {
		_ = a.Agent.Session.Cancel()
	}
	a.Agent.Streaming = false
	a.Agent.StatusText = "Cancelled"
	if cur := a.currentAgentReply(); cur != nil {
		finalizeMessageToolCalls(cur, "cancelled")
	}
}

func finalizeMessageToolCalls(msg *AgentMessage, finalStatus string) {
	if msg == nil {
		return
	}
	for _, tc := range msg.ToolCalls {
		if tc.Status == "" || tc.Status == "in_progress" || tc.Status == "pending" {
			tc.Status = finalStatus
		}
	}
}

// FetchGatewayModelsAsync queries GET /v1/models on the configured LiteLLM / OpenAI-compatible gateway.
func (a *App) FetchGatewayModelsAsync() {
	if a.Agent.FetchingModels {
		return
	}
	baseURL := strings.TrimSpace(a.Prefs.GatewayBaseURL)
	apiKey := strings.TrimSpace(a.Prefs.GatewayAPIKey)
	if baseURL == "" {
		a.queueToast("Gateway URL Missing", "Enter your LiteLLM / OpenAI Base URL first.", true)
		return
	}
	a.Agent.FetchingModels = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		models, err := acp.FetchGatewayModels(ctx, baseURL, apiKey)
		a.updateUI(func() {
			a.Agent.FetchingModels = false
			if err != nil {
				a.queueToast("Fetch Models Failed", err.Error(), true)
				return
			}
			a.Agent.GatewayModels = models
			if len(models) > 0 && a.Prefs.GatewayModel == "" {
				a.Prefs.GatewayModel = models[0]
			}
			a.queueToast("Models Loaded", fmt.Sprintf("Loaded %d model(s) from gateway.", len(models)), false)
		})
	}()
}

// SendAgentPrompt builds embedded context blocks, ensures a live ACP/LiteLLM session, and streams the reply.
func (a *App) SendAgentPrompt() {
	if strings.TrimSpace(a.ProjectDir) == "" {
		a.NewProjOpen = true
		a.queueToast("Project Required", "Create or open an embedded project before using the AI Assistant.", true)
		return
	}
	promptText := strings.TrimSpace(a.Agent.Input)
	if promptText == "" || a.Agent.Streaming {
		return
	}
	a.Agent.Input = ""

	blocks, chips := a.buildAgentPromptBlocks(promptText)
	a.Agent.Messages = append(a.Agent.Messages, &AgentMessage{
		ID:           fmt.Sprintf("u-%d", time.Now().UnixNano()),
		Role:         "user",
		Text:         promptText,
		ContextChips: chips,
		CreatedAt:    time.Now(),
	})

	replyMsg := &AgentMessage{
		ID:        fmt.Sprintf("a-%d", time.Now().UnixNano()),
		Role:      "assistant",
		CreatedAt: time.Now(),
	}
	a.Agent.Messages = append(a.Agent.Messages, replyMsg)

	a.RefreshAgentProviders()
	profile := acp.FindProvider(a.Agent.Providers, a.Agent.ActiveID)
	cwd := a.ProjectDir

	waitConnect := a.Agent.connectDone
	wasConnecting := a.Agent.Connecting
	a.Agent.Streaming = true
	if a.Agent.Session == nil {
		a.Agent.Connecting = true
		a.Agent.StatusText = "Connecting to " + profile.Name + "…"
	} else {
		a.Agent.StatusText = "Thinking…"
	}

	go func() {
		if wasConnecting && waitConnect != nil {
			<-waitConnect
		}
		sess := a.Agent.Session
		if sess == nil {
			var err error
			callbacks := a.makeACPCallbacks(replyMsg)
			if profile.Kind == acp.ProviderLiteLLM {
				gw, gerr := acp.StartGatewaySession(profile, callbacks)
				if gerr == nil && len(a.Agent.GatewayModels) > 0 {
					gw.SetAvailableModels(a.Agent.GatewayModels)
				}
				sess, err = gw, gerr
			} else {
				profile.MCPServers = a.ensureAgentMCPServer()
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				sess, err = acp.StartStdioSession(ctx, profile, cwd, callbacks)
				cancel()
			}
			if err != nil {
				a.updateUI(func() {
					a.Agent.Connecting = false
					a.Agent.Streaming = false
					a.Agent.Connected = false
					a.Agent.StatusText = "Connection failed"
					replyMsg.Role = "error"
					replyMsg.Text = err.Error()
				})
				return
			}
			a.updateUI(func() {
				a.Agent.Session = sess
				a.Agent.ConfigOptions = sess.ConfigOptions()
				a.Agent.Connecting = false
				a.Agent.Connected = true
				a.Agent.StatusText = "Streaming · " + sess.AgentName()
				if a.Prefs.AgentYoloMode {
					a.applyYoloToSession(sess)
				}
			})
		} else {
			// Ensure callbacks point to the newest assistant message for this turn
			a.rebindAgentReply(replyMsg)
			a.updateUI(func() {
				a.Agent.Connecting = false
				a.Agent.StatusText = "Streaming · " + sess.AgentName()
			})
		}

		ctx := context.Background()
		reason, err := sess.Prompt(ctx, blocks)
		if a.Agent.ActiveID == "lioslab" {
			a.RefreshLioslabAccountAsync()
		}
		a.updateUI(func() {
			a.Agent.Streaming = false
			a.Agent.PendingPerm = nil
			if err != nil {
				finalizeMessageToolCalls(replyMsg, "failed")
				if replyMsg.Text == "" {
					replyMsg.Role = "error"
					replyMsg.Text = err.Error()
				} else {
					replyMsg.Text += "\n\n[Error: " + err.Error() + "]"
				}
				a.Agent.StatusText = "Error"
				return
			}
			if reason == "cancelled" {
				finalizeMessageToolCalls(replyMsg, "cancelled")
				a.Agent.StatusText = "Cancelled"
			} else {
				finalizeMessageToolCalls(replyMsg, "completed")
				a.Agent.StatusText = "Ready · " + sess.AgentName()
			}
		})
	}()
}

// activeReplyTarget lets the long-lived ACP StdioSession stream into whichever message is active for the current turn.
func (a *App) currentAgentReply() *AgentMessage {
	for i := len(a.Agent.Messages) - 1; i >= 0; i-- {
		if a.Agent.Messages[i].Role == "assistant" {
			return a.Agent.Messages[i]
		}
	}
	return nil
}

func (a *App) rebindAgentReply(_ *AgentMessage) {
	// Callbacks resolve currentAgentReply() dynamically on the UI thread.
}

func (a *App) makeACPCallbacks(_ *AgentMessage) acp.HostCallbacks {
	return acp.HostCallbacks{
		WorkspaceDir: func() string { return a.ProjectDir },
		OnUpdate: func(ev acp.UpdateEvent) {
			a.updateUI(func() {
				msg := a.currentAgentReply()
				if msg == nil {
					return
				}
				switch ev.Kind {
				case acp.UpdateTextChunk:
					msg.Text += ev.Text
				case acp.UpdateThoughtChunk:
					msg.Thought += ev.Text
				case acp.UpdatePlan:
					msg.Plan = ev.Plan
				case acp.UpdateToolCall:
					if ev.ToolCall != nil {
						upsertToolCall(msg, ev.ToolCall)
						if ev.ToolCall.Status == "completed" {
							a.triggerWorkspaceScan()
						}
					}
				case acp.UpdateConfigOptions:
					a.Agent.ConfigOptions = ev.ConfigOptions
				}
			})
		},
		OnStderr: func(line string) {
			if strings.TrimSpace(line) != "" {
				a.appendOutput("[acp] " + line)
			}
		},
		RequestPermission: func(ctx context.Context, req acp.PermissionRequest) (string, bool) {
			// YOLO Mode or "Allow Always" auto-approves every tool, file edit, and terminal request.
			if a.Prefs.AgentYoloMode || a.Agent.AutoAllowAlways {
				return pickAllowOption(req.Options), false
			}
			// Auto-approve read-only tools when enabled.
			if (req.Kind == "read" || req.Kind == "search") && a.Prefs.AgentAutoApproveRead {
				return pickAllowOption(req.Options), false
			}
			type permAns struct {
				optID     string
				cancelled bool
			}
			ansCh := make(chan permAns, 1)
			var once sync.Once
			req.Respond = func(optionID string, cancelled bool) {
				once.Do(func() {
					if !cancelled {
						for _, o := range req.Options {
							if o.OptionID == optionID && o.Kind == "allow_always" {
								a.Agent.AutoAllowAlways = true
							}
						}
					}
					ansCh <- permAns{optID: optionID, cancelled: cancelled}
				})
			}
			a.updateUI(func() {
				cp := req
				a.Agent.PendingPerm = &cp
				a.Agent.StatusText = "Awaiting approval…"
			})
			select {
			case ans := <-ansCh:
				a.updateUI(func() {
					a.Agent.PendingPerm = nil
					a.Agent.StatusText = "Streaming…"
				})
				return ans.optID, ans.cancelled
			case <-ctx.Done():
				a.updateUI(func() { a.Agent.PendingPerm = nil })
				return "", true
			}
		},
		ReadFile:         a.acpReadFile,
		WriteFile:        a.acpWriteFile,
		ListFiles:        a.acpListFiles,
		TerminalCreate:   a.acpTerminalCreate,
		TerminalOutput:   a.acpTerminalOutput,
		TerminalWait:     a.acpTerminalWait,
		TerminalKill:     a.acpTerminalKill,
		TerminalRelease:  a.acpTerminalRelease,
		CallEmbeddedTool: a.executeEmbeddedTool,
	}
}

// executeEmbeddedTool runs lioside's embedded IDE tools for both ACP (via MCP) and LiteLLM Gateway.
func (a *App) executeEmbeddedTool(ctx context.Context, name string, args map[string]any) (string, error) {
	strArg := func(k string) string {
		if v, ok := args[k]; ok && v != nil {
			return strings.TrimSpace(fmt.Sprint(v))
		}
		return ""
	}
	numArg := func(k string, def float64) float64 {
		if v, ok := args[k].(float64); ok {
			return v
		}
		return def
	}

	switch name {
	case "pio_build":
		if a.ProjectDir == "" {
			return "", errors.New("no PlatformIO workspace is open")
		}
		env := strArg("env")
		if env == "" {
			env = a.ActiveEnv
		}
		a.ensureLVGLIfNeeded(ctx, a.ProjectDir, env)
		cmdArgs := []string{"run"}
		if env != "" {
			cmdArgs = append(cmdArgs, "-e", env)
		}
		out, err := a.PIO.RunStreaming(ctx, a.ProjectDir, cmdArgs, func(ln string) {
			a.appendOutput(ln)
		})
		diags := pio.ParseCompilerDiagnostics(a.ProjectDir, out)
		a.updateUI(func() {
			a.PublishDiagnostics("compiler", "", nil)
			grouped := map[string][]ext.Diagnostic{}
			for _, d := range diags {
				grouped[d.File] = append(grouped[d.File], d)
			}
			for f, list := range grouped {
				a.PublishDiagnostics("compiler", f, list)
			}
		})
		metrics := pio.ParseBuildMetrics(out)
		var sb strings.Builder
		if err != nil {
			fmt.Fprintf(&sb, "BUILD FAILED: %v\n", err)
		} else {
			sb.WriteString("BUILD SUCCEEDED\n")
		}
		if metrics.HasRAM || metrics.HasFlash {
			fmt.Fprintf(&sb, "RAM: %d/%d bytes (%.1f%%) | Flash: %d/%d bytes (%.1f%%)\n",
				metrics.RAM.UsedBytes, metrics.RAM.MaxBytes, metrics.RAM.Percent,
				metrics.Flash.UsedBytes, metrics.Flash.MaxBytes, metrics.Flash.Percent)
		}
		if len(diags) > 0 {
			fmt.Fprintf(&sb, "Diagnostics (%d):\n", len(diags))
			for i, d := range diags {
				if i >= 20 {
					break
				}
				fmt.Fprintf(&sb, "- %s:%d:%d %s\n", shortRelPath(a.ProjectDir, d.File), d.Line+1, d.Col+1, d.Message)
			}
		}
		tail := out
		if len(tail) > 3000 {
			tail = tail[len(tail)-3000:]
		}
		sb.WriteString("\n--- Output ---\n" + tail)
		return sb.String(), nil

	case "pio_upload":
		if a.ProjectDir == "" {
			return "", errors.New("no PlatformIO workspace is open")
		}
		env := strArg("env")
		if env == "" {
			env = a.ActiveEnv
		}
		port := strArg("port")
		if port == "" {
			port = a.SelectedPort
		}
		cmdArgs := []string{"run", "-t", "upload"}
		if env != "" {
			cmdArgs = append(cmdArgs, "-e", env)
		}
		if port != "" && port != "auto" {
			cmdArgs = append(cmdArgs, "--upload-port", port)
		}
		out, err := a.PIO.RunStreaming(ctx, a.ProjectDir, cmdArgs, func(ln string) {
			a.appendOutput(ln)
		})
		if len(out) > 3000 {
			out = out[len(out)-3000:]
		}
		if err != nil {
			return fmt.Sprintf("UPLOAD FAILED: %v\n%s", err, out), nil
		}
		return "UPLOAD SUCCEEDED\n" + out, nil

	case "pio_test":
		if a.ProjectDir == "" {
			return "", errors.New("no PlatformIO workspace is open")
		}
		cmdArgs := []string{"test"}
		if a.ActiveEnv != "" {
			cmdArgs = append(cmdArgs, "-e", a.ActiveEnv)
		}
		if f := strArg("filter"); f != "" {
			cmdArgs = append(cmdArgs, "-f", f)
		}
		out, err := a.PIO.RunStreaming(ctx, a.ProjectDir, cmdArgs, func(ln string) {
			a.appendOutput(ln)
		})
		summary, _ := pio.ParseTestOutput(a.ProjectDir, out)
		a.updateUI(func() {
			a.TestSummary = summary
		})
		status := "PASSED"
		if err != nil || summary.Failed > 0 {
			status = "FAILED"
		}
		tail := out
		if len(tail) > 2500 {
			tail = tail[len(tail)-2500:]
		}
		return fmt.Sprintf("TESTS %s: %d passed, %d failed, %d ignored\n%s", status, summary.Passed, summary.Failed, summary.Ignored, tail), nil

	case "get_diagnostics":
		diags := a.AllDiagnostics()
		if len(diags) == 0 {
			return "No active diagnostics (0 errors, 0 warnings).", nil
		}
		var sb strings.Builder
		for i, d := range diags {
			if i >= 40 {
				break
			}
			fmt.Fprintf(&sb, "%s:%d:%d [%s] %s\n", shortRelPath(a.ProjectDir, d.File), d.Line+1, d.Col+1, d.Source, d.Message)
		}
		return sb.String(), nil

	case "serial_read":
		limit := int(numArg("limit", 50))
		if limit <= 0 {
			limit = 50
		}
		if len(a.SerialLines) == 0 {
			return "(Serial Monitor is empty)", nil
		}
		start := max(0, len(a.SerialLines)-limit)
		var lines []string
		for _, sl := range a.SerialLines[start:] {
			lines = append(lines, sl.Text)
		}
		return strings.Join(lines, "\n"), nil

	case "serial_send":
		txt := strArg("text")
		if txt == "" {
			return "", errors.New("text is required")
		}
		if a.SerialConnected {
			if err := a.Serial.Send(txt, "\n"); err != nil {
				return "", err
			}
			a.updateUI(func() {
				a.SerialLines = append(a.SerialLines, serial.Line{Timestamp: time.Now(), Text: "> " + txt, Direction: "tx"})
			})
			return "Sent to hardware serial: " + txt, nil
		}
		if a.Sim != nil && a.Sim.Bench != nil && a.Sim.Bench.Engine != nil {
			for _, b := range []byte(txt + "\n") {
				a.Sim.Bench.Engine.SendUartRX(ctx, 0, b)
			}
			a.updateUI(func() {
				a.SerialLines = append(a.SerialLines, serial.Line{Timestamp: time.Now(), Text: "[sim] > " + txt, Direction: "tx"})
			})
			return "Sent to simulated UART0: " + txt, nil
		}
		return "", errors.New("neither hardware Serial Monitor nor 2D Simulator is running")

	case "sim_status":
		if a.Sim == nil || a.Sim.Bench == nil {
			return "Simulator not initialized.", nil
		}
		var sb strings.Builder
		sb.WriteString(a.Sim.Bench.SummaryForAI(a.Sim.virtualTimeUs()))
		if a.Sim.Bench.Engine != nil {
			regs := sim.ReadRegisters(ctx, a.Sim.Bench.Engine, a.Sim.Bench.Board)
			if len(regs) > 0 {
				sb.WriteString("CPU Registers: ")
				for i, r := range regs {
					if i > 0 {
						sb.WriteString(", ")
					}
					fmt.Fprintf(&sb, "%s=0x%X", r.Name, r.Value)
				}
				sb.WriteByte('\n')
			}
		}
		return sb.String(), nil

	case "sim_part_info":
		return sim.FormatPartCatalogQuery(strArg("query")), nil

	case "sim_control":
		if a.Sim == nil || a.Sim.Bench == nil {
			return "", errors.New("simulator unavailable")
		}
		action := strings.ToLower(strArg("action"))
		switch action {
		case "start":
			a.updateUISync(ctx, func() {
				a.OpenSimulator()
				a.StartSimulation()
			})
			return "Started Lioslab 2D simulator.", nil
		case "pause":
			a.updateUISync(ctx, func() { a.PauseSimulation() })
			return "Paused simulator.", nil
		case "step":
			a.updateUISync(ctx, func() { a.StepSimulation() })
			return fmt.Sprintf("Stepped simulator to %.2f ms.", a.Sim.virtualTimeUs()/1000.0), nil
		case "rewind":
			a.updateUISync(ctx, func() { a.RewindSimulation() })
			return "Rewound simulator to previous snapshot.", nil
		case "reset":
			a.updateUISync(ctx, func() { a.ResetSimulation() })
			return "Reset simulated MCU.", nil
		case "switch_board":
			boardID := strArg("board")
			var boardName string
			var switchErr error
			a.updateUISync(ctx, func() {
				a.OpenSimulator()
				compat := a.simBoardCompat()
				if compat.PlatformIOBoard != "" && compat.Supported && compat.DefaultBoardID != "" {
					target := sim.BoardByID(boardID)
					ref := sim.BoardByID(compat.DefaultBoardID)
					if !target.SameMCU(ref) {
						var allowed []string
						for _, cb := range compat.Boards {
							allowed = append(allowed, cb.ID)
						}
						switchErr = fmt.Errorf("board %q (%s) is incompatible with active platformio.ini board %q (%s); compatible simulator boards: %s",
							target.ID, strings.ToUpper(target.Chip), compat.PlatformIOBoard, compat.ChipLabel, strings.Join(allowed, ", "))
						return
					}
				}
				a.SwitchSimBoard(boardID)
				if a.Sim.Bench.Board != nil {
					boardName = a.Sim.Bench.Board.Name
				}
				a.syncOpenSimDiagramTab()
				a.invalidateSimCanvas()
			})
			if switchErr != nil {
				return "", switchErr
			}
			if boardName == "" {
				boardName = sim.BoardByID(boardID).Name
			}
			return "Switched simulator board to " + boardName, nil
		case "add_part":
			pt := strArg("partType")
			var createdID, createdType, createdName string
			var pinNames []string
			a.updateUISync(ctx, func() {
				a.OpenSimulator()
				a.Sim.Bench.WithReadLock(func() {
					if inst, ok := a.Sim.Bench.Diagram.AddPart(pt); ok {
						createdID = inst.ID
						createdType = inst.Type
						createdName = inst.Label
						if spec, ok := sim.PartSpecByType(inst.Type); ok {
							for _, sp := range spec.Pins {
								pinNames = append(pinNames, inst.ID+"."+sp.Name)
							}
						}
						a.Sim.SelectedPart = inst.ID
						_ = sim.SaveDiagram(a.ProjectDir, a.Sim.Bench.Diagram)
					}
				})
				if createdID != "" {
					a.syncOpenSimDiagramTab()
					a.invalidateSimCanvas()
				}
			})
			if createdID == "" {
				return "", fmt.Errorf("unknown component type %q; valid types: %s", pt, strings.Join(sim.AllPartTypes(), ", "))
			}
			return fmt.Sprintf("Added component %s (%s, type=%s). Terminals: %s. Wire with sim_control action=set_wire (or add_wire).",
				createdID, createdName, createdType, strings.Join(pinNames, ", ")), nil
		case "remove_part":
			pid := strArg("partId")
			a.updateUISync(ctx, func() {
				a.RemoveSimComponent(pid)
				a.syncOpenSimDiagramTab()
				a.invalidateSimCanvas()
			})
			return "Removed component " + pid, nil
		case "set_wire", "add_wire":
			pp := strArg("partPin")
			if pp == "" {
				pp = strArg("from")
			}
			bp := strArg("boardPin")
			if bp == "" {
				bp = strArg("to")
			}
			col := strArg("color")
			var normPP, normBP string
			var wireErr error
			a.updateUISync(ctx, func() {
				a.Sim.Bench.WithReadLock(func() {
					d := a.Sim.Bench.Diagram
					b := a.Sim.Bench.Board
					normPP, wireErr = d.NormalizeTerminal(b, pp)
					if wireErr != nil {
						return
					}
					if strings.TrimSpace(bp) != "" {
						normBP, wireErr = d.NormalizeTerminal(b, bp)
						if wireErr != nil {
							return
						}
					}
					if action == "add_wire" {
						if normBP == "" {
							wireErr = errors.New("add_wire requires both from/partPin and to/boardPin")
							return
						}
						d.AddWire(normBP, normPP, col)
					} else {
						d.SetWire(normPP, normBP, col)
					}
					_ = sim.SaveDiagram(a.ProjectDir, d)
				})
				if wireErr == nil {
					a.syncOpenSimDiagramTab()
					a.invalidateSimCanvas()
				}
			})
			if wireErr != nil {
				return "", wireErr
			}
			if normBP == "" {
				return "Removed wire from " + normPP, nil
			}
			return fmt.Sprintf("Wired %s <-> %s.", normBP, normPP), nil
		case "toggle_button":
			pid := strArg("partId")
			a.updateUISync(ctx, func() {
				a.Sim.Bench.WithReadLock(func() {
					for _, p := range a.Sim.Bench.Diagram.Parts {
						if p.ID == pid {
							p.Pressed = !p.Pressed
						}
					}
				})
				a.invalidateSimCanvas()
			})
			return "Toggled " + pid, nil
		case "set_value":
			pid := strArg("partId")
			val := float32(numArg("value", 50))
			a.updateUISync(ctx, func() {
				a.Sim.Bench.WithReadLock(func() {
					for _, p := range a.Sim.Bench.Diagram.Parts {
						if p.ID == pid {
							p.Value = val
						}
					}
				})
				a.invalidateSimCanvas()
			})
			return fmt.Sprintf("Set %s value to %.1f.", pid, val), nil
		case "press_board_button":
			btnID := strArg("partId")
			if btnID == "" {
				btnID = "board-boot"
			}
			pressed := true
			if v, ok := args["pressed"].(bool); ok {
				pressed = v
			}
			a.updateUISync(ctx, func() {
				a.Sim.Bench.SetBoardButton(btnID, pressed)
				a.invalidateUI()
			})
			return fmt.Sprintf("Set onboard button %s pressed=%v.", btnID, pressed), nil
		case "touch_screen":
			pressed := true
			if v, ok := args["pressed"].(bool); ok {
				pressed = v
			}
			tx := float32(numArg("x", 0.5))
			ty := float32(numArg("y", 0.5))
			a.updateUISync(ctx, func() {
				a.Sim.Bench.SetTouch(pressed, tx, ty)
				a.invalidateUI()
			})
			return fmt.Sprintf("Set touchscreen touching=%v at (%.2f, %.2f).", pressed, tx, ty), nil
		default:
			return "", fmt.Errorf("unsupported sim_control action %q", action)
		}

	case "sim_apply_circuit":
		if a.Sim == nil || a.Sim.Bench == nil {
			return "", errors.New("simulator unavailable")
		}
		boardID := strArg("board")
		replace, _ := args["replace"].(bool)
		rawParts, _ := args["parts"].([]any)
		rawWires, _ := args["wires"].([]any)

		var applyErr error
		var addedParts []string
		var addedWires []string
		var boardName string
		var ercRep sim.ERCReport

		a.updateUISync(ctx, func() {
			a.OpenSimulator()
			if a.Sim.Running {
				a.PauseSimulation()
			}
			if boardID != "" && !strings.EqualFold(a.Sim.Bench.Board.ID, boardID) {
				sim.LoadCustomBoards(a.ProjectDir)
				compat := a.simBoardCompat()
				if compat.PlatformIOBoard != "" && compat.Supported && compat.DefaultBoardID != "" {
					target := sim.BoardByID(boardID)
					ref := sim.BoardByID(compat.DefaultBoardID)
					if !target.SameMCU(ref) {
						var allowed []string
						for _, cb := range compat.Boards {
							allowed = append(allowed, cb.ID)
						}
						applyErr = fmt.Errorf("board %q (%s) is incompatible with active platformio.ini board %q (%s); compatible simulator boards: %s",
							target.ID, strings.ToUpper(target.Chip), compat.PlatformIOBoard, compat.ChipLabel, strings.Join(allowed, ", "))
						return
					}
				}
				a.SwitchSimBoard(boardID)
			}
			b := a.Sim.Bench
			boardName = b.Board.Name

			b.WithReadLock(func() {
				d := b.Diagram
				if replace {
					d.Parts = nil
					d.Wires = nil
				}

				for _, item := range rawParts {
					pm, ok := item.(map[string]any)
					if !ok {
						continue
					}
					pt, _ := pm["type"].(string)
					if pt == "" {
						pt, _ = pm["partType"].(string)
					}
					reqID, _ := pm["id"].(string)
					spec, ok := sim.PartSpecByType(pt)
					if !ok {
						applyErr = fmt.Errorf("unknown component type %q; valid types: %s", pt, strings.Join(sim.AllPartTypes(), ", "))
						return
					}

					// Update existing part by ID or create a new non-overlapping part
					var inst *sim.PartInstance
					if reqID != "" {
						for _, existing := range d.Parts {
							if strings.EqualFold(existing.ID, reqID) {
								inst = existing
								break
							}
						}
					}
					if inst == nil {
						created, ok := d.AddPart(spec.Type)
						if !ok {
							applyErr = fmt.Errorf("failed to add component %q", pt)
							return
						}
						if reqID != "" {
							created.ID = reqID
						}
						inst = created
					}
					if xv, ok := pm["x"].(float64); ok {
						inst.X = float32(xv)
					}
					if yv, ok := pm["y"].(float64); ok {
						inst.Y = float32(yv)
					}
					if rv, ok := pm["rotate"].(float64); ok {
						inst.Rotate = int(rv)
					}
					if props, ok := pm["props"].(map[string]any); ok {
						if inst.Props == nil {
							inst.Props = map[string]string{}
						}
						for k, v := range props {
							inst.Props[k] = fmt.Sprint(v)
						}
					}
					var pinList []string
					for _, sp := range spec.Pins {
						pinList = append(pinList, inst.ID+"."+sp.Name)
					}
					addedParts = append(addedParts, fmt.Sprintf("%s(%s: %s)", inst.ID, inst.Type, strings.Join(pinList, ",")))
				}

				for _, item := range rawWires {
					wm, ok := item.(map[string]any)
					if !ok {
						continue
					}
					fromRaw, _ := wm["from"].(string)
					toRaw, _ := wm["to"].(string)
					col, _ := wm["color"].(string)
					normFrom, err := d.NormalizeTerminal(b.Board, fromRaw)
					if err != nil {
						applyErr = err
						return
					}
					normTo, err := d.NormalizeTerminal(b.Board, toRaw)
					if err != nil {
						applyErr = err
						return
					}
					d.AddWire(normFrom, normTo, col)
					addedWires = append(addedWires, normFrom+" <-> "+normTo)
				}

				ercRep = sim.ValidateAndFixCircuit(d, true)
				_ = sim.SaveDiagram(a.ProjectDir, d)
			})
			if applyErr == nil {
				a.syncOpenSimDiagramTab()
				a.invalidateSimCanvas()
				a.notifySim3DProjectChanged()
			}
		})

		if applyErr != nil {
			return "", applyErr
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Applied circuit on %s. Parts: [%s]. Wires: [%s]. Saved lioslab.json.",
			boardName, strings.Join(addedParts, "; "), strings.Join(addedWires, "; "))
		if len(ercRep.Fixed) > 0 {
			fmt.Fprintf(&sb, "\nERC Auto-Fixed (%d): %s", len(ercRep.Fixed), strings.Join(ercRep.Fixed, "; "))
		}
		if len(ercRep.Warnings) > 0 {
			fmt.Fprintf(&sb, "\nERC Warnings (%d):\n- %s", len(ercRep.Warnings), strings.Join(ercRep.Warnings, "\n- "))
		} else {
			sb.WriteString("\nERC Check: OK (0 warnings).")
		}
		return sb.String(), nil

	case "sim_erc_check":
		if a.Sim == nil || a.Sim.Bench == nil {
			return "", errors.New("simulator unavailable")
		}
		autoFix := true
		if v, ok := args["autoFix"].(bool); ok {
			autoFix = v
		}
		includeCode := true
		if v, ok := args["includeCode"].(bool); ok {
			includeCode = v
		}
		var ercRep sim.ERCReport
		var codeRep sim.CodeCheckReport
		var wifiSSID, wifiPass string
		if a.Sim.Bench.Net != nil {
			s := a.Sim.Bench.Net.Settings()
			wifiSSID = s.SSID
			wifiPass = s.Password
		}
		a.updateUISync(ctx, func() {
			b := a.Sim.Bench
			b.WithReadLock(func() {
				ercRep = sim.ValidateAndFixCircuit(b.Diagram, autoFix)
				if autoFix && len(ercRep.Fixed) > 0 && a.ProjectDir != "" {
					_ = sim.SaveDiagram(a.ProjectDir, b.Diagram)
				}
				if includeCode {
					codeRep = sim.ValidateFirmwareCode(a.ProjectDir, b.Diagram, wifiSSID, wifiPass)
				}
			})
			if autoFix && len(ercRep.Fixed) > 0 {
				a.syncOpenSimDiagramTab()
				a.invalidateSimCanvas()
				a.notifySim3DProjectChanged()
			}
		})
		res := map[string]any{
			"ok":         ercRep.OK && (!includeCode || codeRep.OK),
			"circuitERC": ercRep,
		}
		if includeCode {
			res["codeCheck"] = codeRep
		}
		raw, _ := json.MarshalIndent(res, "", "  ")
		return string(raw), nil

	case "sim_scene3d":
		if a.Sim == nil || a.Sim.Bench == nil {
			return "", errors.New("simulator unavailable")
		}
		action := strings.ToLower(strArg("action"))
		if action == "" {
			action = "get"
		}
		snap := a.Sim.Bench.Snapshot3D(false)
		switch action {
		case "guide":
			return sim3d.Scene3DAPIGuide(snap.Board, snap.Parts), nil

		case "get":
			a.loadProjectScene3DFromDisk()
			code := ""
			title := ""
			a.Sim.mu.Lock()
			if a.Sim.Scene3D != nil {
				code = a.Sim.Scene3D.Code
				title = a.Sim.Scene3D.Title
			}
			a.Sim.mu.Unlock()
			out, _ := json.MarshalIndent(map[string]any{
				"board":    snap.Board,
				"parts":    snap.Parts,
				"title":    title,
				"hasScene": strings.TrimSpace(code) != "",
				"code":     code,
			}, "", "  ")
			return string(out), nil

		case "template":
			tpl := strArg("template")
			if tpl == "" {
				tpl = "obstacle"
			}
			title := strArg("title")
			if title == "" {
				title = "3D " + tpl
			}
			code := sim3d.GenerateSceneTemplate(tpl, snap.Parts)
			ok, warns, errMsg := sim3d.ValidateSceneTSX(code)
			if !ok {
				return "", errors.New(errMsg)
			}
			a.updateUISync(ctx, func() {
				a.applyScene3DFromAgent(title, code)
			})
			res := map[string]any{
				"applied":  true,
				"template": tpl,
				"title":    title,
				"warnings": warns,
				"code":     code,
			}
			raw, _ := json.MarshalIndent(res, "", "  ")
			return string(raw), nil

		case "apply":
			code := strArg("code")
			if code == "" {
				return "", errors.New("code is required for sim_scene3d action='apply'")
			}
			ok, warns, errMsg := sim3d.ValidateSceneTSX(code)
			if !ok {
				return "", errors.New(errMsg)
			}
			title := strArg("title")
			if title == "" {
				title = a.ProjectName
			}
			a.updateUISync(ctx, func() {
				a.applyScene3DFromAgent(title, code)
			})
			res := map[string]any{
				"applied":  true,
				"title":    title,
				"warnings": warns,
				"path":     "scene.tsx",
			}
			raw, _ := json.MarshalIndent(res, "", "  ")
			return string(raw), nil

		case "open_3d":
			mode := strings.ToLower(strArg("mode"))
			a.updateUISync(ctx, func() {
				a.OpenSimulator()
				if mode == "3d" || mode == "full" {
					a.SetSimViewMode(SimView3D)
				} else {
					a.SetSimViewMode(SimViewSplit)
				}
			})
			return "Opened Optional 3D Studio.", nil

		case "close_3d":
			a.updateUISync(ctx, func() {
				a.SetSimViewMode(SimView2D)
			})
			return "Closed Optional 3D Studio (returned to 2D).", nil

		default:
			return "", fmt.Errorf("unsupported sim_scene3d action %q (use guide, get, template, apply, open_3d, close_3d)", action)
		}
	}
	return "", fmt.Errorf("unknown embedded tool: %s", name)
}

func (a *App) applyScene3DFromAgent(title, code string) {
	if a.Sim == nil {
		return
	}
	sc := sim3d.SceneData{Title: title, Code: code}
	a.Sim.mu.Lock()
	a.Sim.Scene3D = &sc
	a.Sim.mu.Unlock()
	if a.ProjectDir != "" {
		scenePath := filepath.Join(a.ProjectDir, "scene.tsx")
		_ = os.WriteFile(scenePath, []byte(code), 0o644)
		for _, tab := range a.Tabs {
			if tab != nil && filepath.Clean(tab.Path) == filepath.Clean(scenePath) && tab.Editor != nil && tab.Editor.Buffer != nil {
				if tab.Editor.Buffer.String() != code {
					tab.Editor.Buffer.Reset(code)
					tab.Editor.Buffer.MarkSaved()
					if tab.Original != nil {
						tab.Original.Reset(code)
					}
				}
				break
			}
		}
		a.ReloadWorkspace()
	}
	a.OpenSimulator()
	if a.Sim.ViewMode == SimView2D {
		a.SetSimViewMode(SimViewSplit)
	}
	a.notifySim3DProjectChanged()
}

func promptMentions3DScene(prompt string) bool {
	low := strings.ToLower(prompt)
	for _, kw := range []string{"3d", "scene.tsx", "arena", "rover", "robot arm", "line follower", "conveyor", "three.js", "3d studio"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func pickAllowOption(opts []acp.PermissionOption) string {
	for _, o := range opts {
		if o.Kind == "allow_once" || o.Kind == "allow_always" {
			return o.OptionID
		}
	}
	if len(opts) > 0 {
		return opts[0].OptionID
	}
	return "allow_once"
}

func upsertToolCall(msg *AgentMessage, incoming *acp.ToolCallState) {
	for _, existing := range msg.ToolCalls {
		if existing.ID == incoming.ID && incoming.ID != "" {
			if incoming.Title != "" {
				existing.Title = incoming.Title
			}
			if incoming.Kind != "" {
				existing.Kind = incoming.Kind
			}
			if incoming.Status != "" {
				existing.Status = incoming.Status
			}
			if incoming.Input != "" {
				existing.Input = incoming.Input
			}
			if incoming.Output != "" {
				existing.Output = incoming.Output
			}
			if incoming.Path != "" {
				existing.Path = incoming.Path
			}
			return
		}
	}
	cp := *incoming
	msg.ToolCalls = append(msg.ToolCalls, &cp)
}

func (a *App) buildAgentPromptBlocks(userText string) ([]acp.ContentBlock, []string) {
	var ctxParts []string
	var chips []string

	if a.ProjectDir != "" {
		header := fmt.Sprintf("Workspace: %s", a.ProjectName)
		if a.ActiveEnv != "" {
			header += fmt.Sprintf(" | Env: %s", a.ActiveEnv)
		}
		if a.SelectedPort != "" {
			header += fmt.Sprintf(" | Port: %s @ %s", a.SelectedPort, a.SelectedBaud)
		}
		ctxParts = append(ctxParts, header)
	}

	if a.Agent.AttachFile {
		if tab := a.CurrentTab(); tab != nil && tab.Editor != nil {
			content := tab.Editor.Buffer.String()
			if len(content) > 12000 {
				content = content[:12000] + "\n... (truncated)"
			}
			ctxParts = append(ctxParts, fmt.Sprintf("--- Active File: %s ---\n%s", tab.RelPath, content))
			chips = append(chips, tab.Name)
		}
	}

	if a.Agent.AttachINI && a.ProjectDir != "" {
		if raw, err := os.ReadFile(filepath.Join(a.ProjectDir, "platformio.ini")); err == nil {
			ctxParts = append(ctxParts, "--- platformio.ini ---\n"+string(raw))
			chips = append(chips, "platformio.ini")
		}
	}

	if a.Agent.AttachProblems {
		diags := a.AllDiagnostics()
		if len(diags) > 0 {
			var sb strings.Builder
			sb.WriteString("--- Current Diagnostics ---\n")
			limit := min(len(diags), 25)
			for i := 0; i < limit; i++ {
				d := diags[i]
				fmt.Fprintf(&sb, "- %s:%d:%d [%s] %s\n", shortRelPath(a.ProjectDir, d.File), d.Line+1, d.Col+1, d.Source, d.Message)
			}
			ctxParts = append(ctxParts, sb.String())
			chips = append(chips, fmt.Sprintf("Problems (%d)", len(diags)))
		}
	}

	if a.Agent.AttachSerial && len(a.SerialLines) > 0 {
		start := max(0, len(a.SerialLines)-40)
		var lines []string
		for _, sl := range a.SerialLines[start:] {
			lines = append(lines, sl.Text)
		}
		ctxParts = append(ctxParts, "--- Recent Serial Monitor Output ---\n"+strings.Join(lines, "\n"))
		chips = append(chips, "Serial Log")
	}

	if a.Sim != nil && a.Sim.Bench != nil && (a.Agent.AttachSim || sim.PromptMentionsHardware(userText) || promptMentions3DScene(userText)) {
		ctxParts = append(ctxParts, "--- Lioslab 2D Simulator State ---\n"+a.Sim.Bench.SummaryForAI(a.Sim.virtualTimeUs()))
		if partCtx := sim.FormatPartsContextForPrompt(userText, a.Sim.Bench.Diagram); partCtx != "" {
			ctxParts = append(ctxParts, partCtx)
		}
		ctxParts = append(ctxParts, sim.WiringSkillSummary())
		if promptMentions3DScene(userText) {
			snap3 := a.Sim.Bench.Snapshot3D(false)
			ctxParts = append(ctxParts, sim3d.Scene3DAPIGuide(snap3.Board, snap3.Parts))
			chips = append(chips, "3D Guide")
		}
		if a.Agent.AttachSim {
			chips = append(chips, "Sim State")
		} else {
			chips = append(chips, "Sim Guide")
		}
	}

	blocks := make([]acp.ContentBlock, 0, 2)
	if len(ctxParts) > 0 {
		blocks = append(blocks, acp.ContentBlock{
			Type: "text",
			Text: "<ide_context>\n" + strings.Join(ctxParts, "\n\n") + "\n</ide_context>",
		})
	}
	blocks = append(blocks, acp.ContentBlock{Type: "text", Text: userText})
	return blocks, chips
}

// --- Workspace FS & Terminal Bridge Implementations ---

func (a *App) resolveACPPath(rawPath string) (string, error) {
	if a.ProjectDir == "" {
		return "", errors.New("no workspace folder is open")
	}
	root := filepath.Clean(a.ProjectDir)
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return "", errors.New("empty path")
	}
	var target string
	if filepath.IsAbs(p) {
		target = filepath.Clean(p)
	} else {
		target = filepath.Clean(filepath.Join(root, filepath.FromSlash(p)))
	}
	if target != root && !strings.HasPrefix(target, root+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes workspace root", rawPath)
	}
	return target, nil
}

func (a *App) acpReadFile(rawPath string, line, limit int) (string, error) {
	target, err := a.resolveACPPath(rawPath)
	if err != nil {
		return "", err
	}
	// Prefer live open editor buffer content so unsaved edits are visible to the agent
	var text string
	foundOpen := false
	for _, tab := range a.Tabs {
		if tab.Path == target && tab.Editor != nil {
			text = tab.Editor.Buffer.String()
			foundOpen = true
			break
		}
	}
	if !foundOpen {
		raw, err := os.ReadFile(target)
		if err != nil {
			return "", err
		}
		text = string(raw)
	}
	if line > 0 || limit > 0 {
		lines := strings.Split(text, "\n")
		start := max(0, line-1)
		if start > len(lines) {
			return "", nil
		}
		end := len(lines)
		if limit > 0 && start+limit < end {
			end = start + limit
		}
		text = strings.Join(lines[start:end], "\n")
	}
	return text, nil
}

func (a *App) acpWriteFile(rawPath, content string) error {
	target, err := a.resolveACPPath(rawPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		return err
	}
	a.updateUI(func() {
		// Sync open tab buffer if open; otherwise refresh file tree
		updatedOpen := false
		for _, tab := range a.Tabs {
			if tab.Path == target && tab.Editor != nil {
				tab.Editor.Buffer.Reset(content)
				tab.Original.Reset(content)
				tab.Editor.Buffer.MarkSaved()
				a.runBufferDiagnostics(tab)
				updatedOpen = true
				break
			}
		}
		if !updatedOpen {
			a.expandAncestors(target)
			a.ReloadWorkspace()
			a.OpenFile(target)
		}
		base := filepath.Base(target)
		if strings.EqualFold(base, "lioslab.json") {
			a.reloadSimDiagramFromDisk()
			a.notifySim3DProjectChanged()
		} else if strings.EqualFold(base, "scene.tsx") {
			a.loadProjectScene3DFromDisk()
			a.notifySim3DProjectChanged()
		} else if strings.EqualFold(base, "board.json") {
			sim.LoadCustomBoards(a.ProjectDir)
			a.invalidateSimCanvas()
		}
		a.queueToast("Agent Updated File", shortRelPath(a.ProjectDir, target), false)
	})
	return nil
}

// invalidateSimCanvas drops routed wire & offscreen static canvas caches and schedules a repaint
// so AI/MCP or external edits to the 2D simulator ALWAYS appear immediately on screen.
func (a *App) invalidateSimCanvas() {
	if a.Sim != nil {
		a.Sim.wireCacheKey = ""
		a.Sim.cachedWires = nil
		a.Sim.staticCanvasKey = ""
		a.Sim.staticCanvas = nil
		if a.Sim.Bench != nil {
			a.Sim.Bench.MarkDirty()
		}
	}
	a.invalidateUI()
}

// syncOpenSimDiagramTab refreshes an open clean lioslab.json editor buffer right after MCP/UI saves it.
func (a *App) syncOpenSimDiagramTab() {
	if a.ProjectDir == "" {
		return
	}
	dPath := filepath.Clean(sim.DiagramPath(a.ProjectDir))
	raw, err := os.ReadFile(dPath)
	if err != nil {
		return
	}
	text := string(raw)
	for _, tab := range a.Tabs {
		if tab != nil && filepath.Clean(tab.Path) == dPath && tab.Editor != nil && tab.Editor.Buffer != nil {
			if tab.Editor.Buffer.String() != text {
				tab.Editor.Buffer.Reset(text)
				tab.Editor.Buffer.MarkSaved()
				if tab.Original != nil {
					tab.Original.Reset(text)
				}
			}
			break
		}
	}
}

// reloadSimDiagramFromDisk immediately parses <project>/lioslab.json and applies it to the live bench.
func (a *App) reloadSimDiagramFromDisk() {
	if a.ProjectDir == "" {
		return
	}
	raw, err := os.ReadFile(sim.DiagramPath(a.ProjectDir))
	if err != nil {
		return
	}
	var d sim.Diagram
	if json.Unmarshal(raw, &d) != nil || d.Board == "" {
		return
	}
	canon, _ := json.Marshal(&d)
	a.hotReloadSimDiagram(&d, canon)
}

func (a *App) acpListFiles() ([]string, error) {
	if a.ProjectDir == "" {
		return nil, errors.New("no workspace open")
	}
	nodes, err := pio.ScanWorkspaceFiles(a.ProjectDir)
	if err != nil {
		return nil, err
	}
	var out []string
	var walk func(list []*pio.FileNode)
	walk = func(list []*pio.FileNode) {
		for _, n := range list {
			if n.IsDir {
				walk(n.Kids)
			} else {
				out = append(out, n.Rel)
			}
		}
	}
	walk(nodes)
	return out, nil
}

func (a *App) acpTerminalCreate(params acp.TerminalCreateParams) (string, error) {
	cwd := a.ProjectDir
	if params.Cwd != "" {
		if resolved, err := a.resolveACPPath(params.Cwd); err == nil {
			cwd = resolved
		}
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	cmd := exec.Command(params.Command, params.Args...)
	procutil.HideWindow(cmd)
	cmd.Dir = cwd
	env := os.Environ()
	for _, kv := range params.Env {
		env = append(env, kv.Name+"="+kv.Value)
	}
	cmd.Env = env

	limit := 64 * 1024
	if params.OutputByteLimit != nil && *params.OutputByteLimit > 0 {
		limit = *params.OutputByteLimit
	}
	mt := &managedTerm{
		cmd:   cmd,
		limit: limit,
		done:  make(chan struct{}),
	}
	cmd.Stdout = mt
	cmd.Stderr = mt

	if err := cmd.Start(); err != nil {
		return "", err
	}

	a.Agent.termMu.Lock()
	a.Agent.termN++
	id := fmt.Sprintf("term-%d", a.Agent.termN)
	mt.id = id
	a.Agent.terms[id] = mt
	a.Agent.termMu.Unlock()

	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = 1
			}
		}
		mt.mu.Lock()
		mt.exitSt = &acp.TerminalExitStatus{ExitCode: &code}
		mt.mu.Unlock()
		close(mt.done)
	}()
	return id, nil
}

func (m *managedTerm) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.buf.Len()+len(p) <= m.limit {
		_, _ = m.buf.Write(p)
	} else {
		rem := m.limit - m.buf.Len()
		if rem > 0 {
			_, _ = m.buf.Write(p[:rem])
		}
		m.trunc = true
	}
	return len(p), nil
}

func (a *App) getAgentTerm(id string) (*managedTerm, error) {
	a.Agent.termMu.Lock()
	defer a.Agent.termMu.Unlock()
	t, ok := a.Agent.terms[id]
	if !ok {
		return nil, fmt.Errorf("unknown terminal %q", id)
	}
	return t, nil
}

func (a *App) acpTerminalOutput(id string) (acp.TerminalOutputResult, error) {
	t, err := a.getAgentTerm(id)
	if err != nil {
		return acp.TerminalOutputResult{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return acp.TerminalOutputResult{
		Output:     t.buf.String(),
		Truncated:  t.trunc,
		ExitStatus: t.exitSt,
	}, nil
}

func (a *App) acpTerminalWait(ctx context.Context, id string) (acp.TerminalExitStatus, error) {
	t, err := a.getAgentTerm(id)
	if err != nil {
		return acp.TerminalExitStatus{}, err
	}
	select {
	case <-t.done:
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.exitSt != nil {
			return *t.exitSt, nil
		}
		return acp.TerminalExitStatus{}, nil
	case <-ctx.Done():
		return acp.TerminalExitStatus{}, ctx.Err()
	}
}

func (a *App) acpTerminalKill(id string) error {
	t, err := a.getAgentTerm(id)
	if err != nil {
		return err
	}
	if t.cmd != nil && t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
	}
	return nil
}

func (a *App) acpTerminalRelease(id string) error {
	a.Agent.termMu.Lock()
	t, ok := a.Agent.terms[id]
	delete(a.Agent.terms, id)
	a.Agent.termMu.Unlock()
	if ok && t.cmd != nil && t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
	}
	return nil
}

func (a *App) releaseAllAgentTerminals() {
	a.Agent.termMu.Lock()
	terms := a.Agent.terms
	a.Agent.terms = make(map[string]*managedTerm)
	a.Agent.termMu.Unlock()
	for _, t := range terms {
		if t.cmd != nil && t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}
	}
}

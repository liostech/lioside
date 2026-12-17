package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// StdioSession implements Session over ACP v1 line-delimited JSON-RPC 2.0 on stdio.
type StdioSession struct {
	profile   ProviderProfile
	host      HostCallbacks
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	writeMu   sync.Mutex
	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[string]chan rpcMessage

	mu            sync.RWMutex
	agentName     string
	sessionID     string
	modes         []SessionMode
	currentMode   string
	configOptions []ConfigOption
	legacyModel   bool
	closed        bool
	doneCh        chan struct{}
}

// StartStdioSession spawns an ACP v1 agent process, negotiates capabilities, and opens a session.
func StartStdioSession(ctx context.Context, profile ProviderProfile, cwd string, host HostCallbacks) (*StdioSession, error) {
	if strings.TrimSpace(profile.Command) == "" {
		return nil, errors.New("ACP agent command is empty — configure it in Agent Settings")
	}
	cmd := exec.Command(profile.Command, profile.Args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	if len(profile.Env) > 0 {
		env := os.Environ()
		for k, v := range profile.Env {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("acp stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("acp stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ACP agent %q: %w", profile.Command, err)
	}

	s := &StdioSession{
		profile:   profile,
		host:      host,
		cmd:       cmd,
		stdin:     stdin,
		pending:   make(map[string]chan rpcMessage),
		agentName: profile.Name,
		doneCh:    make(chan struct{}),
	}

	go s.readLoop(stdout)
	go s.stderrLoop(stderr)

	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var initRes InitializeResult
	err = s.call(initCtx, "initialize", InitializeParams{
		ProtocolVersion: ProtocolVersion,
		ClientCapabilities: ClientCapabilities{
			FS: &FSCapabilities{
				ReadTextFile:  host.ReadFile != nil,
				WriteTextFile: host.WriteFile != nil,
			},
			Terminal: host.TerminalCreate != nil,
		},
		ClientInfo: ImplementationInfo{
			Name:    "lioside",
			Title:   "lioside",
			Version: "0.1.0",
		},
	}, &initRes)
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("acp initialize failed: %w", err)
	}
	if initRes.AgentInfo != nil {
		if initRes.AgentInfo.Title != "" {
			s.agentName = initRes.AgentInfo.Title
		} else if initRes.AgentInfo.Name != "" {
			s.agentName = initRes.AgentInfo.Name
		}
	}

	mcpServers := profile.MCPServers
	if mcpServers == nil {
		mcpServers = []json.RawMessage{}
	}
	var sessRes SessionNewResult
	err = s.call(initCtx, "session/new", SessionNewParams{
		Cwd:        cwd,
		MCPServers: mcpServers,
	}, &sessRes)
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("acp session/new failed: %w", err)
	}
	s.mu.Lock()
	s.sessionID = sessRes.SessionID
	if sessRes.Modes != nil {
		s.modes = sessRes.Modes.AvailableModes
		s.currentMode = sessRes.Modes.CurrentModeID
	}
	if len(sessRes.ConfigOptions) > 0 {
		for i := range sessRes.ConfigOptions {
			sessRes.ConfigOptions[i].HydrateChoices()
		}
		s.configOptions = sessRes.ConfigOptions
	} else if sessRes.Models != nil && len(sessRes.Models.AvailableModels) > 0 {
		// Adapt legacy ACP session/new `models` payload into a standard ConfigOption
		opt := ConfigOption{
			ID:           "model",
			Name:         "Model",
			Category:     "model",
			Type:         "select",
			CurrentValue: sessRes.Models.CurrentModelID,
		}
		for _, m := range sessRes.Models.AvailableModels {
			name := m.Name
			if name == "" {
				name = m.ModelID
			}
			opt.Choices = append(opt.Choices, ConfigChoice{Value: m.ModelID, Name: name, Description: m.Description})
		}
		s.configOptions = []ConfigOption{opt}
		s.legacyModel = true
	}
	s.mu.Unlock()
	return s, nil
}

func (s *StdioSession) ProviderID() string { return s.profile.ID }
func (s *StdioSession) AgentName() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.agentName
}
func (s *StdioSession) SessionID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessionID
}
func (s *StdioSession) Modes() []SessionMode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]SessionMode(nil), s.modes...)
}
func (s *StdioSession) CurrentMode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentMode
}

func (s *StdioSession) SetMode(ctx context.Context, modeID string) error {
	var ignored json.RawMessage
	if err := s.call(ctx, "session/set_mode", SessionSetModeParams{
		SessionID: s.SessionID(),
		ModeID:    modeID,
	}, &ignored); err != nil {
		return err
	}
	s.mu.Lock()
	s.currentMode = modeID
	s.mu.Unlock()
	return nil
}

func (s *StdioSession) ConfigOptions() []ConfigOption {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ConfigOption, len(s.configOptions))
	copy(out, s.configOptions)
	return out
}

func (s *StdioSession) SetConfigOption(ctx context.Context, configID, value string) ([]ConfigOption, error) {
	s.mu.RLock()
	useLegacy := s.legacyModel && configID == "model"
	s.mu.RUnlock()

	if useLegacy {
		var ignored json.RawMessage
		if err := s.call(ctx, "session/set_model", map[string]any{
			"sessionId": s.SessionID(),
			"modelId":   value,
		}, &ignored); err != nil {
			return s.ConfigOptions(), err
		}
		s.mu.Lock()
		for i := range s.configOptions {
			if s.configOptions[i].ID == "model" {
				s.configOptions[i].CurrentValue = value
			}
		}
		out := append([]ConfigOption(nil), s.configOptions...)
		s.mu.Unlock()
		return out, nil
	}

	var res SetConfigOptionResult
	if err := s.call(ctx, "session/set_config_option", SetConfigOptionParams{
		SessionID: s.SessionID(),
		ConfigID:  configID,
		Value:     value,
	}, &res); err != nil {
		return s.ConfigOptions(), err
	}
	for i := range res.ConfigOptions {
		res.ConfigOptions[i].HydrateChoices()
	}
	s.mu.Lock()
	if len(res.ConfigOptions) > 0 {
		s.configOptions = res.ConfigOptions
	} else {
		for i := range s.configOptions {
			if s.configOptions[i].ID == configID {
				s.configOptions[i].CurrentValue = value
			}
		}
	}
	out := append([]ConfigOption(nil), s.configOptions...)
	s.mu.Unlock()
	return out, nil
}

func (s *StdioSession) Prompt(ctx context.Context, blocks []ContentBlock) (string, error) {
	var res SessionPromptResult
	err := s.call(ctx, "session/prompt", SessionPromptParams{
		SessionID: s.SessionID(),
		Prompt:    blocks,
	}, &res)
	if err != nil {
		return "", err
	}
	return res.StopReason, nil
}

func (s *StdioSession) Cancel() error {
	return s.notify("session/cancel", SessionCancelParams{SessionID: s.SessionID()})
}

func (s *StdioSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	_ = s.stdin.Close()
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_, _ = s.cmd.Process.Wait()
	}
	return nil
}

func (s *StdioSession) writeJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.stdin.Write(raw)
	return err
}

func (s *StdioSession) notify(method string, params any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return s.writeJSON(rpcMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  p,
	})
}

func (s *StdioSession) call(ctx context.Context, method string, params any, out any) error {
	id := s.nextID.Add(1)
	idKey := fmt.Sprintf("%d", id)
	ch := make(chan rpcMessage, 1)

	s.pendingMu.Lock()
	s.pending[idKey] = ch
	s.pendingMu.Unlock()

	defer func() {
		s.pendingMu.Lock()
		delete(s.pending, idKey)
		s.pendingMu.Unlock()
	}()

	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if err := s.writeJSON(rpcMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(idKey),
		Method:  method,
		Params:  p,
	}); err != nil {
		return err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	case <-ctx.Done():
		_ = s.notify("$/cancel_request", map[string]any{"requestId": id})
		return ctx.Err()
	case <-s.doneCh:
		return errors.New("ACP agent process exited")
	}
}

func (s *StdioSession) stderrLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if s.host.OnStderr != nil {
			s.host.OnStderr(sc.Text())
		}
	}
}

func (s *StdioSession) readLoop(r io.Reader) {
	defer func() {
		close(s.doneCh)
		s.pendingMu.Lock()
		for k, ch := range s.pending {
			close(ch)
			delete(s.pending, k)
		}
		s.pendingMu.Unlock()
	}()

	reader := bufio.NewReaderSize(r, 128*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" && strings.HasPrefix(trimmed, "{") {
				var msg rpcMessage
				if jerr := json.Unmarshal([]byte(trimmed), &msg); jerr == nil {
					s.dispatchIncoming(msg)
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *StdioSession) dispatchIncoming(msg rpcMessage) {
	// Response to one of our outgoing requests
	if msg.Method == "" && len(msg.ID) > 0 {
		idKey := strings.Trim(string(msg.ID), `" `)
		s.pendingMu.Lock()
		ch, ok := s.pending[idKey]
		s.pendingMu.Unlock()
		if ok {
			select {
			case ch <- msg:
			default:
			}
		}
		return
	}

	// Notification from agent
	if len(msg.ID) == 0 {
		if msg.Method == "session/update" {
			s.handleSessionUpdate(msg.Params)
		}
		return
	}

	// Incoming request from agent requiring a response (handle asynchronously so UI stays unblocked)
	go s.handleAgentRequest(msg)
}

func (s *StdioSession) handleSessionUpdate(raw json.RawMessage) {
	if s.host.OnUpdate == nil {
		return
	}
	var params SessionUpdateParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	var env sessionUpdateEnvelope
	if err := json.Unmarshal(params.Update, &env); err != nil {
		return
	}

	switch env.SessionUpdate {
	case "agent_message_chunk":
		if env.Content != nil && env.Content.Text != "" {
			s.host.OnUpdate(UpdateEvent{Kind: UpdateTextChunk, Text: env.Content.Text})
		}
	case "agent_thought_chunk":
		if env.Content != nil && env.Content.Text != "" {
			s.host.OnUpdate(UpdateEvent{Kind: UpdateThoughtChunk, Text: env.Content.Text})
		}
	case "tool_call", "tool_call_update":
		tc := &ToolCallState{
			ID:     env.ToolCallID,
			Title:  env.Title,
			Kind:   env.Kind,
			Status: env.Status,
			Input:  compactJSON(env.RawInput),
			Output: compactJSON(env.RawOutput),
		}
		if len(env.Locations) > 0 {
			tc.Path = env.Locations[0].Path
		}
		s.host.OnUpdate(UpdateEvent{Kind: UpdateToolCall, ToolCall: tc})
	case "plan":
		s.host.OnUpdate(UpdateEvent{Kind: UpdatePlan, Plan: env.Entries})
	case "current_mode_update":
		s.mu.Lock()
		s.currentMode = env.CurrentModeID
		s.mu.Unlock()
		s.host.OnUpdate(UpdateEvent{Kind: UpdateMode, ModeID: env.CurrentModeID})
	case "config_option_update":
		for i := range env.ConfigOptions {
			env.ConfigOptions[i].HydrateChoices()
		}
		s.mu.Lock()
		s.configOptions = env.ConfigOptions
		s.mu.Unlock()
		s.host.OnUpdate(UpdateEvent{Kind: UpdateConfigOptions, ConfigOptions: env.ConfigOptions})
	}
}

func (s *StdioSession) handleAgentRequest(msg rpcMessage) {
	replyOK := func(res any) {
		raw, _ := json.Marshal(res)
		_ = s.writeJSON(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: raw})
	}
	replyErr := func(code int, text string) {
		_ = s.writeJSON(rpcMessage{
			JSONRPC: "2.0",
			ID:      msg.ID,
			Error:   &rpcError{Code: code, Message: text},
		})
	}

	switch msg.Method {
	case "session/request_permission":
		var p RequestPermissionParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			replyErr(-32602, err.Error())
			return
		}
		if s.host.RequestPermission == nil {
			replyOK(RequestPermissionResult{Outcome: PermissionOutcome{Outcome: "cancelled"}})
			return
		}
		title := p.ToolCall.Title
		if title == "" {
			title = "Approve agent action"
		}
		req := PermissionRequest{
			ID:        p.ToolCall.ToolCallID,
			Title:     title,
			Kind:      p.ToolCall.Kind,
			Detail:    compactJSON(p.ToolCall.RawInput),
			Options:   p.Options,
			CreatedAt: time.Now(),
		}
		optID, cancelled := s.host.RequestPermission(context.Background(), req)
		if cancelled || optID == "" {
			replyOK(RequestPermissionResult{Outcome: PermissionOutcome{Outcome: "cancelled"}})
			return
		}
		replyOK(RequestPermissionResult{Outcome: PermissionOutcome{Outcome: "selected", OptionID: optID}})

	case "fs/read_text_file":
		var p FSReadTextFileParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			replyErr(-32602, err.Error())
			return
		}
		if s.host.ReadFile == nil {
			replyErr(-32601, "fs/read_text_file not enabled")
			return
		}
		line, limit := 0, 0
		if p.Line != nil {
			line = *p.Line
		}
		if p.Limit != nil {
			limit = *p.Limit
		}
		content, err := s.host.ReadFile(p.Path, line, limit)
		if err != nil {
			replyErr(-32000, err.Error())
			return
		}
		replyOK(FSReadTextFileResult{Content: content})

	case "fs/write_text_file":
		var p FSWriteTextFileParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			replyErr(-32602, err.Error())
			return
		}
		if s.host.WriteFile == nil {
			replyErr(-32601, "fs/write_text_file not enabled")
			return
		}
		if err := s.host.WriteFile(p.Path, p.Content); err != nil {
			replyErr(-32000, err.Error())
			return
		}
		replyOK(map[string]any{})

	case "terminal/create":
		var p TerminalCreateParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			replyErr(-32602, err.Error())
			return
		}
		if s.host.TerminalCreate == nil {
			replyErr(-32601, "terminal/create not enabled")
			return
		}
		id, err := s.host.TerminalCreate(p)
		if err != nil {
			replyErr(-32000, err.Error())
			return
		}
		replyOK(TerminalCreateResult{TerminalID: id})

	case "terminal/output":
		var p TerminalIDParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			replyErr(-32602, err.Error())
			return
		}
		if s.host.TerminalOutput == nil {
			replyErr(-32601, "terminal/output not enabled")
			return
		}
		res, err := s.host.TerminalOutput(p.TerminalID)
		if err != nil {
			replyErr(-32000, err.Error())
			return
		}
		replyOK(res)

	case "terminal/wait_for_exit":
		var p TerminalIDParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			replyErr(-32602, err.Error())
			return
		}
		if s.host.TerminalWait == nil {
			replyErr(-32601, "terminal/wait_for_exit not enabled")
			return
		}
		st, err := s.host.TerminalWait(context.Background(), p.TerminalID)
		if err != nil {
			replyErr(-32000, err.Error())
			return
		}
		replyOK(st)

	case "terminal/kill":
		var p TerminalIDParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			replyErr(-32602, err.Error())
			return
		}
		if s.host.TerminalKill != nil {
			_ = s.host.TerminalKill(p.TerminalID)
		}
		replyOK(map[string]any{})

	case "terminal/release":
		var p TerminalIDParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			replyErr(-32602, err.Error())
			return
		}
		if s.host.TerminalRelease != nil {
			_ = s.host.TerminalRelease(p.TerminalID)
		}
		replyOK(map[string]any{})

	default:
		replyErr(-32601, "unsupported client method: "+msg.Method)
	}
}

func compactJSON(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}

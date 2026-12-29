package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// GatewaySession implements Session directly against any OpenAI-compatible / LiteLLM proxy
// with SSE streaming and an agentic tool-calling loop routed through HostCallbacks.
type GatewaySession struct {
	profile    ProviderProfile
	host       HostCallbacks
	httpClient *http.Client
	sessionID  string

	mu            sync.Mutex
	history       []gwMessage
	cancelFn      context.CancelFunc
	mode          string
	thinkingLevel string
	modelList     []string
	maxRounds     int
}

type gwMessage struct {
	Role       string       `json:"role"`
	Content    any          `json:"content,omitempty"`
	ToolCalls  []gwToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	Name       string       `json:"name,omitempty"`
}

type gwToolCall struct {
	Index    int            `json:"index,omitempty"`
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Function gwToolFunction `json:"function"`
}

type gwToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// StartGatewaySession creates an in-process LiteLLM / OpenAI-compatible agent session.
func StartGatewaySession(profile ProviderProfile, host HostCallbacks) (*GatewaySession, error) {
	if strings.TrimSpace(profile.BaseURL) == "" {
		return nil, errors.New("gateway Base URL is empty")
	}
	if strings.TrimSpace(profile.Model) == "" {
		profile.Model = "claude-sonnet-4"
	}
	thought := strings.TrimSpace(profile.ThinkingLevel)
	if thought == "" {
		thought = "medium"
	}
	sysPrompt := "You are the embedded firmware & robotics AI assistant inside lioside (a lightweight PlatformIO + Lioslab 2D/3D Simulator IDE). " +
		"Help the user write, build, simulate, debug, wire, and build 3D robotics worlds for C/C++/Arduino/ESP-IDF/PlatformIO firmware. " +
		"Use workspace tools (list_files, read_file, write_file, run_command) and embedded IDE tools (pio_build, pio_upload, pio_test, get_diagnostics, serial_read, serial_send, sim_status, sim_part_info, sim_apply_circuit, sim_erc_check, sim_scene3d, sim_control) directly whenever helpful. " +
		"When adding or modifying hardware on the simulator, ALWAYS check exact part types and pin names with sim_part_info (never guess pin names), use sim_apply_circuit to place components AND wire every required signal, power, and GND terminal together in one atomic step, update firmware to match the exact wired pins, and run sim_erc_check to verify zero electrical shorts or code-vs-wiring mismatches. " +
		"When the user asks for a 3D robot/world/arena/rover/arm scene, call sim_scene3d(action='guide') first to get the exact `lioslab/3d` JSX API and current 2D part IDs, then apply a valid `<Arena>` scene with sim_scene3d(action='apply') or sim_scene3d(action='template'). " +
		"Keep explanations concise and practical."

	return &GatewaySession{
		profile:       profile,
		host:          host,
		httpClient:    &http.Client{Timeout: 5 * time.Minute},
		sessionID:     fmt.Sprintf("gw-%d", time.Now().UnixNano()),
		mode:          "code",
		thinkingLevel: thought,
		modelList:     []string{profile.Model},
		maxRounds:     10,
		history: []gwMessage{
			{Role: "system", Content: sysPrompt},
		},
	}, nil
}

func (g *GatewaySession) ProviderID() string { return g.profile.ID }
func (g *GatewaySession) AgentName() string {
	if g.profile.ID == "lioslab" {
		return fmt.Sprintf("Lioslab AI (%s)", g.profile.Model)
	}
	return fmt.Sprintf("LiteLLM (%s)", g.profile.Model)
}
func (g *GatewaySession) SessionID() string { return g.sessionID }
func (g *GatewaySession) Modes() []SessionMode {
	return []SessionMode{
		{ID: "code", Name: "Code", Description: "Can read, edit files, and run commands (with approval)"},
		{ID: "ask", Name: "Ask", Description: "Read-only answers without editing files"},
	}
}
func (g *GatewaySession) CurrentMode() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.mode
}
func (g *GatewaySession) SetMode(_ context.Context, modeID string) error {
	g.mu.Lock()
	g.mode = modeID
	g.mu.Unlock()
	return nil
}

// SetAvailableModels updates the selectable model choices returned by ConfigOptions().
func (g *GatewaySession) SetAvailableModels(models []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	seen := map[string]bool{}
	out := make([]string, 0, len(models)+1)
	if g.profile.Model != "" {
		seen[g.profile.Model] = true
		out = append(out, g.profile.Model)
	}
	for _, m := range models {
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	g.modelList = out
}

func (g *GatewaySession) ConfigOptions() []ConfigOption {
	g.mu.Lock()
	defer g.mu.Unlock()
	modelChoices := make([]ConfigChoice, 0, len(g.modelList))
	for _, m := range g.modelList {
		modelChoices = append(modelChoices, ConfigChoice{Value: m, Name: m})
	}
	return []ConfigOption{
		{
			ID:           "model",
			Name:         "Model",
			Category:     "model",
			Type:         "select",
			CurrentValue: g.profile.Model,
			Choices:      modelChoices,
		},
		{
			ID:           "thought_level",
			Name:         "Thinking",
			Category:     "thought_level",
			Type:         "select",
			CurrentValue: g.thinkingLevel,
			Choices: []ConfigChoice{
				{Value: "off", Name: "Off"},
				{Value: "low", Name: "Low"},
				{Value: "medium", Name: "Medium"},
				{Value: "high", Name: "High"},
			},
		},
	}
}

func (g *GatewaySession) SetConfigOption(_ context.Context, configID, value string) ([]ConfigOption, error) {
	g.mu.Lock()
	switch configID {
	case "model":
		if value != "" {
			g.profile.Model = value
		}
	case "thought_level":
		if value != "" {
			g.thinkingLevel = value
		}
	}
	g.mu.Unlock()
	return g.ConfigOptions(), nil
}

func (g *GatewaySession) Cancel() error {
	g.mu.Lock()
	fn := g.cancelFn
	g.mu.Unlock()
	if fn != nil {
		fn()
	}
	return nil
}

func (g *GatewaySession) Close() error { return g.Cancel() }

func (g *GatewaySession) Prompt(ctx context.Context, blocks []ContentBlock) (string, error) {
	var sb strings.Builder
	for _, b := range blocks {
		if b.Text != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(b.Text)
		}
	}
	userText := strings.TrimSpace(sb.String())
	if userText == "" {
		return "end_turn", nil
	}

	turnCtx, cancel := context.WithCancel(ctx)
	g.mu.Lock()
	g.cancelFn = cancel
	g.history = append(g.history, gwMessage{Role: "user", Content: userText})
	mode := g.mode
	g.mu.Unlock()
	defer func() {
		cancel()
		g.mu.Lock()
		g.cancelFn = nil
		g.mu.Unlock()
	}()

	for round := 0; round < g.maxRounds; round++ {
		if turnCtx.Err() != nil {
			return "cancelled", turnCtx.Err()
		}
		assistantMsg, err := g.streamCompletion(turnCtx, mode)
		if err != nil {
			return "", err
		}
		g.mu.Lock()
		g.history = append(g.history, assistantMsg)
		g.mu.Unlock()

		if len(assistantMsg.ToolCalls) == 0 {
			return "end_turn", nil
		}

		// Execute requested tools and feed results back to the model
		for _, tc := range assistantMsg.ToolCalls {
			resultStr := g.executeTool(turnCtx, tc)
			g.mu.Lock()
			g.history = append(g.history, gwMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
				Content:    resultStr,
			})
			g.mu.Unlock()
		}
	}
	return "max_turns", nil
}

func (g *GatewaySession) streamCompletion(ctx context.Context, mode string) (gwMessage, error) {
	g.mu.Lock()
	msgs := append([]gwMessage(nil), g.history...)
	thought := g.thinkingLevel
	model := g.profile.Model
	g.mu.Unlock()

	payload := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   true,
	}
	if thought != "" && thought != "off" {
		payload["reasoning_effort"] = thought
	}
	if tools := g.toolDefs(mode); len(tools) > 0 {
		payload["tools"] = tools
	}

	rawBody, err := json.Marshal(payload)
	if err != nil {
		return gwMessage{}, err
	}

	endpoint := strings.TrimRight(g.profile.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return gwMessage{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if g.profile.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+g.profile.APIKey)
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return gwMessage{}, fmt.Errorf("gateway request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return gwMessage{}, fmt.Errorf("gateway HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var fullText strings.Builder
	toolMap := map[int]*gwToolCall{}
	var toolOrder []int

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string       `json:"content"`
					ReasoningContent string       `json:"reasoning_content"`
					ToolCalls        []gwToolCall `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta
		if delta.ReasoningContent != "" && g.host.OnUpdate != nil {
			g.host.OnUpdate(UpdateEvent{Kind: UpdateThoughtChunk, Text: delta.ReasoningContent})
		}
		if delta.Content != "" {
			fullText.WriteString(delta.Content)
			if g.host.OnUpdate != nil {
				g.host.OnUpdate(UpdateEvent{Kind: UpdateTextChunk, Text: delta.Content})
			}
		}
		for _, tc := range delta.ToolCalls {
			entry, ok := toolMap[tc.Index]
			if !ok {
				entry = &gwToolCall{Index: tc.Index, Type: "function"}
				toolMap[tc.Index] = entry
				toolOrder = append(toolOrder, tc.Index)
			}
			if tc.ID != "" {
				entry.ID = tc.ID
			}
			if tc.Function.Name != "" {
				entry.Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				entry.Function.Arguments += tc.Function.Arguments
			}
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return gwMessage{}, err
	}

	out := gwMessage{Role: "assistant"}
	if fullText.Len() > 0 {
		out.Content = fullText.String()
	}
	for _, idx := range toolOrder {
		tc := toolMap[idx]
		if tc.ID == "" {
			tc.ID = fmt.Sprintf("call_%d_%d", time.Now().UnixNano(), idx)
		}
		out.ToolCalls = append(out.ToolCalls, *tc)
	}
	return out, nil
}

func (g *GatewaySession) toolDefs(mode string) []map[string]any {
	tools := []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "list_files",
				"description": "List files in the active PlatformIO workspace.",
				"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "read_file",
				"description": "Read a text file from the active workspace.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":  map[string]any{"type": "string", "description": "Workspace-relative file path"},
						"line":  map[string]any{"type": "integer", "description": "Optional 1-based start line"},
						"limit": map[string]any{"type": "integer", "description": "Optional max lines to read"},
					},
					"required": []string{"path"},
				},
			},
		},
	}
	if mode != "ask" {
		tools = append(tools,
			map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        "write_file",
					"description": "Create or overwrite a file inside the active workspace.",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"path":    map[string]any{"type": "string", "description": "Workspace-relative file path"},
							"content": map[string]any{"type": "string", "description": "Full file content"},
						},
						"required": []string{"path", "content"},
					},
				},
			},
			map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        "run_command",
					"description": "Run a command in the workspace root (e.g. pio run, pio test).",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"command": map[string]any{"type": "string", "description": "Executable name (e.g. pio)"},
							"args":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						},
						"required": []string{"command"},
					},
				},
			},
		)
	}
	// Append embedded IDE tools (PIO build/upload/test, diagnostics, serial monitor, Lioslab 2D simulator)
	if g.host.CallEmbeddedTool != nil {
		for _, et := range EmbeddedToolCatalog() {
			if mode == "ask" && (et.Name == "pio_upload" || et.Name == "sim_control" || et.Name == "sim_apply_circuit" || et.Name == "serial_send") {
				continue
			}
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        et.Name,
					"description": et.Description,
					"parameters":  et.InputSchema,
				},
			})
		}
	}
	return tools
}

func (g *GatewaySession) executeTool(ctx context.Context, tc gwToolCall) string {
	emit := func(st *ToolCallState) {
		if g.host.OnUpdate != nil {
			g.host.OnUpdate(UpdateEvent{Kind: UpdateToolCall, ToolCall: st})
		}
	}

	kind := "read"
	title := tc.Function.Name
	switch tc.Function.Name {
	case "write_file":
		kind = "edit"
	case "run_command":
		kind = "execute"
	}

	state := &ToolCallState{
		ID:     tc.ID,
		Title:  title,
		Kind:   kind,
		Status: "in_progress",
		Input:  tc.Function.Arguments,
	}

	switch tc.Function.Name {
	case "list_files":
		state.Title = "List workspace files"
		emit(state)
		if g.host.ListFiles == nil {
			state.Status = "failed"
			state.Output = "list_files unavailable"
			emit(state)
			return state.Output
		}
		files, err := g.host.ListFiles()
		if err != nil {
			state.Status = "failed"
			state.Output = err.Error()
			emit(state)
			return "error: " + err.Error()
		}
		state.Status = "completed"
		state.Output = strings.Join(files, "\n")
		emit(state)
		return state.Output

	case "read_file":
		var args struct {
			Path  string `json:"path"`
			Line  int    `json:"line"`
			Limit int    `json:"limit"`
		}
		_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
		state.Title = "Read " + args.Path
		state.Path = args.Path
		emit(state)
		if g.host.ReadFile == nil {
			state.Status = "failed"
			emit(state)
			return "error: read_file unavailable"
		}
		out, err := g.host.ReadFile(args.Path, args.Line, args.Limit)
		if err != nil {
			state.Status = "failed"
			state.Output = err.Error()
			emit(state)
			return "error: " + err.Error()
		}
		state.Status = "completed"
		state.Output = fmt.Sprintf("(%d bytes)", len(out))
		emit(state)
		return out

	case "write_file":
		var args struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
		state.Title = "Write " + args.Path
		state.Path = args.Path
		emit(state)
		if !g.askPermission(ctx, state.ID, state.Title, "edit", args.Path) {
			state.Status = "failed"
			state.Output = "rejected by user"
			emit(state)
			return "error: user rejected write_file"
		}
		if err := g.host.WriteFile(args.Path, args.Content); err != nil {
			state.Status = "failed"
			state.Output = err.Error()
			emit(state)
			return "error: " + err.Error()
		}
		state.Status = "completed"
		state.Output = fmt.Sprintf("Wrote %d bytes to %s", len(args.Content), args.Path)
		emit(state)
		return state.Output

	case "run_command":
		var args struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		}
		_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
		cmdLabel := strings.TrimSpace(args.Command + " " + strings.Join(args.Args, " "))
		state.Title = "Run " + cmdLabel
		emit(state)
		if !g.askPermission(ctx, state.ID, state.Title, "execute", cmdLabel) {
			state.Status = "failed"
			state.Output = "rejected by user"
			emit(state)
			return "error: user rejected run_command"
		}
		if g.host.TerminalCreate == nil || g.host.TerminalWait == nil || g.host.TerminalOutput == nil {
			state.Status = "failed"
			emit(state)
			return "error: terminal tool unavailable"
		}
		tid, err := g.host.TerminalCreate(TerminalCreateParams{
			SessionID: g.sessionID,
			Command:   args.Command,
			Args:      args.Args,
		})
		if err != nil {
			state.Status = "failed"
			state.Output = err.Error()
			emit(state)
			return "error: " + err.Error()
		}
		defer func() {
			if g.host.TerminalRelease != nil {
				_ = g.host.TerminalRelease(tid)
			}
		}()
		_, _ = g.host.TerminalWait(ctx, tid)
		res, _ := g.host.TerminalOutput(tid)
		state.Status = "completed"
		if res.ExitStatus != nil && res.ExitStatus.ExitCode != nil && *res.ExitStatus.ExitCode != 0 {
			state.Status = "failed"
		}
		state.Output = res.Output
		emit(state)
		return res.Output

	default:
		// Dispatch to unified embedded IDE tools (pio_build, pio_upload, pio_test, serial_*, sim_*, get_diagnostics)
		if g.host.CallEmbeddedTool != nil {
			var args map[string]any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			if args == nil {
				args = map[string]any{}
			}
			state.Title = tc.Function.Name
			if tc.Function.Name == "pio_upload" {
				state.Kind = "execute"
				emit(state)
				if !g.askPermission(ctx, state.ID, "Upload Firmware (pio_upload)", "execute", tc.Function.Arguments) {
					state.Status = "failed"
					state.Output = "rejected by user"
					emit(state)
					return "error: user rejected pio_upload"
				}
			} else {
				emit(state)
			}
			out, err := g.host.CallEmbeddedTool(ctx, tc.Function.Name, args)
			if err != nil {
				state.Status = "failed"
				state.Output = err.Error()
				emit(state)
				return "error: " + err.Error()
			}
			state.Status = "completed"
			state.Output = out
			emit(state)
			return out
		}
		state.Status = "failed"
		state.Output = "unknown tool: " + tc.Function.Name
		emit(state)
		return state.Output
	}
}

func (g *GatewaySession) askPermission(ctx context.Context, id, title, kind, detail string) bool {
	if g.host.RequestPermission == nil {
		return true
	}
	optID, cancelled := g.host.RequestPermission(ctx, PermissionRequest{
		ID:     id,
		Title:  title,
		Kind:   kind,
		Detail: detail,
		Options: []PermissionOption{
			{OptionID: "allow_once", Name: "Allow Once", Kind: "allow_once"},
			{OptionID: "allow_always", Name: "Allow Always", Kind: "allow_always"},
			{OptionID: "reject_once", Name: "Reject", Kind: "reject_once"},
		},
		CreatedAt: time.Now(),
	})
	if cancelled {
		return false
	}
	return optID == "allow_once" || optID == "allow_always"
}

// FetchGatewayModels lists models exposed by an OpenAI-compatible / LiteLLM proxy (GET /v1/models).
func FetchGatewayModels(ctx context.Context, baseURL, apiKey string) ([]string, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	models := make([]string, 0, len(body.Data))
	for _, m := range body.Data {
		if m.ID != "" {
			models = append(models, m.ID)
		}
	}
	return models, nil
}

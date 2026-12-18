package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestHelperMockACPAgent is invoked as a subprocess by TestStdioACPLifecycleAndCallbacks.
func TestHelperMockACPAgent(t *testing.T) {
	if os.Getenv("LIOSIDE_MOCK_ACP_AGENT") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	write := func(v any) {
		raw, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(raw))
	}
	for sc.Scan() {
		var msg rpcMessage
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			res, _ := json.Marshal(InitializeResult{
				ProtocolVersion: 1,
				AgentInfo:       &ImplementationInfo{Name: "mock-acp", Title: "Mock ACP Agent", Version: "1.0"},
			})
			write(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: res})

		case "session/new":
			res, _ := json.Marshal(SessionNewResult{
				SessionID: "sess-42",
				Modes: &SessionModeState{
					CurrentModeID: "code",
					AvailableModes: []SessionMode{
						{ID: "code", Name: "Code"},
						{ID: "ask", Name: "Ask"},
					},
				},
				ConfigOptions: []ConfigOption{
					{
						ID:           "model",
						Name:         "Model",
						Category:     "model",
						Type:         "select",
						CurrentValue: "claude-sonnet-4",
						RawOptions:   json.RawMessage(`[{"value":"claude-sonnet-4","name":"Claude Sonnet 4"},{"value":"claude-opus-4","name":"Claude Opus 4"}]`),
					},
					{
						ID:           "thought_level",
						Name:         "Thinking",
						Category:     "thought_level",
						Type:         "select",
						CurrentValue: "medium",
						RawOptions:   json.RawMessage(`[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"}]`),
					},
				},
			})
			write(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: res})

		case "session/set_config_option":
			var p SetConfigOptionParams
			_ = json.Unmarshal(msg.Params, &p)
			res, _ := json.Marshal(SetConfigOptionResult{
				ConfigOptions: []ConfigOption{
					{
						ID:           p.ConfigID,
						Name:         p.ConfigID,
						CurrentValue: p.Value,
						RawOptions:   json.RawMessage(`[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"}]`),
					},
				},
			})
			write(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: res})

		case "session/prompt":
			// 1. Stream a thought & plan update
			p1, _ := json.Marshal(SessionUpdateParams{
				SessionID: "sess-42",
				Update:    json.RawMessage(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"Checking main.cpp..."}}`),
			})
			write(rpcMessage{JSONRPC: "2.0", Method: "session/update", Params: p1})

			// 2. Ask client to read file
			readParams, _ := json.Marshal(FSReadTextFileParams{SessionID: "sess-42", Path: "src/main.cpp"})
			write(rpcMessage{JSONRPC: "2.0", ID: json.RawMessage(`"r1"`), Method: "fs/read_text_file", Params: readParams})
			if !sc.Scan() {
				os.Exit(1)
			}
			var readResp rpcMessage
			_ = json.Unmarshal(sc.Bytes(), &readResp)

			// 3. Ask user permission
			permParams, _ := json.Marshal(RequestPermissionParams{
				SessionID: "sess-42",
				ToolCall:  ToolCallSummary{ToolCallID: "tc-1", Title: "Edit src/main.cpp", Kind: "edit"},
				Options: []PermissionOption{
					{OptionID: "allow_once", Name: "Allow Once", Kind: "allow_once"},
					{OptionID: "reject_once", Name: "Reject", Kind: "reject_once"},
				},
			})
			write(rpcMessage{JSONRPC: "2.0", ID: json.RawMessage(`"p1"`), Method: "session/request_permission", Params: permParams})
			if !sc.Scan() {
				os.Exit(1)
			}
			var permResp rpcMessage
			_ = json.Unmarshal(sc.Bytes(), &permResp)

			// 4. Stream answer text & finish turn
			p2, _ := json.Marshal(SessionUpdateParams{
				SessionID: "sess-42",
				Update:    json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Fixed blink delay!"}}`),
			})
			write(rpcMessage{JSONRPC: "2.0", Method: "session/update", Params: p2})

			res, _ := json.Marshal(SessionPromptResult{StopReason: "end_turn"})
			write(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: res})
		}
	}
	os.Exit(0)
}

func TestStdioACPLifecycleAndCallbacks(t *testing.T) {
	var mu sync.Mutex
	var chunks []string
	var thoughts []string
	readCalled := false
	permCalled := false

	profile := ProviderProfile{
		ID:      "mock",
		Name:    "Mock ACP",
		Kind:    ProviderACPStdio,
		Command: os.Args[0],
		Args:    []string{"-test.run=TestHelperMockACPAgent"},
		Env:     map[string]string{"LIOSIDE_MOCK_ACP_AGENT": "1"},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := StartStdioSession(ctx, profile, t.TempDir(), HostCallbacks{
		OnUpdate: func(ev UpdateEvent) {
			mu.Lock()
			defer mu.Unlock()
			switch ev.Kind {
			case UpdateTextChunk:
				chunks = append(chunks, ev.Text)
			case UpdateThoughtChunk:
				thoughts = append(thoughts, ev.Text)
			}
		},
		ReadFile: func(path string, _, _ int) (string, error) {
			readCalled = true
			if path != "src/main.cpp" {
				return "", fmt.Errorf("unexpected path %s", path)
			}
			return "void setup() {}", nil
		},
		RequestPermission: func(_ context.Context, req PermissionRequest) (string, bool) {
			permCalled = true
			return "allow_once", false
		},
	})
	if err != nil {
		t.Fatalf("StartStdioSession failed: %v", err)
	}
	defer sess.Close()

	if sess.AgentName() != "Mock ACP Agent" {
		t.Fatalf("unexpected agent name: %q", sess.AgentName())
	}
	if sess.SessionID() != "sess-42" {
		t.Fatalf("unexpected session id: %q", sess.SessionID())
	}
	opts := sess.ConfigOptions()
	if len(opts) != 2 || opts[0].ID != "model" || opts[1].ID != "thought_level" {
		t.Fatalf("expected model & thought_level configOptions, got %+v", opts)
	}
	updatedOpts, err := sess.SetConfigOption(ctx, "thought_level", "high")
	if err != nil || len(updatedOpts) == 0 || updatedOpts[0].CurrentValue != "high" {
		t.Fatalf("SetConfigOption failed: opts=%+v err=%v", updatedOpts, err)
	}

	reason, err := sess.Prompt(ctx, []ContentBlock{{Type: "text", Text: "Fix blink"}})
	if err != nil {
		t.Fatalf("Prompt failed: %v", err)
	}
	if reason != "end_turn" {
		t.Fatalf("expected end_turn, got %q", reason)
	}
	if !readCalled || !permCalled {
		t.Fatalf("expected ReadFile (%v) and RequestPermission (%v) to be invoked", readCalled, permCalled)
	}
	if strings.Join(chunks, "") != "Fixed blink delay!" {
		t.Fatalf("unexpected streamed text: %q", strings.Join(chunks, ""))
	}
	if strings.Join(thoughts, "") != "Checking main.cpp..." {
		t.Fatalf("unexpected thought text: %q", strings.Join(thoughts, ""))
	}
}

func TestLiteLLMGatewayStreamAndTools(t *testing.T) {
	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4"},{"id":"gpt-5-mini"}]}`))
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		round++
		w.Header().Set("Content-Type", "text/event-stream")
		if round == 1 {
			// Ask to write a file
			_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"src/main.cpp\",\"content\":\"// ok\"}"}}]}}]}`)
			_, _ = fmt.Fprintln(w, `data: [DONE]`)
			return
		}
		_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Updated "}}]}`)
		_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"src/main.cpp!"}}]}`)
		_, _ = fmt.Fprintln(w, `data: [DONE]`)
	}))
	defer srv.Close()

	models, err := FetchGatewayModels(context.Background(), srv.URL+"/v1", "sk-test")
	if err != nil || len(models) != 2 {
		t.Fatalf("FetchGatewayModels failed: models=%v err=%v", models, err)
	}

	var wrotePath, wroteContent string
	var text strings.Builder
	sess, err := StartGatewaySession(ProviderProfile{
		ID:      "litellm",
		Name:    "Lios AI Gateway",
		Kind:    ProviderLiteLLM,
		BaseURL: srv.URL + "/v1",
		APIKey:  "sk-test",
		Model:   "claude-sonnet-4",
	}, HostCallbacks{
		OnUpdate: func(ev UpdateEvent) {
			if ev.Kind == UpdateTextChunk {
				text.WriteString(ev.Text)
			}
		},
		RequestPermission: func(_ context.Context, _ PermissionRequest) (string, bool) {
			return "allow_once", false
		},
		WriteFile: func(path, content string) error {
			wrotePath = path
			wroteContent = content
			return nil
		},
	})
	if err != nil {
		t.Fatalf("StartGatewaySession failed: %v", err)
	}
	reason, err := sess.Prompt(context.Background(), []ContentBlock{{Type: "text", Text: "Write main.cpp"}})
	if err != nil {
		t.Fatalf("Prompt failed: %v", err)
	}
	if reason != "end_turn" {
		t.Fatalf("expected end_turn, got %q", reason)
	}
	if wrotePath != "src/main.cpp" || wroteContent != "// ok" {
		t.Fatalf("expected write_file to succeed, got path=%q content=%q", wrotePath, wroteContent)
	}
	if text.String() != "Updated src/main.cpp!" {
		t.Fatalf("unexpected text output: %q", text.String())
	}
}

func TestEmbeddedMCPServerTools(t *testing.T) {
	calledTool := ""
	srv, err := StartMCPServer(func(_ context.Context, name string, args map[string]any) (string, error) {
		calledTool = name
		return fmt.Sprintf("ran %s with %v", name, args["action"]), nil
	})
	if err != nil {
		t.Fatalf("StartMCPServer failed: %v", err)
	}
	defer srv.Close()

	// 1. tools/list
	resp, err := http.Post(srv.URL(), "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatalf("tools/list HTTP error: %v", err)
	}
	var listMsg rpcMessage
	_ = json.NewDecoder(resp.Body).Decode(&listMsg)
	_ = resp.Body.Close()
	if !strings.Contains(string(listMsg.Result), "pio_build") || !strings.Contains(string(listMsg.Result), "sim_control") {
		t.Fatalf("expected pio_build and sim_control in tools/list, got %s", string(listMsg.Result))
	}

	// 2. tools/call
	resp2, err := http.Post(srv.URL(), "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"sim_control","arguments":{"action":"start"}}}`))
	if err != nil {
		t.Fatalf("tools/call HTTP error: %v", err)
	}
	var callMsg rpcMessage
	_ = json.NewDecoder(resp2.Body).Decode(&callMsg)
	_ = resp2.Body.Close()
	if calledTool != "sim_control" || !strings.Contains(string(callMsg.Result), "ran sim_control with start") {
		t.Fatalf("unexpected tools/call result: tool=%q body=%s", calledTool, string(callMsg.Result))
	}
}

func TestDiscoverProvidersScansLocalBin(t *testing.T) {
	fakeHome := t.TempDir()
	localBin := filepath.Join(fakeHome, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "agy"
	if os.PathSeparator == '\\' {
		binName = "agy.exe"
	}
	fakeAgy := filepath.Join(localBin, binName)
	if err := os.WriteFile(fakeAgy, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("PATH", "")

	found, ok := lookPathWithUserDirs("agy")
	if !ok || found != fakeAgy {
		t.Fatalf("expected lookPathWithUserDirs(agy) to find %q, got (%q, %v)", fakeAgy, found, ok)
	}
	p := buildAntigravityProfile()
	if !p.Available || p.Command != fakeAgy {
		t.Fatalf("expected Antigravity profile available at %q, got %+v", fakeAgy, p)
	}
}

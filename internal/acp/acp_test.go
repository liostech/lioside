package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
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

package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// EmbeddedToolDef describes one embedded IDE tool exposed via both ACP MCP and LiteLLM function calling.
type EmbeddedToolDef struct {
	Name        string
	Description string
	InputSchema map[string]any
}

// EmbeddedToolCatalog returns all embedded IDE tools available to AI agents (PIO build/upload/test,
// diagnostics, serial monitor read/send, and Lioslab 2D simulator inspection & control).
func EmbeddedToolCatalog() []EmbeddedToolDef {
	return []EmbeddedToolDef{
		{
			Name:        "pio_build",
			Description: "Build the active PlatformIO firmware environment (`pio run`), returning RAM/Flash usage, compiler diagnostics, and build output.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env": map[string]any{"type": "string", "description": "Optional PlatformIO environment name (defaults to active env)"},
				},
			},
		},
		{
			Name:        "pio_upload",
			Description: "Build and upload/flash firmware to the selected serial port (`pio run -t upload`).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env":  map[string]any{"type": "string", "description": "Optional environment name"},
					"port": map[string]any{"type": "string", "description": "Optional upload port (defaults to selected port)"},
				},
			},
		},
		{
			Name:        "pio_test",
			Description: "Run PlatformIO unit tests (`pio test`) and return structured pass/fail test results.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"filter": map[string]any{"type": "string", "description": "Optional test suite filter name"},
				},
			},
		},
		{
			Name:        "get_diagnostics",
			Description: "Get all current clangd, platformio.ini LSP, and compiler errors/warnings in the workspace.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "serial_read",
			Description: "Read recent lines from the lioside Serial Monitor (covers both hardware USB serial and Lioslab virtual UART0).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer", "description": "Max recent lines to return (default 50)"},
				},
			},
		},
		{
			Name:        "serial_send",
			Description: "Send a text line/command to the connected Serial Monitor or running Lioslab simulator UART0.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"text": map[string]any{"type": "string", "description": "Line to transmit over UART"},
				},
				"required": []string{"text"},
			},
		},
		{
			Name:        "sim_status",
			Description: "Inspect the Lioslab 2D simulator: active board, placed components, wires, virtual time, GPIO pin states/faults, and CPU registers.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "sim_control",
			Description: "Control the Lioslab 2D simulator: start, pause, step, rewind, reset, switch_board, add_part, remove_part, set_wire, add_wire, toggle_button, or set_value. After adding parts, always wire every required pin (signal + GND/VCC) using set_wire or add_wire.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":   map[string]any{"type": "string", "description": "One of: start, pause, step, rewind, reset, switch_board, add_part, remove_part, set_wire, add_wire, toggle_button, set_value"},
					"board":    map[string]any{"type": "string", "description": "Board ID for switch_board (uno, nano, esp32, esp32c3, esp32s3, esp32c6, esp32cyd, xiao_esp32s3, pico, pico2, bluepill, microbit)"},
					"partType": map[string]any{"type": "string", "description": "Component type for add_part (led, rgb-led, button, slide-switch, potentiometer, resistor, buzzer, motor, ssd1306, st7789, lcd1602, ws2812, servo, hc-sr04, dht22, bme280)"},
					"partId":   map[string]any{"type": "string", "description": "Component instance ID (e.g. led1, buzzer1, button1)"},
					"partPin":  map[string]any{"type": "string", "description": "Component terminal for set_wire/add_wire (e.g. led1.A, buzzer1.+, buzzer1.-)"},
					"boardPin": map[string]any{"type": "string", "description": "Target terminal for set_wire/add_wire (e.g. board.IO4, board.GPIO4, board.GND, resistor1.1, or empty to unwire in set_wire)"},
					"from":     map[string]any{"type": "string", "description": "Alias for partPin in add_wire/set_wire"},
					"to":       map[string]any{"type": "string", "description": "Alias for boardPin in add_wire/set_wire"},
					"color":    map[string]any{"type": "string", "description": "Optional wire hex color (e.g. #e06c75)"},
					"value":    map[string]any{"type": "number", "description": "Numeric value for set_value (potentiometer 0..100, hc-sr04 cm, dht22/bme280 °C)"},
				},
				"required": []string{"action"},
			},
		},
	}
}

// MCPToolExecutor runs an embedded IDE tool by name and returns text output.
type MCPToolExecutor func(ctx context.Context, name string, args map[string]any) (string, error)

// MCPServer is a lightweight loopback-only Model Context Protocol server embedded inside lioside
// so external ACP v1 agents (Antigravity, Claude Code, Codex, etc.) can invoke PIO, Serial & Simulator tools.
type MCPServer struct {
	srv      *http.Server
	ln       net.Listener
	url      string
	executor MCPToolExecutor
}

// StartMCPServer binds an ephemeral loopback HTTP MCP endpoint at http://127.0.0.1:<port>/mcp.
func StartMCPServer(executor MCPToolExecutor) (*MCPServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ms := &MCPServer{
		ln:       ln,
		url:      fmt.Sprintf("http://%s/mcp", ln.Addr().String()),
		executor: executor,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", ms.handleMCP)
	ms.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = ms.srv.Serve(ln) }()
	return ms, nil
}

// URL returns the loopback MCP endpoint URL.
func (m *MCPServer) URL() string { return m.url }

// Close shuts down the embedded loopback MCP server.
func (m *MCPServer) Close() error {
	if m.srv != nil {
		return m.srv.Close()
	}
	return nil
}

func (m *MCPServer) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req rpcMessage
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	resp := m.dispatch(r.Context(), req)
	w.Header().Set("Content-Type", "application/json")
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (m *MCPServer) dispatch(ctx context.Context, req rpcMessage) *rpcMessage {
	// Notifications have no ID and expect no JSON-RPC response body
	if len(req.ID) == 0 {
		return nil
	}
	okReply := func(res any) *rpcMessage {
		raw, _ := json.Marshal(res)
		return &rpcMessage{JSONRPC: "2.0", ID: req.ID, Result: raw}
	}
	errReply := func(code int, msg string) *rpcMessage {
		return &rpcMessage{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: code, Message: msg}}
	}

	switch req.Method {
	case "initialize":
		return okReply(map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "lioside", "version": "0.1.0"},
		})

	case "tools/list":
		catalog := EmbeddedToolCatalog()
		tools := make([]map[string]any, 0, len(catalog))
		for _, t := range catalog {
			tools = append(tools, map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"inputSchema": t.InputSchema,
			})
		}
		return okReply(map[string]any{"tools": tools})

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errReply(-32602, err.Error())
		}
		if m.executor == nil {
			return errReply(-32000, "IDE tool executor unavailable")
		}
		out, err := m.executor(ctx, params.Name, params.Arguments)
		if err != nil {
			return okReply(map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
			})
		}
		return okReply(map[string]any{
			"content": []map[string]any{{"type": "text", "text": out}},
		})

	default:
		return errReply(-32601, "unsupported MCP method: "+req.Method)
	}
}

// RunMCPStdioBridge relays line-delimited MCP JSON-RPC on stdin/stdout to lioside's loopback MCP HTTP server.
// Invoked via `lioside --mcp-bridge <url>` by ACP agents that use stdio MCP servers.
func RunMCPStdioBridge(mcpURL string) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	reader := bufio.NewReaderSize(os.Stdin, 256*1024)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			resp, perr := client.Post(mcpURL, "application/json", bytes.NewBufferString(trimmed))
			if perr == nil {
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				out := strings.TrimSpace(string(body))
				if out != "" {
					_, _ = fmt.Fprintln(os.Stdout, out)
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

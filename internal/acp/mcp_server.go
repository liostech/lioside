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
			Name:        "sim_part_info",
			Description: "Look up exact Lioslab simulator component types, pin terminal names, and electrical wiring rules (mirroring Lioslab's part catalog). Call this BEFORE wiring unfamiliar parts so you never guess pin names or part types. Omit query to list all valid component types grouped by category.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Optional component type or keyword to inspect (e.g. 'servo', 'buzzer', 'oled', 'led', 'button', 'potentiometer', 'dht22', 'hc-sr04', 'ili9341'), or empty to list all valid component types by category"},
				},
			},
		},
		{
			Name:        "sim_control",
			Description: "Control the Lioslab 2D simulator: start, pause, step, rewind, reset, switch_board, add_part, remove_part, set_wire, add_wire, toggle_button, set_value, press_board_button, or touch_screen. For adding and wiring one or more components together, prefer sim_apply_circuit.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":   map[string]any{"type": "string", "description": "One of: start, pause, step, rewind, reset, switch_board, add_part, remove_part, set_wire, add_wire, toggle_button, set_value, press_board_button, touch_screen"},
					"board":    map[string]any{"type": "string", "description": "Board ID for switch_board (uno, nano, mega, attiny85, esp32, esp32c3, esp32s3, esp32c6, esp32h2, esp32p4, esp32cyd, esp32cam, m5stack-core, m5stack-cardputer, xiao-esp32s3, xiao-esp32s3-sense, pico, pico2, picow, badger2350, galactic-unicorn, bluepill, blackpill, microbit, or custom board.json ID)"},
					"partType": map[string]any{"type": "string", "description": "Component type for add_part (led, rgb-led, button, slide-switch, potentiometer, resistor, buzzer, motor, ssd1306, st7789, ili9341, ili9341-touch, lcd1602, ws2812, servo, hc-sr04, dht22, bme280)"},
					"partId":   map[string]any{"type": "string", "description": "Component instance ID (e.g. led1, buzzer1, button1) or onboard button ID (btn-a, btn-b, btn-c, board-boot) for press_board_button"},
					"partPin":  map[string]any{"type": "string", "description": "Component terminal for set_wire/add_wire (e.g. led1.A, buzzer1.+, buzzer1.-)"},
					"boardPin": map[string]any{"type": "string", "description": "Target terminal for set_wire/add_wire (e.g. board.IO4, board.GPIO4, board.GND, resistor1.1, or empty to unwire in set_wire)"},
					"from":     map[string]any{"type": "string", "description": "Alias for partPin in add_wire/set_wire"},
					"to":       map[string]any{"type": "string", "description": "Alias for boardPin in add_wire/set_wire"},
					"color":    map[string]any{"type": "string", "description": "Optional wire hex color (e.g. #e06c75)"},
					"value":    map[string]any{"type": "number", "description": "Numeric value for set_value (potentiometer 0..100, hc-sr04 cm, dht22/bme280 °C)"},
					"pressed":  map[string]any{"type": "boolean", "description": "Pressed state for press_board_button or touch_screen (default true)"},
					"x":        map[string]any{"type": "number", "description": "Normalized X coordinate (0..1) for touch_screen"},
					"y":        map[string]any{"type": "number", "description": "Normalized Y coordinate (0..1) for touch_screen"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "sim_apply_circuit",
			Description: "Lioslab Copilot atomic circuit builder: optionally switch board, add/update multiple components, and wire all terminals in a single atomic call. Always use this when adding components so parts AND all their signal/power/ground wires are applied together.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"board":   map[string]any{"type": "string", "description": "Optional board ID to switch to (e.g. esp32, esp32s3, esp32cyd, m5stack-core, m5stack-cardputer, esp32cam, uno, pico, microbit, or custom board.json ID)"},
					"replace": map[string]any{"type": "boolean", "description": "If true, replace all existing parts and wires; if false (default), merge/update parts by id and add wires"},
					"parts": map[string]any{
						"type":        "array",
						"description": "Components to add or update",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"id":     map[string]any{"type": "string", "description": "Unique part ID (e.g. buzzer1, led2, r2)"},
								"type":   map[string]any{"type": "string", "description": "Part type (led, resistor, buzzer, button, potentiometer, motor, servo, ssd1306, st7789, ili9341-touch, dht22, bme280, hc-sr04, ws2812, etc.)"},
								"x":      map[string]any{"type": "number", "description": "Optional X coordinate (auto-placed non-overlapping if omitted)"},
								"y":      map[string]any{"type": "number", "description": "Optional Y coordinate (auto-placed non-overlapping if omitted)"},
								"rotate": map[string]any{"type": "integer", "description": "Optional rotation in degrees (0, 90, 180, 270)"},
								"props":  map[string]any{"type": "object", "description": "Optional component properties (e.g. {\"color\":\"red\"} or {\"resistance\":\"220\"})"},
							},
							"required": []string{"type"},
						},
					},
					"wires": map[string]any{
						"type":        "array",
						"description": "Wires connecting board pins and component terminals (aliases like board.GPIO4 -> board.IO4 and buzzer1:pos -> buzzer1.+ are normalized automatically)",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"from":  map[string]any{"type": "string", "description": "Source terminal (e.g. board.IO4, buzzer1.+, led1.K)"},
								"to":    map[string]any{"type": "string", "description": "Target terminal (e.g. buzzer1.+, board.GND, resistor1.1)"},
								"color": map[string]any{"type": "string", "description": "Optional hex color (auto-colored if omitted)"},
							},
							"required": []string{"from", "to"},
						},
					},
				},
			},
		},
		{
			Name:        "sim_erc_check",
			Description: "Lioslab Copilot Electrical Rule Check (ERC) & firmware-vs-wiring audit. Inspects the active 2D circuit (lioslab.json) for short circuits, 4-pin tactile button dead shorts, missing LED series resistors, ungrounded/unpowered modules, ESP32 SPI-flash pin hazards, and cross-checks firmware source code (src/, include/) against wired pins and virtual Wi-Fi credentials.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"autoFix":     map[string]any{"type": "boolean", "description": "If true (default), auto-fix pin aliases, duplicate/self-loop wires, and 4-pin button dead shorts, saving lioslab.json"},
					"includeCode": map[string]any{"type": "boolean", "description": "If true (default), also audit firmware files in src/ and include/ against wired pins and virtual Wi-Fi SSID/password"},
				},
			},
		},
		{
			Name:        "sim_scene3d",
			Description: "Lioslab 3D Studio tool for generating, validating, reading, and live-reloading declarative `lioslab/3d` TSX scenes (`scene.tsx`) synchronized with the 2D circuit and native MCU simulation. Call action='guide' first to inspect the exact `lioslab/3d` component API and active 2D part IDs, then action='apply' (or 'template') to write `scene.tsx` and launch 3D Studio.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":   map[string]any{"type": "string", "description": "One of: guide, get, template, apply, open_3d, close_3d"},
					"code":     map[string]any{"type": "string", "description": "Full `scene.tsx` source code for action='apply' (must import from \"lioslab/3d\" and export default function returning <Arena>)"},
					"template": map[string]any{"type": "string", "description": "Template name for action='template': obstacle (default), line-follower, robot-arm, conveyor-cam"},
					"title":    map[string]any{"type": "string", "description": "Optional scene title for action='apply' or 'template'"},
					"mode":     map[string]any{"type": "string", "description": "Viewport mode for action='open_3d': split (default) or 3d"},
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

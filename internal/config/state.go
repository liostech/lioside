package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// AppState holds persisted lioside user preferences, layout, and recent projects.
type AppState struct {
	// Workspace & Recents
	LastProject    string   `json:"last_project"`
	RecentProjects []string `json:"recent_projects"`
	LastOpenTabs   []string `json:"last_open_tabs"`
	LastActiveTab  string   `json:"last_active_tab"`
	LastEnv        string   `json:"last_env"`
	LastPort       string   `json:"last_port"`
	LastBaud       string   `json:"last_baud"`

	// Layout
	ShowSidebar     bool    `json:"show_sidebar"`
	SidebarWidth    float32 `json:"sidebar_width"`
	ShowBottom      bool    `json:"show_bottom"`
	BottomHeight    float32 `json:"bottom_height"`
	BottomTab       int     `json:"bottom_tab"`
	ShowAgentPanel  bool    `json:"show_agent_panel"`
	AgentPanelWidth float32 `json:"agent_panel_width"`

	// 2D Simulator Workbench
	SimLayout     int     `json:"sim_layout"`      // 0 = Dock, 1 = Split, 2 = Full
	SimSplitWidth float32 `json:"sim_split_width"` // Left editor width in Split mode
	SimZoom       float32 `json:"sim_zoom"`        // 0.5 .. 2.0
	SimSpeed      string  `json:"sim_speed"`       // "0.5x", "1x", "2x", "Max"

	// Editor & Typography
	EditorFont     string  `json:"editor_font"`      // "" uses system monospace
	EditorFontSize float32 `json:"editor_font_size"` // 10..24
	LineHeight     float32 `json:"line_height"`      // 1.2..2.0
	TabSize        int     `json:"tab_size"`         // 2, 4, 8
	SoftWrap       bool    `json:"soft_wrap"`
	RelativeLines  bool    `json:"relative_lines"`
	UIFontSize     float32 `json:"ui_font_size"` // 11..15
	AutoOpenLast   bool    `json:"auto_open_last"`

	// Serial defaults
	SerialShowTime   bool   `json:"serial_show_time"`
	SerialShowHex    bool   `json:"serial_show_hex"`
	SerialLineEnding string `json:"serial_line_ending"`

	// User-customized keybindings: actionID -> spec (e.g. "pio.build": "Cmd+Shift+B")
	Keybindings map[string]string `json:"keybindings,omitempty"`

	// Optional custom PlatformIO CLI & clangd LSP path overrides
	PIOPath    string `json:"pio_path,omitempty"`
	ClangdPath string `json:"clangd_path,omitempty"`

	// AI Assistant (Lioslab AI Credits + ACP v1 + LiteLLM / OpenAI-compatible Gateway)
	ActiveAgentID        string `json:"active_agent_id,omitempty"`
	AgentAutoApproveRead bool   `json:"agent_auto_approve_read"`
	AgentYoloMode        bool   `json:"agent_yolo_mode"`
	CustomACPCommand     string `json:"custom_acp_command,omitempty"`
	CustomACPArgs        string `json:"custom_acp_args,omitempty"`
	GatewayBaseURL       string `json:"gateway_base_url,omitempty"`
	GatewayAPIKey        string `json:"gateway_api_key,omitempty"`
	GatewayModel         string `json:"gateway_model,omitempty"`
	GatewayThinkingLevel string `json:"gateway_thinking_level,omitempty"`
	GatewayTopUpURL      string `json:"gateway_topup_url,omitempty"`

	// Lioslab Cloud Account (shared AI credits, Share links, and store.lioslab.dev)
	LioslabLabOrigin   string `json:"lioslab_lab_origin,omitempty"`
	LioslabStoreOrigin string `json:"lioslab_store_origin,omitempty"`
	LioslabToken       string `json:"lioslab_token,omitempty"`
	LioslabAIModel     string `json:"lioslab_ai_model,omitempty"`
}

// DefaultState returns sensible Zed-compact defaults with embedded JetBrains Mono.
func DefaultState() AppState {
	return AppState{
		LastPort:             "auto",
		LastBaud:             "115200",
		ShowSidebar:          true,
		SidebarWidth:         248,
		ShowBottom:           true,
		BottomHeight:         215,
		BottomTab:            0,
		ShowAgentPanel:       false,
		AgentPanelWidth:      370,
		SimLayout:            0,
		SimSplitWidth:        540,
		SimZoom:              1.0,
		SimSpeed:             "1x",
		EditorFont:           "JetBrains Mono",
		EditorFontSize:       13,
		LineHeight:           1.5,
		TabSize:              4,
		SoftWrap:             false,
		RelativeLines:        false,
		UIFontSize:           12,
		AutoOpenLast:         true,
		SerialShowTime:       true,
		SerialShowHex:        false,
		SerialLineEnding:     "NL (\\n)",
		ActiveAgentID:        "lioslab",
		AgentAutoApproveRead: true,
		GatewayBaseURL:       "http://localhost:4000/v1",
		GatewayModel:         "claude-sonnet-4",
		GatewayThinkingLevel: "medium",
		LioslabLabOrigin:     "https://lioslab.dev",
		LioslabStoreOrigin:   "https://store.lioslab.dev",
		LioslabAIModel:       "lioslab-fast",
	}
}

// StatePath returns the OS-standard config path for lioside state.json.
func StatePath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "lioside", "state.json")
}

// Load reads AppState from path (or StatePath() if empty), falling back to DefaultState.
func Load(path string) AppState {
	st := DefaultState()
	if path == "" {
		path = StatePath()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	_ = json.Unmarshal(raw, &st)
	st.Clamp()
	return st
}

// Save writes AppState atomically to path (or StatePath() if empty).
func Save(path string, st AppState) error {
	if path == "" {
		path = StatePath()
	}
	st.Clamp()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Clamp normalizes out-of-range values so corrupted configs never break the UI.
func (s *AppState) Clamp() {
	if s.SidebarWidth < 170 || s.SidebarWidth > 540 {
		s.SidebarWidth = 248
	}
	if s.BottomHeight < 110 || s.BottomHeight > 600 {
		s.BottomHeight = 215
	}
	if s.AgentPanelWidth < 260 || s.AgentPanelWidth > 780 {
		s.AgentPanelWidth = 380
	}
	if s.BottomTab < 0 || s.BottomTab > 5 {
		s.BottomTab = 0
	}
	if s.SimLayout < 0 || s.SimLayout > 2 {
		s.SimLayout = 0
	}
	if s.SimSplitWidth < 260 || s.SimSplitWidth > 1200 {
		s.SimSplitWidth = 540
	}
	if s.SimZoom < 0.5 || s.SimZoom > 2.0 {
		s.SimZoom = 1.0
	}
	switch s.SimSpeed {
	case "0.5x", "1x", "2x", "Max":
	default:
		s.SimSpeed = "1x"
	}
	if s.ActiveAgentID == "" {
		s.ActiveAgentID = "lioslab"
	}
	if strings.TrimSpace(s.LioslabLabOrigin) == "" {
		s.LioslabLabOrigin = "https://lioslab.dev"
	}
	if strings.TrimSpace(s.LioslabStoreOrigin) == "" {
		s.LioslabStoreOrigin = "https://store.lioslab.dev"
	}
	if strings.TrimSpace(s.LioslabAIModel) == "" {
		s.LioslabAIModel = "lioslab-fast"
	}
	if s.GatewayBaseURL == "" {
		s.GatewayBaseURL = "http://localhost:4000/v1"
	}
	if s.EditorFont == "" {
		s.EditorFont = "JetBrains Mono"
	}
	if s.EditorFontSize < 9 || s.EditorFontSize > 28 {
		s.EditorFontSize = 13
	}
	if s.LineHeight < 1.1 || s.LineHeight > 2.2 {
		s.LineHeight = 1.5
	}
	if s.TabSize != 2 && s.TabSize != 4 && s.TabSize != 8 {
		s.TabSize = 4
	}
	if s.UIFontSize < 10 || s.UIFontSize > 16 {
		s.UIFontSize = 12
	}
	if s.LastPort == "" {
		s.LastPort = "auto"
	}
	if s.LastBaud == "" {
		s.LastBaud = "115200"
	}
	if s.SerialLineEnding == "" {
		s.SerialLineEnding = "NL (\\n)"
	}
	// Deduplicate and prune missing recent projects
	var recents []string
	seen := map[string]bool{}
	for _, p := range s.RecentProjects {
		c := filepath.Clean(strings.TrimSpace(p))
		if c == "" || c == "." || seen[c] {
			continue
		}
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			seen[c] = true
			recents = append(recents, c)
		}
		if len(recents) >= 10 {
			break
		}
	}
	s.RecentProjects = recents
}

// AddRecent moves dir to the front of RecentProjects (max 10 entries).
func (s *AppState) AddRecent(dir string) {
	c := filepath.Clean(strings.TrimSpace(dir))
	if c == "" || c == "." {
		return
	}
	s.LastProject = c
	s.RecentProjects = slices.DeleteFunc(s.RecentProjects, func(p string) bool {
		return filepath.Clean(p) == c
	})
	s.RecentProjects = append([]string{c}, s.RecentProjects...)
	if len(s.RecentProjects) > 10 {
		s.RecentProjects = s.RecentProjects[:10]
	}
}

// RemoveRecent deletes dir from RecentProjects.
func (s *AppState) RemoveRecent(dir string) {
	c := filepath.Clean(dir)
	s.RecentProjects = slices.DeleteFunc(s.RecentProjects, func(p string) bool {
		return filepath.Clean(p) == c
	})
}

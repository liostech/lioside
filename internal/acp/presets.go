package acp

import (
	"os/exec"
	"strings"
)

// PresetConfig carries user-configured overrides for provider discovery.
type PresetConfig struct {
	CustomCommand        string
	CustomArgs           string
	GatewayBaseURL       string
	GatewayAPIKey        string
	GatewayModel         string
	GatewayThinkingLevel string
	GatewayTopUpURL      string
}

// DiscoverProviders returns the built-in AI assistant presets with live PATH detection.
func DiscoverProviders(cfg PresetConfig) []ProviderProfile {
	profiles := []ProviderProfile{
		buildLiteLLMProfile(cfg),
		buildAntigravityProfile(),
		buildClaudeProfile(),
		buildCodexProfile(),
		buildCustomProfile(cfg),
	}
	return profiles
}

func buildLiteLLMProfile(cfg PresetConfig) ProviderProfile {
	base := strings.TrimSpace(cfg.GatewayBaseURL)
	if base == "" {
		base = "http://localhost:4000/v1"
	}
	model := strings.TrimSpace(cfg.GatewayModel)
	if model == "" {
		model = "claude-sonnet-4"
	}
	note := "OpenAI-compatible / LiteLLM proxy"
	if strings.TrimSpace(cfg.GatewayAPIKey) == "" {
		note = "Set API Key & Base URL in Agent Settings"
	}
	thought := strings.TrimSpace(cfg.GatewayThinkingLevel)
	if thought == "" {
		thought = "medium"
	}
	return ProviderProfile{
		ID:            "litellm",
		Name:          "Lios AI Gateway (LiteLLM)",
		Description:   "Your own OpenRouter-style LiteLLM / OpenAI-compatible gateway with built-in embedded IDE tools",
		Kind:          ProviderLiteLLM,
		Available:     true,
		StatusNote:    note,
		BaseURL:       base,
		APIKey:        strings.TrimSpace(cfg.GatewayAPIKey),
		Model:         model,
		ThinkingLevel: thought,
		TopUpURL:      strings.TrimSpace(cfg.GatewayTopUpURL),
	}
}

func buildAntigravityProfile() ProviderProfile {
	p := ProviderProfile{
		ID:          "antigravity",
		Name:        "Antigravity (ACP)",
		Description: "Google Antigravity agent over Agent Client Protocol",
		Kind:        ProviderACPStdio,
		Command:     "agy",
		Args:        []string{"acp"},
	}
	candidates := []struct {
		bin  string
		args []string
	}{
		{"antigravity-acp", nil},
		{"agy", []string{"acp"}},
		{"antigravity", []string{"acp"}},
	}
	for _, c := range candidates {
		if path, err := exec.LookPath(c.bin); err == nil {
			p.Command = path
			p.Args = c.args
			p.Available = true
			p.StatusNote = "Found: " + c.bin
			return p
		}
	}
	p.StatusNote = "Install agy / antigravity-acp CLI or set Custom ACP"
	return p
}

func buildClaudeProfile() ProviderProfile {
	p := ProviderProfile{
		ID:          "claude",
		Name:        "Claude Code (ACP)",
		Description: "Anthropic Claude Code via ACP adapter",
		Kind:        ProviderACPStdio,
		Command:     "claude-agent-acp",
	}
	for _, bin := range []string{"claude-agent-acp", "claude-code-acp"} {
		if path, err := exec.LookPath(bin); err == nil {
			p.Command = path
			p.Available = true
			p.StatusNote = "Found: " + bin
			return p
		}
	}
	if npx, err := exec.LookPath("npx"); err == nil {
		p.Command = npx
		p.Args = []string{"-y", "@zed-industries/claude-code-acp"}
		p.Available = true
		p.StatusNote = "Via npx @zed-industries/claude-code-acp"
		return p
	}
	p.StatusNote = "Install claude-agent-acp or Node.js (npx)"
	return p
}

func buildCodexProfile() ProviderProfile {
	p := ProviderProfile{
		ID:          "codex",
		Name:        "Codex (ACP)",
		Description: "OpenAI Codex via ACP adapter",
		Kind:        ProviderACPStdio,
		Command:     "codex-acp",
	}
	if path, err := exec.LookPath("codex-acp"); err == nil {
		p.Command = path
		p.Available = true
		p.StatusNote = "Found: codex-acp"
		return p
	}
	if npx, err := exec.LookPath("npx"); err == nil {
		p.Command = npx
		p.Args = []string{"-y", "@zed-industries/codex-acp"}
		p.Available = true
		p.StatusNote = "Via npx @zed-industries/codex-acp"
		return p
	}
	p.StatusNote = "Install codex-acp or Node.js (npx)"
	return p
}

func buildCustomProfile(cfg PresetConfig) ProviderProfile {
	cmd := strings.TrimSpace(cfg.CustomCommand)
	args := strings.Fields(strings.TrimSpace(cfg.CustomArgs))
	p := ProviderProfile{
		ID:          "custom",
		Name:        "Custom ACP CLI",
		Description: "Any local ACP v1 compatible agent binary (Gemini CLI, OpenCode, Goose, etc.)",
		Kind:        ProviderACPStdio,
		Command:     cmd,
		Args:        args,
	}
	if cmd == "" {
		p.StatusNote = "Configure command in Agent Settings"
		return p
	}
	if path, err := exec.LookPath(cmd); err == nil {
		p.Command = path
		p.Available = true
		p.StatusNote = "Ready: " + cmd
	} else {
		p.StatusNote = "Command not found on PATH: " + cmd
	}
	return p
}

// FindProvider returns the matching ProviderProfile by ID or falls back to the first one.
func FindProvider(list []ProviderProfile, id string) ProviderProfile {
	for _, p := range list {
		if p.ID == id {
			return p
		}
	}
	if len(list) > 0 {
		return list[0]
	}
	return ProviderProfile{}
}

package acp

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// userBinDirs returns standard user/Homebrew/npm/Antigravity binary directories that GUI-launched
// desktop apps (e.g. macOS .app bundles) often miss from their minimal default PATH.
func userBinDirs() []string {
	home, _ := os.UserHomeDir()
	var dirs []string
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".antigravity", "antigravity", "bin"),
			filepath.Join(home, ".claude", "local"),
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, ".asdf", "shims"),
			filepath.Join(home, ".local", "share", "mise", "shims"),
			filepath.Join(home, "bin"),
		)
	}
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "npm"))
		}
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			dirs = append(dirs, filepath.Join(localApp, "Programs", "Antigravity", "bin"))
		}
	} else {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return dirs
}

// lookPathWithUserDirs locates an executable on PATH or in standard user directories (~/.local/bin, Homebrew, npm, etc.).
func lookPathWithUserDirs(bin string) (string, bool) {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		return "", false
	}
	if p, err := exec.LookPath(bin); err == nil {
		return p, true
	}
	// Support explicit paths (including ~/...)
	if strings.HasPrefix(bin, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cand := filepath.Join(home, bin[2:])
			if isExecFile(cand) {
				return cand, true
			}
		}
	}
	if filepath.IsAbs(bin) && isExecFile(bin) {
		return bin, true
	}
	exts := []string{""}
	if runtime.GOOS == "windows" && filepath.Ext(bin) == "" {
		exts = []string{".exe", ".cmd", ".bat", ""}
	}
	for _, dir := range userBinDirs() {
		for _, ext := range exts {
			cand := filepath.Join(dir, bin+ext)
			if isExecFile(cand) {
				return cand, true
			}
		}
	}
	return "", false
}

func isExecFile(p string) bool {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return st.Mode()&0o111 != 0
}

// enrichedEnv returns os.Environ() with userBinDirs() appended to PATH (deduplicated) plus any extra vars.
func enrichedEnv(extra map[string]string) []string {
	curEnv := os.Environ()
	pathKey := "PATH"
	pathIdx := -1
	curPath := ""
	for i, kv := range curEnv {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			pathKey = k
			pathIdx = i
			curPath = v
			break
		}
	}
	seen := map[string]bool{}
	var parts []string
	for _, p := range filepath.SplitList(curPath) {
		if p != "" && !seen[p] {
			seen[p] = true
			parts = append(parts, p)
		}
	}
	for _, d := range userBinDirs() {
		if d != "" && !seen[d] {
			if st, err := os.Stat(d); err == nil && st.IsDir() {
				seen[d] = true
				parts = append(parts, d)
			}
		}
	}
	newPath := strings.Join(parts, string(os.PathListSeparator))
	out := make([]string, len(curEnv))
	copy(out, curEnv)
	if pathIdx >= 0 {
		out[pathIdx] = pathKey + "=" + newPath
	} else {
		out = append(out, pathKey+"="+newPath)
	}
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	return out
}

// PresetConfig carries user-configured overrides for provider discovery.
type PresetConfig struct {
	CustomCommand        string
	CustomArgs           string
	GatewayBaseURL       string
	GatewayAPIKey        string
	GatewayModel         string
	GatewayThinkingLevel string
	GatewayTopUpURL      string
	LioslabBaseURL       string
	LioslabToken         string
	LioslabModel         string
	LioslabTopUpURL      string
}

// DiscoverProviders returns the built-in AI assistant presets with live PATH detection.
func DiscoverProviders(cfg PresetConfig) []ProviderProfile {
	profiles := []ProviderProfile{
		buildLioslabAIProfile(cfg),
		buildLiteLLMProfile(cfg),
		buildAntigravityProfile(),
		buildClaudeProfile(),
		buildCodexProfile(),
		buildCustomProfile(cfg),
	}
	return profiles
}

func buildLioslabAIProfile(cfg PresetConfig) ProviderProfile {
	base := strings.TrimSpace(cfg.LioslabBaseURL)
	if base == "" {
		base = "https://lioslab.dev/api/ai/v1"
	}
	model := strings.TrimSpace(cfg.LioslabModel)
	if model == "" {
		model = "lioslab-fast"
	}
	topUp := strings.TrimSpace(cfg.LioslabTopUpURL)
	if topUp == "" {
		topUp = "https://lioslab.dev/pricing"
	}
	tok := strings.TrimSpace(cfg.LioslabToken)
	note := "Connected to Lioslab shared AI credits"
	if tok == "" {
		note = "Sign in with Lioslab to use shared AI credits"
	}
	thought := strings.TrimSpace(cfg.GatewayThinkingLevel)
	if thought == "" {
		thought = "medium"
	}
	return ProviderProfile{
		ID:            "lioslab",
		Name:          "Lioslab AI",
		Description:   "Default built-in AI using your Lioslab account & shared credit balance (Fast & Pro models)",
		Kind:          ProviderLiteLLM,
		Available:     true,
		StatusNote:    note,
		BaseURL:       base,
		APIKey:        tok,
		Model:         model,
		ThinkingLevel: thought,
		TopUpURL:      topUp,
	}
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
		if path, ok := lookPathWithUserDirs(c.bin); ok {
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
		if path, ok := lookPathWithUserDirs(bin); ok {
			p.Command = path
			p.Available = true
			p.StatusNote = "Found: " + bin
			return p
		}
	}
	if npx, ok := lookPathWithUserDirs("npx"); ok {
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
	if path, ok := lookPathWithUserDirs("codex-acp"); ok {
		p.Command = path
		p.Available = true
		p.StatusNote = "Found: codex-acp"
		return p
	}
	if npx, ok := lookPathWithUserDirs("npx"); ok {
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
	if path, ok := lookPathWithUserDirs(cmd); ok {
		p.Command = path
		p.Available = true
		p.StatusNote = "Ready: " + cmd
	} else {
		p.StatusNote = "Command not found on PATH or ~/.local/bin: " + cmd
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

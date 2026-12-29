package ide

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liostech/lioside/internal/acp"
	"github.com/liostech/lioside/internal/config"
	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/sim"
	"github.com/liostech/lioside/internal/sim3d"
)

// TestRealACPSkillsToolsAnd3DSceneGeneration runs a real end-to-end ACP session against a live local
// ACP CLI (Antigravity `agy acp` or `claude-agent-acp`) connected to Lioside's real embedded loopback
// MCP server, workspace skills, 2D simulator, ERC checker, and 3D Studio TSX generator.
//
// Run manually with:
//
//	LIOSIDE_REAL_ACP=1 devbox run -- go test -v -timeout 5m -run TestRealACPSkillsToolsAnd3DSceneGeneration ./internal/ide
func TestRealACPSkillsToolsAnd3DSceneGeneration(t *testing.T) {
	if os.Getenv("LIOSIDE_REAL_ACP") != "1" {
		t.Skip("set LIOSIDE_REAL_ACP=1 to run live ACP integration test")
	}

	// 1. Create realistic PlatformIO ESP32-S3 workspace with Lioside wiring/3D skill installed.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "platformio.ini"), []byte(`[env:esp32-s3-devkitc-1]
platform = espressif32
board = esp32-s3-devkitc-1
framework = arduino
monitor_speed = 115200
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "main.cpp"), []byte(`#include <Arduino.h>

void setup() {
  Serial.begin(115200);
}

void loop() {
  delay(100);
}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Copy real repo skill into temp project so ACP agent discovers it natively.
	repoSkillPath := filepath.Join("..", "..", ".agents", "skills", "lioside-simulator-wiring", "SKILL.md")
	if rawSkill, err := os.ReadFile(repoSkillPath); err == nil {
		dstSkill := filepath.Join(dir, ".agents", "skills", "lioside-simulator-wiring", "SKILL.md")
		_ = os.MkdirAll(filepath.Dir(dstSkill), 0o755)
		_ = os.WriteFile(dstSkill, rawSkill, 0o644)
	}

	prefs := config.DefaultState()
	prefs.AgentYoloMode = true
	prefs.AgentAutoApproveRead = true

	a := &App{
		ProjectDir:  dir,
		ProjectName: "RealACPBot",
		ActiveEnv:   "esp32-s3-devkitc-1",
		Prefs:       prefs,
		Config: &pio.ProjectConfig{
			Envs: []pio.EnvConfig{
				{Name: "esp32-s3-devkitc-1", Board: "esp32-s3-devkitc-1"},
			},
		},
		Sim:   newSimState(),
		Agent: newAgentState(acp.PresetConfig{}, "antigravity"),
	}
	a.SyncSimDiagramForWorkspace()
	defer a.CloseSim3D()
	defer func() {
		if a.Agent.MCPServer != nil {
			_ = a.Agent.MCPServer.Close()
		}
		a.releaseAllAgentTerminals()
	}()

	// 2. Discover real local ACP provider (prefer agy / antigravity, or LIOSIDE_REAL_ACP_PROVIDER).
	providers := acp.DiscoverProviders(acp.PresetConfig{})
	wantID := strings.TrimSpace(os.Getenv("LIOSIDE_REAL_ACP_PROVIDER"))
	if wantID == "" {
		wantID = "antigravity"
	}
	profile := acp.FindProvider(providers, wantID)
	if !profile.Available || profile.Kind != acp.ProviderACPStdio {
		// Fallback to claude if available
		alt := acp.FindProvider(providers, "claude")
		if alt.Available && alt.Kind == acp.ProviderACPStdio {
			profile = alt
		} else {
			t.Fatalf("no live ACP stdio CLI found (tried %q and claude)", wantID)
		}
	}
	t.Logf("Using live ACP provider: %s (%s %v)", profile.Name, profile.Command, profile.Args)

	// 3. Start real embedded MCP server and record every MCP tool call invoked by the real agent.
	var mu sync.Mutex
	var mcpCalls []string
	var mcpErrors []string
	var stderrLines []string
	var replyText strings.Builder
	var acpToolTitles []string

	mcpSrv, err := acp.StartMCPServer(func(ctx context.Context, name string, args map[string]any) (string, error) {
		rawArgs, _ := json.Marshal(args)
		out, callErr := a.executeEmbeddedTool(ctx, name, args)
		mu.Lock()
		mcpCalls = append(mcpCalls, name+"("+string(rawArgs)+")")
		if callErr != nil {
			mcpErrors = append(mcpErrors, name+": "+callErr.Error())
		}
		mu.Unlock()
		preview := out
		if len(preview) > 220 {
			preview = preview[:220] + "..."
		}
		t.Logf("[MCP] %s -> err=%v out=%s", name, callErr, strings.ReplaceAll(preview, "\n", " | "))
		return out, callErr
	})
	if err != nil {
		t.Fatalf("StartMCPServer failed: %v", err)
	}
	// Build the real lioside binary so `--mcp-bridge` is tested identically to production!
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(t.TempDir(), "lioside-test-bin")
	buildCmd := exec.Command("go", "build", "-o", binPath, "./cmd/lioside")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if bout, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("failed to build lioside binary for --mcp-bridge: %v\n%s", berr, string(bout))
	}

	a.Agent.MCPServer = mcpSrv
	rawMCP, err := json.Marshal(acp.MCPServerStdio{
		Name:    "lioside",
		Command: binPath,
		Args:    []string{"--mcp-bridge", mcpSrv.URL()},
		Env:     []acp.EnvVar{},
	})
	if err != nil {
		t.Fatal(err)
	}
	profile.MCPServers = []json.RawMessage{rawMCP}
	t.Logf("Embedded MCP server listening at %s via real --mcp-bridge binary %s", mcpSrv.URL(), binPath)

	callbacks := a.makeACPCallbacks(nil)
	callbacks.OnUpdate = func(ev acp.UpdateEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch ev.Kind {
		case acp.UpdateTextChunk:
			replyText.WriteString(ev.Text)
		case acp.UpdateToolCall:
			if ev.ToolCall != nil && ev.ToolCall.Status == "completed" {
				acpToolTitles = append(acpToolTitles, ev.ToolCall.Title)
			}
		}
	}
	callbacks.OnStderr = func(line string) {
		if strings.TrimSpace(line) != "" {
			mu.Lock()
			stderrLines = append(stderrLines, line)
			mu.Unlock()
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	sess, err := acp.StartStdioSession(ctx, profile, dir, callbacks)
	if err != nil {
		t.Fatalf("StartStdioSession failed: %v (stderr=%v)", err, stderrLines)
	}
	defer sess.Close()
	t.Logf("ACP session ready: agent=%s session=%s", sess.AgentName(), sess.SessionID())

	// 4. Send real user prompt using Lioside's exact context/skill builder.
	userPrompt := "Buat proyek robot obstacle-avoiding ESP32-S3 lengkap di simulator Lioside: " +
		"1) Gunakan sim_apply_circuit untuk memasang dan me-wiring 2 DC motor (id: motor1, motor2), sensor ultrasonik HC-SR04 (id: hc1), dan 1 LED indikator (id: led1) dengan resistor seri 220 ohm (id: r1). " +
		"2) Update src/main.cpp agar memakai pin GPIO yang persis sama dengan wiring tersebut (tidak perlu jalankan pio_build). " +
		"3) Jalankan sim_erc_check(autoFix=true, includeCode=true) dan perbaiki jika masih ada warning sampai 0 warning. " +
		"4) Gunakan sim_scene3d (panggil guide dulu lalu apply) untuk membuat scene 3D arena obstacle-avoiding (scene.tsx) yang ter-bind ke motor1, motor2, hc1, dan led1."

	blocks, chips := a.buildAgentPromptBlocks(userPrompt)
	t.Logf("Prompt context chips injected: %v", chips)

	stopReason, err := sess.Prompt(ctx, blocks)
	if err != nil {
		t.Fatalf("ACP Prompt failed: %v (stderr=%v)", err, stderrLines)
	}
	t.Logf("ACP Prompt completed: stopReason=%s | mcpCalls=%d | acpTools=%d", stopReason, len(mcpCalls), len(acpToolTitles))
	t.Logf("MCP tools invoked:\n  - %s", strings.Join(mcpCalls, "\n  - "))
	t.Logf("Assistant reply:\n%s", replyText.String())

	// 5. Inspect & verify generated files on disk!
	diagRaw, err := os.ReadFile(filepath.Join(dir, "lioslab.json"))
	if err != nil {
		t.Fatalf("expected lioslab.json generated on disk: %v", err)
	}
	t.Logf("--- Generated lioslab.json ---\n%s", string(diagRaw))

	var diag sim.Diagram
	if err := json.Unmarshal(diagRaw, &diag); err != nil {
		t.Fatalf("invalid lioslab.json JSON: %v", err)
	}

	mainCppRaw, err := os.ReadFile(filepath.Join(dir, "src", "main.cpp"))
	if err != nil {
		t.Fatalf("expected src/main.cpp: %v", err)
	}
	t.Logf("--- Generated src/main.cpp ---\n%s", string(mainCppRaw))

	sceneRaw, err := os.ReadFile(filepath.Join(dir, "scene.tsx"))
	if err != nil {
		t.Fatalf("expected scene.tsx generated on disk: %v", err)
	}
	t.Logf("--- Generated scene.tsx ---\n%s", string(sceneRaw))

	// 6. Strict automated quality checks on generated outputs:
	// 6a. Verify required MCP tools were actually invoked
	joinedCalls := strings.Join(mcpCalls, "\n")
	for _, wantTool := range []string{"sim_apply_circuit", "sim_erc_check", "sim_scene3d"} {
		if !strings.Contains(joinedCalls, wantTool) {
			t.Errorf("expected real ACP agent to invoke MCP tool %q, calls were:\n%s", wantTool, joinedCalls)
		}
	}

	// 6b. Verify circuit ERC has 0 warnings
	ercRep := sim.ValidateAndFixCircuit(&diag, false)
	if !ercRep.OK {
		t.Errorf("generated lioslab.json still has ERC warnings: %v", ercRep.Warnings)
	}
	partIDs := map[string]string{}
	for _, p := range diag.Parts {
		partIDs[p.ID] = p.Type
	}
	for id, wantType := range map[string]string{
		"motor1": "motor",
		"motor2": "motor",
		"hc1":    "hc-sr04",
		"led1":   "led",
		"r1":     "resistor",
	} {
		if gotType, ok := partIDs[id]; !ok {
			t.Errorf("missing expected part id=%q (type=%q) in lioslab.json; got=%v", id, wantType, partIDs)
		} else if gotType != wantType {
			t.Errorf("part %q has type=%q, want %q", id, gotType, wantType)
		}
	}

	// 6c. Verify firmware-vs-wiring code check extracts firmware pins and has 0 warnings
	codeRep := sim.ValidateFirmwareCode(dir, &diag, "lioslab-wpa", "")
	if len(codeRep.CodePins) < 5 {
		t.Errorf("expected at least 5 firmware pins parsed from src/main.cpp, got %v", codeRep.CodePins)
	}
	if !codeRep.OK {
		t.Errorf("generated src/main.cpp has firmware-vs-wiring warnings: %v (codePins=%v wiredPins=%v)",
			codeRep.Warnings, codeRep.CodePins, codeRep.WiredPins)
	}

	// 6d. Verify scene.tsx passes ValidateSceneTSX, binds all 4 hardware IDs, and parses as valid TSX
	sceneCode := string(sceneRaw)
	ok, warns, errMsg := sim3d.ValidateSceneTSX(sceneCode)
	if !ok || errMsg != "" {
		t.Errorf("ValidateSceneTSX failed: ok=%v err=%s warns=%v", ok, errMsg, warns)
	}
	if len(warns) > 0 {
		t.Errorf("ValidateSceneTSX returned warnings: %v", warns)
	}
	for _, bindID := range []string{"motor1", "motor2", "hc1", "led1"} {
		if !strings.Contains(sceneCode, bindID) {
			t.Errorf("expected scene.tsx to bind 2D part ID %q", bindID)
		}
	}

	// 6e. Transpile-check scene.tsx using bun (classic h/Fragment JSX matching robot3d's compiler)
	if bunPath, err := exec.LookPath("bun"); err == nil {
		cmd := exec.Command(bunPath, "build",
			filepath.Join(dir, "scene.tsx"),
			"--external", "lioslab/3d",
			"--jsx-runtime", "classic",
			"--jsx-factory", "h",
			"--jsx-fragment", "Fragment",
			"--outfile", filepath.Join(dir, "scene.out.js"),
		)
		if out, berr := cmd.CombinedOutput(); berr != nil {
			t.Errorf("scene.tsx failed bun TSX compile check: %v\n%s", berr, string(out))
		} else {
			t.Logf("scene.tsx passed bun TSX compile check cleanly!")
		}
	}
}

// TestRealACPAntigravityNeonRobotArm tests a live Antigravity ACP session explicitly pinned to a
// Neon model, generating a 2-DOF Smart Robotic Arm Sorting Station (2 servos + SSD1306 OLED +
// tactile button + LED+resistor + firmware + ERC audit + 3D Studio scene.tsx).
func TestRealACPAntigravityNeonRobotArm(t *testing.T) {
	if os.Getenv("LIOSIDE_REAL_ACP") != "1" {
		t.Skip("set LIOSIDE_REAL_ACP=1 to run live ACP Neon integration test")
	}

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "platformio.ini"), []byte(`[env:esp32-s3-devkitc-1]
platform = espressif32
board = esp32-s3-devkitc-1
framework = arduino
monitor_speed = 115200
`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "src", "main.cpp"), []byte(`#include <Arduino.h>
void setup() { Serial.begin(115200); }
void loop() { delay(100); }
`), 0o644)

	// Install repo skill into the temp workspace
	repoSkillPath := filepath.Join("..", "..", ".agents", "skills", "lioside-simulator-wiring", "SKILL.md")
	if rawSkill, err := os.ReadFile(repoSkillPath); err == nil {
		dstSkill := filepath.Join(dir, ".agents", "skills", "lioside-simulator-wiring", "SKILL.md")
		_ = os.MkdirAll(filepath.Dir(dstSkill), 0o755)
		_ = os.WriteFile(dstSkill, rawSkill, 0o644)
	}

	prefs := config.DefaultState()
	prefs.AgentYoloMode = true
	prefs.AgentAutoApproveRead = true

	a := &App{
		ProjectDir:  dir,
		ProjectName: "NeonRobotArm",
		ActiveEnv:   "esp32-s3-devkitc-1",
		Prefs:       prefs,
		Config: &pio.ProjectConfig{
			Envs: []pio.EnvConfig{{Name: "esp32-s3-devkitc-1", Board: "esp32-s3-devkitc-1"}},
		},
		Sim:   newSimState(),
		Agent: newAgentState(acp.PresetConfig{}, "antigravity"),
	}
	a.SyncSimDiagramForWorkspace()
	defer a.CloseSim3D()
	defer func() {
		if a.Agent.MCPServer != nil {
			_ = a.Agent.MCPServer.Close()
		}
		a.releaseAllAgentTerminals()
	}()

	profile := acp.FindProvider(acp.DiscoverProviders(acp.PresetConfig{}), "antigravity")
	if !profile.Available {
		t.Fatalf("Antigravity ACP CLI (agy) not found")
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(t.TempDir(), "lioside-test-bin")
	buildCmd := exec.Command("go", "build", "-o", binPath, "./cmd/lioside")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if bout, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("failed to build lioside binary: %v\n%s", berr, string(bout))
	}

	var mu sync.Mutex
	var mcpCalls []string
	var replyText strings.Builder
	var stderrLines []string

	mcpSrv, err := acp.StartMCPServer(func(ctx context.Context, name string, args map[string]any) (string, error) {
		rawArgs, _ := json.Marshal(args)
		out, callErr := a.executeEmbeddedTool(ctx, name, args)
		mu.Lock()
		mcpCalls = append(mcpCalls, name+"("+string(rawArgs)+")")
		mu.Unlock()
		preview := out
		if len(preview) > 220 {
			preview = preview[:220] + "..."
		}
		t.Logf("[MCP] %s -> err=%v out=%s", name, callErr, strings.ReplaceAll(preview, "\n", " | "))
		return out, callErr
	})
	if err != nil {
		t.Fatalf("StartMCPServer failed: %v", err)
	}
	a.Agent.MCPServer = mcpSrv
	rawMCP, _ := json.Marshal(acp.MCPServerStdio{
		Name:    "lioside",
		Command: binPath,
		Args:    []string{"--mcp-bridge", mcpSrv.URL()},
		Env:     []acp.EnvVar{},
	})
	profile.MCPServers = []json.RawMessage{rawMCP}

	callbacks := a.makeACPCallbacks(nil)
	callbacks.OnUpdate = func(ev acp.UpdateEvent) {
		if ev.Kind == acp.UpdateTextChunk {
			mu.Lock()
			replyText.WriteString(ev.Text)
			mu.Unlock()
		}
	}
	callbacks.OnStderr = func(line string) {
		if strings.TrimSpace(line) != "" {
			mu.Lock()
			stderrLines = append(stderrLines, line)
			mu.Unlock()
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	sess, err := acp.StartStdioSession(ctx, profile, dir, callbacks)
	if err != nil {
		t.Fatalf("StartStdioSession failed: %v (stderr=%v)", err, stderrLines)
	}
	defer sess.Close()

	// Discover config options & explicitly pin Antigravity ACP to a Neon model!
	selectedModel := ""
	opts := sess.ConfigOptions()
	for _, opt := range opts {
		var choiceNames []string
		for _, ch := range opt.Choices {
			choiceNames = append(choiceNames, ch.Name+" ("+ch.Value+")")
		}
		t.Logf("ACP ConfigOption id=%q category=%q current=%q choices=%v", opt.ID, opt.Category, opt.CurrentValue, choiceNames)
		if opt.Category == "model" || strings.EqualFold(opt.ID, "model") {
			for _, ch := range opt.Choices {
				if strings.Contains(strings.ToLower(ch.Name+" "+ch.Value), "neon") {
					updated, serr := sess.SetConfigOption(ctx, opt.ID, ch.Value)
					if serr != nil {
						t.Fatalf("SetConfigOption(%s=%s) failed: %v", opt.ID, ch.Value, serr)
					}
					selectedModel = ch.Name + " (" + ch.Value + ")"
					for _, uo := range updated {
						if uo.ID == opt.ID {
							t.Logf("Switched model to: %s (current=%s)", selectedModel, uo.CurrentValue)
						}
					}
					break
				}
			}
		}
	}
	if selectedModel == "" {
		t.Fatalf("no Neon model choice found in ACP ConfigOptions")
	}

	// Natural creative prompt — let Neon use skills + MCP tools autonomously!
	userPrompt := "Buatkan proyek Smart 2-DOF Robotic Arm Sorting Station di ESP32-S3: " +
		"pasang 2 servo (servo1 untuk base, servo2 untuk elbow), 1 layar OLED SSD1306 (oled1) untuk menampilkan sudut servo dan status mode, " +
		"1 tombol tactile (btn1) untuk toggle mode Auto-Sort / Standby, dan 1 LED status (led1) lengkap dengan resistor seri 220 ohm (r1). " +
		"Wiring semuanya di simulator Lioside, tulis firmware lengkap di src/main.cpp sesuai pin wiring (tidak perlu jalankan pio_build), " +
		"pastikan ERC dan code check 0 warning, lalu buat scene 3D robot arm (scene.tsx) dengan 2 sendi SG90, layar OLED live, LED status, dan beberapa kubus pickup dinamis."

	blocks, chips := a.buildAgentPromptBlocks(userPrompt)
	t.Logf("Prompt context chips: %v | Model: %s", chips, selectedModel)

	stopReason, err := sess.Prompt(ctx, blocks)
	if err != nil {
		t.Fatalf("ACP Prompt failed: %v (stderr=%v)", err, stderrLines)
	}
	t.Logf("ACP Neon Prompt completed: stopReason=%s | mcpCalls=%d", stopReason, len(mcpCalls))
	t.Logf("MCP tools invoked:\n  - %s", strings.Join(mcpCalls, "\n  - "))
	t.Logf("Assistant reply:\n%s", replyText.String())

	diagRaw, err := os.ReadFile(filepath.Join(dir, "lioslab.json"))
	if err != nil {
		t.Fatalf("missing lioslab.json: %v", err)
	}
	t.Logf("--- Generated lioslab.json ---\n%s", string(diagRaw))
	var diag sim.Diagram
	if err := json.Unmarshal(diagRaw, &diag); err != nil {
		t.Fatalf("invalid lioslab.json: %v", err)
	}

	mainCppRaw, err := os.ReadFile(filepath.Join(dir, "src", "main.cpp"))
	if err != nil {
		t.Fatalf("missing src/main.cpp: %v", err)
	}
	t.Logf("--- Generated src/main.cpp ---\n%s", string(mainCppRaw))

	sceneRaw, err := os.ReadFile(filepath.Join(dir, "scene.tsx"))
	if err != nil {
		t.Fatalf("missing scene.tsx: %v", err)
	}
	t.Logf("--- Generated scene.tsx ---\n%s", string(sceneRaw))

	// Strict validations
	ercRep := sim.ValidateAndFixCircuit(&diag, false)
	if !ercRep.OK {
		t.Errorf("ERC warnings on generated circuit: %v", ercRep.Warnings)
	}
	partTypes := map[string]string{}
	for _, p := range diag.Parts {
		partTypes[p.ID] = p.Type
	}
	for id, wantType := range map[string]string{
		"servo1": "servo",
		"servo2": "servo",
		"oled1":  "ssd1306",
		"btn1":   "button",
		"led1":   "led",
		"r1":     "resistor",
	} {
		if got := partTypes[id]; got != wantType {
			t.Errorf("part %q: got type %q, want %q (all=%v)", id, got, wantType, partTypes)
		}
	}

	codeRep := sim.ValidateFirmwareCode(dir, &diag, "lioslab-wpa", "")
	t.Logf("CodeCheck: ok=%v codePins=%v wiredPins=%v warnings=%v", codeRep.OK, codeRep.CodePins, codeRep.WiredPins, codeRep.Warnings)
	if !codeRep.OK {
		t.Errorf("firmware-vs-wiring warnings: %v", codeRep.Warnings)
	}

	sceneCode := string(sceneRaw)
	ok, warns, errMsg := sim3d.ValidateSceneTSX(sceneCode)
	if !ok || errMsg != "" || len(warns) > 0 {
		t.Errorf("ValidateSceneTSX issues: ok=%v err=%q warns=%v", ok, errMsg, warns)
	}
	for _, mustContain := range []string{"<Arena", "<SG90", "servo1", "servo2", "oled1", "led1"} {
		if !strings.Contains(sceneCode, mustContain) {
			t.Errorf("expected scene.tsx to contain %q", mustContain)
		}
	}
	if bunPath, err := exec.LookPath("bun"); err == nil {
		cmd := exec.Command(bunPath, "build",
			filepath.Join(dir, "scene.tsx"),
			"--external", "lioslab/3d",
			"--jsx-runtime", "classic",
			"--jsx-factory", "h",
			"--jsx-fragment", "Fragment",
			"--outfile", filepath.Join(dir, "scene.out.js"),
		)
		if out, berr := cmd.CombinedOutput(); berr != nil {
			t.Errorf("scene.tsx failed bun TSX compile check: %v\n%s", berr, string(out))
		} else {
			t.Logf("scene.tsx passed bun TSX compile check cleanly!")
		}
	}
}

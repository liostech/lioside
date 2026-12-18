package pio

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAndEditINI(t *testing.T) {
	dir := t.TempDir()
	iniPath := filepath.Join(dir, "platformio.ini")
	initial := `[platformio]
default_envs = esp32dev

[env:esp32dev]
platform = espressif32
board = esp32dev
framework = arduino
monitor_speed = 115200
lib_deps =
    bblanchon/ArduinoJson
`
	if err := os.WriteFile(iniPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := ParseINI(iniPath)
	if err != nil {
		t.Fatalf("ParseINI failed: %v", err)
	}
	if len(cfg.Envs) != 1 || cfg.Envs[0].Board != "esp32dev" || cfg.Envs[0].MonitorSpeed != 115200 {
		t.Fatalf("unexpected parsed env: %+v", cfg.Envs)
	}
	if len(cfg.Envs[0].LibDeps) != 1 || cfg.Envs[0].LibDeps[0] != "bblanchon/ArduinoJson" {
		t.Fatalf("unexpected lib_deps: %+v", cfg.Envs[0].LibDeps)
	}

	if err := AddLibDep(iniPath, "esp32dev", "knolleary/PubSubClient"); err != nil {
		t.Fatalf("AddLibDep failed: %v", err)
	}
	if err := AppendEnv(iniPath, EnvConfig{Name: "uno", Platform: "atmelavr", Board: "uno", Framework: "arduino"}); err != nil {
		t.Fatalf("AppendEnv failed: %v", err)
	}

	cfg2, err := ParseINI(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg2.Envs) != 2 {
		t.Fatalf("expected 2 envs, got %d", len(cfg2.Envs))
	}
	if len(cfg2.Envs[0].LibDeps) != 2 {
		t.Fatalf("expected 2 lib_deps, got %+v", cfg2.Envs[0].LibDeps)
	}

	if err := RemoveLibDep(iniPath, "esp32dev", "knolleary/PubSubClient", "PubSubClient"); err != nil {
		t.Fatalf("RemoveLibDep failed: %v", err)
	}
	cfg3, err := ParseINI(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg3.Envs[0].LibDeps) != 1 || cfg3.Envs[0].LibDeps[0] != "bblanchon/ArduinoJson" {
		t.Fatalf("expected only ArduinoJson after remove, got %+v", cfg3.Envs[0].LibDeps)
	}
}

func TestCreateProjectAndScan(t *testing.T) {
	parent := t.TempDir()
	// Use client with empty binPath to test offline fast scaffold deterministically
	c := &Client{}
	dir, err := c.CreateProject(context.Background(), CreateProjectOptions{
		Name:         "blink-test",
		ParentDir:    parent,
		Board:        "esp32-s3-devkitc-1",
		Framework:    "arduino",
		Template:     "blink",
		MonitorSpeed: 115200,
	}, nil)
	if err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	iniBytes, err := os.ReadFile(filepath.Join(dir, "platformio.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(iniBytes), "board = esp32-s3-devkitc-1") {
		t.Fatalf("unexpected platformio.ini: %s", iniBytes)
	}
	nodes, err := ScanWorkspaceFiles(dir)
	if err != nil || len(nodes) == 0 {
		t.Fatalf("ScanWorkspaceFiles failed: err=%v len=%d", err, len(nodes))
	}
}

func TestParseCompilerDiagnosticsAndMetrics(t *testing.T) {
	log := `Compiling .pio/build/esp32dev/src/main.cpp.o
src/main.cpp:14:9: error: 'Serial1' was not declared in this scope
src/main.cpp:20:5: warning: unused variable 'x'
RAM:   [==        ]  15.3% (used 50120 bytes from 327680 bytes)
Flash: [===       ]  28.4% (used 372412 bytes from 1310720 bytes)`

	diags := ParseCompilerDiagnostics("/tmp/demo", log)
	if len(diags) != 2 {
		t.Fatalf("expected 2 diagnostics, got %d: %+v", len(diags), diags)
	}
	if diags[0].Line != 13 || diags[0].Col != 8 {
		t.Fatalf("expected 0-based line 13 col 8, got %d:%d", diags[0].Line, diags[0].Col)
	}

	m := ParseBuildMetrics(log)
	if !m.HasRAM || !m.HasFlash {
		t.Fatalf("expected both RAM and Flash metrics: %+v", m)
	}
	if m.RAM.UsedBytes != 50120 || m.Flash.UsedBytes != 372412 {
		t.Fatalf("unexpected byte counts: %+v", m)
	}
}

func TestParseProgress(t *testing.T) {
	cases := []struct {
		line       string
		wantPct    bool
		minPct     float64
		wantSubstr string
	}{
		{"Downloading 0% 10% 20% 30% 40% 50% 60% 70% 80%", true, 0.79, "80%"},
		{"Unpacking 0% 20% 40%", true, 0.39, "40%"},
		{"Writing at 0x00010000... (42 %)", true, 0.41, "42%"},
		{"Tool Manager: Installing platformio/toolchain-riscv32-esp @ 15.2.0", false, -1, "Installing platformio/toolchain-riscv32-esp"},
		{"Compiling .pio/build/esp32dev/src/main.cpp.o", false, -1, "Compiling main.cpp.o"},
	}
	for _, tc := range cases {
		p, ok := ParseProgress(tc.line)
		if !ok {
			t.Fatalf("expected ParseProgress match for %q", tc.line)
		}
		if p.HasPercent != tc.wantPct {
			t.Fatalf("%q: HasPercent=%v want %v", tc.line, p.HasPercent, tc.wantPct)
		}
		if tc.wantPct && p.Progress < tc.minPct {
			t.Fatalf("%q: Progress=%v want >= %v", tc.line, p.Progress, tc.minPct)
		}
		if !strings.Contains(p.Stage, tc.wantSubstr) {
			t.Fatalf("%q: Stage=%q want substr %q", tc.line, p.Stage, tc.wantSubstr)
		}
	}

	doneP, ok := ParseProgress("Tool Manager: toolchain-atmelavr@1.70300.191015 has been installed!")
	if !ok || doneP.PackageDone != "toolchain-atmelavr@1.70300.191015" {
		t.Fatalf("expected PackageDone parsed, got %+v ok=%v", doneP, ok)
	}
	instP, ok := ParseProgress("Platform Manager: Installing atmelavr")
	if !ok || instP.Package != "atmelavr" {
		t.Fatalf("expected Package=atmelavr, got %+v ok=%v", instP, ok)
	}
}

func TestSanitizeCompileDB(t *testing.T) {
	dir := t.TempDir()
	raw := `[{"directory":"` + filepath.ToSlash(dir) + `","command":"xtensa-esp32-elf-g++ -mlongcalls -mdisable-hardware-atomics -mfix-esp32-psram-cache-issue -mfix-esp32-psram-cache-strategy=memw -mno-target-align -fstrict-volatile-bitfields -fno-tree-switch-conversion -std=gnu++26 -std=gnu++2a -DESP32=1 -c src/main.cpp","file":"src/main.cpp"}]`
	if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SanitizeCompileDB(dir); err != nil {
		t.Fatalf("SanitizeCompileDB failed: %v", err)
	}
	outBytes, err := os.ReadFile(filepath.Join(dir, "compile_commands.json"))
	if err != nil {
		t.Fatal(err)
	}
	out := string(outBytes)
	for _, forbidden := range []string{"-mlongcalls", "-mdisable-hardware-atomics", "-mfix-esp32-psram-cache-issue", "-mno-target-align", "-fstrict-volatile-bitfields", "-fno-tree-switch-conversion", "-std=gnu++26"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("expected %s to be stripped from compile_commands.json, got:\n%s", forbidden, out)
		}
	}
	if !strings.Contains(out, "-DESP32=1") || !strings.Contains(out, "-std=gnu++2a") {
		t.Fatalf("expected valid flags preserved, got:\n%s", out)
	}
}

func TestSearchLibrariesLive(t *testing.T) {
	c := NewClient()
	libs, err := c.SearchLibraries(context.Background(), "LovyanGFX")
	if err != nil {
		t.Skipf("registry unreachable offline: %v", err)
	}
	found := false
	for _, l := range libs {
		if strings.EqualFold(l.Name, "LovyanGFX") && l.Owner == "lovyan03" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected lovyan03/LovyanGFX in search results, got %+v", libs)
	}
}

func TestParseTestOutputAndStarter(t *testing.T) {
	dir := t.TempDir()
	path, err := CreateStarterTest(dir, "arduino")
	if err != nil {
		t.Fatalf("CreateStarterTest failed: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("starter test missing: %v", err)
	}
	suites := DiscoverTestSuites(dir)
	if len(suites) != 1 || suites[0] != "test_basic" {
		t.Fatalf("expected [test_basic], got %+v", suites)
	}

	sample := `test/test_basic/test_main.cpp:12:test_led_pin_defined    [PASSED]
test/test_basic/test_main.cpp:18: Expected 4 Was 5
test/test_basic/test_main.cpp:18:test_sanity_math        [FAILED]
test/test_basic/test_main.cpp:22:test_skipped            [IGNORED]`
	sum, diags := ParseTestOutput(dir, sample)
	if sum.Passed != 1 || sum.Failed != 1 || sum.Ignored != 1 {
		t.Fatalf("unexpected test summary: %+v", sum)
	}
	if len(diags) != 1 || !strings.Contains(diags[0].Message, "Expected 4 Was 5") {
		t.Fatalf("expected failed test diagnostic with message, got %+v", diags)
	}
}

func TestCheckInstallPreflight(t *testing.T) {
	pre := CheckInstallPreflight()
	if pre.TargetPath == "" {
		t.Fatal("expected non-empty TargetPath")
	}
}

func TestParsePIOVersionOutputStripsPythonWarnings(t *testing.T) {
	noisy := `/Users/hanif/.platformio/penv/lib/python3.9/site-packages/urllib3/__init__.py:35: NotOpenSSLWarning: urllib3 v2 only supports OpenSSL 1.1.1+, currently the 'ssl' module is compiled with 'LibreSSL 2.8.3'. See: https://github.com/urllib3/urllib3/issues/3020
  warnings.warn(
PlatformIO Core, version 6.2.0
`
	got := parsePIOVersionOutput(noisy)
	if got != "PlatformIO Core, version 6.2.0" {
		t.Fatalf("parsePIOVersionOutput() = %q, want %q", got, "PlatformIO Core, version 6.2.0")
	}
}

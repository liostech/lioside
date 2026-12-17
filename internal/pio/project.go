package pio

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// EnvConfig represents one [env:<name>] section in platformio.ini.
type EnvConfig struct {
	Name         string
	Platform     string
	Board        string
	Framework    string
	MonitorSpeed int
	UploadSpeed  int
	UploadPort   string
	MonitorPort  string
	DebugTool    string
	LibDeps      []string
	BuildFlags   []string
	Extra        map[string]string
}

// ProjectConfig represents a parsed platformio.ini file.
type ProjectConfig struct {
	Path        string
	DefaultEnvs []string
	Envs        []EnvConfig
}

// FileNode represents an entry in the workspace file tree.
type FileNode struct {
	Path  string
	Rel   string
	Name  string
	IsDir bool
	Kids  []*FileNode
}

// CreateProjectOptions defines parameters for scaffolding a new embedded project.
type CreateProjectOptions struct {
	Name         string
	ParentDir    string
	Board        string
	Platform     string
	Framework    string
	MonitorSpeed int
	Template     string // "blink", "serial", "sensor", "empty"
}

// ParseINI parses platformio.ini into structured environment configs.
func ParseINI(path string) (*ProjectConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	cfg := &ProjectConfig{Path: path}
	var section string
	var curEnv *EnvConfig
	var lastKey string

	flushEnv := func() {
		if curEnv != nil {
			cfg.Envs = append(cfg.Envs, *curEnv)
			curEnv = nil
		}
	}

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		raw := scanner.Text()
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// Multi-line continuation value (indented line after a key)
		if (strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t")) && lastKey != "" && curEnv != nil {
			val := strings.TrimSpace(raw)
			if val == "" {
				continue
			}
			switch lastKey {
			case "lib_deps":
				curEnv.LibDeps = append(curEnv.LibDeps, val)
			case "build_flags":
				curEnv.BuildFlags = append(curEnv.BuildFlags, val)
			default:
				curEnv.Extra[lastKey] = strings.TrimSpace(curEnv.Extra[lastKey] + "\n" + val)
			}
			continue
		}

		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			flushEnv()
			lastKey = ""
			section = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			if strings.HasPrefix(section, "env:") {
				curEnv = &EnvConfig{
					Name:  strings.TrimPrefix(section, "env:"),
					Extra: make(map[string]string),
				}
			}
			continue
		}

		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		lastKey = key

		if section == "platformio" && key == "default_envs" {
			for _, part := range strings.Split(val, ",") {
				if e := strings.TrimSpace(part); e != "" {
					cfg.DefaultEnvs = append(cfg.DefaultEnvs, e)
				}
			}
			continue
		}

		if curEnv == nil {
			continue
		}
		switch key {
		case "platform":
			curEnv.Platform = val
		case "board":
			curEnv.Board = val
		case "framework":
			curEnv.Framework = val
		case "monitor_speed":
			if n, err := strconv.Atoi(val); err == nil {
				curEnv.MonitorSpeed = n
			}
		case "upload_speed":
			if n, err := strconv.Atoi(val); err == nil {
				curEnv.UploadSpeed = n
			}
		case "upload_port":
			curEnv.UploadPort = val
		case "monitor_port":
			curEnv.MonitorPort = val
		case "debug_tool":
			curEnv.DebugTool = val
		case "lib_deps":
			if val != "" {
				for _, dep := range strings.Split(val, ",") {
					if d := strings.TrimSpace(dep); d != "" {
						curEnv.LibDeps = append(curEnv.LibDeps, d)
					}
				}
			}
		case "build_flags":
			if val != "" {
				curEnv.BuildFlags = append(curEnv.BuildFlags, val)
			}
		default:
			curEnv.Extra[key] = val
		}
	}
	flushEnv()
	return cfg, scanner.Err()
}

// AppendEnv appends a new [env:<name>] block to platformio.ini.
// Returns an error if an environment with the same name already exists.
func AppendEnv(iniPath string, env EnvConfig) error {
	if env.Name == "" {
		env.Name = sanitizeEnvName(env.Board)
	}
	if cfg, err := ParseINI(iniPath); err == nil {
		for _, existing := range cfg.Envs {
			if existing.Name == env.Name {
				return fmt.Errorf("environment [env:%s] already exists in platformio.ini", env.Name)
			}
		}
	}
	if env.MonitorSpeed == 0 {
		env.MonitorSpeed = 115200
	}
	var b strings.Builder
	b.WriteString("\n[env:")
	b.WriteString(env.Name)
	b.WriteString("]\n")
	if env.Platform != "" {
		fmt.Fprintf(&b, "platform = %s\n", env.Platform)
	}
	if env.Board != "" {
		fmt.Fprintf(&b, "board = %s\n", env.Board)
	}
	if env.Framework != "" {
		fmt.Fprintf(&b, "framework = %s\n", env.Framework)
	}
	fmt.Fprintf(&b, "monitor_speed = %d\n", env.MonitorSpeed)
	if env.UploadPort != "" && env.UploadPort != "auto" {
		fmt.Fprintf(&b, "upload_port = %s\n", env.UploadPort)
	}
	if env.DebugTool != "" {
		fmt.Fprintf(&b, "debug_tool = %s\n", env.DebugTool)
	}

	existing, err := os.ReadFile(iniPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	content := strings.TrimRight(string(existing), "\n")
	if content != "" {
		content += "\n"
	}
	content += b.String()
	return os.WriteFile(iniPath, []byte(content), 0o644)
}

// AddLibDep inserts a library dependency into the target [env:<envName>] section of platformio.ini.
func AddLibDep(iniPath, envName, libSpec string) error {
	data, err := os.ReadFile(iniPath)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	targetSection := "[env:" + envName + "]"
	inTarget := false
	foundTarget := false
	inserted := false
	var out []string

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if inTarget && !inserted {
				out = append(out, "lib_deps =", "    "+libSpec)
				inserted = true
			}
			inTarget = (envName == "" && strings.HasPrefix(trimmed, "[env:")) || trimmed == targetSection
			if inTarget {
				foundTarget = true
			}
			out = append(out, line)
			continue
		}
		if inTarget && strings.HasPrefix(trimmed, "lib_deps") && strings.Contains(trimmed, "=") && !inserted {
			out = append(out, line)
			// Check if already listed in continuation lines
			already := strings.Contains(trimmed, libSpec)
			for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
				i++
				if strings.TrimSpace(lines[i]) == libSpec {
					already = true
				}
				out = append(out, lines[i])
			}
			if !already {
				out = append(out, "    "+libSpec)
			}
			inserted = true
			continue
		}
		out = append(out, line)
	}
	if inTarget && !inserted {
		out = append(out, "lib_deps =", "    "+libSpec)
		inserted = true
	}
	if !foundTarget {
		return fmt.Errorf("environment %q not found in platformio.ini", envName)
	}
	return os.WriteFile(iniPath, []byte(strings.Join(out, "\n")), 0o644)
}

// AddBuildFlag inserts a compiler flag into build_flags of [env:<envName>] if not already present.
func AddBuildFlag(iniPath, envName, flag string) error {
	data, err := os.ReadFile(iniPath)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	targetSection := "[env:" + envName + "]"
	inTarget := false
	foundTarget := false
	inserted := false
	var out []string

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if inTarget && !inserted {
				out = append(out, "build_flags =", "    "+flag)
				inserted = true
			}
			inTarget = (envName == "" && strings.HasPrefix(trimmed, "[env:")) || trimmed == targetSection
			if inTarget {
				foundTarget = true
			}
			out = append(out, line)
			continue
		}
		if inTarget && strings.HasPrefix(trimmed, "build_flags") && strings.Contains(trimmed, "=") && !inserted {
			out = append(out, line)
			already := strings.Contains(trimmed, flag)
			for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
				i++
				if strings.TrimSpace(lines[i]) == flag {
					already = true
				}
				out = append(out, lines[i])
			}
			if !already {
				out = append(out, "    "+flag)
			}
			inserted = true
			continue
		}
		out = append(out, line)
	}
	if inTarget && !inserted {
		out = append(out, "build_flags =", "    "+flag)
	}
	if !foundTarget {
		return fmt.Errorf("environment %q not found in platformio.ini", envName)
	}
	return os.WriteFile(iniPath, []byte(strings.Join(out, "\n")), 0o644)
}

// EnsureLVGLConfig creates include/lv_conf.h from LVGL's lv_conf_template.h (enabling #if 1)
// and adds -DLV_CONF_INCLUDE_SIMPLE + -Iinclude to platformio.ini so LVGL compiles out of the box.
func EnsureLVGLConfig(projectDir, envName string) (bool, error) {
	if projectDir == "" {
		return false, nil
	}
	dest := filepath.Join(projectDir, "include", "lv_conf.h")
	created := false
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		var tmplPath string
		candidates := []string{
			filepath.Join(projectDir, ".pio", "libdeps", envName, "lvgl", "lv_conf_template.h"),
		}
		if glob, _ := filepath.Glob(filepath.Join(projectDir, ".pio", "libdeps", "*", "lvgl*", "lv_conf_template.h")); len(glob) > 0 {
			candidates = append(candidates, glob...)
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				tmplPath = c
				break
			}
		}
		if tmplPath == "" {
			return false, nil
		}
		raw, err := os.ReadFile(tmplPath)
		if err != nil {
			return false, err
		}
		// Enable LVGL config: change the first `#if 0` guard to `#if 1`
		content := strings.Replace(string(raw), "#if 0 /*Set it to \"1\" to enable content*/", "#if 1 /*Enabled by lioside*/", 1)
		if content == string(raw) {
			content = strings.Replace(content, "#if 0", "#if 1", 1)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return false, err
		}
		if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
			return false, err
		}
		created = true
	}

	iniPath := filepath.Join(projectDir, "platformio.ini")
	_ = AddBuildFlag(iniPath, envName, "-DLV_CONF_INCLUDE_SIMPLE")
	_ = AddBuildFlag(iniPath, envName, "-Iinclude")
	return created, nil
}

// HasLVGLDep reports whether the given environment declares lvgl in lib_deps.
func HasLVGLDep(cfg *ProjectConfig, envName string) bool {
	if cfg == nil {
		return false
	}
	for _, e := range cfg.Envs {
		if envName != "" && e.Name != envName {
			continue
		}
		for _, dep := range e.LibDeps {
			low := strings.ToLower(strings.TrimSpace(dep))
			if low == "lvgl" || strings.HasPrefix(low, "lvgl/") || strings.HasPrefix(low, "lvgl@") || strings.Contains(low, "/lvgl") {
				return true
			}
		}
	}
	return false
}

// HasLVGLBuildFlag reports whether -DLV_CONF_INCLUDE_SIMPLE is configured for envName.
func HasLVGLBuildFlag(cfg *ProjectConfig, envName string) bool {
	if cfg == nil {
		return false
	}
	for _, e := range cfg.Envs {
		if envName != "" && e.Name != envName {
			continue
		}
		for _, f := range e.BuildFlags {
			if strings.Contains(f, "LV_CONF_INCLUDE_SIMPLE") {
				return true
			}
		}
	}
	return false
}

// RemoveLibDep removes a library dependency matching libSpec or libName (ignoring @version suffixes)
// from the target [env:<envName>] section of platformio.ini.
func RemoveLibDep(iniPath, envName, libSpec, libName string) error {
	data, err := os.ReadFile(iniPath)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	targetSection := "[env:" + envName + "]"
	inTarget := false

	matchesLib := func(entry string) bool {
		clean := strings.TrimSpace(entry)
		if idx := strings.IndexAny(clean, "@^~<>="); idx >= 0 {
			clean = strings.TrimSpace(clean[:idx])
		}
		if clean == "" {
			return false
		}
		return strings.EqualFold(clean, libSpec) || strings.EqualFold(clean, libName)
	}

	var out []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inTarget = (envName == "" && strings.HasPrefix(trimmed, "[env:")) || trimmed == targetSection
			out = append(out, line)
			continue
		}
		if inTarget && strings.HasPrefix(trimmed, "lib_deps") && strings.Contains(trimmed, "=") {
			k, v, _ := strings.Cut(line, "=")
			var keptInline []string
			for _, part := range strings.Split(v, ",") {
				p := strings.TrimSpace(part)
				if p != "" && !matchesLib(p) {
					keptInline = append(keptInline, p)
				}
			}
			var keptMulti []string
			for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
				i++
				if !matchesLib(lines[i]) {
					keptMulti = append(keptMulti, lines[i])
				}
			}
			if len(keptInline) == 0 && len(keptMulti) == 0 {
				// Drop empty lib_deps key cleanly
				continue
			}
			if len(keptInline) > 0 {
				out = append(out, strings.TrimRight(k, " \t")+" = "+strings.Join(keptInline, ", "))
			} else {
				out = append(out, strings.TrimRight(k, " \t")+" =")
			}
			out = append(out, keptMulti...)
			continue
		}
		out = append(out, line)
	}
	return os.WriteFile(iniPath, []byte(strings.Join(out, "\n")), 0o644)
}

// CreateProject initializes a complete PlatformIO embedded project directory.
func (c *Client) CreateProject(ctx context.Context, opts CreateProjectOptions, onLine func(string)) (string, error) {
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		return "", fmt.Errorf("project name is required")
	}
	parent := strings.TrimSpace(opts.ParentDir)
	if parent == "" {
		home, _ := os.UserHomeDir()
		parent = filepath.Join(home, "Documents", "lioside")
	}
	projectDir := filepath.Join(parent, name)
	for _, sub := range []string{"src", "include", "lib", "test"} {
		if err := os.MkdirAll(filepath.Join(projectDir, sub), 0o755); err != nil {
			return "", fmt.Errorf("create project directory: %w", err)
		}
	}

	board := strings.TrimSpace(opts.Board)
	if board == "" {
		board = "esp32dev"
	}
	platform := strings.TrimSpace(opts.Platform)
	if platform == "" {
		platform = InferPlatformForBoard(board)
	}
	framework := strings.TrimSpace(opts.Framework)
	if framework == "" {
		framework = "arduino"
	}
	speed := opts.MonitorSpeed
	if speed == 0 {
		speed = 115200
	}

	// Write clean platformio.ini, starter source, and header immediately so project creation
	// is instant (PlatformIO installs the platform/toolchain automatically on first Build).
	envName := sanitizeEnvName(board)
	iniContent := fmt.Sprintf(`; PlatformIO Project Configuration File
; Generated by lioside
; https://docs.platformio.org/page/projectconf.html

[env:%s]
platform = %s
board = %s
framework = %s
monitor_speed = %d
`, envName, platform, board, framework, speed)

	if err := os.WriteFile(filepath.Join(projectDir, "platformio.ini"), []byte(iniContent), 0o644); err != nil {
		return "", err
	}

	mainFile := "src/main.cpp"
	if framework == "espidf" || framework == "zephyr" || framework == "stm32cube" {
		mainFile = "src/main.c"
	}
	starter := starterSource(opts.Template, framework, board, speed)
	if err := os.WriteFile(filepath.Join(projectDir, mainFile), []byte(starter), 0o644); err != nil {
		return "", err
	}

	header := fmt.Sprintf(`#pragma once

// Project configuration for %s (%s)
#ifndef LED_BUILTIN
#define LED_BUILTIN 2
#endif

#define APP_NAME "%s"
#define APP_BAUD %d
`, name, board, name, speed)
	_ = os.WriteFile(filepath.Join(projectDir, "include", "config.h"), []byte(header), 0o644)
	_ = EnsureClangdConfig(projectDir)

	if onLine != nil {
		onLine("Created lioside embedded project at " + projectDir)
	}
	return projectDir, nil
}

// EnsureClangdConfig writes an embedded-friendly .clangd file if one does not yet exist,
// stripping GCC cross-compiler flags (AVR/Xtensa/ARM) that clangd does not understand.
func EnsureClangdConfig(projectDir string) error {
	if projectDir == "" {
		return nil
	}
	p := filepath.Join(projectDir, ".clangd")
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	const cfg = `# Generated by lioside so clangd works cleanly with PlatformIO cross-compilers (AVR, ESP32, STM32, RP2040).
CompileFlags:
  Remove:
    - -mlongcalls
    - -fstrict-volatile-bitfields
    - -fno-tree-switch-conversion
    - -mtext-section-literals
    - -free
    - -fipa-pta
    - -fno-shrink-wrap
    - -fconserve-stack
    - -mfix-esp32-psram-cache-issue
    - -mfix-esp32-psram-cache-strategy=*
    - -mdisable-hardware-atomics
    - -mno-target-align
    - -mtarget-align
    - -fzero-initialized-in-bss
    - -fsingle-precision-constant
    - -mmcu=*
`
	return os.WriteFile(p, []byte(cfg), 0o644)
}

func starterSource(tmpl, framework, board string, baud int) string {
	if framework == "espidf" {
		return fmt.Sprintf(`#include <stdio.h>
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "driver/gpio.h"
#include "config.h"

void app_main(void) {
    printf("Booting %%s on %s...\n", APP_NAME);
    gpio_reset_pin((gpio_num_t)LED_BUILTIN);
    gpio_set_direction((gpio_num_t)LED_BUILTIN, GPIO_MODE_OUTPUT);

    int tick = 0;
    while (1) {
        gpio_set_level((gpio_num_t)LED_BUILTIN, tick %% 2);
        printf("[%%d] heartbeat\n", tick++);
        vTaskDelay(pdMS_TO_TICKS(1000));
    }
}
`, board)
	}

	switch tmpl {
	case "serial":
		return fmt.Sprintf(`#include <Arduino.h>
#include "config.h"

void setup() {
    Serial.begin(%d);
    while (!Serial && millis() < 2000) {}
    Serial.println();
    Serial.println("=== " APP_NAME " Serial Console ===");
    Serial.println("Type commands and press Enter:");
}

void loop() {
    if (Serial.available()) {
        String line = Serial.readStringUntil('\n');
        line.trim();
        if (line.length() > 0) {
            Serial.print("echo> ");
            Serial.println(line);
        }
    }
}
`, baud)
	case "sensor":
		return fmt.Sprintf(`#include <Arduino.h>
#include "config.h"

static unsigned long lastSampleMs = 0;
static constexpr unsigned long SAMPLE_INTERVAL_MS = 1000;

void setup() {
    Serial.begin(%d);
    pinMode(LED_BUILTIN, OUTPUT);
    Serial.println("[" APP_NAME "] Sensor telemetry initialized");
}

void loop() {
    unsigned long now = millis();
    if (now - lastSampleMs >= SAMPLE_INTERVAL_MS) {
        lastSampleMs = now;
        digitalWrite(LED_BUILTIN, !digitalRead(LED_BUILTIN));
        int raw = analogRead(A0);
        Serial.print("{\"uptime_ms\":");
        Serial.print(now);
        Serial.print(",\"adc\":");
        Serial.print(raw);
        Serial.println("}");
    }
}
`, baud)
	case "empty":
		return fmt.Sprintf(`#include <Arduino.h>
#include "config.h"

void setup() {
    Serial.begin(%d);
}

void loop() {
}
`, baud)
	default: // blink
		return fmt.Sprintf(`#include <Arduino.h>
#include "config.h"

static unsigned long counter = 0;

void setup() {
    pinMode(LED_BUILTIN, OUTPUT);
    Serial.begin(%d);
    Serial.println("lioside firmware ready on %s");
}

void loop() {
    digitalWrite(LED_BUILTIN, HIGH);
    Serial.print("[tick ");
    Serial.print(++counter);
    Serial.println("] LED ON");
    delay(500);

    digitalWrite(LED_BUILTIN, LOW);
    delay(500);
}
`, baud, board)
	}
}

func sanitizeEnvName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := strings.Trim(b.String(), "_-")
	if res == "" {
		return "default"
	}
	return res
}

var ignoredDirs = map[string]bool{
	".git":         true,
	".pio":         true,
	".cache":       true,
	".devbox":      true,
	".vscode":      true,
	".idea":        true,
	"node_modules": true,
	"__pycache__":  true,
}

// ScanWorkspaceFiles builds a clean hierarchical file tree for the project sidebar.
func ScanWorkspaceFiles(root string) ([]*FileNode, error) {
	if root == "" {
		return nil, nil
	}
	return scanDir(root, root, 0)
}

func scanDir(root, dir string, depth int) ([]*FileNode, error) {
	if depth > 8 {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var dirs, files []*FileNode
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() && ignoredDirs[name] {
			continue
		}
		if name == ".DS_Store" {
			continue
		}
		full := filepath.Join(dir, name)
		rel, _ := filepath.Rel(root, full)
		node := &FileNode{
			Path:  full,
			Rel:   rel,
			Name:  name,
			IsDir: e.IsDir(),
		}
		if e.IsDir() {
			kids, _ := scanDir(root, full, depth+1)
			node.Kids = kids
			dirs = append(dirs, node)
		} else {
			files = append(files, node)
		}
	}
	sortByName := func(a, b *FileNode) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	}
	slices.SortFunc(dirs, sortByName)
	slices.SortFunc(files, sortByName)
	return append(dirs, files...), nil
}

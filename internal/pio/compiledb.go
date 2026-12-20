package pio

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/liostech/lioside/internal/procutil"
)

type compileCommandEntry struct {
	Directory string   `json:"directory"`
	Command   string   `json:"command,omitempty"`
	Arguments []string `json:"arguments,omitempty"`
	File      string   `json:"file"`
	Output    string   `json:"output,omitempty"`
}

// gccOnlyFlags lists exact GCC cross-compiler flags rejected by Clang/clangd.
var gccOnlyFlags = map[string]bool{
	"-mlongcalls":                    true,
	"-mdisable-hardware-atomics":     true,
	"-mfix-esp32-psram-cache-issue":  true,
	"-mno-target-align":              true,
	"-mtarget-align":                 true,
	"-mtext-section-literals":        true,
	"-fstrict-volatile-bitfields":    true,
	"-fno-tree-switch-conversion":    true,
	"-free":                          true,
	"-fipa-pta":                      true,
	"-fno-shrink-wrap":               true,
	"-fconserve-stack":               true,
	"-fzero-initialized-in-bss":      true,
	"-fsingle-precision-constant":    true,
	"-freorder-blocks":               true,
	"-fno-jump-tables":               true,
	"-fuse-cxa-atexit":               true,
	"-Wno-error=maybe-uninitialized": true,
	"-Wno-maybe-uninitialized":       true,
	"-Wno-frame-address":             true,
	"-mthumb":                        true,
	"-mno-unaligned-access":          true,
	"-munaligned-access":             true,
	"-mrelax":                        true,
	"-mno-relax":                     true,
	"-mdiv":                          true,
	"-mno-div":                       true,
}

var gccOnlyPrefixes = []string{
	"-mfix-esp32-",
	"-mmcu=",
	"-mcpu=",
	"-march=",
	"-mtune=",
	"-mabi=",
	"-mfpu=",
	"-mfloat-abi=",
	"-specs=",
	"-Wl,",
}

// SanitizeCompileDB post-processes PlatformIO's compile_commands.json so Apple/LLVM clangd
// achieves 0 false-positive diagnostics across ESP32 (Xtensa/RISC-V), AVR, STM32, and RP2040:
//  1. Resolves bare cross-compiler names (e.g. "xtensa-esp32-elf-g++") to their absolute paths
//     inside ~/.platformio/packages so clangd --query-driver=** can inspect them.
//  2. Strips GCC-only flags that clangd rejects ("Unknown argument '-mlongcalls'", etc.).
//  3. Injects the cross-compiler's own system include paths (-isystem) so Newlib/AVR/ARM
//     headers like <sys/reent.h> and <avr/io.h> resolve cleanly without macOS host conflicts.
//  4. Writes a matching .clangd file as an additional safety net.
func SanitizeCompileDB(projectDir string) error {
	if projectDir == "" {
		return nil
	}
	_ = EnsureClangdConfig(projectDir)

	dbPath := filepath.Join(projectDir, "compile_commands.json")
	raw, err := os.ReadFile(dbPath)
	if err != nil {
		return err
	}
	var entries []compileCommandEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}

	compilerCache := map[string]string{}
	sysIncCache := map[string][]string{}

	resolveCompiler := func(name string) string {
		if v, ok := compilerCache[name]; ok {
			return v
		}
		abs := findPIOToolchainBinary(name)
		compilerCache[name] = abs
		return abs
	}

	querySysIncludes := func(compilerPath string, isCXX bool) []string {
		key := compilerPath + "|" + map[bool]string{true: "c++", false: "c"}[isCXX]
		if v, ok := sysIncCache[key]; ok {
			return v
		}
		incs := extractToolchainSystemIncludes(compilerPath, isCXX)
		sysIncCache[key] = incs
		return incs
	}

	for i := range entries {
		e := &entries[i]
		args := e.Arguments
		if len(args) == 0 && e.Command != "" {
			args = splitShellCommand(e.Command)
		}
		if len(args) == 0 {
			continue
		}

		compiler := args[0]
		resolved := resolveCompiler(compiler)
		if resolved != "" {
			compiler = resolved
		}

		isCXX := strings.Contains(strings.ToLower(filepath.Base(compiler)), "++") ||
			strings.HasSuffix(strings.ToLower(e.File), ".cpp") ||
			strings.HasSuffix(strings.ToLower(e.File), ".cc") ||
			strings.HasSuffix(strings.ToLower(e.File), ".cxx")

		// Check if multiple -std= flags exist (PlatformIO ESP32 sometimes emits both -std=gnu++26 and -std=gnu++2a).
		hasFallbackStd := false
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "-std=") && a != "-std=gnu++26" && a != "-std=c++26" {
				hasFallbackStd = true
				break
			}
		}

		cleaned := make([]string, 0, len(args)+12)
		cleaned = append(cleaned, compiler)

		// Preserve clang compatibility: if we inject cross-compiler sysincludes, avoid host macOS libc mixing.
		var sysIncs []string
		if resolved != "" {
			sysIncs = querySysIncludes(resolved, isCXX)
		}

		for _, a := range args[1:] {
			if shouldStripFlag(a) {
				continue
			}
			if a == "-std=gnu++26" || a == "-std=c++26" {
				if hasFallbackStd {
					continue
				}
				a = "-std=gnu++23"
			}
			cleaned = append(cleaned, a)
		}

		// Append cross-compiler's own system include paths explicitly so clangd finds <sys/reent.h>, etc.
		for _, inc := range sysIncs {
			cleaned = append(cleaned, "-isystem", inc)
		}

		e.Arguments = cleaned
		e.Command = ""
	}

	out, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(dbPath, out, 0o644)
}

func shouldStripFlag(arg string) bool {
	if gccOnlyFlags[arg] {
		return true
	}
	for _, p := range gccOnlyPrefixes {
		if strings.HasPrefix(arg, p) {
			return true
		}
	}
	return false
}

func findPIOToolchainBinary(name string) string {
	if name == "" {
		return ""
	}
	if filepath.IsAbs(name) {
		if _, err := os.Stat(name); err == nil {
			return name
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	pkgRoot := filepath.Join(home, ".platformio", "packages")
	matches, _ := filepath.Glob(filepath.Join(pkgRoot, "toolchain-*", "bin", name))
	if len(matches) > 0 {
		return matches[0]
	}
	matches, _ = filepath.Glob(filepath.Join(pkgRoot, "*", "bin", name))
	if len(matches) > 0 {
		return matches[0]
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

func extractToolchainSystemIncludes(compilerPath string, isCXX bool) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	langArg := "c"
	if isCXX {
		langArg = "c++"
	}
	cmd := exec.CommandContext(ctx, compilerPath, "-E", "-x", langArg, "-", "-v")
	procutil.HideWindow(cmd)
	cmd.Stdin = bytes.NewReader(nil)
	out, _ := cmd.CombinedOutput()

	var incs []string
	inList := false
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.Contains(line, "#include <...> search starts here:") {
			inList = true
			continue
		}
		if strings.HasPrefix(line, "End of search list.") {
			break
		}
		if inList && line != "" {
			clean := filepath.Clean(line)
			if st, err := os.Stat(clean); err == nil && st.IsDir() {
				incs = append(incs, clean)
			}
		}
	}
	return incs
}

// splitShellCommand splits a POSIX compile_commands.json command string respecting quotes and escapes.
func splitShellCommand(cmd string) []string {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote byte

	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(cmd) {
				next := cmd[i+1]
				if next == '"' || next == '\\' {
					cur.WriteByte(next)
					i++
					continue
				}
			}
			if ch == quote {
				quote = 0
				continue
			}
			cur.WriteByte(ch)
			continue
		}

		switch ch {
		case ' ', '\t', '\r', '\n':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case '"', '\'':
			quote = ch
			inToken = true
		case '\\':
			if i+1 < len(cmd) {
				i++
				cur.WriteByte(cmd[i])
				inToken = true
			}
		default:
			cur.WriteByte(ch)
			inToken = true
		}
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

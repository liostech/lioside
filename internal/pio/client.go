package pio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/liostech/lioside/internal/procutil"
)

func pioBaseEnv() []string {
	return append(os.Environ(),
		"PYTHONUNBUFFERED=1",
		"PYTHONIOENCODING=utf-8",
		"PYTHONUTF8=1",
		"NO_COLOR=1",
		"PYTHONWARNINGS=ignore",
		"PIP_NO_INPUT=1",
		"PIP_DISABLE_PIP_VERSION_CHECK=1",
		"PIP_PROGRESS_BAR=off",
	)
}

var ansiRegexp = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// StripANSI removes terminal color/control escape sequences from CLI output.
func StripANSI(s string) string {
	return ansiRegexp.ReplaceAllString(s, "")
}

// Client wraps PlatformIO Core CLI operations with streaming output and JSON parsing.
type Client struct {
	mu         sync.RWMutex
	binPath    string
	discovered bool
}

// NewClient discovers the PlatformIO CLI binary if present on the system.
func NewClient() *Client {
	c := &Client{}
	c.binPath = discoverPIOBinary()
	c.discovered = true
	return c
}

func discoverPIOBinary() string {
	// 1. Check bundled sidecar runtime inside macOS .app bundle or beside executable first!
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		bundled := []string{
			filepath.Join(exeDir, "..", "Resources", "pio", "bin", "pio"),
			filepath.Join(exeDir, "pio", "bin", "pio"),
			filepath.Join(exeDir, "runtime", "pio", "bin", "pio"),
			filepath.Join(exeDir, "pio"),
		}
		if runtime.GOOS == "windows" {
			bundled = append([]string{
				filepath.Join(exeDir, "pio", "Scripts", "pio.exe"),
				filepath.Join(exeDir, "runtime", "pio", "Scripts", "pio.exe"),
				filepath.Join(exeDir, "pio.exe"),
			}, bundled...)
		}
		for _, c := range bundled {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return filepath.Clean(c)
			}
		}
	}

	// 2. Check PATH (devbox, homebrew, system install)
	for _, name := range []string{"pio", "platformio"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}

	// 3. Check official isolated ~/.platformio/penv & common install locations
	home, _ := os.UserHomeDir()
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			filepath.Join(home, ".platformio", "penv", "Scripts", "pio.exe"),
			filepath.Join(home, ".platformio", "penv", "Scripts", "platformio.exe"),
		)
	}
	candidates = append(candidates,
		filepath.Join(home, ".platformio", "penv", "bin", "pio"),
		filepath.Join(home, ".platformio", "penv", "bin", "platformio"),
		filepath.Join(home, ".local", "bin", "pio"),
		"/opt/homebrew/bin/pio",
		"/usr/local/bin/pio",
	)
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// Binary returns the resolved PlatformIO CLI path (empty if not installed).
func (c *Client) Binary() string {
	c.mu.RLock()
	p := c.binPath
	done := c.discovered
	c.mu.RUnlock()
	if p != "" || done {
		return p
	}
	p = discoverPIOBinary()
	c.mu.Lock()
	c.binPath = p
	c.discovered = true
	c.mu.Unlock()
	return p
}

// Available reports whether the PlatformIO CLI binary was found.
func (c *Client) Available() bool {
	return c.Binary() != ""
}

// Version returns the installed PlatformIO Core version string (single clean line, ignoring Python stderr warnings).
func (c *Client) Version(ctx context.Context) (string, error) {
	bin := c.Binary()
	if bin == "" {
		return "", errors.New("PlatformIO CLI (pio) not found in PATH or ~/.platformio")
	}
	cmd := exec.CommandContext(ctx, bin, "--version")
	procutil.HideWindow(cmd)
	cmd.Stdin = bytes.NewReader(nil)
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = pioBaseEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(StripANSI(stderr.String()))
		if msg == "" {
			msg = strings.TrimSpace(StripANSI(stdout.String()))
		}
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	ver := parsePIOVersionOutput(StripANSI(stdout.String()))
	if ver == "" {
		ver = parsePIOVersionOutput(StripANSI(stderr.String()))
	}
	return ver, nil
}

// parsePIOVersionOutput extracts the clean "PlatformIO Core, version X.Y.Z" line,
// stripping any stray Python runtime warnings (e.g. macOS LibreSSL urllib3 NotOpenSSLWarning).
func parsePIOVersionOutput(raw string) string {
	var lastNonEmpty string
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.Contains(s, "PlatformIO") {
			return s
		}
		lastNonEmpty = s
	}
	return lastNonEmpty
}

// Run executes PlatformIO CLI and returns combined cleaned output.
func (c *Client) Run(ctx context.Context, dir string, args ...string) (string, error) {
	bin := c.Binary()
	if bin == "" {
		return "", errors.New("PlatformIO CLI (pio) not found in PATH or ~/.platformio")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	procutil.HideWindow(cmd)
	cmd.Stdin = bytes.NewReader(nil)
	cmd.WaitDelay = 3 * time.Second
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = pioBaseEnv()
	out, err := cmd.CombinedOutput()
	return StripANSI(string(out)), err
}

// RunStreaming runs PlatformIO CLI and streams output lines and partial progress updates
// (such as "Downloading 0% 10% 20%" without trailing newlines) in real time.
func (c *Client) RunStreaming(ctx context.Context, dir string, args []string, onLine func(string)) (string, error) {
	return c.RunStreamingProgress(ctx, dir, args, onLine, nil)
}

// RunStreamingProgress streams completed lines via onLine and live partial-line progress
// chunks (e.g. carriage-return or same-line download percentages) via onPartial.
func (c *Client) RunStreamingProgress(ctx context.Context, dir string, args []string, onLine func(string), onPartial func(string)) (string, error) {
	bin := c.Binary()
	if bin == "" {
		err := errors.New("PlatformIO CLI (pio) not found in PATH or ~/.platformio")
		if onLine != nil {
			onLine("[error] " + err.Error())
		}
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	procutil.HideWindow(cmd)
	cmd.Stdin = bytes.NewReader(nil)
	cmd.WaitDelay = 3 * time.Second
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = pioBaseEnv()

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return "", err
	}

	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		chunk := make([]byte, 1024)
		var lineBuf []byte

		emitComplete := func() {
			line := StripANSI(string(lineBuf))
			lineBuf = lineBuf[:0]
			buf.WriteString(line)
			buf.WriteByte('\n')
			if onLine != nil {
				onLine(line)
			}
		}

		for {
			n, err := pr.Read(chunk)
			if n > 0 {
				hadPartial := false
				for _, b := range chunk[:n] {
					switch b {
					case '\n':
						emitComplete()
						hadPartial = false
					case '\r':
						if len(lineBuf) > 0 {
							if onPartial != nil {
								onPartial(StripANSI(string(lineBuf)))
							} else if onLine != nil {
								onLine(StripANSI(string(lineBuf)))
							}
							lineBuf = lineBuf[:0]
						}
						hadPartial = false
					default:
						lineBuf = append(lineBuf, b)
						hadPartial = true
						if len(lineBuf) >= 8192 {
							emitComplete()
							hadPartial = false
						}
					}
				}
				// Flush live progress chunks that don't end with \n (like "Downloading 0% 10% 20%").
				if hadPartial && len(lineBuf) > 0 {
					partial := StripANSI(string(lineBuf))
					if onPartial != nil {
						onPartial(partial)
					} else if onLine != nil && strings.Contains(partial, "%") {
						onLine(partial)
					}
				}
			}
			if err != nil {
				if len(lineBuf) > 0 {
					emitComplete()
				}
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	_ = pw.Close()
	<-done
	_ = pr.Close()
	return buf.String(), waitErr
}

// RunJSON runs a PlatformIO command that emits JSON (usually with --json-output) and unmarshals it.
func (c *Client) RunJSON(ctx context.Context, dir string, args []string, dst any) error {
	bin := c.Binary()
	if bin == "" {
		return errors.New("PlatformIO CLI (pio) not found")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	procutil.HideWindow(cmd)
	cmd.Stdin = bytes.NewReader(nil)
	cmd.WaitDelay = 3 * time.Second
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = pioBaseEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(StripANSI(stderr.String()))
		if msg == "" {
			msg = strings.TrimSpace(StripANSI(stdout.String()))
		}
		return fmt.Errorf("pio %s: %w (%s)", strings.Join(args, " "), err, msg)
	}
	raw := bytes.TrimSpace(stdout.Bytes())
	// Skip any non-JSON preamble emitted before '[' or '{'.
	if idx := bytes.IndexAny(raw, "[{"); idx > 0 {
		raw = raw[idx:]
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

// Build compiles the PlatformIO project for the given environment (or default if empty).
func (c *Client) Build(ctx context.Context, dir, env string, onLine func(string)) (string, error) {
	args := []string{"run"}
	if env != "" {
		args = append(args, "-e", env)
	}
	return c.RunStreaming(ctx, dir, args, onLine)
}

// Upload compiles and flashes firmware to the board on the chosen port.
func (c *Client) Upload(ctx context.Context, dir, env, port string, onLine func(string)) (string, error) {
	args := []string{"run", "-t", "upload"}
	if env != "" {
		args = append(args, "-e", env)
	}
	if port != "" && port != "auto" {
		args = append(args, "--upload-port", port)
	}
	return c.RunStreaming(ctx, dir, args, onLine)
}

// Clean removes compiled build artifacts.
func (c *Client) Clean(ctx context.Context, dir, env string, onLine func(string)) (string, error) {
	args := []string{"run", "-t", "clean"}
	if env != "" {
		args = append(args, "-e", env)
	}
	return c.RunStreaming(ctx, dir, args, onLine)
}

// CompileDB generates compile_commands.json for clangd LSP indexing.
func (c *Client) CompileDB(ctx context.Context, dir, env string, onLine func(string)) (string, error) {
	args := []string{"run", "-t", "compiledb"}
	if env != "" {
		args = append(args, "-e", env)
	}
	return c.RunStreaming(ctx, dir, args, onLine)
}

// Test runs PlatformIO unit tests.
func (c *Client) Test(ctx context.Context, dir, env string, onLine func(string)) (string, error) {
	args := []string{"test"}
	if env != "" {
		args = append(args, "-e", env)
	}
	return c.RunStreaming(ctx, dir, args, onLine)
}

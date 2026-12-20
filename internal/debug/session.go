package debug

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/procutil"
)

// Breakpoint identifies a source-line breakpoint.
type Breakpoint struct {
	File string
	Line int // 1-based line number for GDB
}

// Session manages an interactive PlatformIO GDB hardware debug session.
type Session struct {
	mu        sync.Mutex
	running   bool
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	cancel    context.CancelFunc
	pioClient *pio.Client
}

// NewSession creates a debug session manager.
func NewSession(pioClient *pio.Client) *Session {
	return &Session{pioClient: pioClient}
}

// Running reports whether a debug session is active.
func (s *Session) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Start launches `pio debug --interface=gdb` inside projectDir and applies initial breakpoints.
func (s *Session) Start(projectDir, env string, breakpoints []Breakpoint, onLine func(string), onState func(bool, string)) error {
	s.Stop()
	if s.pioClient == nil || !s.pioClient.Available() {
		return errors.New("PlatformIO CLI not found — cannot start debug session")
	}
	if projectDir == "" {
		return errors.New("open a PlatformIO project before starting debugger")
	}

	ctx, cancel := context.WithCancel(context.Background())
	args := []string{"debug", "--interface=gdb", "-x", ".pioinit"}
	if env != "" {
		args = append(args, "-e", env)
	}
	// If .pioinit doesn't exist yet, let pio debug handle init itself without -x
	if _, err := os.Stat(filepath.Join(projectDir, ".pioinit")); err != nil {
		args = []string{"debug", "--interface=gdb"}
		if env != "" {
			args = append(args, "-e", env)
		}
	}

	cmd := exec.CommandContext(ctx, s.pioClient.Binary(), args...)
	procutil.HideWindow(cmd)
	cmd.Dir = projectDir
	cmd.Env = append(os.Environ(), "PYTHONUNBUFFERED=1", "NO_COLOR=1")

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return err
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		cancel()
		return err
	}

	s.mu.Lock()
	s.running = true
	s.cmd = cmd
	s.stdin = stdin
	s.cancel = cancel
	s.mu.Unlock()

	if onState != nil {
		onState(true, "Debugging ("+env+")")
	}
	if onLine != nil {
		onLine("$ pio " + strings.Join(args, " "))
	}

	// Send initial breakpoints
	for _, bp := range breakpoints {
		rel := bp.File
		if r, err := filepath.Rel(projectDir, bp.File); err == nil {
			rel = r
		}
		_ = s.Send(fmt.Sprintf("break %s:%d", rel, bp.Line))
	}

	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 32*1024), 1024*1024)
		for scanner.Scan() {
			line := pio.StripANSI(scanner.Text())
			if onLine != nil {
				onLine(line)
			}
		}
		err := cmd.Wait()
		s.mu.Lock()
		was := s.running
		s.running = false
		s.cmd = nil
		s.stdin = nil
		s.mu.Unlock()
		if was {
			if onLine != nil {
				if err != nil {
					onLine(fmt.Sprintf("--- Debug session ended (%v) ---", err))
				} else {
					onLine("--- Debug session ended ---")
				}
			}
			if onState != nil {
				onState(false, "Idle")
			}
		}
	}()
	return nil
}

// Send sends a raw GDB command to the running debugger.
func (s *Session) Send(gdbCmd string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.stdin == nil {
		return errors.New("debugger is not running")
	}
	_, err := io.WriteString(s.stdin, strings.TrimSpace(gdbCmd)+"\n")
	return err
}

func (s *Session) Continue() error    { return s.Send("continue") }
func (s *Session) StepOver() error    { return s.Send("next") }
func (s *Session) StepInto() error    { return s.Send("step") }
func (s *Session) StepOut() error     { return s.Send("finish") }
func (s *Session) Backtrace() error   { return s.Send("bt") }
func (s *Session) Registers() error   { return s.Send("info registers") }
func (s *Session) ResetTarget() error { return s.Send("monitor reset halt") }
func (s *Session) SetBreak(f string, l int) error {
	return s.Send(fmt.Sprintf("break %s:%d", filepath.Base(f), l))
}
func (s *Session) ClearBreak(f string, l int) error {
	return s.Send(fmt.Sprintf("clear %s:%d", filepath.Base(f), l))
}

// Halt sends SIGINT to pause execution on target.
func (s *Session) Halt() error {
	s.mu.Lock()
	cmd := s.cmd
	s.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return errors.New("debugger is not running")
	}
	return cmd.Process.Signal(syscall.SIGINT)
}

// Stop terminates the debug session cleanly.
func (s *Session) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	stdin := s.stdin
	cmd := s.cmd
	s.running = false
	s.cancel = nil
	s.stdin = nil
	s.cmd = nil
	s.mu.Unlock()

	if stdin != nil {
		_, _ = io.WriteString(stdin, "quit\n")
		_ = stdin.Close()
	}
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

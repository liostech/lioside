package serial

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/procutil"
)

// Line represents a single received or transmitted serial monitor entry.
type Line struct {
	Timestamp time.Time
	Text      string
	RawHex    string
	Direction string // "rx", "tx", "sys"
}

// Monitor provides a lightweight native serial monitor with PlatformIO fallback.
type Monitor struct {
	mu        sync.Mutex
	connected bool
	port      string
	baud      int
	file      *os.File
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	cancel    context.CancelFunc
	pioClient *pio.Client
}

// NewMonitor creates a Serial Monitor bound optionally to a PlatformIO client fallback.
func NewMonitor(pioClient *pio.Client) *Monitor {
	return &Monitor{pioClient: pioClient}
}

// Connected reports whether the monitor currently holds an open serial session.
func (m *Monitor) Connected() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connected
}

// Port returns the active port path.
func (m *Monitor) Port() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.port
}

// Baud returns the active baud rate.
func (m *Monitor) Baud() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.baud
}

// Connect opens a serial port at baud rate and streams incoming lines.
func (m *Monitor) Connect(port string, baud int, onLine func(Line), onState func(bool, string)) error {
	m.Disconnect()

	if port == "" || port == "auto" {
		ports := DiscoverPorts(context.Background(), m.pioClient)
		if len(ports) == 0 {
			return errors.New("no serial ports detected — plug in a board or specify a port")
		}
		port = ports[0].Path
	}
	if baud <= 0 {
		baud = 115200
	}

	f, err := openNativePort(port, baud)
	if err == nil {
		ctx, cancel := context.WithCancel(context.Background())
		m.mu.Lock()
		m.connected = true
		m.port = port
		m.baud = baud
		m.file = f
		m.cancel = cancel
		m.mu.Unlock()

		if onState != nil {
			onState(true, fmt.Sprintf("%s @ %d", port, baud))
		}
		if onLine != nil {
			onLine(Line{
				Timestamp: time.Now(),
				Text:      fmt.Sprintf("--- Connected (native) %s @ %d 8N1 ---", port, baud),
				Direction: "sys",
			})
		}
		go m.readNativeLoop(ctx, f, onLine, onState)
		return nil
	}

	// Fallback to `pio device monitor` if native open failed (e.g. Windows).
	if m.pioClient != nil && m.pioClient.Available() {
		return m.connectPIO(port, baud, onLine, onState)
	}
	return err
}

func (m *Monitor) connectPIO(port string, baud int, onLine func(Line), onState func(bool, string)) error {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, m.pioClient.Binary(),
		"device", "monitor",
		"--port", port,
		"--baud", fmt.Sprintf("%d", baud),
		"--raw",
	)
	procutil.HideWindow(cmd)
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

	m.mu.Lock()
	m.connected = true
	m.port = port
	m.baud = baud
	m.cmd = cmd
	m.stdin = stdin
	m.cancel = cancel
	m.mu.Unlock()

	if onState != nil {
		onState(true, fmt.Sprintf("%s @ %d (pio)", port, baud))
	}
	if onLine != nil {
		onLine(Line{
			Timestamp: time.Now(),
			Text:      fmt.Sprintf("--- Connected (pio monitor) %s @ %d ---", port, baud),
			Direction: "sys",
		})
	}

	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 16*1024), 512*1024)
		for scanner.Scan() {
			raw := scanner.Bytes()
			txt := pio.StripANSI(string(raw))
			if onLine != nil {
				onLine(Line{
					Timestamp: time.Now(),
					Text:      txt,
					RawHex:    strings.ToUpper(hex.EncodeToString(raw)),
					Direction: "rx",
				})
			}
		}
		_ = cmd.Wait()
		m.mu.Lock()
		wasConn := m.connected
		m.connected = false
		m.cmd = nil
		m.stdin = nil
		m.mu.Unlock()
		if wasConn && onState != nil {
			onState(false, "Disconnected")
		}
	}()
	return nil
}

func (m *Monitor) readNativeLoop(ctx context.Context, f *os.File, onLine func(Line), onState func(bool, string)) {
	buf := make([]byte, 2048)
	var lineBuf []byte

	flush := func() {
		if len(lineBuf) == 0 {
			return
		}
		raw := append([]byte(nil), lineBuf...)
		lineBuf = lineBuf[:0]
		txt := strings.TrimRight(string(raw), "\r\n")
		if onLine != nil {
			onLine(Line{
				Timestamp: time.Now(),
				Text:      pio.StripANSI(txt),
				RawHex:    strings.ToUpper(hex.EncodeToString(raw)),
				Direction: "rx",
			})
		}
	}

	for {
		select {
		case <-ctx.Done():
			flush()
			return
		default:
		}

		n, err := f.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			for _, b := range chunk {
				if b == '\n' {
					flush()
				} else if b != '\r' {
					lineBuf = append(lineBuf, b)
					if len(lineBuf) >= 4096 {
						flush()
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				// VTIME timeout on non-blocking/timeout fd returns 0, EOF in Go os.File
				if ctx.Err() != nil {
					return
				}
				continue
			}
			// Real disconnect or closed fd
			flush()
			m.mu.Lock()
			wasConn := m.connected
			m.connected = false
			if m.file == f {
				m.file = nil
			}
			m.mu.Unlock()
			if wasConn {
				if onLine != nil && ctx.Err() == nil {
					onLine(Line{
						Timestamp: time.Now(),
						Text:      fmt.Sprintf("--- Disconnected (%v) ---", err),
						Direction: "sys",
					})
				}
				if onState != nil {
					onState(false, "Disconnected")
				}
			}
			return
		}
	}
}

// Send writes text with the selected line ending ("\n", "\r\n", "\r", or "") to the board.
func (m *Monitor) Send(text, lineEnding string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.connected {
		return errors.New("serial monitor is not connected")
	}
	payload := []byte(text + lineEnding)
	if m.file != nil {
		_, err := m.file.Write(payload)
		return err
	}
	if m.stdin != nil {
		_, err := m.stdin.Write(payload)
		return err
	}
	return errors.New("no active serial writer")
}

// ResetBoard toggles RTS/DTR to trigger a hardware reset on ESP32/Arduino boards.
func (m *Monitor) ResetBoard() error {
	m.mu.Lock()
	f := m.file
	m.mu.Unlock()
	if f == nil {
		return errors.New("hardware reset requires native serial connection")
	}
	if err := setNativeModemLines(f, false, true); err != nil {
		return err
	}
	time.Sleep(100 * time.Millisecond)
	return setNativeModemLines(f, false, false)
}

// Disconnect closes the active serial connection cleanly.
func (m *Monitor) Disconnect() {
	m.mu.Lock()
	cancel := m.cancel
	f := m.file
	cmd := m.cmd
	stdin := m.stdin
	m.connected = false
	m.cancel = nil
	m.file = nil
	m.cmd = nil
	m.stdin = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if stdin != nil {
		_ = stdin.Close()
	}
	if f != nil {
		_ = f.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

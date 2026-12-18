//go:build unix

package sim

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/liostech/lioside/modules/liosim"
)

func procCPUTime() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Sec)*time.Second + time.Duration(ru.Utime.Usec)*time.Microsecond +
		time.Duration(ru.Stime.Sec)*time.Second + time.Duration(ru.Stime.Usec)*time.Microsecond
}

func TestNativeRustAllFiveMCUFamilies(t *testing.T) {
	if !liosim.Available() {
		t.Skip("libliosim_native not built; run: cargo build --release --manifest-path modules/liosim/rust/Cargo.toml")
	}
	ctx := context.Background()
	for _, id := range []string{"uno", "esp32s3", "pico", "bluepill", "microbit"} {
		b := BoardByID(id)
		t0 := time.Now()
		eng, err := NewNativeEngine(b.Family, b.Variant, EngineHooks{})
		if err != nil {
			t.Fatalf("NewNativeEngine(%s/%d): %v", b.Family, b.Variant, err)
		}
		initDur := time.Since(t0)
		if eng.BackendName() != "rust-native" {
			t.Fatalf("expected rust-native backend, got %q", eng.BackendName())
		}
		if err := eng.Reset(ctx); err != nil {
			t.Fatalf("Reset(%s): %v", id, err)
		}
		if _, err := eng.Run(ctx, 10000); err != nil {
			t.Fatalf("Run(%s): %v", id, err)
		}
		pins := eng.ReadPins()
		t.Logf("NATIVE OK %-10s | init=%-10v | clock=%9d Hz | pins=%2d", id, initDur, eng.ClockHz(), len(pins))
		_ = eng.Close(ctx)
	}
}

func TestBenchmarkNativeRustVsWazeroESP32S3(t *testing.T) {
	if !liosim.Available() {
		t.Skip("libliosim_native not built; run: cargo build --release --manifest-path modules/liosim/rust/Cargo.toml")
	}
	home, _ := os.UserHomeDir()
	proj := filepath.Join(home, "Documents", "lioside", "SimpleEsp")
	fwPath := filepath.Join(proj, ".pio", "build", "esp32-s3-devkitc-1", "firmware.bin")
	if _, err := os.Stat(fwPath); err != nil {
		t.Skipf("SimpleEsp firmware not built at %s", fwPath)
	}

	ctx := context.Background()
	board := BoardByID("esp32s3")
	wasmBytes, romBytes, bootBytes, err := DefaultCache().EnsureBoardAssets(ctx, board, nil)
	if err != nil {
		t.Fatalf("EnsureBoardAssets: %v", err)
	}

	runBench := func(name string, makeEng func(b *Bench) (*Engine, error)) (initDur, bootDur, tight1s time.Duration, rt60Pct float64) {
		d := LoadDiagram(proj, "esp32s3")
		b := NewBench(d)
		var uart strings.Builder
		b.OnUARTByte = func(port uint32, ch byte) {
			if port == 0 {
				uart.WriteByte(ch)
			}
		}
		t0 := time.Now()
		eng, err := makeEng(b)
		if err != nil {
			t.Fatalf("%s create engine: %v", name, err)
		}
		initDur = time.Since(t0)
		defer eng.Close(ctx)
		b.AttachEngine(eng)
		if err := LoadFirmware(ctx, eng, board, fwPath, romBytes, bootBytes); err != nil {
			t.Fatalf("%s LoadFirmware: %v", name, err)
		}

		// Boot until firmware ready banner
		tBoot := time.Now()
		for i := 0; i < 40; i++ {
			if _, err := b.SyncStep(ctx, 2_000_000); err != nil {
				t.Fatalf("%s boot SyncStep: %v", name, err)
			}
			if strings.Contains(uart.String(), "lioside firmware ready") {
				break
			}
		}
		bootDur = time.Since(tBoot)
		if !strings.Contains(uart.String(), "lioside firmware ready") {
			t.Fatalf("%s did not print ready banner; got:\n%s", name, uart.String())
		}

		// 1. Tight-loop steady-state 1.0s virtual time (240M cycles)
		hz := float64(eng.ClockHz())
		tSteady := time.Now()
		for i := 0; i < 60; i++ {
			if _, err := b.SyncStep(ctx, hz/60.0); err != nil {
				t.Fatalf("%s steady SyncStep: %v", name, err)
			}
		}
		tight1s = time.Since(tSteady)

		// 2. Real-time 60 Hz ticker over 2.0 wall-clock seconds (Activity Monitor equivalent!)
		ticker := time.NewTicker(16667 * time.Microsecond)
		c0 := procCPUTime()
		w0 := time.Now()
		for i := 0; i < 120; i++ {
			<-ticker.C
			if _, err := b.SyncStep(ctx, hz/60.0); err != nil {
				t.Fatalf("%s rt60 SyncStep: %v", name, err)
			}
		}
		ticker.Stop()
		dc := procCPUTime() - c0
		dw := time.Since(w0)
		rt60Pct = 100.0 * dc.Seconds() / dw.Seconds()
		return initDur, bootDur, tight1s, rt60Pct
	}

	wInit, wBoot, wTight, wRT := runBench("wazero-wasm", func(b *Bench) (*Engine, error) {
		return NewEngine(ctx, wasmBytes, board.Variant, b.EngineHooks())
	})
	nInit, nBoot, nTight, nRT := runBench("rust-native", func(b *Bench) (*Engine, error) {
		return NewNativeEngine(board.Family, board.Variant, b.EngineHooks())
	})

	t.Logf("=== ESP32-S3 (240 MHz) HEAD-TO-HEAD: wazero WASM vs Rust Native (MyGo FFI) ===")
	t.Logf("  Init time:          wazero=%-10v | rust-native=%-10v (%.1fx faster)", wInit, nInit, float64(wInit)/max(1.0, float64(nInit)))
	t.Logf("  Boot to ready:      wazero=%-10v | rust-native=%-10v (%.1fx faster)", wBoot, nBoot, float64(wBoot)/max(1.0, float64(nBoot)))
	t.Logf("  Steady 1s (tight):  wazero=%-10v | rust-native=%-10v (%.1fx faster)", wTight, nTight, float64(wTight)/max(1.0, float64(nTight)))
	t.Logf("  Real-time 60Hz CPU: wazero=%5.1f%%    | rust-native=%5.1f%%    (%.1fx lower CPU!)", wRT, nRT, wRT/max(0.01, nRT))
}

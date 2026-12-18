package sim

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/liostech/lioside/modules/liosim"
)

var (
	wasmCacheOnce sync.Once
	wasmCacheInst wazero.CompilationCache
)

// sharedWasmCompilationCache returns a persistent disk-backed wazevo JIT machine-code cache
// so switching boards, reflashing, or restarting lioside skips recompiling esp.wasm/avr.wasm.
func sharedWasmCompilationCache() wazero.CompilationCache {
	wasmCacheOnce.Do(func() {
		base, err := os.UserCacheDir()
		if err != nil || base == "" {
			base = os.TempDir()
		}
		dir := filepath.Join(base, "lioside", "wasm-jit")
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if c, err := wazero.NewCompilationCacheWithDir(dir); err == nil {
				wasmCacheInst = c
				return
			}
		}
		wasmCacheInst = wazero.NewCompilationCache()
	})
	return wasmCacheInst
}

// Constants mirroring liostech/lioslab crates/lio-core & packages/sdk/src/layout.ts (ABI_VERSION = 6).
const (
	ExpectedABIVersion = 6
	PinStateSize       = 8
	EventSize          = 16
	RingHeaderSize     = 8

	LevelLow  uint8 = 0
	LevelHigh uint8 = 1
	LevelZ    uint8 = 2

	ModeInput    uint8 = 0
	ModeOutput   uint8 = 1
	ModeAlt      uint8 = 2
	ModeDisabled uint8 = 3

	FaultNone        uint8 = 0
	FaultContention  uint8 = 1
	FaultOvervoltage uint8 = 2

	ExtLow      uint8 = 0
	ExtHigh     uint8 = 1
	ExtPullDown uint8 = 2
	ExtPullUp   uint8 = 3
	ExtAnalog   uint8 = 4
	ExtNone     uint8 = 0xff

	RegionFlash uint32 = 0
	RegionRAM   uint32 = 1
	RegionROM   uint32 = 2

	I2COpStart uint32 = 0
	I2COpWrite uint32 = 1
	I2COpRead  uint32 = 2
	I2COpStop  uint32 = 3

	NetOpSend uint32 = 0
	NetOpRecv uint32 = 1
	NetOpLink uint32 = 2
	NetOpName uint32 = 3

	NetPortSTA    uint32 = 0
	NetPortAP     uint32 = 1
	NetPortEspNow uint32 = 3

	BtOpSend  uint32 = 0
	BtOpRecv  uint32 = 1
	BtOpReset uint32 = 2

	AudioOpTX  uint32 = 0
	AudioOpRX  uint32 = 1
	AudioOpCFG uint32 = 2

	MicModeOff   uint32 = 0
	MicModeTone  uint32 = 1
	MicModeNoise uint32 = 2
	MicModeLive  uint32 = 3
	MicModeWAV   uint32 = 4

	StopBudget     uint32 = 0
	StopBreakpoint uint32 = 1
	StopLockup     uint32 = 2
	StopBkpt       uint32 = 3
	StopReset      uint32 = 4
)

// PinState mirrors #[repr(C)] PinState (8 bytes) in Lioslab lio-core.
type PinState struct {
	Level      uint8
	Mode       uint8
	Pull       uint8
	Func       uint8
	Millivolts uint16
	Fault      uint8
	Duty       uint8 // 0..255 PWM duty cycle
}

// LioEvent mirrors #[repr(C)] Event (16 bytes) in Lioslab's event ring.
type LioEvent struct {
	Cycle uint64
	Kind  uint8 // 1=Pin, 2=UartTx, 3=Fault
	A     uint8
	B     uint8
	Data  uint32
}

// EngineHooks receives live peripheral callbacks from the WASM or native Rust MCU core.
type EngineHooks struct {
	OnPin  func(pin uint32, state uint32, cycle uint64)
	OnUART func(uart uint32, b byte, cycle uint64)
	OnI2C  func(bus, op, data uint32, cycle uint64) uint32
	OnSPI  func(bus, mosi, bits uint32, cycle uint64) uint32
	// OnNet handles Lioslab air.rs NetOp* calls:
	// - NetOpSend / NetOpLink: data holds Ethernet frame or peer MAC+name; return nil
	// - NetOpRecv: return next Ethernet frame for port (or nil)
	// - NetOpName: return WPA2 SSID bytes
	OnNet func(op, port uint32, data []byte) []byte
	// OnBT handles Lioslab hci.rs BtOp* calls:
	// - BtOpSend / BtOpReset: data holds H4 HCI packet from MCU; return nil
	// - BtOpRecv: return next H4 HCI packet for MCU (or nil)
	OnBT func(op uint32, data []byte) []byte
	// OnAudio handles Lioslab AUDIO_CFG / AUDIO_TX / AUDIO_RX in wazero-wasm mode.
	OnAudio func(op, bus uint32, buf []byte) uint32
}

// Engine wraps one instantiated Lioslab Rust->WASM SoC engine using wazero (pure Go, CGO_ENABLED=0).
type Engine struct {
	mu      sync.Mutex
	rt      wazero.Runtime
	mod     api.Module
	mem     api.Memory
	hooks   EngineHooks
	clockHz uint32
	vccMV   uint32
	pinsPtr uint32
	pinCnt  uint32
	ringPtr uint32
	ringRd  uint32

	fnInit       api.Function
	fnReset      api.Function
	fnRun        api.Function
	fnStep       api.Function
	fnCycles     api.Function
	fnTimeUs     api.Function
	fnRegionCnt  api.Function
	fnRegionPtr  api.Function
	fnRegionLen  api.Function
	fnRegionBase api.Function
	fnUartRX     api.Function
	fnPinExt     api.Function
	fnPinDrive   api.Function
	fnBPAdd      api.Function
	fnBPClear    api.Function
	fnReg        api.Function
	fnPeek       api.Function
	fnSetFlashSz api.Function
	fnCamBuf     api.Function
	fnCamCap     api.Function
	fnCamCommit  api.Function

	// Reusable zero-alloc FFI call stack guarded by e.mu (eliminates per-tick slice allocs in hot loop)
	callStack [4]uint64

	// Native Rust LLVM -O3 backend via MyGo FFI (purego, CGO_ENABLED=0) when libliosim_native is available
	nativeMode   bool
	nativePinBuf []byte
	nativeEvBuf  []liosim.NativeEvent
	nativePktBuf [2048]byte
}

// NativeBackendAvailable reports whether NewAutoEngine will use the native Rust MyGo FFI engine
// for the given board family (so callers can skip loading/downloading the .wasm module bytes).
func NativeBackendAvailable(family string) bool {
	if os.Getenv("LIOSIDE_SIM_BACKEND") == "wasm" {
		return false
	}
	if _, ok := liosim.FamilyID(family); !ok {
		return false
	}
	return liosim.Available()
}

// NewAutoEngine prefers the native Rust MyGo FFI engine (LLVM -O3, zero WASM overhead) when
// libliosim_native is built/present (unless LIOSIDE_SIM_BACKEND=wasm), falling back seamlessly to wazero WASM.
func NewAutoEngine(ctx context.Context, family string, wasmBytes []byte, variant uint32, hooks EngineHooks) (*Engine, error) {
	if os.Getenv("LIOSIDE_SIM_BACKEND") != "wasm" {
		if eng, err := NewNativeEngine(family, variant, hooks); err == nil {
			return eng, nil
		}
	}
	return NewEngine(ctx, wasmBytes, variant, hooks)
}

// NewNativeEngine instantiates a Lioslab SoC directly in the native Rust cdylib via MyGo FFI (purego, CGO_ENABLED=0).
func NewNativeEngine(family string, variant uint32, hooks EngineHooks) (*Engine, error) {
	famID, ok := liosim.FamilyID(family)
	if !ok {
		return nil, fmt.Errorf("unsupported native SoC family %q", family)
	}
	if !liosim.Available() {
		return nil, errors.New("libliosim_native dynamic library not available")
	}
	if err := liosim.Init(famID, variant); err != nil {
		return nil, err
	}
	pinCnt := liosim.PinCount()
	e := &Engine{
		nativeMode:   true,
		hooks:        hooks,
		clockHz:      liosim.ClockHz(),
		vccMV:        liosim.VCCmV(),
		pinCnt:       pinCnt,
		nativePinBuf: make([]byte, int(pinCnt)*PinStateSize),
		nativeEvBuf:  make([]liosim.NativeEvent, 4096),
	}
	return e, nil
}

// BackendName returns "rust-native" when executing on the native Rust MyGo FFI engine, or "wazero-wasm" otherwise.
func (e *Engine) BackendName() string {
	if e != nil && e.nativeMode {
		return "rust-native"
	}
	return "wazero-wasm"
}

func (e *Engine) drainNativeEventsLocked() {
	for {
		n := liosim.DrainEvents(e.nativeEvBuf)
		if n == 0 {
			break
		}
		for i := 0; i < n; i++ {
			ev := e.nativeEvBuf[i]
			switch ev.Kind {
			case liosim.EventUART:
				if e.hooks.OnUART != nil {
					e.hooks.OnUART(ev.PortOrPin, byte(ev.Value), ev.Cycle)
				}
			case liosim.EventPin:
				if e.hooks.OnPin != nil {
					e.hooks.OnPin(ev.PortOrPin, ev.Value, ev.Cycle)
				}
			case liosim.EventI2C:
				if e.hooks.OnI2C != nil {
					bus := ev.PortOrPin >> 16
					op := ev.PortOrPin & 0xFFFF
					e.hooks.OnI2C(bus, op, ev.Value, ev.Cycle)
				}
			case liosim.EventSPI:
				if e.hooks.OnSPI != nil {
					bus := ev.PortOrPin >> 16
					bits := ev.PortOrPin & 0xFFFF
					e.hooks.OnSPI(bus, ev.Value, bits, ev.Cycle)
				}
			}
		}
		if n < len(e.nativeEvBuf) {
			break
		}
	}
	e.pollNativeNetBTLocked()
}

func (e *Engine) pollNativeNetBTLocked() {
	if e.hooks.OnNet != nil {
		// 1. Drain outbound Wi-Fi/Ethernet frames & link events from MCU -> Go VirtualNet
		for i := 0; i < 64; i++ {
			op, port, n, ok := liosim.NetRecv(e.nativePktBuf[:])
			if !ok {
				break
			}
			e.hooks.OnNet(op, port, e.nativePktBuf[:n])
		}
		// 2. Push pending inbound frames from Go VirtualNet -> MCU (STA, AP & ESP-NOW ports)
		for _, port := range []uint32{NetPortSTA, NetPortAP, NetPortEspNow} {
			for i := 0; i < 32; i++ {
				frame := e.hooks.OnNet(NetOpRecv, port, nil)
				if len(frame) == 0 {
					break
				}
				liosim.NetSend(port, frame)
			}
		}
	}
	if e.hooks.OnBT != nil {
		// 1. Drain outbound HCI commands/ACL/resets from MCU -> Go VirtualBT
		for i := 0; i < 64; i++ {
			op, n, ok := liosim.BTRecv(e.nativePktBuf[:])
			if !ok {
				break
			}
			e.hooks.OnBT(op, e.nativePktBuf[:n])
		}
		// 2. Push pending HCI events/ACL from Go VirtualBT -> MCU
		for i := 0; i < 32; i++ {
			pkt := e.hooks.OnBT(BtOpRecv, nil)
			if len(pkt) == 0 {
				break
			}
			liosim.BTSend(pkt)
		}
	}
}

// SetI2CAddr registers/clears an I2C 7-bit address that ACKs in native Rust mode.
func (e *Engine) SetI2CAddr(addr7 uint8, enabled bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.I2CSetAddr(addr7, enabled)
	}
}

// SetWifiSSID updates the virtual WPA2 SSID reported by native Rust air.rs on NET_NAME.
func (e *Engine) SetWifiSSID(ssid string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.NetSetSSID(ssid)
	}
}

// SetAudioSpeaker updates native speaker mute and volume (0..100).
func (e *Engine) SetAudioSpeaker(muted bool, volumePct uint32) {
	if e != nil && e.nativeMode {
		liosim.AudioSetSpeaker(muted, volumePct)
	}
}

// SetAudioMicMode updates native I2S mic source mode and tone frequency.
func (e *Engine) SetAudioMicMode(mode, freqHz uint32) {
	if e != nil && e.nativeMode {
		liosim.AudioSetMicMode(mode, freqHz)
	}
}

// LoadAudioWAV uploads 16-bit mono PCM samples for WAV mic playback.
func (e *Engine) LoadAudioWAV(samples []int16, sampleRate uint32) {
	if e != nil && e.nativeMode {
		liosim.AudioLoadWAV(samples, sampleRate)
	}
}

// NativeAudioStatus reads live I2S sample rates and VU levels from native Rust audio engine.
func (e *Engine) NativeAudioStatus() (txRate, rxRate, spkVU, micVU uint32, ok bool) {
	if e == nil || !e.nativeMode {
		return 0, 0, 0, 0, false
	}
	txRate, rxRate, spkVU, micVU = liosim.AudioStatus()
	return txRate, rxRate, spkVU, micVU, true
}

// AudioBeep emits a short piezo buzzer tone slice through the native speaker stream.
func (e *Engine) AudioBeep(freqHz, durationMs float32) {
	if e != nil && e.nativeMode {
		liosim.AudioBeep(freqHz, durationMs)
	}
}

// SetCameraEnabled enables/disables the native OV2640 SCCB (I2C 0x30) responder.
func (e *Engine) SetCameraEnabled(enabled bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.CamSetEnabled(enabled)
	}
}

// SetCameraFrame pushes a JPEG (fmt=0) or raw (fmt=1) frame (<= 64 KB) into ESP32 LCD_CAM.
// Passing nil/empty reverts to Lioslab's built-in 320x240 SMPTE test pattern.
func (e *Engine) SetCameraFrame(ctx context.Context, data []byte, format uint32) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		return liosim.CamSetFrame(data, format)
	}
	if e.fnCamBuf == nil || e.fnCamCommit == nil || e.mem == nil {
		return 0
	}
	if len(data) == 0 {
		_, _ = e.fnCamCommit.Call(ctx, 0, 0)
		return 0
	}
	resPtr, err := e.fnCamBuf.Call(ctx)
	if err != nil || len(resPtr) == 0 || resPtr[0] == 0 {
		return 0
	}
	maxCap := 65536
	if e.fnCamCap != nil {
		if rc, err := e.fnCamCap.Call(ctx); err == nil && len(rc) > 0 && rc[0] > 0 {
			maxCap = int(rc[0])
		}
	}
	n := len(data)
	if n > maxCap {
		n = maxCap
	}
	if !e.mem.Write(uint32(resPtr[0]), data[:n]) {
		return 0
	}
	_, _ = e.fnCamCommit.Call(ctx, uint64(n), uint64(format))
	return n
}

// SetSDConfig enables/disables the native SPI SD card and binds its CS pad (-1 = always selected).
func (e *Engine) SetSDConfig(enabled bool, csPad int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.SDSetConfig(enabled, csPad)
	}
}

// SDClear clears all sectors in the native SD card.
func (e *Engine) SDClear() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.SDClear()
	}
}

// SDPutSector loads one 512-byte sector into the native SD card.
func (e *Engine) SDPutSector(lba uint32, sector []byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.SDPutSector(lba, sector)
	}
}

// SDPopDirty drains one firmware-written sector from the native SD card.
func (e *Engine) SDPopDirty(dst []byte) (uint32, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.nativeMode {
		return 0, false
	}
	return liosim.SDPopDirty(dst)
}

// NewEngine compiles and instantiates a Lioslab WASM engine module (avr, esp, rp2040, stm32, nrf52, bcm).
func NewEngine(ctx context.Context, wasmBytes []byte, variant uint32, hooks EngineHooks) (*Engine, error) {
	if len(wasmBytes) == 0 {
		return nil, errors.New("empty WASM engine bytes")
	}
	// Use wazevo native JIT compiler with persistent disk cache and disabled DWARF debug retention
	cfg := wazero.NewRuntimeConfig().
		WithDebugInfoEnabled(false).
		WithCompilationCache(sharedWasmCompilationCache())
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	e := &Engine{rt: rt, hooks: hooks}

	// Register the 9 flat C ABI host imports in module "env" (matching crates/lio-abi/src/lib.rs).
	_, err := rt.NewHostModuleBuilder("env").
		NewFunctionBuilder().WithFunc(func(_ context.Context, pin, state uint32, cycle float64) {
		if e.hooks.OnPin != nil {
			e.hooks.OnPin(pin, state, uint64(cycle))
		}
	}).Export("host_pin").
		NewFunctionBuilder().WithFunc(func(_ context.Context, _ float64) {}).Export("host_wake").
		NewFunctionBuilder().WithFunc(func(_ context.Context, bus, op, data uint32, cycle float64) uint32 {
		if e.hooks.OnI2C != nil {
			return e.hooks.OnI2C(bus, op, data, uint64(cycle))
		}
		return 0
	}).Export("host_i2c").
		NewFunctionBuilder().WithFunc(func(_ context.Context, bus, mosi, bits uint32, cycle float64) uint32 {
		if e.hooks.OnSPI != nil {
			return e.hooks.OnSPI(bus, mosi, bits, uint64(cycle))
		}
		return 0
	}).Export("host_spi").
		NewFunctionBuilder().WithFunc(func(_ context.Context, uart, b uint32, cycle float64) {
		if e.hooks.OnUART != nil {
			e.hooks.OnUART(uart, byte(b), uint64(cycle))
		}
	}).Export("host_uart").
		NewFunctionBuilder().WithFunc(func(_ context.Context, _, _, _, _ uint32) uint32 { return 0 }).Export("host_block").
		NewFunctionBuilder().WithFunc(func(_ context.Context, m api.Module, op, port, ptr, length uint32) uint32 {
		if e.hooks.OnNet == nil || m == nil || m.Memory() == nil {
			return 0
		}
		switch op {
		case NetOpSend, NetOpLink:
			if length == 0 {
				return 0
			}
			if raw, ok := m.Memory().Read(ptr, length); ok {
				e.hooks.OnNet(op, port, raw)
			}
			return 0
		case NetOpName:
			if length == 0 {
				return 0
			}
			resp := e.hooks.OnNet(op, port, nil)
			if len(resp) == 0 {
				return 0
			}
			if uint32(len(resp)) > length {
				resp = resp[:length]
			}
			if m.Memory().Write(ptr, resp) {
				return uint32(len(resp))
			}
			return 0
		case NetOpRecv:
			if length == 0 {
				return 0
			}
			for _, recvPort := range []uint32{NetPortSTA, NetPortAP, NetPortEspNow} {
				resp := e.hooks.OnNet(NetOpRecv, recvPort, nil)
				if len(resp) == 0 {
					continue
				}
				if uint32(len(resp)) > length {
					resp = resp[:length]
				}
				if m.Memory().Write(ptr, resp) {
					return uint32(len(resp)) | (recvPort << 16)
				}
				return 0
			}
			return 0
		}
		return 0
	}).Export("host_net").
		NewFunctionBuilder().WithFunc(func(_ context.Context, m api.Module, op, ptr, length uint32) uint32 {
		if e.hooks.OnBT == nil || m == nil || m.Memory() == nil {
			return 0
		}
		switch op {
		case BtOpSend:
			if length == 0 {
				return 0
			}
			if raw, ok := m.Memory().Read(ptr, length); ok {
				e.hooks.OnBT(op, raw)
			}
			return 0
		case BtOpReset:
			e.hooks.OnBT(BtOpReset, nil)
			return 0
		case BtOpRecv:
			if length == 0 {
				return 0
			}
			resp := e.hooks.OnBT(BtOpRecv, nil)
			if len(resp) == 0 {
				return 0
			}
			if uint32(len(resp)) > length {
				resp = resp[:length]
			}
			if m.Memory().Write(ptr, resp) {
				return uint32(len(resp))
			}
			return 0
		}
		return 0
	}).Export("host_bt").
		NewFunctionBuilder().WithFunc(func(_ context.Context, m api.Module, op, bus, ptr, length uint32) uint32 {
		if e.hooks.OnAudio == nil || m == nil || m.Memory() == nil || length == 0 {
			return 0
		}
		if op == AudioOpRX {
			tmp := make([]byte, length)
			n := e.hooks.OnAudio(op, bus, tmp)
			if n > length {
				n = length
			}
			if n > 0 {
				m.Memory().Write(ptr, tmp[:n])
			}
			return n
		}
		if raw, ok := m.Memory().Read(ptr, length); ok {
			return e.hooks.OnAudio(op, bus, raw)
		}
		return 0
	}).Export("host_audio").
		Instantiate(ctx)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("register lio-abi env imports: %w", err)
	}

	mod, err := rt.Instantiate(ctx, wasmBytes)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("instantiate lioslab wasm: %w", err)
	}
	e.mod = mod
	e.mem = mod.Memory()
	if e.mem == nil {
		_ = rt.Close(ctx)
		return nil, errors.New("lioslab wasm module exposes no linear memory")
	}

	if fnVer := mod.ExportedFunction("lio_abi_version"); fnVer != nil {
		if res, err := fnVer.Call(ctx); err == nil && len(res) > 0 && res[0] != ExpectedABIVersion {
			// Still allow minor future ABI revisions if exports match, just note version
		}
	}

	e.fnInit = mod.ExportedFunction("lio_init")
	e.fnReset = mod.ExportedFunction("lio_reset")
	e.fnRun = mod.ExportedFunction("lio_run")
	e.fnStep = mod.ExportedFunction("lio_step")
	e.fnCycles = mod.ExportedFunction("lio_cycles")
	e.fnTimeUs = mod.ExportedFunction("lio_time_us")
	e.fnRegionCnt = mod.ExportedFunction("lio_region_count")
	e.fnRegionPtr = mod.ExportedFunction("lio_region_ptr")
	e.fnRegionLen = mod.ExportedFunction("lio_region_len")
	e.fnRegionBase = mod.ExportedFunction("lio_region_base")
	e.fnUartRX = mod.ExportedFunction("lio_uart_rx")
	e.fnPinExt = mod.ExportedFunction("lio_pin_ext")
	e.fnPinDrive = mod.ExportedFunction("lio_pin_drive")
	e.fnBPAdd = mod.ExportedFunction("lio_bp_add")
	e.fnBPClear = mod.ExportedFunction("lio_bp_clear")
	e.fnReg = mod.ExportedFunction("lio_reg")
	e.fnPeek = mod.ExportedFunction("lio_peek")
	e.fnSetFlashSz = mod.ExportedFunction("lio_set_flash_size")
	e.fnCamBuf = mod.ExportedFunction("lio_cam_buf")
	e.fnCamCap = mod.ExportedFunction("lio_cam_cap")
	e.fnCamCommit = mod.ExportedFunction("lio_cam_commit")

	if e.fnInit == nil || e.fnRun == nil || e.fnReset == nil {
		_ = rt.Close(ctx)
		return nil, errors.New("invalid lioslab wasm: missing lio_init/lio_run/lio_reset exports")
	}

	if _, err := e.fnInit.Call(ctx, uint64(variant)); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("lio_init(%d): %w", variant, err)
	}

	if fn := mod.ExportedFunction("lio_clock_hz"); fn != nil {
		if r, err := fn.Call(ctx); err == nil && len(r) > 0 {
			e.clockHz = uint32(r[0])
		}
	}
	if fn := mod.ExportedFunction("lio_vcc_mv"); fn != nil {
		if r, err := fn.Call(ctx); err == nil && len(r) > 0 {
			e.vccMV = uint32(r[0])
		}
	}
	if fn := mod.ExportedFunction("lio_pins_ptr"); fn != nil {
		if r, err := fn.Call(ctx); err == nil && len(r) > 0 {
			e.pinsPtr = uint32(r[0])
		}
	}
	if fn := mod.ExportedFunction("lio_pin_count"); fn != nil {
		if r, err := fn.Call(ctx); err == nil && len(r) > 0 {
			e.pinCnt = uint32(r[0])
		}
	}
	if fn := mod.ExportedFunction("lio_ring_ptr"); fn != nil {
		if r, err := fn.Call(ctx); err == nil && len(r) > 0 {
			e.ringPtr = uint32(r[0])
		}
	}
	return e, nil
}

// Close releases the native Rust session or wazero runtime and compiled module.
func (e *Engine) Close(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.Close()
		e.nativeMode = false
		return nil
	}
	if e.rt != nil {
		err := e.rt.Close(ctx)
		e.rt = nil
		return err
	}
	return nil
}

func (e *Engine) ClockHz() uint32 { return e.clockHz }
func (e *Engine) VCCmV() uint32   { return e.vccMV }
func (e *Engine) PinCount() int   { return int(e.pinCnt) }

// RegionInfo returns linear memory offset, length, and guest base address of region id.
func (e *Engine) RegionInfo(ctx context.Context, id uint32) (ptr, length, base uint32, ok bool) {
	if e.nativeMode {
		if id >= liosim.RegionCount() {
			return 0, 0, 0, false
		}
		return 0, liosim.RegionLen(id), liosim.RegionBase(id), true
	}
	if e.fnRegionCnt == nil || e.fnRegionPtr == nil || e.fnRegionLen == nil {
		return 0, 0, 0, false
	}
	rCnt, err := e.fnRegionCnt.Call(ctx)
	if err != nil || len(rCnt) == 0 || id >= uint32(rCnt[0]) {
		return 0, 0, 0, false
	}
	rPtr, err1 := e.fnRegionPtr.Call(ctx, uint64(id))
	rLen, err2 := e.fnRegionLen.Call(ctx, uint64(id))
	if err1 != nil || err2 != nil || len(rPtr) == 0 || len(rLen) == 0 {
		return 0, 0, 0, false
	}
	var b uint32
	if e.fnRegionBase != nil {
		if rBase, err := e.fnRegionBase.Call(ctx, uint64(id)); err == nil && len(rBase) > 0 {
			b = uint32(rBase[0])
		}
	}
	return uint32(rPtr[0]), uint32(rLen[0]), b, true
}

// WriteRegion writes data into guest memory region id (e.g. RegionFlash or RegionROM) at byte offset.
func (e *Engine) WriteRegion(ctx context.Context, id uint32, offset uint32, data []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		return liosim.WriteRegion(id, offset, data)
	}
	ptr, length, _, ok := e.RegionInfo(ctx, id)
	if !ok {
		return fmt.Errorf("region %d not available on this chip", id)
	}
	if offset >= length {
		return fmt.Errorf("write offset 0x%x exceeds region %d size 0x%x", offset, id, length)
	}
	n := uint32(len(data))
	if offset+n > length {
		n = length - offset
	}
	if !e.mem.Write(ptr+offset, data[:n]) {
		return fmt.Errorf("wasm linear memory write out of bounds at 0x%x", ptr+offset)
	}
	return nil
}

// Reset boots whatever firmware is loaded in flash.
func (e *Engine) Reset(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.Reset()
		e.drainNativeEventsLocked()
		return nil
	}
	_, err := e.fnReset.Call(ctx)
	return err
}

// Run executes up to cycles of virtual CPU time and returns a Stop* code.
func (e *Engine) Run(ctx context.Context, cycles float64) (uint32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		sc := liosim.Run(cycles)
		e.drainNativeEventsLocked()
		return sc, nil
	}
	e.callStack[0] = api.EncodeF64(cycles)
	if err := e.fnRun.CallWithStack(ctx, e.callStack[:1]); err != nil {
		return 0, err
	}
	return uint32(e.callStack[0]), nil
}

// Step executes a single CPU instruction.
func (e *Engine) Step(ctx context.Context) (uint32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		sc := liosim.Step()
		e.drainNativeEventsLocked()
		return sc, nil
	}
	if e.fnStep == nil {
		return 0, errors.New("lio_step unavailable")
	}
	e.callStack[0] = 0
	if err := e.fnStep.CallWithStack(ctx, e.callStack[:1]); err != nil {
		return 0, err
	}
	return uint32(e.callStack[0]), nil
}

// Cycles returns virtual CPU cycles elapsed since reset.
func (e *Engine) Cycles(ctx context.Context) uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		return liosim.Cycles()
	}
	if e.fnCycles == nil {
		return 0
	}
	e.callStack[0] = 0
	if err := e.fnCycles.CallWithStack(ctx, e.callStack[:1]); err != nil {
		return 0
	}
	return uint64(math.Float64frombits(e.callStack[0]))
}

// TimeUs returns virtual elapsed microseconds.
func (e *Engine) TimeUs(ctx context.Context) float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		return liosim.TimeUs()
	}
	if e.fnTimeUs == nil {
		return 0
	}
	e.callStack[0] = 0
	if err := e.fnTimeUs.CallWithStack(ctx, e.callStack[:1]); err != nil {
		return 0
	}
	return math.Float64frombits(e.callStack[0])
}

// ReadPins decodes the live PinState table from WASM linear memory or native Rust memory.
func (e *Engine) ReadPins() []PinState {
	return e.ReadPinsInto(nil)
}

// ReadPinsInto decodes the live PinState table into dst (reusing its backing array for zero-alloc ticks).
func (e *Engine) ReadPinsInto(dst []PinState) []PinState {
	e.mu.Lock()
	defer e.mu.Unlock()
	var raw []byte
	var n int
	if e.nativeMode {
		if e.pinCnt == 0 {
			return dst[:0]
		}
		need := int(e.pinCnt) * PinStateSize
		if len(e.nativePinBuf) < need {
			e.nativePinBuf = make([]byte, need)
		}
		copied := int(liosim.ReadPinsRaw(e.nativePinBuf[:need]))
		if copied == 0 {
			return dst[:0]
		}
		raw = e.nativePinBuf[:copied*PinStateSize]
		n = copied
	} else {
		if e.mem == nil || e.pinCnt == 0 {
			return dst[:0]
		}
		var ok bool
		raw, ok = e.mem.Read(e.pinsPtr, e.pinCnt*PinStateSize)
		if !ok {
			return dst[:0]
		}
		n = int(e.pinCnt)
	}
	if cap(dst) < n {
		dst = make([]PinState, n)
	} else {
		dst = dst[:n]
	}
	for i := 0; i < n; i++ {
		o := i * PinStateSize
		dst[i] = PinState{
			Level:      raw[o],
			Mode:       raw[o+1],
			Pull:       raw[o+2],
			Func:       raw[o+3],
			Millivolts: binary.LittleEndian.Uint16(raw[o+4 : o+6]),
			Fault:      raw[o+6],
			Duty:       raw[o+7],
		}
	}
	return dst
}

// SetPinExt drives an external digital or analog voltage onto an MCU pad.
func (e *Engine) SetPinExt(ctx context.Context, pin int, extMode uint8, millivolts uint16) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.PinExt(pin, extMode, millivolts)
		return
	}
	if e.fnPinExt == nil || pin < 0 {
		return
	}
	e.callStack[0] = uint64(pin)
	e.callStack[1] = uint64(extMode)
	e.callStack[2] = uint64(millivolts)
	_ = e.fnPinExt.CallWithStack(ctx, e.callStack[:3])
}

// SendUartRX queues an incoming serial byte into UART uartIdx.
func (e *Engine) SendUartRX(ctx context.Context, uartIdx uint32, b byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.UartRX(uartIdx, b)
		return
	}
	if e.fnUartRX == nil {
		return
	}
	e.callStack[0] = uint64(uartIdx)
	e.callStack[1] = uint64(b)
	_ = e.fnUartRX.CallWithStack(ctx, e.callStack[:2])
}

// AddBreakpoint adds a guest PC breakpoint address.
func (e *Engine) AddBreakpoint(ctx context.Context, addr uint32) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		return liosim.BPAdd(addr)
	}
	if e.fnBPAdd == nil {
		return false
	}
	res, err := e.fnBPAdd.Call(ctx, uint64(addr))
	return err == nil && len(res) > 0 && res[0] != 0
}

// ClearBreakpoints removes all breakpoints.
func (e *Engine) ClearBreakpoints(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		liosim.BPClear()
		return
	}
	if e.fnBPClear != nil {
		_, _ = e.fnBPClear.Call(ctx)
	}
}

// Reg reads a 32-bit CPU register by Lioslab register ID.
func (e *Engine) Reg(ctx context.Context, id uint32) uint32 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		return liosim.Reg(id)
	}
	if e.fnReg == nil {
		return 0
	}
	res, err := e.fnReg.Call(ctx, uint64(id))
	if err != nil || len(res) == 0 {
		return 0
	}
	return uint32(res[0])
}

// MemorySize returns the WASM module's current linear memory size in bytes.
func (e *Engine) MemorySize() uint32 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		var total uint32
		cnt := liosim.RegionCount()
		for i := uint32(0); i < cnt; i++ {
			total += liosim.RegionLen(i)
		}
		return total
	}
	if e.mem == nil {
		return 0
	}
	return e.mem.Size()
}

// SetFlashSize resizes emulated SPI flash (1/2/4/8/16 MB) on ESP32 family engines.
func (e *Engine) SetFlashSize(ctx context.Context, bytes uint32) uint32 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nativeMode {
		return liosim.SetFlashSize(bytes)
	}
	if e.fnSetFlashSz == nil || bytes == 0 {
		return 0
	}
	res, err := e.fnSetFlashSz.Call(ctx, uint64(bytes))
	if err != nil || len(res) == 0 {
		return 0
	}
	return uint32(res[0])
}

// CaptureInto records a sparse 16 KB copy-on-write snapshot directly from WASM linear memory (zero full copy).
func (e *Engine) CaptureInto(store *SnapshotStore) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mem == nil || store == nil {
		return
	}
	raw, ok := e.mem.Read(0, e.mem.Size())
	if !ok {
		return
	}
	store.Capture(raw)
}

// RestoreSnapshot rewinds WASM linear memory in place from a sparse MemorySnapshot.
func (e *Engine) RestoreSnapshot(sn *MemorySnapshot) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mem == nil || sn == nil {
		return errors.New("invalid snapshot")
	}
	raw, ok := e.mem.Read(0, e.mem.Size())
	if !ok {
		return errors.New("failed to access wasm linear memory")
	}
	if !sn.Restore(raw) {
		return errors.New("snapshot exceeds current wasm memory size")
	}
	return nil
}

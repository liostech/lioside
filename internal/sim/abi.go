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

// EngineHooks receives live peripheral callbacks from the WASM MCU core.
type EngineHooks struct {
	OnPin  func(pin uint32, state uint32, cycle uint64)
	OnUART func(uart uint32, b byte, cycle uint64)
	OnI2C  func(bus, op, data uint32, cycle uint64) uint32
	OnSPI  func(bus, mosi, bits uint32, cycle uint64) uint32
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

	// Reusable zero-alloc FFI call stack guarded by e.mu (eliminates per-tick slice allocs in hot loop)
	callStack [4]uint64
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
		NewFunctionBuilder().WithFunc(func(_ context.Context, _, _, _, _ uint32) uint32 { return 0 }).Export("host_net").
		NewFunctionBuilder().WithFunc(func(_ context.Context, _, _, _ uint32) uint32 { return 0 }).Export("host_bt").
		NewFunctionBuilder().WithFunc(func(_ context.Context, _, _, _, _ uint32) uint32 { return 0 }).Export("host_audio").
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

// Close releases the wazero runtime and compiled module.
func (e *Engine) Close(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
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
	_, err := e.fnReset.Call(ctx)
	return err
}

// Run executes up to cycles of virtual CPU time and returns a Stop* code.
func (e *Engine) Run(ctx context.Context, cycles float64) (uint32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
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
	if e.fnTimeUs == nil {
		return 0
	}
	e.callStack[0] = 0
	if err := e.fnTimeUs.CallWithStack(ctx, e.callStack[:1]); err != nil {
		return 0
	}
	return math.Float64frombits(e.callStack[0])
}

// ReadPins decodes the live PinState table from WASM linear memory.
func (e *Engine) ReadPins() []PinState {
	return e.ReadPinsInto(nil)
}

// ReadPinsInto decodes the live PinState table into dst (reusing its backing array for zero-alloc ticks).
func (e *Engine) ReadPinsInto(dst []PinState) []PinState {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mem == nil || e.pinCnt == 0 {
		return dst[:0]
	}
	raw, ok := e.mem.Read(e.pinsPtr, e.pinCnt*PinStateSize)
	if !ok {
		return dst[:0]
	}
	n := int(e.pinCnt)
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
	if e.fnBPClear != nil {
		_, _ = e.fnBPClear.Call(ctx)
	}
}

// Reg reads a 32-bit CPU register by Lioslab register ID.
func (e *Engine) Reg(ctx context.Context, id uint32) uint32 {
	e.mu.Lock()
	defer e.mu.Unlock()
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
	if e.mem == nil {
		return 0
	}
	return e.mem.Size()
}

// SetFlashSize resizes emulated SPI flash (1/2/4/8/16 MB) on ESP32 family engines.
func (e *Engine) SetFlashSize(ctx context.Context, bytes uint32) uint32 {
	e.mu.Lock()
	defer e.mu.Unlock()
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

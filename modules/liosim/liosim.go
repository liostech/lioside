package liosim

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"github.com/egoist/mygo/ffi"
)

//go:embed mygo-plugin.json
var manifest []byte

const (
	FamilyAVR    uint32 = 0
	FamilyESP    uint32 = 1
	FamilyRP2040 uint32 = 2
	FamilySTM32  uint32 = 3
	FamilyNRF52  uint32 = 4

	EventPin  uint32 = 1
	EventUART uint32 = 2
)

// NativeEvent mirrors #[repr(C)] NativeEvent in modules/liosim/rust/src/lib.rs (24 bytes).
type NativeEvent struct {
	Cycle     uint64
	Kind      uint32
	PortOrPin uint32
	Value     uint32
	Pad       uint32
}

// FamilyID maps Lioslab board family strings ("avr", "esp", "rp2040", "stm32", "nrf52") to native enum IDs.
func FamilyID(family string) (uint32, bool) {
	switch family {
	case "avr":
		return FamilyAVR, true
	case "esp":
		return FamilyESP, true
	case "rp2040":
		return FamilyRP2040, true
	case "stm32":
		return FamilySTM32, true
	case "nrf52":
		return FamilyNRF52, true
	default:
		return 0, false
	}
}

var lib = initLibrary()

func initLibrary() *ffi.Library {
	l := ffi.New("liosim_native", manifest)
	if _, file, _, ok := runtime.Caller(0); ok {
		dir := filepath.Dir(file)
		l.From(dir)
		// Convenience for local dev/test: if MYGO_NATIVE_LIOSIM_NATIVE is unset and cargo release output exists, wire it!
		if os.Getenv(ffi.EnvVar("liosim_native")) == "" {
			ext := ".so"
			if runtime.GOOS == "darwin" {
				ext = ".dylib"
			} else if runtime.GOOS == "windows" {
				ext = ".dll"
			}
			cand := filepath.Join(dir, "rust", "target", "release", "libliosim_native"+ext)
			if runtime.GOOS == "windows" {
				cand = filepath.Join(dir, "rust", "target", "release", "liosim_native.dll")
			}
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				_ = os.Setenv(ffi.EnvVar("liosim_native"), cand)
			}
		}
	}
	return l
}

var fns struct {
	ABIVersion   func() uint32                                             `ffi:"liosim_abi_version"`
	Init         func(family, variant uint32) int32                        `ffi:"liosim_init"`
	Close        func()                                                    `ffi:"liosim_close"`
	Reset        func()                                                    `ffi:"liosim_reset"`
	Run          func(cycles float64) uint32                               `ffi:"liosim_run"`
	Step         func() uint32                                             `ffi:"liosim_step"`
	Cycles       func() float64                                            `ffi:"liosim_cycles"`
	TimeUs       func() float64                                            `ffi:"liosim_time_us"`
	ClockHz      func() uint32                                             `ffi:"liosim_clock_hz"`
	VCCmV        func() uint32                                             `ffi:"liosim_vcc_mv"`
	PinCount     func() uint32                                             `ffi:"liosim_pin_count"`
	ReadPins     func(dst uintptr, maxBytes uint32) uint32                 `ffi:"liosim_read_pins"`
	RegionCount  func() uint32                                             `ffi:"liosim_region_count"`
	RegionLen    func(id uint32) uint32                                    `ffi:"liosim_region_len"`
	RegionBase   func(id uint32) uint32                                    `ffi:"liosim_region_base"`
	WriteRegion  func(id, offset uint32, src uintptr, length uint32) int32 `ffi:"liosim_write_region"`
	SetFlashSize func(bytes uint32) uint32                                 `ffi:"liosim_set_flash_size"`
	UartRX       func(uart, b uint32)                                      `ffi:"liosim_uart_rx"`
	PinExt       func(pin, level, millivolts uint32)                       `ffi:"liosim_pin_ext"`
	BPAdd        func(addr uint32) uint32                                  `ffi:"liosim_bp_add"`
	BPClear      func()                                                    `ffi:"liosim_bp_clear"`
	Reg          func(id uint32) uint32                                    `ffi:"liosim_reg"`
	Peek         func(addr uint32) uint32                                  `ffi:"liosim_peek"`
	DrainEvents  func(dst uintptr, maxEvents uint32) uint32                `ffi:"liosim_drain_events"`
}

// Available reports whether the native Rust liosim_native shared library is present and bound.
func Available() bool {
	return lib.Bind(&fns) == nil
}

// LibraryPath returns the resolved dynamic library path if available.
func LibraryPath() (string, error) {
	return lib.Path()
}

// Init creates a native Rust SoC instance for (family, variant).
func Init(family, variant uint32) error {
	if err := lib.Bind(&fns); err != nil {
		return err
	}
	if rc := fns.Init(family, variant); rc != 0 {
		return fmt.Errorf("liosim_init(%d, %d) failed (%d)", family, variant, rc)
	}
	return nil
}

func Close() {
	if lib.Bind(&fns) == nil {
		fns.Close()
	}
}

func Reset()                       { fns.Reset() }
func Run(cycles float64) uint32    { return fns.Run(cycles) }
func Step() uint32                 { return fns.Step() }
func Cycles() uint64               { return uint64(fns.Cycles()) }
func TimeUs() float64              { return fns.TimeUs() }
func ClockHz() uint32              { return fns.ClockHz() }
func VCCmV() uint32                { return fns.VCCmV() }
func PinCount() uint32             { return fns.PinCount() }
func RegionCount() uint32          { return fns.RegionCount() }
func RegionLen(id uint32) uint32   { return fns.RegionLen(id) }
func RegionBase(id uint32) uint32  { return fns.RegionBase(id) }
func SetFlashSize(b uint32) uint32 { return fns.SetFlashSize(b) }
func UartRX(uart uint32, b byte)   { fns.UartRX(uart, uint32(b)) }
func PinExt(pin int, extMode uint8, mv uint16) {
	if pin >= 0 {
		fns.PinExt(uint32(pin), uint32(extMode), uint32(mv))
	}
}
func BPAdd(addr uint32) bool  { return fns.BPAdd(addr) != 0 }
func BPClear()                { fns.BPClear() }
func Reg(id uint32) uint32    { return fns.Reg(id) }
func Peek(addr uint32) uint32 { return fns.Peek(addr) }

// ReadPinsRaw copies the packed 8-byte PinState structs into dst and returns the number of pins copied.
func ReadPinsRaw(dst []byte) uint32 {
	if len(dst) == 0 {
		return 0
	}
	n := fns.ReadPins(uintptr(unsafe.Pointer(&dst[0])), uint32(len(dst)))
	runtime.KeepAlive(dst)
	return n
}

// WriteRegion copies data into guest memory region id at byte offset.
func WriteRegion(id, offset uint32, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	rc := fns.WriteRegion(id, offset, uintptr(unsafe.Pointer(&data[0])), uint32(len(data)))
	runtime.KeepAlive(data)
	if rc < 0 {
		return fmt.Errorf("liosim_write_region(id=%d, off=0x%x, len=%d) failed (%d)", id, offset, len(data), rc)
	}
	return nil
}

// DrainEvents copies buffered native UART and Pin events into dst and returns the count drained.
func DrainEvents(dst []NativeEvent) int {
	if len(dst) == 0 {
		return 0
	}
	n := fns.DrainEvents(uintptr(unsafe.Pointer(&dst[0])), uint32(len(dst)))
	runtime.KeepAlive(dst)
	return int(n)
}

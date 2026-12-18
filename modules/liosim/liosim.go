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
	EventI2C  uint32 = 3
	EventSPI  uint32 = 4

	NetOpSend uint32 = 0
	NetOpRecv uint32 = 1
	NetOpLink uint32 = 2
	NetOpName uint32 = 3

	NetPortSTA uint32 = 0
	NetPortAP  uint32 = 1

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
	libFileName := "libliosim_native.so"
	if runtime.GOOS == "darwin" {
		libFileName = "libliosim_native.dylib"
	} else if runtime.GOOS == "windows" {
		libFileName = "liosim_native.dll"
	}

	var candidates []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, libFileName),
			filepath.Join(exeDir, "..", "Resources", libFileName),
			filepath.Join(exeDir, "..", "Frameworks", libFileName),
			filepath.Join(exeDir, "..", "lib", libFileName),
		)
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		dir := filepath.Dir(file)
		l.From(dir)
		candidates = append(candidates,
			filepath.Join(dir, "rust", "target", "release", libFileName),
			filepath.Join(dir, libFileName),
		)
	}
	if os.Getenv(ffi.EnvVar("liosim_native")) == "" {
		for _, cand := range candidates {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				_ = os.Setenv(ffi.EnvVar("liosim_native"), cand)
				break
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
	I2CSetAddr   func(addr7, enabled uint32)                               `ffi:"liosim_i2c_set_addr"`
	NetSetSSID   func(src uintptr, length uint32)                          `ffi:"liosim_net_set_ssid"`
	NetSend      func(port uint32, src uintptr, length uint32) int32       `ffi:"liosim_net_send"`
	NetRecv      func(outOp, outPort, dst uintptr, maxLen uint32) uint32   `ffi:"liosim_net_recv"`
	BTSend       func(src uintptr, length uint32) int32                    `ffi:"liosim_bt_send"`
	BTRecv       func(outOp, dst uintptr, maxLen uint32) int32             `ffi:"liosim_bt_recv"`
	AudioSpeaker func(muted, vol uint32)                                   `ffi:"liosim_audio_set_speaker"`
	AudioMicMode func(mode, freqHz uint32)                                 `ffi:"liosim_audio_set_mic_mode"`
	AudioLoadWAV func(samples uintptr, count, rate uint32)                 `ffi:"liosim_audio_load_wav"`
	AudioStatus  func(outTxRate, outRxRate, outSpkVU, outMicVU uintptr)    `ffi:"liosim_audio_status"`
	AudioBeep    func(freqHz, durationMs float32)                          `ffi:"liosim_audio_beep"`
	CamEnabled   func(enabled uint32)                                      `ffi:"liosim_cam_set_enabled"`
	CamSetFrame  func(src uintptr, length, fmt uint32) int32               `ffi:"liosim_cam_set_frame"`
	SDSetConfig  func(enabled uint32, csPad int32)                         `ffi:"liosim_sd_set_config"`
	SDClear      func()                                                    `ffi:"liosim_sd_clear"`
	SDPutSector  func(lba uint32, src uintptr) int32                       `ffi:"liosim_sd_put_sector"`
	SDGetSector  func(lba uint32, dst uintptr) int32                       `ffi:"liosim_sd_get_sector"`
	SDPopDirty   func(outLba, dst uintptr) int32                           `ffi:"liosim_sd_pop_dirty"`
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

// DrainEvents copies buffered native UART, Pin, I2C, and SPI events into dst and returns the count drained.
func DrainEvents(dst []NativeEvent) int {
	if len(dst) == 0 {
		return 0
	}
	n := fns.DrainEvents(uintptr(unsafe.Pointer(&dst[0])), uint32(len(dst)))
	runtime.KeepAlive(dst)
	return int(n)
}

// I2CSetAddr registers or clears a 7-bit I2C peripheral address that responds with ACK in native mode.
func I2CSetAddr(addr7 uint8, enabled bool) {
	if fns.I2CSetAddr == nil {
		return
	}
	v := uint32(0)
	if enabled {
		v = 1
	}
	fns.I2CSetAddr(uint32(addr7&0x7F), v)
}

// NetSetSSID sets the virtual WPA2 SSID reported to the MCU on NET_NAME.
func NetSetSSID(ssid string) {
	if fns.NetSetSSID == nil {
		return
	}
	b := []byte(ssid)
	if len(b) == 0 {
		fns.NetSetSSID(0, 0)
		return
	}
	if len(b) > 32 {
		b = b[:32]
	}
	fns.NetSetSSID(uintptr(unsafe.Pointer(&b[0])), uint32(len(b)))
	runtime.KeepAlive(b)
}

// NetSend queues an Ethernet frame from the Go host network bridge into the MCU's virtual radio.
func NetSend(port uint32, frame []byte) bool {
	if fns.NetSend == nil || len(frame) == 0 {
		return false
	}
	rc := fns.NetSend(port, uintptr(unsafe.Pointer(&frame[0])), uint32(len(frame)))
	runtime.KeepAlive(frame)
	return rc > 0
}

// NetRecv pops one pending NET_SEND or NET_LINK packet emitted by the MCU into dst.
func NetRecv(dst []byte) (op uint32, port uint32, n int, ok bool) {
	if fns.NetRecv == nil || len(dst) == 0 {
		return 0, 0, 0, false
	}
	got := fns.NetRecv(
		uintptr(unsafe.Pointer(&op)),
		uintptr(unsafe.Pointer(&port)),
		uintptr(unsafe.Pointer(&dst[0])),
		uint32(len(dst)),
	)
	runtime.KeepAlive(dst)
	if got == 0 {
		return 0, 0, 0, false
	}
	return op, port, int(got), true
}

// BTSend queues an H4 HCI Event or ACL packet from the Go virtual Bluetooth controller into the MCU.
func BTSend(pkt []byte) bool {
	if fns.BTSend == nil || len(pkt) == 0 {
		return false
	}
	rc := fns.BTSend(uintptr(unsafe.Pointer(&pkt[0])), uint32(len(pkt)))
	runtime.KeepAlive(pkt)
	return rc > 0
}

// BTRecv pops one pending BT_SEND or BT_RESET HCI packet emitted by the MCU into dst.
func BTRecv(dst []byte) (op uint32, n int, ok bool) {
	if fns.BTRecv == nil || len(dst) == 0 {
		return 0, 0, false
	}
	got := fns.BTRecv(
		uintptr(unsafe.Pointer(&op)),
		uintptr(unsafe.Pointer(&dst[0])),
		uint32(len(dst)),
	)
	runtime.KeepAlive(dst)
	if got < 0 {
		return 0, 0, false
	}
	return op, int(got), true
}

// AudioSetSpeaker configures native speaker mute and volume (0..100).
func AudioSetSpeaker(muted bool, volumePct uint32) {
	if fns.AudioSpeaker == nil {
		return
	}
	m := uint32(0)
	if muted {
		m = 1
	}
	fns.AudioSpeaker(m, volumePct)
}

// AudioSetMicMode selects the virtual I2S mic source (Off/Tone/Noise/Live/WAV) and tone frequency.
func AudioSetMicMode(mode, freqHz uint32) {
	if fns.AudioMicMode == nil {
		return
	}
	fns.AudioMicMode(mode, freqHz)
}

// AudioLoadWAV uploads mono 16-bit PCM samples into the native WAV mic loop buffer.
func AudioLoadWAV(samples []int16, sampleRate uint32) {
	if fns.AudioLoadWAV == nil {
		return
	}
	if len(samples) == 0 {
		fns.AudioLoadWAV(0, 0, sampleRate)
		return
	}
	fns.AudioLoadWAV(uintptr(unsafe.Pointer(&samples[0])), uint32(len(samples)), sampleRate)
	runtime.KeepAlive(samples)
}

// AudioStatus reads current I2S TX/RX sample rates and live speaker/mic VU levels (0..1000).
func AudioStatus() (txRate, rxRate, spkVU, micVU uint32) {
	if fns.AudioStatus == nil {
		return 16000, 16000, 0, 0
	}
	fns.AudioStatus(
		uintptr(unsafe.Pointer(&txRate)),
		uintptr(unsafe.Pointer(&rxRate)),
		uintptr(unsafe.Pointer(&spkVU)),
		uintptr(unsafe.Pointer(&micVU)),
	)
	return
}

// AudioBeep synthesizes a short PWM piezo buzzer tone slice through the native speaker stream.
func AudioBeep(freqHz, durationMs float32) {
	if fns.AudioBeep != nil {
		fns.AudioBeep(freqHz, durationMs)
	}
}

// CamSetEnabled enables or disables the native OV2640 SCCB (I2C 0x30) responder.
func CamSetEnabled(enabled bool) {
	if fns.CamEnabled == nil {
		return
	}
	v := uint32(0)
	if enabled {
		v = 1
	}
	fns.CamEnabled(v)
}

// CamSetFrame uploads a JPEG (fmt=0) or raw (fmt=1) camera frame (<= 64 KB) into ESP32 LCD_CAM.
// Passing an empty slice reverts to the built-in 320x240 SMPTE test pattern.
func CamSetFrame(data []byte, format uint32) int {
	if fns.CamSetFrame == nil {
		return 0
	}
	if len(data) == 0 {
		return int(fns.CamSetFrame(0, 0, format))
	}
	n := fns.CamSetFrame(uintptr(unsafe.Pointer(&data[0])), uint32(len(data)), format)
	runtime.KeepAlive(data)
	return int(n)
}

// SDSetConfig enables/disables the native SPI SD card and binds its chip-select pad (-1 = always selected).
func SDSetConfig(enabled bool, csPad int) {
	if fns.SDSetConfig == nil {
		return
	}
	v := uint32(0)
	if enabled {
		v = 1
	}
	fns.SDSetConfig(v, int32(csPad))
}

// SDClear clears all sectors in the native sparse SD card image.
func SDClear() {
	if fns.SDClear != nil {
		fns.SDClear()
	}
}

// SDPutSector writes one 512-byte sector into the native SD card image.
func SDPutSector(lba uint32, sector []byte) bool {
	if fns.SDPutSector == nil || len(sector) < 512 {
		return false
	}
	rc := fns.SDPutSector(lba, uintptr(unsafe.Pointer(&sector[0])))
	runtime.KeepAlive(sector)
	return rc == 0
}

// SDPopDirty pops one firmware-written 512-byte sector from the native SD card so Go can sync it to disk.
func SDPopDirty(dst []byte) (lba uint32, ok bool) {
	if fns.SDPopDirty == nil || len(dst) < 512 {
		return 0, false
	}
	got := fns.SDPopDirty(uintptr(unsafe.Pointer(&lba)), uintptr(unsafe.Pointer(&dst[0])))
	runtime.KeepAlive(dst)
	return lba, got > 0
}

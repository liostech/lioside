package serial

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// USBHardwareMatch describes an identified microcontroller board or USB-UART bridge from USB VID:PID.
type USBHardwareMatch struct {
	Name      string // Human-readable board or bridge name (e.g., "ESP32-S3/C3 Native USB", "Arduino Uno")
	BoardHint string // Suggested PlatformIO board ID when uniquely identifiable (e.g., "uno", "pico", "esp32-s3-devkitc-1")
	Exact     bool   // True when the USB VID:PID belongs directly to an MCU board rather than a generic USB-UART bridge
}

var hwidVIDPIDRe = regexp.MustCompile(`(?i)VID:PID=([0-9a-f]{4}):([0-9a-f]{4})`)

// ParseHWIDVIDPID extracts uppercase 4-hex VID and PID from a PlatformIO/pyserial HWID string
// such as "USB VID:PID=303A:1001 SER=..." or "USB VID:PID=1A86:7523 LOCATION=1-2".
func ParseHWIDVIDPID(hwid string) (vid, pid string) {
	m := hwidVIDPIDRe.FindStringSubmatch(hwid)
	if len(m) != 3 {
		return "", ""
	}
	return strings.ToUpper(m[1]), strings.ToUpper(m[2])
}

// IdentifyUSBHardware identifies an embedded board or USB-UART bridge from USB VID, PID, and optional USB product string.
func IdentifyUSBHardware(vid, pid, product string) (USBHardwareMatch, bool) {
	v := strings.ToUpper(strings.TrimSpace(vid))
	p := strings.ToUpper(strings.TrimSpace(pid))
	prodLow := strings.ToLower(strings.TrimSpace(product))
	if v == "" {
		return USBHardwareMatch{}, false
	}

	// 1. Exact VID:PID matches for native-USB MCUs & debuggers
	switch v + ":" + p {
	// Espressif Systems native USB-JTAG / USB-CDC
	case "303A:1001":
		if strings.Contains(prodLow, "c3") {
			return USBHardwareMatch{Name: "ESP32-C3 Native USB-JTAG", BoardHint: "esp32-c3-devkitm-1", Exact: true}, true
		}
		if strings.Contains(prodLow, "c6") {
			return USBHardwareMatch{Name: "ESP32-C6 Native USB-JTAG", BoardHint: "esp32-c6-devkitc-1", Exact: true}, true
		}
		return USBHardwareMatch{Name: "ESP32-S3/C3 Native USB-JTAG", BoardHint: "esp32-s3-devkitc-1", Exact: true}, true
	case "303A:0002":
		return USBHardwareMatch{Name: "ESP32-S2 Native USB", BoardHint: "esp32-s2-saola-1", Exact: true}, true
	case "303A:0009":
		return USBHardwareMatch{Name: "ESP32-S3 USB CDC", BoardHint: "esp32-s3-devkitc-1", Exact: true}, true
	case "303A:1002":
		return USBHardwareMatch{Name: "ESP-Prog / Espressif USB Bridge", BoardHint: "esp32-s3-devkitc-1", Exact: true}, true

	// Arduino official boards
	case "2341:0043", "2341:0001", "2A03:0043":
		return USBHardwareMatch{Name: "Arduino Uno", BoardHint: "uno", Exact: true}, true
	case "2341:0042", "2341:0010", "2A03:0042":
		return USBHardwareMatch{Name: "Arduino Mega 2560", BoardHint: "megaatmega2560", Exact: true}, true
	case "2341:8036", "2341:0036", "2A03:8036":
		return USBHardwareMatch{Name: "Arduino Leonardo", BoardHint: "leonardo", Exact: true}, true
	case "2341:8037", "2341:0037":
		return USBHardwareMatch{Name: "Arduino Micro", BoardHint: "micro", Exact: true}, true
	case "2341:0069":
		return USBHardwareMatch{Name: "Arduino Uno R4 Minima", BoardHint: "uno_r4_minima", Exact: true}, true
	case "2341:1002":
		return USBHardwareMatch{Name: "Arduino Uno R4 WiFi", BoardHint: "uno_r4_wifi", Exact: true}, true
	case "2341:0070":
		return USBHardwareMatch{Name: "Arduino Nano ESP32", BoardHint: "arduino_nano_esp32", Exact: true}, true
	case "2341:0058":
		return USBHardwareMatch{Name: "Arduino Nano Every", BoardHint: "nano_every", Exact: true}, true

	// Raspberry Pi Pico / RP2040 / RP2350
	case "2E8A:0003", "2E8A:0005", "2E8A:000A", "2E8A:F00A":
		return USBHardwareMatch{Name: "Raspberry Pi Pico (RP2040)", BoardHint: "pico", Exact: true}, true
	case "2E8A:000F", "2E8A:0009":
		return USBHardwareMatch{Name: "Raspberry Pi Pico 2 (RP2350)", BoardHint: "rpipico2", Exact: true}, true
	case "2E8A:000C":
		return USBHardwareMatch{Name: "Raspberry Pi Debug Probe (CMSIS-DAP)", Exact: true}, true

	// STMicroelectronics ST-Link & STM32 USB CDC/DFU
	case "0483:3748", "0483:374B", "0483:374E", "0483:374F", "0483:3752", "0483:3754":
		return USBHardwareMatch{Name: "STM32 ST-Link (Nucleo / Discovery)", BoardHint: "nucleo_f446re", Exact: true}, true
	case "0483:5740":
		return USBHardwareMatch{Name: "STM32 Virtual COM Port (USB CDC)", BoardHint: "blackpill_f411ce", Exact: true}, true
	case "0483:DF11":
		return USBHardwareMatch{Name: "STM32 DFU Bootloader", BoardHint: "blackpill_f411ce", Exact: true}, true

	// Teensy (PJRC)
	case "16C0:0483", "16C0:0478":
		return USBHardwareMatch{Name: "Teensy USB Serial", BoardHint: "teensy41", Exact: true}, true

	// ARM CMSIS-DAP / BBC micro:bit
	case "0D28:0204":
		return USBHardwareMatch{Name: "BBC micro:bit / ARM DAPLink", BoardHint: "bbcmicrobit_v2", Exact: true}, true

	// Segger J-Link
	case "1366:0101", "1366:0105", "1366:1015", "1366:1020":
		return USBHardwareMatch{Name: "SEGGER J-Link Debug Probe", Exact: true}, true

	// Generic USB-UART bridges (MCU behind bridge cannot be uniquely determined from USB descriptors alone)
	case "1A86:7523":
		return USBHardwareMatch{Name: "WCH CH340 USB-UART (ESP / Arduino / STM32)"}, true
	case "1A86:55D4":
		return USBHardwareMatch{Name: "WCH CH9102 USB-UART (ESP32)"}, true
	case "1A86:55D3":
		return USBHardwareMatch{Name: "WCH CH343 USB-UART"}, true
	case "10C4:EA60", "10C4:EA70", "10C4:EA71":
		return USBHardwareMatch{Name: "Silicon Labs CP210x USB-UART (ESP32)"}, true
	case "0403:6001", "0403:6010", "0403:6014", "0403:6015":
		return USBHardwareMatch{Name: "FTDI USB-UART / JTAG"}, true
	case "067B:2303", "067B:23A3":
		return USBHardwareMatch{Name: "Prolific PL2303 USB-UART"}, true
	}

	// 2. Vendor-level fallback for well-known embedded vendors
	switch v {
	case "303A":
		return USBHardwareMatch{Name: "Espressif ESP32 USB Device", BoardHint: "esp32-s3-devkitc-1", Exact: true}, true
	case "2341", "2A03":
		return USBHardwareMatch{Name: "Arduino USB Board", BoardHint: "uno", Exact: true}, true
	case "2E8A":
		return USBHardwareMatch{Name: "Raspberry Pi RP2040/RP2350", BoardHint: "pico", Exact: true}, true
	case "0483":
		return USBHardwareMatch{Name: "STMicroelectronics STM32", Exact: true}, true
	case "239A":
		if product != "" {
			return USBHardwareMatch{Name: "Adafruit " + product, Exact: true}, true
		}
		return USBHardwareMatch{Name: "Adafruit USB Board", Exact: true}, true
	case "1B4F":
		return USBHardwareMatch{Name: "SparkFun USB Board", Exact: true}, true
	case "2886":
		return USBHardwareMatch{Name: "Seeed Studio XIAO / USB Board", Exact: true}, true
	case "1915":
		return USBHardwareMatch{Name: "Nordic nRF52 / nRF53 USB", Exact: true}, true
	case "1A86":
		return USBHardwareMatch{Name: "WCH USB-UART Bridge"}, true
	case "10C4":
		return USBHardwareMatch{Name: "Silicon Labs CP210x USB-UART"}, true
	case "0403":
		return USBHardwareMatch{Name: "FTDI USB-UART"}, true
	}
	return USBHardwareMatch{}, false
}

// readLinuxSysfsUSB reads idVendor, idProduct, manufacturer, and product from /sys/class/tty/<dev>
// by walking up parent sysfs directories (pure Go, < 0.5 ms, zero CGO).
func readLinuxSysfsUSB(portPath string) (vid, pid, manufacturer, product string) {
	if runtime.GOOS != "linux" {
		return "", "", "", ""
	}
	base := filepath.Base(portPath)
	if base == "" || base == "." || base == "/" {
		return "", "", "", ""
	}
	devLink := filepath.Join("/sys/class/tty", base, "device")
	resolved, err := filepath.EvalSymlinks(devLink)
	if err != nil {
		return "", "", "", ""
	}
	dir := resolved
	for depth := 0; depth < 6; depth++ {
		vBytes, errV := os.ReadFile(filepath.Join(dir, "idVendor"))
		pBytes, errP := os.ReadFile(filepath.Join(dir, "idProduct"))
		if errV == nil && errP == nil {
			vid = strings.ToUpper(strings.TrimSpace(string(vBytes)))
			pid = strings.ToUpper(strings.TrimSpace(string(pBytes)))
			if mBytes, err := os.ReadFile(filepath.Join(dir, "manufacturer")); err == nil {
				manufacturer = strings.TrimSpace(string(mBytes))
			}
			if prBytes, err := os.ReadFile(filepath.Join(dir, "product")); err == nil {
				product = strings.TrimSpace(string(prBytes))
			}
			return vid, pid, manufacturer, product
		}
		parent := filepath.Dir(dir)
		if parent == dir || parent == "/" || parent == "/sys" {
			break
		}
		dir = parent
	}
	return "", "", "", ""
}

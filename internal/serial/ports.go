package serial

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/liostech/lioside/internal/pio"
)

// CommonBaudRates lists standard and embedded-specific serial speeds (including ESP8266 74880).
var CommonBaudRates = []int{
	9600,
	19200,
	38400,
	57600,
	74880,
	115200,
	230400,
	460800,
	921600,
	1000000,
	1500000,
}

// PortInfo describes a discovered serial port.
type PortInfo struct {
	Path        string
	Description string
	HWID        string
	Preferred   bool
}

// Label returns a compact human-readable label for dropdowns.
func (p PortInfo) Label() string {
	if p.Description != "" && p.Description != "n/a" {
		return p.Path + " — " + p.Description
	}
	return p.Path
}

// DiscoverPorts combines native OS serial enumeration with PlatformIO device metadata.
func DiscoverPorts(ctx context.Context, client *pio.Client) []PortInfo {
	byPath := map[string]PortInfo{}

	// 1. Native fast OS scan
	for _, p := range scanNativePorts() {
		byPath[p.Path] = p
	}

	// 2. Enrich with PlatformIO device metadata if available
	if client != nil && client.Available() {
		if devs, err := client.ListDevices(ctx); err == nil {
			for _, d := range devs {
				if d.Port == "" {
					continue
				}
				info := byPath[d.Port]
				info.Path = d.Port
				if d.Description != "" {
					info.Description = d.Description
				}
				if d.HWID != "" {
					info.HWID = d.HWID
				}
				info.Preferred = isLikelyEmbeddedPort(d.Port, info.Description)
				byPath[d.Port] = info
			}
		}
	}

	out := make([]PortInfo, 0, len(byPath))
	for _, p := range byPath {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b PortInfo) int {
		if a.Preferred != b.Preferred {
			if a.Preferred {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

func scanNativePorts() []PortInfo {
	var patterns []string
	switch runtime.GOOS {
	case "darwin":
		patterns = []string{"/dev/cu.usb*", "/dev/cu.SLAB*", "/dev/cu.wch*", "/dev/cu.serial*", "/dev/cu.*"}
	case "linux":
		patterns = []string{"/dev/ttyUSB*", "/dev/ttyACM*", "/dev/ttyAMA*", "/dev/ttyS*"}
	default:
		return nil
	}

	seen := map[string]bool{}
	var out []PortInfo
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		for _, m := range matches {
			if seen[m] {
				continue
			}
			seen[m] = true
			low := strings.ToLower(m)
			// Skip macOS debug/virtual ports that clutter serial lists
			if strings.Contains(low, "debug-console") {
				continue
			}
			desc := inferDescription(m)
			out = append(out, PortInfo{
				Path:        m,
				Description: desc,
				Preferred:   isLikelyEmbeddedPort(m, desc),
			})
		}
	}
	return out
}

func inferDescription(path string) string {
	low := strings.ToLower(path)
	switch {
	case strings.Contains(low, "usbmodem"):
		return "USB CDC / JTAG Serial"
	case strings.Contains(low, "usbserial"):
		return "USB-UART Bridge"
	case strings.Contains(low, "slab"):
		return "Silicon Labs CP210x"
	case strings.Contains(low, "wch"):
		return "WCH CH340/CH9102"
	case strings.Contains(low, "bluetooth"):
		return "Bluetooth Serial"
	case strings.Contains(low, "ttyacm"):
		return "USB ACM Serial"
	case strings.Contains(low, "ttyusb"):
		return "USB Serial Adapter"
	default:
		return "Serial Port"
	}
}

func isLikelyEmbeddedPort(path, desc string) bool {
	s := strings.ToLower(path + " " + desc)
	if strings.Contains(s, "bluetooth") {
		return false
	}
	for _, kw := range []string{"usb", "slab", "cp210", "ch34", "ftdi", "jtag", "acm", "esp", "arduino", "pico", "stlink", "stm", "uart", "serial"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

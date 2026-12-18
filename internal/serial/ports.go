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

// PortInfo describes a discovered serial port and any USB hardware auto-detected on it.
type PortInfo struct {
	Path             string
	Description      string
	HWID             string
	VID              string
	PID              string
	DetectedBoard    string // Human-readable identified board or USB-UART bridge
	BoardHint        string // Suggested PlatformIO board ID when uniquely identifiable (e.g. "uno", "pico", "esp32-s3-devkitc-1")
	ExactBoard       bool   // True when VID:PID maps directly to an MCU board rather than a shared USB-UART bridge
	PermissionDenied bool   // True on Linux when the current user lacks R/W access to this device node
	Preferred        bool
}

// Label returns a compact human-readable label for dropdowns.
func (p PortInfo) Label() string {
	desc := p.DetectedBoard
	if desc == "" {
		desc = p.Description
	}
	suffix := ""
	if p.PermissionDenied {
		suffix = " (Permission needed)"
	}
	if desc != "" && desc != "n/a" {
		if p.VID != "" && p.PID != "" {
			return p.Path + " — " + desc + " [" + p.VID + ":" + p.PID + "]" + suffix
		}
		return p.Path + " — " + desc + suffix
	}
	return p.Path + suffix
}

func enrichPortMetadata(p *PortInfo) {
	vid, pid, mfg, prod := readLinuxSysfsUSB(p.Path)
	if vid == "" && p.HWID != "" {
		vid, pid = ParseHWIDVIDPID(p.HWID)
	}
	if vid != "" {
		p.VID = vid
		p.PID = pid
	}
	if prod != "" && (p.Description == "" || p.Description == "n/a" || p.Description == "USB ACM Serial" || p.Description == "USB Serial Adapter") {
		if mfg != "" && !strings.Contains(strings.ToLower(prod), strings.ToLower(mfg)) {
			p.Description = mfg + " " + prod
		} else {
			p.Description = prod
		}
	}
	if match, ok := IdentifyUSBHardware(p.VID, p.PID, prod+" "+p.Description); ok {
		p.DetectedBoard = match.Name
		p.BoardHint = match.BoardHint
		p.ExactBoard = match.Exact
	}
	p.PermissionDenied = CheckPortPermission(p.Path)
	p.Preferred = p.ExactBoard || isLikelyEmbeddedPort(p.Path, p.Description+" "+p.DetectedBoard)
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
		enrichPortMetadata(&p)
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b PortInfo) int {
		if a.ExactBoard != b.ExactBoard {
			if a.ExactBoard {
				return -1
			}
			return 1
		}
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

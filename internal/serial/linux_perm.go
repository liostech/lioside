package serial

import (
	"fmt"
	"path/filepath"
	"strings"
)

// LinuxUdevRulesPath is the standard udev rules file installed by lioside's 1-click permission helper.
const LinuxUdevRulesPath = "/etc/udev/rules.d/99-lioside-udev.rules"

// LinuxUdevRulesContent grants immediate desktop-session access (TAG+="uaccess") and disables
// ModemManager probing (ID_MM_DEVICE_IGNORE) for USB serial adapters, JTAG/SWD probes, and DFU MCUs.
const LinuxUdevRulesContent = `# lioside embedded USB serial, JTAG/SWD, and DFU device rules
# Installed by lioside to allow non-root firmware flashing & serial monitor access without logout.

# All USB CDC-ACM & USB-to-Serial adapters (/dev/ttyACM*, /dev/ttyUSB*)
SUBSYSTEM=="tty", KERNEL=="ttyACM[0-9]*|ttyUSB[0-9]*", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"

# Espressif ESP32-S2 / ESP32-S3 / ESP32-C3 / ESP32-C6 / ESP32-H2 native USB-JTAG & CDC
SUBSYSTEMS=="usb", ATTRS{idVendor}=="303a", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"

# Common USB-UART bridges (WCH CH340/CH9102, Silicon Labs CP210x, FTDI, Prolific)
SUBSYSTEMS=="usb", ATTRS{idVendor}=="1a86", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="10c4", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="0403", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="067b", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"

# Arduino, Raspberry Pi Pico/RP2040/RP2350, ST-Link/STM32 DFU, Teensy, ARM CMSIS-DAP, J-Link, Nordic, Adafruit, SparkFun, Seeed
SUBSYSTEMS=="usb", ATTRS{idVendor}=="2341", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="2a03", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="2e8a", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="0483", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="16c0", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="0d28", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="1366", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="1915", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="239a", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="1b4f", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="2886", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="04d8", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
`

// IsPortPermissionError inspects PlatformIO upload logs or OS serial open errors to detect
// Linux serial/USB device permission failures (e.g. "Permission denied: '/dev/ttyACM0'", Errno 13, EACCES).
func IsPortPermissionError(output string, err error) bool {
	var parts []string
	if output != "" {
		parts = append(parts, output)
	}
	if err != nil {
		parts = append(parts, err.Error())
	}
	low := strings.ToLower(strings.Join(parts, "\n"))
	if low == "" {
		return false
	}
	hasPerm := strings.Contains(low, "permission denied") ||
		strings.Contains(low, "errno 13") ||
		strings.Contains(low, "eacces") ||
		strings.Contains(low, "operation not permitted") ||
		strings.Contains(low, "libusb_error_access")
	if !hasPerm {
		return false
	}
	// Make sure it refers to a serial/USB port or uploader tool rather than an unrelated build file
	return strings.Contains(low, "/dev/tty") ||
		strings.Contains(low, "could not open port") ||
		strings.Contains(low, "serial") ||
		strings.Contains(low, "esptool") ||
		strings.Contains(low, "avrdude") ||
		strings.Contains(low, "openocd") ||
		strings.Contains(low, "stm32") ||
		strings.Contains(low, "dfu-util") ||
		strings.Contains(low, "libusb") ||
		strings.Contains(low, "ttyacm") ||
		strings.Contains(low, "ttyusb")
}

// SanitizeLinuxDevicePath validates that portPath looks like a safe /dev/tty* path before passing to shell helpers.
func SanitizeLinuxDevicePath(portPath string) string {
	clean := filepath.Clean(strings.TrimSpace(portPath))
	if !strings.HasPrefix(clean, "/dev/tty") {
		return ""
	}
	for _, r := range clean {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '/' || r == '-' || r == '_' || r == '.') {
			return ""
		}
	}
	return clean
}

// ManualLinuxFixCommand returns a clean copyable sudo command for users on headless/non-polkit Linux systems.
func ManualLinuxFixCommand(portPath string) string {
	safePort := SanitizeLinuxDevicePath(portPath)
	portFix := ""
	if safePort != "" {
		portFix = fmt.Sprintf(" && sudo chmod a+rw %s", safePort)
	}
	return fmt.Sprintf(
		`echo 'SUBSYSTEM=="tty", KERNEL=="ttyACM*|ttyUSB*", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"' | sudo tee %s >/dev/null && sudo udevadm control --reload-rules && sudo udevadm trigger%s && (getent group dialout >/dev/null && sudo usermod -aG dialout "$USER" || true) && (getent group uucp >/dev/null && sudo usermod -aG uucp "$USER" || true)`,
		LinuxUdevRulesPath, portFix,
	)
}

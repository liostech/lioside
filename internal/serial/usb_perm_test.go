package serial

import (
	"errors"
	"strings"
	"testing"
)

func TestIdentifyUSBHardwareAndHWIDParsing(t *testing.T) {
	vid, pid := ParseHWIDVIDPID("USB VID:PID=303a:1001 SER=AA:BB:CC LOCATION=1-2")
	if vid != "303A" || pid != "1001" {
		t.Fatalf("unexpected VID:PID = %s:%s", vid, pid)
	}
	m, ok := IdentifyUSBHardware(vid, pid, "USB JTAG/serial debug unit")
	if !ok || !m.Exact || m.BoardHint != "esp32-s3-devkitc-1" {
		t.Fatalf("expected ESP32-S3/C3 exact match, got %+v (ok=%v)", m, ok)
	}

	uno, ok := IdentifyUSBHardware("2341", "0043", "Arduino Uno")
	if !ok || !uno.Exact || uno.BoardHint != "uno" {
		t.Fatalf("expected Arduino Uno exact match, got %+v", uno)
	}

	pico, ok := IdentifyUSBHardware("2E8A", "0005", "Pico")
	if !ok || !pico.Exact || pico.BoardHint != "pico" {
		t.Fatalf("expected RP2040 Pico exact match, got %+v", pico)
	}

	ch340, ok := IdentifyUSBHardware("1A86", "7523", "")
	if !ok || ch340.Exact || !strings.Contains(ch340.Name, "CH340") {
		t.Fatalf("expected CH340 bridge match (Exact=false), got %+v", ch340)
	}
}

func TestIsPortPermissionErrorAndSanitize(t *testing.T) {
	cases := []struct {
		out  string
		err  error
		want bool
	}{
		{"serial.serialutil.SerialException: [Errno 13] could not open port /dev/ttyACM0: [Errno 13] Permission denied: '/dev/ttyACM0'", nil, true},
		{"", errors.New("open /dev/ttyUSB0: permission denied"), true},
		{"Error: openocd failed with LIBUSB_ERROR_ACCESS", nil, true},
		{"src/main.cpp:10: error: permission denied writing build.o", nil, false},
		{"Compilation succeeded", nil, false},
	}
	for _, tc := range cases {
		if got := IsPortPermissionError(tc.out, tc.err); got != tc.want {
			t.Fatalf("IsPortPermissionError(%q, %v) = %v, want %v", tc.out, tc.err, got, tc.want)
		}
	}

	if got := SanitizeLinuxDevicePath("/dev/ttyACM0"); got != "/dev/ttyACM0" {
		t.Fatalf("unexpected sanitized path: %q", got)
	}
	if got := SanitizeLinuxDevicePath("/dev/ttyACM0; rm -rf /"); got != "" {
		t.Fatalf("expected shell injection to be rejected, got %q", got)
	}
	cmd := ManualLinuxFixCommand("/dev/ttyACM0")
	if !strings.Contains(cmd, LinuxUdevRulesPath) || !strings.Contains(cmd, "udevadm trigger") || !strings.Contains(cmd, "/dev/ttyACM0") {
		t.Fatalf("unexpected manual fix command: %s", cmd)
	}
	if !strings.Contains(LinuxUdevRulesContent, `TAG+="uaccess"`) || !strings.Contains(LinuxUdevRulesContent, `ID_MM_DEVICE_IGNORE`) {
		t.Fatalf("udev rules must include uaccess and ModemManager ignore")
	}
}

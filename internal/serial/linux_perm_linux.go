//go:build linux

package serial

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strings"
	"syscall"
)

// CanFixLinuxUSBPermissions reports whether the current OS supports the 1-click Linux USB permission helper.
func CanFixLinuxUSBPermissions() bool { return true }

// HasPkexec reports whether Polkit's GUI elevation helper (`pkexec`) is installed on PATH.
func HasPkexec() bool {
	_, err := exec.LookPath("pkexec")
	return err == nil
}

// CheckPortPermission returns true if portPath exists on Linux and the current user lacks read/write permission.
func CheckPortPermission(portPath string) bool {
	safe := SanitizeLinuxDevicePath(portPath)
	if safe == "" {
		return false
	}
	if _, err := os.Stat(safe); err != nil {
		return false
	}
	f, err := os.OpenFile(safe, os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return os.IsPermission(err) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
	}
	_ = f.Close()
	return false
}

// FixLinuxUSBPermissions installs /etc/udev/rules.d/99-lioside-udev.rules via pkexec,
// triggers udevadm for immediate TAG+="uaccess" access without logout, applies fallback chmod/setfacl
// on the active device node, and adds the current user to dialout/uucp permanently.
func FixLinuxUSBPermissions(ctx context.Context, portPath string) (string, error) {
	pkexecPath, err := exec.LookPath("pkexec")
	if err != nil {
		return "", errors.New("pkexec (Polkit) is not installed — use the copied sudo command in your terminal")
	}

	tmpFile, err := os.CreateTemp("", "lioside-udev-*.rules")
	if err != nil {
		return "", fmt.Errorf("create temp udev rules: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	if _, err := tmpFile.WriteString(LinuxUdevRulesContent); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("write temp udev rules: %w", err)
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		_ = tmpFile.Close()
		return "", err
	}
	_ = tmpFile.Close()

	username := ""
	if cur, err := user.Current(); err == nil {
		username = sanitizeLinuxUsername(cur.Username)
	}
	safePort := SanitizeLinuxDevicePath(portPath)

	// Build an idempotent POSIX shell script executed as root via pkexec (no shell injection: all inputs validated/args)
	script := `set -e
RULES_SRC="$1"
RULES_DST="$2"
TARGET_USER="$3"
TARGET_PORT="$4"

install -Dm644 "$RULES_SRC" "$RULES_DST"
if command -v udevadm >/dev/null 2>&1; then
  udevadm control --reload-rules || true
  udevadm trigger --subsystem-match=tty --subsystem-match=usb || udevadm trigger || true
  udevadm settle --timeout=3 || true
fi
if [ -n "$TARGET_USER" ]; then
  if getent group dialout >/dev/null 2>&1; then
    usermod -aG dialout "$TARGET_USER" || true
  fi
  if getent group uucp >/dev/null 2>&1; then
    usermod -aG uucp "$TARGET_USER" || true
  fi
  if getent group plugdev >/dev/null 2>&1; then
    usermod -aG plugdev "$TARGET_USER" || true
  fi
fi
if [ -n "$TARGET_PORT" ] && [ -e "$TARGET_PORT" ]; then
  if [ -n "$TARGET_USER" ] && command -v setfacl >/dev/null 2>&1; then
    setfacl -m "u:${TARGET_USER}:rw" "$TARGET_PORT" || true
  fi
  chmod a+rw "$TARGET_PORT" || true
fi
for dev in /dev/ttyACM* /dev/ttyUSB*; do
  [ -e "$dev" ] || continue
  chmod a+rw "$dev" || true
done
echo "Installed $RULES_DST and refreshed USB serial permissions."
`
	cmd := exec.CommandContext(ctx, pkexecPath, "/bin/sh", "-c", script, "lioside-usb-fix", tmpPath, LinuxUdevRulesPath, username, safePort)
	out, err := cmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(out))
	if err != nil {
		if trimmed != "" {
			return trimmed, fmt.Errorf("%v: %s", err, trimmed)
		}
		return "", err
	}
	return trimmed, nil
}

func sanitizeLinuxUsername(u string) string {
	u = strings.TrimSpace(u)
	if u == "" || u == "root" {
		return ""
	}
	for _, r := range u {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.') {
			return ""
		}
	}
	return u
}

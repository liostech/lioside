//go:build !linux

package serial

import (
	"context"
	"errors"
)

// CanFixLinuxUSBPermissions reports whether the current OS supports the 1-click Linux USB permission helper.
func CanFixLinuxUSBPermissions() bool { return false }

// HasPkexec reports whether Polkit's GUI elevation helper (`pkexec`) is installed on PATH.
func HasPkexec() bool { return false }

// CheckPortPermission returns false on non-Linux hosts where udev/dialout rules do not apply.
func CheckPortPermission(portPath string) bool { return false }

// FixLinuxUSBPermissions is only applicable on Linux.
func FixLinuxUSBPermissions(_ context.Context, _ string) (string, error) {
	return "", errors.New("Linux USB udev permission helper is only supported on Linux")
}

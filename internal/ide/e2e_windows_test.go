//go:build windows

package ide

import (
	"os/exec"
	"testing"
	"time"

	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/procutil"
)

// TestWindowsE2EPreflightAndHiddenSubprocess verifies Windows-specific freeze preventions:
// 1. CheckInstallPreflight never hangs on Microsoft Store WindowsApps python3.exe stubs.
// 2. procutil.HideWindow sets HideWindow + CREATE_NO_WINDOW for GUI subprocess safety.
func TestWindowsE2EPreflightAndHiddenSubprocess(t *testing.T) {
	start := time.Now()
	_ = pio.CheckInstallPreflight()
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("pio.CheckInstallPreflight took %v on Windows (possible WindowsApps stub hang)", elapsed)
	}

	cmd := exec.Command("cmd.exe", "/c", "echo", "ok")
	procutil.HideWindow(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow {
		t.Fatalf("expected procutil.HideWindow to set SysProcAttr.HideWindow=true on Windows")
	}
	if cmd.SysProcAttr.CreationFlags&0x08000000 == 0 {
		t.Fatalf("expected procutil.HideWindow to set CREATE_NO_WINDOW flag on Windows")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hidden Windows subprocess failed: %v (%s)", err, string(out))
	}
}

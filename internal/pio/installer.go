package pio

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const OfficialInstallerURL = "https://raw.githubusercontent.com/platformio/platformio-core-installer/master/get-platformio.py"

// PreflightInfo reports system readiness for 1-click PlatformIO Core installation.
type PreflightInfo struct {
	HasPython     bool
	PythonPath    string
	PythonVersion string
	HasBrew       bool
	BrewPath      string
	TargetPath    string
}

// CheckInstallPreflight inspects local Python 3 / Homebrew availability for 1-click PIO setup.
func CheckInstallPreflight() PreflightInfo {
	home, _ := os.UserHomeDir()
	target := filepath.Join(home, ".platformio", "penv", "bin", "pio")
	if runtime.GOOS == "windows" {
		target = filepath.Join(home, ".platformio", "penv", "Scripts", "pio.exe")
	}
	info := PreflightInfo{TargetPath: target}

	for _, py := range []string{"python3", "python"} {
		if p, err := exec.LookPath(py); err == nil {
			out, err := exec.Command(p, "--version").CombinedOutput()
			ver := strings.TrimSpace(string(out))
			if err == nil && strings.HasPrefix(ver, "Python 3.") {
				info.HasPython = true
				info.PythonPath = p
				info.PythonVersion = ver
				break
			}
		}
	}
	if p, err := exec.LookPath("brew"); err == nil {
		info.HasBrew = true
		info.BrewPath = p
	}
	return info
}

// SetBinary overrides the resolved PlatformIO CLI path (e.g. from user config or after install).
func (c *Client) SetBinary(path string) {
	c.mu.Lock()
	c.binPath = strings.TrimSpace(path)
	c.mu.Unlock()
}

// Rediscover forces re-scanning PATH and ~/.platformio/penv for the PlatformIO CLI binary.
func (c *Client) Rediscover() string {
	p := discoverPIOBinary()
	c.mu.Lock()
	c.binPath = p
	c.mu.Unlock()
	return p
}

// InstallCallbacks receives live step and log updates during 1-click PlatformIO installation.
type InstallCallbacks struct {
	OnStep     func(stepIdx int, detail string, progress float64)
	OnLog      func(line string)
	OnComplete func(binPath, version string)
}

// InstallCore downloads and runs the official PlatformIO Core installer into ~/.platformio/penv
// (zero sudo, isolated virtualenv), streaming progress live and verifying `pio --version`.
func (c *Client) InstallCore(ctx context.Context, cb InstallCallbacks) (string, string, error) {
	logLine := func(s string) {
		if cb.OnLog != nil {
			cb.OnLog(s)
		}
	}
	step := func(idx int, detail string, prog float64) {
		if cb.OnStep != nil {
			cb.OnStep(idx, detail, prog)
		}
	}

	pre := CheckInstallPreflight()

	// Fallback to Homebrew if Python 3 is missing on macOS
	if !pre.HasPython {
		if pre.HasBrew {
			step(0, "Python 3 not found — using Homebrew…", -1)
			logLine("$ " + pre.BrewPath + " install platformio")
			step(1, "Installing PlatformIO via Homebrew…", -1)
			if err := runCommandStream(ctx, pre.BrewPath, []string{"install", "platformio"}, logLine); err != nil {
				return "", "", fmt.Errorf("brew install platformio: %w", err)
			}
		} else {
			return "", "", errors.New("Python 3.6+ is required to install PlatformIO Core. Please install Python 3 first (python.org or brew install python)")
		}
	} else {
		// Step 0: Download official get-platformio.py installer
		step(0, "Downloading get-platformio.py…", 0.1)
		logLine("Downloading " + OfficialInstallerURL)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, OfficialInstallerURL, nil)
		if err != nil {
			return "", "", err
		}
		req.Header.Set("User-Agent", "lioside/1.0")
		httpClient := &http.Client{Timeout: 30 * time.Second}
		res, err := httpClient.Do(req)
		if err != nil {
			return "", "", fmt.Errorf("download installer: %w", err)
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return "", "", fmt.Errorf("download installer: HTTP %d", res.StatusCode)
		}

		tmpFile, err := os.CreateTemp("", "get-platformio-*.py")
		if err != nil {
			res.Body.Close()
			return "", "", err
		}
		scriptPath := tmpFile.Name()
		defer os.Remove(scriptPath)

		n, copyErr := io.Copy(tmpFile, res.Body)
		res.Body.Close()
		tmpFile.Close()
		if copyErr != nil {
			return "", "", fmt.Errorf("save installer: %w", copyErr)
		}
		logLine(fmt.Sprintf("Downloaded get-platformio.py (%d bytes)", n))
		step(0, "Installer script downloaded", 1.0)

		// Step 1: Execute official isolated installer
		step(1, "Creating ~/.platformio virtualenv & installing PlatformIO Core…", -1)
		logLine(fmt.Sprintf("$ %s %s", pre.PythonPath, scriptPath))
		if err := runCommandStream(ctx, pre.PythonPath, []string{scriptPath}, func(line string) {
			logLine(line)
			low := strings.ToLower(line)
			switch {
			case strings.Contains(low, "creating virtual environment"):
				step(1, "Creating isolated Python virtualenv…", 0.25)
			case strings.Contains(low, "installing platformio core"):
				step(1, "Installing PlatformIO Core packages…", 0.55)
			case strings.Contains(low, "successfully installed"):
				step(1, "Finalizing PlatformIO Core installation…", 0.90)
			}
		}); err != nil {
			return "", "", fmt.Errorf("PlatformIO installer failed: %w", err)
		}
	}

	// Step 2: Verify binary & version
	step(2, "Verifying pio binary…", -1)
	bin := c.Rediscover()
	if bin == "" {
		return "", "", errors.New("installation completed, but pio binary was not found in ~/.platformio/penv/bin or PATH")
	}
	ver, err := c.Version(ctx)
	if err != nil {
		return bin, "", fmt.Errorf("verify pio --version: %w", err)
	}
	logLine("Verified: " + bin + " (" + ver + ")")
	step(2, ver, 1.0)
	if cb.OnComplete != nil {
		cb.OnComplete(bin, ver)
	}
	return bin, ver, nil
}

func runCommandStream(ctx context.Context, bin string, args []string, onLine func(string)) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "PYTHONUNBUFFERED=1", "NO_COLOR=1")
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 0, 32*1024), 1024*1024)
		for sc.Scan() {
			if onLine != nil {
				onLine(StripANSI(sc.Text()))
			}
		}
	}()
	err := cmd.Wait()
	_ = pw.Close()
	<-done
	_ = pr.Close()
	return err
}

package pio

import (
	"bytes"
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

	"github.com/liostech/lioside/internal/procutil"
)

const OfficialInstallerURL = "https://raw.githubusercontent.com/platformio/platformio-core-installer/master/get-platformio.py"

// PreflightInfo reports system readiness for 1-click PlatformIO Core installation.
type PreflightInfo struct {
	HasPython      bool
	PythonPath     string
	PythonArgs     []string
	PythonVersion  string
	CanAutoPython  bool
	AutoPythonHint string
	HasBrew        bool
	BrewPath       string
	TargetPath     string
}

// CheckInstallPreflight inspects local Python 3 / Portable Python / Homebrew availability for 1-click PIO setup.
func CheckInstallPreflight() PreflightInfo {
	home, _ := os.UserHomeDir()
	target := filepath.Join(home, ".platformio", "penv", "bin", "pio")
	if runtime.GOOS == "windows" {
		target = filepath.Join(home, ".platformio", "penv", "Scripts", "pio.exe")
	}
	_, canAutoPy, autoPyHint := SelectPortablePythonTarget(runtime.GOOS, runtime.GOARCH)
	info := PreflightInfo{
		CanAutoPython:  canAutoPy,
		AutoPythonHint: autoPyHint,
		TargetPath:     target,
	}

	type pyCand struct {
		bin     string
		runArgs []string
	}
	cands := []pyCand{
		// Prefer previously auto-installed isolated Portable Python first if present.
		{bin: PortablePythonBinary("")},
		{bin: "python3"},
		{bin: "python"},
	}
	if runtime.GOOS == "windows" {
		cands = append(cands, pyCand{bin: "py", runArgs: []string{"-3"}})
		// Also probe standard non-PATH Windows Python 3 install directories.
		var globs []string
		if lad := os.Getenv("LocalAppData"); lad != "" {
			globs = append(globs, filepath.Join(lad, "Programs", "Python", "Python3*", "python.exe"))
		}
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			globs = append(globs, filepath.Join(pf, "Python3*", "python.exe"))
		}
		globs = append(globs, `C:\Python3*\python.exe`)
		for _, pattern := range globs {
			if matches, err := filepath.Glob(pattern); err == nil {
				// Prefer newest version first (reverse alphabetical order for Python313 > Python312 > ...).
				for i := len(matches) - 1; i >= 0; i-- {
					cands = append(cands, pyCand{bin: matches[i]})
				}
			}
		}
	}
	seen := make(map[string]bool)
	for _, cand := range cands {
		p := cand.bin
		if !filepath.IsAbs(p) {
			found, err := exec.LookPath(p)
			if err != nil {
				continue
			}
			p = found
		} else {
			if st, err := os.Stat(p); err != nil || st.IsDir() {
				continue
			}
		}
		key := strings.ToLower(filepath.Clean(p))
		if seen[key] {
			continue
		}
		seen[key] = true
		// Never invoke Windows Store App Execution Alias stubs (\Microsoft\WindowsApps\python*.exe),
		// which can launch Microsoft Store or block/hang GUI apps without Python installed.
		if runtime.GOOS == "windows" && strings.Contains(key, `\microsoft\windowsapps\`) {
			continue
		}
		verArgs := append(append([]string(nil), cand.runArgs...), "--version")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cmd := exec.CommandContext(ctx, p, verArgs...)
		procutil.HideWindow(cmd)
		cmd.Stdin = bytes.NewReader(nil)
		cmd.WaitDelay = 2 * time.Second
		out, err := cmd.CombinedOutput()
		cancel()
		ver := strings.TrimSpace(string(out))
		if err == nil && strings.HasPrefix(ver, "Python 3.") {
			info.HasPython = true
			info.PythonPath = p
			info.PythonArgs = cand.runArgs
			info.PythonVersion = ver
			break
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
	c.discovered = true
	c.mu.Unlock()
}

// Rediscover forces re-scanning PATH and ~/.platformio/penv for the PlatformIO CLI binary.
func (c *Client) Rediscover() string {
	p := discoverPIOBinary()
	c.mu.Lock()
	c.binPath = p
	c.discovered = true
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

	// Automatically install isolated Portable Python 3.12 if system Python 3 is missing.
	if !pre.HasPython && pre.CanAutoPython {
		step(0, "Downloading Portable Python 3.12…", 0.05)
		logLine("Python 3 not found — auto-installing isolated Portable Python 3.12 into " + PortablePythonDir())
		pyBin, pyVer, err := InstallPortablePython(ctx, func(stage string, done, total int64) {
			prog := -1.0
			detail := stage
			if total > 0 && done >= 0 {
				ratio := float64(done) / float64(total)
				if ratio > 1 {
					ratio = 1
				}
				// Reserve 0.05..0.80 of Step 0 for Portable Python download/extract.
				prog = 0.05 + ratio*0.75
				detail = fmt.Sprintf("%s (%.1f / %.1f MB)", stage, float64(done)/(1024*1024), float64(total)/(1024*1024))
			}
			step(0, detail, prog)
		})
		if err != nil {
			if !pre.HasBrew {
				return "", "", fmt.Errorf("auto-install Portable Python 3.12: %w", err)
			}
			logLine("Portable Python auto-install failed (" + err.Error() + "); trying Homebrew fallback…")
		} else {
			pre.HasPython = true
			pre.PythonPath = pyBin
			pre.PythonArgs = nil
			pre.PythonVersion = pyVer
			logLine("Portable Python ready: " + pyBin + " (" + pyVer + ")")
		}
	}

	// Fallback to Homebrew if Python 3 is still missing on macOS
	if !pre.HasPython {
		if pre.HasBrew {
			step(0, "Python 3 not found — using Homebrew…", -1)
			logLine("$ " + pre.BrewPath + " install platformio")
			step(1, "Installing PlatformIO via Homebrew…", -1)
			if err := runCommandStream(ctx, pre.BrewPath, []string{"install", "platformio"}, logLine); err != nil {
				return "", "", fmt.Errorf("brew install platformio: %w", err)
			}
		} else {
			if runtime.GOOS == "windows" {
				return "", "", errors.New("Python 3.6+ is required to install PlatformIO Core. Install Python 3 from python.org (check 'Add python.exe to PATH') or run: winget install Python.Python.3.12")
			}
			return "", "", errors.New("Python 3.6+ is required to install PlatformIO Core. Please install Python 3 first (python.org or brew install python)")
		}
	} else {
		// Step 0: Download official get-platformio.py installer
		step(0, "Downloading get-platformio.py…", 0.85)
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
		pyArgs := append(append([]string(nil), pre.PythonArgs...), scriptPath)
		logLine(fmt.Sprintf("$ %s %s", pre.PythonPath, strings.Join(pyArgs, " ")))
		if err := runCommandStream(ctx, pre.PythonPath, pyArgs, func(line string) {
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
	procutil.HideWindow(cmd)
	cmd.Stdin = bytes.NewReader(nil)
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = pioBaseEnv()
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
		chunk := make([]byte, 4096)
		var lineBuf []byte
		emit := func() {
			if len(lineBuf) == 0 {
				return
			}
			text := strings.TrimSpace(StripANSI(string(lineBuf)))
			lineBuf = lineBuf[:0]
			if text != "" && onLine != nil {
				onLine(text)
			}
		}
		for {
			n, rerr := pr.Read(chunk)
			if n > 0 {
				for _, b := range chunk[:n] {
					if b == '\n' || b == '\r' {
						emit()
						continue
					}
					lineBuf = append(lineBuf, b)
					if len(lineBuf) >= 8192 {
						emit()
					}
				}
			}
			if rerr != nil {
				emit()
				return
			}
		}
	}()
	err := cmd.Wait()
	_ = pw.Close()
	<-done
	_ = pr.Close()
	return err
}

package pio

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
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

const (
	portablePythonLatestAPI       = "https://api.github.com/repos/astral-sh/python-build-standalone/releases/latest"
	portablePythonFallbackTag     = "20261215"
	portablePythonFallbackVersion = "3.12.16"
)

// PortablePythonDir returns the isolated per-user directory for auto-installed portable Python 3
// (matching PlatformIO's ~/.platformio/python3 convention).
func PortablePythonDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".platformio", "python3")
}

// PortablePythonBinary returns the expected Python executable inside baseDir.
func PortablePythonBinary(baseDir string) string {
	if baseDir == "" {
		baseDir = PortablePythonDir()
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(baseDir, "python.exe")
	}
	return filepath.Join(baseDir, "bin", "python3")
}

// SelectPortablePythonTarget maps (goos, goarch) to the astral-sh/python-build-standalone target triple.
func SelectPortablePythonTarget(goos, goarch string) (triple string, supported bool, hint string) {
	switch goos {
	case "windows":
		switch goarch {
		case "amd64":
			return "x86_64-pc-windows-msvc", true, "Auto-installs isolated Portable Python 3.12 (~21 MB, no admin required)"
		case "arm64":
			return "aarch64-pc-windows-msvc", true, "Auto-installs isolated Portable Python 3.12 (~21 MB, no admin required)"
		}
	case "darwin":
		switch goarch {
		case "arm64":
			return "aarch64-apple-darwin", true, "Auto-installs isolated Portable Python 3.12 (~21 MB)"
		case "amd64":
			return "x86_64-apple-darwin", true, "Auto-installs isolated Portable Python 3.12 (~21 MB)"
		}
	case "linux":
		switch goarch {
		case "amd64":
			return "x86_64-unknown-linux-gnu", true, "Auto-installs isolated Portable Python 3.12 (~29 MB)"
		case "arm64":
			return "aarch64-unknown-linux-gnu", true, "Auto-installs isolated Portable Python 3.12 (~29 MB)"
		}
	}
	return "", false, "Install Python 3.6+ manually from python.org"
}

// InstallPortablePython downloads and extracts a standalone Python 3.12 runtime into ~/.platformio/python3.
func InstallPortablePython(ctx context.Context, onProgress func(stage string, done, total int64)) (string, string, error) {
	return InstallPortablePythonInto(ctx, PortablePythonDir(), "", onProgress)
}

// InstallPortablePythonInto downloads (from customURL or latest python-build-standalone release)
// and extracts an isolated Python 3 runtime into targetDir, returning (pythonBinPath, versionString, err).
func InstallPortablePythonInto(ctx context.Context, targetDir, customURL string, onProgress func(stage string, done, total int64)) (string, string, error) {
	if targetDir == "" {
		targetDir = PortablePythonDir()
	}
	report := func(stage string, done, total int64) {
		if onProgress != nil {
			onProgress(stage, done, total)
		}
	}

	// Reuse existing working portable Python if already installed in targetDir.
	existingBin := PortablePythonBinary(targetDir)
	if ver, ok := probePythonVersion(existingBin, nil); ok {
		report("Using installed Portable Python ("+ver+")", 1, 1)
		return existingBin, ver, nil
	}

	downloadURL := strings.TrimSpace(customURL)
	pyVer := portablePythonFallbackVersion
	if downloadURL == "" {
		report("Resolving Portable Python 3.12 release…", 0, 0)
		u, v, err := resolvePortablePythonURL(ctx, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return "", "", err
		}
		downloadURL = u
		pyVer = v
	}

	report(fmt.Sprintf("Downloading Portable Python %s…", pyVer), 0, 0)
	tmpArchive, err := downloadPortablePythonTarGz(ctx, downloadURL, func(done, total int64) {
		report(fmt.Sprintf("Downloading Portable Python %s…", pyVer), done, total)
	})
	if err != nil {
		return "", "", err
	}
	defer os.Remove(tmpArchive)

	report("Extracting Portable Python 3.12…", 0, 0)
	stageDir := targetDir + ".staging"
	_ = os.RemoveAll(stageDir)
	if err := extractPortablePythonTarGz(tmpArchive, stageDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", err
	}

	stagedBin := PortablePythonBinary(stageDir)
	if st, err := os.Stat(stagedBin); err != nil || st.IsDir() {
		_ = os.RemoveAll(stageDir)
		return "", "", fmt.Errorf("extracted portable Python archive missing %s", filepath.Base(stagedBin))
	}

	if err := os.MkdirAll(filepath.Dir(targetDir), 0o755); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", err
	}
	_ = os.RemoveAll(targetDir)
	if err := os.Rename(stageDir, targetDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", fmt.Errorf("finalize portable Python install: %w", err)
	}

	finalBin := PortablePythonBinary(targetDir)
	ver, ok := probePythonVersion(finalBin, nil)
	if !ok {
		return "", "", fmt.Errorf("installed portable Python at %s failed --version check", finalBin)
	}
	report("Portable Python ready ("+ver+")", 1, 1)
	return finalBin, ver, nil
}

func probePythonVersion(bin string, extraArgs []string) (string, bool) {
	if bin == "" {
		return "", false
	}
	if st, err := os.Stat(bin); err != nil || st.IsDir() {
		return "", false
	}
	args := append(append([]string(nil), extraArgs...), "--version")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	procutil.HideWindow(cmd)
	cmd.Stdin = bytes.NewReader(nil)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	ver := strings.TrimSpace(string(out))
	if err == nil && strings.HasPrefix(ver, "Python 3.") {
		return ver, true
	}
	return "", false
}

func resolvePortablePythonURL(ctx context.Context, goos, goarch string) (string, string, error) {
	triple, supported, hint := SelectPortablePythonTarget(goos, goarch)
	if !supported {
		return "", "", errors.New(hint)
	}
	fallbackURL := fmt.Sprintf(
		"https://github.com/astral-sh/python-build-standalone/releases/download/%s/cpython-%s%%2B%s-%s-install_only_stripped.tar.gz",
		portablePythonFallbackTag, portablePythonFallbackVersion, portablePythonFallbackTag, triple,
	)

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, portablePythonLatestAPI, nil)
	if err != nil {
		return fallbackURL, portablePythonFallbackVersion, nil
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "lioside-ide")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fallbackURL, portablePythonFallbackVersion, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fallbackURL, portablePythonFallbackVersion, nil
	}

	var rel struct {
		Assets []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return fallbackURL, portablePythonFallbackVersion, nil
	}

	strippedSuffix := "-" + triple + "-install_only_stripped.tar.gz"
	regularSuffix := "-" + triple + "-install_only.tar.gz"
	var regularURL, regularVer string
	for _, a := range rel.Assets {
		if !strings.HasPrefix(a.Name, "cpython-3.12.") || a.BrowserDownloadURL == "" {
			continue
		}
		ver := extractCPythonVersion(a.Name)
		if strings.HasSuffix(a.Name, strippedSuffix) {
			return a.BrowserDownloadURL, ver, nil
		}
		if regularURL == "" && strings.HasSuffix(a.Name, regularSuffix) {
			regularURL = a.BrowserDownloadURL
			regularVer = ver
		}
	}
	if regularURL != "" {
		return regularURL, regularVer, nil
	}
	return fallbackURL, portablePythonFallbackVersion, nil
}

func extractCPythonVersion(assetName string) string {
	s := strings.TrimPrefix(assetName, "cpython-")
	if idx := strings.IndexAny(s, "+-"); idx > 0 {
		return s[:idx]
	}
	return portablePythonFallbackVersion
}

func downloadPortablePythonTarGz(ctx context.Context, url string, onProgress func(done, total int64)) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "lioside-ide")
	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download portable Python: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download portable Python failed (HTTP %d)", resp.StatusCode)
	}

	tmp, err := os.CreateTemp("", "lioside-python-*.tar.gz")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()

	buf := make([]byte, 64*1024)
	var done int64
	total := resp.ContentLength
	var lastReport time.Time
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				_ = tmp.Close()
				_ = os.Remove(tmpPath)
				return "", werr
			}
			done += int64(n)
			if onProgress != nil && (time.Since(lastReport) >= 120*time.Millisecond || rerr == io.EOF) {
				onProgress(done, total)
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return "", rerr
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

func extractPortablePythonTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("open gzip portable Python archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(destDir)
	if err := os.MkdirAll(cleanDest, 0o755); err != nil {
		return err
	}

	stripTop := func(name string) (string, bool) {
		rel := strings.TrimPrefix(filepath.ToSlash(name), "./")
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" || rel == "python" || rel == "python/" {
			return "", false
		}
		if strings.HasPrefix(rel, "python/") {
			rel = strings.TrimPrefix(rel, "python/")
		}
		if rel == "" || strings.Contains(rel, "..") {
			return "", false
		}
		return rel, true
	}

	type deferredHardLink struct {
		dst string
		src string
	}
	var hardLinks []deferredHardLink

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read portable Python tar: %w", err)
		}
		rel, ok := stripTop(hdr.Name)
		if !ok {
			continue
		}
		outPath := filepath.Join(cleanDest, filepath.FromSlash(rel))
		if !strings.HasPrefix(filepath.Clean(outPath), cleanDest+string(os.PathSeparator)) {
			continue
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(outPath, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return err
			}
			_ = os.Remove(outPath)
			if err := os.Symlink(hdr.Linkname, outPath); err != nil {
				// Windows without Developer Mode may disallow symlinks; skip gracefully if non-critical.
				if runtime.GOOS != "windows" {
					return err
				}
			}
		case tar.TypeLink:
			linkRel, lok := stripTop(hdr.Linkname)
			if !lok {
				continue
			}
			srcPath := filepath.Join(cleanDest, filepath.FromSlash(linkRel))
			if strings.HasPrefix(filepath.Clean(srcPath), cleanDest+string(os.PathSeparator)) {
				hardLinks = append(hardLinks, deferredHardLink{dst: outPath, src: srcPath})
			}
		}
	}

	for _, hl := range hardLinks {
		if err := os.MkdirAll(filepath.Dir(hl.dst), 0o755); err != nil {
			return err
		}
		_ = os.Remove(hl.dst)
		if err := os.Link(hl.src, hl.dst); err != nil {
			// Fallback to file copy if cross-device or hardlink disallowed.
			if srcData, rerr := os.ReadFile(hl.src); rerr == nil {
				_ = os.WriteFile(hl.dst, srcData, 0o755)
			}
		}
	}
	return nil
}

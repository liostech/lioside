package lsp

import (
	"archive/zip"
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
	clangdLatestReleaseAPI = "https://api.github.com/repos/clangd/clangd/releases/latest"
	clangdFallbackVersion  = "23.1.0"
)

// ClangdInfo describes detected or managed clangd installation status on macOS, Linux, or Windows.
type ClangdInfo struct {
	Installed      bool
	Managed        bool
	Path           string
	Version        string
	ManagedDir     string
	CanAutoInstall bool
	PlatformHint   string
}

// ManagedClangdDir returns lioside's isolated per-user directory for optional managed clangd binaries.
func ManagedClangdDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "lioside", "tools", "clangd")
}

// ManagedClangdBinaryPath returns the expected executable path inside ManagedClangdDir.
func ManagedClangdBinaryPath(baseDir string) string {
	if baseDir == "" {
		baseDir = ManagedClangdDir()
	}
	name := "clangd"
	if runtime.GOOS == "windows" {
		name = "clangd.exe"
	}
	return filepath.Join(baseDir, "bin", name)
}

// DiscoverClangd locates clangd checking (1) customPath, (2) managed lioside tools dir,
// (3) system PATH, and (4) standard macOS/Linux/Windows LLVM installation directories.
func DiscoverClangd(customPath string) (binPath string, managed bool) {
	if p := strings.TrimSpace(customPath); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, false
		}
	}

	managedBin := ManagedClangdBinaryPath("")
	if st, err := os.Stat(managedBin); err == nil && !st.IsDir() {
		return managedBin, true
	}

	var candidates []string
	switch runtime.GOOS {
	case "windows":
		candidates = append(candidates, "clangd.exe", "clangd")
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			candidates = append(candidates, filepath.Join(pf, "LLVM", "bin", "clangd.exe"))
		}
		if lad := os.Getenv("LocalAppData"); lad != "" {
			candidates = append(candidates, filepath.Join(lad, "Programs", "LLVM", "bin", "clangd.exe"))
		}
	case "darwin":
		candidates = append(candidates,
			"clangd",
			"/opt/homebrew/opt/llvm/bin/clangd",
			"/usr/local/opt/llvm/bin/clangd",
			"/usr/bin/clangd",
		)
	default:
		candidates = append(candidates,
			"clangd",
			"/usr/bin/clangd",
			"/usr/local/bin/clangd",
		)
	}

	for _, cand := range candidates {
		if p, err := exec.LookPath(cand); err == nil {
			return p, false
		}
		if filepath.IsAbs(cand) {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, false
			}
		}
	}
	return "", false
}

// CheckClangdStatus inspects whether clangd is available and whether 1-click auto-install is supported on this OS/arch.
func CheckClangdStatus(customPath string) ClangdInfo {
	bin, managed := DiscoverClangd(customPath)
	_, canAuto, hint := SelectClangdAsset(runtime.GOOS, runtime.GOARCH, clangdFallbackVersion)
	info := ClangdInfo{
		Installed:      bin != "",
		Managed:        managed,
		Path:           bin,
		ManagedDir:     ManagedClangdDir(),
		CanAutoInstall: canAuto,
		PlatformHint:   hint,
	}
	if bin != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "--version")
		procutil.HideWindow(cmd)
		if out, err := cmd.CombinedOutput(); err == nil {
			first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
			info.Version = strings.TrimSpace(first)
		}
	}
	return info
}

// SelectClangdAsset maps (goos, goarch, version) to the official clangd/clangd GitHub Release zip asset name.
func SelectClangdAsset(goos, goarch, version string) (assetName string, supported bool, hint string) {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if v == "" {
		v = clangdFallbackVersion
	}
	switch goos {
	case "darwin":
		return fmt.Sprintf("clangd-mac-%s.zip", v), true, "Downloads official LLVM clangd macOS archive (~30 MB)"
	case "linux":
		if goarch == "amd64" {
			return fmt.Sprintf("clangd-linux-%s.zip", v), true, "Downloads official LLVM clangd Linux x86_64 archive (~35 MB)"
		}
		return "", false, "Official prebuilt Linux arm64 zips are unavailable; install via package manager (e.g. sudo apt install clangd)"
	case "windows":
		return fmt.Sprintf("clangd-windows-%s.zip", v), true, "Downloads official LLVM clangd Windows archive (~35 MB)"
	default:
		return "", false, "Install clangd via your system package manager or set a custom path"
	}
}

// InstallClangd downloads and extracts the latest official LLVM clangd release into ManagedClangdDir().
func InstallClangd(ctx context.Context, onProgress func(stage string, done, total int64)) (string, error) {
	return InstallClangdInto(ctx, ManagedClangdDir(), "", onProgress)
}

// InstallClangdInto downloads (from customURL or latest official GitHub Release) and extracts clangd into targetDir.
func InstallClangdInto(ctx context.Context, targetDir, customURL string, onProgress func(stage string, done, total int64)) (string, error) {
	if targetDir == "" {
		targetDir = ManagedClangdDir()
	}
	report := func(stage string, done, total int64) {
		if onProgress != nil {
			onProgress(stage, done, total)
		}
	}

	downloadURL := customURL
	version := clangdFallbackVersion
	if downloadURL == "" {
		report("Checking latest official LLVM clangd release…", 0, 0)
		url, ver, err := resolveLatestClangdURL(ctx, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return "", err
		}
		downloadURL = url
		version = ver
	}

	report(fmt.Sprintf("Downloading clangd %s…", version), 0, 0)
	tmpZip, err := downloadToTempZip(ctx, downloadURL, func(done, total int64) {
		report(fmt.Sprintf("Downloading clangd %s…", version), done, total)
	})
	if err != nil {
		return "", err
	}
	defer os.Remove(tmpZip)

	report("Extracting clangd binaries & built-in headers…", 0, 0)
	stageDir := targetDir + ".staging"
	_ = os.RemoveAll(stageDir)
	if err := extractClangdZip(tmpZip, stageDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", err
	}

	stagedBin := ManagedClangdBinaryPath(stageDir)
	if st, err := os.Stat(stagedBin); err != nil || st.IsDir() {
		_ = os.RemoveAll(stageDir)
		return "", fmt.Errorf("extracted archive did not contain %s", filepath.Base(stagedBin))
	}

	if err := os.MkdirAll(filepath.Dir(targetDir), 0o755); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", err
	}
	_ = os.RemoveAll(targetDir)
	if err := os.Rename(stageDir, targetDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", fmt.Errorf("finalize clangd install: %w", err)
	}

	finalBin := ManagedClangdBinaryPath(targetDir)
	report("clangd installed", 1, 1)
	return finalBin, nil
}

// UninstallManagedClangd removes lioside's managed clangd installation cleanly.
func UninstallManagedClangd(targetDir string) error {
	if targetDir == "" {
		targetDir = ManagedClangdDir()
	}
	return os.RemoveAll(targetDir)
}

func resolveLatestClangdURL(ctx context.Context, goos, goarch string) (string, string, error) {
	fallbackName, supported, hint := SelectClangdAsset(goos, goarch, clangdFallbackVersion)
	if !supported {
		return "", "", errors.New(hint)
	}
	fallbackURL := fmt.Sprintf("https://github.com/clangd/clangd/releases/download/%s/%s", clangdFallbackVersion, fallbackName)

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, clangdLatestReleaseAPI, nil)
	if err != nil {
		return fallbackURL, clangdFallbackVersion, nil
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "lioside-ide")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fallbackURL, clangdFallbackVersion, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fallbackURL, clangdFallbackVersion, nil
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil || rel.TagName == "" {
		return fallbackURL, clangdFallbackVersion, nil
	}
	wantName, ok, _ := SelectClangdAsset(goos, goarch, rel.TagName)
	if !ok {
		return "", "", errors.New(hint)
	}
	for _, a := range rel.Assets {
		if a.Name == wantName && a.BrowserDownloadURL != "" {
			return a.BrowserDownloadURL, strings.TrimPrefix(rel.TagName, "v"), nil
		}
	}
	return fallbackURL, clangdFallbackVersion, nil
}

func downloadToTempZip(ctx context.Context, url string, onProgress func(done, total int64)) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "lioside-ide")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download clangd: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download clangd failed (HTTP %d)", resp.StatusCode)
	}

	tmp, err := os.CreateTemp("", "lioside-clangd-*.zip")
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
			if onProgress != nil && (time.Since(lastReport) >= 100*time.Millisecond || rerr == io.EOF) {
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

func extractClangdZip(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open clangd zip: %w", err)
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir)
	for _, f := range zr.File {
		// Strip leading top-level "clangd_<ver>/" folder so bin/clangd lands cleanly at <destDir>/bin/clangd
		rel := strings.TrimPrefix(filepath.ToSlash(f.Name), "./")
		if idx := strings.IndexByte(rel, '/'); idx >= 0 && strings.HasPrefix(rel[:idx], "clangd") {
			rel = rel[idx+1:]
		}
		if rel == "" || strings.Contains(rel, "..") {
			continue
		}
		outPath := filepath.Join(cleanDest, filepath.FromSlash(rel))
		if !strings.HasPrefix(filepath.Clean(outPath), cleanDest+string(os.PathSeparator)) {
			continue
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(outPath, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode()
		if mode == 0 {
			mode = 0o644
		}
		if strings.HasPrefix(rel, "bin/") {
			mode |= 0o755
		}
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

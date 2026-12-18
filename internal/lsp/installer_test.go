package lsp

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSelectClangdAsset(t *testing.T) {
	tests := []struct {
		goos      string
		goarch    string
		version   string
		wantName  string
		wantOK    bool
		hintMatch string
	}{
		{"darwin", "arm64", "v23.1.0", "clangd-mac-23.1.0.zip", true, "macOS"},
		{"darwin", "amd64", "23.1.0", "clangd-mac-23.1.0.zip", true, "macOS"},
		{"linux", "amd64", "23.1.0", "clangd-linux-23.1.0.zip", true, "Linux"},
		{"linux", "arm64", "23.1.0", "", false, "apt install clangd"},
		{"windows", "amd64", "23.1.0", "clangd-windows-23.1.0.zip", true, "Windows"},
		{"windows", "arm64", "23.1.0", "clangd-windows-23.1.0.zip", true, "Windows"},
	}

	for _, tc := range tests {
		name, ok, hint := SelectClangdAsset(tc.goos, tc.goarch, tc.version)
		if ok != tc.wantOK || name != tc.wantName {
			t.Errorf("SelectClangdAsset(%s,%s,%s) = (%q, %v), want (%q, %v)",
				tc.goos, tc.goarch, tc.version, name, ok, tc.wantName, tc.wantOK)
		}
		if tc.hintMatch != "" && !strings.Contains(hint, tc.hintMatch) {
			t.Errorf("SelectClangdAsset(%s,%s) hint %q missing %q", tc.goos, tc.goarch, hint, tc.hintMatch)
		}
	}
}

func TestInstallClangdIntoAndUninstall(t *testing.T) {
	binName := "clangd"
	if runtime.GOOS == "windows" {
		binName = "clangd.exe"
	}

	// Build an in-memory synthetic LLVM clangd release zip archive.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)

	writeZipFile := func(name, content string) {
		t.Helper()
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}

	writeZipFile("clangd_23.1.0/bin/"+binName, "#!/bin/sh\necho clangd 23.1.0\n")
	writeZipFile("clangd_23.1.0/lib/clang/23/include/stddef.h", "typedef unsigned long size_t;\n")
	writeZipFile("../evil.txt", "zip-slip-attempt")
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(zipBuf.Bytes())
	}))
	defer srv.Close()

	targetDir := filepath.Join(t.TempDir(), "managed-clangd")
	var stages []string
	installedBin, err := InstallClangdInto(context.Background(), targetDir, srv.URL+"/clangd.zip", func(stage string, done, total int64) {
		stages = append(stages, stage)
	})
	if err != nil {
		t.Fatalf("InstallClangdInto failed: %v", err)
	}

	wantBin := ManagedClangdBinaryPath(targetDir)
	if installedBin != wantBin {
		t.Fatalf("installedBin = %q, want %q", installedBin, wantBin)
	}

	st, err := os.Stat(installedBin)
	if err != nil || st.IsDir() {
		t.Fatalf("expected binary at %s, err=%v", installedBin, err)
	}
	if runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
		t.Fatalf("expected executable permission on %s, got mode %v", installedBin, st.Mode())
	}

	hdrPath := filepath.Join(targetDir, "lib", "clang", "23", "include", "stddef.h")
	if _, err := os.Stat(hdrPath); err != nil {
		t.Fatalf("expected bundled header at %s, err=%v", hdrPath, err)
	}

	// Verify zip-slip entry was ignored.
	if _, err := os.Stat(filepath.Join(filepath.Dir(targetDir), "evil.txt")); err == nil {
		t.Fatalf("zip-slip entry should not have been extracted")
	}

	// Verify DiscoverClangd honors custom path pointing at the installed binary.
	found, managed := DiscoverClangd(installedBin)
	if found != installedBin || managed {
		t.Fatalf("DiscoverClangd(%q) = (%q, %v), want (%q, false)", installedBin, found, managed, installedBin)
	}

	if len(stages) == 0 {
		t.Fatalf("expected progress stages to be reported")
	}

	// Verify UninstallManagedClangd removes the managed directory cleanly.
	if err := UninstallManagedClangd(targetDir); err != nil {
		t.Fatalf("UninstallManagedClangd failed: %v", err)
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, stat err=%v", targetDir, err)
	}
}

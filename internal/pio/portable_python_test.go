package pio

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSelectPortablePythonTarget(t *testing.T) {
	cases := []struct {
		goos   string
		goarch string
		want   string
		ok     bool
	}{
		{"windows", "amd64", "x86_64-pc-windows-msvc", true},
		{"windows", "arm64", "aarch64-pc-windows-msvc", true},
		{"darwin", "arm64", "aarch64-apple-darwin", true},
		{"darwin", "amd64", "x86_64-apple-darwin", true},
		{"linux", "amd64", "x86_64-unknown-linux-gnu", true},
		{"linux", "arm64", "aarch64-unknown-linux-gnu", true},
		{"plan9", "amd64", "", false},
	}
	for _, tc := range cases {
		got, ok, hint := SelectPortablePythonTarget(tc.goos, tc.goarch)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("SelectPortablePythonTarget(%s,%s) = (%q,%v), want (%q,%v)", tc.goos, tc.goarch, got, ok, tc.want, tc.ok)
		}
		if hint == "" {
			t.Fatalf("expected non-empty hint for %s/%s", tc.goos, tc.goarch)
		}
	}

	if v := extractCPythonVersion("cpython-3.12.16+20261215-x86_64-pc-windows-msvc-install_only_stripped.tar.gz"); v != "3.12.16" {
		t.Fatalf("extractCPythonVersion got %q, want 3.12.16", v)
	}
}

func makeTestTarGz(t *testing.T, files map[string]struct {
	body string
	mode int64
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, f := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: f.mode,
			Size: int64(len(f.body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractPortablePythonTarGzStripsTopPrefixAndBlocksTraversal(t *testing.T) {
	data := makeTestTarGz(t, map[string]struct {
		body string
		mode int64
	}{
		"python/python.exe":  {body: "stub-exe", mode: 0o755},
		"python/bin/python3": {body: "#!/bin/sh\necho Python 3.12.16\n", mode: 0o755},
		"python/Lib/os.py":   {body: "# stdlib\n", mode: 0o644},
		"../evil.txt":        {body: "nope", mode: 0o644},
	})
	archive := filepath.Join(t.TempDir(), "py.tar.gz")
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "python3")
	if err := extractPortablePythonTarGz(archive, dest); err != nil {
		t.Fatalf("extractPortablePythonTarGz failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "python.exe")); err != nil {
		t.Fatalf("expected stripped python.exe at root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "bin", "python3")); err != nil {
		t.Fatalf("expected stripped bin/python3: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "evil.txt")); err == nil {
		t.Fatalf("path traversal file should not be extracted")
	}
}

func TestInstallPortablePythonIntoEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows cannot execute POSIX #!/bin/sh mock binaries; tar extraction & target selection are tested above.
		t.Skip("POSIX shell mock binary test runs on Unix")
	}
	data := makeTestTarGz(t, map[string]struct {
		body string
		mode int64
	}{
		"python/bin/python3": {body: "#!/bin/sh\necho \"Python 3.12.16\"\n", mode: 0o755},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	target := filepath.Join(t.TempDir(), "python3")
	var sawProgress bool
	bin, ver, err := InstallPortablePythonInto(context.Background(), target, srv.URL+"/py.tar.gz", func(stage string, done, total int64) {
		if stage != "" {
			sawProgress = true
		}
	})
	if err != nil {
		t.Fatalf("InstallPortablePythonInto failed: %v", err)
	}
	if !sawProgress {
		t.Fatalf("expected progress callbacks")
	}
	if !strings.HasPrefix(ver, "Python 3.12") {
		t.Fatalf("unexpected version %q", ver)
	}
	if bin != PortablePythonBinary(target) {
		t.Fatalf("unexpected binary path %q", bin)
	}

	// Second call must reuse existing portable Python immediately without hitting server.
	srv.Close()
	bin2, ver2, err := InstallPortablePythonInto(context.Background(), target, srv.URL+"/py.tar.gz", nil)
	if err != nil || bin2 != bin || ver2 != ver {
		t.Fatalf("expected cached reuse, got (%q, %q, %v)", bin2, ver2, err)
	}
}

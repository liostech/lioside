package sim

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultLioslabRawBase = "https://raw.githubusercontent.com/liostech/lioslab/main/apps/web/public"

// AssetCache manages on-demand downloading and local caching of Lioslab's
// Rust->WASM CPU/SoC engines, boot ROMs, and ESP32 second-stage bootloaders.
type AssetCache struct {
	Dir     string
	BaseURL string
	Client  *http.Client
}

// DefaultCache returns the user-level cache at ~/.lioside/sim-engines (or LIOSLAB_ENGINE_DIR override).
func DefaultCache() *AssetCache {
	dir := strings.TrimSpace(os.Getenv("LIOSLAB_ENGINE_DIR"))
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".lioside", "sim-engines")
	}
	return &AssetCache{
		Dir:     dir,
		BaseURL: defaultLioslabRawBase,
		Client:  &http.Client{Timeout: 45 * time.Second},
	}
}

// ProgressFunc reports on-demand download progress (relPath, downloadedBytes, totalBytes).
type ProgressFunc func(relPath string, downloaded, total int64)

// LocalPath returns where relPath (e.g. "engines/avr.wasm") is stored locally.
func (c *AssetCache) LocalPath(relPath string) string {
	return filepath.Join(c.Dir, filepath.FromSlash(relPath))
}

// Cached returns true if relPath already exists on disk and is non-empty.
func (c *AssetCache) Cached(relPath string) bool {
	st, err := os.Stat(c.LocalPath(relPath))
	return err == nil && !st.IsDir() && st.Size() > 0
}

// Ensure returns the bytes for relPath (e.g. "engines/avr.wasm", "roms/esp32.bin", "boot/esp32.bin"),
// reading from local cache or downloading on demand from liostech/lioslab.
func (c *AssetCache) Ensure(ctx context.Context, relPath string, onProgress ProgressFunc) ([]byte, error) {
	relPath = strings.TrimLeft(filepath.ToSlash(relPath), "/")
	dst := c.LocalPath(relPath)

	if data, err := os.ReadFile(dst); err == nil && len(data) > 0 {
		return data, nil
	}

	url := strings.TrimRight(c.BaseURL, "/") + "/" + relPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "lioside-sim/0.1")

	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", relPath, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: HTTP %d", relPath, resp.StatusCode)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, err
	}

	total := resp.ContentLength
	var out []byte
	buf := make([]byte, 32*1024)
	var done int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			done += int64(n)
			if onProgress != nil {
				onProgress(relPath, done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, fmt.Errorf("read %s: %w", relPath, rerr)
		}
	}

	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return nil, err
	}
	return out, nil
}

// EnsureBoardAssets downloads/loads the WASM engine plus optional ROM and bootloader for board.
func (c *AssetCache) EnsureBoardAssets(ctx context.Context, b *BoardDef, onProgress ProgressFunc) (wasmBytes, romBytes, bootBytes []byte, err error) {
	return c.EnsureBoardRuntimeAssets(ctx, b, true, onProgress)
}

// EnsureBoardRuntimeAssets downloads/loads ROM and bootloader binaries for board, and only loads the
// WASM engine file when needWasm is true (skipped when the native Rust engine is active, saving RAM & I/O).
func (c *AssetCache) EnsureBoardRuntimeAssets(ctx context.Context, b *BoardDef, needWasm bool, onProgress ProgressFunc) (wasmBytes, romBytes, bootBytes []byte, err error) {
	if needWasm {
		wasmBytes, err = c.Ensure(ctx, "engines/"+b.EngineFile, onProgress)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if b.ROMFile != "" {
		romBytes, err = c.Ensure(ctx, "roms/"+b.ROMFile, onProgress)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if b.BootFile != "" {
		bootBytes, err = c.Ensure(ctx, "boot/"+b.BootFile, onProgress)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return wasmBytes, romBytes, bootBytes, nil
}

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildSignedManifestAndVerifyEd25519(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, "lioside-0.1.0-darwin-arm64.tar.gz")
	payload := []byte("mock-tar-gz-release-payload")
	if err := os.WriteFile(archive, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	changelog := filepath.Join(dir, "CHANGELOG.md")
	clText := "# Changelog\n\n## [0.1.0] - 2026-12-18\n- Initial release\n- 60 FPS Lioslab Simulator\n\n## [0.0.9]\n- Old\n"
	if err := os.WriteFile(changelog, []byte(clText), 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := buildSignedManifest(archive, "v0.1.0", "https://github.com/liostech/lioside/releases/download/v0.1.0/lioside-0.1.0-darwin-arm64.tar.gz", changelog, priv)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.1.0" {
		t.Fatalf("expected version 0.1.0, got %q", m.Version)
	}
	if m.Size != int64(len(payload)) {
		t.Fatalf("expected size %d, got %d", len(payload), m.Size)
	}
	if !strings.Contains(m.Notes, "60 FPS Lioslab Simulator") || strings.Contains(m.Notes, "Old") {
		t.Fatalf("unexpected extracted release notes: %q", m.Notes)
	}

	// Verify Ed25519 signature over SHA-256 digest (exact MyGo internal/update.Verify algorithm)
	sigBytes, err := base64.StdEncoding.DecodeString(m.Signature)
	if err != nil {
		t.Fatalf("invalid base64 signature: %v", err)
	}
	digest := sha256.Sum256(payload)
	if !ed25519.Verify(pub, digest[:], sigBytes) {
		t.Fatalf("Ed25519 signature verification failed")
	}
}

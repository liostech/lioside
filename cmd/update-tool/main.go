package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Manifest matches github.com/egoist/mygo/internal/update.Manifest (v0.11.1).
type Manifest struct {
	Version   string `json:"version"`
	Notes     string `json:"notes,omitempty"`
	Date      string `json:"date,omitempty"`
	URL       string `json:"url"`
	Size      int64  `json:"size"`
	Signature string `json:"signature"`
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = runKeygen(os.Args[2:])
	case "pubkey":
		err = runPubkey(os.Args[2:])
	case "sign":
		err = runSign(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "update-tool %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage:")
	fmt.Fprintln(os.Stderr, "  update-tool keygen [-o dir] [-force]")
	fmt.Fprintln(os.Stderr, "  update-tool pubkey [-key file]")
	fmt.Fprintln(os.Stderr, "  update-tool sign -archive <file.tar.gz> -version <ver> -url <https://...> -out <update-target.json> [-changelog CHANGELOG.md] [-key file]")
}

func runKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	cfgDir, _ := os.UserConfigDir()
	defOut := filepath.Join(cfgDir, "lioside", "update-keys")
	outDir := fs.String("o", defOut, "output directory for Ed25519 key pair")
	force := fs.Bool("force", false, "overwrite existing key pair")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := os.MkdirAll(*outDir, 0o700); err != nil {
		return err
	}
	privPath := filepath.Join(*outDir, "mygo-update.key")
	pubPath := filepath.Join(*outDir, "mygo-update.pub")
	if !*force {
		if _, err := os.Stat(privPath); err == nil {
			return fmt.Errorf("%s already exists (use -force to overwrite)", privPath)
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	privB64 := base64.StdEncoding.EncodeToString(priv)
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	if err := os.WriteFile(privPath, []byte(privB64+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(pubPath, []byte(pubB64+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("Private key (KEEP SECRET, NEVER COMMIT): %s\n", privPath)
	fmt.Printf("Public key:                              %s\n", pubPath)
	fmt.Printf("\nPublic key value:\n  %s\n", pubB64)
	fmt.Printf("\nSet GitHub Actions secret for automatic signed releases:\n  gh secret set MYGO_UPDATER_PRIVATE_KEY < %q\n", privPath)
	return nil
}

func loadPrivateKey(keyFile string) (ed25519.PrivateKey, error) {
	raw := strings.TrimSpace(os.Getenv("MYGO_UPDATER_PRIVATE_KEY"))
	if raw == "" && keyFile != "" {
		b, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, err
		}
		raw = strings.TrimSpace(string(b))
	}
	if raw == "" {
		return nil, errors.New("MYGO_UPDATER_PRIVATE_KEY env var or -key file is required")
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(b) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Ed25519 private key (expected base64-encoded 64-byte key)")
	}
	return ed25519.PrivateKey(b), nil
}

func runPubkey(args []string) error {
	fs := flag.NewFlagSet("pubkey", flag.ContinueOnError)
	keyFile := fs.String("key", "", "path to mygo-update.key (defaults to MYGO_UPDATER_PRIVATE_KEY env)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	priv, err := loadPrivateKey(*keyFile)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	fmt.Println(base64.StdEncoding.EncodeToString(pub))
	return nil
}

func runSign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	archive := fs.String("archive", "", "path to update .tar.gz archive")
	version := fs.String("version", "", "release version (e.g. 0.1.0 or v0.1.0)")
	dlURL := fs.String("url", "", "public HTTPS download URL for the archive")
	outPath := fs.String("out", "", "output manifest JSON path (e.g. dist/update-darwin-arm64.json)")
	changelog := fs.String("changelog", "CHANGELOG.md", "optional Markdown changelog file")
	keyFile := fs.String("key", "", "path to mygo-update.key (defaults to MYGO_UPDATER_PRIVATE_KEY env)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *archive == "" || *version == "" || *dlURL == "" || *outPath == "" {
		return errors.New("-archive, -version, -url, and -out are required")
	}
	priv, err := loadPrivateKey(*keyFile)
	if err != nil {
		return err
	}

	m, err := buildSignedManifest(*archive, *version, *dlURL, *changelog, priv)
	if err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*outPath, encoded, 0o644); err != nil {
		return err
	}
	fmt.Printf("Signed manifest %s (version=%s, size=%d bytes)\n", *outPath, m.Version, m.Size)
	return nil
}

func buildSignedManifest(archivePath, version, dlURL, changelogPath string, priv ed25519.PrivateKey) (Manifest, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return Manifest{}, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return Manifest{}, err
	}
	digest := h.Sum(nil)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, digest))

	cleanVer := strings.TrimPrefix(strings.TrimSpace(version), "v")
	notes := ""
	if changelogPath != "" {
		if b, err := os.ReadFile(changelogPath); err == nil {
			notes = extractReleaseNotes(string(b), cleanVer)
		}
	}
	return Manifest{
		Version:   cleanVer,
		Notes:     notes,
		Date:      time.Now().UTC().Format(time.RFC3339),
		URL:       dlURL,
		Size:      size,
		Signature: sig,
	}, nil
}

// extractReleaseNotes mirrors github.com/egoist/mygo/internal/update.ReleaseNotes.
func extractReleaseNotes(changelog, version string) string {
	var notes []string
	in := false
	version = strings.TrimPrefix(version, "v")
	for _, line := range strings.Split(strings.ReplaceAll(changelog, "\r\n", "\n"), "\n") {
		if rest, ok := strings.CutPrefix(line, "## "); ok {
			if in {
				break
			}
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				tok := fields[0]
				if r, ok := strings.CutPrefix(tok, "["); ok {
					tok, _, _ = strings.Cut(r, "]")
				}
				in = strings.TrimPrefix(tok, "v") == version
			}
			continue
		}
		if in {
			notes = append(notes, line)
		}
	}
	return strings.TrimSpace(strings.Join(notes, "\n"))
}

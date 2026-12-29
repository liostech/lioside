package lioslab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liostech/lioside/internal/sim"
)

func TestDesktopLoginAuthShareAndStoreLifecycle(t *testing.T) {
	const issuedToken = "lioslab_desktop_session_tok_12345"

	var labSrv *httptest.Server
	labSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/desktop":
			redir := r.URL.Query().Get("redirect")
			state := r.URL.Query().Get("state")
			u, _ := url.Parse(redir)
			q := u.Query()
			q.Set("token", issuedToken)
			q.Set("state", state)
			u.RawQuery = q.Encode()
			http.Redirect(w, r, u.String(), http.StatusFound)
		case "/api/me":
			if r.Header.Get("Authorization") != "Bearer "+issuedToken {
				_ = json.NewEncoder(w).Encode(MeResponse{Authenticated: false})
				return
			}
			_ = json.NewEncoder(w).Encode(MeResponse{
				Authenticated: true,
				User:          &UserInfo{ID: "u1", Email: "hanif@liostech.id", Name: "Hanif", Role: "user"},
				Plan:          "pro",
				Credits:       CreditBalance{Monthly: 150000, Topup: 250000, Total: 400000},
				BalanceUnit:   "idr_sen",
				FXRate:        16800,
			})
		case "/api/share":
			if r.Header.Get("Authorization") != "Bearer "+issuedToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(ShareResult{ID: "abc123", URL: labSrv.URL + "/s/abc123"})
		case "/api/market/items":
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"items": []StoreItem{{
						ID: "item1", Slug: "esp32-s3-rover", Kind: "robot3d",
						TitleEN: "ESP32-S3 Obstacle Rover", SummaryEN: "Autonomous rover with HC-SR04",
						BoardOrModel: "esp32s3", PriceIDR: 0, Has3D: true,
					}},
				})
				return
			}
			if r.Method == http.MethodPost {
				if r.Header.Get("Authorization") != "Bearer "+issuedToken {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_ = json.NewEncoder(w).Encode(PublishResult{
					Item:         StoreItem{ID: "item2", Slug: "my-blink-kit", TitleID: "Blink Kit"},
					VerifyReport: VerifyReport{OK: true, Kind: "mcu", BoardOrModel: "esp32s3"},
				})
				return
			}
		case "/api/market/items/esp32-s3-rover":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"item": StoreItemDetail{
					StoreItem: StoreItem{ID: "item1", Slug: "esp32-s3-rover", Kind: "robot3d", TitleEN: "ESP32-S3 Obstacle Rover"},
					Payload: map[string]any{
						"format":   "lioslab-mcu",
						"project":  map[string]any{"version": 1, "board": "esp32s3", "parts": []any{}, "wires": []any{}},
						"files":    map[string]any{"src/main.cpp": "#include <Arduino.h>\nvoid setup(){}\nvoid loop(){}\n"},
						"sceneTsx": "export default function Scene(){ return null; }",
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer labSrv.Close()

	c := NewClient(labSrv.URL, labSrv.URL, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Desktop login callback flow
	tok, me, err := c.DesktopLogin(ctx, func(authURL string) {
		go func() {
			resp, err := http.Get(authURL)
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
	})
	if err != nil {
		t.Fatalf("DesktopLogin failed: %v", err)
	}
	if tok != issuedToken || !me.Authenticated || me.Credits.Total != 400000 {
		t.Fatalf("unexpected login result: tok=%q me=%+v", tok, me)
	}
	if got := FormatCreditsIDR(me.Credits.Total); got != "Rp 4.000" {
		t.Fatalf("FormatCreditsIDR = %q, want Rp 4.000", got)
	}

	// 2. Package workspace & share
	projDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(projDir, "src"), 0o755)
	_ = os.WriteFile(filepath.Join(projDir, "platformio.ini"), []byte("[env:esp32-s3-devkitc-1]\nboard = esp32-s3-devkitc-1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, "src", "main.cpp"), []byte("void setup(){}\nvoid loop(){}\n"), 0o644)
	diag := sim.DefaultDiagram("esp32s3")

	shareRes, err := c.CreateShare(ctx, ShareInput{
		Title:   "My ESP32 Project",
		Payload: BuildSharePayload(projDir, diag, ""),
	})
	if err != nil || shareRes.ID != "abc123" {
		t.Fatalf("CreateShare failed: %+v err=%v", shareRes, err)
	}

	// 3. Publish to store + browse + materialize locally
	kind, mktPayload := BuildMarketPayload(projDir, diag, "")
	pub, err := c.PublishListing(ctx, CreateListingInput{
		Kind:      kind,
		TitleID:   "Blink Kit",
		SummaryID: "Simple ESP32-S3 starter firmware",
		PriceIDR:  0,
		Payload:   mktPayload,
	})
	if err != nil || !pub.VerifyReport.OK {
		t.Fatalf("PublishListing failed: %+v err=%v", pub, err)
	}

	items, err := c.ListStoreItems(ctx, "rover", "", "", true)
	if err != nil || len(items) != 1 || items[0].Slug != "esp32-s3-rover" {
		t.Fatalf("ListStoreItems failed: %+v err=%v", items, err)
	}

	detail, err := c.GetStoreItem(ctx, "esp32-s3-rover")
	if err != nil {
		t.Fatalf("GetStoreItem failed: %v", err)
	}
	cloneDir := filepath.Join(t.TempDir(), "cloned")
	if err := MaterializeStoreProject(cloneDir, detail); err != nil {
		t.Fatalf("MaterializeStoreProject failed: %v", err)
	}
	for _, wantFile := range []string{"platformio.ini", "lioslab.json", "scene.tsx", filepath.Join("src", "main.cpp")} {
		raw, err := os.ReadFile(filepath.Join(cloneDir, wantFile))
		if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
			t.Fatalf("expected materialized file %s: err=%v", wantFile, err)
		}
	}
}

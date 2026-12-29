package lioslab

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultLabOrigin   = "https://lioslab.dev"
	DefaultStoreOrigin = "https://store.lioslab.dev"
)

// UserInfo represents an authenticated Lioslab account.
type UserInfo struct {
	ID     string `json:"id"`
	Email  string `json:"email"`
	Name   string `json:"name"`
	Avatar string `json:"avatar"`
	Role   string `json:"role"`
}

// CreditBalance holds the user's shared Lioslab AI credit balance in IDR sen (100 sen = Rp 1).
type CreditBalance struct {
	Monthly int64 `json:"monthly"`
	Topup   int64 `json:"topup"`
	Total   int64 `json:"total"`
}

// MeResponse matches GET https://lioslab.dev/api/me.
type MeResponse struct {
	Authenticated bool          `json:"authenticated"`
	User          *UserInfo     `json:"user"`
	Plan          string        `json:"plan"`
	Credits       CreditBalance `json:"credits"`
	BalanceUnit   string        `json:"balanceUnit"`
	FXRate        float64       `json:"fxRate"`
	Country       string        `json:"country"`
}

// ShareInput matches POST https://lioslab.dev/api/share.
type ShareInput struct {
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Payload     map[string]any `json:"payload"`
}

// ShareResult is returned by POST https://lioslab.dev/api/share.
type ShareResult struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// StoreItem represents a public or library listing from store.lioslab.dev.
type StoreItem struct {
	ID            string   `json:"id"`
	Slug          string   `json:"slug"`
	Kind          string   `json:"kind"`
	Category      string   `json:"category"`
	TitleID       string   `json:"titleId"`
	TitleEN       string   `json:"titleEn"`
	SummaryID     string   `json:"summaryId"`
	SummaryEN     string   `json:"summaryEn"`
	BoardOrModel  string   `json:"boardOrModel"`
	PriceIDR      int      `json:"priceIdr"`
	PriceUSDCents int      `json:"priceUsdCents"`
	SellerName    string   `json:"sellerName"`
	Has3D         bool     `json:"has3D"`
	Purchased     bool     `json:"purchased"`
	Tags          []string `json:"tags"`
	URL           string   `json:"url"`
}

// DisplayTitle returns the English title when present, falling back to TitleID or Slug.
func (s StoreItem) DisplayTitle() string {
	if strings.TrimSpace(s.TitleEN) != "" {
		return s.TitleEN
	}
	if strings.TrimSpace(s.TitleID) != "" {
		return s.TitleID
	}
	return s.Slug
}

// DisplaySummary returns the English summary when present, falling back to SummaryID.
func (s StoreItem) DisplaySummary() string {
	if strings.TrimSpace(s.SummaryEN) != "" {
		return s.SummaryEN
	}
	return s.SummaryID
}

// StoreItemDetail carries full metadata and optional unlocked payload from GET /api/market/items/:slug.
type StoreItemDetail struct {
	StoreItem
	DescriptionMD string         `json:"descriptionMd"`
	Payload       map[string]any `json:"payload"`
}

// VerifyReport mirrors apps/market/src/verifier.ts VerifyReport.
type VerifyReport struct {
	OK           bool     `json:"ok"`
	Kind         string   `json:"kind"`
	BoardOrModel string   `json:"boardOrModel"`
	Errors       []string `json:"errors"`
	Warnings     []string `json:"warnings"`
	WireCount    int      `json:"wireCount"`
	PartCount    int      `json:"partCount"`
	Has3D        bool     `json:"has3D"`
}

// CreateListingInput matches POST https://store.lioslab.dev/api/market/items.
type CreateListingInput struct {
	Kind          string         `json:"kind"`
	Category      string         `json:"category,omitempty"`
	TitleID       string         `json:"titleId"`
	TitleEN       string         `json:"titleEn,omitempty"`
	SummaryID     string         `json:"summaryId"`
	SummaryEN     string         `json:"summaryEn,omitempty"`
	DescriptionMD string         `json:"descriptionMd,omitempty"`
	Tags          []string       `json:"tags,omitempty"`
	PriceIDR      int            `json:"priceIdr"`
	PriceUSDCents int            `json:"priceUsdCents,omitempty"`
	Payload       map[string]any `json:"payload"`
}

// PublishResult is returned by POST https://store.lioslab.dev/api/market/items.
type PublishResult struct {
	Item         StoreItem    `json:"item"`
	VerifyReport VerifyReport `json:"verifyReport"`
}

// Client talks to lioslab.dev (auth, AI credits, share) and store.lioslab.dev (marketplace).
type Client struct {
	mu          sync.RWMutex
	labOrigin   string
	storeOrigin string
	token       string
	http        *http.Client
}

// NewClient constructs a Lioslab API client with default production origins when empty.
func NewClient(labOrigin, storeOrigin, token string) *Client {
	if strings.TrimSpace(labOrigin) == "" {
		labOrigin = DefaultLabOrigin
	}
	if strings.TrimSpace(storeOrigin) == "" {
		storeOrigin = DefaultStoreOrigin
	}
	return &Client{
		labOrigin:   strings.TrimRight(strings.TrimSpace(labOrigin), "/"),
		storeOrigin: strings.TrimRight(strings.TrimSpace(storeOrigin), "/"),
		token:       strings.TrimSpace(token),
		http:        &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) SetToken(token string) {
	c.mu.Lock()
	c.token = strings.TrimSpace(token)
	c.mu.Unlock()
}

func (c *Client) Token() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token
}

func (c *Client) SetOrigins(labOrigin, storeOrigin string) {
	c.mu.Lock()
	if strings.TrimSpace(labOrigin) != "" {
		c.labOrigin = strings.TrimRight(strings.TrimSpace(labOrigin), "/")
	}
	if strings.TrimSpace(storeOrigin) != "" {
		c.storeOrigin = strings.TrimRight(strings.TrimSpace(storeOrigin), "/")
	}
	c.mu.Unlock()
}

func (c *Client) LabOrigin() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.labOrigin
}

func (c *Client) StoreOrigin() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.storeOrigin
}

// AIBaseURL returns the OpenAI-compatible AI credit proxy base URL for GatewaySession.
func (c *Client) AIBaseURL() string {
	return c.LabOrigin() + "/api/ai/v1"
}

// TopUpURL returns the Lioslab credit top-up / Pro pricing URL.
func (c *Client) TopUpURL() string {
	return c.LabOrigin() + "/pricing"
}

// FormatCreditsIDR formats an IDR sen balance (100 sen = Rp 1) cleanly, e.g. "Rp 2.000".
func FormatCreditsIDR(sen int64) string {
	rp := sen / 100
	if rp < 0 {
		rp = 0
	}
	s := fmt.Sprintf("%d", rp)
	var out []byte
	for i := 0; i < len(s); i++ {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, s[i])
	}
	return "Rp " + string(out)
}

// CreditsUSD converts IDR sen balance to approximate USD using fxRate (default 16800).
func CreditsUSD(sen int64, fxRate float64) float64 {
	if fxRate <= 0 {
		fxRate = 16800
	}
	return (float64(sen) / 100.0) / fxRate
}

// DesktopLogin runs the 1-click browser login flow against {LabOrigin}/api/auth/desktop,
// receives the Bearer session token on an ephemeral 127.0.0.1 loopback server, and fetches /api/me.
func (c *Client) DesktopLogin(ctx context.Context, openBrowser func(authURL string)) (string, MeResponse, error) {
	if openBrowser == nil {
		return "", MeResponse{}, errors.New("browser launcher callback is required")
	}
	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		return "", MeResponse{}, err
	}
	wantState := hex.EncodeToString(stateBytes)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", MeResponse{}, fmt.Errorf("listen desktop auth callback: %w", err)
	}
	defer ln.Close()

	type cbResult struct {
		token string
		err   error
	}
	resCh := make(chan cbResult, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		gotState := r.URL.Query().Get("state")
		tok := strings.TrimSpace(r.URL.Query().Get("token"))
		if gotState != wantState || tok == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "<html><body style='background:#161920;color:#e06c75;font-family:sans-serif;padding:32px'>Invalid login callback state. Please retry from Lioside.</body></html>")
			select {
			case resCh <- cbResult{err: errors.New("invalid OAuth callback state or missing token")}:
			default:
			}
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html><body style="margin:0;min-height:100vh;display:grid;place-items:center;background:#161920;color:#dcdfe4;font-family:-apple-system,BlinkMacSystemFont,Inter,sans-serif"><div style="padding:28px 32px;border-radius:12px;background:#1e222a;border:1px solid #2f3542;text-align:center"><h2 style="margin:0 0 8px;color:#98c379">Connected to Lioside</h2><p style="margin:0;color:#9da5b4;font-size:13px">Your Lioslab account & AI credits are now active. You can close this tab and return to Lioside.</p></div></body></html>`)
		select {
		case resCh <- cbResult{token: tok}:
		default:
		}
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shCtx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		_ = srv.Shutdown(shCtx)
		cancel()
	}()

	callbackURL := fmt.Sprintf("http://%s/callback", ln.Addr().String())
	authURL := fmt.Sprintf("%s/api/auth/desktop?redirect=%s&state=%s",
		c.LabOrigin(), url.QueryEscape(callbackURL), url.QueryEscape(wantState))
	openBrowser(authURL)

	select {
	case <-ctx.Done():
		return "", MeResponse{}, ctx.Err()
	case res := <-resCh:
		if res.err != nil {
			return "", MeResponse{}, res.err
		}
		c.SetToken(res.token)
		me, err := c.FetchMe(ctx)
		if err != nil {
			return res.token, MeResponse{}, err
		}
		return res.token, me, nil
	}
}

// FetchMe calls GET {LabOrigin}/api/me with the current Bearer token.
func (c *Client) FetchMe(ctx context.Context) (MeResponse, error) {
	var out MeResponse
	if err := c.doJSON(ctx, http.MethodGet, c.LabOrigin()+"/api/me", nil, &out); err != nil {
		return MeResponse{}, err
	}
	return out, nil
}

// Logout revokes the active session token on lioslab.dev and clears it locally.
func (c *Client) Logout(ctx context.Context) error {
	err := c.doJSON(ctx, http.MethodPost, c.LabOrigin()+"/api/auth/logout", map[string]any{}, nil)
	c.SetToken("")
	return err
}

// CreateShare uploads a project snapshot to lioslab.dev and returns a short /s/<id> link.
func (c *Client) CreateShare(ctx context.Context, input ShareInput) (ShareResult, error) {
	var out ShareResult
	if err := c.doJSON(ctx, http.MethodPost, c.LabOrigin()+"/api/share", input, &out); err != nil {
		return ShareResult{}, err
	}
	if out.URL == "" && out.ID != "" {
		out.URL = c.LabOrigin() + "/s/" + out.ID
	}
	return out, nil
}

// ListStoreItems fetches public listings from store.lioslab.dev.
func (c *Client) ListStoreItems(ctx context.Context, q, category, kind string, onlyFree bool) ([]StoreItem, error) {
	v := url.Values{}
	if strings.TrimSpace(q) != "" {
		v.Set("q", strings.TrimSpace(q))
	}
	if strings.TrimSpace(category) != "" && category != "All" {
		v.Set("category", category)
	}
	if strings.TrimSpace(kind) != "" && kind != "all" {
		v.Set("kind", kind)
	}
	if onlyFree {
		v.Set("free", "1")
	}
	endpoint := c.StoreOrigin() + "/api/market/items"
	if enc := v.Encode(); enc != "" {
		endpoint += "?" + enc
	}
	var resp struct {
		Items []StoreItem `json:"items"`
	}
	if err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Items {
		if resp.Items[i].URL == "" && resp.Items[i].Slug != "" {
			resp.Items[i].URL = c.StoreOrigin() + "/p/" + resp.Items[i].Slug
		}
	}
	return resp.Items, nil
}

// ListLibrary fetches the authenticated user's purchased/owned store library.
func (c *Client) ListLibrary(ctx context.Context) ([]StoreItem, error) {
	var resp struct {
		Items []StoreItem `json:"items"`
	}
	if err := c.doJSON(ctx, http.MethodGet, c.StoreOrigin()+"/api/market/library", nil, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Items {
		if resp.Items[i].URL == "" && resp.Items[i].Slug != "" {
			resp.Items[i].URL = c.StoreOrigin() + "/p/" + resp.Items[i].Slug
		}
	}
	return resp.Items, nil
}

// GetStoreItem fetches a single store listing detail (including unlocked payload when free/purchased/owned).
func (c *Client) GetStoreItem(ctx context.Context, slug string) (StoreItemDetail, error) {
	var resp struct {
		Item StoreItemDetail `json:"item"`
	}
	if err := c.doJSON(ctx, http.MethodGet, c.StoreOrigin()+"/api/market/items/"+url.PathEscape(slug), nil, &resp); err != nil {
		return StoreItemDetail{}, err
	}
	if resp.Item.URL == "" && resp.Item.Slug != "" {
		resp.Item.URL = c.StoreOrigin() + "/p/" + resp.Item.Slug
	}
	return resp.Item, nil
}

// VerifyListing runs Lioslab Store's Auto-Verify ERC & firmware check before publishing.
func (c *Client) VerifyListing(ctx context.Context, kind string, payload map[string]any) (VerifyReport, error) {
	var resp struct {
		Report VerifyReport `json:"report"`
	}
	err := c.doJSON(ctx, http.MethodPost, c.StoreOrigin()+"/api/market/verify", map[string]any{
		"kind":    kind,
		"payload": payload,
	}, &resp)
	return resp.Report, err
}

// PublishListing publishes a verified listing directly onto store.lioslab.dev.
func (c *Client) PublishListing(ctx context.Context, input CreateListingInput) (PublishResult, error) {
	var out PublishResult
	if err := c.doJSON(ctx, http.MethodPost, c.StoreOrigin()+"/api/market/items", input, &out); err != nil {
		return PublishResult{}, err
	}
	if out.Item.URL == "" && out.Item.Slug != "" {
		out.Item.URL = c.StoreOrigin() + "/p/" + out.Item.Slug
	}
	return out, nil
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, body any, dst any) error {
	var reqBody io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reqBody = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reqBody)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "lioside-ide")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := c.Token(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errObj struct {
			Error any `json:"error"`
		}
		if json.Unmarshal(raw, &errObj) == nil && errObj.Error != nil {
			switch v := errObj.Error.(type) {
			case string:
				if strings.TrimSpace(v) != "" {
					return fmt.Errorf("%s (HTTP %d)", v, resp.StatusCode)
				}
			case map[string]any:
				if m, ok := v["message"].(string); ok && strings.TrimSpace(m) != "" {
					return fmt.Errorf("%s (HTTP %d)", m, resp.StatusCode)
				}
			}
		}
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		if msg == "" {
			msg = resp.Status
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	if dst != nil && len(bytes.TrimSpace(raw)) > 0 {
		return json.Unmarshal(raw, dst)
	}
	return nil
}

package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/liostech/lioside/internal/procutil"
	"github.com/liostech/lioside/pkg/ext"
)

// Client manages a stdio JSON-RPC 2.0 Language Server (clangd) for C/C++ embedded projects.
type Client struct {
	mu         sync.Mutex
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	writeMu    sync.Mutex
	nextID     int
	pending    map[int]chan rpcMessage
	rootDir    string
	customPath string
	ready      bool
	status     string
	openedDocs map[string]int
	onDiags    func(filePath string, diags []ext.Diagnostic)
	onStatus   func(status string)
}

// NewClient creates a new LSP client.
func NewClient(onDiags func(filePath string, diags []ext.Diagnostic), onStatus func(status string)) *Client {
	return &Client{
		pending:    make(map[int]chan rpcMessage),
		openedDocs: make(map[string]int),
		status:     "LSP: idle",
		onDiags:    onDiags,
		onStatus:   onStatus,
	}
}

// SetCustomPath configures an optional user-supplied clangd binary path override.
func (c *Client) SetCustomPath(p string) {
	c.mu.Lock()
	c.customPath = strings.TrimSpace(p)
	c.mu.Unlock()
}

func (c *Client) resolvedClangd() string {
	c.mu.Lock()
	custom := c.customPath
	c.mu.Unlock()
	bin, _ := DiscoverClangd(custom)
	return bin
}

// Ready reports whether clangd initialized successfully.
func (c *Client) Ready() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ready
}

// Status returns a concise human-readable LSP status string.
func (c *Client) Status() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *Client) setStatus(st string) {
	c.mu.Lock()
	c.status = st
	cb := c.onStatus
	c.mu.Unlock()
	if cb != nil {
		cb(st)
	}
}

// Start launches clangd for rootDir and performs the LSP initialize handshake.
func (c *Client) Start(ctx context.Context, rootDir string) error {
	c.Stop()

	bin := c.resolvedClangd()
	if bin == "" {
		c.setStatus("LSP: fallback (no clangd)")
		return errors.New("clangd not found")
	}

	c.setStatus("LSP: starting clangd…")
	args := []string{
		"--background-index",
		"--clang-tidy=false",
		"--completion-style=detailed",
		"--header-insertion=never",
		"--query-driver=**",
		"--log=error",
	}
	if rootDir != "" {
		args = append(args, "--compile-commands-dir="+rootDir)
	}
	cmd := exec.Command(bin, args...)
	procutil.HideWindow(cmd)
	if rootDir != "" {
		cmd.Dir = rootDir
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.setStatus("LSP: fallback")
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.setStatus("LSP: fallback")
		return err
	}
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		c.setStatus("LSP: fallback")
		return err
	}

	c.mu.Lock()
	c.cmd = cmd
	c.stdin = stdin
	c.rootDir = rootDir
	c.ready = false
	c.pending = make(map[int]chan rpcMessage)
	c.openedDocs = make(map[string]int)
	c.mu.Unlock()

	go c.readLoop(stdout, cmd)

	initCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	initParams := map[string]any{
		"processId": nil,
		"rootUri":   FileURI(rootDir),
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"hover": map[string]any{
					"contentFormat": []string{"plaintext", "markdown"},
				},
				"completion": map[string]any{
					"completionItem": map[string]any{
						"snippetSupport": false,
					},
				},
				"publishDiagnostics": map[string]any{
					"relatedInformation": false,
				},
			},
		},
	}

	if _, err := c.request(initCtx, "initialize", initParams); err != nil {
		c.Stop()
		c.setStatus("LSP: fallback")
		return err
	}
	_ = c.notify("initialized", map[string]any{})

	c.mu.Lock()
	c.ready = true
	c.mu.Unlock()
	c.setStatus("clangd: ready")
	return nil
}

// Stop shuts down the running clangd process cleanly.
func (c *Client) Stop() {
	c.mu.Lock()
	cmd := c.cmd
	stdin := c.stdin
	c.cmd = nil
	c.stdin = nil
	c.ready = false
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.openedDocs = make(map[string]int)
	c.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
}

// DidOpen notifies clangd that a C/C++ buffer is open.
func (c *Client) DidOpen(filePath, langID string, version int, text string) {
	if !c.Ready() {
		return
	}
	uri := FileURI(filePath)
	c.mu.Lock()
	if _, already := c.openedDocs[uri]; already {
		c.mu.Unlock()
		c.DidChange(filePath, version, text)
		return
	}
	c.openedDocs[uri] = version
	c.mu.Unlock()

	_ = c.notify("textDocument/didOpen", map[string]any{
		"textDocument": TextDocumentItem{
			URI:        uri,
			LanguageID: langID,
			Version:    version,
			Text:       text,
		},
	})
}

// DidChange sends full-document text sync to clangd.
func (c *Client) DidChange(filePath string, version int, text string) {
	if !c.Ready() {
		return
	}
	uri := FileURI(filePath)
	c.mu.Lock()
	if _, opened := c.openedDocs[uri]; !opened {
		c.mu.Unlock()
		c.DidOpen(filePath, "cpp", version, text)
		return
	}
	c.openedDocs[uri] = version
	c.mu.Unlock()

	_ = c.notify("textDocument/didChange", map[string]any{
		"textDocument": VersionedTextDocumentIdentifier{URI: uri, Version: version},
		"contentChanges": []map[string]any{
			{"text": text},
		},
	})
}

// DidSave notifies clangd that the file was written to disk.
func (c *Client) DidSave(filePath, text string) {
	if !c.Ready() {
		return
	}
	_ = c.notify("textDocument/didSave", map[string]any{
		"textDocument": TextDocumentIdentifier{URI: FileURI(filePath)},
		"text":         text,
	})
}

// Complete queries clangd for completion items at 0-based line and UTF-8 column.
func (c *Client) Complete(ctx context.Context, filePath string, line, col int) ([]CompletionItem, error) {
	if !c.Ready() {
		return nil, errors.New("clangd not ready")
	}
	res, err := c.request(ctx, "textDocument/completion", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: FileURI(filePath)},
		Position:     Position{Line: line, Character: col},
	})
	if err != nil || len(res) == 0 || string(res) == "null" {
		return nil, err
	}
	var list CompletionList
	if err := json.Unmarshal(res, &list); err == nil && list.Items != nil {
		return list.Items, nil
	}
	var items []CompletionItem
	if err := json.Unmarshal(res, &items); err == nil {
		return items, nil
	}
	return nil, nil
}

// Hover queries clangd for hover documentation at 0-based line and column.
func (c *Client) Hover(ctx context.Context, filePath string, line, col int) (string, bool) {
	if !c.Ready() {
		return "", false
	}
	res, err := c.request(ctx, "textDocument/hover", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: FileURI(filePath)},
		Position:     Position{Line: line, Character: col},
	})
	if err != nil || len(res) == 0 || string(res) == "null" {
		return "", false
	}
	var h HoverResult
	if err := json.Unmarshal(res, &h); err != nil {
		return "", false
	}
	doc := strings.TrimSpace(DocText(h.Contents))
	return doc, doc != ""
}

// Definition resolves the declaration/definition target of a symbol.
func (c *Client) Definition(ctx context.Context, filePath string, line, col int) (string, int, int, bool) {
	if !c.Ready() {
		return "", 0, 0, false
	}
	res, err := c.request(ctx, "textDocument/definition", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: FileURI(filePath)},
		Position:     Position{Line: line, Character: col},
	})
	if err != nil || len(res) == 0 || string(res) == "null" {
		return "", 0, 0, false
	}
	var single Location
	if err := json.Unmarshal(res, &single); err == nil && single.URI != "" {
		return URIPath(single.URI), single.Range.Start.Line, single.Range.Start.Character, true
	}
	var many []Location
	if err := json.Unmarshal(res, &many); err == nil && len(many) > 0 {
		return URIPath(many[0].URI), many[0].Range.Start.Line, many[0].Range.Start.Character, true
	}
	return "", 0, 0, false
}

func (c *Client) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	if c.stdin == nil {
		c.mu.Unlock()
		return nil, errors.New("LSP process not running")
	}
	c.nextID++
	id := c.nextID
	ch := make(chan rpcMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	msg := rpcMessage{
		JSONRPC: "2.0",
		ID:      &id,
		Method:  method,
		Params:  rawParams,
	}
	if err := c.writeMessage(msg); err != nil {
		return nil, err
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case resp, ok := <-ch:
		if !ok {
			return nil, errors.New("LSP connection closed")
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("LSP error %d: %s", resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	}
}

func (c *Client) notify(method string, params any) error {
	rawParams, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.writeMessage(rpcMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  rawParams,
	})
}

func (c *Client) writeMessage(msg rpcMessage) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	w := c.stdin
	c.mu.Unlock()
	if w == nil {
		return errors.New("LSP stdin closed")
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
	if _, err := io.WriteString(w, header); err != nil {
		return err
	}
	_, err = w.Write(body)
	return err
}

func (c *Client) readLoop(r io.Reader, cmd *exec.Cmd) {
	br := bufio.NewReader(r)
	for {
		contentLen := -1
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				c.handleDisconnect(cmd)
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if strings.HasPrefix(strings.ToLower(line), "content-length:") {
				v := strings.TrimSpace(line[len("content-length:"):])
				if n, err := strconv.Atoi(v); err == nil {
					contentLen = n
				}
			}
		}
		if contentLen <= 0 {
			continue
		}
		body := make([]byte, contentLen)
		if _, err := io.ReadFull(br, body); err != nil {
			c.handleDisconnect(cmd)
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			continue
		}

		// Response to a pending request
		if msg.ID != nil && msg.Method == "" {
			c.mu.Lock()
			ch := c.pending[*msg.ID]
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- msg:
				default:
				}
			}
			continue
		}

		// Server notification: publishDiagnostics
		if msg.Method == "textDocument/publishDiagnostics" {
			var p PublishDiagnosticsParams
			if err := json.Unmarshal(msg.Params, &p); err == nil {
				file := URIPath(p.URI)
				diags := make([]ext.Diagnostic, 0, len(p.Diagnostics))
				for _, d := range p.Diagnostics {
					sev := ext.DiagnosticSeverity(d.Severity)
					if sev < ext.SeverityError || sev > ext.SeverityHint {
						sev = ext.SeverityWarning
					}
					src := d.Source
					if src == "" {
						src = "clangd"
					}
					diags = append(diags, ext.Diagnostic{
						File:     file,
						Line:     d.Range.Start.Line,
						Col:      d.Range.Start.Character,
						EndLine:  d.Range.End.Line,
						EndCol:   d.Range.End.Character,
						Severity: sev,
						Source:   src,
						Message:  d.Message,
					})
				}
				c.mu.Lock()
				cb := c.onDiags
				c.mu.Unlock()
				if cb != nil {
					cb(file, diags)
				}
			}
		}
	}
}

func (c *Client) handleDisconnect(cmd *exec.Cmd) {
	c.mu.Lock()
	if c.cmd == cmd {
		c.ready = false
		c.cmd = nil
		c.stdin = nil
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
	}
	c.mu.Unlock()
}

// FileURI converts a filesystem path to a file:// URI.
func FileURI(path string) string {
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	return u.String()
}

// URIPath converts a file:// URI back into a clean OS file path.
func URIPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return uri
	}
	return filepath.Clean(filepath.FromSlash(u.Path))
}

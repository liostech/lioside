package sim3d

import (
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/liostech/lioside/internal/sim"
)

//go:embed assets/*
var assetFS embed.FS

// SceneData mirrors Lioslab's RobotScene JSON structure persisted beside the project.
type SceneData struct {
	Title  string            `json:"title,omitempty"`
	Code   string            `json:"code"`
	Assets map[string]string `json:"assets,omitempty"`
}

// StateSnapshot is returned by GET /api/state when the 3D Studio WebView initializes.
type StateSnapshot struct {
	Scene         *SceneData                `json:"scene,omitempty"`
	Parts         []sim.PartDTO             `json:"parts"`
	Board         string                    `json:"board"`
	Running       bool                      `json:"running"`
	SimTimeMs     float64                   `json:"simTimeMs"`
	SketchExcerpt string                    `json:"sketchExcerpt,omitempty"`
	Shown         map[string]map[string]any `json:"shown,omitempty"`
	Pixels        []sim.PixelFrameDTO       `json:"pixels,omitempty"`
}

// BenchEvent is streamed over SSE (event: bench) to drive 3D motors, servos, LEDs, and displays.
type BenchEvent struct {
	Shown     map[string]map[string]any `json:"shown,omitempty"`
	Pixels    []sim.PixelFrameDTO       `json:"pixels,omitempty"`
	Running   bool                      `json:"running"`
	SimTimeMs float64                   `json:"simTimeMs"`
}

// SensorUpdate is sent from the 3D physics world back to the MCU bench.
type SensorUpdate struct {
	PartID string  `json:"partId"`
	Key    string  `json:"key"`
	Value  float64 `json:"value"`
}

// Host connects the localhost 3D HTTP/SSE bridge to Lioside's active simulator & workspace.
type Host interface {
	Snapshot3D() StateSnapshot
	SaveScene3D(scene SceneData)
	ApplySensors3D(updates []SensorUpdate)
	ApplyCameraFrame3D(partID string, jpeg []byte, rgb [3]uint8)
	SpawnBenchPart3D(partType string) (string, []sim.PartDTO)
	OpenSceneFile3D()
	Set3DLayoutMode(mode string)
}

type sseMsg struct {
	event string
	data  []byte
}

// Server serves the embedded Lioslab 3D Studio bundle on localhost and streams live hardware updates.
// It is created lazily only when the user opens the optional 3D Simulator view.
type Server struct {
	host Host

	mu      sync.Mutex
	ln      net.Listener
	srv     *http.Server
	baseURL string
	clients map[chan sseMsg]struct{}
	closed  bool

	indexHTML []byte
	jsGZ      []byte
	jsRaw     []byte
	cssGZ     []byte
	cssRaw    []byte
}

// NewServer prepares an optional 3D Studio bridge server (does not bind a port until Start is called).
func NewServer(host Host) (*Server, error) {
	indexHTML, err := assetFS.ReadFile("assets/index.html")
	if err != nil {
		return nil, fmt.Errorf("read 3d index.html: %w", err)
	}
	jsGZ, err := assetFS.ReadFile("assets/robot3d.js.gz")
	if err != nil {
		return nil, fmt.Errorf("read 3d robot3d.js.gz: %w", err)
	}
	cssGZ, err := assetFS.ReadFile("assets/robot3d.css.gz")
	if err != nil {
		return nil, fmt.Errorf("read 3d robot3d.css.gz: %w", err)
	}
	return &Server{
		host:      host,
		clients:   make(map[chan sseMsg]struct{}),
		indexHTML: indexHTML,
		jsGZ:      jsGZ,
		cssGZ:     cssGZ,
	}, nil
}

// Start binds an ephemeral localhost port (127.0.0.1:0) and starts serving the 3D Studio UI & API.
func (s *Server) Start() (string, error) {
	s.mu.Lock()
	if s.baseURL != "" && !s.closed {
		u := s.baseURL
		s.mu.Unlock()
		return u, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/robot3d.js", s.handleJS)
	mux.HandleFunc("/robot3d.css", s.handleCSS)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/events", s.handleEvents)
	mux.HandleFunc("/api/scene", s.handleSaveScene)
	mux.HandleFunc("/api/sensor", s.handleSensor)
	mux.HandleFunc("/api/camera", s.handleCamera)
	mux.HandleFunc("/api/spawn-part", s.handleSpawnPart)
	mux.HandleFunc("/api/open-scene-file", s.handleOpenSceneFile)
	mux.HandleFunc("/api/layout", s.handleLayout)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	s.ln = ln
	s.srv = srv
	s.closed = false
	s.baseURL = "http://" + ln.Addr().String()
	url := s.baseURL
	s.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
	return url, nil
}

// URL returns the active localhost URL if running, or empty string otherwise.
func (s *Server) URL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ""
	}
	return s.baseURL
}

// HasClients reports whether at least one 3D WebView / browser tab is currently connected to /api/events.
func (s *Server) HasClients() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients) > 0
}

// Close shuts down the localhost server and disconnects all SSE subscribers cleanly.
func (s *Server) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	srv := s.srv
	s.srv = nil
	s.ln = nil
	s.baseURL = ""
	for ch := range s.clients {
		delete(s.clients, ch)
		close(ch)
	}
	s.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
}

// PushBench broadcasts a live hardware state update to connected 3D views without blocking.
func (s *Server) PushBench(ev BenchEvent) {
	if !s.HasClients() {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.broadcast("bench", raw)
}

// PushProject notifies connected 3D views of workspace/diagram/scene.tsx changes.
func (s *Server) PushProject(snap StateSnapshot) {
	if !s.HasClients() {
		return
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return
	}
	s.broadcast("project", raw)
}

// PushClear resets live actuator state and pose inside connected 3D views.
func (s *Server) PushClear() {
	s.broadcast("clear", []byte("{}"))
}

// PushAction sends a named action ("reset", "autobuild") to connected 3D views.
func (s *Server) PushAction(action string) {
	raw, err := json.Marshal(map[string]string{"action": action})
	if err != nil {
		return
	}
	s.broadcast("action", raw)
}

func (s *Server) broadcast(event string, data []byte) {
	msg := sseMsg{event: event, data: data}
	s.mu.Lock()
	for ch := range s.clients {
		select {
		case ch <- msg:
		default:
			// Drop stale frame if a client lags so the MCU simulation never stalls.
		}
	}
	s.mu.Unlock()
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.indexHTML)
}

func (s *Server) handleJS(w http.ResponseWriter, r *http.Request) {
	s.serveGzipped(w, r, "application/javascript; charset=utf-8", s.jsGZ, &s.jsRaw)
}

func (s *Server) handleCSS(w http.ResponseWriter, r *http.Request) {
	s.serveGzipped(w, r, "text/css; charset=utf-8", s.cssGZ, &s.cssRaw)
}

func (s *Server) serveGzipped(w http.ResponseWriter, r *http.Request, contentType string, gzBytes []byte, rawCache *[]byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(gzBytes)
		return
	}
	s.mu.Lock()
	raw := *rawCache
	if len(raw) == 0 {
		if gr, err := gzip.NewReader(bytes.NewReader(gzBytes)); err == nil {
			if decoded, derr := io.ReadAll(gr); derr == nil {
				raw = decoded
				*rawCache = raw
			}
			_ = gr.Close()
		}
	}
	s.mu.Unlock()
	_, _ = w.Write(raw)
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	var snap StateSnapshot
	if s.host != nil {
		snap = s.host.Snapshot3D()
	}
	_ = json.NewEncoder(w).Encode(snap)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan sseMsg, 16)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.clients[ch] = struct{}{}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if _, exists := s.clients[ch]; exists {
			delete(s.clients, ch)
			close(ch)
		}
		s.mu.Unlock()
	}()

	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", msg.event, msg.data)
			flusher.Flush()
		}
	}
}

func (s *Server) handleSaveScene(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var scene SceneData
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&scene); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.host != nil {
		s.host.SaveScene3D(scene)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSensor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Updates []SensorUpdate `json:"updates"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.host != nil && len(body.Updates) > 0 {
		s.host.ApplySensors3D(body.Updates)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCamera(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	jpegBytes, err := io.ReadAll(io.LimitReader(r.Body, 128<<10))
	if err != nil || len(jpegBytes) == 0 {
		http.Error(w, "empty camera frame", http.StatusBadRequest)
		return
	}
	partID := r.URL.Query().Get("partId")
	var rgb [3]uint8
	if parts := strings.Split(r.URL.Query().Get("rgb"), ","); len(parts) == 3 {
		for i := 0; i < 3; i++ {
			if n, err := strconv.Atoi(strings.TrimSpace(parts[i])); err == nil && n >= 0 && n <= 255 {
				rgb[i] = uint8(n)
			}
		}
	}
	if s.host != nil {
		s.host.ApplyCameraFrame3D(partID, jpegBytes, rgb)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSpawnPart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Type string `json:"type"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var id string
	var parts []sim.PartDTO
	if s.host != nil {
		id, parts = s.host.SpawnBenchPart3D(body.Type)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":    id,
		"parts": parts,
	})
}

func (s *Server) handleOpenSceneFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.host != nil {
		s.host.OpenSceneFile3D()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLayout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.host != nil {
		s.host.Set3DLayoutMode(body.Mode)
	}
	w.WriteHeader(http.StatusNoContent)
}

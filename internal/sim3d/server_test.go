package sim3d

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liostech/lioside/internal/sim"
)

type mockHost struct {
	mu          sync.Mutex
	savedScene  SceneData
	sensors     []SensorUpdate
	camPart     string
	camBytes    []byte
	camRGB      [3]uint8
	spawnedType string
	openedScene bool
	layoutMode  string
	snap        StateSnapshot
}

func (m *mockHost) Snapshot3D() StateSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap
}
func (m *mockHost) SaveScene3D(scene SceneData) {
	m.mu.Lock()
	m.savedScene = scene
	m.mu.Unlock()
}
func (m *mockHost) ApplySensors3D(updates []SensorUpdate) {
	m.mu.Lock()
	m.sensors = append(m.sensors, updates...)
	m.mu.Unlock()
}
func (m *mockHost) ApplyCameraFrame3D(partID string, jpeg []byte, rgb [3]uint8) {
	m.mu.Lock()
	m.camPart = partID
	m.camBytes = append([]byte(nil), jpeg...)
	m.camRGB = rgb
	m.mu.Unlock()
}
func (m *mockHost) SpawnBenchPart3D(partType string) (string, []sim.PartDTO) {
	m.mu.Lock()
	m.spawnedType = partType
	m.mu.Unlock()
	return partType + "1", []sim.PartDTO{{ID: partType + "1", Type: partType}}
}
func (m *mockHost) OpenSceneFile3D() {
	m.mu.Lock()
	m.openedScene = true
	m.mu.Unlock()
}
func (m *mockHost) Set3DLayoutMode(mode string) {
	m.mu.Lock()
	m.layoutMode = mode
	m.mu.Unlock()
}

func TestServerAssetsAPIAndSSEBridge(t *testing.T) {
	host := &mockHost{
		snap: StateSnapshot{
			Board:     "esp32s3",
			Running:   true,
			SimTimeMs: 42.5,
			Parts:     []sim.PartDTO{{ID: "servo1", Type: "servo"}},
			Shown:     map[string]map[string]any{"servo1": {"angle": 90.0}},
		},
	}
	srv, err := NewServer(host)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	url, err := srv.Start()
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer srv.Close()

	// 1. Embedded HTML, JS, CSS (plain + gzip)
	for _, ep := range []struct {
		path string
		want string
	}{
		{"/", "Lioside 3D Studio"},
		{"/robot3d.css", ".r3d-panel"},
		{"/robot3d.js", "Robot3DPanel"},
	} {
		req, _ := http.NewRequest(http.MethodGet, url+ep.path, nil)
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s failed: %v", ep.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("GET %s status=%d len=%d", ep.path, resp.StatusCode, len(body))
		}
		if ep.path != "/robot3d.js" && !strings.Contains(string(body), ep.want) {
			t.Fatalf("GET %s missing %q", ep.path, ep.want)
		}
	}

	// 2. GET /api/state
	resp, err := http.Get(url + "/api/state")
	if err != nil {
		t.Fatalf("GET /api/state failed: %v", err)
	}
	var gotSnap StateSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&gotSnap); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	resp.Body.Close()
	if gotSnap.Board != "esp32s3" || !gotSnap.Running || len(gotSnap.Parts) != 1 {
		t.Fatalf("unexpected snapshot: %+v", gotSnap)
	}

	// 3. POST /api/scene, /api/sensor, /api/camera, /api/spawn-part, /api/open-scene-file, /api/layout
	postJSON := func(path string, payload any) *http.Response {
		b, _ := json.Marshal(payload)
		r, err := http.Post(url+path, "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatalf("POST %s failed: %v", path, err)
		}
		return r
	}

	r := postJSON("/api/scene", SceneData{Title: "Demo", Code: "export default function Scene(){}"})
	r.Body.Close()
	r = postJSON("/api/sensor", map[string]any{"updates": []SensorUpdate{{PartID: "hc1", Key: "cm", Value: 27.5}}})
	r.Body.Close()
	r, err = http.Post(url+"/api/camera?partId=cam1&rgb=255,10,20", "image/jpeg", bytes.NewReader([]byte{0xFF, 0xD8, 0xFF, 0xD9}))
	if err != nil {
		t.Fatalf("POST /api/camera failed: %v", err)
	}
	r.Body.Close()
	r = postJSON("/api/spawn-part", map[string]string{"type": "motor"})
	var spawnResp struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&spawnResp)
	r.Body.Close()
	r, _ = http.Post(url+"/api/open-scene-file", "application/json", nil)
	r.Body.Close()
	r = postJSON("/api/layout", map[string]string{"mode": "full"})
	r.Body.Close()

	if host.savedScene.Title != "Demo" || len(host.sensors) != 1 || host.sensors[0].Value != 27.5 {
		t.Fatalf("scene/sensor callbacks mismatch: scene=%+v sensors=%+v", host.savedScene, host.sensors)
	}
	if host.camPart != "cam1" || len(host.camBytes) != 4 || host.camRGB != [3]uint8{255, 10, 20} {
		t.Fatalf("camera callback mismatch: part=%q len=%d rgb=%v", host.camPart, len(host.camBytes), host.camRGB)
	}
	if spawnResp.ID != "motor1" || !host.openedScene || host.layoutMode != "full" {
		t.Fatalf("spawn/open/layout mismatch: id=%q opened=%v layout=%q", spawnResp.ID, host.openedScene, host.layoutMode)
	}

	// 4. SSE live stream (/api/events)
	esResp, err := http.Get(url + "/api/events")
	if err != nil {
		t.Fatalf("GET /api/events failed: %v", err)
	}
	defer esResp.Body.Close()

	deadline := time.Now().Add(2 * time.Second)
	for !srv.HasClients() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !srv.HasClients() {
		t.Fatalf("expected SSE client registered")
	}

	srv.PushBench(BenchEvent{
		Running:   true,
		SimTimeMs: 123.4,
		Shown:     map[string]map[string]any{"motor1": {"speed": 2.5}},
	})

	sc := bufio.NewScanner(esResp.Body)
	sawEvent := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "event: bench") {
			sawEvent = true
			break
		}
	}
	if !sawEvent {
		t.Fatalf("expected bench SSE event")
	}
}

package ide

import (
	"context"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/liostech/lioside/internal/sim"
	"github.com/liostech/lioside/internal/sim3d"
)

// Simulator viewport dimension modes (2D default = zero WebView/WebGL memory overhead).
const (
	SimView2D    = iota // Pure native 2D circuit workbench (default)
	SimViewSplit        // Side-by-side: 2D Circuit Bench (left) + Optional 3D Studio (right)
	SimView3D           // Full-area Optional 3D Studio
)

// sim3dHostAdapter implements sim3d.Host safely across HTTP handler goroutines and the UI thread.
type sim3dHostAdapter struct {
	app *App
}

func (h sim3dHostAdapter) Snapshot3D() sim3d.StateSnapshot {
	return h.app.buildSim3DSnapshot(true)
}

func (h sim3dHostAdapter) SaveScene3D(scene sim3d.SceneData) {
	a := h.app
	if a.Sim == nil {
		return
	}
	scCopy := scene
	a.Sim.mu.Lock()
	a.Sim.Scene3D = &scCopy
	a.Sim.mu.Unlock()

	if a.ProjectDir != "" && strings.TrimSpace(scene.Code) != "" {
		scenePath := filepath.Join(a.ProjectDir, "scene.tsx")
		_ = os.WriteFile(scenePath, []byte(scene.Code), 0o644)
	}
}

func (h sim3dHostAdapter) ApplySensors3D(updates []sim3d.SensorUpdate) {
	a := h.app
	if a.Sim == nil || a.Sim.Bench == nil {
		return
	}
	changed := false
	for _, u := range updates {
		if a.Sim.Bench.ApplySensor3D(u.PartID, u.Key, u.Value) {
			changed = true
		}
	}
	if changed && a.Win != nil {
		a.Win.Invalidate()
	}
}

func (h sim3dHostAdapter) ApplyCameraFrame3D(partID string, jpeg []byte, _ [3]uint8) {
	a := h.app
	if a.Sim == nil || a.Sim.Bench == nil {
		return
	}
	a.Sim.Bench.PushCameraFrame3D(partID, jpeg)
}

func (h sim3dHostAdapter) SpawnBenchPart3D(partType string) (string, []sim.PartDTO) {
	a := h.app
	var newID string
	var parts []sim.PartDTO
	a.updateUISync(context.Background(), func() {
		if a.Sim == nil || a.Sim.Bench == nil || a.Sim.Bench.Diagram == nil {
			return
		}
		if a.Sim.Running {
			a.PauseSimulation()
		}
		if inst, ok := a.Sim.Bench.Diagram.AddPart(partType); ok {
			newID = inst.ID
			a.Sim.Bench.MarkDirty()
			if a.ProjectDir != "" {
				_ = sim.SaveDiagram(a.ProjectDir, a.Sim.Bench.Diagram)
			}
		}
		snap := a.Sim.Bench.Snapshot3D(false)
		parts = snap.Parts
	})
	return newID, parts
}

func (h sim3dHostAdapter) OpenSceneFile3D() {
	a := h.app
	a.updateUI(func() {
		if a.ProjectDir == "" {
			a.queueToast("No Project Open", "Open or create a project to edit scene.tsx in the code editor.", false)
			return
		}
		scenePath := filepath.Join(a.ProjectDir, "scene.tsx")
		if _, err := os.Stat(scenePath); os.IsNotExist(err) {
			code := ""
			a.Sim.mu.Lock()
			if a.Sim.Scene3D != nil {
				code = a.Sim.Scene3D.Code
			}
			a.Sim.mu.Unlock()
			if strings.TrimSpace(code) == "" {
				code = defaultSceneTSXStarter
			}
			_ = os.WriteFile(scenePath, []byte(code), 0o644)
			a.ReloadWorkspace()
		}
		a.OpenFile(scenePath)
		if a.Sim.Layout == SimLayoutFull {
			a.SetSimLayout(SimLayoutSide)
		}
	})
}

func (h sim3dHostAdapter) Set3DLayoutMode(mode string) {
	a := h.app
	a.updateUI(func() {
		switch strings.ToLower(strings.TrimSpace(mode)) {
		case "2d", "off", "close":
			a.SetSimViewMode(SimView2D)
		case "split":
			a.SetSimViewMode(SimViewSplit)
		case "full", "3d":
			a.SetSimViewMode(SimView3D)
		}
	})
}

const defaultSceneTSXStarter = `// Lioside Optional 3D Studio Scene (scene.tsx)
// Edit and save this file to hot-reload your 3D robotics world!
import { World, Floor, Box, Rover, useHardware } from "lioslab/3d";

export default function Scene() {
  const hw = useHardware();
  return (
    <World title="Lioside 3D Sandbox">
      <Floor size={300} grid />
      <Box position={[0, 12, -70]} size={[40, 24, 16]} color="#f59e0b" />
      <Rover leftMotor="motor1" rightMotor="motor2" sonar="hc1" />
    </World>
  );
}
`

// SetSimViewMode switches between 2D (default), 2D+3D split, and full 3D Studio.
// Switching back to SimView2D destroys the optional WebView & HTTP bridge immediately so RAM returns to baseline.
func (a *App) SetSimViewMode(mode int) {
	if a.Sim == nil {
		return
	}
	if mode != SimView2D && mode != SimViewSplit && mode != SimView3D {
		mode = SimView2D
	}
	if mode == SimView2D {
		a.Sim.ViewMode = SimView2D
		a.CloseSim3D()
		return
	}

	a.Sim.ViewMode = mode
	if err := a.ensureSim3DStarted(); err != nil {
		a.Sim.View3DError = err.Error()
		a.queueToast("3D Studio Warning", err.Error(), true)
	}
}

// ToggleSim3D opens the optional 3D Studio in split mode if closed, or closes it back to 2D.
func (a *App) ToggleSim3D() {
	if a.Sim == nil {
		return
	}
	a.OpenSimulator()
	if a.Sim.ViewMode == SimView2D {
		a.SetSimViewMode(SimViewSplit)
	} else {
		a.SetSimViewMode(SimView2D)
	}
}

// OpenSim3DInBrowser launches the optional 3D Studio in the system default browser synced with Lioside's native MCU.
func (a *App) OpenSim3DInBrowser() {
	if a.Sim == nil {
		return
	}
	url, err := a.ensureSim3DServerOnly()
	if err != nil {
		a.queueToast("3D Server Error", err.Error(), true)
		return
	}
	openExternalURL(url)
	a.queueToast("3D Studio Opened in Browser", url+" (live-synced with native MCU)", false)
}

func (a *App) ensureSim3DServerOnly() (string, error) {
	a.loadProjectScene3DFromDisk()
	if a.Sim.View3DServer == nil {
		srv, err := sim3d.NewServer(sim3dHostAdapter{app: a})
		if err != nil {
			return "", err
		}
		a.Sim.View3DServer = srv
	}
	url, err := a.Sim.View3DServer.Start()
	if err != nil {
		return "", err
	}
	a.Sim.View3DURL = url
	return url, nil
}

func (a *App) ensureSim3DStarted() error {
	url, err := a.ensureSim3DServerOnly()
	if err != nil {
		return err
	}
	a.Sim.View3DError = ""

	if a.Sim.View3DWebView != nil && !a.Sim.View3DWebView.IsDestroyed() {
		return nil
	}
	if a.Win == nil || !mygo.WebViewAvailable() {
		return nil
	}
	wv, err := a.Win.NewWebView(mygo.WebViewOptions{
		URL:             url,
		BackgroundColor: "#161920",
	})
	if err != nil {
		a.Sim.View3DError = err.Error()
		return err
	}
	a.Sim.View3DWebView = wv
	return nil
}

// CloseSim3D tears down the optional 3D WebView and localhost SSE bridge to reclaim memory immediately.
func (a *App) CloseSim3D() {
	if a.Sim == nil {
		return
	}
	if a.Sim.View3DWebView != nil {
		wv := a.Sim.View3DWebView
		a.Sim.View3DWebView = nil
		if !wv.IsDestroyed() {
			wv.Destroy()
		}
	}
	if a.Sim.View3DServer != nil {
		srv := a.Sim.View3DServer
		a.Sim.View3DServer = nil
		srv.Close()
	}
	a.Sim.View3DURL = ""
	a.Sim.View3DError = ""
	go debug.FreeOSMemory()
}

func (a *App) loadProjectScene3DFromDisk() {
	if a.Sim == nil || a.ProjectDir == "" {
		return
	}
	scenePath := filepath.Join(a.ProjectDir, "scene.tsx")
	data, err := os.ReadFile(scenePath)
	if err != nil || len(data) == 0 {
		return
	}
	code := string(data)
	a.Sim.mu.Lock()
	if a.Sim.Scene3D == nil {
		a.Sim.Scene3D = &sim3d.SceneData{Title: a.ProjectName, Code: code}
	} else {
		a.Sim.Scene3D.Code = code
	}
	a.Sim.mu.Unlock()
}

func (a *App) buildSim3DSnapshot(includePixels bool) sim3d.StateSnapshot {
	snap := sim3d.StateSnapshot{
		Running:   a.Sim != nil && a.Sim.Running,
		SimTimeMs: 0,
	}
	if a.Sim == nil {
		return snap
	}
	snap.SimTimeMs = a.Sim.virtualTimeUs() / 1000.0
	a.Sim.mu.Lock()
	if a.Sim.Scene3D != nil {
		sc := *a.Sim.Scene3D
		snap.Scene = &sc
	}
	a.Sim.mu.Unlock()

	if a.Sim.Bench != nil {
		live := a.Sim.Bench.Snapshot3D(includePixels)
		snap.Board = live.Board
		snap.Parts = live.Parts
		snap.Shown = live.Shown
		snap.Pixels = live.Pixels
	}
	for _, tab := range a.Tabs {
		if tab != nil && tab.Path == a.ActiveTab && tab.Editor != nil && tab.Editor.Buffer != nil {
			txt := tab.Editor.Buffer.String()
			if len(txt) > 2048 {
				txt = txt[:2048]
			}
			snap.SketchExcerpt = txt
			break
		}
	}
	return snap
}

func (a *App) pushSim3DBenchTick(simTimeMs float64, includePixels bool) {
	if a.Sim == nil || a.Sim.View3DServer == nil || !a.Sim.View3DServer.HasClients() || a.Sim.Bench == nil {
		return
	}
	live := a.Sim.Bench.Snapshot3D(includePixels)
	a.Sim.View3DServer.PushBench(sim3d.BenchEvent{
		Shown:     live.Shown,
		Pixels:    live.Pixels,
		Running:   a.Sim.Running,
		SimTimeMs: simTimeMs,
	})
}

func (a *App) notifySim3DProjectChanged() {
	if a.Sim == nil || a.Sim.View3DServer == nil || !a.Sim.View3DServer.HasClients() {
		return
	}
	a.loadProjectScene3DFromDisk()
	a.Sim.View3DServer.PushProject(a.buildSim3DSnapshot(false))
}

func (a *App) notifySim3DClear() {
	if a.Sim == nil || a.Sim.View3DServer == nil || !a.Sim.View3DServer.HasClients() {
		return
	}
	a.Sim.View3DServer.PushClear()
}

// renderSim3DPane renders the optional embedded 3D Studio WebView (or browser fallback card when WebView is unavailable).
func (a *App) renderSim3DPane(c *ui.Context) {
	if a.Sim.View3DWebView != nil && !a.Sim.View3DWebView.IsDestroyed() {
		ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).
			Background(ui.RGB(22, 25, 32)).
			Children(func() {
				ui.WebView(c, a.Sim.View3DWebView).Grow(1).FillWidth().MinHeight(0)
			})
		return
	}

	// Graceful fallback (minimal Linux without WebKitGTK, or headless unit tests)
	ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).
		Background(ui.RGB(22, 25, 32)).
		AlignItems(ui.Center).Justify(ui.Center).Padding(24).Gap(10).
		Children(func() {
			ui.Text(c, "Optional 3D Studio").FontSize(14).FontWeight(600).TextColor(Colors.Text)
			msg := "Inline native WebView is unavailable on this platform. You can open the live-synced 3D Studio in your browser."
			if a.Sim.View3DError != "" {
				msg = a.Sim.View3DError
			}
			ui.Text(c, msg).FontSize(11.5).TextColor(Colors.TextMuted)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if a.Sim.View3DURL != "" {
					if accentPill(c, "Open 3D in Browser ↗", Colors.Accent, ui.RGB(20, 24, 30), false).Padding(0, 14).Clicked() {
						a.OpenSim3DInBrowser()
					}
				}
				if zedGhostBtn(c, nil, "Back to 2D", false).Clicked() {
					a.SetSimViewMode(SimView2D)
				}
			})
		})
}

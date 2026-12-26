package ide

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/liostech/lioside/internal/lang"
	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/sim"
)

const (
	workspaceWatchInterval = 600 * time.Millisecond
	workspaceWatchMaxFiles = 4000
)

type fileStamp struct {
	modNano int64
	size    int64
	isDir   bool
}

// workspaceWatcher monitors the active project directory using pure Go (CGO_ENABLED=0)
// so changes made by AI agents, external editors, or humans immediately reflect in the
// File Manager, open editor tabs, platformio.ini config, and the Lioslab 2D simulator.
type workspaceWatcher struct {
	mu      sync.Mutex
	root    string
	stopCh  chan struct{}
	wakeCh  chan struct{}
	stopped bool
}

func skipWatchDir(name string) bool {
	switch name {
	case ".pio", ".git", "node_modules", ".cache", "target", "dist", "build", ".venv", "__pycache__", ".idea", ".vscode":
		return true
	}
	return false
}

func snapshotWorkspace(root string) map[string]fileStamp {
	snap := make(map[string]fileStamp, 64)
	if root == "" {
		return snap
	}
	count := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == root {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipWatchDir(name) {
				return filepath.SkipDir
			}
		}
		count++
		if count > workspaceWatchMaxFiles {
			return fs.SkipAll
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		snap[filepath.ToSlash(rel)] = fileStamp{
			modNano: info.ModTime().UnixNano(),
			size:    info.Size(),
			isDir:   d.IsDir(),
		}
		return nil
	})
	return snap
}

type watchDiff struct {
	treeChanged    bool
	iniChanged     bool
	diagramChanged bool
	changedFiles   []string // absolute clean paths of modified or created files
}

func diffSnapshots(root string, prev, cur map[string]fileStamp) watchDiff {
	var diff watchDiff
	for rel, curSt := range cur {
		prevSt, existed := prev[rel]
		if !existed {
			diff.treeChanged = true
			if !curSt.isDir {
				abs := filepath.Join(root, filepath.FromSlash(rel))
				diff.changedFiles = append(diff.changedFiles, abs)
				switch strings.ToLower(rel) {
				case "platformio.ini":
					diff.iniChanged = true
				case "lioslab.json":
					diff.diagramChanged = true
				}
			}
			continue
		}
		if prevSt.isDir != curSt.isDir {
			diff.treeChanged = true
		}
		if !curSt.isDir && (prevSt.modNano != curSt.modNano || prevSt.size != curSt.size) {
			abs := filepath.Join(root, filepath.FromSlash(rel))
			diff.changedFiles = append(diff.changedFiles, abs)
			switch strings.ToLower(rel) {
			case "platformio.ini":
				diff.iniChanged = true
			case "lioslab.json":
				diff.diagramChanged = true
			}
		}
	}
	if !diff.treeChanged {
		for rel := range prev {
			if _, stillThere := cur[rel]; !stillThere {
				diff.treeChanged = true
				switch strings.ToLower(rel) {
				case "platformio.ini":
					diff.iniChanged = true
				case "lioslab.json":
					diff.diagramChanged = true
				}
			}
		}
	}
	return diff
}

func (a *App) startWorkspaceWatcher(dir string) {
	a.stopWorkspaceWatcher()
	if dir == "" {
		return
	}
	clean := filepath.Clean(dir)
	w := &workspaceWatcher{
		root:   clean,
		stopCh: make(chan struct{}),
		wakeCh: make(chan struct{}, 1),
	}
	a.watcher = w

	go func() {
		prev := snapshotWorkspace(clean)
		ticker := time.NewTicker(workspaceWatchInterval)
		defer ticker.Stop()

		for {
			select {
			case <-w.stopCh:
				return
			case <-w.wakeCh:
			case <-ticker.C:
			}
			cur := snapshotWorkspace(clean)
			diff := diffSnapshots(clean, prev, cur)
			prev = cur
			if !diff.treeChanged && !diff.iniChanged && !diff.diagramChanged && len(diff.changedFiles) == 0 {
				continue
			}
			a.applyWorkspaceChanges(clean, diff)
		}
	}()
}

func (a *App) stopWorkspaceWatcher() {
	if a.watcher == nil {
		return
	}
	w := a.watcher
	w.mu.Lock()
	if !w.stopped {
		w.stopped = true
		close(w.stopCh)
	}
	w.mu.Unlock()
	a.watcher = nil
}

// triggerWorkspaceScan nudges the active workspace watcher to scan immediately (e.g. after an AI tool write).
func (a *App) triggerWorkspaceScan() {
	w := a.watcher
	if w == nil {
		return
	}
	select {
	case w.wakeCh <- struct{}{}:
	default:
	}
}

func (a *App) applyWorkspaceChanges(watchedRoot string, diff watchDiff) {
	// Pre-read changed files & tree off the UI thread so the UI frame never blocks on disk I/O.
	var scannedFiles []*pio.FileNode
	var scannedSuites []string
	if diff.treeChanged {
		scannedFiles, _ = pio.ScanWorkspaceFiles(watchedRoot)
		scannedSuites = pio.DiscoverTestSuites(watchedRoot)
	}

	fileContents := make(map[string]string, len(diff.changedFiles))
	for _, abs := range diff.changedFiles {
		clean := filepath.Clean(abs)
		if info, err := os.Stat(clean); err == nil && !info.IsDir() && info.Size() <= 2*1024*1024 {
			if raw, err := os.ReadFile(clean); err == nil {
				fileContents[clean] = string(raw)
			}
		}
	}

	var parsedDiagram *sim.Diagram
	var diagramJSON []byte
	if diff.diagramChanged {
		dPath := sim.DiagramPath(watchedRoot)
		if raw, err := os.ReadFile(dPath); err == nil {
			var d sim.Diagram
			if json.Unmarshal(raw, &d) == nil && d.Board != "" {
				parsedDiagram = &d
				diagramJSON, _ = json.Marshal(&d)
			}
		}
	}

	a.updateUI(func() {
		if filepath.Clean(a.ProjectDir) != watchedRoot {
			return
		}

		// 1. Update File Manager tree & test suites
		if diff.treeChanged {
			a.Files = scannedFiles
			a.TestSuites = scannedSuites
		}

		// 2. Reload platformio.ini configuration if modified externally
		if diff.iniChanged {
			a.ReloadWorkspace()
		}

		// 3. Hot-reload lioslab.json into the 2D Simulator Workbench if changed on disk
		if parsedDiagram != nil {
			a.hotReloadSimDiagram(parsedDiagram, diagramJSON)
			a.notifySim3DProjectChanged()
		}

		// 3b. Hot-reload scene.tsx into the Optional 3D Studio if modified in editor or by AI
		scenePath := filepath.Clean(filepath.Join(watchedRoot, "scene.tsx"))
		if _, sceneChanged := fileContents[scenePath]; sceneChanged {
			a.notifySim3DProjectChanged()
		}

		// 4. Refresh open editor tabs that changed on disk
		for _, tab := range a.Tabs {
			if tab == nil || tab.Editor == nil || tab.Editor.Buffer == nil {
				continue
			}
			newText, ok := fileContents[filepath.Clean(tab.Path)]
			if !ok {
				continue
			}
			curBuf := tab.Editor.Buffer.String()
			if curBuf == newText {
				// Already matches buffer (e.g. saved from inside lioside)
				if tab.Original != nil && tab.Original.String() != newText {
					tab.Original.Reset(newText)
				}
				tab.Editor.Buffer.MarkSaved()
				continue
			}

			if !tab.Editor.Buffer.Modified() {
				pos := tab.Editor.CursorPos()
				tab.Editor.Buffer.Reset(newText)
				tab.Editor.Buffer.MarkSaved()
				if tab.Original != nil {
					tab.Original.Reset(newText)
				}
				lc := tab.Editor.Buffer.LineCount()
				if pos.Line >= lc {
					pos.Line = max(0, lc-1)
				}
				lineLen := len(tab.Editor.Buffer.Line(pos.Line))
				if pos.Col > lineLen {
					pos.Col = lineLen
				}
				tab.Editor.GoTo(pos)
				a.runBufferDiagnostics(tab)
				if lang.IsCCPP(tab.Path) && a.LSP != nil && a.LSP.Ready() {
					a.LSP.DidChange(tab.Path, int(tab.Editor.Buffer.Version()), newText)
					a.LSP.DidSave(tab.Path, newText)
				}
				tab.LastSyncedVer = tab.Editor.Buffer.Version()
			} else {
				// User has unsaved local edits: keep their edits safe and update diff base
				if tab.Original != nil && tab.Original.String() != newText {
					tab.Original.Reset(newText)
					a.queueToast("File Changed on Disk", tab.RelPath+" updated externally (unsaved edits preserved).", false)
				}
			}
		}
	})
}

// hotReloadSimDiagram applies an updated lioslab.json to the live simulator bench without
// clobbering running simulations when the board type is unchanged.
func (a *App) hotReloadSimDiagram(incoming *sim.Diagram, incomingCanonical []byte) {
	if a.Sim == nil || incoming == nil {
		return
	}
	if a.Sim.Bench == nil || a.Sim.Bench.Diagram == nil {
		a.SyncSimDiagramForWorkspace()
		return
	}

	// Skip redundant reload if the bench's current diagram already matches disk (e.g. saved by UI/MCP).
	var sameContent, sameBoard bool
	a.Sim.Bench.WithReadLock(func() {
		if curBytes, err := json.Marshal(a.Sim.Bench.Diagram); err == nil && bytes.Equal(curBytes, incomingCanonical) {
			sameContent = true
			return
		}
		sameBoard = a.Sim.Bench.Diagram.Board == incoming.Board
	})
	if sameContent {
		return
	}

	if !sameBoard {
		a.SyncSimDiagramForWorkspace()
		return
	}

	// Normalize board ID, part types, default sensor values, and wire terminal aliases from external/AI edits
	bd := sim.BoardByID(incoming.Board)
	if bd != nil && bd.ID != "" {
		incoming.Board = bd.ID
	}
	for _, p := range incoming.Parts {
		if spec, ok := sim.PartSpecByType(p.Type); ok {
			p.Type = spec.Type
		}
		if p.Type == "potentiometer" && p.Value == 0 {
			p.Value = 50
		}
		if p.Type == "hc-sr04" && p.Value == 0 {
			p.Value = 45
		}
		if (p.Type == "dht22" || p.Type == "bme280") && p.Value == 0 {
			p.Value = 25
		}
	}
	for i := range incoming.Wires {
		if nf, err := incoming.NormalizeTerminal(bd, incoming.Wires[i].From); err == nil && nf != "" {
			incoming.Wires[i].From = nf
		}
		if nt, err := incoming.NormalizeTerminal(bd, incoming.Wires[i].To); err == nil && nt != "" {
			incoming.Wires[i].To = nt
		}
	}

	a.Sim.Bench.WithReadLock(func() {
		a.Sim.Bench.Diagram = incoming
	})
	a.Sim.wireCacheKey = ""
	a.Sim.cachedWires = nil
	a.Sim.staticCanvasKey = ""
	a.Sim.staticCanvas = nil
	a.Sim.Bench.MarkDirty()
	a.invalidateUI()
}

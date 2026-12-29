package lioslab

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/liostech/lioside/internal/sim"
)

// CollectProjectFiles gathers source files (platformio.ini, src/*, include/*, scene.tsx) from a Lioside workspace.
func CollectProjectFiles(projectDir string) (files map[string]string, sceneTsx string) {
	files = make(map[string]string)
	if strings.TrimSpace(projectDir) == "" {
		return files, ""
	}
	readCap := func(path string, maxBytes int64) (string, bool) {
		st, err := os.Stat(path)
		if err != nil || st.IsDir() || st.Size() > maxBytes {
			return "", false
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", false
		}
		return string(b), true
	}

	if txt, ok := readCap(filepath.Join(projectDir, "platformio.ini"), 64*1024); ok {
		files["platformio.ini"] = txt
	}
	if txt, ok := readCap(filepath.Join(projectDir, "scene.tsx"), 128*1024); ok {
		sceneTsx = txt
	}
	for _, sub := range []string{"src", "include"} {
		dir := filepath.Join(projectDir, sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			switch ext {
			case ".c", ".cpp", ".cc", ".h", ".hpp", ".ino", ".py", ".txt", ".json":
			default:
				continue
			}
			if txt, ok := readCap(filepath.Join(dir, e.Name()), 256*1024); ok {
				files[sub+"/"+e.Name()] = txt
			}
		}
	}
	return files, sceneTsx
}

// BuildSharePayload constructs a Lioslab web-compatible /api/share payload from the active Lioside workspace.
func BuildSharePayload(projectDir string, diag *sim.Diagram, sceneOverride string) map[string]any {
	files, sceneTsx := CollectProjectFiles(projectDir)
	if strings.TrimSpace(sceneOverride) != "" {
		sceneTsx = sceneOverride
	}
	proj := diagramToLioslabProject(diag)
	if strings.TrimSpace(sceneTsx) != "" {
		proj["robot"] = map[string]any{
			"code": sceneTsx,
		}
	}
	fileList := make([]map[string]string, 0, len(files))
	for name, text := range files {
		fileList = append(fileList, map[string]string{
			"name": name,
			"text": text,
		})
	}
	return map[string]any{
		"project":   proj,
		"files":     fileList,
		"framework": "platformio",
	}
}

// BuildMarketPayload constructs an Auto-Verify-compatible McuMarketPayload for store.lioslab.dev.
func BuildMarketPayload(projectDir string, diag *sim.Diagram, sceneOverride string) (kind string, payload map[string]any) {
	files, sceneTsx := CollectProjectFiles(projectDir)
	if strings.TrimSpace(sceneOverride) != "" {
		sceneTsx = sceneOverride
	}
	proj := diagramToLioslabProject(diag)
	kind = "mcu"
	if strings.TrimSpace(sceneTsx) != "" {
		kind = "robot3d"
		proj["robot"] = map[string]any{
			"code": sceneTsx,
		}
	}
	payload = map[string]any{
		"format":    "lioslab-mcu",
		"project":   proj,
		"files":     files,
		"framework": "platformio",
	}
	if strings.TrimSpace(sceneTsx) != "" {
		payload["sceneTsx"] = sceneTsx
	}
	return kind, payload
}

// MaterializeStoreProject writes a store listing's firmware, diagram, and optional scene.tsx into destDir.
func MaterializeStoreProject(destDir string, detail StoreItemDetail) error {
	if err := os.MkdirAll(filepath.Join(destDir, "src"), 0o755); err != nil {
		return err
	}
	payload := detail.Payload
	if payload == nil {
		return fmt.Errorf("this listing has no unlocked source payload (purchase or open on %s)", detail.URL)
	}

	// 1. Write source files
	if rawFiles, ok := payload["files"].(map[string]any); ok {
		for rel, v := range rawFiles {
			content, ok := v.(string)
			if !ok {
				continue
			}
			cleanRel := filepath.Clean(filepath.FromSlash(strings.TrimLeft(rel, "/")))
			if strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(cleanRel) {
				continue
			}
			// Place bare .ino/.cpp/.c/.h files into src/ for PlatformIO structure.
			if !strings.Contains(cleanRel, string(os.PathSeparator)) && cleanRel != "platformio.ini" && cleanRel != "scene.tsx" {
				cleanRel = filepath.Join("src", cleanRel)
			}
			out := filepath.Join(destDir, cleanRel)
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(out, []byte(content), 0o644); err != nil {
				return err
			}
		}
	}

	// 2. Write scene.tsx if present
	if sc, ok := payload["sceneTsx"].(string); ok && strings.TrimSpace(sc) != "" {
		_ = os.WriteFile(filepath.Join(destDir, "scene.tsx"), []byte(sc), 0o644)
	}

	// 3. Write lioslab.json diagram from payload.project
	boardID := "esp32s3"
	if rawProj, ok := payload["project"].(map[string]any); ok {
		if b, ok := rawProj["board"].(string); ok && b != "" {
			boardID = b
		}
		if bBytes, err := json.MarshalIndent(rawProj, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(destDir, "lioslab.json"), bBytes, 0o644)
		}
	}

	// 4. Ensure platformio.ini exists if the store listing came from Arduino web format
	iniPath := filepath.Join(destDir, "platformio.ini")
	if _, err := os.Stat(iniPath); os.IsNotExist(err) {
		ini := defaultPlatformIOINIForBoard(boardID)
		_ = os.WriteFile(iniPath, []byte(ini), 0o644)
	}
	return nil
}

func diagramToLioslabProject(d *sim.Diagram) map[string]any {
	board := "esp32s3"
	parts := []map[string]any{}
	wires := []map[string]any{}
	if d != nil {
		if d.Board != "" {
			board = d.Board
		}
		for _, p := range d.Parts {
			m := map[string]any{
				"id":   p.ID,
				"type": p.Type,
				"x":    p.X,
				"y":    p.Y,
			}
			if p.Rotate != 0 {
				m["rotate"] = p.Rotate
			}
			if len(p.Props) > 0 {
				m["props"] = p.Props
			}
			parts = append(parts, m)
		}
		for _, w := range d.Wires {
			wm := map[string]any{
				"from": w.From,
				"to":   w.To,
			}
			if w.Color != "" {
				wm["color"] = w.Color
			}
			wires = append(wires, wm)
		}
	}
	return map[string]any{
		"version": 1,
		"board":   board,
		"parts":   parts,
		"wires":   wires,
	}
}

func defaultPlatformIOINIForBoard(boardID string) string {
	switch strings.ToLower(strings.TrimSpace(boardID)) {
	case "uno", "nano":
		return "[env:uno]\nplatform = atmelavr\nboard = uno\nframework = arduino\nmonitor_speed = 115200\n"
	case "mega":
		return "[env:megaatmega2560]\nplatform = atmelavr\nboard = megaatmega2560\nframework = arduino\nmonitor_speed = 115200\n"
	case "esp32", "esp32cyd", "esp32cam":
		return "[env:esp32dev]\nplatform = espressif32\nboard = esp32dev\nframework = arduino\nmonitor_speed = 115200\n"
	case "pico":
		return "[env:pico]\nplatform = raspberrypi\nboard = pico\nframework = arduino\nmonitor_speed = 115200\n"
	default:
		return "[env:esp32-s3-devkitc-1]\nplatform = espressif32\nboard = esp32-s3-devkitc-1\nframework = arduino\nmonitor_speed = 115200\n"
	}
}

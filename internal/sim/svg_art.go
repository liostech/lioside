package sim

import (
	"regexp"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

var (
	svgCacheMu  sync.RWMutex
	svgCache    = map[string]*ui.SVG{}
	reSVGImage  = regexp.MustCompile(`<image\b([^>]*?)\s*/?>`)
	reSVGImgEnd = regexp.MustCompile(`</image>`)
)

func parseAndCacheSVG(key, raw string) *ui.SVG {
	svgCacheMu.RLock()
	if s, ok := svgCache[key]; ok {
		svgCacheMu.RUnlock()
		return s
	}
	svgCacheMu.RUnlock()

	if strings.TrimSpace(raw) == "" {
		return nil
	}
	// Replace dynamic <image> screen slots (used by web DOM for OLED/TFT/NeoMatrix canvases)
	// with crisp dark screen <rect>s; live framebuffers render directly via MyGo ui.Bitmap overlays.
	if strings.Contains(raw, "<image") {
		raw = reSVGImgEnd.ReplaceAllString(raw, "")
		raw = reSVGImage.ReplaceAllString(raw, `<rect$1 fill="#0c0f16"/>`)
	}
	parsed, err := ui.ParseSVG([]byte(raw))
	if err != nil {
		return nil
	}

	svgCacheMu.Lock()
	svgCache[key] = parsed
	svgCacheMu.Unlock()
	return parsed
}

// BoardSVG returns the exact official Lioslab vector SVG for board b, parsed once and GPU-cached.
func BoardSVG(b *BoardDef) *ui.SVG {
	if b == nil {
		return nil
	}
	return parseAndCacheSVG("board:"+b.ID, b.SVG)
}

// PartSVG returns the exact official Lioslab vector SVG for component type, parsed once and GPU-cached.
func PartSVG(partType, colorProp string) *ui.SVG {
	spec, ok := PartSpecByType(partType)
	if !ok {
		return nil
	}
	key := "part:" + spec.Type
	raw := spec.SVG
	if spec.Type == "led" && strings.TrimSpace(colorProp) != "" {
		// Tint Lioslab's LED SVG dome color dynamically when the user picks a different LED color
		hex := ledHexForProp(colorProp)
		key += ":" + hex
		raw = strings.ReplaceAll(raw, "#ef4444", hex)
		raw = strings.ReplaceAll(raw, "#dc2626", hex)
	}
	return parseAndCacheSVG(key, raw)
}

func ledHexForProp(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "red":
		return "#ef4444"
	case "blue":
		return "#61afef"
	case "yellow", "amber":
		return "#f6e59b"
	case "white":
		return "#f0f4f8"
	default:
		return "#22c55e"
	}
}

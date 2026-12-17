package sim

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

// PartLayerSpec holds the split static SVG body and animated moving SVG element (rotor, horn, shaft, knob)
// extracted from the official Lioslab SVG so MyGo's GPU Painter.Transform can rotate/slide it natively at 60/120 FPS!
type PartLayerSpec struct {
	BaseSVG    *ui.SVG
	MovingSVG  *ui.SVG
	PivotX     float32
	PivotY     float32
	MovingRect [4]float32 // relative [dx, dy, w, h] in part coordinates (zero means full part rect)
}

var (
	svgCacheMu   sync.RWMutex
	svgCache     = map[string]*ui.SVG{}
	layerCacheMu sync.RWMutex
	layerCache   = map[string]*PartLayerSpec{}
	reSVGImage   = regexp.MustCompile(`<image\b([^>]*?)\s*/?>`)
	reSVGImgEnd  = regexp.MustCompile(`</image>`)
	reMotorRotor = regexp.MustCompile(`<g transform="translate\(15 18\)"><g id="rotor">.*?</g></g>`)
	reServoHorn  = regexp.MustCompile(`<g transform="translate\(71 0\)"><g id="horn">.*?</g></g>`)
	reStepShaft  = regexp.MustCompile(`<g id="shaft">.*?</g>`)
	reA4988Shaft = regexp.MustCompile(`<g transform="translate\(127 50\)"><g id="shaft">.*?</g></g>`)
	rePotMark    = regexp.MustCompile(`<path[^>]*id="mark"[^>]*/>`)
	reSwitchKnob = regexp.MustCompile(`<g transform="translate\(10 6\.4\) scale\(0\.5\)">.*?</g>`)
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

// PartAnimatedLayers splits an official Lioslab SVG into a static base layer and its moving vector layer
// (motor rotor, servo horn, stepper/A4988 shaft, potentiometer mark, slide-switch knob) for native GPU animation.
func PartAnimatedLayers(partType string) *PartLayerSpec {
	layerCacheMu.RLock()
	if spec, ok := layerCache[partType]; ok {
		layerCacheMu.RUnlock()
		return spec
	}
	layerCacheMu.RUnlock()

	ps, ok := PartSpecByType(partType)
	if !ok || ps.SVG == "" {
		return nil
	}

	var layer *PartLayerSpec
	wrap := func(vbX, vbY, vbW, vbH float32, inner string) string {
		return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="%.0f %.0f %.0f %.0f">%s</svg>`,
			vbW, vbH, vbX, vbY, vbW, vbH, inner)
	}

	switch ps.Type {
	case "motor":
		if m := reMotorRotor.FindString(ps.SVG); m != "" {
			baseRaw := reMotorRotor.ReplaceAllString(ps.SVG, "")
			movingRaw := wrap(0, 0, ps.Width, ps.Height, m+`<circle cx="40" cy="40" r="4" fill="#33373c"/>`)
			layer = &PartLayerSpec{
				BaseSVG:   parseAndCacheSVG("layer:base:motor", baseRaw),
				MovingSVG: parseAndCacheSVG("layer:moving:motor", movingRaw),
				PivotX:    40,
				PivotY:    40,
			}
		}
	case "servo":
		if m := reServoHorn.FindString(ps.SVG); m != "" {
			baseRaw := reServoHorn.ReplaceAllString(ps.SVG, "")
			// Servo horn extends above y=0 (to y=-20); pad viewBox vertically so full 360° horn never clips
			movingRaw := wrap(0, -26, ps.Width, ps.Height+52, m+`<circle cx="125" cy="30" r="3.5" fill="#9aa0a6"/>`)
			layer = &PartLayerSpec{
				BaseSVG:    parseAndCacheSVG("layer:base:servo", baseRaw),
				MovingSVG:  parseAndCacheSVG("layer:moving:servo", movingRaw),
				PivotX:     125,
				PivotY:     30,
				MovingRect: [4]float32{0, -26, ps.Width, ps.Height + 52},
			}
		}
	case "stepper":
		if m := reStepShaft.FindString(ps.SVG); m != "" {
			baseRaw := reStepShaft.ReplaceAllString(ps.SVG, "")
			movingRaw := wrap(0, 0, ps.Width, ps.Height, `<g transform="translate(224 55)">`+m+`<circle cx="45" cy="28" r="9.8" fill="#d9b24a"/></g>`)
			layer = &PartLayerSpec{
				BaseSVG:   parseAndCacheSVG("layer:base:stepper", baseRaw),
				MovingSVG: parseAndCacheSVG("layer:moving:stepper", movingRaw),
				PivotX:    269,
				PivotY:    83,
			}
		}
	case "a4988":
		if m := reA4988Shaft.FindString(ps.SVG); m != "" {
			baseRaw := reA4988Shaft.ReplaceAllString(ps.SVG, "")
			movingRaw := wrap(0, 0, ps.Width, ps.Height, m+`<circle cx="177" cy="85" r="9.8" fill="#8d949b"/>`)
			layer = &PartLayerSpec{
				BaseSVG:   parseAndCacheSVG("layer:base:a4988", baseRaw),
				MovingSVG: parseAndCacheSVG("layer:moving:a4988", movingRaw),
				PivotX:    177,
				PivotY:    85,
			}
		}
	case "potentiometer":
		if m := rePotMark.FindString(ps.SVG); m != "" {
			baseRaw := rePotMark.ReplaceAllString(ps.SVG, "")
			movingRaw := wrap(0, 0, ps.Width, ps.Height, m)
			layer = &PartLayerSpec{
				BaseSVG:   parseAndCacheSVG("layer:base:potentiometer", baseRaw),
				MovingSVG: parseAndCacheSVG("layer:moving:potentiometer", movingRaw),
				PivotX:    20,
				PivotY:    20,
			}
		}
	case "slide-switch":
		if m := reSwitchKnob.FindString(ps.SVG); m != "" {
			baseRaw := reSwitchKnob.ReplaceAllString(ps.SVG, "")
			movingRaw := wrap(0, 0, ps.Width, ps.Height, m)
			layer = &PartLayerSpec{
				BaseSVG:   parseAndCacheSVG("layer:base:slide-switch", baseRaw),
				MovingSVG: parseAndCacheSVG("layer:moving:slide-switch", movingRaw),
				PivotX:    20,
				PivotY:    15,
			}
		}
	}

	layerCacheMu.Lock()
	layerCache[partType] = layer
	layerCacheMu.Unlock()
	return layer
}

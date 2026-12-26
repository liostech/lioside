package sim

import (
	"encoding/base64"
	"image"
	"math"
	"strings"
)

// PartDTO mirrors Lioslab SDK's PartInstance JSON shape for the optional 3D Studio view.
type PartDTO struct {
	ID    string            `json:"id"`
	Type  string            `json:"type"`
	X     float32           `json:"x"`
	Y     float32           `json:"y"`
	Props map[string]string `json:"props,omitempty"`
}

// PixelFrameDTO carries a live RGBA display framebuffer (OLED/TFT) encoded as base64.
type PixelFrameDTO struct {
	Part       string `json:"part"`
	ID         string `json:"id"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	RGBABase64 string `json:"rgbaBase64"`
}

// Live3DSnapshot captures live hardware state from the native/WASM MCU bench for 3D rendering.
type Live3DSnapshot struct {
	Board  string                    `json:"board"`
	Parts  []PartDTO                 `json:"parts"`
	Shown  map[string]map[string]any `json:"shown"`
	Pixels []PixelFrameDTO           `json:"pixels,omitempty"`
}

// Snapshot3D returns a thread-safe snapshot of board parts, live actuator/sensor values,
// and optionally live OLED/TFT pixel buffers for the 3D Studio bridge.
func (b *Bench) Snapshot3D(includePixels bool) Live3DSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()

	snap := Live3DSnapshot{
		Shown: make(map[string]map[string]any),
	}
	if b.Board != nil {
		snap.Board = b.Board.ID
	}
	if b.Diagram == nil {
		return snap
	}

	snap.Parts = make([]PartDTO, 0, len(b.Diagram.Parts))
	var firstOLEDID, firstTFTID string
	for _, p := range b.Diagram.Parts {
		props := make(map[string]string, len(p.Props))
		for k, v := range p.Props {
			props[k] = v
		}
		snap.Parts = append(snap.Parts, PartDTO{
			ID:    p.ID,
			Type:  p.Type,
			X:     p.X,
			Y:     p.Y,
			Props: props,
		})

		st := make(map[string]any)
		switch strings.ToLower(p.Type) {
		case "motor":
			// Lioslab robot3d expects speed in turns/sec (~2.5 tps at full speed).
			st["speed"] = float64(p.Speed) * 2.5
			st["angle"] = float64(p.Value)
		case "servo":
			st["angle"] = float64(p.Value)
		case "stepper", "a4988":
			st["angle"] = float64(p.Value)
			st["speed"] = float64(p.Speed)
		case "led", "ws2812", "neopixel", "neoring", "neomatrix":
			st["brightness"] = float64(p.Brightness)
		case "rgb-led", "traffic":
			st["r"] = float64(p.R)
			st["g"] = float64(p.G)
			st["b"] = float64(p.B)
			st["brightness"] = math.Max(float64(p.R), math.Max(float64(p.G), float64(p.B)))
		case "buzzer":
			st["hz"] = float64(p.ActiveHz)
		case "hc-sr04":
			st["cm"] = float64(p.Value)
		case "vl53l0x":
			st["mm"] = float64(p.Value)
		case "obstacle", "pir", "flame", "tilt", "reed", "sound", "vibration", "touch", "button", "pushbutton":
			if p.Pressed {
				st["near"] = 1
				st["pressed"] = 1
			} else {
				st["near"] = 0
				st["pressed"] = 0
			}
		case "ssd1306":
			if firstOLEDID == "" {
				firstOLEDID = p.ID
			}
		case "ili9341", "st7789", "st7735":
			if firstTFTID == "" {
				firstTFTID = p.ID
			}
		default:
			if p.Brightness > 0 {
				st["brightness"] = float64(p.Brightness)
			}
			if p.Value != 0 {
				st["value"] = float64(p.Value)
			}
		}
		if len(st) > 0 {
			snap.Shown[p.ID] = st
		}
	}

	if includePixels {
		if b.OLED != nil && firstOLEDID != "" {
			img := image.NewRGBA(image.Rect(0, 0, 128, 64))
			b.OLED.RenderRGBA(img)
			if len(img.Pix) > 0 {
				snap.Pixels = append(snap.Pixels, PixelFrameDTO{
					Part:       firstOLEDID,
					ID:         "screen",
					Width:      img.Bounds().Dx(),
					Height:     img.Bounds().Dy(),
					RGBABase64: base64.StdEncoding.EncodeToString(img.Pix),
				})
			}
		}
		if b.TFT != nil && b.TFT.Pixels != nil && len(b.TFT.Pixels.Pix) > 0 {
			partID := firstTFTID
			if partID == "" {
				partID = "board"
			}
			snap.Pixels = append(snap.Pixels, PixelFrameDTO{
				Part:       partID,
				ID:         "screen",
				Width:      b.TFT.Width,
				Height:     b.TFT.Height,
				RGBABase64: base64.StdEncoding.EncodeToString(b.TFT.Pixels.Pix),
			})
		}
	}

	return snap
}

// ApplySensor3D feeds a virtual sensor measurement from the 3D physics world (ultrasonic cm,
// ToF mm, IR obstacle near, button/limit switch pressed, etc.) back into the live Bench.
func (b *Bench) ApplySensor3D(partID, key string, value float64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Diagram == nil {
		return false
	}
	var target *PartInstance
	for _, p := range b.Diagram.Parts {
		if p.ID == partID {
			target = p
			break
		}
	}
	if target == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "cm", "distance", "mm", "value", "lux", "temp", "humidity", "heading", "angle", "ax", "ay", "az", "gx", "gy", "gz":
		target.Value = float32(value)
	case "near", "pressed", "hit", "detect", "active", "on":
		target.Pressed = value >= 0.5
		if target.Pressed {
			target.Value = 1
		} else {
			target.Value = 0
		}
	default:
		target.Value = float32(value)
	}
	return true
}

// PushCameraFrame3D forwards a live JPEG frame rendered by a 3D Studio <Camera>
// directly into the bench's OV2640 / ESP32-CAM peripheral and running MCU engine.
func (b *Bench) PushCameraFrame3D(partID string, jpegBytes []byte) {
	b.mu.Lock()
	cam := b.Camera
	eng := b.Engine
	b.mu.Unlock()
	if cam != nil {
		src := "3D Studio Camera"
		if partID != "" {
			src = "3D Camera (" + partID + ")"
		}
		cam.SetLiveJPEGFrame(eng, jpegBytes, src)
	}
}

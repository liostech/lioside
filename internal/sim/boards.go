package sim

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

//go:embed lioslab_catalog.json.gz
var lioslabCatalogGZ []byte

// PinKind classifies a board header pin.
type PinKind string

const (
	PinIO  PinKind = "io"
	PinGND PinKind = "gnd"
	PinVCC PinKind = "vcc"
)

// BoardPin describes a physical pin on a 2D simulated Lioslab board header.
type BoardPin struct {
	Name   string  `json:"name"`
	X      float32 `json:"x"`
	Y      float32 `json:"y"`
	Pad    int     `json:"pad"`    // MCU pad index, -1 for power rails / NC
	RailMV int     `json:"railMv"` // >0 for VCC rails, 0 for GND when Pad < 0
	Kind   PinKind `json:"kind"`
	Side   string  `json:"side"` // "up", "down", "left", "right"
}

// BoardDef describes one official Lioslab board, its WASM engine, memory map, exact pin layout, and SVG art.
type BoardDef struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Chip       string           `json:"chip"`
	Family     string           `json:"family"`     // "avr", "esp", "rp2040", "stm32", "nrf52", "bcm"
	EngineFile string           `json:"engineFile"` // e.g. "avr.wasm", "esp.wasm"
	Variant    uint32           `json:"variant"`
	FlashBase  uint32           `json:"flashBase"`
	BinOffset  uint32           `json:"binOffset"`
	VCCmV      uint16           `json:"vccMv"`
	ROMFile    string           `json:"romFile"`
	BootFile   string           `json:"bootFile"`
	LEDName    string           `json:"ledName"`
	LEDPad     int              `json:"ledPad"`
	LEDActive  bool             `json:"-"`
	Width      float32          `json:"width"`
	Height     float32          `json:"height"`
	SVG        string           `json:"svg"`
	Pins       []BoardPin       `json:"pins"`
	Onboard    *OnboardHardware `json:"onboard,omitempty"`
	Custom     bool             `json:"custom,omitempty"`
}

// FindPin looks up a header pin by name (case-insensitive), falling back to common
// aliases (e.g. GPIO4/IO4/GP4/D4/4, GND->GND1, 3.3V/VCC->3V3) so AI and user wiring always resolve.
func (b *BoardDef) FindPin(name string) (BoardPin, bool) {
	up := strings.ToUpper(strings.TrimSpace(name))
	if up == "" {
		return BoardPin{}, false
	}
	for _, p := range b.Pins {
		if strings.ToUpper(p.Name) == up {
			return p, true
		}
	}

	// Ground rail alias (e.g. "GND" on boards labeled "GND1"/"GND.1")
	if up == "GND" || up == "GROUND" {
		for _, p := range b.Pins {
			if p.Kind == PinGND {
				return p, true
			}
		}
	}
	// Power rail aliases
	if up == "3.3V" || up == "3V3" || up == "VCC" {
		for _, p := range b.Pins {
			pn := strings.ToUpper(p.Name)
			if pn == "3V3" || pn == "3.3V" || pn == "VCC" {
				return p, true
			}
		}
		for _, p := range b.Pins {
			if p.Kind == PinVCC {
				return p, true
			}
		}
	}
	if up == "5V" || up == "VIN" || up == "VBUS" {
		for _, p := range b.Pins {
			pn := strings.ToUpper(p.Name)
			if pn == "5V" || pn == "VIN" || pn == "VBUS" {
				return p, true
			}
		}
	}

	// Digital / GPIO numeric aliases: GPIO4, IO4, GP4, D4, or bare "4"
	numStr := ""
	switch {
	case strings.HasPrefix(up, "GPIO"):
		numStr = strings.TrimPrefix(up, "GPIO")
	case strings.HasPrefix(up, "IO"):
		numStr = strings.TrimPrefix(up, "IO")
	case strings.HasPrefix(up, "GP"):
		numStr = strings.TrimPrefix(up, "GP")
	case strings.HasPrefix(up, "D"):
		numStr = strings.TrimPrefix(up, "D")
	default:
		numStr = up
	}
	if num, err := strconv.Atoi(numStr); err == nil && num >= 0 {
		for _, pref := range []string{"IO", "GPIO", "GP", "D", ""} {
			cand := pref + strconv.Itoa(num)
			for _, p := range b.Pins {
				if strings.ToUpper(p.Name) == cand {
					return p, true
				}
			}
		}
		for _, p := range b.Pins {
			if p.Kind == PinIO && p.Pad == num {
				return p, true
			}
		}
	}
	return BoardPin{}, false
}

// PinByPad finds the first board header pin wired to MCU pad.
func (b *BoardDef) PinByPad(pad int) (BoardPin, bool) {
	for _, p := range b.Pins {
		if p.Pad == pad {
			return p, true
		}
	}
	return BoardPin{}, false
}

// SummaryLabel formats a short descriptor like "Arduino Uno (avr · 5.0V)".
func (b *BoardDef) SummaryLabel() string {
	return fmt.Sprintf("%s (%s · %.1fV)", b.Name, b.Family, float64(b.VCCmV)/1000.0)
}

type embeddedCatalog struct {
	Boards []*BoardDef `json:"boards"`
	Parts  []PartSpec  `json:"parts"`
}

var (
	catalogOnce sync.Once
	catalogData embeddedCatalog
)

func loadCatalog() *embeddedCatalog {
	catalogOnce.Do(func() {
		gr, err := gzip.NewReader(bytes.NewReader(lioslabCatalogGZ))
		if err != nil {
			return
		}
		defer gr.Close()
		_ = json.NewDecoder(gr).Decode(&catalogData)
		// Exclude Linux SBC boards (Raspberry Pi 3 B / bcm.wasm) — lioside targets embedded microcontrollers only.
		filtered := catalogData.Boards[:0]
		for _, b := range catalogData.Boards {
			if b.Family == "bcm" || b.ID == "rpi3" {
				continue
			}
			b.LEDActive = b.ID != "bluepill" && b.ID != "blackpill" && b.ID != "esp32c3"
			filtered = append(filtered, b)
		}
		catalogData.Boards = filtered
	})
	return &catalogData
}

// BoardCatalog returns all 29 embedded MCU Lioslab boards (AVR, ESP32, RP2040/RP2350, STM32, nRF52)
// plus any workspace custom boards registered via RegisterCustomBoard / LoadCustomBoards.
func BoardCatalog() []*BoardDef {
	builtIn := loadCatalog().Boards
	customBoardsMu.RLock()
	defer customBoardsMu.RUnlock()
	if len(customBoards) == 0 {
		return builtIn
	}
	out := make([]*BoardDef, 0, len(builtIn)+len(customBoards))
	out = append(out, builtIn...)
	for _, cb := range customBoards {
		out = append(out, cb)
	}
	return out
}

// BoardByID finds a board definition by ID (supporting built-in, custom boards, and common aliases), defaulting to Arduino Uno.
func BoardByID(id string) *BoardDef {
	id = strings.ToLower(strings.TrimSpace(id))
	aliases := map[string]string{
		"esp32-cyd":    "esp32cyd",
		"esp32-cam":    "esp32cam",
		"xiao_esp32s3": "xiao-esp32s3",
		"xiao_esp32c3": "xiao-esp32c3",
		"xiao_esp32c6": "xiao-esp32c6",
		"xiao_rp2040":  "xiao-rp2040",
	}
	if a, ok := aliases[id]; ok {
		id = a
	}
	boards := BoardCatalog()
	for _, b := range boards {
		if b.ID == id {
			return b
		}
	}
	if len(boards) > 0 {
		return boards[0]
	}
	return &BoardDef{ID: "uno", Name: "Arduino Uno", Family: "avr", EngineFile: "avr.wasm", VCCmV: 5000, Width: 300, Height: 210}
}

// MapPlatformIOBoard maps a platformio.ini `board = ...` identifier to the exact Lioslab (or custom) board ID.
func MapPlatformIOBoard(pioBoard string) string {
	b := strings.ToLower(strings.TrimSpace(pioBoard))
	// Exact custom or built-in board ID match takes precedence
	for _, bd := range BoardCatalog() {
		if strings.EqualFold(bd.ID, b) {
			return bd.ID
		}
	}
	switch {
	case strings.Contains(b, "badger"):
		return "badger2350"
	case strings.Contains(b, "unicorn"):
		return "galactic-unicorn"
	case strings.Contains(b, "cardputer"):
		return "m5stack-cardputer"
	case strings.Contains(b, "m5stack"):
		return "m5stack-core"
	case strings.Contains(b, "xiao") && strings.Contains(b, "sense"):
		return "xiao-esp32s3-sense"
	case strings.Contains(b, "xiao") && strings.Contains(b, "s3"):
		return "xiao-esp32s3"
	case strings.Contains(b, "xiao") && strings.Contains(b, "c6"):
		return "xiao-esp32c6"
	case strings.Contains(b, "xiao") && strings.Contains(b, "c3"):
		return "xiao-esp32c3"
	case strings.Contains(b, "xiao") && strings.Contains(b, "rp2040"):
		return "xiao-rp2040"
	case strings.Contains(b, "esp32cam"):
		return "esp32cam"
	case strings.Contains(b, "cyd"):
		return "esp32cyd"
	case strings.Contains(b, "nano_esp32") || strings.Contains(b, "nano-esp32"):
		return "nano-esp32"
	case strings.Contains(b, "esp32-p4") || strings.Contains(b, "esp32p4"):
		return "esp32p4"
	case strings.Contains(b, "esp32-h2") || strings.Contains(b, "esp32h2"):
		return "esp32h2"
	case strings.Contains(b, "esp32-c6") || strings.Contains(b, "esp32c6"):
		return "esp32c6"
	case strings.Contains(b, "esp32-s3") || strings.Contains(b, "esp32s3"):
		return "esp32s3"
	case strings.Contains(b, "supermini"):
		return "esp32c3supermini"
	case strings.Contains(b, "esp32-c3") || strings.Contains(b, "esp32c3"):
		return "esp32c3"
	case strings.Contains(b, "esp32"):
		return "esp32"
	case strings.Contains(b, "pico2") || strings.Contains(b, "rp2350"):
		return "pico2"
	case strings.Contains(b, "picow"):
		return "picow"
	case strings.Contains(b, "pico") || strings.Contains(b, "rp2040"):
		return "pico"
	case strings.Contains(b, "blackpill"):
		return "blackpill"
	case strings.Contains(b, "bluepill") || strings.Contains(b, "stm32"):
		return "bluepill"
	case strings.Contains(b, "microbit") || strings.Contains(b, "nrf52"):
		return "microbit"
	case strings.Contains(b, "attiny85"):
		return "attiny85"
	case strings.Contains(b, "mega"):
		return "mega"
	case strings.Contains(b, "nano"):
		return "nano"
	default:
		return "uno"
	}
}

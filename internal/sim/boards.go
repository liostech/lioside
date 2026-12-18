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

// SameMCU reports whether two Lioslab boards share the exact same emulated MCU silicon/ISA
// (so a firmware binary compiled for one runs identically on the other, e.g. esp32s3 <-> m5stack-cardputer).
func (b *BoardDef) SameMCU(other *BoardDef) bool {
	if b == nil || other == nil {
		return false
	}
	if b.Family != other.Family || b.Variant != other.Variant {
		return false
	}
	if b.Chip != "" && other.Chip != "" && !strings.EqualFold(b.Chip, other.Chip) {
		return false
	}
	return true
}

// CompatibleBoards returns all boards in BoardCatalog() that share the exact same MCU as ref.
func CompatibleBoards(ref *BoardDef) []*BoardDef {
	if ref == nil {
		return BoardCatalog()
	}
	var out []*BoardDef
	for _, bd := range BoardCatalog() {
		if bd.SameMCU(ref) {
			out = append(out, bd)
		}
	}
	return out
}

// BoardCompatibility describes how a PlatformIO `board = ...` target maps onto Lioslab's simulator.
type BoardCompatibility struct {
	PlatformIOBoard string
	DefaultBoardID  string
	Supported       bool
	ChipLabel       string
	Reason          string
	Boards          []*BoardDef
}

// ResolvePlatformIOBoard maps a platformio.ini `board = ...` identifier to its exact compatible
// Lioslab simulator board set, explicitly flagging unsupported MCUs (e.g. ESP8266, ESP32-S2, Teensy).
func ResolvePlatformIOBoard(pioBoard string) BoardCompatibility {
	raw := strings.TrimSpace(pioBoard)
	b := strings.ToLower(raw)
	if b == "" {
		all := BoardCatalog()
		return BoardCompatibility{
			DefaultBoardID: "uno",
			Supported:      true,
			ChipLabel:      "All MCUs",
			Boards:         all,
		}
	}

	okResult := func(defaultID string) BoardCompatibility {
		def := BoardByID(defaultID)
		chip := strings.ToUpper(def.Chip)
		if chip == "" {
			chip = strings.ToUpper(def.Family)
		}
		return BoardCompatibility{
			PlatformIOBoard: raw,
			DefaultBoardID:  def.ID,
			Supported:       true,
			ChipLabel:       chip,
			Boards:          CompatibleBoards(def),
		}
	}
	unsupported := func(chipLabel, reason string) BoardCompatibility {
		return BoardCompatibility{
			PlatformIOBoard: raw,
			Supported:       false,
			ChipLabel:       chipLabel,
			Reason:          reason,
		}
	}

	// Exact custom or built-in Lioslab board ID match takes precedence
	for _, bd := range BoardCatalog() {
		if strings.EqualFold(bd.ID, b) {
			return okResult(bd.ID)
		}
	}

	// Explicitly unsupported MCUs that must NEVER silently fall back to an incompatible board
	switch {
	case strings.Contains(b, "esp8266") || strings.Contains(b, "nodemcu") || strings.Contains(b, "d1_mini") && !strings.Contains(b, "32") ||
		strings.Contains(b, "esp01") || strings.Contains(b, "esp12") || strings.Contains(b, "huzzah") && !strings.Contains(b, "32"):
		return unsupported("ESP8266", "ESP8266 is not supported by Lioslab simulator yet")
	case strings.Contains(b, "esp32-s2") || strings.Contains(b, "esp32s2") || strings.Contains(b, "lolin_s2") ||
		strings.Contains(b, "saola") || strings.Contains(b, "feather_esp32_s2") || strings.Contains(b, "esp32_s2"):
		return unsupported("ESP32-S2", "ESP32-S2 is not supported by Lioslab yet (supported ESP32 chips: ESP32, C3, S3, C6, H2, P4)")
	case strings.Contains(b, "esp32-c2") || strings.Contains(b, "esp32c2") || strings.Contains(b, "esp8684"):
		return unsupported("ESP32-C2", "ESP32-C2 is not supported by Lioslab yet (supported ESP32 chips: ESP32, C3, S3, C6, H2, P4)")
	case strings.Contains(b, "teensy"):
		return unsupported("Teensy", "Teensy boards are not supported by Lioslab simulator yet")
	case strings.Contains(b, "nrf52840") || strings.Contains(b, "nrf52832"):
		return unsupported("nRF52840", "Only nRF52833 (BBC micro:bit V2) is currently supported in Lioslab simulator")
	case strings.Contains(b, "nucleo_f401") || strings.Contains(b, "stm32f401") ||
		strings.Contains(b, "stm32h7") || strings.Contains(b, "stm32g4") || strings.Contains(b, "stm32l4") ||
		strings.Contains(b, "stm32f0") || strings.Contains(b, "stm32f7") || strings.Contains(b, "stm32u5"):
		return unsupported("STM32", "Only STM32F103 (Blue Pill) and STM32F411 (Black Pill) are supported in Lioslab simulator")
	case strings.Contains(b, "samd21") || strings.Contains(b, "samd51") || strings.Contains(b, "leonardo") ||
		strings.Contains(b, "atmega32u4") || strings.Contains(b, "atmega4809") || strings.Contains(b, "nano_every") ||
		strings.Contains(b, "due"):
		return unsupported("MCU", fmt.Sprintf("PlatformIO board %q is not supported by Lioslab simulator yet", raw))
	}

	// Supported Lioslab MCU & board mappings
	switch {
	case strings.Contains(b, "badger"):
		return okResult("badger2350")
	case strings.Contains(b, "unicorn"):
		return okResult("galactic-unicorn")
	case strings.Contains(b, "cardputer"):
		return okResult("m5stack-cardputer")
	case strings.Contains(b, "atoms3") || strings.Contains(b, "stamps3") || strings.Contains(b, "cores3") ||
		strings.Contains(b, "lolin_s3") || strings.Contains(b, "t-display-s3") || strings.Contains(b, "s3box"):
		return okResult("esp32s3")
	case strings.Contains(b, "m5stack"):
		return okResult("m5stack-core")
	case strings.Contains(b, "xiao") && strings.Contains(b, "sense"):
		return okResult("xiao-esp32s3-sense")
	case strings.Contains(b, "xiao") && strings.Contains(b, "s3"):
		return okResult("xiao-esp32s3")
	case strings.Contains(b, "xiao") && strings.Contains(b, "c6"):
		return okResult("xiao-esp32c6")
	case strings.Contains(b, "xiao") && strings.Contains(b, "c3"):
		return okResult("xiao-esp32c3")
	case strings.Contains(b, "xiao") && strings.Contains(b, "rp2040"):
		return okResult("xiao-rp2040")
	case strings.Contains(b, "esp32cam") || strings.Contains(b, "esp32-cam") || strings.Contains(b, "ai-thinker"):
		return okResult("esp32cam")
	case strings.Contains(b, "es3c28p") || strings.Contains(b, "es3n28p") ||
		strings.Contains(b, "esp32s3cyd") || strings.Contains(b, "esp32-s3-cyd") ||
		(strings.Contains(b, "s3") && (strings.Contains(b, "cyd") || strings.Contains(b, "2432s028"))):
		return okResult("esp32s3cyd")
	case strings.Contains(b, "cyd") || strings.Contains(b, "2432s028"):
		return okResult("esp32cyd")
	case strings.Contains(b, "nano_esp32") || strings.Contains(b, "nano-esp32"):
		return okResult("nano-esp32")
	case strings.Contains(b, "esp32-p4") || strings.Contains(b, "esp32p4"):
		return okResult("esp32p4")
	case strings.Contains(b, "esp32-h2") || strings.Contains(b, "esp32h2"):
		return okResult("esp32h2")
	case strings.Contains(b, "esp32-c6") || strings.Contains(b, "esp32c6") || strings.Contains(b, "esp32_c6"):
		return okResult("esp32c6")
	case strings.Contains(b, "esp32-s3") || strings.Contains(b, "esp32s3") || strings.Contains(b, "esp32_s3"):
		return okResult("esp32s3")
	case strings.Contains(b, "supermini"):
		return okResult("esp32c3supermini")
	case strings.Contains(b, "esp32-c3") || strings.Contains(b, "esp32c3") || strings.Contains(b, "esp32_c3") || strings.Contains(b, "lolin_c3"):
		return okResult("esp32c3")
	case strings.Contains(b, "esp32") || strings.Contains(b, "lolin32") || strings.Contains(b, "node32s") ||
		strings.Contains(b, "tinypico") || strings.Contains(b, "firebeetle32") || strings.Contains(b, "ttgo"):
		return okResult("esp32")
	case strings.Contains(b, "pico2") || strings.Contains(b, "rp2350"):
		return okResult("pico2")
	case strings.Contains(b, "picow") || strings.Contains(b, "pico_w"):
		return okResult("picow")
	case strings.Contains(b, "pico") || strings.Contains(b, "rp2040"):
		return okResult("pico")
	case strings.Contains(b, "blackpill") || strings.Contains(b, "f411"):
		return okResult("blackpill")
	case strings.Contains(b, "bluepill") || strings.Contains(b, "f103"):
		return okResult("bluepill")
	case strings.Contains(b, "microbit") || strings.Contains(b, "nrf52833"):
		return okResult("microbit")
	case strings.Contains(b, "attiny85") || strings.Contains(b, "digispark"):
		return okResult("attiny85")
	case strings.Contains(b, "mega") || strings.Contains(b, "atmega2560"):
		return okResult("mega")
	case strings.Contains(b, "nano"):
		return okResult("nano")
	case b == "uno" || strings.Contains(b, "atmega328") || strings.Contains(b, "diecimila") || strings.Contains(b, "duemilanove"):
		return okResult("uno")
	default:
		return unsupported("Unknown MCU", fmt.Sprintf("PlatformIO board %q has no matching Lioslab simulator target yet", raw))
	}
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
		"esp32-s3-cyd": "esp32s3cyd",
		"es3c28p":      "esp32s3cyd",
		"es3n28p":      "esp32s3cyd",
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
	compat := ResolvePlatformIOBoard(pioBoard)
	if compat.DefaultBoardID != "" {
		return compat.DefaultBoardID
	}
	return "uno"
}

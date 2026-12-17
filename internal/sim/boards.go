package sim

import (
	"fmt"
	"strings"
)

// PinKind classifies a board header pin.
type PinKind string

const (
	PinIO  PinKind = "io"
	PinGND PinKind = "gnd"
	PinVCC PinKind = "vcc"
)

// BoardPin describes a physical pin on a 2D simulated board header.
type BoardPin struct {
	Name   string
	X, Y   float32 // board-local coordinates (normalized to board Width x Height)
	Pad    int     // MCU pad index, -1 for power rails / NC
	RailMV int     // >0 for VCC rails, 0 for GND when Pad < 0
	Kind   PinKind
	Side   string // "top", "bottom", "left", "right"
}

// BoardDef describes a simulated Lioslab board, its WASM engine, memory map, and 2D pin layout.
type BoardDef struct {
	ID         string
	Name       string
	Family     string // "avr", "esp", "rp2040", "stm32", "nrf52"
	EngineFile string // e.g. "avr.wasm"
	Variant    uint32
	FlashBase  uint32
	BinOffset  uint32
	VCCmV      uint16
	ROMFile    string
	BootFile   string
	LEDName    string // built-in LED pin name (e.g. "D13", "GPIO2", "GP25", "PC13")
	LEDPad     int
	LEDActive  bool // true = active high, false = active low (e.g. Blue Pill PC13)
	PCBColor   [3]uint8
	Width      float32
	Height     float32
	Pins       []BoardPin
}

// FindPin looks up a header pin by name (case-insensitive).
func (b *BoardDef) FindPin(name string) (BoardPin, bool) {
	up := strings.ToUpper(strings.TrimSpace(name))
	for _, p := range b.Pins {
		if strings.ToUpper(p.Name) == up {
			return p, true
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

// BoardCatalog returns the built-in Lioslab-compatible 2D board definitions.
func BoardCatalog() []*BoardDef {
	return []*BoardDef{
		makeUnoBoard(),
		makeNanoBoard(),
		makeESP32Board(),
		makeESP32C3Board(),
		makeESP32S3Board(),
		makeESP32C6Board(),
		makeESP32CYDBoard(),
		makeXiaoESP32S3Board(),
		makePicoBoard(),
		makePico2Board(),
		makeBluePillBoard(),
		makeMicrobitBoard(),
	}
}

// BoardByID finds a board definition by ID, defaulting to Arduino Uno if unknown.
func BoardByID(id string) *BoardDef {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, b := range BoardCatalog() {
		if b.ID == id {
			return b
		}
	}
	return makeUnoBoard()
}

// MapPlatformIOBoard maps a platformio.ini `board = ...` identifier to the closest Lioslab board ID.
func MapPlatformIOBoard(pioBoard string) string {
	b := strings.ToLower(strings.TrimSpace(pioBoard))
	switch {
	case strings.Contains(b, "xiao") && strings.Contains(b, "s3"):
		return "xiao_esp32s3"
	case strings.Contains(b, "cyd"):
		return "esp32cyd"
	case strings.Contains(b, "esp32-c6") || strings.Contains(b, "esp32c6"):
		return "esp32c6"
	case strings.Contains(b, "esp32-s3") || strings.Contains(b, "esp32s3"):
		return "esp32s3"
	case strings.Contains(b, "esp32-c3") || strings.Contains(b, "esp32c3"):
		return "esp32c3"
	case strings.Contains(b, "esp32"):
		return "esp32"
	case strings.Contains(b, "pico2") || strings.Contains(b, "rp2350"):
		return "pico2"
	case strings.Contains(b, "pico") || strings.Contains(b, "rp2040"):
		return "pico"
	case strings.Contains(b, "bluepill") || strings.Contains(b, "blackpill") || strings.Contains(b, "stm32"):
		return "bluepill"
	case strings.Contains(b, "microbit") || strings.Contains(b, "nrf52"):
		return "microbit"
	case strings.Contains(b, "nano"):
		return "nano"
	default:
		return "uno"
	}
}

func makeRowPins(names []string, pads []int, rails []int, startX, stepX, y float32, side string) []BoardPin {
	out := make([]BoardPin, 0, len(names))
	for i, name := range names {
		pad := -1
		if i < len(pads) {
			pad = pads[i]
		}
		rail := 0
		kind := PinIO
		if pad < 0 {
			if i < len(rails) {
				rail = rails[i]
			}
			if rail > 0 {
				kind = PinVCC
			} else {
				kind = PinGND
			}
		}
		out = append(out, BoardPin{
			Name: name, X: startX + float32(i)*stepX, Y: y,
			Pad: pad, RailMV: rail, Kind: kind, Side: side,
		})
	}
	return out
}

func makeColPins(names []string, pads []int, rails []int, x, startY, stepY float32, side string) []BoardPin {
	out := make([]BoardPin, 0, len(names))
	for i, name := range names {
		pad := -1
		if i < len(pads) {
			pad = pads[i]
		}
		rail := 0
		kind := PinIO
		if pad < 0 {
			if i < len(rails) {
				rail = rails[i]
			}
			if rail > 0 {
				kind = PinVCC
			} else {
				kind = PinGND
			}
		}
		out = append(out, BoardPin{
			Name: name, X: x, Y: startY + float32(i)*stepY,
			Pad: pad, RailMV: rail, Kind: kind, Side: side,
		})
	}
	return out
}

func makeUnoBoard() *BoardDef {
	// ATmega328P pad order in Lioslab avr.wasm: PD0..PD7 = 0..7, PB0..PB5 = 8..13, PC0..PC5 = 14..19
	topNames := []string{"GND", "D13", "D12", "D11", "D10", "D9", "D8", "D7", "D6", "D5", "D4", "D3", "D2", "D1", "D0"}
	topPads := []int{-1, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0}
	topRails := []int{0}
	botNames := []string{"3V3", "5V", "GND_2", "VIN", "A0", "A1", "A2", "A3", "A4", "A5"}
	botPads := []int{-1, -1, -1, -1, 14, 15, 16, 17, 18, 19}
	botRails := []int{3300, 5000, 0, 5000}

	pins := append(
		makeRowPins(topNames, topPads, topRails, 28, 17, 14, "top"),
		makeRowPins(botNames, botPads, botRails, 62, 18, 176, "bottom")...,
	)
	return &BoardDef{
		ID: "uno", Name: "Arduino Uno", Family: "avr", EngineFile: "avr.wasm", Variant: 0,
		FlashBase: 0, BinOffset: 0, VCCmV: 5000,
		LEDName: "D13", LEDPad: 13, LEDActive: true,
		PCBColor: [3]uint8{0, 104, 117}, Width: 290, Height: 190, Pins: pins,
	}
}

func makeNanoBoard() *BoardDef {
	topNames := []string{"D13", "3V3", "A0", "A1", "A2", "A3", "A4", "A5", "5V", "GND"}
	topPads := []int{13, -1, 14, 15, 16, 17, 18, 19, -1, -1}
	topRails := []int{0, 3300, 0, 0, 0, 0, 0, 0, 5000, 0}
	botNames := []string{"D12", "D11", "D10", "D9", "D8", "D7", "D6", "D5", "D4", "D3", "D2", "GND_2"}
	botPads := []int{12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, -1}
	botRails := []int{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}

	pins := append(
		makeRowPins(topNames, topPads, topRails, 26, 20, 14, "top"),
		makeRowPins(botNames, botPads, botRails, 20, 18, 116, "bottom")...,
	)
	return &BoardDef{
		ID: "nano", Name: "Arduino Nano", Family: "avr", EngineFile: "avr.wasm", Variant: 0,
		FlashBase: 0, BinOffset: 0, VCCmV: 5000,
		LEDName: "D13", LEDPad: 13, LEDActive: true,
		PCBColor: [3]uint8{22, 82, 138}, Width: 245, Height: 130, Pins: pins,
	}
}

func makeESP32Board() *BoardDef {
	leftNames := []string{"3V3", "GND", "GPIO32", "GPIO33", "GPIO25", "GPIO26", "GPIO27", "GPIO14", "GPIO12", "GPIO13"}
	leftPads := []int{-1, -1, 32, 33, 25, 26, 27, 14, 12, 13}
	leftRails := []int{3300, 0}
	rightNames := []string{"5V", "GND_2", "GPIO23", "GPIO22", "GPIO21", "GPIO19", "GPIO18", "GPIO5", "GPIO4", "GPIO2"}
	rightPads := []int{-1, -1, 23, 22, 21, 19, 18, 5, 4, 2}
	rightRails := []int{5000, 0}

	pins := append(
		makeColPins(leftNames, leftPads, leftRails, 16, 28, 22, "left"),
		makeColPins(rightNames, rightPads, rightRails, 174, 28, 22, "right")...,
	)
	return &BoardDef{
		ID: "esp32", Name: "ESP32 DevKit", Family: "esp", EngineFile: "esp.wasm", Variant: 0,
		FlashBase: 0, BinOffset: 0x10000, VCCmV: 3300,
		ROMFile: "esp32.bin", BootFile: "esp32.bin",
		LEDName: "GPIO2", LEDPad: 2, LEDActive: true,
		PCBColor: [3]uint8{34, 38, 46}, Width: 190, Height: 256, Pins: pins,
	}
}

func makeESP32C3Board() *BoardDef {
	leftNames := []string{"3V3", "GND", "GPIO0", "GPIO1", "GPIO2", "GPIO3", "GPIO4", "GPIO5"}
	leftPads := []int{-1, -1, 0, 1, 2, 3, 4, 5}
	leftRails := []int{3300, 0}
	rightNames := []string{"5V", "GND_2", "GPIO6", "GPIO7", "GPIO8", "GPIO9", "GPIO10", "GPIO20"}
	rightPads := []int{-1, -1, 6, 7, 8, 9, 10, 20}
	rightRails := []int{5000, 0}

	pins := append(
		makeColPins(leftNames, leftPads, leftRails, 16, 28, 24, "left"),
		makeColPins(rightNames, rightPads, rightRails, 164, 28, 24, "right")...,
	)
	return &BoardDef{
		ID: "esp32c3", Name: "ESP32-C3 DevKit", Family: "esp", EngineFile: "esp.wasm", Variant: 1,
		FlashBase: 0, BinOffset: 0x10000, VCCmV: 3300,
		ROMFile: "esp32c3.bin", BootFile: "esp32c3.bin",
		LEDName: "GPIO8", LEDPad: 8, LEDActive: false,
		PCBColor: [3]uint8{38, 42, 52}, Width: 180, Height: 224, Pins: pins,
	}
}

func makeESP32S3Board() *BoardDef {
	leftNames := []string{"3V3", "GND", "GPIO4", "GPIO5", "GPIO6", "GPIO7", "GPIO15", "GPIO16", "GPIO17", "GPIO18"}
	leftPads := []int{-1, -1, 4, 5, 6, 7, 15, 16, 17, 18}
	leftRails := []int{3300, 0}
	rightNames := []string{"5V", "GND_2", "GPIO1", "GPIO2", "GPIO8", "GPIO9", "GPIO10", "GPIO11", "GPIO12", "GPIO48"}
	rightPads := []int{-1, -1, 1, 2, 8, 9, 10, 11, 12, 48}
	rightRails := []int{5000, 0}

	pins := append(
		makeColPins(leftNames, leftPads, leftRails, 16, 28, 22, "left"),
		makeColPins(rightNames, rightPads, rightRails, 174, 28, 22, "right")...,
	)
	return &BoardDef{
		ID: "esp32s3", Name: "ESP32-S3 DevKitC-1", Family: "esp", EngineFile: "esp.wasm", Variant: 2,
		FlashBase: 0, BinOffset: 0x10000, VCCmV: 3300,
		ROMFile: "esp32s3.bin", BootFile: "esp32s3.bin",
		LEDName: "GPIO48", LEDPad: 48, LEDActive: true,
		PCBColor: [3]uint8{30, 35, 44}, Width: 190, Height: 256, Pins: pins,
	}
}

func makePicoBoard() *BoardDef {
	leftNames := []string{"GP0", "GP1", "GND", "GP2", "GP3", "GP4", "GP5", "GP6", "GP7", "GP8"}
	leftPads := []int{0, 1, -1, 2, 3, 4, 5, 6, 7, 8}
	leftRails := []int{0, 0, 0}
	rightNames := []string{"VBUS", "3V3", "GND_2", "GP28", "GP27", "GP26", "GP25", "GP22", "GP21", "GP20"}
	rightPads := []int{-1, -1, -1, 28, 27, 26, 25, 22, 21, 20}
	rightRails := []int{5000, 3300, 0}

	pins := append(
		makeColPins(leftNames, leftPads, leftRails, 16, 28, 22, "left"),
		makeColPins(rightNames, rightPads, rightRails, 164, 28, 22, "right")...,
	)
	return &BoardDef{
		ID: "pico", Name: "Raspberry Pi Pico", Family: "rp2040", EngineFile: "rp2040.wasm", Variant: 0,
		FlashBase: 0x10000000, BinOffset: 0, VCCmV: 3300,
		ROMFile: "rp2040.bin",
		LEDName: "GP25", LEDPad: 25, LEDActive: true,
		PCBColor: [3]uint8{22, 108, 62}, Width: 180, Height: 256, Pins: pins,
	}
}

func makeBluePillBoard() *BoardDef {
	leftNames := []string{"3V3", "GND", "PC13", "PA0", "PA1", "PA2", "PA3", "PA4", "PA5", "PA6"}
	leftPads := []int{-1, -1, 45, 0, 1, 2, 3, 4, 5, 6}
	leftRails := []int{3300, 0}
	rightNames := []string{"5V", "GND_2", "PB11", "PB10", "PB1", "PB0", "PA7", "PA9", "PA10", "PB6"}
	rightPads := []int{-1, -1, 27, 26, 17, 16, 7, 9, 10, 22}
	rightRails := []int{5000, 0}

	pins := append(
		makeColPins(leftNames, leftPads, leftRails, 16, 28, 22, "left"),
		makeColPins(rightNames, rightPads, rightRails, 164, 28, 22, "right")...,
	)
	return &BoardDef{
		ID: "bluepill", Name: "STM32 Blue Pill (F103C8)", Family: "stm32", EngineFile: "stm32.wasm", Variant: 0,
		FlashBase: 0x08000000, BinOffset: 0, VCCmV: 3300,
		LEDName: "PC13", LEDPad: 45, LEDActive: false,
		PCBColor: [3]uint8{24, 66, 148}, Width: 180, Height: 256, Pins: pins,
	}
}

func makeMicrobitBoard() *BoardDef {
	botNames := []string{"P0", "P1", "P2", "3V3", "GND"}
	botPads := []int{2, 3, 4, -1, -1}
	botRails := []int{0, 0, 0, 3300, 0}
	topNames := []string{"P5", "P8", "P11", "P13", "P14", "P15", "P19", "P20"}
	topPads := []int{14, 10, 23, 17, 1, 13, 26, 30}

	pins := append(
		makeRowPins(topNames, topPads, nil, 24, 26, 14, "top"),
		makeRowPins(botNames, botPads, botRails, 34, 44, 176, "bottom")...,
	)
	return &BoardDef{
		ID: "microbit", Name: "BBC micro:bit V2", Family: "nrf52", EngineFile: "nrf52.wasm", Variant: 0,
		FlashBase: 0, BinOffset: 0, VCCmV: 3300,
		LEDName: "P0", LEDPad: 2, LEDActive: true,
		PCBColor: [3]uint8{32, 32, 36}, Width: 240, Height: 190, Pins: pins,
	}
}

func makeESP32C6Board() *BoardDef {
	leftNames := []string{"3V3", "GND", "GPIO0", "GPIO1", "GPIO2", "GPIO3", "GPIO4", "GPIO5", "GPIO6", "GPIO7"}
	leftPads := []int{-1, -1, 0, 1, 2, 3, 4, 5, 6, 7}
	leftRails := []int{3300, 0}
	rightNames := []string{"5V", "GND_2", "GPIO8", "GPIO9", "GPIO15", "GPIO18", "GPIO19", "GPIO20", "GPIO21", "GPIO22"}
	rightPads := []int{-1, -1, 8, 9, 15, 18, 19, 20, 21, 22}
	rightRails := []int{5000, 0}

	pins := append(
		makeColPins(leftNames, leftPads, leftRails, 16, 28, 22, "left"),
		makeColPins(rightNames, rightPads, rightRails, 174, 28, 22, "right")...,
	)
	return &BoardDef{
		ID: "esp32c6", Name: "ESP32-C6 DevKitC-1", Family: "esp", EngineFile: "esp.wasm", Variant: 3,
		FlashBase: 0, BinOffset: 0x10000, VCCmV: 3300,
		ROMFile: "esp32c3.bin", BootFile: "esp32c3.bin",
		LEDName: "GPIO8", LEDPad: 8, LEDActive: true,
		PCBColor: [3]uint8{34, 40, 52}, Width: 190, Height: 256, Pins: pins,
	}
}

func makeESP32CYDBoard() *BoardDef {
	leftNames := []string{"3V3", "GND", "GPIO21", "GPIO22", "GPIO27", "GPIO35"}
	leftPads := []int{-1, -1, 21, 22, 27, 35}
	leftRails := []int{3300, 0}
	rightNames := []string{"5V", "GND_2", "GPIO4", "GPIO16", "GPIO17", "GPIO2"}
	rightPads := []int{-1, -1, 4, 16, 17, 2}
	rightRails := []int{5000, 0}

	pins := append(
		makeColPins(leftNames, leftPads, leftRails, 16, 36, 24, "left"),
		makeColPins(rightNames, rightPads, rightRails, 204, 36, 24, "right")...,
	)
	return &BoardDef{
		ID: "esp32cyd", Name: "ESP32 CYD 2.8\"", Family: "esp", EngineFile: "esp.wasm", Variant: 0,
		FlashBase: 0, BinOffset: 0x10000, VCCmV: 3300,
		ROMFile: "esp32.bin", BootFile: "esp32.bin",
		LEDName: "GPIO4", LEDPad: 4, LEDActive: false,
		PCBColor: [3]uint8{182, 146, 36}, Width: 220, Height: 196, Pins: pins,
	}
}

func makeXiaoESP32S3Board() *BoardDef {
	leftNames := []string{"D0", "D1", "D2", "D3", "D4", "D5", "D6"}
	leftPads := []int{1, 2, 3, 4, 5, 6, 43}
	rightNames := []string{"5V", "GND", "3V3", "D10", "D9", "D8", "D7"}
	rightPads := []int{-1, -1, -1, 9, 8, 7, 44}
	rightRails := []int{5000, 0, 3300}

	pins := append(
		makeColPins(leftNames, leftPads, nil, 16, 28, 22, "left"),
		makeColPins(rightNames, rightPads, rightRails, 134, 28, 22, "right")...,
	)
	return &BoardDef{
		ID: "xiao_esp32s3", Name: "Seeed XIAO ESP32S3", Family: "esp", EngineFile: "esp.wasm", Variant: 2,
		FlashBase: 0, BinOffset: 0x10000, VCCmV: 3300,
		ROMFile: "esp32s3.bin", BootFile: "esp32s3.bin",
		LEDName: "GPIO21", LEDPad: 21, LEDActive: false,
		PCBColor: [3]uint8{26, 30, 38}, Width: 150, Height: 186, Pins: pins,
	}
}

func makePico2Board() *BoardDef {
	b := makePicoBoard()
	b.ID = "pico2"
	b.Name = "Raspberry Pi Pico 2"
	b.Variant = 1
	b.PCBColor = [3]uint8{18, 94, 68}
	return b
}

// BoardSummaryLabel formats a short descriptor like "Arduino Uno (avr · 5.0V)".
func (b *BoardDef) SummaryLabel() string {
	return fmt.Sprintf("%s (%s · %.1fV)", b.Name, b.Family, float64(b.VCCmV)/1000.0)
}

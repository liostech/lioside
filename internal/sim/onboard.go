package sim

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// OnboardDisplay describes a screen or LED matrix physically integrated onto a board.
type OnboardDisplay struct {
	Kind         string  `json:"kind"` // "ili9341", "st7789", "epaper", "matrix5x5", "matrix53x11"
	X            float32 `json:"x"`    // Overlay rectangle in board SVG coordinates
	Y            float32 `json:"y"`
	W            float32 `json:"w"`
	H            float32 `json:"h"`
	WidthPx      int     `json:"widthPx"`
	HeightPx     int     `json:"heightPx"`
	CSPad        int     `json:"csPad"`
	DCPad        int     `json:"dcPad"`
	BLPad        int     `json:"blPad"`                  // -1 if always lit / no backlight pin
	TouchCSPad   int     `json:"touchCsPad"`             // >=0 for XPT2046 resistive touch SPI CS
	TouchI2CAddr uint8   `json:"touchI2cAddr,omitempty"` // >0 for I2C capacitive touch (e.g. 0x38 FT6336G)
	TouchIRQ     int     `json:"touchIrq"`               // >=0 for touch IRQ pad (active LOW)
	RowPads      []int   `json:"rowPads,omitempty"`
	ColPads      []int   `json:"colPads,omitempty"`
}

// OnboardButton describes a clickable physical button on a board (BOOT, A, B, C, KEY, UP, DN).
type OnboardButton struct {
	ID        string  `json:"id"`
	Label     string  `json:"label"`
	Pad       int     `json:"pad"`
	ActiveLow bool    `json:"activeLow"`
	X         float32 `json:"x"`
	Y         float32 `json:"y"`
	W         float32 `json:"w"`
	H         float32 `json:"h"`
}

// OnboardRGB describes an onboard 3-channel (R/G/B GPIO) or single-wire WS2812 RGB LED.
type OnboardRGB struct {
	X         float32 `json:"x"`
	Y         float32 `json:"y"`
	RPad      int     `json:"rPad"` // >=0 for 3-pin RGB
	GPad      int     `json:"gPad"`
	BPad      int     `json:"bPad"`
	DINPad    int     `json:"dinPad"` // >=0 for single-wire NeoPixel/WS2812 onboard LED
	ActiveLow bool    `json:"activeLow"`
}

// OnboardHardware captures every integrated peripheral physically wired on a board PCB.
type OnboardHardware struct {
	Display    *OnboardDisplay `json:"display,omitempty"`
	Buttons    []OnboardButton `json:"buttons,omitempty"`
	RGB        *OnboardRGB     `json:"rgb,omitempty"`
	SpeakerPad int             `json:"speakerPad"` // -1 if none
	SDCSPad    int             `json:"sdCsPad"`    // -1 if none
	HasCamera  bool            `json:"hasCamera"`
	LDRPad     int             `json:"ldrPad"` // -1 if none
	LEDX       float32         `json:"ledX"`   // Onboard status LED position (0,0 = default)
	LEDY       float32         `json:"ledY"`
	LEDColor   string          `json:"ledColor,omitempty"`
}

// OnboardSpecForBoard returns the integrated onboard hardware specification for any of the 29
// catalog boards (or a custom board's embedded OnboardSpec).
func OnboardSpecForBoard(b *BoardDef) OnboardHardware {
	if b == nil {
		return OnboardHardware{SpeakerPad: -1, SDCSPad: -1, LDRPad: -1}
	}
	if b.Onboard != nil {
		return *b.Onboard
	}
	hw := OnboardHardware{SpeakerPad: -1, SDCSPad: -1, LDRPad: -1}
	switch strings.ToLower(b.ID) {
	case "esp32cyd", "esp32-cyd":
		hw.Display = &OnboardDisplay{
			Kind:       "ili9341",
			X:          26,
			Y:          16,
			W:          224,
			H:          168,
			WidthPx:    320,
			HeightPx:   240,
			CSPad:      15,
			DCPad:      2,
			BLPad:      21,
			TouchCSPad: 33,
			TouchIRQ:   36,
		}
		hw.RGB = &OnboardRGB{X: 289, Y: 24, RPad: 4, GPad: 16, BPad: 17, DINPad: -1, ActiveLow: true}
		hw.Buttons = []OnboardButton{
			{ID: "board-boot", Label: "BOOT", Pad: 0, ActiveLow: true, X: 277, Y: 68, W: 24, H: 14},
		}
		hw.LDRPad = 34
		hw.SpeakerPad = 26
		hw.SDCSPad = 5

	case "esp32s3cyd", "es3c28p", "es3n28p", "esp32-s3-cyd":
		// LCDWIKI 2.8" ESP32-S3 Display (ES3C28P): ILI9341V SPI TFT + FT6336G I2C Touch + WS2812 RGB + I2S Audio + SD
		hw.Display = &OnboardDisplay{
			Kind:         "ili9341",
			X:            26,
			Y:            16,
			W:            224,
			H:            168,
			WidthPx:      320,
			HeightPx:     240,
			CSPad:        10,
			DCPad:        46,
			BLPad:        45,
			TouchCSPad:   -1,
			TouchI2CAddr: 0x38, // FT6336G I2C capacitive touch (SDA=IO16, SCL=IO15, INT=IO17, RST=IO18)
			TouchIRQ:     17,
		}
		hw.RGB = &OnboardRGB{X: 289, Y: 24, RPad: -1, GPad: -1, BPad: -1, DINPad: 42}
		hw.Buttons = []OnboardButton{
			{ID: "board-boot", Label: "BOOT", Pad: 0, ActiveLow: true, X: 277, Y: 68, W: 24, H: 14},
		}
		hw.SpeakerPad = 8
		hw.SDCSPad = 47

	case "m5stack-core":
		hw.Display = &OnboardDisplay{
			Kind:       "ili9341",
			X:          18,
			Y:          22,
			W:          152,
			H:          112,
			WidthPx:    320,
			HeightPx:   240,
			CSPad:      14,
			DCPad:      27,
			BLPad:      32,
			TouchCSPad: -1,
			TouchIRQ:   -1,
		}
		hw.Buttons = []OnboardButton{
			{ID: "btn-a", Label: "A", Pad: 39, ActiveLow: true, X: 26, Y: 145, W: 36, H: 18},
			{ID: "btn-b", Label: "B", Pad: 38, ActiveLow: true, X: 76, Y: 145, W: 36, H: 18},
			{ID: "btn-c", Label: "C", Pad: 37, ActiveLow: true, X: 126, Y: 145, W: 36, H: 18},
		}
		hw.SpeakerPad = 25
		hw.SDCSPad = 4

	case "m5stack-cardputer":
		hw.Display = &OnboardDisplay{
			Kind:       "st7789",
			X:          16,
			Y:          20,
			W:          136,
			H:          74,
			WidthPx:    240,
			HeightPx:   135,
			CSPad:      37,
			DCPad:      34,
			BLPad:      38,
			TouchCSPad: -1,
			TouchIRQ:   -1,
		}
		hw.SpeakerPad = 42
		hw.SDCSPad = 12

	case "badger2350":
		hw.Display = &OnboardDisplay{
			Kind:       "epaper",
			X:          20,
			Y:          26,
			W:          216,
			H:          92,
			WidthPx:    296,
			HeightPx:   128,
			CSPad:      17,
			DCPad:      20,
			BLPad:      -1,
			TouchCSPad: -1,
			TouchIRQ:   -1,
		}
		hw.Buttons = []OnboardButton{
			{ID: "btn-a", Label: "A", Pad: 12, ActiveLow: true, X: 33, Y: 131, W: 30, H: 22},
			{ID: "btn-b", Label: "B", Pad: 13, ActiveLow: true, X: 73, Y: 131, W: 30, H: 22},
			{ID: "btn-c", Label: "C", Pad: 14, ActiveLow: true, X: 113, Y: 131, W: 30, H: 22},
			{ID: "btn-up", Label: "UP", Pad: 15, ActiveLow: true, X: 153, Y: 131, W: 30, H: 22},
			{ID: "btn-dn", Label: "DN", Pad: 11, ActiveLow: true, X: 193, Y: 131, W: 30, H: 22},
		}
		hw.LEDX, hw.LEDY, hw.LEDColor = 254, 22, "#39d353"

	case "galactic-unicorn":
		hw.Display = &OnboardDisplay{
			Kind:       "matrix53x11",
			X:          16,
			Y:          22,
			W:          258,
			H:          52,
			WidthPx:    53,
			HeightPx:   11,
			CSPad:      -1,
			DCPad:      -1,
			BLPad:      -1,
			TouchCSPad: -1,
			TouchIRQ:   -1,
		}
		hw.Buttons = []OnboardButton{
			{ID: "btn-a", Label: "A", Pad: 0, ActiveLow: true, X: 67, Y: 84, W: 30, H: 21},
			{ID: "btn-b", Label: "B", Pad: 1, ActiveLow: true, X: 117, Y: 84, W: 30, H: 21},
			{ID: "btn-c", Label: "C", Pad: 3, ActiveLow: true, X: 167, Y: 84, W: 30, H: 21},
			{ID: "btn-d", Label: "D", Pad: 6, ActiveLow: true, X: 217, Y: 84, W: 30, H: 21},
		}
		hw.SpeakerPad = 22

	case "microbit":
		hw.Display = &OnboardDisplay{
			Kind:       "matrix5x5",
			X:          67,
			Y:          34,
			W:          70,
			H:          70,
			WidthPx:    5,
			HeightPx:   5,
			CSPad:      -1,
			DCPad:      -1,
			BLPad:      -1,
			TouchCSPad: -1,
			TouchIRQ:   -1,
			RowPads:    []int{21, 22, 15, 24, 19},
			ColPads:    []int{28, 11, 31, 37, 30},
		}
		hw.Buttons = []OnboardButton{
			{ID: "btn-a", Label: "A", Pad: 14, ActiveLow: true, X: 14, Y: 54, W: 28, H: 36},
			{ID: "btn-b", Label: "B", Pad: 23, ActiveLow: true, X: 162, Y: 54, W: 28, H: 36},
		}
		hw.SpeakerPad = 0

	case "esp32cam", "esp32-cam":
		hw.HasCamera = true
		hw.SDCSPad = 13
		hw.LEDX, hw.LEDY, hw.LEDColor = 83, 40, "#fff4b8"

	case "xiao-esp32s3-sense":
		hw.HasCamera = true
		hw.SDCSPad = 21
		hw.LEDX, hw.LEDY, hw.LEDColor = 56, 29, "#f5a623"

	case "esp32":
		hw.Buttons = []OnboardButton{{ID: "board-boot", Label: "BOOT", Pad: 0, ActiveLow: true, X: 76, Y: 196, W: 24, H: 12}}
		hw.LEDX, hw.LEDY, hw.LEDColor = 92, 124, "#4da3ff"

	case "esp32s3":
		hw.RGB = &OnboardRGB{X: 35, Y: 157, RPad: -1, GPad: -1, BPad: -1, DINPad: 48}
		hw.Buttons = []OnboardButton{{ID: "board-boot", Label: "BOOT", Pad: 0, ActiveLow: true, X: 23, Y: 211, W: 24, H: 12}}

	case "esp32c3", "esp32c6", "esp32h2":
		hw.RGB = &OnboardRGB{X: 77, Y: 87.5, RPad: -1, GPad: -1, BPad: -1, DINPad: 8}
		hw.Buttons = []OnboardButton{{ID: "board-boot", Label: "BOOT", Pad: 9, ActiveLow: true, X: 17, Y: 157, W: 24, H: 12}}

	case "esp32p4":
		hw.Buttons = []OnboardButton{{ID: "board-boot", Label: "BOOT", Pad: 35, ActiveLow: true, X: 23, Y: 211, W: 24, H: 12}}
		hw.LEDX, hw.LEDY, hw.LEDColor = 35, 157, "#4da3ff"

	case "esp32c3supermini":
		hw.Buttons = []OnboardButton{{ID: "board-boot", Label: "BOOT", Pad: 9, ActiveLow: true, X: 44, Y: 74, W: 24, H: 12}}
		hw.LEDX, hw.LEDY, hw.LEDColor = 58, 29, "#4da3ff"

	case "xiao-esp32c3":
		hw.Buttons = []OnboardButton{{ID: "board-boot", Label: "BOOT", Pad: 9, ActiveLow: true, X: 37, Y: 69, W: 24, H: 12}}

	case "xiao-esp32s3":
		hw.Buttons = []OnboardButton{{ID: "board-boot", Label: "BOOT", Pad: 0, ActiveLow: true, X: 37, Y: 69, W: 24, H: 12}}
		hw.LEDX, hw.LEDY, hw.LEDColor = 51, 21, "#f5a623"

	case "xiao-esp32c6":
		hw.Buttons = []OnboardButton{{ID: "board-boot", Label: "BOOT", Pad: 9, ActiveLow: true, X: 37, Y: 69, W: 24, H: 12}}
		hw.LEDX, hw.LEDY, hw.LEDColor = 51, 21, "#f5a623"

	case "xiao-rp2040":
		hw.RGB = &OnboardRGB{X: 56, Y: 26, RPad: -1, GPad: -1, BPad: -1, DINPad: 12}

	case "blackpill":
		hw.Buttons = []OnboardButton{{ID: "board-key", Label: "KEY", Pad: 0, ActiveLow: true, X: 38, Y: 153, W: 24, H: 12}}
		hw.LEDX, hw.LEDY, hw.LEDColor = 36, 188, "#4da3ff"

	case "bluepill":
		hw.LEDX, hw.LEDY, hw.LEDColor = 36, 188, "#39d353"

	case "pico", "pico2", "picow":
		hw.LEDX, hw.LEDY, hw.LEDColor = 22.5, 25.5, "#39d353"

	case "nano", "nano-esp32":
		hw.LEDX, hw.LEDY, hw.LEDColor = 154, 39, "#f5a623"
	}
	return hw
}

// XPT2046 simulates touch input for both XPT2046 resistive SPI (ESP32 CYD) and FT6336G I2C capacitive (ESP32-S3 ES3C28P).
// Normalised touch coordinates (tx, ty) in [0..1] map to 12-bit SPI ADC readings or FT6336G pixel registers.
type XPT2046 struct {
	Touching     bool
	NormX        float32 // 0..1
	NormY        float32 // 0..1
	lastCmd      byte
	i2cActive    bool
	i2cWriteMode bool
	i2cRegSet    bool
	i2cReg       byte
}

// FT6336HandleI2C emulates the FocalTech FT6336G I2C capacitive touch controller at 7-bit address `addr` (0x38).
func (x *XPT2046) FT6336HandleI2C(addr uint8, op, data uint32, widthPx, heightPx int) (uint32, bool) {
	if addr == 0 {
		return 0, false
	}
	switch op {
	case I2COpStart:
		a7 := byte((data >> 1) & 0x7F)
		if a7 == addr {
			x.i2cActive = true
			x.i2cWriteMode = (data & 1) == 0
			x.i2cRegSet = false
			return 1, true
		}
		x.i2cActive = false
		return 0, false
	case I2COpStop:
		if x.i2cActive {
			x.i2cActive = false
			return 0, true
		}
		return 0, false
	case I2COpWrite:
		if !x.i2cActive {
			return 0, false
		}
		if !x.i2cRegSet {
			x.i2cReg = byte(data & 0xFF)
			x.i2cRegSet = true
		}
		return 1, true
	case I2COpRead:
		if !x.i2cActive {
			return 0, false
		}
		reg := x.i2cReg
		x.i2cReg++
		if widthPx <= 0 {
			widthPx = 320
		}
		if heightPx <= 0 {
			heightPx = 240
		}
		px := uint16(min(widthPx-1, max(0, int(x.NormX*float32(widthPx)))))
		py := uint16(min(heightPx-1, max(0, int(x.NormY*float32(heightPx)))))
		switch reg {
		case 0x02: // TD_STATUS: number of active touch points (0 or 1)
			if x.Touching {
				return 1, true
			}
			return 0, true
		case 0x03: // P1_XH: event flag (0x80=Contact) | X[11:8]
			if !x.Touching {
				return 0x40, true
			}
			return uint32(0x80 | byte((px>>8)&0x0F)), true
		case 0x04: // P1_XL: X[7:0]
			return uint32(px & 0xFF), true
		case 0x05: // P1_YH: touch ID 0 | Y[11:8]
			return uint32((py >> 8) & 0x0F), true
		case 0x06: // P1_YL: Y[7:0]
			return uint32(py & 0xFF), true
		case 0xA3: // Chip ID (FT6336G = 0x64)
			return 0x64, true
		case 0xA8: // FocalTech Vendor ID (0x11)
			return 0x11, true
		default:
			return 0, true
		}
	}
	return 0, false
}

// Transfer processes one SPI byte exchange with the XPT2046 touch controller.
func (x *XPT2046) Transfer(mosi byte) byte {
	// XPT2046 control byte has bit 7 = 1 (START)
	if mosi&0x80 != 0 {
		x.lastCmd = mosi
		return 0x00
	}
	// Channel select bits A2..A0 = (cmd >> 4) & 0x07:
	//   0x05 (0b101) -> X position (0xD0)
	//   0x01 (0b001) -> Y position (0x90)
	//   0x03 (0b011) -> Z1 pressure (0xB0)
	//   0x04 (0b100) -> Z2 pressure (0xC0)
	var adc uint16
	if x.Touching {
		switch (x.lastCmd >> 4) & 0x07 {
		case 0x05: // X
			adc = uint16(200 + x.NormX*3700)
		case 0x01: // Y
			adc = uint16(200 + x.NormY*3700)
		case 0x03: // Z1
			adc = 1800
		case 0x04: // Z2
			adc = 2200
		default:
			adc = 0
		}
	}
	// Return upper 7 bits first, then shift for subsequent byte
	out := byte((adc >> 5) & 0x7F)
	x.lastCmd = 0
	return out
}

// TransferSlice handles a multi-byte SPI transfer (e.g. 3-byte XPT2046 read: [cmd, 0x00, 0x00]).
func (x *XPT2046) TransferSlice(tx []byte) []byte {
	rx := make([]byte, len(tx))
	var pendingADC uint16
	byteIdx := 0
	for i, b := range tx {
		if b&0x80 != 0 {
			x.lastCmd = b
			byteIdx = 0
			pendingADC = 0
			if x.Touching {
				switch (b >> 4) & 0x07 {
				case 0x05: // X
					pendingADC = uint16(200 + x.NormX*3700)
				case 0x01: // Y
					pendingADC = uint16(200 + x.NormY*3700)
				case 0x03: // Z1
					pendingADC = 1800
				case 0x04: // Z2
					pendingADC = 2200
				}
			}
			rx[i] = 0
			continue
		}
		if byteIdx == 0 {
			// 12-bit value left-aligned into 15 bits (bit 15 is busy=0): [14:8] -> >>5
			rx[i] = byte((pendingADC >> 5) & 0x7F)
		} else if byteIdx == 1 {
			rx[i] = byte((pendingADC << 3) & 0xF8)
		}
		byteIdx++
	}
	return rx
}

// --- Custom User Board Registry (board.json / .lioside/boards/*.json) ---

var (
	customBoardsMu sync.RWMutex
	customBoards   = map[string]*BoardDef{}
)

// RegisterCustomBoard registers a user-defined board at runtime (cannot overwrite built-in catalog boards).
func RegisterCustomBoard(def *BoardDef) error {
	if def == nil || strings.TrimSpace(def.ID) == "" {
		return fmt.Errorf("custom board requires non-empty id")
	}
	id := strings.ToLower(strings.TrimSpace(def.ID))
	for _, b := range loadCatalog().Boards {
		if strings.EqualFold(b.ID, id) {
			return fmt.Errorf("cannot overwrite built-in board %q", id)
		}
	}
	cp := *def
	cp.ID = id
	if cp.Name == "" {
		cp.Name = cp.ID
	}
	if cp.Family == "" {
		cp.Family = familyForChip(cp.Chip)
	}
	if cp.EngineFile == "" {
		cp.EngineFile = engineFileForFamily(cp.Family)
	}
	if cp.VCCmV == 0 {
		if cp.Family == "avr" {
			cp.VCCmV = 5000
		} else {
			cp.VCCmV = 3300
		}
	}
	if cp.Width <= 0 {
		cp.Width = 140
	}
	if cp.Height <= 0 {
		cp.Height = 200
	}
	if cp.SVG == "" {
		cp.SVG = generateCustomBoardSVG(&cp)
	}
	cp.Custom = true

	customBoardsMu.Lock()
	customBoards[id] = &cp
	customBoardsMu.Unlock()
	return nil
}

// LoadCustomBoards scans `<projectDir>/board.json` and `<projectDir>/.lioside/boards/*.json`
// and registers any custom board definitions found.
func LoadCustomBoards(projectDir string) []string {
	if projectDir == "" {
		return nil
	}
	var paths []string
	if p := filepath.Join(projectDir, "board.json"); fileExists(p) {
		paths = append(paths, p)
	}
	if matches, err := filepath.Glob(filepath.Join(projectDir, ".lioside", "boards", "*.json")); err == nil {
		paths = append(paths, matches...)
	}
	var loaded []string
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var def BoardDef
		if err := json.Unmarshal(raw, &def); err != nil {
			continue
		}
		if err := RegisterCustomBoard(&def); err == nil {
			loaded = append(loaded, def.ID)
		}
	}
	return loaded
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func familyForChip(chip string) string {
	c := strings.ToLower(chip)
	switch {
	case strings.Contains(c, "esp32"):
		return "esp"
	case strings.Contains(c, "rp2040") || strings.Contains(c, "rp2350"):
		return "rp2040"
	case strings.Contains(c, "stm32"):
		return "stm32"
	case strings.Contains(c, "nrf52"):
		return "nrf52"
	default:
		return "avr"
	}
}

func engineFileForFamily(fam string) string {
	switch fam {
	case "esp":
		return "esp.wasm"
	case "rp2040":
		return "rp2040.wasm"
	case "stm32":
		return "stm32.wasm"
	case "nrf52":
		return "nrf52.wasm"
	default:
		return "avr.wasm"
	}
}

func generateCustomBoardSVG(b *BoardDef) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f">`, b.Width, b.Height, b.Width, b.Height)
	fmt.Fprintf(&sb, `<rect x="2" y="2" width="%.0f" height="%.0f" rx="6" fill="#18362a" stroke="#34d399" stroke-width="1.5"/>`, b.Width-4, b.Height-4)
	fmt.Fprintf(&sb, `<text x="%.1f" y="22" font-size="8" font-weight="700" text-anchor="middle" fill="#e2e8f0">%s</text>`, b.Width/2, b.Name)
	for _, p := range b.Pins {
		fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="3.6" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="1.8" fill="#1e222a"/>`, p.X, p.Y, p.X, p.Y)
	}
	sb.WriteString(`</svg>`)
	return sb.String()
}

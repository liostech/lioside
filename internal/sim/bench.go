package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// PartPinDef describes a connection pin on a 2D component.
type PartPinDef struct {
	Name string  `json:"name"`
	X    float32 `json:"x"`
	Y    float32 `json:"y"`
	Kind string  `json:"kind"` // "io", "vcc", "gnd", "analog", "i2c", "spi"
}

// PartSpec defines a component type available in the 2D workbench palette (loaded from Lioslab's official catalog).
type PartSpec struct {
	Type         string            `json:"type"`
	Name         string            `json:"name"`
	Category     string            `json:"category"`
	Width        float32           `json:"width"`
	Height       float32           `json:"height"`
	SVG          string            `json:"svg"`
	Pins         []PartPinDef      `json:"pins"`
	DefaultProps map[string]string `json:"defaultProps"`
}

// PartInstance is one placed component on the 2D workbench (saved in lioslab.json).
type PartInstance struct {
	ID     string            `json:"id"`
	Type   string            `json:"type"`
	Label  string            `json:"label,omitempty"`
	X      float32           `json:"x"`
	Y      float32           `json:"y"`
	Rotate int               `json:"rotate,omitempty"` // 0, 90, 180, 270 degrees clockwise
	Props  map[string]string `json:"props,omitempty"`
	// Live interactive state (not persisted)
	Pressed    bool                `json:"-"` // button / switch / relay energized / transistor conducting / digital sensor triggered
	Value      float32             `json:"-"` // 0..100 for pot/sensors, cm for hcsr04, temp for dht22, angle 0..360 for servo/motor/stepper
	Brightness float32             `json:"-"` // 0..1 computed LED brightness
	R, G, B    float32             `json:"-"` // independent color channels (RGB LED: R/G/B; Traffic Light: R/G/Yellow)
	SegMask    uint16              `json:"-"` // 7-segment (bits 0..7 = A..G,DP) or LED bar graph (bits 0..9)
	Speed      float32             `json:"-"` // DC motor speed (-1..+1, sign = direction)
	ActiveHz   float32             `json:"-"` // buzzer tone estimate
	ProbeLevel uint8               `json:"-"` // logic-probe / multimeter live level
	ProbeMV    uint16              `json:"-"` // logic-probe / multimeter live millivolts
	Warning    string              `json:"-"` // overcurrent / contention alert
	DrivenPins map[string]PinState `json:"-"` // output pins driven by active drivers/ICs (L298N, DRV8833, 74HC595, logic gates)
	stepPhase  int                 `json:"-"` // last stepper 4-phase excitation index / coil mask
	prevClk    bool                `json:"-"` // previous clock edge (A4988 STEP / 74HC595 SHCP)
	prevLatch  bool                `json:"-"` // previous latch edge (74HC595 STCP)
	shiftReg   uint8               `json:"-"` // 74HC595 shift register state
	latchReg   uint8               `json:"-"` // 74HC595 latched output state
}

// Wire connects two terminals formatted as "<owner>.<pin>" (e.g. "board.GPIO2" -> "led1.A").
type Wire struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Color string `json:"color,omitempty"`
	Via   []Pt   `json:"via,omitempty"` // manual orthogonal waypoints (matching Lioslab web lioslab.json)
}

// Diagram is the Lioslab-compatible 2D circuit file persisted as `<project>/lioslab.json`.
type Diagram struct {
	Version     int             `json:"version"`
	Board       string          `json:"board"`
	BoardX      float32         `json:"boardX,omitempty"`      // World X position of the board
	BoardY      float32         `json:"boardY,omitempty"`      // World Y position of the board
	BoardRotate int             `json:"boardRotate,omitempty"` // 0, 90, 180, 270 degrees clockwise
	Parts       []*PartInstance `json:"parts"`
	Wires       []Wire          `json:"wires"`
}

// PartCatalog returns all 115 official Lioslab 2D components with their exact SVG artwork & pin layouts.
func PartCatalog() []PartSpec {
	return loadCatalog().Parts
}

// PartSpecByType returns the catalog entry for partType (handling convenient aliases).
func PartSpecByType(partType string) (PartSpec, bool) {
	t := strings.ToLower(strings.TrimSpace(partType))
	t = strings.TrimPrefix(t, "lioslab-")
	t = strings.TrimPrefix(t, "wokwi-")
	aliases := map[string]string{
		"piezo":          "buzzer",
		"piezo-buzzer":   "buzzer",
		"active-buzzer":  "buzzer",
		"passive-buzzer": "buzzer",
		"speaker-buzzer": "buzzer",
		"pushbutton":     "button",
		"push-button":    "button",
		"tact-switch":    "button",
		"btn":            "button",
		"switch":         "slide-switch",
		"slideswitch":    "slide-switch",
		"pot":            "potentiometer",
		"trimmer":        "potentiometer",
		"oled":           "ssd1306",
		"oled128x64":     "ssd1306",
		"tft":            "st7789",
		"lcd":            "lcd1602",
		"lcd16x2":        "lcd1602",
		"hcsr04":         "hc-sr04",
		"ultrasonic":     "hc-sr04",
		"neopixel":       "ws2812",
		"ws2812b":        "ws2812",
		"rgb":            "rgb-led",
		"rgbled":         "rgb-led",
		"dc-motor":       "motor",
		"dcmotor":        "motor",
		"dht":            "dht22",
	}
	if a, ok := aliases[t]; ok {
		t = a
	}
	for _, s := range PartCatalog() {
		if s.Type == t {
			return s, true
		}
	}
	return PartSpec{}, false
}

// AllPartTypes returns all valid canonical component type IDs from the catalog.
func AllPartTypes() []string {
	cat := PartCatalog()
	out := make([]string, 0, len(cat))
	for _, s := range cat {
		out = append(out, s.Type)
	}
	return out
}

// DefaultDiagram creates a starter 2D workbench with the board and one pre-wired status LED.
func DefaultDiagram(boardID string) *Diagram {
	b := BoardByID(boardID)
	ledPin := b.LEDName
	if ledPin == "" {
		// Pick first IO pin if board has no dedicated onboard LED
		for _, p := range b.Pins {
			if p.Kind == PinIO {
				ledPin = p.Name
				break
			}
		}
	}
	gndPin := "GND"
	if _, ok := b.FindPin("GND"); !ok {
		for _, p := range b.Pins {
			if p.Kind == PinGND {
				gndPin = p.Name
				break
			}
		}
	}
	return &Diagram{
		Version: 1,
		Board:   b.ID,
		Parts: []*PartInstance{
			{
				ID:    "led1",
				Type:  "led",
				Label: "LED",
				X:     b.Width + 70,
				Y:     30,
				Props: map[string]string{"color": "green"},
			},
			{
				ID:    "resistor1",
				Type:  "resistor",
				Label: "Resistor",
				X:     b.Width + 60,
				Y:     120,
				Props: map[string]string{"resistance": "220"},
			},
		},
		Wires: []Wire{
			{From: "board." + ledPin, To: "led1.A", Color: "#98c379"},
			{From: "led1.K", To: "resistor1.1", Color: "#e5c07b"},
			{From: "resistor1.2", To: "board." + gndPin, Color: "#6b7280"},
		},
	}
}

// DiagramPath returns `<projectDir>/lioslab.json`.
func DiagramPath(projectDir string) string {
	return filepath.Join(projectDir, "lioslab.json")
}

// LoadDiagram loads `<projectDir>/lioslab.json` or returns a sensible DefaultDiagram for fallbackBoard.
func LoadDiagram(projectDir, fallbackBoard string) *Diagram {
	if projectDir != "" {
		if raw, err := os.ReadFile(DiagramPath(projectDir)); err == nil {
			var d Diagram
			if json.Unmarshal(raw, &d) == nil && d.Board != "" {
				for _, p := range d.Parts {
					if p.Type == "potentiometer" && p.Value == 0 {
						p.Value = 50
					}
					if p.Type == "hcsr04" && p.Value == 0 {
						p.Value = 45
					}
					if p.Type == "dht22" && p.Value == 0 {
						p.Value = 25
					}
				}
				return &d
			}
		}
	}
	return DefaultDiagram(fallbackBoard)
}

// SaveDiagram writes the 2D workbench layout (board, parts, wires) to `<projectDir>/lioslab.json`.
func SaveDiagram(projectDir string, d *Diagram) error {
	if projectDir == "" || d == nil {
		return nil
	}
	d.Version = 1
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(DiagramPath(projectDir), raw, 0o644)
}

// AddPart places a new component on the diagram with an auto-incremented ID and non-overlapping position.
func (d *Diagram) AddPart(partType string) (*PartInstance, bool) {
	spec, ok := PartSpecByType(partType)
	if !ok {
		return nil, false
	}
	canonType := spec.Type
	b := BoardByID(d.Board)
	n := 1
	for {
		cand := fmt.Sprintf("%s%d", strings.ReplaceAll(canonType, "-", ""), n)
		exists := false
		for _, p := range d.Parts {
			if p.ID == cand {
				exists = true
				break
			}
		}
		if !exists {
			props := make(map[string]string, len(spec.DefaultProps))
			for k, v := range spec.DefaultProps {
				props[k] = v
			}
			x, y := d.findFreePartSlot(b, spec)
			inst := &PartInstance{
				ID:    cand,
				Type:  canonType,
				Label: spec.Name,
				X:     x,
				Y:     y,
				Props: props,
			}
			switch canonType {
			case "potentiometer":
				inst.Value = 50
			case "hc-sr04":
				inst.Value = 45
			case "dht22", "bme280":
				inst.Value = 25
			}
			d.Parts = append(d.Parts, inst)
			return inst, true
		}
		n++
	}
}

// findFreePartSlot picks the first grid position to the right of the board that does not overlap any existing part.
func (d *Diagram) findFreePartSlot(b *BoardDef, spec PartSpec) (float32, float32) {
	w := spec.Width
	h := spec.Height
	if w < 48 {
		w = 48
	}
	if h < 48 {
		h = 48
	}
	const margin float32 = 24
	overlaps := func(x, y float32) bool {
		// Avoid overlapping the board itself (accounting for BoardX/BoardY & rotation)
		bb := RotatedBounds(d.BoardX, d.BoardY, b.Width, b.Height, d.BoardRotate)
		if x < bb.X+bb.W+margin && x+w+margin > bb.X && y < bb.Y+bb.H+margin && y+h+margin > bb.Y {
			return true
		}
		for _, p := range d.Parts {
			pw, ph := float32(60), float32(60)
			if ps, ok := PartSpecByType(p.Type); ok {
				if ps.Width > 0 {
					pw = ps.Width
				}
				if ps.Height > 0 {
					ph = ps.Height
				}
			}
			if x < p.X+pw+margin && x+w+margin > p.X && y < p.Y+ph+margin && y+h+margin > p.Y {
				return true
			}
		}
		return false
	}

	bb := RotatedBounds(d.BoardX, d.BoardY, b.Width, b.Height, d.BoardRotate)
	baseX := SnapGrid(bb.X+bb.W+60, 10)
	baseY := SnapGrid(max(float32(30), bb.Y), 10)
	for row := 0; row < 12; row++ {
		for col := 0; col < 3; col++ {
			cx := SnapGrid(baseX+float32(col)*170, 10)
			cy := SnapGrid(baseY+float32(row)*120, 10)
			if !overlaps(cx, cy) {
				return cx, cy
			}
		}
	}
	return baseX, SnapGrid(baseY+float32(len(d.Parts))*120, 10)
}

// NormalizeTerminal canonicalizes a board or component terminal string (accepting '.' or ':' separators
// and common pin aliases like board.GPIO4 -> board.IO4, buzzer1:pos -> buzzer1.+, or bare IO4 -> board.IO4).
func (d *Diagram) NormalizeTerminal(board *BoardDef, term string) (string, error) {
	raw := strings.TrimSpace(term)
	if raw == "" {
		return "", nil
	}
	if board == nil {
		board = BoardByID(d.Board)
	}
	// Accept ':' separator in addition to '.' (e.g. "board:4" or "buzzer1:+")
	sepIdx := strings.IndexAny(raw, ".:")
	if sepIdx < 0 {
		// Bare pin name: treat as board pin
		if bp, ok := board.FindPin(raw); ok {
			return "board." + bp.Name, nil
		}
		return "", fmt.Errorf("unknown board pin %q on %s", raw, board.ID)
	}
	owner := strings.TrimSpace(raw[:sepIdx])
	pinName := strings.TrimSpace(raw[sepIdx+1:])
	if strings.EqualFold(owner, "board") || strings.EqualFold(owner, board.ID) || strings.EqualFold(owner, "mcu") {
		if bp, ok := board.FindPin(pinName); ok {
			return "board." + bp.Name, nil
		}
		return "", fmt.Errorf("unknown board pin %q on %s", pinName, board.ID)
	}
	for _, p := range d.Parts {
		if strings.EqualFold(p.ID, owner) {
			spec, ok := PartSpecByType(p.Type)
			if !ok {
				return p.ID + "." + pinName, nil
			}
			// Exact case-insensitive pin match
			for _, sp := range spec.Pins {
				if strings.EqualFold(sp.Name, pinName) {
					return p.ID + "." + sp.Name, nil
				}
			}
			// Friendly terminal aliases (+/pos/sig/1, -/neg/gnd/2, anode/A, cathode/K, servo V+/PWM, power VCC/VDD/VIN)
			up := strings.ToUpper(pinName)
			var want []string
			switch up {
			case "SIG", "SIGNAL", "CTRL", "CONTROL", "PWM", "DATA", "DIN", "IN":
				want = []string{"PWM", "SIG", "DATA", "DIN", "IN", "+", "A", "W", "OUT"}
			case "VCC", "V+", "VDD", "VIN", "5V", "3V3", "3.3V", "PWR", "POWER":
				want = []string{"VCC", "V+", "VDD", "VIN", "+", "2"}
			case "+", "POS", "POSITIVE", "PLUS", "ANODE", "A":
				want = []string{"+", "A", "V+", "VCC", "SIG", "PWM", "IN", "1"}
			case "-", "NEG", "NEGATIVE", "MINUS", "GND", "GROUND", "VSS", "CATHODE", "K", "C", "COM":
				want = []string{"-", "GND", "VSS", "K", "C", "COM", "2"}
			case "1":
				want = []string{"1", "1a", "+", "A"}
			case "2":
				want = []string{"2", "2a", "-", "K", "C"}
			}
			for _, w := range want {
				for _, sp := range spec.Pins {
					if strings.EqualFold(sp.Name, w) {
						return p.ID + "." + sp.Name, nil
					}
				}
			}
			valid := make([]string, 0, len(spec.Pins))
			for _, sp := range spec.Pins {
				valid = append(valid, p.ID+"."+sp.Name)
			}
			return "", fmt.Errorf("unknown pin %q on %s (%s); valid terminals: %s", pinName, p.ID, p.Type, strings.Join(valid, ", "))
		}
	}
	return "", fmt.Errorf("unknown component %q in terminal %q", owner, raw)
}

// RemovePart removes a placed component and all wires attached to it.
func (d *Diagram) RemovePart(id string) {
	d.Parts = slices.DeleteFunc(d.Parts, func(p *PartInstance) bool { return p.ID == id })
	prefix := id + "."
	d.Wires = slices.DeleteFunc(d.Wires, func(w Wire) bool {
		return strings.HasPrefix(w.From, prefix) || strings.HasPrefix(w.To, prefix)
	})
}

// DuplicatePart clones an existing part offset cleanly on the 10px grid.
func (d *Diagram) DuplicatePart(id string) (*PartInstance, bool) {
	var src *PartInstance
	for _, p := range d.Parts {
		if p.ID == id {
			src = p
			break
		}
	}
	if src == nil {
		return nil, false
	}
	base := strings.TrimRight(src.ID, "0123456789")
	if base == "" {
		base = "part"
	}
	n := 1
	var nextID string
	for {
		cand := fmt.Sprintf("%s%d", base, n)
		taken := false
		for _, p := range d.Parts {
			if p.ID == cand {
				taken = true
				break
			}
		}
		if !taken {
			nextID = cand
			break
		}
		n++
	}
	props := make(map[string]string, len(src.Props))
	for k, v := range src.Props {
		props[k] = v
	}
	cp := &PartInstance{
		ID:     nextID,
		Type:   src.Type,
		Label:  src.Label,
		X:      SnapGrid(src.X+20, 10),
		Y:      SnapGrid(src.Y+20, 10),
		Rotate: src.Rotate,
		Props:  props,
		Value:  src.Value,
	}
	d.Parts = append(d.Parts, cp)
	return cp, true
}

// AddWire connects any two terminals (board<->part, part<->part, breadboard, etc.) without removing unrelated wires.
func (d *Diagram) AddWire(from, to, colorHex string) bool {
	return d.AddWireWithVia(from, to, colorHex, nil)
}

// AddWireWithVia connects two terminals with optional manual orthogonal waypoints.
func (d *Diagram) AddWireWithVia(from, to, colorHex string, via []Pt) bool {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	if from == "" || to == "" || from == to {
		return false
	}
	for _, w := range d.Wires {
		if (w.From == from && w.To == to) || (w.From == to && w.To == from) {
			return false
		}
	}
	if colorHex == "" {
		colorHex = defaultWireColor(from, to)
	}
	var viaCopy []Pt
	if len(via) > 0 {
		viaCopy = make([]Pt, len(via))
		copy(viaCopy, via)
	}
	d.Wires = append(d.Wires, Wire{From: from, To: to, Color: colorHex, Via: viaCopy})
	return true
}

// SetWire replaces the wire(s) attached to partPin with a connection to targetTerm (any board or component pin).
// Passing targetTerm == "" removes any wire attached to partPin.
func (d *Diagram) SetWire(partPin, targetTerm, colorHex string) {
	d.Wires = slices.DeleteFunc(d.Wires, func(w Wire) bool {
		return w.From == partPin || w.To == partPin
	})
	if strings.TrimSpace(targetTerm) == "" || targetTerm == partPin {
		return
	}
	if colorHex == "" {
		colorHex = defaultWireColor(partPin, targetTerm)
	}
	d.Wires = append(d.Wires, Wire{From: targetTerm, To: partPin, Color: colorHex})
}

// ConnectedBoardPin returns the first terminal (board.* or other part.*) wired to partPin, or "".
func (d *Diagram) ConnectedBoardPin(partPin string) string {
	for _, w := range d.Wires {
		if w.To == partPin {
			return w.From
		}
		if w.From == partPin {
			return w.To
		}
	}
	return ""
}

func defaultWireColor(a, b string) string {
	u := strings.ToUpper(a + " " + b)
	switch {
	case strings.Contains(u, "GND") || strings.Contains(u, ".C") || strings.Contains(u, ".-"):
		return "#6b7280"
	case strings.Contains(u, "VCC") || strings.Contains(u, "5V") || strings.Contains(u, "3V3") || strings.Contains(u, "VBUS"):
		return "#e06c75"
	case strings.Contains(u, "SDA") || strings.Contains(u, "MOSI"):
		return "#61afef"
	case strings.Contains(u, "SCL") || strings.Contains(u, "SCK"):
		return "#e5c07b"
	default:
		return "#98c379"
	}
}

// Bench coordinates the live Lioslab WASM Engine, 2D Diagram, Virtual Displays, Netlist, and Logic Analyzer.
type Bench struct {
	mu      sync.Mutex
	Diagram *Diagram
	Board   *BoardDef
	Engine  *Engine

	// Live peripheral controllers
	OLED    *SSD1306
	TFT     *SPITFT
	PinSnap []PinState

	// Logic analyzer history
	WatchedPins []string
	Samples     []LogicSample

	// Time-travel snapshots (sparse 16 KB page copy-on-write store, capped at 16 MB total)
	Snapshots SnapshotStore

	// UART callback
	OnUARTByte func(uart uint32, b byte)

	// Per-pad external pin drive cache (avoids redundant WASM SetPinExt FFI calls when unchanged)
	lastExtDrive map[int]uint32
	// Virtual Wi-Fi / LAN, Bluetooth / BLE, Audio (I2S), Camera (OV2640), and Folder-Mounted SD Card
	Net    *VirtualNet
	BT     *VirtualBT
	Audio  *VirtualAudio
	Camera *VirtualCamera
	SD     *VirtualSDCard

	// Integrated onboard board hardware (displays, XPT2046 touch, buttons, RGB LED, 5x5 matrix, LDR, speaker)
	Onboard         OnboardHardware
	Touch           XPT2046
	BoardBtnPressed map[string]bool
	BoardRGB        [3]float32
	BoardMatrix5x5  [25]bool
	BoardLDR        float32 // 0 (dark) .. 100 (bright), default 50

	prevPinSnap []PinState
	forceEval   bool
}

// MarkDirty forces the next SyncStep to re-evaluate the 2D component netlist (e.g. after editing wires or controls).
func (b *Bench) MarkDirty() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.forceEval = true
	b.mu.Unlock()
}

// ResetLiveState clears all live electrical/visual outputs (pins, LEDs, motor speed, buzzer, waveforms)
// when the simulation is stopped or reset back to power-on.
func (b *Bench) ResetLiveState() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.PinSnap)
	b.prevPinSnap = nil
	b.lastExtDrive = nil
	b.Samples = nil
	b.forceEval = true
	b.BoardRGB = [3]float32{}
	b.BoardMatrix5x5 = [25]bool{}
	b.Touch.Touching = false
	for k := range b.BoardBtnPressed {
		b.BoardBtnPressed[k] = false
	}
	if b.Diagram != nil {
		for _, p := range b.Diagram.Parts {
			p.Speed = 0
			p.Brightness = 0
			p.R, p.G, p.B = 0, 0, 0
			p.SegMask = 0
			p.ActiveHz = 0
			p.ProbeLevel = LevelZ
			p.ProbeMV = 0
			p.Warning = ""
			p.DrivenPins = nil
			if p.Type == "relay" {
				p.Pressed = false
			}
			if p.Type == "servo" || p.Type == "stepper" || p.Type == "a4988" || p.Type == "motor" {
				p.Value = 0
			}
		}
	}
	if b.OLED != nil {
		b.OLED = NewSSD1306(0x3C)
	}
	if b.TFT != nil {
		b.TFT = NewSPITFT(240, 240)
	}
	if b.Net != nil {
		b.Net.Reset()
	}
	if b.BT != nil {
		b.BT.Reset()
	}
}

// TerminalMillivoltsLocked resolves the live voltage (mV) at a board or part terminal (caller holds b.mu).
func (b *Bench) TerminalMillivoltsLocked(term string) (int, bool) {
	if b == nil || b.Board == nil {
		return 0, false
	}
	if strings.HasPrefix(term, "board.") {
		name := strings.TrimPrefix(term, "board.")
		bp, ok := b.Board.FindPin(name)
		if !ok {
			return 0, false
		}
		if bp.Pad >= 0 && bp.Pad < len(b.PinSnap) {
			ps := b.PinSnap[bp.Pad]
			if ps.Mode == ModeDisabled {
				return 0, false
			}
			if ps.Millivolts > 0 {
				return int(ps.Millivolts), true
			}
			if ps.Level == LevelHigh {
				return int(b.Board.VCCmV), true
			}
			if ps.Level == LevelLow {
				return 0, true
			}
			return 0, false
		}
		if bp.Kind == PinGND {
			return 0, true
		}
		if bp.Kind == PinVCC {
			if bp.RailMV > 0 {
				return bp.RailMV, true
			}
			return int(b.Board.VCCmV), true
		}
		return 0, false
	}
	// Resolve via direct wire to board if present
	if peer := b.Diagram.ConnectedBoardPin(term); strings.HasPrefix(peer, "board.") {
		return b.TerminalMillivoltsLocked(peer)
	}
	return 0, false
}

// NewBench builds a live 2D workbench controller for diagram.
func NewBench(d *Diagram) *Bench {
	if d == nil {
		d = DefaultDiagram("uno")
	}
	b := BoardByID(d.Board)
	watched := []string{}
	if b.LEDName != "" {
		watched = append(watched, b.LEDName)
	}
	for _, p := range b.Pins {
		up := strings.ToUpper(p.Name)
		if p.Kind == PinIO && p.Pad >= 0 && up != "NC" && up != "RESET" && up != "RST" && up != "EN" && len(watched) < 6 && !slices.Contains(watched, p.Name) {
			watched = append(watched, p.Name)
		}
	}
	onboard := OnboardSpecForBoard(b)
	bench := &Bench{
		Diagram:         d,
		Board:           b,
		WatchedPins:     watched,
		Net:             NewVirtualNet(),
		BT:              NewVirtualBT(),
		Audio:           NewVirtualAudio(),
		Camera:          NewVirtualCamera(),
		SD:              NewVirtualSDCard(),
		Onboard:         onboard,
		BoardBtnPressed: map[string]bool{},
		BoardLDR:        50,
	}
	if onboard.Display != nil && (onboard.Display.Kind == "ili9341" || onboard.Display.Kind == "st7789" || onboard.Display.Kind == "epaper") {
		bench.TFT = NewSPITFT(onboard.Display.WidthPx, onboard.Display.HeightPx)
	}
	return bench
}

// SetBoardButton sets an onboard physical button (BOOT, A, B, C, KEY, UP, DN) pressed/released state.
func (b *Bench) SetBoardButton(id string, pressed bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.BoardBtnPressed == nil {
		b.BoardBtnPressed = map[string]bool{}
	}
	b.BoardBtnPressed[id] = pressed
	b.forceEval = true
	b.mu.Unlock()
}

// SetTouch updates the XPT2046 resistive touchscreen contact and normalized coordinates (0..1).
func (b *Bench) SetTouch(touching bool, normX, normY float32) {
	if b == nil {
		return
	}
	if normX < 0 {
		normX = 0
	} else if normX > 1 {
		normX = 1
	}
	if normY < 0 {
		normY = 0
	} else if normY > 1 {
		normY = 1
	}
	b.mu.Lock()
	b.Touch.Touching = touching
	b.Touch.NormX = normX
	b.Touch.NormY = normY
	b.forceEval = true
	b.mu.Unlock()
}

// HasCamera reports whether the active board has an onboard OV2640 camera or a camera module is placed.
func (b *Bench) HasCamera() bool {
	if b == nil {
		return false
	}
	if b.Board != nil {
		id := strings.ToLower(b.Board.ID)
		if strings.Contains(id, "cam") || strings.Contains(id, "sense") {
			return true
		}
	}
	if b.Diagram != nil {
		for _, p := range b.Diagram.Parts {
			if p.Type == "ov2640-cam" || p.Type == "ov2640-module" {
				return true
			}
		}
	}
	return false
}

// HasSDCard reports whether the board has an onboard microSD slot, a placed SD module, or a mounted folder.
func (b *Bench) HasSDCard() bool {
	if b == nil {
		return false
	}
	if b.SD != nil && b.SD.Snapshot().MountedDir != "" {
		return true
	}
	if b.Board != nil {
		id := strings.ToLower(b.Board.ID)
		if strings.Contains(id, "cyd") || strings.Contains(id, "cam") || strings.Contains(id, "sense") || strings.Contains(id, "m5stack") || strings.Contains(id, "cardputer") {
			return true
		}
	}
	if b.Diagram != nil {
		for _, p := range b.Diagram.Parts {
			if p.Type == "sdcard" || p.Type == "cyd-sdcard" {
				return true
			}
		}
	}
	return false
}

// SDCardCSPad resolves the MCU pad index wired to an SD card's CS pin (or -1 if always selected).
func (b *Bench) SDCardCSPad() int {
	if b == nil || b.Board == nil {
		return -1
	}
	if b.Diagram != nil {
		for _, p := range b.Diagram.Parts {
			if p.Type == "sdcard" || p.Type == "cyd-sdcard" {
				term := b.Diagram.ConnectedBoardPin(p.ID + ".CS")
				if strings.HasPrefix(term, "board.") {
					if bp, ok := b.Board.FindPin(strings.TrimPrefix(term, "board.")); ok && bp.Pad >= 0 {
						return bp.Pad
					}
				}
			}
		}
	}
	// Onboard microSD slot CS defaults matching Lioslab boards.ts (esp32cyd=5, esp32cam=13, etc.)
	if b.Onboard.SDCSPad >= 0 {
		return b.Onboard.SDCSPad
	}
	return -1
}

// HasOLED reports whether the active circuit diagram includes an I2C OLED display.
func (b *Bench) HasOLED() bool {
	if b == nil || b.Diagram == nil {
		return false
	}
	for _, p := range b.Diagram.Parts {
		if p.Type == "ssd1306" || p.Type == "sh1106" {
			return true
		}
	}
	return false
}

// HasTFT reports whether the active board has an onboard TFT/e-paper screen OR an external SPI TFT part is placed.
func (b *Bench) HasTFT() bool {
	if b == nil {
		return false
	}
	if b.Onboard.Display != nil && (b.Onboard.Display.Kind == "ili9341" || b.Onboard.Display.Kind == "st7789" || b.Onboard.Display.Kind == "epaper") {
		return true
	}
	if b.Diagram == nil {
		return false
	}
	for _, p := range b.Diagram.Parts {
		switch p.Type {
		case "st7789", "st7789-320", "ili9341", "ili9341-touch", "st7735":
			return true
		}
	}
	return false
}

// AttachEngine binds a loaded Lioslab WASM Engine and wires its peripheral callbacks into Bench.
func (b *Bench) AttachEngine(eng *Engine) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Engine = eng
	b.Samples = nil
	b.Snapshots.Clear()
	b.lastExtDrive = nil
	if eng != nil {
		b.PinSnap = eng.ReadPinsInto(b.PinSnap)
		// Sync I2C peripheral ACK addresses (e.g. SSD1306 0x3C/0x3D), Wi-Fi SSID, Audio, Camera, and SD Card
		hasOLED := b.HasOLED()
		eng.SetI2CAddr(0x3C, hasOLED)
		eng.SetI2CAddr(0x3D, hasOLED)
		if b.Onboard.Display != nil && b.Onboard.Display.TouchI2CAddr != 0 {
			eng.SetI2CAddr(b.Onboard.Display.TouchI2CAddr, true)
		}
		if b.Net != nil {
			eng.SetWifiSSID(b.Net.Settings().SSID)
		}
		if b.Audio != nil {
			b.Audio.ApplyToEngine(eng)
		}
		if b.Camera != nil {
			b.Camera.SetEnabled(eng, b.HasCamera())
		}
		if b.SD != nil {
			b.SD.PushToEngine(eng, b.HasSDCard(), b.SDCardCSPad())
		}
	}
}

// EngineHooks returns the EngineHooks struct that connects WASM I2C/SPI/UART/Pin callbacks to this Bench.
func (b *Bench) EngineHooks() EngineHooks {
	return EngineHooks{
		OnUART: func(uart uint32, ch byte, _ uint64) {
			if b.OnUARTByte != nil {
				b.OnUARTByte(uart, ch)
			}
		},
		OnI2C: func(_ uint32, op, data uint32, _ uint64) uint32 {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.Onboard.Display != nil && b.Onboard.Display.TouchI2CAddr != 0 {
				if v, handled := b.Touch.FT6336HandleI2C(b.Onboard.Display.TouchI2CAddr, op, data, b.Onboard.Display.WidthPx, b.Onboard.Display.HeightPx); handled {
					return v
				}
			}
			if b.Camera != nil {
				if v, handled := b.Camera.HandleI2C(op, data); handled {
					return v
				}
			}
			if b.OLED == nil && b.HasOLED() {
				b.OLED = NewSSD1306(0x3C)
			}
			if b.OLED != nil {
				return b.OLED.HandleI2C(op, data)
			}
			return 0
		},
		OnSPI: func(_ uint32, mosi, bits uint32, _ uint64) uint32 {
			b.mu.Lock()
			defer b.mu.Unlock()
			// Route SPI to XPT2046 resistive touch controller when Touch CS is active LOW (e.g. CYD GPIO33)
			if b.isTouchCSActiveLocked() {
				if bits <= 8 {
					return uint32(b.Touch.Transfer(byte(mosi & 0xFF)))
				}
				if bits == 16 {
					hi := b.Touch.Transfer(byte((mosi >> 8) & 0xFF))
					lo := b.Touch.Transfer(byte(mosi & 0xFF))
					return (uint32(hi) << 8) | uint32(lo)
				}
			}
			if b.TFT == nil && b.HasTFT() {
				w, h := 240, 240
				if b.Onboard.Display != nil && b.Onboard.Display.WidthPx > 0 && b.Onboard.Display.HeightPx > 0 {
					w, h = b.Onboard.Display.WidthPx, b.Onboard.Display.HeightPx
				}
				b.TFT = NewSPITFT(w, h)
			}
			if b.TFT != nil {
				dcHigh := b.spiDCIsHighLocked()
				if bits <= 8 {
					b.TFT.TransferByte(byte(mosi&0xFF), dcHigh)
				} else if bits == 16 {
					b.TFT.TransferByte(byte((mosi>>8)&0xFF), dcHigh)
					b.TFT.TransferByte(byte(mosi&0xFF), dcHigh)
				}
			}
			return 0xFF
		},
		OnPin: func(pin, state uint32, cycle uint64) {
			b.mu.Lock()
			defer b.mu.Unlock()
			// Keep PinSnap level current during chronological event replay so SPI TFT DC pin reads stay cycle-accurate!
			if int(pin) >= 0 && int(pin) < len(b.PinSnap) {
				b.PinSnap[pin].Level = uint8(state & 0x03)
			}
			if bp, ok := b.Board.PinByPad(int(pin)); ok && slices.Contains(b.WatchedPins, bp.Name) {
				hz := uint64(16_000_000)
				if b.Engine != nil && b.Engine.ClockHz() > 0 {
					hz = uint64(b.Engine.ClockHz())
				}
				timeUs := (cycle * 1_000_000) / hz
				lvl := uint8(state & 1)
				b.Samples = append(b.Samples, LogicSample{TimeUs: timeUs, Pin: bp.Name, Level: lvl})
				if len(b.Samples) > 2000 {
					const keep = 1200
					copy(b.Samples, b.Samples[len(b.Samples)-keep:])
					clear(b.Samples[keep:])
					b.Samples = b.Samples[:keep]
				}
			}
		},
		OnNet: func(op, port uint32, data []byte) []byte {
			if b.Net == nil {
				return nil
			}
			return b.Net.HandleNet(op, port, data)
		},
		OnBT: func(op uint32, data []byte) []byte {
			if b.BT == nil {
				return nil
			}
			return b.BT.HandleBT(op, data)
		},
		OnAudio: func(op, bus uint32, buf []byte) uint32 {
			if b.Audio == nil {
				return 0
			}
			return b.Audio.HandleAudio(op, bus, buf)
		},
	}
}

func (b *Bench) isTouchCSActiveLocked() bool {
	if b.Onboard.Display != nil && b.Onboard.Display.TouchCSPad >= 0 && b.Onboard.Display.TouchCSPad < len(b.PinSnap) {
		if b.PinSnap[b.Onboard.Display.TouchCSPad].Level == LevelLow {
			return true
		}
	}
	if b.Diagram != nil {
		for _, p := range b.Diagram.Parts {
			if p.Type == "ili9341-touch" {
				term := b.Diagram.ConnectedBoardPin(p.ID + ".T_CS")
				if strings.HasPrefix(term, "board.") {
					if bp, ok := b.Board.FindPin(strings.TrimPrefix(term, "board.")); ok && bp.Pad >= 0 && bp.Pad < len(b.PinSnap) {
						if b.PinSnap[bp.Pad].Level == LevelLow {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func (b *Bench) spiDCIsHighLocked() bool {
	// Look up any placed SPI TFT's DC wire first
	for _, p := range b.Diagram.Parts {
		switch p.Type {
		case "st7789", "st7789-320", "ili9341", "ili9341-touch", "st7735":
			term := b.Diagram.ConnectedBoardPin(p.ID + ".DC")
			if strings.HasPrefix(term, "board.") {
				if bp, ok := b.Board.FindPin(strings.TrimPrefix(term, "board.")); ok && bp.Pad >= 0 && bp.Pad < len(b.PinSnap) {
					return b.PinSnap[bp.Pad].Level == LevelHigh
				}
			}
		}
	}
	// Fall back to onboard display DC pad (e.g. CYD GPIO2, M5Stack GPIO27, Cardputer GPIO34, Badger GP20)
	if b.Onboard.Display != nil && b.Onboard.Display.DCPad >= 0 && b.Onboard.Display.DCPad < len(b.PinSnap) {
		return b.PinSnap[b.Onboard.Display.DCPad].Level == LevelHigh
	}
	return true
}

// SyncStep runs one simulation slice (in cycles), propagates external inputs -> MCU,
// reads back PinState table, and evaluates placed 2D component states (LED brightness, faults, etc.).
func (b *Bench) SyncStep(ctx context.Context, cycles float64) (uint32, error) {
	b.mu.Lock()
	eng := b.Engine
	b.mu.Unlock()
	if eng == nil {
		return 0, nil
	}

	// 1. Push interactive inputs (buttons, switches, potentiometers) to MCU pads
	b.applyExternalInputs(ctx, eng)

	// 2. Step WASM / native Rust CPU
	stopCode, err := eng.Run(ctx, cycles)
	if err != nil {
		return stopCode, err
	}
	if b.SD != nil {
		b.SD.PullDirtyAndSync(eng)
	}

	// 3. Snapshot pin table in place (zero-alloc) & evaluate outputs ONLY when pins/inputs changed or dynamic motors need integration
	b.mu.Lock()
	b.PinSnap = eng.ReadPinsInto(b.PinSnap)
	needEval := b.forceEval || len(b.prevPinSnap) != len(b.PinSnap)
	if !needEval {
		for i := range b.PinSnap {
			if b.PinSnap[i] != b.prevPinSnap[i] {
				needEval = true
				break
			}
		}
	}
	if !needEval {
		// Active motors/servos/steppers/buzzers/sensors still evaluate smoothly
		for _, p := range b.Diagram.Parts {
			if p.Speed != 0 || p.Type == "servo" || p.Type == "motor" || p.Type == "stepper" || p.Type == "a4988" {
				needEval = true
				break
			}
		}
	}
	if needEval {
		b.forceEval = false
		if cap(b.prevPinSnap) < len(b.PinSnap) {
			b.prevPinSnap = make([]PinState, len(b.PinSnap))
		}
		b.prevPinSnap = b.prevPinSnap[:len(b.PinSnap)]
		copy(b.prevPinSnap, b.PinSnap)
		b.evaluatePartsLocked()
	}
	b.mu.Unlock()
	return stopCode, nil
}

// CaptureSnapshot stores a sparse 16 KB paged copy-on-write checkpoint for time-travel rewind.
func (b *Bench) CaptureSnapshot() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Engine == nil {
		return
	}
	b.Engine.CaptureInto(&b.Snapshots)
}

// Rewind restores the most recent sparse time-travel snapshot.
func (b *Bench) Rewind() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Engine == nil {
		return false
	}
	sn := b.Snapshots.Pop()
	if sn == nil {
		return false
	}
	if err := b.Engine.RestoreSnapshot(sn); err != nil {
		return false
	}
	b.PinSnap = b.Engine.ReadPinsInto(b.PinSnap)
	b.evaluatePartsLocked()
	return true
}

func isInteractiveInputPart(t string) bool {
	switch t {
	case "button", "slide-switch", "switch",
		"potentiometer", "photoresistor", "thermistor", "tmp36", "soil", "mq2", "flame", "sound", "microphone", "rain", "hall", "joystick",
		"pir", "touch", "obstacle", "tilt", "hc-sr04", "hcsr04":
		return true
	}
	return false
}

func (b *Bench) setPinExtCached(ctx context.Context, eng *Engine, pad int, extMode uint8, mv uint16) {
	key := (uint32(extMode) << 16) | uint32(mv)
	if b.lastExtDrive == nil {
		b.lastExtDrive = make(map[int]uint32, 8)
	}
	if prev, ok := b.lastExtDrive[pad]; ok && prev == key {
		return
	}
	b.lastExtDrive[pad] = key
	eng.SetPinExt(ctx, pad, extMode, mv)
}

func (b *Bench) applyExternalInputs(ctx context.Context, eng *Engine) {
	b.mu.Lock()
	hasInputs := len(b.Onboard.Buttons) > 0 || b.Onboard.LDRPad >= 0 || (b.Onboard.Display != nil && b.Onboard.Display.TouchIRQ >= 0)
	if !hasInputs {
		for _, p := range b.Diagram.Parts {
			if isInteractiveInputPart(p.Type) {
				hasInputs = true
				break
			}
		}
	}
	if !hasInputs {
		b.mu.Unlock()
		return
	}
	parts := append([]*PartInstance(nil), b.Diagram.Parts...)
	vcc := b.Board.VCCmV
	onboardBtns := b.Onboard.Buttons
	btnStates := make(map[string]bool, len(b.BoardBtnPressed))
	for k, v := range b.BoardBtnPressed {
		btnStates[k] = v
	}
	touchIRQ := -1
	if b.Onboard.Display != nil {
		touchIRQ = b.Onboard.Display.TouchIRQ
	}
	touching := b.Touch.Touching
	ldrPad := b.Onboard.LDRPad
	ldrVal := b.BoardLDR
	b.mu.Unlock()

	// Drive onboard physical buttons (BOOT, A, B, C, KEY, UP, DN)
	for _, btn := range onboardBtns {
		if btn.Pad < 0 {
			continue
		}
		if btnStates[btn.ID] {
			if btn.ActiveLow {
				b.setPinExtCached(ctx, eng, btn.Pad, ExtLow, 0)
			} else {
				b.setPinExtCached(ctx, eng, btn.Pad, ExtHigh, vcc)
			}
		} else {
			if btn.ActiveLow {
				b.setPinExtCached(ctx, eng, btn.Pad, ExtHigh, vcc)
			} else {
				b.setPinExtCached(ctx, eng, btn.Pad, ExtNone, 0)
			}
		}
	}
	// Drive XPT2046 PENIRQ (active LOW while touching)
	if touchIRQ >= 0 {
		if touching {
			b.setPinExtCached(ctx, eng, touchIRQ, ExtLow, 0)
		} else {
			b.setPinExtCached(ctx, eng, touchIRQ, ExtHigh, vcc)
		}
	}
	// Drive onboard LDR analog light sensor (higher mV in darker ambient light)
	if ldrPad >= 0 {
		darkFrac := (100.0 - ldrVal) / 100.0
		if darkFrac < 0 {
			darkFrac = 0
		} else if darkFrac > 1 {
			darkFrac = 1
		}
		b.setPinExtCached(ctx, eng, ldrPad, ExtAnalog, uint16(float32(vcc)*darkFrac))
	}

	for _, p := range parts {
		switch p.Type {
		case "button":
			// Lioslab tactile button has (1a,1b) on side 1 and (2a,2b) on side 2
			side1Pads, side1Rail, side1HasRail := b.netTargets(p.ID+".1a", p.ID+".1b", p.ID+".1")
			side2Pads, side2Rail, side2HasRail := b.netTargets(p.ID+".2a", p.ID+".2b", p.ID+".2")
			var targetPads []int
			drivesHigh := false
			if len(side1Pads) > 0 && side2HasRail {
				targetPads = side1Pads
				drivesHigh = side2Rail > 0
			} else if len(side2Pads) > 0 && side1HasRail {
				targetPads = side2Pads
				drivesHigh = side1Rail > 0
			} else if len(side1Pads) > 0 {
				targetPads = side1Pads
			}
			for _, pad := range targetPads {
				if p.Pressed {
					if drivesHigh {
						b.setPinExtCached(ctx, eng, pad, ExtHigh, vcc)
					} else {
						b.setPinExtCached(ctx, eng, pad, ExtLow, 0)
					}
				} else {
					b.setPinExtCached(ctx, eng, pad, ExtNone, 0)
				}
			}
		case "slide-switch", "switch":
			cPads, _, _ := b.netTargets(p.ID+".C", p.ID+".1")
			_, r1, has1 := b.netTargets(p.ID + ".1")
			_, r2, has2 := b.netTargets(p.ID + ".2")
			for _, pad := range cPads {
				if p.Pressed && has2 {
					if r2 > 0 {
						b.setPinExtCached(ctx, eng, pad, ExtHigh, vcc)
					} else {
						b.setPinExtCached(ctx, eng, pad, ExtLow, 0)
					}
				} else if !p.Pressed && has1 {
					if r1 > 0 {
						b.setPinExtCached(ctx, eng, pad, ExtHigh, vcc)
					} else {
						b.setPinExtCached(ctx, eng, pad, ExtLow, 0)
					}
				} else {
					b.setPinExtCached(ctx, eng, pad, ExtNone, 0)
				}
			}
		case "potentiometer", "photoresistor", "thermistor", "tmp36", "soil", "mq2", "flame", "sound", "microphone", "rain", "hall", "joystick":
			wiperPads, _, _ := b.netTargets(p.ID+".W", p.ID+".AO", p.ID+".OUT", p.ID+".VRX", p.ID+".SIG")
			mv := uint16(float32(vcc) * (p.Value / 100.0))
			for _, pad := range wiperPads {
				b.setPinExtCached(ctx, eng, pad, ExtAnalog, mv)
			}
			// Digital threshold output (DO) for sensor modules when Value >= 50
			doPads, _, _ := b.netTargets(p.ID + ".DO")
			for _, pad := range doPads {
				if p.Value >= 50 {
					b.setPinExtCached(ctx, eng, pad, ExtHigh, vcc)
				} else {
					b.setPinExtCached(ctx, eng, pad, ExtLow, 0)
				}
			}
		case "pir", "touch", "obstacle", "tilt":
			outPads, _, _ := b.netTargets(p.ID+".OUT", p.ID+".IO", p.ID+".2")
			for _, pad := range outPads {
				if p.Pressed {
					b.setPinExtCached(ctx, eng, pad, ExtHigh, vcc)
				} else {
					b.setPinExtCached(ctx, eng, pad, ExtLow, 0)
				}
			}
		case "hc-sr04", "hcsr04":
			// Mirror echo pulse HIGH when TRIG is driven HIGH or distance is configured
			b.mu.Lock()
			trigLvl, _, _, _, trigOk := b.resolveTerminalLevelLocked(p.ID + ".TRIG")
			b.mu.Unlock()
			echoPads, _, _ := b.netTargets(p.ID + ".ECHO")
			for _, pad := range echoPads {
				if trigOk && trigLvl == LevelHigh {
					b.setPinExtCached(ctx, eng, pad, ExtHigh, vcc)
				} else {
					b.setPinExtCached(ctx, eng, pad, ExtLow, 0)
				}
			}
		}
	}

	// Evaluate integrated onboard peripherals (CYD RGB LED, micro:bit 5x5 matrix, onboard speaker)
	if rgb := b.Onboard.RGB; rgb != nil {
		evalPad := func(pad int) float32 {
			if pad < 0 || pad >= len(b.PinSnap) {
				return 0
			}
			ps := b.PinSnap[pad]
			if ps.Mode == ModeDisabled {
				return 0
			}
			if rgb.ActiveLow {
				if ps.Duty > 0 && ps.Duty < 255 {
					return float32(255-ps.Duty) / 255.0
				}
				if ps.Level == LevelLow {
					return 1
				}
				return 0
			}
			if ps.Duty > 0 {
				return float32(ps.Duty) / 255.0
			}
			if ps.Level == LevelHigh {
				return 1
			}
			return 0
		}
		if rgb.RPad >= 0 || rgb.GPad >= 0 || rgb.BPad >= 0 {
			b.BoardRGB[0] = evalPad(rgb.RPad)
			b.BoardRGB[1] = evalPad(rgb.GPad)
			b.BoardRGB[2] = evalPad(rgb.BPad)
		} else if rgb.DINPad >= 0 && rgb.DINPad < len(b.PinSnap) {
			ps := b.PinSnap[rgb.DINPad]
			if ps.Level == LevelHigh || ps.Duty > 0 {
				b.BoardRGB = [3]float32{0.35, 0.78, 1.0}
			} else {
				b.BoardRGB = [3]float32{}
			}
		}
	}
	if disp := b.Onboard.Display; disp != nil && disp.Kind == "matrix5x5" && len(disp.RowPads) == 5 && len(disp.ColPads) == 5 {
		for r := 0; r < 5; r++ {
			rp := disp.RowPads[r]
			rowHigh := rp >= 0 && rp < len(b.PinSnap) && b.PinSnap[rp].Level == LevelHigh
			for col := 0; col < 5; col++ {
				cp := disp.ColPads[col]
				colLow := cp >= 0 && cp < len(b.PinSnap) && b.PinSnap[cp].Level == LevelLow
				b.BoardMatrix5x5[r*5+col] = rowHigh && colLow
			}
		}
	}
	if spk := b.Onboard.SpeakerPad; spk >= 0 && spk < len(b.PinSnap) && b.Engine != nil {
		ps := b.PinSnap[spk]
		if ps.Mode == ModeOutput && (ps.Level == LevelHigh || ps.Duty > 0) {
			hz := float32(440) + float32(ps.Duty)*4
			b.Engine.AudioBeep(hz, 22)
		}
	}
}

// netNeighborsLocked returns all terminals electrically connected to term via wires, resistors,
// diodes, inductors, closed buttons/switches, relays, conducting transistors/MOSFETs, or breadboard strips.
func (b *Bench) netNeighborsLocked(term string, traversePassives bool) []string {
	var out []string
	for _, w := range b.Diagram.Wires {
		if w.From == term {
			out = append(out, w.To)
		} else if w.To == term {
			out = append(out, w.From)
		}
	}
	parts := strings.SplitN(term, ".", 2)
	if len(parts) != 2 || parts[0] == "board" {
		return out
	}
	pid, pin := parts[0], parts[1]
	for _, p := range b.Diagram.Parts {
		if p.ID != pid {
			continue
		}
		switch p.Type {
		case "resistor", "inductor", "photoresistor", "thermistor":
			if traversePassives {
				if pin == "1" {
					out = append(out, pid+".2")
				} else if pin == "2" {
					out = append(out, pid+".1")
				}
			}
		case "diode", "zener":
			if traversePassives {
				if pin == "A" {
					out = append(out, pid+".K")
				} else if pin == "K" {
					out = append(out, pid+".A")
				}
			}
		case "button":
			// 1a<->1b and 2a<->2b are always internally connected; pressing bridges side 1 <-> side 2
			switch pin {
			case "1a":
				out = append(out, pid+".1b")
			case "1b":
				out = append(out, pid+".1a")
			case "2a":
				out = append(out, pid+".2b")
			case "2b":
				out = append(out, pid+".2a")
			}
			if traversePassives && p.Pressed {
				if pin == "1a" || pin == "1b" || pin == "1" {
					out = append(out, pid+".2a", pid+".2b", pid+".2")
				} else {
					out = append(out, pid+".1a", pid+".1b", pid+".1")
				}
			}
		case "slide-switch", "switch":
			if traversePassives {
				if p.Pressed {
					if pin == "C" {
						out = append(out, pid+".2")
					} else if pin == "2" {
						out = append(out, pid+".C")
					}
				} else {
					if pin == "C" {
						out = append(out, pid+".1")
					} else if pin == "1" {
						out = append(out, pid+".C")
					}
				}
			}
		case "relay":
			// Energized coil bridges COM<->NO; de-energized bridges COM<->NC
			if traversePassives {
				if p.Pressed {
					if pin == "COM" {
						out = append(out, pid+".NO")
					} else if pin == "NO" {
						out = append(out, pid+".COM")
					}
				} else {
					if pin == "COM" {
						out = append(out, pid+".NC")
					} else if pin == "NC" {
						out = append(out, pid+".COM")
					}
				}
			}
		case "transistor", "pnp":
			if traversePassives && p.Pressed {
				if pin == "C" {
					out = append(out, pid+".E")
				} else if pin == "E" {
					out = append(out, pid+".C")
				}
			}
		case "mosfet":
			if traversePassives && p.Pressed {
				if pin == "D" {
					out = append(out, pid+".S")
				} else if pin == "S" {
					out = append(out, pid+".D")
				}
			}
		case "tilt", "dip-switch":
			if traversePassives && p.Pressed {
				if pin == "1" {
					out = append(out, pid+".2")
				} else if pin == "2" {
					out = append(out, pid+".1")
				} else if strings.HasSuffix(pin, "a") {
					out = append(out, pid+"."+strings.TrimSuffix(pin, "a")+"b")
				} else if strings.HasSuffix(pin, "b") {
					out = append(out, pid+"."+strings.TrimSuffix(pin, "b")+"a")
				}
			}
		case "breadboard":
			// Exact Lioslab breadboard internal connectivity:
			// - Top strips: t<col>a..t<col>e (cols 1..30)
			// - Bottom strips: b<col>a..b<col>e (cols 1..30)
			// - Power rails: n1..n25, p1..p25, m1..m25, q1..q25
			if len(pin) >= 3 && (pin[0] == 't' || pin[0] == 'b') {
				half := pin[0]
				row := pin[len(pin)-1]
				colStr := pin[1 : len(pin)-1]
				if row >= 'a' && row <= 'e' {
					for r := byte('a'); r <= 'e'; r++ {
						if r != row {
							out = append(out, fmt.Sprintf("%s.%c%s%c", pid, half, colStr, r))
						}
					}
				}
			} else if len(pin) >= 2 && (pin[0] == 'n' || pin[0] == 'p' || pin[0] == 'm' || pin[0] == 'q') {
				rail := pin[0]
				for i := 1; i <= 25; i++ {
					cand := fmt.Sprintf("%c%d", rail, i)
					if cand != pin {
						out = append(out, pid+"."+cand)
					}
				}
			}
		}
		break
	}
	return out
}

// externalPowerRail checks if cur is a power source terminal on a placed supply or battery part.
func (b *Bench) externalPowerRailLocked(cur string) (railMV int, isPower bool) {
	parts := strings.SplitN(cur, ".", 2)
	if len(parts) != 2 || parts[0] == "board" {
		return 0, false
	}
	for _, p := range b.Diagram.Parts {
		if p.ID == parts[0] && (p.Type == "supply" || p.Type == "battery") {
			if parts[1] == "+" {
				mv := int(b.Board.VCCmV)
				if mv <= 0 {
					mv = 5000
				}
				return mv, true
			}
			if parts[1] == "-" {
				return 0, true
			}
		}
	}
	return 0, false
}

// netTargets walks direct wires + breadboard strips (without traversing across active switches)
// to find connected MCU pads and power rails on a terminal group.
func (b *Bench) netTargets(starts ...string) (pads []int, railMV int, hasRail bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	visited := map[string]bool{}
	queue := make([]string, 0, len(starts))
	for _, s := range starts {
		if s != "" && !visited[s] {
			visited[s] = true
			queue = append(queue, s)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if strings.HasPrefix(cur, "board.") {
			if bp, ok := b.Board.FindPin(strings.TrimPrefix(cur, "board.")); ok {
				if bp.Pad >= 0 {
					if !slices.Contains(pads, bp.Pad) {
						pads = append(pads, bp.Pad)
					}
				} else {
					hasRail = true
					railMV = bp.RailMV
				}
			}
			continue
		}
		if mv, isPwr := b.externalPowerRailLocked(cur); isPwr {
			hasRail = true
			railMV = mv
			continue
		}
		for _, nxt := range b.netNeighborsLocked(cur, false) {
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	return pads, railMV, hasRail
}

// resolveTerminalLevelLocked traces the electrical net from startTerm (through wires, resistors,
// breadboard strips, relays, transistors, and closed buttons/switches) to find its driving voltage/logic level.
func (b *Bench) resolveTerminalLevelLocked(startTerm string) (level uint8, duty uint8, mv uint16, fault uint8, ok bool) {
	if startTerm == "" {
		return LevelZ, 0, 0, FaultNone, false
	}
	visited := map[string]bool{startTerm: true}
	queue := []string{startTerm}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if strings.HasPrefix(cur, "board.") {
			bp, found := b.Board.FindPin(strings.TrimPrefix(cur, "board."))
			if !found {
				continue
			}
			if bp.Pad < 0 {
				if bp.Kind == PinVCC {
					return LevelHigh, 255, uint16(bp.RailMV), FaultNone, true
				}
				return LevelLow, 0, 0, FaultNone, true
			}
			if bp.Pad < len(b.PinSnap) {
				ps := b.PinSnap[bp.Pad]
				d := ps.Duty
				if d == 0 && ps.Level == LevelHigh {
					d = 255
				}
				return ps.Level, d, ps.Millivolts, ps.Fault, true
			}
			continue
		}
		if pwrMV, isPwr := b.externalPowerRailLocked(cur); isPwr {
			if pwrMV > 0 {
				return LevelHigh, 255, uint16(pwrMV), FaultNone, true
			}
			return LevelLow, 0, 0, FaultNone, true
		}
		// Check active IC / driver output pins (L298N OUT1..4, DRV8833 OUT1..4, 74HC595 QA..QH, logic-gate Y)
		if cur != startTerm {
			if ps, ok := b.drivenPinLocked(cur); ok {
				d := ps.Duty
				if d == 0 && ps.Level == LevelHigh {
					d = 255
				}
				return ps.Level, d, ps.Millivolts, ps.Fault, true
			}
		}
		for _, nxt := range b.netNeighborsLocked(cur, true) {
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	return LevelZ, 0, 0, FaultNone, false
}

func (b *Bench) drivenPinLocked(term string) (PinState, bool) {
	parts := strings.SplitN(term, ".", 2)
	if len(parts) != 2 || parts[0] == "board" {
		return PinState{}, false
	}
	for _, p := range b.Diagram.Parts {
		if p.ID == parts[0] && len(p.DrivenPins) > 0 {
			if ps, ok := p.DrivenPins[parts[1]]; ok {
				return ps, true
			}
		}
	}
	return PinState{}, false
}

func (b *Bench) evaluatePartsLocked() {
	vcc := b.Board.VCCmV
	if vcc == 0 {
		vcc = 5000
	}
	setDriven := func(p *PartInstance, pin string, level uint8, duty uint8) {
		if p.DrivenPins == nil {
			p.DrivenPins = map[string]PinState{}
		}
		mv := uint16(0)
		if level == LevelHigh {
			mv = vcc
		}
		p.DrivenPins[pin] = PinState{Level: level, Mode: ModeOutput, Duty: duty, Millivolts: mv}
	}

	// Pass 1: evaluate active switching elements & driver/logic ICs (relays, transistors, MOSFETs,
	// L298N, DRV8833, 74HC595, logic gates) so downstream motors/LEDs see updated outputs on the same tick!
	for _, p := range b.Diagram.Parts {
		switch p.Type {
		case "relay":
			inLvl, _, _, _, inOk := b.resolveTerminalLevelLocked(p.ID + ".IN")
			p.Pressed = inOk && inLvl == LevelHigh
		case "transistor":
			bLvl, _, _, _, bOk := b.resolveTerminalLevelLocked(p.ID + ".B")
			p.Pressed = bOk && bLvl == LevelHigh
		case "pnp":
			bLvl, _, _, _, bOk := b.resolveTerminalLevelLocked(p.ID + ".B")
			p.Pressed = bOk && bLvl == LevelLow
		case "mosfet":
			gLvl, _, _, _, gOk := b.resolveTerminalLevelLocked(p.ID + ".G")
			p.Pressed = gOk && gLvl == LevelHigh
		case "l298n":
			evalChannel := func(enPin, in1Pin, in2Pin, out1Pin, out2Pin string) {
				enLvl, enDuty, _, _, enOk := b.resolveTerminalLevelLocked(p.ID + "." + enPin)
				in1Lvl, in1Duty, _, _, in1Ok := b.resolveTerminalLevelLocked(p.ID + "." + in1Pin)
				in2Lvl, in2Duty, _, _, in2Ok := b.resolveTerminalLevelLocked(p.ID + "." + in2Pin)
				// On real L298N modules ENA/ENB have a jumper to 5V if unwired -> enabled by default unless explicitly LOW
				enabled := !enOk || enLvl == LevelHigh || enDuty > 0
				duty := uint8(255)
				if enOk && enDuty > 0 {
					duty = enDuty
				}
				if !enabled {
					setDriven(p, out1Pin, LevelZ, 0)
					setDriven(p, out2Pin, LevelZ, 0)
					return
				}
				if in1Ok && in1Lvl == LevelHigh {
					d := duty
					if in1Duty > 0 && in1Duty < d {
						d = in1Duty
					}
					setDriven(p, out1Pin, LevelHigh, d)
				} else {
					setDriven(p, out1Pin, LevelLow, 0)
				}
				if in2Ok && in2Lvl == LevelHigh {
					d := duty
					if in2Duty > 0 && in2Duty < d {
						d = in2Duty
					}
					setDriven(p, out2Pin, LevelHigh, d)
				} else {
					setDriven(p, out2Pin, LevelLow, 0)
				}
			}
			evalChannel("ENA", "IN1", "IN2", "OUT1", "OUT2")
			evalChannel("ENB", "IN3", "IN4", "OUT3", "OUT4")
		case "drv8833":
			for i := 1; i <= 4; i++ {
				inPin := fmt.Sprintf("IN%d", i)
				outPin := fmt.Sprintf("OUT%d", i)
				lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(p.ID + "." + inPin)
				if ok && lvl == LevelHigh {
					if duty == 0 {
						duty = 255
					}
					setDriven(p, outPin, LevelHigh, duty)
				} else {
					setDriven(p, outPin, LevelLow, 0)
				}
			}
		case "74hc595":
			mrLvl, _, _, _, mrOk := b.resolveTerminalLevelLocked(p.ID + ".MR")
			if mrOk && mrLvl == LevelLow {
				p.shiftReg = 0
			}
			shLvl, _, _, _, shOk := b.resolveTerminalLevelLocked(p.ID + ".SHCP")
			shHigh := shOk && shLvl == LevelHigh
			if shHigh && !p.prevClk {
				dsLvl, _, _, _, dsOk := b.resolveTerminalLevelLocked(p.ID + ".DS")
				p.shiftReg <<= 1
				if dsOk && dsLvl == LevelHigh {
					p.shiftReg |= 1
				}
			}
			p.prevClk = shHigh

			stLvl, _, _, _, stOk := b.resolveTerminalLevelLocked(p.ID + ".STCP")
			stHigh := stOk && stLvl == LevelHigh
			if stHigh && !p.prevLatch {
				p.latchReg = p.shiftReg
			}
			p.prevLatch = stHigh

			oeLvl, _, _, _, oeOk := b.resolveTerminalLevelLocked(p.ID + ".OE")
			outEnabled := !oeOk || oeLvl == LevelLow
			qPins := []string{"QA", "QB", "QC", "QD", "QE", "QF", "QG", "QH"}
			for i, qp := range qPins {
				if !outEnabled {
					setDriven(p, qp, LevelZ, 0)
				} else if (p.latchReg & (1 << uint(i))) != 0 {
					setDriven(p, qp, LevelHigh, 255)
				} else {
					setDriven(p, qp, LevelLow, 0)
				}
			}
		case "gate", "logic-gate":
			aLvl, _, _, _, aOk := b.resolveTerminalLevelLocked(p.ID + ".A")
			bLvl, _, _, _, bOk := b.resolveTerminalLevelLocked(p.ID + ".B")
			aH := aOk && aLvl == LevelHigh
			bH := bOk && bLvl == LevelHigh
			kind := strings.ToUpper(p.Props["gate"])
			if kind == "" {
				kind = "AND"
			}
			var y bool
			switch kind {
			case "OR":
				y = aH || bH
			case "XOR":
				y = aH != bH
			case "NAND":
				y = !(aH && bH)
			case "NOR":
				y = !(aH || bH)
			case "NOT":
				y = !aH
			default: // AND
				y = aH && bH
			}
			if y {
				setDriven(p, "Y", LevelHigh, 255)
			} else {
				setDriven(p, "Y", LevelLow, 0)
			}
		}
	}

	// Pass 2: evaluate all visual output & measurement components
	for _, p := range b.Diagram.Parts {
		p.Warning = ""
		switch p.Type {
		case "led":
			aLvl, aDuty, _, aFault, aOk := b.resolveTerminalLevelLocked(p.ID + ".A")
			cLvl, _, _, cFault, cOk := b.resolveTerminalLevelLocked(p.ID + ".K")
			if !cOk {
				cLvl, _, _, cFault, cOk = b.resolveTerminalLevelLocked(p.ID + ".C")
			}
			if aFault != FaultNone || cFault != FaultNone {
				p.Warning = "Pin contention / overvoltage"
			}
			if aOk && cOk && aLvl == LevelHigh && cLvl == LevelLow {
				p.Brightness = float32(aDuty) / 255.0
				if p.Brightness < 0.08 {
					p.Brightness = 1.0
				}
			} else {
				p.Brightness = 0
			}
		case "rgb-led":
			kLvl, _, _, _, kOk := b.resolveTerminalLevelLocked(p.ID + ".K")
			commonAnode := kOk && kLvl == LevelHigh
			evalCh := func(pin string) float32 {
				lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(p.ID + "." + pin)
				if !ok {
					return 0
				}
				if commonAnode {
					if lvl == LevelLow {
						return 1.0
					}
					return 0
				}
				if kOk && kLvl != LevelLow {
					return 0
				}
				if lvl == LevelHigh {
					if duty > 0 {
						return float32(duty) / 255.0
					}
					return 1.0
				}
				return 0
			}
			p.R = evalCh("R")
			p.G = evalCh("G")
			p.B = evalCh("B")
			p.Brightness = max(p.R, max(p.G, p.B))
		case "traffic-light":
			gndLvl, _, _, _, gndOk := b.resolveTerminalLevelLocked(p.ID + ".GND")
			if gndOk && gndLvl != LevelLow {
				p.R, p.G, p.B, p.Brightness = 0, 0, 0, 0
				break
			}
			isHigh := func(pin string) float32 {
				lvl, _, _, _, ok := b.resolveTerminalLevelLocked(p.ID + "." + pin)
				if ok && lvl == LevelHigh {
					return 1.0
				}
				return 0
			}
			p.R = isHigh("R")
			p.B = isHigh("Y") // Yellow channel stored in B
			p.G = isHigh("G")
			p.Brightness = max(p.R, max(p.G, p.B))
		case "led-bar":
			var mask uint16
			for i := 1; i <= 10; i++ {
				aLvl, _, _, _, aOk := b.resolveTerminalLevelLocked(fmt.Sprintf("%s.A%d", p.ID, i))
				kLvl, _, _, _, kOk := b.resolveTerminalLevelLocked(fmt.Sprintf("%s.K%d", p.ID, i))
				if aOk && aLvl == LevelHigh && (!kOk || kLvl == LevelLow) {
					mask |= 1 << uint(i-1)
				}
			}
			p.SegMask = mask
			if mask != 0 {
				p.Brightness = 1
			} else {
				p.Brightness = 0
			}
		case "seven-segment":
			comLvl, _, _, _, comOk := b.resolveTerminalLevelLocked(p.ID + ".COM")
			if !comOk {
				comLvl, _, _, _, comOk = b.resolveTerminalLevelLocked(p.ID + ".COM2")
			}
			commonAnode := comOk && comLvl == LevelHigh
			segs := []string{"A", "B", "C", "D", "E", "F", "G", "DP"}
			var mask uint16
			for i, s := range segs {
				lvl, _, _, _, ok := b.resolveTerminalLevelLocked(p.ID + "." + s)
				if !ok {
					continue
				}
				if (commonAnode && lvl == LevelLow) || (!commonAnode && lvl == LevelHigh && (!comOk || comLvl == LevelLow)) {
					mask |= 1 << uint(i)
				}
			}
			p.SegMask = mask
		case "motor":
			// DC Motor / Dinamo: + HIGH & - LOW -> CW; + LOW & - HIGH -> CCW
			pLvl, pDuty, _, _, pOk := b.resolveTerminalLevelLocked(p.ID + ".+")
			mLvl, mDuty, _, _, mOk := b.resolveTerminalLevelLocked(p.ID + ".-")
			if pOk && mOk && pLvl == LevelHigh && mLvl == LevelLow {
				spd := float32(pDuty) / 255.0
				if spd < 0.2 {
					spd = 1.0
				}
				p.Speed = spd
				p.Brightness = spd
				p.Value = p.Value + 24.0*spd
				for p.Value >= 360 {
					p.Value -= 360
				}
			} else if pOk && mOk && pLvl == LevelLow && mLvl == LevelHigh {
				spd := float32(mDuty) / 255.0
				if spd < 0.2 {
					spd = 1.0
				}
				p.Speed = -spd
				p.Brightness = spd
				p.Value = p.Value - 24.0*spd
				for p.Value < 0 {
					p.Value += 360
				}
			} else {
				p.Speed = 0
				p.Brightness = 0
			}
		case "stepper":
			var bits int
			for i, pin := range []string{"IN1", "IN2", "IN3", "IN4"} {
				lvl, _, _, _, ok := b.resolveTerminalLevelLocked(p.ID + "." + pin)
				if ok && lvl == LevelHigh {
					bits |= 1 << uint(i)
				}
			}
			p.SegMask = uint16(bits) // drive the 4 ULN2003AN coil LEDs A/B/C/D!
			phase := -1
			switch bits {
			case 0b0001, 0b0011:
				phase = 0
			case 0b0010, 0b0110:
				phase = 1
			case 0b0100, 0b1100:
				phase = 2
			case 0b1000, 0b1001:
				phase = 3
			}
			if phase >= 0 {
				if p.stepPhase >= 0 && p.stepPhase != phase {
					diff := (phase - p.stepPhase + 4) % 4
					if diff == 1 {
						p.Value += 15
					} else if diff == 3 {
						p.Value -= 15
					}
					for p.Value >= 360 {
						p.Value -= 360
					}
					for p.Value < 0 {
						p.Value += 360
					}
				}
				p.stepPhase = phase
			}
		case "a4988":
			enLvl, _, _, _, enOk := b.resolveTerminalLevelLocked(p.ID + ".EN")
			enabled := !enOk || enLvl == LevelLow // EN is active-low on A4988
			stepLvl, _, _, _, stepOk := b.resolveTerminalLevelLocked(p.ID + ".STEP")
			stepHigh := stepOk && stepLvl == LevelHigh
			if enabled && stepHigh && !p.prevClk {
				dirLvl, _, _, _, dirOk := b.resolveTerminalLevelLocked(p.ID + ".DIR")
				delta := float32(7.5)
				if dirOk && dirLvl == LevelLow {
					delta = -7.5
				}
				p.Value += delta
				for p.Value >= 360 {
					p.Value -= 360
				}
				for p.Value < 0 {
					p.Value += 360
				}
				p.Speed = delta
			} else if !enabled {
				p.Speed = 0
			}
			p.prevClk = stepHigh
		case "ws2812", "neopixel", "neoring", "neomatrix":
			lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(p.ID + ".DIN")
			if ok && (lvl == LevelHigh || duty > 0) {
				p.Brightness = 0.85
			} else {
				p.Brightness = 0
			}
		case "buzzer":
			lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(p.ID + ".+")
			mLvl, _, _, _, mOk := b.resolveTerminalLevelLocked(p.ID + ".-")
			if ok && (lvl == LevelHigh || duty > 0) && (!mOk || mLvl == LevelLow) {
				p.ActiveHz = 440 + float32(duty)*4
				if b.Engine != nil {
					b.Engine.AudioBeep(p.ActiveHz, 22)
				}
			} else {
				p.ActiveHz = 0
			}
		case "servo":
			lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(p.ID + ".PWM")
			if ok && duty > 0 {
				p.Value = float32(duty) / 255.0 * 180.0
			} else if ok && lvl == LevelHigh {
				p.Value = 180
			}
		case "logic-probe":
			lvl, _, mv, _, ok := b.resolveTerminalLevelLocked(p.ID + ".+")
			if ok {
				p.ProbeLevel = lvl
				p.ProbeMV = mv
			} else {
				p.ProbeLevel = LevelZ
				p.ProbeMV = 0
			}
		case "multimeter":
			lvl, _, mv, _, ok := b.resolveTerminalLevelLocked(p.ID + ".V")
			if ok {
				p.ProbeLevel = lvl
				p.ProbeMV = mv
			} else {
				p.ProbeLevel = LevelZ
				p.ProbeMV = 0
			}
		}
	}

	// Evaluate integrated onboard peripherals (CYD RGB LED, micro:bit 5x5 matrix, onboard speaker)
	if rgb := b.Onboard.RGB; rgb != nil {
		evalPad := func(pad int) float32 {
			if pad < 0 || pad >= len(b.PinSnap) {
				return 0
			}
			ps := b.PinSnap[pad]
			if ps.Mode == ModeDisabled {
				return 0
			}
			if rgb.ActiveLow {
				if ps.Duty > 0 && ps.Duty < 255 {
					return float32(255-ps.Duty) / 255.0
				}
				if ps.Level == LevelLow {
					return 1
				}
				return 0
			}
			if ps.Duty > 0 {
				return float32(ps.Duty) / 255.0
			}
			if ps.Level == LevelHigh {
				return 1
			}
			return 0
		}
		if rgb.RPad >= 0 || rgb.GPad >= 0 || rgb.BPad >= 0 {
			b.BoardRGB[0] = evalPad(rgb.RPad)
			b.BoardRGB[1] = evalPad(rgb.GPad)
			b.BoardRGB[2] = evalPad(rgb.BPad)
		} else if rgb.DINPad >= 0 && rgb.DINPad < len(b.PinSnap) {
			ps := b.PinSnap[rgb.DINPad]
			if ps.Level == LevelHigh || ps.Duty > 0 {
				b.BoardRGB = [3]float32{0.35, 0.78, 1.0}
			} else {
				b.BoardRGB = [3]float32{}
			}
		}
	}
	if disp := b.Onboard.Display; disp != nil && disp.Kind == "matrix5x5" && len(disp.RowPads) == 5 && len(disp.ColPads) == 5 {
		for r := 0; r < 5; r++ {
			rp := disp.RowPads[r]
			rowHigh := rp >= 0 && rp < len(b.PinSnap) && b.PinSnap[rp].Level == LevelHigh
			for col := 0; col < 5; col++ {
				cp := disp.ColPads[col]
				colLow := cp >= 0 && cp < len(b.PinSnap) && b.PinSnap[cp].Level == LevelLow
				b.BoardMatrix5x5[r*5+col] = rowHigh && colLow
			}
		}
	}
	if spk := b.Onboard.SpeakerPad; spk >= 0 && spk < len(b.PinSnap) && b.Engine != nil {
		ps := b.PinSnap[spk]
		if ps.Mode == ModeOutput && (ps.Level == LevelHigh || ps.Duty > 0) {
			hz := float32(440) + float32(ps.Duty)*4
			b.Engine.AudioBeep(hz, 22)
		}
	}
}

// VisualHash computes a fast fingerprint of visible pin/component states so the UI loop only
// invalidates & redraws the window when something on the 2D workbench actually changed.
func (b *Bench) VisualHash() (hash uint64, hasSpinningMotor bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var h uint64 = 1469598103934665603
	mix := func(v uint64) {
		h ^= v
		h *= 1099511628211
	}
	for i, ps := range b.PinSnap {
		if ps.Level != 0 || ps.Duty != 0 || ps.Fault != 0 {
			mix(uint64(i)<<24 | uint64(ps.Level)<<16 | uint64(ps.Duty)<<8 | uint64(ps.Fault))
		}
	}
	if b.Diagram != nil {
		for _, p := range b.Diagram.Parts {
			mix(uint64(int(p.Brightness*100))<<32 | uint64(p.SegMask)<<16 | uint64(p.ProbeLevel)<<8 | uint64(p.ProbeMV))
			if p.ActiveHz > 0 {
				mix(uint64(int(p.ActiveHz)) ^ 0xB022)
			}
			if p.Pressed {
				mix(1)
			}
			if p.Type == "motor" && p.Speed != 0 {
				hasSpinningMotor = true
			} else {
				mix(uint64(int(p.Value * 10)))
			}
		}
	}
	if b.OLED != nil && b.OLED.Dirty {
		mix(0x01ED)
	}
	if b.TFT != nil && b.TFT.Dirty {
		mix(0x7F7)
	}
	if b.BoardRGB[0] > 0 || b.BoardRGB[1] > 0 || b.BoardRGB[2] > 0 {
		mix(uint64(int(b.BoardRGB[0]*100))<<16 | uint64(int(b.BoardRGB[1]*100))<<8 | uint64(int(b.BoardRGB[2]*100)))
	}
	for i, lit := range b.BoardMatrix5x5 {
		if lit {
			mix(uint64(i+1) ^ 0x55AA)
		}
	}
	return h, hasSpinningMotor
}

// WithReadLock executes fn while holding Bench's state mutex so MyGo's 60 FPS paint-only
// Draw callback can read PinSnap, Parts, and Samples race-free alongside the background WASM loop.
func (b *Bench) WithReadLock(fn func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fn()
}

// BuiltInLEDBrightnessLocked returns 0..1 brightness for the onboard LED (caller holds b.mu).
func (b *Bench) BuiltInLEDBrightnessLocked() float32 {
	if b.Board == nil || b.Board.LEDPad < 0 || b.Board.LEDPad >= len(b.PinSnap) {
		return 0
	}
	ps := b.PinSnap[b.Board.LEDPad]
	lit := (ps.Level == LevelHigh && b.Board.LEDActive) || (ps.Level == LevelLow && !b.Board.LEDActive)
	if !lit {
		return 0
	}
	if ps.Duty > 0 && b.Board.LEDActive {
		return float32(ps.Duty) / 255.0
	}
	return 1.0
}

// BuiltInLEDBrightness returns 0..1 brightness for the board's onboard LED.
func (b *Bench) BuiltInLEDBrightness() float32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.BuiltInLEDBrightnessLocked()
}

// SummaryForAI produces a compact diagnostic snapshot for the ACP Agent Panel's `+ Sim State` chip.
func (b *Bench) SummaryForAI(timeUs float64) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var sb strings.Builder
	fmt.Fprintf(&sb, "Board: %s (%s) | Virtual Time: %.2f ms\n", b.Board.Name, b.Board.ID, timeUs/1000.0)
	var onboardItems []string
	if d := b.Onboard.Display; d != nil {
		desc := fmt.Sprintf("display=%s(%dx%d CS=%d DC=%d BL=%d)", d.Kind, d.WidthPx, d.HeightPx, d.CSPad, d.DCPad, d.BLPad)
		if d.TouchCSPad >= 0 {
			desc += fmt.Sprintf("+touch(XPT2046 CS=%d IRQ=%d)", d.TouchCSPad, d.TouchIRQ)
		} else if d.TouchI2CAddr != 0 {
			desc += fmt.Sprintf("+touch(FT6336G I2C=0x%02X IRQ=%d)", d.TouchI2CAddr, d.TouchIRQ)
		}
		onboardItems = append(onboardItems, desc)
	}
	if b.Onboard.RGB != nil {
		if b.Onboard.RGB.RPad >= 0 {
			onboardItems = append(onboardItems, fmt.Sprintf("rgb(R=%d,G=%d,B=%d activeLow=%v)", b.Onboard.RGB.RPad, b.Onboard.RGB.GPad, b.Onboard.RGB.BPad, b.Onboard.RGB.ActiveLow))
		} else if b.Onboard.RGB.DINPad >= 0 {
			onboardItems = append(onboardItems, fmt.Sprintf("neopixel(DIN=%d)", b.Onboard.RGB.DINPad))
		}
	}
	if len(b.Onboard.Buttons) > 0 {
		var btns []string
		for _, btn := range b.Onboard.Buttons {
			btns = append(btns, fmt.Sprintf("%s(pad=%d)", btn.ID, btn.Pad))
		}
		onboardItems = append(onboardItems, "buttons=["+strings.Join(btns, ",")+"]")
	}
	if b.Onboard.SDCSPad >= 0 {
		onboardItems = append(onboardItems, fmt.Sprintf("microSD(CS=%d)", b.Onboard.SDCSPad))
	}
	if b.Onboard.SpeakerPad >= 0 {
		onboardItems = append(onboardItems, fmt.Sprintf("speaker(pad=%d)", b.Onboard.SpeakerPad))
	}
	if b.Onboard.HasCamera {
		onboardItems = append(onboardItems, "camera(OV2640)")
	}
	if b.Onboard.LDRPad >= 0 {
		onboardItems = append(onboardItems, fmt.Sprintf("ldr(pad=%d)", b.Onboard.LDRPad))
	}
	if len(onboardItems) > 0 {
		fmt.Fprintf(&sb, "Onboard Hardware: %s\n", strings.Join(onboardItems, ", "))
	}
	if len(b.Diagram.Parts) > 0 {
		sb.WriteString("Components:\n")
		for _, p := range b.Diagram.Parts {
			var pinNames []string
			if spec, ok := PartSpecByType(p.Type); ok {
				for _, sp := range spec.Pins {
					pinNames = append(pinNames, p.ID+"."+sp.Name)
				}
			}
			extra := ""
			if p.ActiveHz > 0 {
				extra = fmt.Sprintf(" hz=%.0f", p.ActiveHz)
			}
			fmt.Fprintf(&sb, "- %s (%s) pins=[%s]: brightness=%.2f pressed=%v val=%.1f%s warn=%q\n",
				p.ID, p.Type, strings.Join(pinNames, ", "), p.Brightness, p.Pressed, p.Value, extra, p.Warning)
		}
	}
	if len(b.Diagram.Wires) > 0 {
		sb.WriteString("Wires:\n")
		for _, w := range b.Diagram.Wires {
			fmt.Fprintf(&sb, "- %s <-> %s\n", w.From, w.To)
		}
	}
	if len(b.Board.Pins) > 0 {
		pinList := make([]string, 0, len(b.Board.Pins))
		for _, bp := range b.Board.Pins {
			pinList = append(pinList, "board."+bp.Name)
		}
		fmt.Fprintf(&sb, "Board Pins: %s\n", strings.Join(pinList, ", "))
	}
	activePins := 0
	for _, bp := range b.Board.Pins {
		if bp.Pad >= 0 && bp.Pad < len(b.PinSnap) {
			ps := b.PinSnap[bp.Pad]
			if ps.Mode == ModeOutput || ps.Level == LevelHigh || ps.Fault != FaultNone {
				if activePins == 0 {
					sb.WriteString("Active Pins:\n")
				}
				fmt.Fprintf(&sb, "- %s (pad %d): level=%d mode=%d mV=%d duty=%d fault=%d\n",
					bp.Name, bp.Pad, ps.Level, ps.Mode, ps.Millivolts, ps.Duty, ps.Fault)
				activePins++
			}
		}
	}
	return sb.String()
}

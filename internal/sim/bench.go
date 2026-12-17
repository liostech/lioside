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

// PartSpec defines a component type available in the 2D workbench palette.
type PartSpec struct {
	Type         string
	Name         string
	Category     string // "Output", "Input", "Display", "Sensor", "Passive"
	Width        float32
	Height       float32
	Pins         []PartPinDef
	DefaultProps map[string]string
}

// PartInstance is one placed component on the 2D workbench (saved in lioslab.json).
type PartInstance struct {
	ID    string            `json:"id"`
	Type  string            `json:"type"`
	Label string            `json:"label,omitempty"`
	X     float32           `json:"x"`
	Y     float32           `json:"y"`
	Props map[string]string `json:"props,omitempty"`
	// Live interactive state (not persisted)
	Pressed    bool    `json:"-"` // button / switch
	Value      float32 `json:"-"` // 0..100 for pot, cm for hcsr04, temp for dht22, angle for servo
	Brightness float32 `json:"-"` // 0..1 computed LED brightness
	ActiveHz   float32 `json:"-"` // buzzer tone estimate
	Warning    string  `json:"-"` // overcurrent / contention alert
}

// Wire connects two terminals formatted as "<owner>.<pin>" (e.g. "board.GPIO2" -> "led1.A").
type Wire struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Color string `json:"color,omitempty"`
}

// Diagram is the Lioslab-compatible 2D circuit file persisted as `<project>/lioslab.json`.
type Diagram struct {
	Version int             `json:"version"`
	Board   string          `json:"board"`
	Parts   []*PartInstance `json:"parts"`
	Wires   []Wire          `json:"wires"`
}

// PartCatalog returns all 2D electronic components users can add & wire on the workbench.
func PartCatalog() []PartSpec {
	return []PartSpec{
		{
			Type: "led", Name: "LED", Category: "Output", Width: 56, Height: 64,
			Pins: []PartPinDef{
				{Name: "A", X: 18, Y: 58, Kind: "io"},
				{Name: "C", X: 38, Y: 58, Kind: "gnd"},
			},
			DefaultProps: map[string]string{"color": "green"},
		},
		{
			Type: "rgb-led", Name: "RGB LED", Category: "Output", Width: 76, Height: 66,
			Pins: []PartPinDef{
				{Name: "R", X: 14, Y: 60, Kind: "io"},
				{Name: "G", X: 30, Y: 60, Kind: "io"},
				{Name: "B", X: 46, Y: 60, Kind: "io"},
				{Name: "COM", X: 62, Y: 60, Kind: "gnd"},
			},
			DefaultProps: map[string]string{"common": "cathode"},
		},
		{
			Type: "button", Name: "Push Button", Category: "Input", Width: 64, Height: 62,
			Pins: []PartPinDef{
				{Name: "1", X: 18, Y: 56, Kind: "io"},
				{Name: "2", X: 46, Y: 56, Kind: "gnd"},
			},
			DefaultProps: map[string]string{"color": "blue"},
		},
		{
			Type: "switch", Name: "Slide Switch", Category: "Input", Width: 68, Height: 56,
			Pins: []PartPinDef{
				{Name: "1", X: 20, Y: 50, Kind: "io"},
				{Name: "2", X: 48, Y: 50, Kind: "gnd"},
			},
		},
		{
			Type: "potentiometer", Name: "Potentiometer", Category: "Input", Width: 74, Height: 70,
			Pins: []PartPinDef{
				{Name: "VCC", X: 16, Y: 64, Kind: "vcc"},
				{Name: "SIG", X: 37, Y: 64, Kind: "analog"},
				{Name: "GND", X: 58, Y: 64, Kind: "gnd"},
			},
			DefaultProps: map[string]string{"ohms": "10k"},
		},
		{
			Type: "resistor", Name: "Resistor", Category: "Passive", Width: 74, Height: 42,
			Pins: []PartPinDef{
				{Name: "1", X: 10, Y: 21, Kind: "io"},
				{Name: "2", X: 64, Y: 21, Kind: "io"},
			},
			DefaultProps: map[string]string{"ohms": "220"},
		},
		{
			Type: "buzzer", Name: "Piezo Buzzer", Category: "Output", Width: 64, Height: 64,
			Pins: []PartPinDef{
				{Name: "+", X: 20, Y: 58, Kind: "io"},
				{Name: "-", X: 44, Y: 58, Kind: "gnd"},
			},
		},
		{
			Type: "ssd1306", Name: "SSD1306 OLED (128×64)", Category: "Display", Width: 152, Height: 102,
			Pins: []PartPinDef{
				{Name: "GND", X: 26, Y: 96, Kind: "gnd"},
				{Name: "VCC", X: 58, Y: 96, Kind: "vcc"},
				{Name: "SCL", X: 94, Y: 96, Kind: "i2c"},
				{Name: "SDA", X: 126, Y: 96, Kind: "i2c"},
			},
			DefaultProps: map[string]string{"addr": "0x3C"},
		},
		{
			Type: "st7789", Name: "ST7789 SPI TFT (240×240)", Category: "Display", Width: 160, Height: 178,
			Pins: []PartPinDef{
				{Name: "GND", X: 16, Y: 172, Kind: "gnd"},
				{Name: "VCC", X: 40, Y: 172, Kind: "vcc"},
				{Name: "SCK", X: 66, Y: 172, Kind: "spi"},
				{Name: "MOSI", X: 94, Y: 172, Kind: "spi"},
				{Name: "DC", X: 120, Y: 172, Kind: "io"},
				{Name: "CS", X: 144, Y: 172, Kind: "spi"},
			},
		},
		{
			Type: "servo", Name: "Micro Servo SG90", Category: "Output", Width: 82, Height: 66,
			Pins: []PartPinDef{
				{Name: "PWM", X: 18, Y: 60, Kind: "io"},
				{Name: "VCC", X: 41, Y: 60, Kind: "vcc"},
				{Name: "GND", X: 64, Y: 60, Kind: "gnd"},
			},
		},
		{
			Type: "hcsr04", Name: "HC-SR04 Ultrasonic", Category: "Sensor", Width: 96, Height: 64,
			Pins: []PartPinDef{
				{Name: "VCC", X: 16, Y: 58, Kind: "vcc"},
				{Name: "TRIG", X: 38, Y: 58, Kind: "io"},
				{Name: "ECHO", X: 60, Y: 58, Kind: "io"},
				{Name: "GND", X: 82, Y: 58, Kind: "gnd"},
			},
		},
		{
			Type: "dht22", Name: "DHT22 Temp/Humidity", Category: "Sensor", Width: 76, Height: 70,
			Pins: []PartPinDef{
				{Name: "VCC", X: 16, Y: 64, Kind: "vcc"},
				{Name: "DATA", X: 38, Y: 64, Kind: "io"},
				{Name: "GND", X: 60, Y: 64, Kind: "gnd"},
			},
		},
		{
			Type: "lcd1602", Name: "LCD 16×2 (I2C)", Category: "Display", Width: 164, Height: 76,
			Pins: []PartPinDef{
				{Name: "GND", X: 24, Y: 70, Kind: "gnd"},
				{Name: "VCC", X: 60, Y: 70, Kind: "vcc"},
				{Name: "SDA", X: 100, Y: 70, Kind: "i2c"},
				{Name: "SCL", X: 136, Y: 70, Kind: "i2c"},
			},
			DefaultProps: map[string]string{"addr": "0x27", "line1": "lioside LCD 16x2", "line2": "I2C 0x27 Ready"},
		},
		{
			Type: "neopixel", Name: "NeoPixel Strip (8 LED)", Category: "Output", Width: 148, Height: 54,
			Pins: []PartPinDef{
				{Name: "GND", X: 26, Y: 48, Kind: "gnd"},
				{Name: "DIN", X: 74, Y: 48, Kind: "io"},
				{Name: "VCC", X: 122, Y: 48, Kind: "vcc"},
			},
			DefaultProps: map[string]string{"count": "8"},
		},
		{
			Type: "bme280", Name: "BME280 Pressure/Temp", Category: "Sensor", Width: 88, Height: 68,
			Pins: []PartPinDef{
				{Name: "VCC", X: 14, Y: 62, Kind: "vcc"},
				{Name: "GND", X: 34, Y: 62, Kind: "gnd"},
				{Name: "SCL", X: 54, Y: 62, Kind: "i2c"},
				{Name: "SDA", X: 74, Y: 62, Kind: "i2c"},
			},
			DefaultProps: map[string]string{"addr": "0x76"},
		},
	}
}

// PartSpecByType returns the catalog entry for partType.
func PartSpecByType(partType string) (PartSpec, bool) {
	for _, s := range PartCatalog() {
		if s.Type == partType {
			return s, true
		}
	}
	return PartSpec{}, false
}

// DefaultDiagram creates a starter 2D workbench with the board and one pre-wired status LED.
func DefaultDiagram(boardID string) *Diagram {
	b := BoardByID(boardID)
	ledPin := b.LEDName
	if ledPin == "" {
		ledPin = "D13"
	}
	return &Diagram{
		Version: 1,
		Board:   b.ID,
		Parts: []*PartInstance{
			{
				ID:    "led1",
				Type:  "led",
				Label: "Status LED",
				X:     b.Width + 54,
				Y:     36,
				Props: map[string]string{"color": "green"},
			},
		},
		Wires: []Wire{
			{From: "board." + ledPin, To: "led1.A", Color: "#98c379"},
			{From: "board.GND", To: "led1.C", Color: "#5c6370"},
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
	b := BoardByID(d.Board)
	n := 1
	for {
		cand := fmt.Sprintf("%s%d", strings.ReplaceAll(partType, "-", ""), n)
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
			col := len(d.Parts) % 2
			row := len(d.Parts) / 2
			inst := &PartInstance{
				ID:    cand,
				Type:  partType,
				Label: spec.Name,
				X:     b.Width + 54 + float32(col)*170,
				Y:     26 + float32(row)*115,
				Props: props,
			}
			switch partType {
			case "potentiometer":
				inst.Value = 50
			case "hcsr04":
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

// RemovePart removes a placed component and all wires attached to it.
func (d *Diagram) RemovePart(id string) {
	d.Parts = slices.DeleteFunc(d.Parts, func(p *PartInstance) bool { return p.ID == id })
	prefix := id + "."
	d.Wires = slices.DeleteFunc(d.Wires, func(w Wire) bool {
		return strings.HasPrefix(w.From, prefix) || strings.HasPrefix(w.To, prefix)
	})
}

// SetWire connects or replaces the wire attached to partPin (e.g. "led1.A" -> "board.GPIO2").
// Passing boardPin == "" removes any wire from partPin.
func (d *Diagram) SetWire(partPin, boardPin, colorHex string) {
	d.Wires = slices.DeleteFunc(d.Wires, func(w Wire) bool {
		return w.From == partPin || w.To == partPin
	})
	if strings.TrimSpace(boardPin) == "" {
		return
	}
	if colorHex == "" {
		colorHex = defaultWireColor(partPin, boardPin)
	}
	d.Wires = append(d.Wires, Wire{From: boardPin, To: partPin, Color: colorHex})
}

// ConnectedBoardPin returns the board pin terminal (e.g. "board.GPIO2") connected to partPin, or "".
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

	// Time-travel snapshots (ring of up to 12 snapshots)
	Snapshots [][]byte

	// UART callback
	OnUARTByte func(uart uint32, b byte)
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
		if p.Kind == PinIO && len(watched) < 6 && !slices.Contains(watched, p.Name) {
			watched = append(watched, p.Name)
		}
	}
	return &Bench{
		Diagram:     d,
		Board:       b,
		OLED:        NewSSD1306(0x3C),
		TFT:         NewSPITFT(240, 240),
		WatchedPins: watched,
	}
}

// AttachEngine binds a loaded Lioslab WASM Engine and wires its peripheral callbacks into Bench.
func (b *Bench) AttachEngine(eng *Engine) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Engine = eng
	b.Samples = nil
	b.Snapshots = nil
	if eng != nil {
		b.PinSnap = eng.ReadPins()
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
			if b.OLED != nil {
				return b.OLED.HandleI2C(op, data)
			}
			return 0
		},
		OnSPI: func(_ uint32, mosi, bits uint32, _ uint64) uint32 {
			b.mu.Lock()
			defer b.mu.Unlock()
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
			if bp, ok := b.Board.PinByPad(int(pin)); ok && slices.Contains(b.WatchedPins, bp.Name) {
				hz := uint64(16_000_000)
				if b.Engine != nil && b.Engine.ClockHz() > 0 {
					hz = uint64(b.Engine.ClockHz())
				}
				timeUs := (cycle * 1_000_000) / hz
				lvl := uint8(state & 1)
				b.Samples = append(b.Samples, LogicSample{TimeUs: timeUs, Pin: bp.Name, Level: lvl})
				if len(b.Samples) > 4000 {
					b.Samples = b.Samples[len(b.Samples)-3000:]
				}
			}
		},
	}
}

func (b *Bench) spiDCIsHighLocked() bool {
	// Look up any placed st7789's DC wire; default true (data) if unwired
	for _, p := range b.Diagram.Parts {
		if p.Type == "st7789" {
			term := b.Diagram.ConnectedBoardPin(p.ID + ".DC")
			if strings.HasPrefix(term, "board.") {
				if bp, ok := b.Board.FindPin(strings.TrimPrefix(term, "board.")); ok && bp.Pad >= 0 && bp.Pad < len(b.PinSnap) {
					return b.PinSnap[bp.Pad].Level == LevelHigh
				}
			}
		}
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

	// 2. Step WASM CPU
	stopCode, err := eng.Run(ctx, cycles)
	if err != nil {
		return stopCode, err
	}

	// 3. Snapshot pin table & evaluate outputs (LEDs, RGB, buzzers, faults)
	pins := eng.ReadPins()
	b.mu.Lock()
	b.PinSnap = pins
	b.evaluatePartsLocked()
	b.mu.Unlock()
	return stopCode, nil
}

// CaptureSnapshot stores a linear-memory checkpoint for time-travel rewind.
func (b *Bench) CaptureSnapshot() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Engine == nil {
		return
	}
	if snap := b.Engine.Snapshot(); len(snap) > 0 {
		b.Snapshots = append(b.Snapshots, snap)
		if len(b.Snapshots) > 12 {
			b.Snapshots = b.Snapshots[len(b.Snapshots)-12:]
		}
	}
}

// Rewind restores the most recent time-travel snapshot.
func (b *Bench) Rewind() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Engine == nil || len(b.Snapshots) == 0 {
		return false
	}
	last := b.Snapshots[len(b.Snapshots)-1]
	b.Snapshots = b.Snapshots[:len(b.Snapshots)-1]
	if err := b.Engine.Restore(last); err != nil {
		return false
	}
	b.PinSnap = b.Engine.ReadPins()
	b.evaluatePartsLocked()
	return true
}

func (b *Bench) applyExternalInputs(ctx context.Context, eng *Engine) {
	b.mu.Lock()
	parts := append([]*PartInstance(nil), b.Diagram.Parts...)
	vcc := b.Board.VCCmV
	b.mu.Unlock()

	for _, p := range parts {
		switch p.Type {
		case "button", "switch":
			term := b.Diagram.ConnectedBoardPin(p.ID + ".1")
			if !strings.HasPrefix(term, "board.") {
				continue
			}
			bp, ok := b.Board.FindPin(strings.TrimPrefix(term, "board."))
			if !ok || bp.Pad < 0 {
				continue
			}
			other := b.Diagram.ConnectedBoardPin(p.ID + ".2")
			drivesHigh := strings.Contains(strings.ToUpper(other), "3V3") || strings.Contains(strings.ToUpper(other), "5V")
			if p.Pressed {
				if drivesHigh {
					eng.SetPinExt(ctx, bp.Pad, ExtHigh, vcc)
				} else {
					eng.SetPinExt(ctx, bp.Pad, ExtLow, 0)
				}
			} else {
				eng.SetPinExt(ctx, bp.Pad, ExtNone, 0)
			}
		case "potentiometer":
			term := b.Diagram.ConnectedBoardPin(p.ID + ".SIG")
			if !strings.HasPrefix(term, "board.") {
				continue
			}
			bp, ok := b.Board.FindPin(strings.TrimPrefix(term, "board."))
			if !ok || bp.Pad < 0 {
				continue
			}
			mv := uint16(float32(vcc) * (p.Value / 100.0))
			eng.SetPinExt(ctx, bp.Pad, ExtAnalog, mv)
		}
	}
}

func (b *Bench) resolveTerminalLevelLocked(term string) (level uint8, duty uint8, mv uint16, fault uint8, ok bool) {
	if !strings.HasPrefix(term, "board.") {
		return LevelZ, 0, 0, FaultNone, false
	}
	bp, found := b.Board.FindPin(strings.TrimPrefix(term, "board."))
	if !found {
		return LevelZ, 0, 0, FaultNone, false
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
	return LevelZ, 0, 0, FaultNone, false
}

func (b *Bench) evaluatePartsLocked() {
	for _, p := range b.Diagram.Parts {
		p.Warning = ""
		switch p.Type {
		case "led":
			aTerm := b.Diagram.ConnectedBoardPin(p.ID + ".A")
			cTerm := b.Diagram.ConnectedBoardPin(p.ID + ".C")
			aLvl, aDuty, _, aFault, aOk := b.resolveTerminalLevelLocked(aTerm)
			cLvl, _, _, cFault, cOk := b.resolveTerminalLevelLocked(cTerm)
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
			var sum float32
			for _, ch := range []string{"R", "G", "B"} {
				lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(b.Diagram.ConnectedBoardPin(p.ID + "." + ch))
				if ok && lvl == LevelHigh {
					sum += float32(max(int(duty), 128)) / 255.0
				}
			}
			if sum > 1 {
				sum = 1
			}
			p.Brightness = sum
		case "neopixel":
			lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(b.Diagram.ConnectedBoardPin(p.ID + ".DIN"))
			if ok && (lvl == LevelHigh || duty > 0) {
				p.Brightness = 0.85
			} else {
				p.Brightness = 0
			}
		case "buzzer":
			lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(b.Diagram.ConnectedBoardPin(p.ID + ".+"))
			if ok && (lvl == LevelHigh || duty > 0) {
				p.ActiveHz = 440 + float32(duty)*4
			} else {
				p.ActiveHz = 0
			}
		case "servo":
			_, duty, _, _, ok := b.resolveTerminalLevelLocked(b.Diagram.ConnectedBoardPin(p.ID + ".PWM"))
			if ok && duty > 0 {
				p.Value = float32(duty) / 255.0 * 180.0
			}
		}
	}
}

// BuiltInLEDBrightness returns 0..1 brightness for the board's onboard LED.
func (b *Bench) BuiltInLEDBrightness() float32 {
	b.mu.Lock()
	defer b.mu.Unlock()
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

// SummaryForAI produces a compact diagnostic snapshot for the ACP Agent Panel's `+ Sim State` chip.
func (b *Bench) SummaryForAI(timeUs float64) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var sb strings.Builder
	fmt.Fprintf(&sb, "Board: %s (%s) | Virtual Time: %.2f ms\n", b.Board.Name, b.Board.ID, timeUs/1000.0)
	if len(b.Diagram.Parts) > 0 {
		sb.WriteString("Components:\n")
		for _, p := range b.Diagram.Parts {
			fmt.Fprintf(&sb, "- %s (%s): brightness=%.2f pressed=%v val=%.1f warn=%q\n",
				p.ID, p.Type, p.Brightness, p.Pressed, p.Value, p.Warning)
		}
	}
	if len(b.Diagram.Wires) > 0 {
		sb.WriteString("Wires:\n")
		for _, w := range b.Diagram.Wires {
			fmt.Fprintf(&sb, "- %s <-> %s\n", w.From, w.To)
		}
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

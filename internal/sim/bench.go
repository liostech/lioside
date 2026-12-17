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

// PartCatalog returns all 115 official Lioslab 2D components with their exact SVG artwork & pin layouts.
func PartCatalog() []PartSpec {
	return loadCatalog().Parts
}

// PartSpecByType returns the catalog entry for partType (handling convenient aliases).
func PartSpecByType(partType string) (PartSpec, bool) {
	t := strings.ToLower(strings.TrimSpace(partType))
	aliases := map[string]string{
		"switch":   "slide-switch",
		"hcsr04":   "hc-sr04",
		"neopixel": "ws2812",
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

// AddWire connects any two terminals (board<->part, part<->part, breadboard, etc.) without removing unrelated wires.
func (d *Diagram) AddWire(from, to, colorHex string) bool {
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
	d.Wires = append(d.Wires, Wire{From: from, To: to, Color: colorHex})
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
	b.Snapshots.Clear()
	if eng != nil {
		b.PinSnap = eng.ReadPinsInto(b.PinSnap)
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

	// 3. Snapshot pin table in place (zero-alloc) & evaluate outputs
	b.mu.Lock()
	b.PinSnap = eng.ReadPinsInto(b.PinSnap)
	b.evaluatePartsLocked()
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

func (b *Bench) applyExternalInputs(ctx context.Context, eng *Engine) {
	b.mu.Lock()
	parts := append([]*PartInstance(nil), b.Diagram.Parts...)
	vcc := b.Board.VCCmV
	b.mu.Unlock()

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
						eng.SetPinExt(ctx, pad, ExtHigh, vcc)
					} else {
						eng.SetPinExt(ctx, pad, ExtLow, 0)
					}
				} else {
					eng.SetPinExt(ctx, pad, ExtNone, 0)
				}
			}
		case "slide-switch", "switch":
			cPads, _, _ := b.netTargets(p.ID+".C", p.ID+".1")
			_, r1, has1 := b.netTargets(p.ID + ".1")
			_, r2, has2 := b.netTargets(p.ID + ".2")
			for _, pad := range cPads {
				if p.Pressed && has2 {
					if r2 > 0 {
						eng.SetPinExt(ctx, pad, ExtHigh, vcc)
					} else {
						eng.SetPinExt(ctx, pad, ExtLow, 0)
					}
				} else if !p.Pressed && has1 {
					if r1 > 0 {
						eng.SetPinExt(ctx, pad, ExtHigh, vcc)
					} else {
						eng.SetPinExt(ctx, pad, ExtLow, 0)
					}
				} else {
					eng.SetPinExt(ctx, pad, ExtNone, 0)
				}
			}
		case "potentiometer":
			wiperPads, _, _ := b.netTargets(p.ID+".W", p.ID+".SIG")
			mv := uint16(float32(vcc) * (p.Value / 100.0))
			for _, pad := range wiperPads {
				eng.SetPinExt(ctx, pad, ExtAnalog, mv)
			}
		}
	}
}

// netNeighbors returns all terminals electrically connected to term via wires, resistors,
// closed buttons/switches, or breadboard rows (matching Lioslab's circuit net semantics).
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
		case "resistor":
			if traversePassives {
				if pin == "1" {
					out = append(out, pid+".2")
				} else if pin == "2" {
					out = append(out, pid+".1")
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
		case "breadboard":
			// Standard breadboard internal connections: aN..eN, fN..jN, and power rails
			if len(pin) >= 2 {
				col := pin[0]
				row := pin[1:]
				if col >= 'a' && col <= 'e' {
					for c := byte('a'); c <= 'e'; c++ {
						if c != col {
							out = append(out, fmt.Sprintf("%s.%c%s", pid, c, row))
						}
					}
				} else if col >= 'f' && col <= 'j' {
					for c := byte('f'); c <= 'j'; c++ {
						if c != col {
							out = append(out, fmt.Sprintf("%s.%c%s", pid, c, row))
						}
					}
				}
			}
		}
		break
	}
	return out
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
// breadboard strips, and closed buttons/switches) to find its driving voltage/logic level.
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
		for _, nxt := range b.netNeighborsLocked(cur, true) {
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	return LevelZ, 0, 0, FaultNone, false
}

func (b *Bench) evaluatePartsLocked() {
	for _, p := range b.Diagram.Parts {
		p.Warning = ""
		switch p.Type {
		case "led":
			aLvl, aDuty, _, aFault, aOk := b.resolveTerminalLevelLocked(p.ID + ".A")
			// Lioslab LED uses K for cathode; also accept C for backward compatibility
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
			var sum float32
			for _, ch := range []string{"R", "G", "B"} {
				lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(p.ID + "." + ch)
				if ok && lvl == LevelHigh {
					sum += float32(max(int(duty), 128)) / 255.0
				}
			}
			if sum > 1 {
				sum = 1
			}
			p.Brightness = sum
		case "ws2812", "neopixel":
			lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(p.ID + ".DIN")
			if ok && (lvl == LevelHigh || duty > 0) {
				p.Brightness = 0.85
			} else {
				p.Brightness = 0
			}
		case "buzzer":
			lvl, duty, _, _, ok := b.resolveTerminalLevelLocked(p.ID + ".+")
			if ok && (lvl == LevelHigh || duty > 0) {
				p.ActiveHz = 440 + float32(duty)*4
			} else {
				p.ActiveHz = 0
			}
		case "servo":
			_, duty, _, _, ok := b.resolveTerminalLevelLocked(p.ID + ".PWM")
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

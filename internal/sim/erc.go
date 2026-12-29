package sim

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ERCReport summarizes deterministic Electrical Rule Check auto-fixes and remaining warnings.
type ERCReport struct {
	OK       bool     `json:"ok"`
	Fixed    []string `json:"fixed"`
	Warnings []string `json:"warnings"`
}

// CodeCheckReport summarizes firmware-vs-wiring and virtual peripheral checks (mirroring lioslab.dev ai-erc.ts).
type CodeCheckReport struct {
	OK           bool     `json:"ok"`
	CheckedFiles []string `json:"checkedFiles"`
	CodePins     []int    `json:"codePins,omitempty"`
	WiredPins    []int    `json:"wiredPins,omitempty"`
	Warnings     []string `json:"warnings"`
	Suggestions  []string `json:"suggestions,omitempty"`
}

var (
	rePowerPin = regexp.MustCompile(`(?i)^(3V3|3V3_\d+|5V|5V_\d+|VIN|VCC|VDD|VBUS|V\+)$`)
	reGndPin   = regexp.MustCompile(`(?i)^(GND|GND_\d+|VSS|V-|0V)$`)
	reBBRail   = regexp.MustCompile(`^([pnqm])(\d+)$`)
	reBBStrip  = regexp.MustCompile(`^([tb])(\d+)[a-e]$`)
	reBoardNum = regexp.MustCompile(`(?i)^(?:gpio|io|gp|d|pin)?(\d+)$`)

	reCppPinCall  = regexp.MustCompile(`\b(?:pinMode|digitalWrite|digitalRead|analogWrite|analogRead|tone|noTone)\s*\(\s*(\d{1,2})\b`)
	reServoAttach = regexp.MustCompile(`\.attach\s*\(\s*(\d{1,2})\b`)
	rePinDefine   = regexp.MustCompile(`(?m)^\s*#define\s+[A-Z0-9_]*(?:PIN|LED|BTN|BUTTON|SERVO|TRIG|ECHO|MOTOR|RELAY|BUZZER|SDA|SCL|CS|DC|RST)[A-Z0-9_]*\s+(\d{1,2})\b`)
	reCppConstPin = regexp.MustCompile(`(?m)\b(?:constexpr|const|static\s+const)\s+(?:unsigned\s+)?(?:int|uint8_t|int8_t|byte|gpio_num_t)\s+[A-Za-z0-9_]*(?:PIN|LED|BTN|BUTTON|SERVO|TRIG|ECHO|MOTOR|RELAY|BUZZER|SDA|SCL|CS|DC|RST)[A-Za-z0-9_]*\s*=\s*(\d{1,2})\b`)
	rePyPin       = regexp.MustCompile(`\bPin\s*\(\s*(\d{1,2})\b`)
	reWifiBegin   = regexp.MustCompile(`\bWiFi\.begin\s*\(\s*"([^"]*)"(?:\s*,\s*"([^"]*)")?`)
	rePyWifiConn  = regexp.MustCompile(`\.\s*connect\s*\(\s*["']([^"']*)["'](?:\s*,\s*["']([^"']*)["'])?`)
)

type unionFind struct {
	parent map[string]string
}

func newUnionFind() *unionFind {
	return &unionFind{parent: make(map[string]string)}
}

func (u *unionFind) find(x string) string {
	p, ok := u.parent[x]
	if !ok {
		u.parent[x] = x
		return x
	}
	if p != x {
		u.parent[x] = u.find(p)
		return u.parent[x]
	}
	return p
}

func (u *unionFind) union(a, b string) {
	ra, rb := u.find(a), u.find(b)
	if ra != rb {
		u.parent[ra] = rb
	}
}

func splitEndpoint(ep string) (id, pin string, ok bool) {
	i := strings.IndexByte(ep, '.')
	if i <= 0 || i >= len(ep)-1 {
		return "", "", false
	}
	return strings.TrimSpace(ep[:i]), strings.TrimSpace(ep[i+1:]), true
}

func resolveBoardPinAlias(b *BoardDef, rawPin string) (string, bool) {
	if b == nil {
		return rawPin, true
	}
	for _, p := range b.Pins {
		if p.Name == rawPin {
			return p.Name, true
		}
	}
	for _, p := range b.Pins {
		if strings.EqualFold(p.Name, rawPin) {
			return p.Name, true
		}
	}
	low := strings.ToLower(strings.TrimSpace(rawPin))
	if low == "3.3v" || low == "vcc" || low == "vdd" {
		for _, cand := range []string{"3V3", "5V", "VCC", "VIN"} {
			for _, p := range b.Pins {
				if p.Name == cand {
					return p.Name, true
				}
			}
		}
	}
	if low == "gnd" || low == "ground" || low == "vss" {
		for _, p := range b.Pins {
			if strings.EqualFold(p.Name, "GND") {
				return p.Name, true
			}
		}
	}
	if m := reBoardNum.FindStringSubmatch(rawPin); len(m) == 2 {
		n := m[1]
		for _, pref := range []string{"IO", "D", "GP", "GPIO", "P"} {
			cand := pref + n
			for _, p := range b.Pins {
				if strings.EqualFold(p.Name, cand) {
					return p.Name, true
				}
			}
		}
	}
	return rawPin, false
}

func resolvePartPinAlias(partType, rawPin string) (string, bool) {
	spec, ok := PartSpecByType(partType)
	if !ok {
		return rawPin, false
	}
	for _, p := range spec.Pins {
		if p.Name == rawPin {
			return p.Name, true
		}
	}
	for _, p := range spec.Pins {
		if strings.EqualFold(p.Name, rawPin) {
			return p.Name, true
		}
	}
	low := strings.ToLower(strings.TrimSpace(rawPin))
	alias := ""
	switch spec.Type {
	case "button":
		switch low {
		case "1", "a", "in":
			alias = "1a"
		case "2", "b", "out":
			alias = "2a"
		}
	case "led":
		switch low {
		case "+", "anode", "pos", "in", "1":
			alias = "A"
		case "-", "cathode", "neg", "gnd", "2":
			alias = "K"
		}
	case "resistor":
		switch low {
		case "a", "in", "l", "left":
			alias = "1"
		case "b", "out", "r", "right":
			alias = "2"
		}
	case "pot":
		switch low {
		case "vcc", "+", "1":
			alias = "L"
		case "sig", "out", "s", "wiper", "2":
			alias = "W"
		case "gnd", "-", "3":
			alias = "R"
		}
	case "buzzer":
		switch low {
		case "vcc", "pos", "in", "1", "sig":
			alias = "+"
		case "gnd", "neg", "2":
			alias = "-"
		}
	}
	if alias != "" {
		for _, p := range spec.Pins {
			if p.Name == alias {
				return p.Name, true
			}
		}
	}
	return rawPin, false
}

func breadboardInternalNet(partID, pin string) string {
	if m := reBBRail.FindStringSubmatch(pin); len(m) == 3 {
		return partID + ":rail:" + m[1]
	}
	if m := reBBStrip.FindStringSubmatch(pin); len(m) == 3 {
		return partID + ":strip:" + m[1] + m[2]
	}
	return ""
}

// ValidateAndFixCircuit runs Lioslab's deterministic Electrical Rule Check (ERC) on a diagram.
// When autoFix is true, common LLM pin typos, duplicate/self-loop wires, and 4-pin button dead shorts are repaired in place.
func ValidateAndFixCircuit(d *Diagram, autoFix bool) ERCReport {
	rep := ERCReport{OK: true}
	if d == nil {
		rep.OK = false
		rep.Warnings = append(rep.Warnings, "No active circuit diagram.")
		return rep
	}

	board := BoardByID(d.Board)
	partByID := make(map[string]*PartInstance, len(d.Parts))
	for _, p := range d.Parts {
		if p == nil {
			continue
		}
		if _, ok := PartSpecByType(p.Type); !ok {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("Unknown component type %q on part %q — check sim_part_info catalog.", p.Type, p.ID))
		}
		partByID[p.ID] = p
	}

	// 1. Normalize endpoints, remove self-loops & duplicates, validate pin names.
	seenWires := make(map[string]bool)
	cleaned := make([]Wire, 0, len(d.Wires))
	for _, w := range d.Wires {
		from, to := strings.TrimSpace(w.From), strings.TrimSpace(w.To)
		fixEnd := func(ep string) (string, bool) {
			oid, pin, ok := splitEndpoint(ep)
			if !ok {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Malformed wire endpoint %q (expected <owner>.<pin>).", ep))
				return ep, false
			}
			if oid == "board" {
				np, valid := resolveBoardPinAlias(board, pin)
				if !valid {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("Invalid board pin %q on %s.", pin, board.Name))
					return ep, false
				}
				if np != pin {
					rep.Fixed = append(rep.Fixed, fmt.Sprintf("Normalized board.%s -> board.%s", pin, np))
					return "board." + np, true
				}
				return "board." + np, true
			}
			p, exists := partByID[oid]
			if !exists {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Wire references unknown part %q (%s).", oid, ep))
				return ep, false
			}
			np, valid := resolvePartPinAlias(p.Type, pin)
			if !valid {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Invalid pin %q on %s (%s).", pin, p.ID, p.Type))
				return ep, false
			}
			if np != pin {
				rep.Fixed = append(rep.Fixed, fmt.Sprintf("Normalized %s.%s -> %s.%s", oid, pin, oid, np))
				return oid + "." + np, true
			}
			return oid + "." + np, true
		}

		nf, okF := fixEnd(from)
		nt, okT := fixEnd(to)
		if !okF || !okT {
			if !autoFix {
				cleaned = append(cleaned, w)
			}
			continue
		}
		if nf == nt {
			rep.Fixed = append(rep.Fixed, fmt.Sprintf("Removed self-loop wire %s", nf))
			continue
		}
		k1, k2 := nf+"|"+nt, nt+"|"+nf
		if seenWires[k1] || seenWires[k2] {
			rep.Fixed = append(rep.Fixed, fmt.Sprintf("Removed duplicate wire %s <-> %s", nf, nt))
			continue
		}
		seenWires[k1] = true
		w.From, w.To = nf, nt
		cleaned = append(cleaned, w)
	}

	// 2. Detect & auto-fix 4-pin tactile push-button same-side shorts (1a<->1b or 2a<->2b).
	for _, p := range d.Parts {
		if p == nil || p.Type != "button" {
			continue
		}
		usedPins := map[string]int{}
		for i, w := range cleaned {
			for _, ep := range []string{w.From, w.To} {
				oid, pin, ok := splitEndpoint(ep)
				if ok && oid == p.ID {
					usedPins[pin] = i
				}
			}
		}
		has1a, has1b := usedPins["1a"] >= 0, usedPins["1b"] >= 0
		has2a, has2b := usedPins["2a"] >= 0, usedPins["2b"] >= 0
		_, ok1a := usedPins["1a"]
		_, ok1b := usedPins["1b"]
		_, ok2a := usedPins["2a"]
		_, ok2b := usedPins["2b"]
		_, _ = has1a, has1b
		_, _ = has2a, has2b
		if ok1a && ok1b && !ok2a && !ok2b {
			if autoFix {
				idx := usedPins["1b"]
				if cleaned[idx].From == p.ID+".1b" {
					cleaned[idx].From = p.ID + ".2a"
				} else if cleaned[idx].To == p.ID+".1b" {
					cleaned[idx].To = p.ID + ".2a"
				}
				rep.Fixed = append(rep.Fixed, fmt.Sprintf("Fixed shorted button %s (1a/1b are shorted internally -> moved 1b to 2a)", p.ID))
			} else {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Button %s is wired to 1a & 1b which are internally shorted! Wire across 1a<->2a instead.", p.ID))
			}
		} else if ok2a && ok2b && !ok1a && !ok1b {
			if autoFix {
				idx := usedPins["2b"]
				if cleaned[idx].From == p.ID+".2b" {
					cleaned[idx].From = p.ID + ".1a"
				} else if cleaned[idx].To == p.ID+".2b" {
					cleaned[idx].To = p.ID + ".1a"
				}
				rep.Fixed = append(rep.Fixed, fmt.Sprintf("Fixed shorted button %s (2a/2b are shorted internally -> moved 2b to 1a)", p.ID))
			} else {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Button %s is wired to 2a & 2b which are internally shorted! Wire across 1a<->2a instead.", p.ID))
			}
		}
	}

	if autoFix {
		d.Wires = cleaned
	}

	// 3. Build union-find netlist (including breadboard internal rails/strips) for electrical checks.
	uf := newUnionFind()
	wireTouchCount := map[string]int{}
	for _, w := range cleaned {
		uf.union(w.From, w.To)
		wireTouchCount[w.From]++
		wireTouchCount[w.To]++
		for _, ep := range []string{w.From, w.To} {
			oid, pin, ok := splitEndpoint(ep)
			if !ok {
				continue
			}
			if p := partByID[oid]; p != nil && p.Type == "breadboard" {
				if bbNet := breadboardInternalNet(oid, pin); bbNet != "" {
					uf.union(ep, bbNet)
				}
			}
		}
	}

	// Collect all board power & ground roots
	powerRoots := map[string]bool{}
	gndRoots := map[string]bool{}
	for _, w := range cleaned {
		for _, ep := range []string{w.From, w.To} {
			oid, pin, ok := splitEndpoint(ep)
			if !ok || oid != "board" {
				continue
			}
			if rePowerPin.MatchString(pin) {
				powerRoots[uf.find(ep)] = true
			}
			if reGndPin.MatchString(pin) {
				gndRoots[uf.find(ep)] = true
			}
		}
	}
	for r := range powerRoots {
		if gndRoots[r] {
			rep.Warnings = append(rep.Warnings, "CRITICAL: Direct VCC/3V3/5V <-> GND short circuit detected on the netlist!")
			break
		}
	}

	// Map resistor nets to check LED series resistance.
	resistorNets := map[string]bool{}
	for _, p := range d.Parts {
		if p != nil && p.Type == "resistor" {
			resistorNets[uf.find(p.ID+".1")] = true
			resistorNets[uf.find(p.ID+".2")] = true
		}
	}

	// 4. Per-part electrical checks (LED resistor, missing power/GND, ESP32 flash/input-only pin warnings)
	for _, p := range d.Parts {
		if p == nil {
			continue
		}
		spec, ok := PartSpecByType(p.Type)
		if !ok {
			continue
		}
		if p.Type == "led" {
			aRoot := uf.find(p.ID + ".A")
			kRoot := uf.find(p.ID + ".K")
			hasA := wireTouchCount[p.ID+".A"] > 0
			hasK := wireTouchCount[p.ID+".K"] > 0
			if !hasA || !hasK {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("LED %s is missing a connection (A wired=%v, K wired=%v).", p.ID, hasA, hasK))
			} else if !resistorNets[aRoot] && !resistorNets[kRoot] {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("LED %s has no series current-limiting resistor (add a 220Ω resistor in series to avoid overcurrent).", p.ID))
			}
		}
		// Check required power/GND pins on active modules
		for _, pp := range spec.Pins {
			ep := p.ID + "." + pp.Name
			if wireTouchCount[ep] > 0 {
				continue
			}
			if reGndPin.MatchString(pp.Name) && p.Type != "breadboard" && p.Type != "resistor" && p.Type != "led" {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Part %s (%s) is missing a GND connection on pin %s.", p.ID, p.Type, pp.Name))
			} else if rePowerPin.MatchString(pp.Name) && p.Type != "breadboard" && p.Type != "motor" && p.Type != "buzzer" && p.Type != "led" && p.Type != "resistor" {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Part %s (%s) is missing a power connection on pin %s.", p.ID, p.Type, pp.Name))
			}
		}
	}

	// 5. Board-specific pin hazard checks (ESP32 flash pins IO6-11, ESP32-S3 flash pins IO26-32)
	chip := ""
	if board != nil {
		chip = strings.ToLower(board.Chip)
	}
	for _, w := range cleaned {
		for _, ep := range []string{w.From, w.To} {
			oid, pin, ok := splitEndpoint(ep)
			if !ok || oid != "board" {
				continue
			}
			m := reBoardNum.FindStringSubmatch(pin)
			if len(m) != 2 {
				continue
			}
			n, _ := strconv.Atoi(m[1])
			if chip == "esp32" && n >= 6 && n <= 11 {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Pin board.%s is connected to integrated SPI Flash on ESP32 and should not be used.", pin))
			}
			if chip == "esp32s3" && n >= 26 && n <= 32 {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Pin board.%s is reserved for SPI Flash/PSRAM on ESP32-S3.", pin))
			}
		}
	}

	rep.OK = len(rep.Warnings) == 0
	return rep
}

// ValidateFirmwareCode cross-checks firmware source files in projectDir against the active circuit wiring
// and virtual Wi-Fi settings, catching pin mismatches and placeholder Wi-Fi credentials before compiling.
func ValidateFirmwareCode(projectDir string, d *Diagram, wifiSSID, wifiPass string) CodeCheckReport {
	rep := CodeCheckReport{OK: true}
	if strings.TrimSpace(projectDir) == "" {
		return rep
	}

	// Collect wired board GPIO numbers from lioslab.json
	wiredSet := map[int]bool{}
	if d != nil {
		for _, w := range d.Wires {
			for _, ep := range []string{w.From, w.To} {
				oid, pin, ok := splitEndpoint(ep)
				if !ok || oid != "board" {
					continue
				}
				if m := reBoardNum.FindStringSubmatch(pin); len(m) == 2 {
					if n, err := strconv.Atoi(m[1]); err == nil {
						wiredSet[n] = true
					}
				}
			}
		}
	}
	for n := range wiredSet {
		rep.WiredPins = append(rep.WiredPins, n)
	}
	slices.Sort(rep.WiredPins)

	// Read firmware files in src/ and include/
	codeSet := map[int]bool{}
	for _, sub := range []string{"src", "include"} {
		dir := filepath.Join(projectDir, sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext != ".cpp" && ext != ".c" && ext != ".ino" && ext != ".h" && ext != ".hpp" && ext != ".py" {
				continue
			}
			rel := sub + "/" + e.Name()
			raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil || len(raw) == 0 {
				continue
			}
			src := string(raw)
			rep.CheckedFiles = append(rep.CheckedFiles, rel)

			for _, re := range []*regexp.Regexp{reCppPinCall, reServoAttach, rePinDefine, reCppConstPin, rePyPin} {
				for _, m := range re.FindAllStringSubmatch(src, -1) {
					if len(m) == 2 {
						if n, err := strconv.Atoi(m[1]); err == nil {
							codeSet[n] = true
						}
					}
				}
			}

			// Virtual Wi-Fi credential check (matching lioslab.dev ai-erc.ts)
			checkWifi := func(ssid, pass string) {
				if ssid == "" {
					return
				}
				if ssid == "lioslab" && pass == "" {
					return
				}
				if wifiSSID != "" && ssid == wifiSSID && pass == wifiPass {
					return
				}
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s connects to Wi-Fi %q which doesn't match simulator virtual Wi-Fi (open \"lioslab\" or configured %q).", rel, ssid, wifiSSID))
				rep.Suggestions = append(rep.Suggestions, `Use WiFi.begin("lioslab") for open virtual Wi-Fi or match the SSID/password in Simulator -> Network.`)
			}
			for _, m := range reWifiBegin.FindAllStringSubmatch(src, -1) {
				pass := ""
				if len(m) > 2 {
					pass = m[2]
				}
				checkWifi(m[1], pass)
			}
			for _, m := range rePyWifiConn.FindAllStringSubmatch(src, -1) {
				pass := ""
				if len(m) > 2 {
					pass = m[2]
				}
				checkWifi(m[1], pass)
			}
		}
	}

	for n := range codeSet {
		rep.CodePins = append(rep.CodePins, n)
	}
	slices.Sort(rep.CodePins)

	// Cross-check pins used in firmware vs wired in lioslab.json (only warn if diagram has parts)
	if d != nil && len(d.Parts) > 0 {
		board := BoardByID(d.Board)
		onboardLED := -1
		if board != nil && board.ID == "uno" {
			onboardLED = 13
		} else if board != nil && board.ID == "esp32" {
			onboardLED = 2
		}
		for _, n := range rep.CodePins {
			if n == onboardLED {
				continue
			}
			if !wiredSet[n] {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Firmware uses GPIO/pin %d, but board pin %d is not wired to any component in lioslab.json.", n, n))
			}
		}
		for _, n := range rep.WiredPins {
			if len(rep.CodePins) > 0 && !codeSet[n] {
				rep.Suggestions = append(rep.Suggestions, fmt.Sprintf("Board pin %d is wired in lioslab.json — verify your firmware initializes/reads it if not using I2C/SPI default pins.", n))
			}
		}
	}

	rep.OK = len(rep.Warnings) == 0
	return rep
}

package sim

import (
	"fmt"
	"slices"
	"strings"
)

// commonPinInfo mirrors Lioslab's packages/sdk/src/pin-info.ts COMMON pin roles.
var commonPinInfo = map[string]string{
	"GND":  "Ground (0V) -> connect to board.GND",
	"VCC":  "Power supply -> connect to board.3V3 or board.5V",
	"VDD":  "Power supply -> connect to board.3V3 or board.5V",
	"VIN":  "Power supply input -> connect to board.5V or board.3V3",
	"V+":   "Power supply (4.8–6V) -> connect to board.5V or board.3V3",
	"SCL":  "I2C clock -> connect to board I2C SCL GPIO",
	"SDA":  "I2C data -> connect to board I2C SDA GPIO",
	"SCK":  "SPI clock -> connect to board SPI SCK GPIO",
	"CLK":  "Clock input -> connect to board GPIO",
	"MOSI": "SPI MOSI (board -> module)",
	"MISO": "SPI MISO (module -> board)",
	"CS":   "SPI chip select (active LOW)",
	"RST":  "Reset (active LOW)",
	"DC":   "SPI Data/Command (HIGH=pixels, LOW=command)",
	"BL":   "Display backlight (HIGH=on)",
	"LED":  "Display backlight (HIGH or 3V3=on)",
}

// partPinInfo provides accurate per-part pin descriptions ported from Lioslab's pin-info.ts
// so AI agents never hallucinate pin names or miss required series resistors / power rails.
var partPinInfo = map[string]map[string]string{
	"led": {
		"A": "Anode (+), connect to GPIO through a 220–330 Ohm series resistor",
		"K": "Cathode (-), connect to board.GND (or via series resistor)",
	},
	"rgb-led": {
		"R": "Red anode (needs series resistor to GPIO)",
		"G": "Green anode (needs series resistor to GPIO)",
		"B": "Blue anode (needs series resistor to GPIO)",
		"K": "Common cathode (-) -> board.GND",
	},
	"resistor": {
		"1": "Terminal 1 (non-polarized, default props: {\"resistance\":\"220\"})",
		"2": "Terminal 2 (non-polarized)",
	},
	"button": {
		"1a": "Side 1 contact (joined internally to 1b) -> connect to GPIO (INPUT_PULLUP)",
		"1b": "Side 1 contact (joined internally to 1a)",
		"2a": "Side 2 contact (joined to 1a/1b while pressed) -> connect to board.GND",
		"2b": "Side 2 contact (joined internally to 2a)",
	},
	"slide-switch": {
		"1": "Off-position contact -> board.GND",
		"C": "Common wiper contact -> board GPIO",
		"2": "On-position contact -> board.3V3 / board.5V",
	},
	"potentiometer": {
		"1": "Track end 1 -> board.GND",
		"W": "Wiper analog output (0..VCC) -> board ADC GPIO",
		"2": "Track end 2 -> board.3V3 or board.5V",
	},
	"buzzer": {
		"+": "Signal input -> board GPIO (drive with tone() or LEDC PWM)",
		"-": "Ground -> board.GND",
	},
	"servo": {
		"GND": "Ground (brown wire) -> board.GND",
		"V+":  "Power 4.8–6V (red wire) -> board.5V or board.3V3",
		"PWM": "Control signal (orange wire, 50Hz 0.5–2.5ms pulse) -> board PWM GPIO",
	},
	"motor": {
		"+": "Positive terminal (forward when positive; use PWM GPIO or H-bridge driver)",
		"-": "Negative terminal -> board.GND or H-bridge output",
	},
	"stepper": {
		"IN1": "Coil A+ -> board GPIO",
		"IN2": "Coil A- -> board GPIO",
		"IN3": "Coil B+ -> board GPIO",
		"IN4": "Coil B- -> board GPIO",
		"VCC": "5V supply -> board.5V",
	},
	"a4988": {
		"STEP": "Step pulse input (rising edge steps motor) -> board GPIO",
		"DIR":  "Direction input (HIGH=CW, LOW=CCW) -> board GPIO",
		"EN":   "Enable (active LOW) -> board.GND or GPIO",
	},
	"relay": {
		"VCC": "Coil supply (5V)",
		"GND": "Ground -> board.GND",
		"IN":  "Control input -> board GPIO",
		"COM": "Switch common",
		"NO":  "Normally open contact",
		"NC":  "Normally closed contact",
	},
	"ws2812": {
		"DIN":  "NeoPixel data input -> board GPIO",
		"DOUT": "Daisy-chain data output",
		"VDD":  "5V supply -> board.5V",
		"GND":  "Ground -> board.GND",
	},
	"ssd1306": {
		"VCC": "3.3–5V supply -> board.3V3",
		"GND": "Ground -> board.GND",
		"SCL": "I2C clock (0x3C) -> board I2C SCL",
		"SDA": "I2C data (0x3C) -> board I2C SDA",
	},
	"sh1106": {
		"VCC": "3.3–5V supply -> board.3V3",
		"GND": "Ground -> board.GND",
		"SCL": "I2C clock (0x3C) -> board I2C SCL",
		"SDA": "I2C data (0x3C) -> board I2C SDA",
	},
	"ili9341-touch": {
		"VCC":   "3.3V supply -> board.3V3",
		"GND":   "Ground -> board.GND",
		"CS":    "TFT SPI CS (active LOW)",
		"DC":    "TFT Data/Command",
		"MOSI":  "SPI MOSI",
		"SCK":   "SPI SCK",
		"LED":   "Backlight -> board.3V3 or GPIO",
		"T_CLK": "XPT2046 touch SPI clock",
		"T_CS":  "XPT2046 touch CS (active LOW)",
		"T_DIN": "XPT2046 touch MOSI",
		"T_DO":  "XPT2046 touch MISO",
		"T_IRQ": "XPT2046 touch interrupt (active LOW)",
	},
	"hc-sr04": {
		"VCC":  "5V supply -> board.5V",
		"GND":  "Ground -> board.GND",
		"TRIG": "Trigger pulse input (10us HIGH) -> board GPIO",
		"ECHO": "Echo pulse output -> board GPIO",
	},
	"dht22": {
		"VCC":  "3.3–5V supply -> board.3V3",
		"DATA": "1-Wire data pin -> board GPIO",
		"GND":  "Ground -> board.GND",
	},
	"dht11": {
		"VCC":  "3.3–5V supply -> board.3V3",
		"DATA": "1-Wire data pin -> board GPIO",
		"GND":  "Ground -> board.GND",
	},
	"bme280": {
		"VCC": "3.3V supply -> board.3V3",
		"GND": "Ground -> board.GND",
		"SCL": "I2C clock (0x76/0x77) -> board SCL",
		"SDA": "I2C data -> board SDA",
	},
	"max98357a": {
		"VIN":  "2.5–5.5V supply -> board.5V or board.3V3",
		"GND":  "Ground -> board.GND",
		"BCLK": "I2S bit clock -> board GPIO",
		"LRC":  "I2S left/right word clock -> board GPIO",
		"DIN":  "I2S serial audio data -> board GPIO",
	},
	"inmp441": {
		"VDD": "3.3V supply -> board.3V3",
		"GND": "Ground -> board.GND",
		"SCK": "I2S serial clock -> board GPIO",
		"WS":  "I2S word select -> board GPIO",
		"SD":  "I2S serial data out -> board GPIO",
	},
	"sdcard": {
		"VCC":  "3.3V supply -> board.3V3",
		"GND":  "Ground -> board.GND",
		"CS":   "SPI chip select -> board GPIO",
		"SCK":  "SPI clock -> board SCK",
		"MOSI": "SPI MOSI -> board MOSI",
		"MISO": "SPI MISO -> board MISO",
	},
	"l298n": {
		"ENA": "Channel A PWM enable -> board PWM GPIO",
		"IN1": "Channel A dir 1 -> board GPIO",
		"IN2": "Channel A dir 2 -> board GPIO",
		"IN3": "Channel B dir 1 -> board GPIO",
		"IN4": "Channel B dir 2 -> board GPIO",
		"ENB": "Channel B PWM enable -> board PWM GPIO",
	},
}

// DescribePin returns the electrical description for a component's pin (ported from Lioslab pin-info.ts).
func DescribePin(partType, pinName string) string {
	if pm, ok := partPinInfo[partType]; ok {
		if d, ok := pm[pinName]; ok {
			return d
		}
	}
	if d, ok := commonPinInfo[strings.ToUpper(pinName)]; ok {
		return d
	}
	return "Component pin"
}

// FormatPartSpecDetailed formats a single PartSpec with exact type, dimensions, default props, and every pin's role.
func FormatPartSpecDetailed(spec PartSpec) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "- type=%q (%s, category=%s)\n", spec.Type, spec.Name, spec.Category)
	if len(spec.DefaultProps) > 0 {
		var props []string
		for k, v := range spec.DefaultProps {
			props = append(props, fmt.Sprintf("%s=%q", k, v))
		}
		slices.Sort(props)
		fmt.Fprintf(&sb, "  defaultProps: {%s}\n", strings.Join(props, ", "))
	}
	if len(spec.Pins) > 0 {
		sb.WriteString("  pins:\n")
		for _, p := range spec.Pins {
			fmt.Fprintf(&sb, "    - <id>.%s : %s\n", p.Name, DescribePin(spec.Type, p.Name))
		}
	}
	return sb.String()
}

// FormatPartCatalogQuery searches the 115-part catalog by query (or lists common categories when query is empty).
func FormatPartCatalogQuery(query string) string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		// Group all canonical part types by category so AI knows every valid type ID without guessing
		byCat := map[string][]string{}
		var cats []string
		for _, s := range PartCatalog() {
			cat := s.Category
			if cat == "" {
				cat = "other"
			}
			if _, seen := byCat[cat]; !seen {
				cats = append(cats, cat)
			}
			byCat[cat] = append(byCat[cat], s.Type)
		}
		slices.Sort(cats)
		var sb strings.Builder
		sb.WriteString("Available Lioslab Component Types (pass any type to sim_part_info for exact pins):\n")
		for _, c := range cats {
			fmt.Fprintf(&sb, "- %s: %s\n", c, strings.Join(byCat[c], ", "))
		}
		return sb.String()
	}

	// Exact type / alias match first
	if spec, ok := PartSpecByType(q); ok {
		return FormatPartSpecDetailed(spec)
	}

	// Fuzzy substring search across type, name, category
	var sb strings.Builder
	matches := 0
	for _, s := range PartCatalog() {
		hay := strings.ToLower(s.Type + " " + s.Name + " " + s.Category)
		if strings.Contains(hay, q) {
			sb.WriteString(FormatPartSpecDetailed(s))
			matches++
			if matches >= 8 {
				break
			}
		}
	}
	if matches == 0 {
		return fmt.Sprintf("No component matching %q. Call sim_part_info with empty query to list all valid types.", query)
	}
	return sb.String()
}

// FormatPartsContextForPrompt scans a user prompt + currently placed diagram parts and returns
// exact pinout specifications for every relevant component so AI agents never hallucinate pin names.
func FormatPartsContextForPrompt(prompt string, d *Diagram) string {
	low := strings.ToLower(prompt)
	seen := map[string]bool{}
	var specs []PartSpec

	addType := func(t string) {
		if spec, ok := PartSpecByType(t); ok && !seen[spec.Type] {
			seen[spec.Type] = true
			specs = append(specs, spec)
		}
	}

	// 1. Include every part already placed on the active workbench
	if d != nil {
		for _, p := range d.Parts {
			addType(p.Type)
		}
	}

	// 2. Match keywords/aliases mentioned in the user's prompt
	keywordMap := []struct {
		kw       string
		partType string
	}{
		{"servo", "servo"},
		{"buzzer", "buzzer"},
		{"piezo", "buzzer"},
		{"rgb", "rgb-led"},
		{"led", "led"},
		{"resistor", "resistor"},
		{"button", "button"},
		{"tombol", "button"},
		{"switch", "slide-switch"},
		{"potentiometer", "potentiometer"},
		{"potensiometer", "potentiometer"},
		{"pot ", "potentiometer"},
		{"oled", "ssd1306"},
		{"ssd1306", "ssd1306"},
		{"sh1106", "sh1106"},
		{"tft", "st7789"},
		{"st7789", "st7789"},
		{"ili9341", "ili9341-touch"},
		{"lcd", "lcd1602-i2c"},
		{"neopixel", "ws2812"},
		{"ws2812", "ws2812"},
		{"motor", "motor"},
		{"l298", "l298n"},
		{"stepper", "stepper"},
		{"a4988", "a4988"},
		{"relay", "relay"},
		{"ultrasonic", "hc-sr04"},
		{"hcsr04", "hc-sr04"},
		{"hc-sr04", "hc-sr04"},
		{"dht22", "dht22"},
		{"dht11", "dht11"},
		{"dht", "dht22"},
		{"bme280", "bme280"},
		{"speaker", "max98357a"},
		{"audio", "max98357a"},
		{"mic", "inmp441"},
		{"inmp441", "inmp441"},
		{"sdcard", "sdcard"},
		{"sd card", "sdcard"},
		{"7segment", "seven-segment"},
		{"seven segment", "seven-segment"},
		{"tm1637", "tm1637"},
		{"mpu6050", "mpu6050"},
		{"joystick", "joystick"},
		{"keypad", "keypad"},
	}
	for _, entry := range keywordMap {
		if strings.Contains(low, entry.kw) {
			addType(entry.partType)
			// Adding an LED almost always needs a series resistor too
			if entry.partType == "led" || entry.partType == "rgb-led" {
				addType("resistor")
			}
		}
	}

	if len(specs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("--- Relevant Lioslab Component Pinouts (Exact Terminal Names — DO NOT GUESS) ---\n")
	for _, s := range specs {
		sb.WriteString(FormatPartSpecDetailed(s))
	}
	return sb.String()
}

// PromptMentionsHardware reports whether the user's message asks about simulator, wiring, boards, or components.
func PromptMentionsHardware(prompt string) bool {
	low := strings.ToLower(prompt)
	triggers := []string{
		"simulator", "simulasi", "wiring", "wire", "kabel", "rangkai", "circuit", "sirkuit", "lioslab",
		"board", "pin", "gpio", "cyd", "esp32", "arduino", "pico", "stm32", "microbit", "m5stack",
		"servo", "buzzer", "piezo", "led", "lampu", "resistor", "button", "tombol", "switch",
		"potentiometer", "potensiometer", "oled", "tft", "lcd", "display", "layar", "screen", "touch",
		"motor", "stepper", "relay", "sensor", "dht", "bme280", "ultrasonic", "hc-sr04", "neopixel",
		"ws2812", "speaker", "mic", "camera", "sdcard", "sd card",
	}
	for _, kw := range triggers {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// WiringSkillSummary returns concise anti-hallucination simulator wiring instructions for AI agents.
func WiringSkillSummary() string {
	return `--- Lioslab Simulator & Wiring Rules (CRITICAL) ---
1. NEVER guess part types or pin names. Use ONLY exact canonical types & terminal names listed in the context above or returned by sim_part_info.
2. ALWAYS use the atomic MCP tool sim_apply_circuit(board?, replace?, parts, wires) to add/update components AND wire EVERY required terminal (signal + power 3V3/5V + GND) in ONE step. Do NOT hand-edit lioslab.json when sim_apply_circuit is available.
3. Terminal syntax is "<owner>.<pin>" (e.g. "board.IO4", "board.GND", "servo1.PWM", "servo1.V+", "servo1.GND", "buzzer1.+", "buzzer1.-", "led1.A", "led1.K"). Use exact Board Pins from the active simulator state above.
4. Electrical sanity rules:
   - Standard LEDs MUST have a series resistor (220-330 Ohm) between GPIO and GND (e.g. board.IO2 -> led1.A, led1.K -> resistor1.1, resistor1.2 -> board.GND).
   - Servos MUST wire all 3 pins: V+ -> board.5V (or 3V3), GND -> board.GND, PWM -> a free PWM-capable GPIO.
   - Buzzers wire + -> GPIO (drive with tone()/LEDC) and - -> board.GND.
   - Buttons wire 1a -> GPIO (INPUT_PULLUP) and 2a -> board.GND.
   - Do NOT reuse a GPIO pin already wired to another component unless intentionally sharing a bus (I2C SDA/SCL or SPI SCK/MOSI/MISO).
5. Always update the firmware (src/main.cpp / include/config.h) to match the EXACT GPIO pin numbers wired in the circuit, then call sim_erc_check(autoFix=true, includeCode=true) to confirm 0 electrical warnings and 0 firmware-vs-wiring mismatches (and run pio_build if building firmware).
6. For 3D Studio scenes (scene.tsx), ALWAYS call sim_scene3d(action="guide") first to see the exact "lioslab/3d" <Arena> JSX API and active 2D part IDs, then write/reload via sim_scene3d(action="apply", code=...) or sim_scene3d(action="template"). Bind 3D hardware (<Rover>, <HCSR04>, <SG90>, <LED>, <Camera>) to exact 2D part IDs and never use <World> or browser globals.`
}

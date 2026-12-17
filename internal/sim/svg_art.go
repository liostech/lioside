package sim

import (
	"fmt"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

var (
	svgCacheMu sync.RWMutex
	svgCache   = map[string]*ui.SVG{}
)

func cachedSVG(key string, build func() string) *ui.SVG {
	svgCacheMu.RLock()
	if s, ok := svgCache[key]; ok {
		svgCacheMu.RUnlock()
		return s
	}
	svgCacheMu.RUnlock()

	raw := build()
	parsed := ui.MustParseSVG([]byte(raw))

	svgCacheMu.Lock()
	svgCache[key] = parsed
	svgCacheMu.Unlock()
	return parsed
}

// BoardSVG returns the authentic Lioslab-style vector PCB SVG for board b (zero unsupported primitives).
func BoardSVG(b *BoardDef) *ui.SVG {
	return cachedSVG("board:"+b.ID, func() string {
		return buildBoardSVGSource(b)
	})
}

// PartSVG returns the authentic Lioslab-style vector SVG for component type & color prop.
func PartSVG(partType, colorProp string) *ui.SVG {
	key := "part:" + partType + ":" + strings.ToLower(strings.TrimSpace(colorProp))
	return cachedSVG(key, func() string {
		return buildPartSVGSource(partType, colorProp)
	})
}

func buildBoardSVGSource(b *BoardDef) string {
	w, h := b.Width, b.Height
	pcbHex := fmt.Sprintf("#%02x%02x%02x", b.PCBColor[0], b.PCBColor[1], b.PCBColor[2])
	pcbEdge := fmt.Sprintf("#%02x%02x%02x",
		min(255, int(b.PCBColor[0])+26),
		min(255, int(b.PCBColor[1])+26),
		min(255, int(b.PCBColor[2])+26),
	)

	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f" fill="none">`, w, h, w, h)

	// 1. Main PCB substrate + subtle silkscreen perimeter
	fmt.Fprintf(&sb, `<rect x="1" y="1" width="%.1f" height="%.1f" rx="7" fill="%s" stroke="%s" stroke-width="1.6"/>`, w-2, h-2, pcbHex, pcbEdge)
	fmt.Fprintf(&sb, `<rect x="4.5" y="4.5" width="%.1f" height="%.1f" rx="5" stroke="#ffffff" stroke-opacity="0.14" stroke-width="0.7"/>`, w-9, h-9)

	// 2. Corner copper mounting holes (matching Lioslab board-art.ts)
	holes := [][2]float32{{10, 10}, {w - 10, 10}, {10, h - 10}, {w - 10, h - 10}}
	for _, pt := range holes {
		fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="4.2" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="2.3" fill="#1c2026"/>`, pt[0], pt[1], pt[0], pt[1])
	}

	// 3. Family-specific authentic hardware features
	switch b.Family {
	case "avr":
		if b.ID == "uno" {
			// Arduino Uno: USB-B silver jack + DC barrel jack + ATmega328P DIP-28 + 16MHz crystal + Reset switch
			sb.WriteString(`<rect x="0" y="34" width="38" height="34" rx="2" fill="#c3c8cd" stroke="#7c838b" stroke-width="1"/>`)
			sb.WriteString(`<rect x="3" y="39" width="28" height="24" rx="1.5" fill="#aeb5bc"/>`)
			sb.WriteString(`<rect x="0" y="132" width="36" height="28" rx="2" fill="#1c1f24" stroke="#3c424c" stroke-width="1"/>`)
			// ATmega328P DIP-28 chip + silver legs
			sb.WriteString(`<rect x="112" y="106" width="124" height="28" rx="2" fill="#1e2228" stroke="#454c58" stroke-width="1"/>`)
			sb.WriteString(`<path d="M112 115a5 5 0 0 1 0 10" fill="#2c313a"/>`)
			for i := 0; i < 14; i++ {
				lx := 118.0 + float32(i)*8.5
				fmt.Fprintf(&sb, `<rect x="%.1f" y="101" width="3.2" height="5" fill="#c9ced4"/><rect x="%.1f" y="134" width="3.2" height="5" fill="#c9ced4"/>`, lx, lx)
			}
			// Crystal oscillator & Reset tactile button
			sb.WriteString(`<rect x="74" y="88" width="24" height="10" rx="5" fill="#d2d7dc" stroke="#858c94" stroke-width="0.9"/>`)
			sb.WriteString(`<rect x="48" y="34" width="14" height="14" rx="2" fill="#c3c8cd"/><circle cx="55" cy="41" r="4" fill="#d9534f"/>`)
			// ICSP 2x3 header
			for r := 0; r < 2; r++ {
				for col := 0; col < 3; col++ {
					fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="2.2" fill="#d8c27a"/>`, float32(256+r*9), float32(82+col*9))
				}
			}
		} else {
			// Arduino Nano: Mini-USB + 45°-style QFP ATmega328P + Reset switch
			fmt.Fprintf(&sb, `<rect x="0" y="%.1f" width="24" height="26" rx="2" fill="#c3c8cd" stroke="#7c838b" stroke-width="1"/>`, h/2-13)
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="38" height="38" rx="3" fill="#1e2228" stroke="#4a5260" stroke-width="1"/>`, w/2-19, h/2-19)
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="2.5" fill="#6e7681"/>`, w/2-12, h/2-12)
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="12" height="12" rx="2" fill="#c3c8cd"/><circle cx="%.1f" cy="%.1f" r="3.4" fill="#f2f5f7"/>`, w-54, h/2-6, w-48, h/2)
		}

	case "esp":
		// ESP32 / C3 / S3 / C6 / CYD / XIAO: PCB Wi-Fi meander antenna + brushed metal RF shield can + USB-C + EN/BOOT tactile switches
		antW := min(float32(72), w*0.44)
		ax := (w - antW) / 2
		// Keepout antenna region at top
		fmt.Fprintf(&sb, `<rect x="%.1f" y="6" width="%.1f" height="22" rx="2" fill="#16191f"/>`, ax, antW)
		fmt.Fprintf(&sb, `<path d="M%.1f 24V11h10v11h10V11h10v11h10V11h10v13" stroke="#d8c27a" stroke-width="2" stroke-linecap="square" stroke-linejoin="miter"/>`, ax+6)
		// Brushed aluminum RF shield can (WROOM / S3 module)
		canW := min(float32(86), w*0.52)
		canH := min(float32(76), h*0.34)
		cx := (w - canW) / 2
		cy := float32(32)
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" fill="#c3c8cd" stroke="#858c94" stroke-width="1.2"/>`, cx, cy, canW, canH)
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="2" fill="#cfd4d9"/>`, cx+4, cy+4, canW-8, canH-8)
		// Subtle Wi-Fi wave emblem etched on RF shield
		mx, my := cx+canW/2, cy+canH/2
		fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="2.2" fill="#525a66"/>`, mx, my+6)
		fmt.Fprintf(&sb, `<path d="M%.1f %.1f a9 9 0 0 1 12 0 M%.1f %.1f a15 15 0 0 1 20 0" stroke="#525a66" stroke-width="1.4" stroke-linecap="round"/>`, mx-6, my+2, mx-10, my-3)
		// USB-C metal shell at bottom center
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="28" height="18" rx="3" fill="#c3c8cd" stroke="#7c838b" stroke-width="1"/>`, w/2-14, h-19)
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="18" height="6" rx="2" fill="#23262a"/>`, w/2-9, h-12)
		// Tactile EN & BOOT buttons flanking USB-C
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="12" height="10" rx="1.5" fill="#c3c8cd"/><circle cx="%.1f" cy="%.1f" r="2.8" fill="#1e2228"/>`, w/2-34, h-28, w/2-28, h-23)
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="12" height="10" rx="1.5" fill="#c3c8cd"/><circle cx="%.1f" cy="%.1f" r="2.8" fill="#1e2228"/>`, w/2+22, h-28, w/2+28, h-23)
		// USB-UART bridge IC
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="22" height="22" rx="2" fill="#1e2228" stroke="#454c58" stroke-width="0.9"/>`, w/2-11, h-58)

	case "rp2040":
		// Raspberry Pi Pico / Pico 2: Micro-USB + RP2040 QFN-56 rotated + BOOTSEL white button + 3-pin SWD
		fmt.Fprintf(&sb, `<rect x="%.1f" y="0" width="28" height="18" rx="2" fill="#c3c8cd" stroke="#7c838b" stroke-width="1"/>`, w/2-14)
		// White BOOTSEL tactile switch
		fmt.Fprintf(&sb, `<rect x="%.1f" y="34" width="18" height="14" rx="2.5" fill="#e5e8ec" stroke="#9aa0a6" stroke-width="1"/>`, w/2-9)
		fmt.Fprintf(&sb, `<circle cx="%.1f" cy="41" r="4" fill="#ffffff" stroke="#c3c8cd" stroke-width="0.8"/>`, w/2)
		// RP2040 QFN chip in center with subtle raspberry badge
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="36" height="36" rx="2.5" fill="#1e2228" stroke="#454c58" stroke-width="1"/>`, w/2-18, h/2-18)
		fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="2" fill="#6e7681"/>`, w/2-11, h/2-11)
		// Flash chip & 3-pin SWD bottom pads
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="18" height="14" rx="1.5" fill="#1e2228" stroke="#454c58" stroke-width="0.8"/>`, w/2-9, h/2+34)
		for i := -1; i <= 1; i++ {
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="3" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="1.5" fill="#1c2026"/>`, w/2+float32(i)*10, h-14, w/2+float32(i)*10, h-14)
		}

	case "stm32":
		// STM32 Blue Pill: Micro-USB + STM32F103 LQFP-48 + BOOT0/BOOT1 yellow jumpers + 8MHz crystal
		fmt.Fprintf(&sb, `<rect x="%.1f" y="0" width="26" height="16" rx="2" fill="#c3c8cd" stroke="#7c838b" stroke-width="1"/>`, w/2-13)
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="40" height="40" rx="2" fill="#1e2228" stroke="#4d5666" stroke-width="1"/>`, w/2-20, h/2-24)
		for i := 0; i < 8; i++ {
			off := float32(-15) + float32(i)*4.3
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="2" height="4" fill="#c9ced4"/><rect x="%.1f" y="%.1f" width="2" height="4" fill="#c9ced4"/>`, w/2+off, h/2-28, w/2+off, h/2+16)
		}
		// Yellow BOOT0/BOOT1 jumper headers
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="28" height="12" rx="1.5" fill="#e5c07b" stroke="#8d7430" stroke-width="0.9"/>`, w/2-14, h-44)
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="12" height="12" rx="2" fill="#c3c8cd"/><circle cx="%.1f" cy="%.1f" r="3.2" fill="#1e2228"/>`, w/2-6, 28.0, w/2, 34.0)

	case "nrf52":
		// BBC micro:bit V2: 5x5 Red LED matrix + Button A & Button B + gold edge notch
		for r := 0; r < 5; r++ {
			for col := 0; col < 5; col++ {
				fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="7" height="10" rx="1.5" fill="#46262a" stroke="#6b343a" stroke-width="0.8"/>`, w/2-36+float32(col)*16, 46+float32(r)*16)
			}
		}
		// Buttons A & B
		fmt.Fprintf(&sb, `<rect x="20" y="72" width="22" height="22" rx="4" fill="#c3c8cd"/><circle cx="31" cy="83" r="6" fill="#1e2228"/>`)
		fmt.Fprintf(&sb, `<rect x="%.1f" y="72" width="22" height="22" rx="4" fill="#c3c8cd"/><circle cx="%.1f" cy="83" r="6" fill="#1e2228"/>`, w-42, w-31)
	}

	// 4. Authentic Lioslab header housing & gold pads along each pin strip
	for _, bp := range b.Pins {
		if b.ID == "uno" {
			// Black female socket pin
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="10" height="10" rx="1.2" fill="#1a1c1f"/>`, bp.X-5, bp.Y-5)
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="5.2" height="5.2" rx="0.6" fill="#090a0c" stroke="#3c424c" stroke-width="0.6"/>`, bp.X-2.6, bp.Y-2.6)
		} else if b.ID == "microbit" && bp.Side == "bottom" {
			// Large gold alligator-clip ring
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="8.2" fill="#e0b83c" stroke="#8d7430" stroke-width="0.9"/><circle cx="%.1f" cy="%.1f" r="4.6" fill="#1c2026"/>`, bp.X, bp.Y, bp.X, bp.Y)
		} else if b.Family == "rp2040" {
			// Castellated gold edge half-pad + through-hole
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="4.4" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="2.1" fill="#1c2026"/>`, bp.X, bp.Y, bp.X, bp.Y)
		} else {
			// Gold through-hole header pad (square for GND, round for IO/VCC)
			if bp.Kind == PinGND {
				fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="8.4" height="8.4" rx="1" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="2.1" fill="#1c2026"/>`, bp.X-4.2, bp.Y-4.2, bp.X, bp.Y)
			} else {
				fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="4.2" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="2.1" fill="#1c2026"/>`, bp.X, bp.Y, bp.X, bp.Y)
			}
		}
	}

	sb.WriteString(`</svg>`)
	return sb.String()
}

func buildPartSVGSource(partType, colorProp string) string {
	spec, ok := PartSpecByType(partType)
	if !ok {
		return `<svg xmlns="http://www.w3.org/2000/svg" width="48" height="48" viewBox="0 0 48 48"><rect width="48" height="48" rx="6" fill="#313640"/></svg>`
	}
	w, h := spec.Width, spec.Height
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f" fill="none">`, w, h, w, h)

	switch partType {
	case "led":
		colHex := ledHexForProp(colorProp)
		// Metallic legs
		sb.WriteString(`<rect x="16.5" y="42" width="3" height="16" fill="#c9ced4"/><rect x="36.5" y="42" width="3" height="16" fill="#c9ced4"/>`)
		// Translucent domed LED package + rim + specular glint
		fmt.Fprintf(&sb, `<rect x="13" y="34" width="30" height="8" rx="2" fill="%s" fill-opacity="0.45" stroke="%s" stroke-width="1.2"/>`, colHex, colHex)
		fmt.Fprintf(&sb, `<path d="M16 35V22a12 12 0 0 1 24 0v13Z" fill="%s" fill-opacity="0.32" stroke="%s" stroke-width="1.4"/>`, colHex, colHex)
		// Internal metallic anvil & post
		sb.WriteString(`<path d="M22 35V26h4v9M30 35V23l4 3v9" fill="#9aa0a6" fill-opacity="0.65"/>`)
		sb.WriteString(`<path d="M21 18a7 7 0 0 1 5-4" stroke="#ffffff" stroke-opacity="0.6" stroke-width="1.6" stroke-linecap="round"/>`)

	case "rgb-led":
		for _, lx := range []float32{14, 30, 46, 62} {
			fmt.Fprintf(&sb, `<rect x="%.1f" y="44" width="2.8" height="16" fill="#c9ced4"/>`, lx-1.4)
		}
		sb.WriteString(`<path d="M18 44V24a20 18 0 0 1 40 0v20Z" fill="#dce0e5" fill-opacity="0.22" stroke="#dce0e5" stroke-width="1.3"/>`)
		sb.WriteString(`<circle cx="29" cy="30" r="3.5" fill="#e06c75"/><circle cx="38" cy="26" r="3.5" fill="#98c379"/><circle cx="47" cy="30" r="3.5" fill="#61afef"/>`)

	case "button":
		// 6x6mm tactile switch: metallic leads, silver body, 4 black corner rivets
		sb.WriteString(`<rect x="16.5" y="44" width="3" height="12" fill="#c9ced4"/><rect x="44.5" y="44" width="3" height="12" fill="#c9ced4"/>`)
		sb.WriteString(`<rect x="12" y="10" width="40" height="36" rx="4" fill="#c3c8cd" stroke="#7c838b" stroke-width="1.2"/>`)
		sb.WriteString(`<rect x="16" y="14" width="32" height="28" rx="3" fill="#2c313a"/>`)
		for _, pt := range [][2]float32{{18, 16}, {46, 16}, {18, 40}, {46, 40}} {
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="2.2" fill="#181b20"/>`, pt[0], pt[1])
		}
		sb.WriteString(`<circle cx="32" cy="28" r="10" fill="#61afef" stroke="#3b78b8" stroke-width="1.4"/>`)

	case "switch":
		sb.WriteString(`<rect x="18.5" y="38" width="3" height="12" fill="#c9ced4"/><rect x="46.5" y="38" width="3" height="12" fill="#c9ced4"/>`)
		sb.WriteString(`<rect x="8" y="12" width="52" height="26" rx="4" fill="#c3c8cd" stroke="#7c838b" stroke-width="1.2"/>`)
		sb.WriteString(`<rect x="16" y="18" width="36" height="14" rx="3" fill="#1a1d24"/>`)

	case "potentiometer":
		for _, lx := range []float32{16, 37, 58} {
			fmt.Fprintf(&sb, `<rect x="%.1f" y="50" width="3" height="14" fill="#c9ced4"/>`, lx-1.5)
		}
		sb.WriteString(`<rect x="10" y="10" width="54" height="42" rx="6" fill="#235796" stroke="#3b78c2" stroke-width="1.2"/>`)
		sb.WriteString(`<circle cx="37" cy="31" r="16" fill="#262b34" stroke="#c3c8cd" stroke-width="2"/>`)
		sb.WriteString(`<circle cx="37" cy="31" r="11" fill="#323844"/>`)

	case "resistor":
		// Classic axial ceramic resistor with metallic leads & 220-ohm color bands (Red-Red-Brown-Gold)
		sb.WriteString(`<rect x="4" y="19.5" width="66" height="3" fill="#c9ced4"/>`)
		sb.WriteString(`<rect x="18" y="11" width="38" height="20" rx="7" fill="#d9c39b" stroke="#9e8760" stroke-width="1.2"/>`)
		sb.WriteString(`<rect x="24" y="11.5" width="4" height="19" fill="#d94545"/>`)
		sb.WriteString(`<rect x="31" y="11.5" width="4" height="19" fill="#d94545"/>`)
		sb.WriteString(`<rect x="38" y="11.5" width="4" height="19" fill="#7c4a21"/>`)
		sb.WriteString(`<rect x="47" y="11.5" width="3.5" height="19" fill="#d8b648"/>`)

	case "buzzer":
		sb.WriteString(`<rect x="18.5" y="46" width="3" height="12" fill="#c9ced4"/><rect x="42.5" y="46" width="3" height="12" fill="#c9ced4"/>`)
		sb.WriteString(`<circle cx="32" cy="28" r="22" fill="#1e2228" stroke="#4c5464" stroke-width="1.5"/>`)
		sb.WriteString(`<circle cx="32" cy="28" r="14" fill="#282d36" stroke="#3b4250" stroke-width="1"/>`)
		sb.WriteString(`<circle cx="32" cy="28" r="5" fill="#121418" stroke="#c3c8cd" stroke-width="1"/>`)
		sb.WriteString(`<path d="M18 16h5M20.5 13.5v5" stroke="#dce0e5" stroke-width="1.2" stroke-linecap="round"/>`)

	case "ssd1306":
		sb.WriteString(`<rect x="1" y="1" width="150" height="100" rx="5" fill="#1b3a6b" stroke="#3561a8" stroke-width="1.4"/>`)
		for _, pt := range [][2]float32{{8, 8}, {144, 8}, {8, 92}, {144, 92}} {
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="3.6" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="2" fill="#1c2026"/>`, pt[0], pt[1], pt[0], pt[1])
		}
		sb.WriteString(`<rect x="10" y="16" width="132" height="68" rx="2" fill="#0c0f16" stroke="#2c3340" stroke-width="1.2"/>`)

	case "st7789":
		sb.WriteString(`<rect x="1" y="1" width="158" height="176" rx="5" fill="#8f242c" stroke="#c43e48" stroke-width="1.4"/>`)
		for _, pt := range [][2]float32{{8, 8}, {152, 8}, {8, 168}, {152, 168}} {
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="3.6" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="2" fill="#1c2026"/>`, pt[0], pt[1], pt[0], pt[1])
		}
		sb.WriteString(`<rect x="8" y="16" width="144" height="144" rx="2" fill="#0c0f16" stroke="#2c3340" stroke-width="1.2"/>`)

	case "lcd1602":
		sb.WriteString(`<rect x="1" y="1" width="162" height="74" rx="5" fill="#175c38" stroke="#2b8c58" stroke-width="1.4"/>`)
		for _, pt := range [][2]float32{{7, 7}, {157, 7}, {7, 69}, {157, 69}} {
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="3.2" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="1.7" fill="#1c2026"/>`, pt[0], pt[1], pt[0], pt[1])
		}
		sb.WriteString(`<rect x="8" y="14" width="148" height="44" rx="3" fill="#181b20" stroke="#454c58" stroke-width="1.2"/>`)
		sb.WriteString(`<rect x="13" y="19" width="138" height="34" rx="2" fill="#5ba844"/>`)

	case "neopixel":
		sb.WriteString(`<rect x="1" y="6" width="146" height="42" rx="4" fill="#1c2026" stroke="#454c58" stroke-width="1.2"/>`)
		for i := 0; i < 8; i++ {
			lx := 10 + i*16
			fmt.Fprintf(&sb, `<rect x="%d" y="18" width="13" height="13" rx="1.5" fill="#e2e6ec" stroke="#8b93a2" stroke-width="0.8"/>`, lx)
			fmt.Fprintf(&sb, `<circle cx="%d" cy="24.5" r="4.2" fill="#313640"/>`, lx+6)
		}

	case "servo":
		// SG90 translucent blue micro servo body + mounting flanges + white gear
		sb.WriteString(`<rect x="4" y="20" width="74" height="10" rx="2" fill="#2d72c4" stroke="#4d91e2" stroke-width="1"/>`)
		sb.WriteString(`<rect x="14" y="10" width="54" height="42" rx="4" fill="#2664b0" stroke="#5398eb" stroke-width="1.3"/>`)
		sb.WriteString(`<circle cx="41" cy="31" r="13" fill="#1e4d8a" stroke="#5398eb" stroke-width="1"/>`)
		sb.WriteString(`<circle cx="41" cy="31" r="5" fill="#e5e8ec"/>`)

	case "hcsr04":
		// Blue PCB + twin brushed aluminum ultrasonic transducer cans + crystal
		sb.WriteString(`<rect x="1" y="4" width="94" height="52" rx="4" fill="#1b4d8c" stroke="#3670ba" stroke-width="1.3"/>`)
		sb.WriteString(`<circle cx="26" cy="30" r="18" fill="#c3c8cd" stroke="#7c838b" stroke-width="1.3"/>`)
		sb.WriteString(`<circle cx="26" cy="30" r="12" fill="#3a404a" stroke="#8b93a2" stroke-width="1"/>`)
		sb.WriteString(`<circle cx="70" cy="30" r="18" fill="#c3c8cd" stroke="#7c838b" stroke-width="1.3"/>`)
		sb.WriteString(`<circle cx="70" cy="30" r="12" fill="#3a404a" stroke="#8b93a2" stroke-width="1"/>`)
		sb.WriteString(`<rect x="44" y="10" width="8" height="16" rx="4" fill="#d2d7dc"/>`)

	case "dht22":
		sb.WriteString(`<rect x="8" y="4" width="60" height="54" rx="4" fill="#e6eaef" stroke="#9aa3b0" stroke-width="1.3"/>`)
		for r := 0; r < 4; r++ {
			for col := 0; col < 5; col++ {
				fmt.Fprintf(&sb, `<rect x="%d" y="%d" width="7" height="7" rx="1" fill="#b4bdc9"/>`, 14+col*10, 12+r*10)
			}
		}

	case "bme280":
		sb.WriteString(`<rect x="1" y="4" width="86" height="56" rx="5" fill="#5e2a7e" stroke="#8e4cb8" stroke-width="1.3"/>`)
		sb.WriteString(`<circle cx="76" cy="14" r="4" fill="#d8c27a"/><circle cx="76" cy="14" r="2.2" fill="#1c2026"/>`)
		sb.WriteString(`<rect x="32" y="20" width="18" height="18" rx="2" fill="#c9ced4" stroke="#7c838b" stroke-width="1"/>`)
		sb.WriteString(`<circle cx="38" cy="26" r="2" fill="#23262a"/>`)
	}

	// Render crisp gold pins along bottom/edges of component SVG
	for _, pp := range spec.Pins {
		fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="3.6" fill="#d8c27a"/><circle cx="%.1f" cy="%.1f" r="1.7" fill="#1c2026"/>`, pp.X, pp.Y, pp.X, pp.Y)
	}

	sb.WriteString(`</svg>`)
	return sb.String()
}

func ledHexForProp(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "red":
		return "#ef4444"
	case "blue":
		return "#61afef"
	case "yellow", "amber":
		return "#f6e59b"
	case "white":
		return "#f0f4f8"
	default:
		return "#98c379"
	}
}

package sim

import (
	"fmt"
	"slices"
	"strings"
)

// PinTagKind classifies a pin capability badge for color-coded pinout diagrams.
type PinTagKind string

const (
	TagPower   PinTagKind = "power"
	TagGND     PinTagKind = "gnd"
	TagI2C     PinTagKind = "i2c"
	TagSPI     PinTagKind = "spi"
	TagUART    PinTagKind = "uart"
	TagADC     PinTagKind = "adc"
	TagPWM     PinTagKind = "pwm"
	TagDAC     PinTagKind = "dac"
	TagTouch   PinTagKind = "touch"
	TagRTC     PinTagKind = "rtc"
	TagUSB     PinTagKind = "usb"
	TagOnboard PinTagKind = "onboard"
	TagWarn    PinTagKind = "warn"
	TagCtrl    PinTagKind = "ctrl"
)

// PinTag is one color-coded capability pill displayed beside a board pin.
type PinTag struct {
	Label string
	Kind  PinTagKind
}

// PinoutEntry binds one physical BoardPin to its ordered capability tags.
type PinoutEntry struct {
	Pin  BoardPin
	Tags []PinTag
}

// BoardPinout holds the full left/right/top/bottom pinout layout and hardware notes for any Lioslab board.
type BoardPinout struct {
	Board        *BoardDef
	Left         []PinoutEntry
	Right        []PinoutEntry
	Top          []PinoutEntry
	Bottom       []PinoutEntry
	OnboardNotes []string
	Warnings     []string
}

// MatchesFilter reports whether any tag (or the pin name itself) matches a Pinout filter category.
func (e PinoutEntry) MatchesFilter(filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	for _, t := range e.Tags {
		if strings.ToLower(string(t.Kind)) == f {
			return true
		}
		if f == "power" && (t.Kind == TagPower || t.Kind == TagGND) {
			return true
		}
		if strings.Contains(strings.ToLower(t.Label), f) {
			return true
		}
	}
	return strings.Contains(strings.ToLower(e.Pin.Name), f)
}

// PinoutForBoard generates a complete RandomNerdTutorials-style pinout reference for any catalog or custom board.
func PinoutForBoard(b *BoardDef) BoardPinout {
	if b == nil {
		b = BoardByID("uno")
	}
	hw := OnboardSpecForBoard(b)
	out := BoardPinout{Board: b}

	for _, p := range b.Pins {
		entry := PinoutEntry{
			Pin:  p,
			Tags: tagsForPin(b, hw, p),
		}
		side := strings.ToLower(p.Side)
		switch side {
		case "left":
			out.Left = append(out.Left, entry)
		case "right":
			out.Right = append(out.Right, entry)
		case "up", "top":
			out.Top = append(out.Top, entry)
		case "down", "bottom":
			out.Bottom = append(out.Bottom, entry)
		default:
			if p.X <= b.Width*0.5 {
				out.Left = append(out.Left, entry)
			} else {
				out.Right = append(out.Right, entry)
			}
		}
	}

	sortByY := func(a, b PinoutEntry) int {
		if a.Pin.Y < b.Pin.Y {
			return -1
		}
		if a.Pin.Y > b.Pin.Y {
			return 1
		}
		return 0
	}
	sortByX := func(a, b PinoutEntry) int {
		if a.Pin.X < b.Pin.X {
			return -1
		}
		if a.Pin.X > b.Pin.X {
			return 1
		}
		return 0
	}
	slices.SortFunc(out.Left, sortByY)
	slices.SortFunc(out.Right, sortByY)
	slices.SortFunc(out.Top, sortByX)
	slices.SortFunc(out.Bottom, sortByX)

	out.OnboardNotes, out.Warnings = boardPinoutNotes(b, hw)
	return out
}

func tagsForPin(b *BoardDef, hw OnboardHardware, p BoardPin) []PinTag {
	up := strings.ToUpper(strings.TrimSpace(p.Name))
	if p.Kind == PinGND || strings.HasPrefix(up, "GND") || up == "G" {
		return []PinTag{{Label: "GND (0V)", Kind: TagGND}}
	}
	if p.Kind == PinVCC || up == "3V3" || up == "3.3V" || up == "5V" || up == "VIN" || up == "VBUS" || up == "VSYS" || up == "VCC" {
		if p.RailMV > 0 {
			return []PinTag{{Label: fmt.Sprintf("%.1fV Power", float64(p.RailMV)/1000.0), Kind: TagPower}}
		}
		return []PinTag{{Label: "Power", Kind: TagPower}}
	}
	if up == "EN" || up == "RST" || up == "RESET" || up == "RUN" || up == "3V3_EN" || up == "AREF" || up == "IOREF" {
		return []PinTag{{Label: "System Ctrl", Kind: TagCtrl}}
	}

	var tags []PinTag
	add := func(label string, kind PinTagKind) {
		for _, ex := range tags {
			if ex.Label == label {
				return
			}
		}
		tags = append(tags, PinTag{Label: label, Kind: kind})
	}

	// 1. Chip-level peripheral functions
	chip := strings.ToLower(b.Chip)
	switch chip {
	case "esp32":
		addESP32Tags(p.Pad, add)
	case "esp32s3":
		addESP32S3Tags(p.Pad, add)
	case "esp32c3":
		addESP32C3Tags(p.Pad, add)
	case "esp32c6":
		addESP32C6Tags(p.Pad, add)
	case "esp32h2":
		addESP32H2Tags(p.Pad, add)
	case "esp32p4":
		addESP32P4Tags(p.Pad, add)
	case "atmega328p":
		addATmega328Tags(up, p.Pad, add)
	case "atmega2560":
		addATmega2560Tags(up, p.Pad, add)
	case "attiny85":
		addATtiny85Tags(p.Pad, add)
	case "rp2040", "rp2350":
		addRP2xxxTags(p.Pad, add)
	case "stm32f103", "stm32f411":
		addSTM32Tags(up, add)
	case "nrf52833":
		addMicrobitTags(up, add)
	}

	// 2. Board-specific onboard hardware bindings (TFT, Touch, RGB, SD, Speaker, BOOT)
	if p.Pad >= 0 {
		if b.LEDPad == p.Pad && b.LEDName != "" {
			add("LED_BUILTIN", TagOnboard)
		}
		if hw.Display != nil {
			switch p.Pad {
			case hw.Display.CSPad:
				add("TFT CS", TagOnboard)
			case hw.Display.DCPad:
				add("TFT DC", TagOnboard)
			case hw.Display.BLPad:
				add("TFT BL", TagOnboard)
			case hw.Display.TouchCSPad:
				add("TOUCH CS", TagOnboard)
			case hw.Display.TouchIRQ:
				add("TOUCH IRQ", TagOnboard)
			}
		}
		if hw.RGB != nil {
			switch p.Pad {
			case hw.RGB.RPad:
				add("RGB Red", TagOnboard)
			case hw.RGB.GPad:
				add("RGB Green", TagOnboard)
			case hw.RGB.BPad:
				add("RGB Blue", TagOnboard)
			case hw.RGB.DINPad:
				add("WS2812 RGB", TagOnboard)
			}
		}
		if hw.SpeakerPad == p.Pad {
			add("Onboard SPK", TagOnboard)
		}
		if hw.SDCSPad == p.Pad {
			add("SD CS", TagOnboard)
		}
		if hw.LDRPad == p.Pad {
			add("Onboard LDR", TagOnboard)
		}
		for _, btn := range hw.Buttons {
			if btn.Pad == p.Pad {
				add("BTN "+btn.Label, TagOnboard)
			}
		}
	}

	if len(tags) == 0 && p.Pad >= 0 {
		add(fmt.Sprintf("GPIO%d", p.Pad), TagCtrl)
	}
	return tags
}

func addESP32Tags(pad int, add func(string, PinTagKind)) {
	switch pad {
	case 0:
		add("ADC2 CH1", TagADC)
		add("TOUCH1", TagTouch)
		add("BOOT", TagWarn)
	case 1:
		add("UART0 TX", TagUART)
	case 2:
		add("ADC2 CH2", TagADC)
		add("TOUCH2", TagTouch)
		add("PWM", TagPWM)
	case 3:
		add("UART0 RX", TagUART)
	case 4:
		add("ADC2 CH0", TagADC)
		add("TOUCH0", TagTouch)
		add("PWM", TagPWM)
	case 5:
		add("VSPI CS0", TagSPI)
		add("PWM", TagPWM)
	case 6, 7, 8, 9, 10, 11:
		add("SPI Flash *", TagWarn)
	case 12:
		add("HSPI MISO", TagSPI)
		add("ADC2 CH5", TagADC)
		add("TOUCH5", TagTouch)
	case 13:
		add("HSPI MOSI", TagSPI)
		add("ADC2 CH4", TagADC)
		add("TOUCH4", TagTouch)
	case 14:
		add("HSPI CLK", TagSPI)
		add("ADC2 CH6", TagADC)
		add("TOUCH6", TagTouch)
	case 15:
		add("HSPI CS0", TagSPI)
		add("ADC2 CH3", TagADC)
		add("TOUCH3", TagTouch)
	case 16:
		add("UART2 RX", TagUART)
		add("PWM", TagPWM)
	case 17:
		add("UART2 TX", TagUART)
		add("PWM", TagPWM)
	case 18:
		add("VSPI CLK", TagSPI)
		add("PWM", TagPWM)
	case 19:
		add("VSPI MISO", TagSPI)
		add("PWM", TagPWM)
	case 21:
		add("I2C SDA", TagI2C)
		add("PWM", TagPWM)
	case 22:
		add("I2C SCL", TagI2C)
		add("PWM", TagPWM)
	case 23:
		add("VSPI MOSI", TagSPI)
		add("PWM", TagPWM)
	case 25:
		add("DAC1", TagDAC)
		add("ADC2 CH8", TagADC)
	case 26:
		add("DAC2", TagDAC)
		add("ADC2 CH9", TagADC)
	case 27:
		add("ADC2 CH7", TagADC)
		add("TOUCH7", TagTouch)
	case 32:
		add("ADC1 CH4", TagADC)
		add("TOUCH9", TagTouch)
		add("PWM", TagPWM)
	case 33:
		add("ADC1 CH5", TagADC)
		add("TOUCH8", TagTouch)
		add("PWM", TagPWM)
	case 34:
		add("ADC1 CH6", TagADC)
		add("Input only", TagWarn)
	case 35:
		add("ADC1 CH7", TagADC)
		add("Input only", TagWarn)
	case 36:
		add("ADC1 CH0", TagADC)
		add("Input only", TagWarn)
	case 39:
		add("ADC1 CH3", TagADC)
		add("Input only", TagWarn)
	}
}

func addESP32S3Tags(pad int, add func(string, PinTagKind)) {
	if pad >= 1 && pad <= 10 {
		add(fmt.Sprintf("ADC1 CH%d", pad-1), TagADC)
	} else if pad >= 11 && pad <= 20 {
		add(fmt.Sprintf("ADC2 CH%d", pad-11), TagADC)
	}
	if pad >= 1 && pad <= 14 {
		add(fmt.Sprintf("TOUCH%d", pad), TagTouch)
	}
	switch pad {
	case 0:
		add("BOOT", TagWarn)
	case 8:
		add("I2C SDA", TagI2C)
		add("PWM", TagPWM)
	case 9:
		add("I2C SCL", TagI2C)
		add("PWM", TagPWM)
	case 10:
		add("FSPI CS", TagSPI)
	case 11:
		add("FSPI MOSI", TagSPI)
	case 12:
		add("FSPI SCK", TagSPI)
	case 13:
		add("FSPI MISO", TagSPI)
	case 17:
		add("UART1 TX", TagUART)
	case 18:
		add("UART1 RX", TagUART)
	case 19:
		add("USB D-", TagUSB)
	case 20:
		add("USB D+", TagUSB)
	case 43:
		add("UART0 TX", TagUART)
	case 44:
		add("UART0 RX", TagUART)
	case 45, 46:
		add("Strapping *", TagWarn)
	case 48:
		add("PWM", TagPWM)
	default:
		if pad > 0 && pad <= 48 {
			add("PWM", TagPWM)
		}
	}
}

func addESP32C3Tags(pad int, add func(string, PinTagKind)) {
	if pad >= 0 && pad <= 4 {
		add(fmt.Sprintf("ADC1 CH%d", pad), TagADC)
	} else if pad == 5 {
		add("ADC2 CH0", TagADC)
	}
	switch pad {
	case 4:
		add("SPI2 SCK", TagSPI)
	case 5:
		add("SPI2 MISO", TagSPI)
	case 6:
		add("SPI2 MOSI", TagSPI)
	case 7:
		add("SPI2 CS", TagSPI)
	case 8:
		add("I2C SDA", TagI2C)
	case 9:
		add("I2C SCL", TagI2C)
		add("BOOT", TagWarn)
	case 18:
		add("USB D-", TagUSB)
	case 19:
		add("USB D+", TagUSB)
	case 20:
		add("UART0 RX", TagUART)
	case 21:
		add("UART0 TX", TagUART)
	default:
		if pad >= 0 {
			add("PWM", TagPWM)
		}
	}
}

func addESP32C6Tags(pad int, add func(string, PinTagKind)) {
	if pad >= 0 && pad <= 6 {
		add(fmt.Sprintf("ADC1 CH%d", pad), TagADC)
	}
	switch pad {
	case 6:
		add("I2C SDA", TagI2C)
	case 7:
		add("I2C SCL", TagI2C)
	case 9:
		add("BOOT", TagWarn)
	case 12:
		add("USB D-", TagUSB)
	case 13:
		add("USB D+", TagUSB)
	case 16:
		add("UART0 TX", TagUART)
	case 17:
		add("UART0 RX", TagUART)
	case 18:
		add("SPI2 CS", TagSPI)
	case 19:
		add("SPI2 MOSI", TagSPI)
	case 20:
		add("SPI2 MISO", TagSPI)
	case 21:
		add("SPI2 SCK", TagSPI)
	default:
		if pad >= 0 {
			add("PWM", TagPWM)
		}
	}
}

func addESP32H2Tags(pad int, add func(string, PinTagKind)) {
	if pad >= 1 && pad <= 5 {
		add(fmt.Sprintf("ADC1 CH%d", pad-1), TagADC)
	}
	switch pad {
	case 9:
		add("BOOT", TagWarn)
	case 12:
		add("I2C SDA", TagI2C)
	case 22:
		add("I2C SCL", TagI2C)
	case 23:
		add("UART0 RX", TagUART)
	case 24:
		add("UART0 TX", TagUART)
	default:
		if pad >= 0 {
			add("PWM", TagPWM)
		}
	}
}

func addESP32P4Tags(pad int, add func(string, PinTagKind)) {
	switch pad {
	case 7:
		add("I2C SDA", TagI2C)
	case 8:
		add("I2C SCL", TagI2C)
	case 37:
		add("UART0 TX", TagUART)
	case 38:
		add("UART0 RX", TagUART)
	default:
		if pad >= 0 {
			add("PWM", TagPWM)
		}
	}
}

func addATmega328Tags(up string, pad int, add func(string, PinTagKind)) {
	switch up {
	case "D0", "RX", "0":
		add("UART RX", TagUART)
	case "D1", "TX", "1":
		add("UART TX", TagUART)
	case "D2", "2":
		add("INT0", TagCtrl)
	case "D3", "3":
		add("PWM ~", TagPWM)
		add("INT1", TagCtrl)
	case "D5", "5", "D6", "6", "D9", "9":
		add("PWM ~", TagPWM)
	case "D10", "10":
		add("SPI SS", TagSPI)
		add("PWM ~", TagPWM)
	case "D11", "11":
		add("SPI MOSI", TagSPI)
		add("PWM ~", TagPWM)
	case "D12", "12":
		add("SPI MISO", TagSPI)
	case "D13", "13":
		add("SPI SCK", TagSPI)
	case "A4":
		add("I2C SDA", TagI2C)
		add("ADC4", TagADC)
	case "A5":
		add("I2C SCL", TagI2C)
		add("ADC5", TagADC)
	default:
		if strings.HasPrefix(up, "A") {
			add("ADC"+strings.TrimPrefix(up, "A"), TagADC)
		} else if pad >= 0 {
			add("Digital I/O", TagCtrl)
		}
	}
}

func addATmega2560Tags(up string, pad int, add func(string, PinTagKind)) {
	switch up {
	case "D0", "RX0", "0":
		add("UART0 RX", TagUART)
	case "D1", "TX0", "1":
		add("UART0 TX", TagUART)
	case "D20", "SDA", "20":
		add("I2C SDA", TagI2C)
	case "D21", "SCL", "21":
		add("I2C SCL", TagI2C)
	case "D50", "50":
		add("SPI MISO", TagSPI)
	case "D51", "51":
		add("SPI MOSI", TagSPI)
	case "D52", "52":
		add("SPI SCK", TagSPI)
	case "D53", "53":
		add("SPI SS", TagSPI)
	default:
		if strings.HasPrefix(up, "A") {
			add("ADC"+strings.TrimPrefix(up, "A"), TagADC)
		} else if pad >= 2 && pad <= 13 {
			add("PWM ~", TagPWM)
		} else if pad >= 0 {
			add("Digital I/O", TagCtrl)
		}
	}
}

func addATtiny85Tags(pad int, add func(string, PinTagKind)) {
	switch pad {
	case 0:
		add("I2C SDA", TagI2C)
		add("SPI MOSI", TagSPI)
		add("PWM", TagPWM)
	case 1:
		add("SPI MISO", TagSPI)
		add("PWM", TagPWM)
	case 2:
		add("I2C SCL", TagI2C)
		add("SPI SCK", TagSPI)
		add("ADC1", TagADC)
	case 3:
		add("ADC3", TagADC)
	case 4:
		add("ADC2", TagADC)
		add("PWM", TagPWM)
	case 5:
		add("RESET / ADC0", TagWarn)
	}
}

func addRP2xxxTags(pad int, add func(string, PinTagKind)) {
	if pad < 0 {
		return
	}
	if pad >= 26 && pad <= 29 {
		add(fmt.Sprintf("ADC%d", pad-26), TagADC)
	}
	switch pad {
	case 0:
		add("UART0 TX", TagUART)
		add("I2C0 SDA", TagI2C)
	case 1:
		add("UART0 RX", TagUART)
		add("I2C0 SCL", TagI2C)
	case 2:
		add("SPI0 SCK", TagSPI)
		add("I2C1 SDA", TagI2C)
	case 3:
		add("SPI0 TX", TagSPI)
		add("I2C1 SCL", TagI2C)
	case 4:
		add("SPI0 RX", TagSPI)
		add("I2C0 SDA", TagI2C)
	case 5:
		add("SPI0 CSn", TagSPI)
		add("I2C0 SCL", TagI2C)
	case 16:
		add("SPI0 RX", TagSPI)
	case 17:
		add("SPI0 CSn", TagSPI)
	case 18:
		add("SPI0 SCK", TagSPI)
	case 19:
		add("SPI0 TX", TagSPI)
	}
	add(fmt.Sprintf("PWM%d%c", (pad/2)%8, "AB"[pad%2]), TagPWM)
}

func addSTM32Tags(up string, add func(string, PinTagKind)) {
	switch up {
	case "PA4":
		add("SPI1 NSS", TagSPI)
		add("ADC4", TagADC)
	case "PA5":
		add("SPI1 SCK", TagSPI)
		add("ADC5", TagADC)
	case "PA6":
		add("SPI1 MISO", TagSPI)
		add("ADC6", TagADC)
	case "PA7":
		add("SPI1 MOSI", TagSPI)
		add("ADC7", TagADC)
	case "PA9":
		add("UART1 TX", TagUART)
	case "PA10":
		add("UART1 RX", TagUART)
	case "PA11":
		add("USB D-", TagUSB)
	case "PA12":
		add("USB D+", TagUSB)
	case "PB6":
		add("I2C1 SCL", TagI2C)
		add("PWM", TagPWM)
	case "PB7":
		add("I2C1 SDA", TagI2C)
		add("PWM", TagPWM)
	case "PB10":
		add("I2C2 SCL", TagI2C)
	case "PB11":
		add("I2C2 SDA", TagI2C)
	default:
		if strings.HasPrefix(up, "PA") && len(up) == 3 && up[2] >= '0' && up[2] <= '7' {
			add("ADC"+up[2:], TagADC)
			add("PWM", TagPWM)
		} else if up == "PB0" || up == "PB1" {
			add("ADC", TagADC)
			add("PWM", TagPWM)
		} else if strings.HasPrefix(up, "P") {
			add("GPIO", TagCtrl)
		}
	}
}

func addMicrobitTags(up string, add func(string, PinTagKind)) {
	switch up {
	case "P0", "P1", "P2":
		add("ADC", TagADC)
		add("Touch", TagTouch)
		add("PWM", TagPWM)
	case "P3", "P4", "P10":
		add("ADC", TagADC)
	case "P13":
		add("SPI SCK", TagSPI)
	case "P14":
		add("SPI MISO", TagSPI)
	case "P15":
		add("SPI MOSI", TagSPI)
	case "P19":
		add("I2C SCL", TagI2C)
	case "P20":
		add("I2C SDA", TagI2C)
	default:
		add("GPIO", TagCtrl)
	}
}

func boardPinoutNotes(b *BoardDef, hw OnboardHardware) (onboard []string, warnings []string) {
	switch strings.ToLower(b.ID) {
	case "esp32s3cyd":
		onboard = append(onboard,
			"TFT (ILI9341V 240×320 SPI): CS=IO10, DC=IO46, MOSI=IO11, SCK=IO12, MISO=IO13, BL=IO45",
			"Capacitive Touch (FT6336G I2C 0x38): SDA=IO16, SCL=IO15, INT=IO17, RST=IO18",
			"Audio (ES8311 I2S + Amp): EN=IO1, MCK=IO4, SCK=IO5, DI=IO6, LRC=IO7, DO=IO8",
			"MicroSD (SDIO / SPI): CLK=IO38, D0/MISO=IO39, CMD/MOSI=IO40, D1=IO41, D3/CS=IO47, D2=IO48",
			"Onboard RGB LED: IO42 (WS2812) · Battery ADC: IO9 · BOOT: IO0 · USB: IO19/20",
		)
	case "esp32cyd":
		onboard = append(onboard,
			"TFT (ILI9341 240×320 SPI): CS=IO15, DC=IO2, MOSI=IO13, SCK=IO14, MISO=IO12, BL=IO21",
			"Resistive Touch (XPT2046 SPI): CLK=IO25, CS=IO33, DIN=IO32, DO=IO39, IRQ=IO36",
			"RGB LED (active LOW): R=IO4, G=IO16, B=IO17 · LDR=IO34 · Speaker=IO26 · SD CS=IO5",
		)
	case "m5stack-core":
		onboard = append(onboard,
			"TFT (ILI9341 320×240): CS=IO14, DC=IO27, RST=IO33, BL=IO32 · Buttons: A=IO39, B=IO38, C=IO37",
			"Speaker: IO25 · MicroSD CS: IO4",
		)
	case "m5stack-cardputer":
		onboard = append(onboard,
			"TFT (ST7789 240×135): CS=IO37, DC=IO34, RST=IO33, BL=IO38 · Speaker: IO42 · MicroSD CS: IO12",
		)
	case "esp32cam":
		onboard = append(onboard,
			"Camera: OV2640 DVP (SIOD=IO26, SIOC=IO27, XCLK=IO0) · Flash LED: IO4 · Status LED: IO33 · MicroSD",
		)
	default:
		if hw.Display != nil {
			onboard = append(onboard, fmt.Sprintf("Onboard Display (%s %dx%d): CS=IO%d, DC=IO%d, BL=IO%d",
				strings.ToUpper(hw.Display.Kind), hw.Display.WidthPx, hw.Display.HeightPx, hw.Display.CSPad, hw.Display.DCPad, hw.Display.BLPad))
		}
		if hw.HasCamera {
			onboard = append(onboard, "Onboard Camera: OV2640 DVP")
		}
		if hw.SDCSPad >= 0 {
			onboard = append(onboard, fmt.Sprintf("Onboard MicroSD: CS=IO%d", hw.SDCSPad))
		}
	}

	switch strings.ToLower(b.Chip) {
	case "esp32":
		warnings = append(warnings,
			"* GPIO6–GPIO11 are connected to integrated SPI flash — avoid using them for external peripherals.",
			"GPIO34, GPIO35, GPIO36 (VP), GPIO39 (VN) are input-only (no internal pull-up/pull-down).",
		)
	case "esp32s3":
		warnings = append(warnings,
			"* GPIO0, GPIO3, GPIO45, GPIO46 are boot strapping pins; GPIO19/20 are native USB D-/D+.",
		)
	case "esp32c3":
		warnings = append(warnings,
			"* GPIO2, GPIO8, GPIO9 are strapping pins; GPIO18/19 are native USB Serial/JTAG.",
		)
	}
	return onboard, warnings
}

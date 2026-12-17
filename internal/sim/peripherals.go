package sim

import (
	"fmt"
	"image"
	"image/color"
	"strings"
)

// SSD1306 emulates a 128x64 monochrome I2C OLED controller (0x3C / 0x3D).
type SSD1306 struct {
	Addr      uint8 // 0x3C or 0x3D
	GDDRAM    [128 * 8]byte
	DisplayOn bool
	Inverted  bool

	// I2C transaction state
	selected    bool
	expectCtrl  bool
	isDataMode  bool
	addrMode    uint8 // 0=horiz, 1=vert, 2=page
	colStart    uint8
	colEnd      uint8
	colCur      uint8
	pageStart   uint8
	pageEnd     uint8
	pageCur     uint8
	pendingCmd  uint8
	cmdArgsLeft int
	cmdArgs     [2]uint8
	Dirty       bool
}

// NewSSD1306 creates a default 128x64 SSD1306 OLED at I2C address 0x3C.
func NewSSD1306(addr uint8) *SSD1306 {
	if addr == 0 {
		addr = 0x3C
	}
	return &SSD1306{
		Addr:      addr,
		DisplayOn: true,
		colEnd:    127,
		pageEnd:   7,
	}
}

// HandleI2C processes a Lioslab host_i2c call and returns 1 (ACK) if addressed to this OLED.
func (d *SSD1306) HandleI2C(op, data uint32) uint32 {
	switch op {
	case I2COpStart:
		addr7 := uint8((data >> 1) & 0x7F)
		d.selected = (addr7 == d.Addr)
		d.expectCtrl = true
		if d.selected {
			return 1
		}
		return 0
	case I2COpStop:
		d.selected = false
		return 0
	case I2COpWrite:
		if !d.selected {
			return 0
		}
		b := uint8(data & 0xFF)
		if d.expectCtrl {
			d.isDataMode = (b & 0x40) != 0
			d.expectCtrl = false
			return 1
		}
		if d.isDataMode {
			d.writeData(b)
		} else {
			d.writeCommand(b)
		}
		return 1
	case I2COpRead:
		if !d.selected {
			return 0xFF
		}
		if d.DisplayOn {
			return 0x00
		}
		return 0x40
	}
	return 0
}

func (d *SSD1306) writeData(b byte) {
	idx := int(d.pageCur)*128 + int(d.colCur)
	if idx >= 0 && idx < len(d.GDDRAM) {
		d.GDDRAM[idx] = b
		d.Dirty = true
	}
	if d.addrMode == 1 { // vertical
		d.pageCur++
		if d.pageCur > d.pageEnd {
			d.pageCur = d.pageStart
			d.colCur++
			if d.colCur > d.colEnd {
				d.colCur = d.colStart
			}
		}
	} else { // horizontal or page
		d.colCur++
		if d.colCur > d.colEnd {
			d.colCur = d.colStart
			if d.addrMode == 0 {
				d.pageCur++
				if d.pageCur > d.pageEnd {
					d.pageCur = d.pageStart
				}
			}
		}
	}
}

func (d *SSD1306) writeCommand(b uint8) {
	if d.cmdArgsLeft > 0 {
		idx := len(d.cmdArgs) - d.cmdArgsLeft
		if idx >= 0 && idx < len(d.cmdArgs) {
			d.cmdArgs[idx] = b
		}
		d.cmdArgsLeft--
		if d.cmdArgsLeft == 0 {
			switch d.pendingCmd {
			case 0x20:
				d.addrMode = b & 0x03
			case 0x21:
				d.colStart = d.cmdArgs[0] & 0x7F
				d.colEnd = d.cmdArgs[1] & 0x7F
				d.colCur = d.colStart
			case 0x22:
				d.pageStart = d.cmdArgs[0] & 0x07
				d.pageEnd = d.cmdArgs[1] & 0x07
				d.pageCur = d.pageStart
			}
		}
		return
	}
	switch {
	case b == 0xAE:
		d.DisplayOn = false
		d.Dirty = true
	case b == 0xAF:
		d.DisplayOn = true
		d.Dirty = true
	case b == 0xA6:
		d.Inverted = false
		d.Dirty = true
	case b == 0xA7:
		d.Inverted = true
		d.Dirty = true
	case b == 0x20:
		d.pendingCmd = b
		d.cmdArgsLeft = 1
	case b == 0x21 || b == 0x22:
		d.pendingCmd = b
		d.cmdArgsLeft = 2
	case b >= 0xB0 && b <= 0xB7:
		d.pageCur = b & 0x07
	case b <= 0x0F:
		d.colCur = (d.colCur & 0xF0) | (b & 0x0F)
	case b >= 0x10 && b <= 0x1F:
		d.colCur = (d.colCur & 0x0F) | ((b & 0x0F) << 4)
	}
}

// RenderRGBA renders the 128x64 OLED framebuffer into an RGBA image.
func (d *SSD1306) RenderRGBA(dst *image.RGBA) *image.RGBA {
	if dst == nil || dst.Bounds().Dx() != 128 || dst.Bounds().Dy() != 64 {
		dst = image.NewRGBA(image.Rect(0, 0, 128, 64))
	}
	bg := color.RGBA{R: 12, G: 15, B: 22, A: 255}
	fg := color.RGBA{R: 112, G: 214, B: 255, A: 255}
	for page := 0; page < 8; page++ {
		for x := 0; x < 128; x++ {
			v := d.GDDRAM[page*128+x]
			for bit := 0; bit < 8; bit++ {
				lit := ((v >> bit) & 1) != 0
				if d.Inverted {
					lit = !lit
				}
				if !d.DisplayOn {
					lit = false
				}
				if lit {
					dst.SetRGBA(x, page*8+bit, fg)
				} else {
					dst.SetRGBA(x, page*8+bit, bg)
				}
			}
		}
	}
	d.Dirty = false
	return dst
}

// SPITFT emulates an ST7789 / ILI9341 SPI RGB565 TFT display (used by LVGL & LovyanGFX).
type SPITFT struct {
	Width, Height int
	Pixels        *image.RGBA
	Dirty         bool

	curCmd      uint8
	argBuf      [4]byte
	argIdx      int
	x0, x1      int
	y0, y1      int
	cx, cy      int
	inRAMWR     bool
	hiByteReady bool
	hiByte      byte
}

// NewSPITFT creates a virtual SPI TFT framebuffer (default 240x240 for ST7789).
func NewSPITFT(w, h int) *SPITFT {
	if w <= 0 {
		w = 240
	}
	if h <= 0 {
		h = 240
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 14, 18, 26, 255
	}
	return &SPITFT{
		Width: w, Height: h, Pixels: img,
		x1: w - 1, y1: h - 1,
	}
}

// TransferByte processes one SPI byte with dcHigh = true for data, false for command.
func (t *SPITFT) TransferByte(b byte, dcHigh bool) {
	if !dcHigh {
		t.curCmd = b
		t.argIdx = 0
		t.inRAMWR = (b == 0x2C)
		t.hiByteReady = false
		if t.inRAMWR {
			t.cx = t.x0
			t.cy = t.y0
		}
		return
	}
	if t.inRAMWR {
		if !t.hiByteReady {
			t.hiByte = b
			t.hiByteReady = true
			return
		}
		rgb565 := uint16(t.hiByte)<<8 | uint16(b)
		t.hiByteReady = false
		r := uint8(((rgb565 >> 11) & 0x1F) * 255 / 31)
		g := uint8(((rgb565 >> 5) & 0x3F) * 255 / 63)
		bl := uint8((rgb565 & 0x1F) * 255 / 31)
		if t.cx >= 0 && t.cx < t.Width && t.cy >= 0 && t.cy < t.Height {
			t.Pixels.SetRGBA(t.cx, t.cy, color.RGBA{R: r, G: g, B: bl, A: 255})
			t.Dirty = true
		}
		t.cx++
		if t.cx > t.x1 {
			t.cx = t.x0
			t.cy++
			if t.cy > t.y1 {
				t.cy = t.y0
			}
		}
		return
	}
	if t.argIdx < len(t.argBuf) {
		t.argBuf[t.argIdx] = b
		t.argIdx++
	}
	if t.argIdx == 4 {
		v0 := int(uint16(t.argBuf[0])<<8 | uint16(t.argBuf[1]))
		v1 := int(uint16(t.argBuf[2])<<8 | uint16(t.argBuf[3]))
		switch t.curCmd {
		case 0x2A: // CASET
			t.x0, t.x1 = clampInt(v0, 0, t.Width-1), clampInt(v1, 0, t.Width-1)
		case 0x2B: // RASET
			t.y0, t.y1 = clampInt(v0, 0, t.Height-1), clampInt(v1, 0, t.Height-1)
		}
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// LogicSample captures one cycle-timestamped pin state transition for the Logic Analyzer & VCD export.
type LogicSample struct {
	TimeUs uint64
	Pin    string
	Level  uint8 // 0 or 1
}

// ExportVCD formats recorded logic analyzer samples as a standard IEEE 1364 VCD waveform file.
func ExportVCD(boardName string, watchedPins []string, samples []LogicSample) string {
	var sb strings.Builder
	sb.WriteString("$version lioside Lioslab Simulator $end\n")
	sb.WriteString("$timescale 1us $end\n")
	fmt.Fprintf(&sb, "$scope module %s $end\n", strings.ReplaceAll(boardName, " ", "_"))
	symByPin := make(map[string]string, len(watchedPins))
	for i, p := range watchedPins {
		sym := string(rune('!' + (i % 90)))
		symByPin[p] = sym
		fmt.Fprintf(&sb, "$var wire 1 %s %s $end\n", sym, p)
	}
	sb.WriteString("$upscope $end\n$enddefinitions $end\n#0\n")
	for _, p := range watchedPins {
		fmt.Fprintf(&sb, "0%s\n", symByPin[p])
	}
	var lastT uint64
	for _, s := range samples {
		sym, ok := symByPin[s.Pin]
		if !ok {
			continue
		}
		if s.TimeUs != lastT {
			fmt.Fprintf(&sb, "#%d\n", s.TimeUs)
			lastT = s.TimeUs
		}
		v := 0
		if s.Level != 0 {
			v = 1
		}
		fmt.Fprintf(&sb, "%d%s\n", v, sym)
	}
	return sb.String()
}

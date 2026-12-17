package sim

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FindPlatformIOFirmware locates the newest built firmware artifact inside .pio/build/<env>/.
func FindPlatformIOFirmware(projectDir, envName string) (string, error) {
	if projectDir == "" {
		return "", errors.New("no project open")
	}
	buildDir := filepath.Join(projectDir, ".pio", "build", envName)
	if envName == "" {
		entries, _ := os.ReadDir(filepath.Join(projectDir, ".pio", "build"))
		for _, e := range entries {
			if e.IsDir() {
				buildDir = filepath.Join(projectDir, ".pio", "build", e.Name())
				break
			}
		}
	}
	// Prefer .hex for AVR, .bin for ESP32 (merged or app), .uf2/.bin for RP2040, .elf as universal fallback
	candidates := []string{
		"firmware.hex",
		"firmware.uf2",
		"firmware.bin",
		"firmware.elf",
	}
	for _, name := range candidates {
		p := filepath.Join(buildDir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("no built firmware found in %s — run Build first", buildDir)
}

// LoadFirmware loads a firmware file (.hex, .elf, .uf2, or .bin) plus optional ROM/boot images into Engine.
func LoadFirmware(ctx context.Context, eng *Engine, board *BoardDef, fwPath string, romBytes, bootBytes []byte) error {
	if len(romBytes) > 0 {
		if err := eng.WriteRegion(ctx, RegionROM, 0, romBytes); err != nil {
			return fmt.Errorf("load ROM: %w", err)
		}
	}
	if len(bootBytes) > 0 {
		if err := eng.WriteRegion(ctx, RegionFlash, 0, bootBytes); err != nil {
			return fmt.Errorf("load bootloader: %w", err)
		}
	}

	raw, err := os.ReadFile(fwPath)
	if err != nil {
		return err
	}
	ext := strings.ToLower(filepath.Ext(fwPath))
	switch ext {
	case ".hex":
		segs, err := ParseIntelHEX(raw)
		if err != nil {
			return err
		}
		for _, seg := range segs {
			off := seg.Addr
			if off >= board.FlashBase {
				off -= board.FlashBase
			}
			if err := eng.WriteRegion(ctx, RegionFlash, off, seg.Data); err != nil {
				return err
			}
		}
	case ".uf2":
		segs, err := ParseUF2(raw)
		if err != nil {
			return err
		}
		for _, seg := range segs {
			off := seg.Addr
			if off >= board.FlashBase {
				off -= board.FlashBase
			}
			if err := eng.WriteRegion(ctx, RegionFlash, off, seg.Data); err != nil {
				return err
			}
		}
	case ".elf":
		segs, err := ParseELFSegments(raw)
		if err != nil {
			return err
		}
		for _, seg := range segs {
			off := seg.Addr
			if off >= board.FlashBase {
				off -= board.FlashBase
			}
			if err := eng.WriteRegion(ctx, RegionFlash, off, seg.Data); err != nil {
				return err
			}
		}
	default:
		// Raw .bin image (e.g. ESP32 app at 0x10000 or merged image if bootloader already present)
		off := board.BinOffset
		// If ESP32 merged binary starts with magic 0xE9 at 0x1000 or 0x0, honor raw offset 0 when large
		if board.Family == "esp" && len(bootBytes) == 0 {
			off = 0
		}
		if err := eng.WriteRegion(ctx, RegionFlash, off, raw); err != nil {
			return err
		}
	}
	return eng.Reset(ctx)
}

// MemSegment represents a contiguous address-mapped firmware chunk.
type MemSegment struct {
	Addr uint32
	Data []byte
}

// ParseIntelHEX decodes standard Intel HEX (.hex) records into memory segments.
func ParseIntelHEX(raw []byte) ([]MemSegment, error) {
	lines := strings.Split(string(raw), "\n")
	var base uint32
	var segs []MemSegment
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" || !strings.HasPrefix(ln, ":") {
			continue
		}
		b, err := hex.DecodeString(ln[1:])
		if err != nil || len(b) < 5 {
			return nil, fmt.Errorf("invalid Intel HEX line: %q", ln)
		}
		byteCount := int(b[0])
		addr := uint32(b[1])<<8 | uint32(b[2])
		recType := b[3]
		if len(b) < 5+byteCount {
			return nil, fmt.Errorf("truncated Intel HEX record")
		}
		payload := b[4 : 4+byteCount]
		switch recType {
		case 0x00: // Data
			fullAddr := base + addr
			if len(segs) > 0 {
				last := &segs[len(segs)-1]
				if last.Addr+uint32(len(last.Data)) == fullAddr {
					last.Data = append(last.Data, payload...)
					continue
				}
			}
			cp := make([]byte, len(payload))
			copy(cp, payload)
			segs = append(segs, MemSegment{Addr: fullAddr, Data: cp})
		case 0x01: // EOF
			return segs, nil
		case 0x02: // Extended segment address
			if len(payload) >= 2 {
				base = (uint32(payload[0])<<8 | uint32(payload[1])) << 4
			}
		case 0x04: // Extended linear address
			if len(payload) >= 2 {
				base = (uint32(payload[0])<<8 | uint32(payload[1])) << 16
			}
		}
	}
	return segs, nil
}

// ParseUF2 decodes 512-byte Microsoft UF2 blocks (used by RP2040/Pico/ESP32-S3).
func ParseUF2(raw []byte) ([]MemSegment, error) {
	const (
		uf2Magic0 = 0x0A324655
		uf2Magic1 = 0x9E5D5157
		uf2Magic2 = 0x0AB16F30
	)
	if len(raw) < 512 {
		return nil, errors.New("UF2 file too short")
	}
	var segs []MemSegment
	for off := 0; off+512 <= len(raw); off += 512 {
		blk := raw[off : off+512]
		if binary.LittleEndian.Uint32(blk[0:4]) != uf2Magic0 ||
			binary.LittleEndian.Uint32(blk[4:8]) != uf2Magic1 ||
			binary.LittleEndian.Uint32(blk[508:512]) != uf2Magic2 {
			continue
		}
		addr := binary.LittleEndian.Uint32(blk[12:16])
		n := binary.LittleEndian.Uint32(blk[16:20])
		if n > 476 {
			n = 476
		}
		data := make([]byte, n)
		copy(data, blk[32:32+n])
		if len(segs) > 0 {
			last := &segs[len(segs)-1]
			if last.Addr+uint32(len(last.Data)) == addr {
				last.Data = append(last.Data, data...)
				continue
			}
		}
		segs = append(segs, MemSegment{Addr: addr, Data: data})
	}
	if len(segs) == 0 {
		return nil, errors.New("no valid UF2 blocks found")
	}
	return segs, nil
}

// ParseELFSegments extracts PT_LOAD program segments from an ELF binary.
func ParseELFSegments(raw []byte) ([]MemSegment, error) {
	f, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("parse ELF: %w", err)
	}
	defer f.Close()
	var segs []MemSegment
	for _, p := range f.Progs {
		if p.Type != elf.PT_LOAD || p.Filesz == 0 {
			continue
		}
		data := make([]byte, p.Filesz)
		if _, err := p.ReadAt(data, 0); err != nil {
			return nil, err
		}
		addr := uint32(p.Paddr)
		if addr == 0 {
			addr = uint32(p.Vaddr)
		}
		segs = append(segs, MemSegment{Addr: addr, Data: data})
	}
	if len(segs) == 0 {
		return nil, errors.New("ELF contains no PT_LOAD segments")
	}
	return segs, nil
}

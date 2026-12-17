package sim

import (
	"context"
	"debug/dwarf"
	"debug/elf"
	"io"
	"path/filepath"
	"strings"
)

// SourceLoc identifies a 1-based source file and line number from DWARF debug info.
type SourceLoc struct {
	File string
	Line int
}

// LineEntry binds a guest PC address to a source location.
type LineEntry struct {
	Addr uint32
	File string
	Base string
	Line int
}

// LineMap provides bidirectional file:line <-> guest PC lookup parsed from firmware.elf DWARF tables.
type LineMap struct {
	Entries []LineEntry
}

// LoadDWARFLineMap parses .debug_line from an ELF binary so editor gutter breakpoints map to guest PCs.
func LoadDWARFLineMap(elfPath string) (*LineMap, error) {
	return LoadDWARFLineMapFiltered(elfPath, "")
}

// LoadDWARFLineMapFiltered parses .debug_line from an ELF binary, interning file paths and optionally
// filtering to files inside projectDir (reducing ESP-IDF's ~135,000 framework entries down to ~100 user lines!).
func LoadDWARFLineMapFiltered(elfPath, projectDir string) (*LineMap, error) {
	f, err := elf.Open(elfPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	dw, err := f.DWARF()
	if err != nil {
		return nil, err
	}

	cleanProj := ""
	if strings.TrimSpace(projectDir) != "" {
		cleanProj = filepath.Clean(projectDir)
	}
	internFile := map[string]string{}
	internBase := map[string]string{}

	lm := &LineMap{}
	rd := dw.Reader()
	for {
		ent, err := rd.Next()
		if err != nil || ent == nil {
			break
		}
		if ent.Tag != dwarf.TagCompileUnit {
			rd.SkipChildren()
			continue
		}
		lr, err := dw.LineReader(ent)
		if err != nil || lr == nil {
			rd.SkipChildren()
			continue
		}
		var le dwarf.LineEntry
		for {
			err := lr.Next(&le)
			if err == io.EOF {
				break
			}
			if err != nil {
				break
			}
			if le.File == nil || le.Line <= 0 || le.EndSequence {
				continue
			}
			rawName := le.File.Name
			clean, ok := internFile[rawName]
			if !ok {
				clean = filepath.Clean(rawName)
				internFile[rawName] = clean
			}
			// Filter out huge SDK/framework paths (.platformio/packages/...) when projectDir is known
			if cleanProj != "" && !strings.HasPrefix(clean, cleanProj) {
				// Keep relative workspace paths (e.g. src/main.cpp) while skipping SDK/toolchain absolute paths
				if filepath.IsAbs(clean) || strings.Contains(clean, ".platformio") {
					continue
				}
			}
			base, ok := internBase[clean]
			if !ok {
				base = strings.ToLower(filepath.Base(clean))
				internBase[clean] = base
			}
			lm.Entries = append(lm.Entries, LineEntry{
				Addr: uint32(le.Address),
				File: clean,
				Base: base,
				Line: le.Line,
			})
		}
		rd.SkipChildren()
	}
	return lm, nil
}

// AddrForLine resolves a workspace source file path and 1-based line number to the closest guest PC.
func (lm *LineMap) AddrForLine(filePath string, line1Based int) (uint32, bool) {
	if lm == nil || len(lm.Entries) == 0 || line1Based <= 0 {
		return 0, false
	}
	clean := filepath.Clean(filePath)
	base := strings.ToLower(filepath.Base(clean))

	bestDist := 999999
	var bestAddr uint32
	found := false

	for _, e := range lm.Entries {
		if e.File != clean && e.Base != base && !strings.HasSuffix(e.File, string(filepath.Separator)+base) {
			continue
		}
		if e.Line == line1Based {
			return e.Addr, true
		}
		// Allow matching up to +2 lines forward (e.g. breakpoint placed on comment/brace right above statement)
		if e.Line > line1Based && e.Line-line1Based <= 2 && e.Line-line1Based < bestDist {
			bestDist = e.Line - line1Based
			bestAddr = e.Addr
			found = true
		}
	}
	return bestAddr, found
}

// LineForAddr maps a halted guest PC back to the source file & 1-based line number.
func (lm *LineMap) LineForAddr(pc uint32) (SourceLoc, bool) {
	if lm == nil || len(lm.Entries) == 0 {
		return SourceLoc{}, false
	}
	var best *LineEntry
	for i := range lm.Entries {
		e := &lm.Entries[i]
		if e.Addr <= pc {
			if best == nil || e.Addr >= best.Addr {
				best = e
			}
		}
	}
	if best == nil || pc-best.Addr > 64 {
		return SourceLoc{}, false
	}
	return SourceLoc{File: best.File, Line: best.Line}, true
}

// RegValue holds one named CPU register read from the Lioslab WASM engine.
type RegValue struct {
	Name  string
	Value uint32
}

// ReadRegisters reads the primary CPU registers (PC, SP, general regs) for board's architecture.
func ReadRegisters(ctx context.Context, eng *Engine, board *BoardDef) []RegValue {
	if eng == nil || board == nil {
		return nil
	}
	type regSpec struct {
		name string
		id   uint32
	}
	var specs []regSpec
	switch board.Family {
	case "avr":
		// AVR register layout in Lioslab chips.ts: r0..r31 (0..31), pc (32), sp (33), sreg (34)
		specs = []regSpec{
			{"PC", 32}, {"SP", 33}, {"SREG", 34},
			{"R0", 0}, {"R1", 1}, {"R16", 16}, {"R17", 17},
			{"R24", 24}, {"R25", 25}, {"R26(X)", 26}, {"R30(Z)", 30},
		}
	case "esp":
		if board.Variant == 1 || board.Variant == 3 {
			// RISC-V (ESP32-C3 / C6): zero..t6 (0..31), pc (32), mstatus (33)
			specs = []regSpec{
				{"PC", 32}, {"SP", 2}, {"RA", 1}, {"MSTATUS", 33},
				{"A0", 10}, {"A1", 11}, {"A2", 12}, {"A3", 13},
			}
		} else {
			// Xtensa (ESP32 / S3): a0..a15 (0..15), pc (16), ps (17)
			specs = []regSpec{
				{"PC", 16}, {"SP(A1)", 1}, {"A0", 0}, {"PS", 17},
				{"A2", 2}, {"A3", 3}, {"A4", 4}, {"A5", 5},
			}
		}
	default:
		// ARM Cortex-M (RP2040 / STM32 / nRF52): r0..r12 (0..12), sp (13), lr (14), pc (15), xpsr (16)
		specs = []regSpec{
			{"PC", 15}, {"SP", 13}, {"LR", 14}, {"xPSR", 16},
			{"R0", 0}, {"R1", 1}, {"R2", 2}, {"R3", 3},
		}
	}
	out := make([]RegValue, 0, len(specs))
	for _, s := range specs {
		out = append(out, RegValue{Name: s.name, Value: eng.Reg(ctx, s.id)})
	}
	return out
}

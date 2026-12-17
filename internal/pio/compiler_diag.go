package pio

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/liostech/lioside/pkg/ext"
)

var (
	// Matches GCC/Clang/PlatformIO diagnostics like:
	// src/main.cpp:14:5: error: 'foo' was not declared in this scope
	compilerDiagRe = regexp.MustCompile(`^([^\s:][^:]*\.(?:c|cc|cpp|cxx|h|hh|hpp|ino|S|s)):(\d+):(?:(\d+):)?\s*(fatal error|error|warning|note):\s*(.+)$`)

	// Matches PlatformIO memory summary lines:
	// RAM:   [==        ]  15.3% (used 50120 bytes from 327680 bytes)
	// Flash: [===       ]  28.4% (used 372412 bytes from 1310720 bytes)
	memoryStatRe = regexp.MustCompile(`^(RAM|Flash):\s*\[[^\]]*\]\s*([\d.]+)%\s*\(used\s+(\d+)\s+bytes\s+from\s+(\d+)\s+bytes\)`)

	// Matches percentages in PlatformIO downloads, unpacking, esptool flashing, and avrdude.
	percentRe = regexp.MustCompile(`(\d{1,3})\s*%`)
)

// ProgressUpdate describes a parsed stage/percentage from live PlatformIO output.
type ProgressUpdate struct {
	Stage       string
	Action      string  // "Downloading", "Unpacking", "Installing", "Compiling", "Flashing", etc.
	Package     string  // Package currently being installed (if announced on this line)
	PackageDone string  // Package finished installing (if announced on this line)
	Progress    float64 // 0..1 when HasPercent is true, otherwise -1 (indeterminate)
	HasPercent  bool
}

// ParseProgress inspects a live output line or partial chunk from PlatformIO/esptool/compiler
// and extracts a user-friendly stage description, active package, and optional percentage.
func ParseProgress(raw string) (ProgressUpdate, bool) {
	line := strings.TrimSpace(raw)
	if line == "" {
		return ProgressUpdate{}, false
	}

	// Find the latest percentage on the line (handles "Downloading 0% 10% 20% 30%").
	matches := percentRe.FindAllStringSubmatch(line, -1)
	hasPct := false
	pct := -1.0
	if len(matches) > 0 {
		last := matches[len(matches)-1][1]
		if n, err := strconv.Atoi(last); err == nil && n >= 0 && n <= 100 {
			pct = float64(n) / 100.0
			hasPct = true
		}
	}

	low := strings.ToLower(line)

	// Completed package installation lines:
	// "Tool Manager: toolchain-atmelavr@1.70300.191015 has been installed!"
	// "Platform Manager: atmelavr@5.1.0 has been installed!"
	if strings.Contains(line, " has been installed!") {
		cleaned := line
		if idx := strings.Index(cleaned, ": "); idx >= 0 {
			cleaned = cleaned[idx+2:]
		}
		pkg := strings.TrimSpace(strings.TrimSuffix(cleaned, " has been installed!"))
		return ProgressUpdate{
			Stage:       "Installed " + pkg,
			Action:      "Installed",
			PackageDone: pkg,
			Progress:    1.0,
			HasPercent:  true,
		}, true
	}

	switch {
	case strings.HasPrefix(low, "resolving ") && strings.Contains(low, "dependencies"):
		return ProgressUpdate{Stage: line, Action: "Resolving", Progress: -1}, true
	case strings.HasPrefix(low, "downloading"):
		stage := "Downloading…"
		if hasPct {
			stage = "Downloading (" + strconv.Itoa(int(pct*100+0.5)) + "%)"
		}
		return ProgressUpdate{Stage: stage, Action: "Downloading", Progress: pct, HasPercent: hasPct}, true
	case strings.HasPrefix(low, "unpacking"):
		stage := "Unpacking…"
		if hasPct {
			stage = "Unpacking (" + strconv.Itoa(int(pct*100+0.5)) + "%)"
		}
		return ProgressUpdate{Stage: stage, Action: "Unpacking", Progress: pct, HasPercent: hasPct}, true
	case strings.Contains(line, "Tool Manager: Installing "):
		pkg := strings.TrimSpace(strings.SplitN(line, "Installing ", 2)[1])
		return ProgressUpdate{Stage: "Installing " + pkg, Action: "Installing", Package: pkg, Progress: -1}, true
	case strings.Contains(line, "Platform Manager: Installing "):
		pkg := strings.TrimSpace(strings.SplitN(line, "Installing ", 2)[1])
		return ProgressUpdate{Stage: "Installing platform " + pkg, Action: "Installing", Package: pkg, Progress: -1}, true
	case strings.Contains(line, "Library Manager: Installing "):
		pkg := strings.TrimSpace(strings.SplitN(line, "Installing ", 2)[1])
		return ProgressUpdate{Stage: "Installing library " + pkg, Action: "Installing", Package: pkg, Progress: -1}, true
	case strings.HasPrefix(line, "Processing "):
		return ProgressUpdate{Stage: line, Action: "Processing", Progress: -1}, true
	case strings.HasPrefix(line, "Compiling "):
		f := filepath.Base(strings.TrimSpace(strings.TrimPrefix(line, "Compiling ")))
		return ProgressUpdate{Stage: "Compiling " + f, Action: "Compiling", Progress: -1}, true
	case strings.HasPrefix(line, "Archiving "):
		return ProgressUpdate{Stage: "Archiving static library…", Action: "Archiving", Progress: -1}, true
	case strings.HasPrefix(line, "Linking "):
		return ProgressUpdate{Stage: "Linking firmware…", Action: "Linking", Progress: -1}, true
	case strings.HasPrefix(line, "Building "):
		return ProgressUpdate{Stage: "Generating firmware binary…", Action: "Building", Progress: -1}, true
	case strings.HasPrefix(line, "Checking size "):
		return ProgressUpdate{Stage: "Computing RAM & Flash footprint…", Action: "Checking", Progress: -1}, true
	case strings.HasPrefix(line, "Writing at ") || strings.HasPrefix(low, "writing |"):
		stage := "Flashing firmware…"
		if hasPct {
			stage = "Flashing firmware (" + strconv.Itoa(int(pct*100+0.5)) + "%)"
		}
		return ProgressUpdate{Stage: stage, Action: "Flashing", Progress: pct, HasPercent: hasPct}, true
	case strings.HasPrefix(line, "Connecting"):
		return ProgressUpdate{Stage: "Connecting to bootloader…", Action: "Connecting", Progress: -1}, true
	case strings.HasPrefix(line, "Erasing flash") || strings.Contains(low, "flash will be erased"):
		return ProgressUpdate{Stage: "Erasing flash memory…", Action: "Erasing", Progress: -1}, true
	case strings.Contains(low, "hash of data verified") || strings.Contains(low, "hard resetting"):
		return ProgressUpdate{Stage: "Verifying & resetting board…", Action: "Verifying", Progress: 1.0, HasPercent: true}, true
	case hasPct && !strings.HasPrefix(line, "RAM:") && !strings.HasPrefix(line, "Flash:"):
		return ProgressUpdate{Stage: line, Action: "Working", Progress: pct, HasPercent: true}, true
	}
	return ProgressUpdate{}, false
}

// MemoryUsage holds parsed firmware RAM or Flash footprint from a PlatformIO build.
type MemoryUsage struct {
	Percent   float64
	UsedBytes int64
	MaxBytes  int64
}

// BuildMetrics summarizes RAM and Flash usage extracted from build logs.
type BuildMetrics struct {
	HasRAM   bool
	RAM      MemoryUsage
	HasFlash bool
	Flash    MemoryUsage
}

// ParseCompilerDiagnostics parses GCC/Clang errors and warnings from build output.
func ParseCompilerDiagnostics(projectDir, output string) []ext.Diagnostic {
	var diags []ext.Diagnostic
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		m := compilerDiagRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		file := m[1]
		if !filepath.IsAbs(file) && projectDir != "" {
			file = filepath.Join(projectDir, file)
		}
		lineNum, _ := strconv.Atoi(m[2])
		colNum, _ := strconv.Atoi(m[3])
		if lineNum > 0 {
			lineNum--
		}
		if colNum > 0 {
			colNum--
		}
		sev := ext.SeverityInfo
		switch m[4] {
		case "error", "fatal error":
			sev = ext.SeverityError
		case "warning":
			sev = ext.SeverityWarning
		case "note":
			sev = ext.SeverityHint
		}
		diags = append(diags, ext.Diagnostic{
			File:     filepath.Clean(file),
			Line:     lineNum,
			Col:      colNum,
			EndLine:  lineNum,
			EndCol:   colNum + 12,
			Severity: sev,
			Source:   "compiler",
			Message:  strings.TrimSpace(m[5]),
		})
	}
	return diags
}

// ParseBuildMetrics extracts RAM and Flash usage metrics from PlatformIO build output.
func ParseBuildMetrics(output string) BuildMetrics {
	var bm BuildMetrics
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		m := memoryStatRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		pct, _ := strconv.ParseFloat(m[2], 64)
		used, _ := strconv.ParseInt(m[3], 10, 64)
		maxB, _ := strconv.ParseInt(m[4], 10, 64)
		usage := MemoryUsage{Percent: pct, UsedBytes: used, MaxBytes: maxB}
		if m[1] == "RAM" {
			bm.HasRAM = true
			bm.RAM = usage
		} else {
			bm.HasFlash = true
			bm.Flash = usage
		}
	}
	return bm
}

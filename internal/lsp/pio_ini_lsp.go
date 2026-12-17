package lsp

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui/editor"
	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/pkg/ext"
)

// INIContext provides dynamic workspace data (installed platforms, ports, boards, libraries)
// to power context-aware platformio.ini completions and hover docs.
type INIContext struct {
	ProjectDir string
	EnvName    string
	Boards     []pio.BoardInfo
	Platforms  []pio.PlatformInfo
	Libraries  []pio.LibraryInfo
	Ports      []string
}

type iniOptionSpec struct {
	Key        string
	Section    string // "env", "platformio", or "any"
	Summary    string
	Doc        string
	Values     []string // static allowed/suggested values
	StrictEnum bool     // warn if value is not in Values
	ValueKind  string   // "board", "platform", "framework", "port", "baud", "lib", "flag", "enum", "string"
}

var iniOptions = []iniOptionSpec{
	// [platformio] global section keys
	{Key: "default_envs", Section: "platformio", Summary: "Default build environments", Doc: "Comma-separated list of [env:*] names built by default when no `-e` is specified.", ValueKind: "string"},
	{Key: "src_dir", Section: "platformio", Summary: "Source directory path", Doc: "Override default `src/` folder containing C/C++ firmware source files.", ValueKind: "string"},
	{Key: "include_dir", Section: "platformio", Summary: "Header directory path", Doc: "Override default `include/` folder for project headers.", ValueKind: "string"},
	{Key: "lib_dir", Section: "platformio", Summary: "Private libraries path", Doc: "Override default `lib/` folder for local project libraries.", ValueKind: "string"},
	{Key: "test_dir", Section: "platformio", Summary: "Unit tests directory", Doc: "Override default `test/` folder for PlatformIO unit test suites.", ValueKind: "string"},
	{Key: "data_dir", Section: "platformio", Summary: "Filesystem data directory", Doc: "Directory uploaded to LittleFS/SPIFFS/FATFS (`data/` by default).", ValueKind: "string"},
	{Key: "description", Section: "platformio", Summary: "Project description", Doc: "Human-readable description of the firmware project.", ValueKind: "string"},
	{Key: "extra_configs", Section: "platformio", Summary: "Additional .ini config files", Doc: "List of extra configuration files to merge into platformio.ini.", ValueKind: "string"},

	// [env:*] core hardware & build keys
	{Key: "platform", Section: "env", Summary: "Development platform / SDK", Doc: "Target MCU platform package (e.g. `espressif32`, `atmelavr`, `ststm32`, `raspberrypi`, `native`).", ValueKind: "platform"},
	{Key: "board", Section: "env", Summary: "Target hardware board ID", Doc: "PlatformIO board ID defining MCU, clock speed, RAM/Flash limits, and pin variants (e.g. `esp32dev`, `esp32-s3-devkitc-1`, `uno`).", ValueKind: "board"},
	{Key: "framework", Section: "env", Summary: "Embedded framework", Doc: "Firmware SDK framework (`arduino`, `espidf`, `stm32cube`, `zephyr`, `cmsis`, `mbed`, `baremetal`).", ValueKind: "framework"},
	{Key: "extends", Section: "env", Summary: "Inherit from another section", Doc: "Inherit options from one or more base sections (e.g. `env:base`).", ValueKind: "string"},

	// Build & compiler
	{Key: "build_flags", Section: "env", Summary: "Extra compiler/linker flags", Doc: "Preprocessor macros (`-D...`), include paths (`-I...`), and GCC/Clang optimization flags.", ValueKind: "flag"},
	{Key: "build_unflags", Section: "env", Summary: "Remove default compiler flags", Doc: "Flags to strip from PlatformIO's default build command.", ValueKind: "flag"},
	{Key: "build_type", Section: "env", Summary: "Build profile (release/debug/test)", Doc: "Controls optimization & debug symbols: `release` (default), `debug`, or `test`.", Values: []string{"release", "debug", "test"}, StrictEnum: true, ValueKind: "enum"},
	{Key: "build_src_filter", Section: "env", Summary: "Include/exclude source files", Doc: "Filter which files in `src/` are compiled (e.g. `+<*> -<legacy/>`).", ValueKind: "string"},
	{Key: "extra_scripts", Section: "env", Summary: "SCons pre/post build scripts", Doc: "Custom Python build hooks (`pre:script.py`, `post:script.py`).", ValueKind: "string"},

	// Libraries
	{Key: "lib_deps", Section: "env", Summary: "Project library dependencies", Doc: "Multi-line list of PlatformIO Registry libraries (`owner/Name`, `owner/Name@^1.0`) or Git URLs.", ValueKind: "lib"},
	{Key: "lib_ldf_mode", Section: "env", Summary: "Library Dependency Finder mode", Doc: "Controls how PlatformIO scans `#include` directives: `chain` (default), `chain+`, `deep`, `deep+`, or `off`.", Values: []string{"chain", "chain+", "deep", "deep+", "off"}, StrictEnum: true, ValueKind: "enum"},
	{Key: "lib_compat_mode", Section: "env", Summary: "Library compatibility strictness", Doc: "Controls framework/platform compatibility filtering: `soft` (default), `strict`, or `off`.", Values: []string{"soft", "strict", "off"}, StrictEnum: true, ValueKind: "enum"},
	{Key: "lib_ignore", Section: "env", Summary: "Libraries to skip during build", Doc: "List of library names excluded from dependency resolution.", ValueKind: "string"},
	{Key: "lib_extra_dirs", Section: "env", Summary: "Extra local library directories", Doc: "Additional folders containing local C/C++ libraries (prefer `lib_deps` with `symlink://` for portability).", ValueKind: "string"},

	// Upload & flashing
	{Key: "upload_port", Section: "env", Summary: "Serial / OTA upload port", Doc: "USB/serial port (e.g. `/dev/cu.usbserial-0001`), COM port, or IP address for flashing firmware.", ValueKind: "port"},
	{Key: "upload_speed", Section: "env", Summary: "Upload flashing baud rate", Doc: "Serial baud rate used while flashing firmware (e.g. `115200`, `460800`, `921600`).", ValueKind: "baud"},
	{Key: "upload_protocol", Section: "env", Summary: "Firmware flashing protocol", Doc: "Programmer/bootloader protocol (`esptool`, `esp-builtin`, `espota`, `stlink`, `cmsis-dap`, `jlink`, `picotool`, `arduino`, `dfu`).", Values: []string{"esptool", "esp-builtin", "espota", "stlink", "cmsis-dap", "jlink", "picotool", "arduino", "usbasp", "dfu"}, ValueKind: "enum"},
	{Key: "upload_flags", Section: "env", Summary: "Extra uploader tool flags", Doc: "Custom flags passed directly to `esptool`, `avrdude`, `openocd`, etc.", ValueKind: "string"},

	// Serial monitor
	{Key: "monitor_speed", Section: "env", Summary: "Serial monitor baud speed", Doc: "UART baud rate matching `Serial.begin(...)` in your firmware (e.g. `115200`, `9600`, `74880`).", ValueKind: "baud"},
	{Key: "monitor_port", Section: "env", Summary: "Serial monitor port", Doc: "Serial port opened by Serial Monitor (defaults to auto-detected port).", ValueKind: "port"},
	{Key: "monitor_filters", Section: "env", Summary: "Serial monitor output filters", Doc: "Log filters such as `esp32_exception_decoder`, `time`, `colorize`, `log2file`, `send_on_enter`.", Values: []string{"esp32_exception_decoder", "esp8266_exception_decoder", "time", "colorize", "log2file", "send_on_enter", "hexlify", "direct", "default"}, ValueKind: "enum"},
	{Key: "monitor_rts", Section: "env", Summary: "Initial RTS line state (0 or 1)", Doc: "Controls RTS modem line on serial connect (`0` or `1`).", Values: []string{"0", "1"}, StrictEnum: true, ValueKind: "enum"},
	{Key: "monitor_dtr", Section: "env", Summary: "Initial DTR line state (0 or 1)", Doc: "Controls DTR modem line on serial connect (`0` or `1`).", Values: []string{"0", "1"}, StrictEnum: true, ValueKind: "enum"},

	// Hardware debugging
	{Key: "debug_tool", Section: "env", Summary: "Hardware JTAG/SWD probe", Doc: "Debug adapter for `pio debug` (`esp-builtin`, `esp-prog`, `stlink`, `jlink`, `cmsis-dap`, `blackmagic`, `picoprobe`, `simavr`).", Values: []string{"esp-builtin", "esp-prog", "stlink", "jlink", "cmsis-dap", "blackmagic", "picoprobe", "simavr"}, ValueKind: "enum"},
	{Key: "debug_init_break", Section: "env", Summary: "Initial GDB breakpoint", Doc: "Breakpoint set when debugger starts (default: `tbreak setup` or `tbreak main`).", Values: []string{"tbreak setup", "tbreak loop", "tbreak main", "tbreak app_main"}, ValueKind: "enum"},
	{Key: "debug_speed", Section: "env", Summary: "SWD/JTAG clock speed (kHz)", Doc: "Adapter clock frequency in kHz (e.g. `5000`, `20000`).", ValueKind: "string"},
	{Key: "debug_build_flags", Section: "env", Summary: "Debug-only compiler flags", Doc: "Flags applied only during `pio debug` builds (default: `-Og -g2 -ggdb2`).", ValueKind: "flag"},

	// Unit testing
	{Key: "test_framework", Section: "env", Summary: "Unit testing framework", Doc: "Testing library used by `pio test`: `unity` (default), `googletest`, `doctest`, or `custom`.", Values: []string{"unity", "googletest", "doctest", "custom"}, StrictEnum: true, ValueKind: "enum"},
	{Key: "test_port", Section: "env", Summary: "Serial port for hardware tests", Doc: "Port used by `pio test` to communicate with the device.", ValueKind: "port"},
	{Key: "test_speed", Section: "env", Summary: "Baud speed for hardware tests", Doc: "Serial speed used by `pio test` transport.", ValueKind: "baud"},
	{Key: "test_build_src", Section: "env", Summary: "Compile src/ during tests", Doc: "Set `yes`/`true` to link `src/` files when running unit tests.", Values: []string{"true", "false", "yes", "no"}, StrictEnum: true, ValueKind: "enum"},
	{Key: "test_filter", Section: "env", Summary: "Test suite include filter", Doc: "Glob patterns selecting which `test/*` suites run by default.", ValueKind: "string"},
	{Key: "test_ignore", Section: "env", Summary: "Test suite exclude filter", Doc: "Glob patterns excluding `test/*` suites.", ValueKind: "string"},

	// Board overrides
	{Key: "board_build.mcu", Section: "env", Summary: "Override target MCU", Doc: "Override microcontroller identifier (e.g. `esp32s3`, `atmega328p`, `stm32f411ceu6`).", ValueKind: "string"},
	{Key: "board_build.f_cpu", Section: "env", Summary: "Override CPU frequency (Hz)", Doc: "CPU clock frequency in Hz (e.g. `240000000L`, `160000000L`, `16000000L`).", Values: []string{"240000000L", "160000000L", "80000000L", "16000000L"}, ValueKind: "enum"},
	{Key: "board_build.f_flash", Section: "env", Summary: "Override flash frequency (Hz)", Doc: "SPI flash frequency (e.g. `80000000L`, `40000000L`).", Values: []string{"80000000L", "40000000L"}, ValueKind: "enum"},
	{Key: "board_build.flash_mode", Section: "env", Summary: "SPI flash bus mode", Doc: "Flash interface mode (`qio`, `qout`, `dio`, `dout`, `opi`).", Values: []string{"qio", "qout", "dio", "dout", "opi"}, ValueKind: "enum"},
	{Key: "board_build.partitions", Section: "env", Summary: "ESP32 partition table CSV", Doc: "Flash partition table preset (`default.csv`, `huge_app.csv`, `min_spiffs.csv`, `no_ota.csv`, `default_8MB.csv`, `default_16MB.csv`) or custom CSV path.", Values: []string{"default.csv", "huge_app.csv", "min_spiffs.csv", "no_ota.csv", "default_8MB.csv", "default_16MB.csv"}, ValueKind: "enum"},
	{Key: "board_build.filesystem", Section: "env", Summary: "Flash filesystem driver", Doc: "Filesystem image format (`littlefs`, `spiffs`, `fatfs`).", Values: []string{"littlefs", "spiffs", "fatfs"}, StrictEnum: true, ValueKind: "enum"},
	{Key: "board_upload.flash_size", Section: "env", Summary: "Override flash size", Doc: "Flash chip capacity (`4MB`, `8MB`, `16MB`, `32MB`).", Values: []string{"4MB", "8MB", "16MB", "32MB"}, ValueKind: "enum"},
	{Key: "board_build.arduino.memory_type", Section: "env", Summary: "ESP32-S3 Flash/PSRAM mode", Doc: "Memory bus config for ESP32-S3 (`qio_opi`, `qio_qspi`, `opi_opi`, `opi_qspi`).", Values: []string{"qio_opi", "qio_qspi", "opi_opi", "opi_qspi"}, ValueKind: "enum"},
	{Key: "platform_packages", Section: "env", Summary: "Pin toolchain/framework versions", Doc: "Override specific PlatformIO tool or framework package versions.", ValueKind: "string"},
}

var commonBuildFlags = []struct {
	Flag string
	Doc  string
}{
	{"-DCORE_DEBUG_LEVEL=3", "ESP32 Arduino debug logs (0=None, 1=Err, 2=Warn, 3=Info, 4=Debug, 5=Verbose)"},
	{"-DLV_CONF_INCLUDE_SIMPLE", "Tell LVGL to include `lv_conf.h` directly from `-Iinclude`"},
	{"-Iinclude", "Add project `include/` directory to compiler search path"},
	{"-DBOARD_HAS_PSRAM", "Enable external SPI PSRAM support on ESP32 / ESP32-S3"},
	{"-DARDUINO_USB_CDC_ON_BOOT=1", "Route `Serial` to native USB CDC on ESP32-S3 / ESP32-C3"},
	{"-DARDUINO_USB_MODE=1", "Enable hardware USB-JTAG/CDC mode on ESP32-S3 / ESP32-C3"},
	{"-Os", "Optimize compiled firmware for minimal flash size"},
	{"-O2", "Optimize compiled firmware for execution speed"},
	{"-Wall", "Enable standard compiler warnings"},
}

var commonBaudStrs = []string{"9600", "19200", "38400", "57600", "74880", "115200", "230400", "460800", "921600", "1500000"}

var iniOptionByKey = func() map[string]iniOptionSpec {
	m := make(map[string]iniOptionSpec, len(iniOptions))
	for _, opt := range iniOptions {
		m[opt.Key] = opt
	}
	return m
}()

// IsPlatformIOINI reports whether path is a platformio.ini config file.
func IsPlatformIOINI(path string) bool {
	return strings.EqualFold(filepath.Base(path), "platformio.ini")
}

// CompletePlatformIOINI provides context-aware completions for sections, keys, and values.
func CompletePlatformIOINI(buf *editor.Buffer, offset int, ctx INIContext) (int, []editor.Completion) {
	pos := buf.Pos(offset)
	line := buf.Line(pos.Line)
	before := line
	if pos.Col < len(line) {
		before = line[:pos.Col]
	}

	section, sectionPlatform, sectionBoard, activeKey := scanINIContext(buf, pos.Line)
	trimmedBefore := strings.TrimSpace(before)

	// 1. Section header completion when line starts with '['
	if strings.HasPrefix(trimmedBefore, "[") && !strings.Contains(trimmedBefore, "]") {
		start := buf.Offset(editor.Pos{Line: pos.Line, Col: strings.IndexByte(before, '[')})
		return start, sectionCompletions(ctx)
	}

	// 2. Indented continuation line (multi-line values under lib_deps, build_flags, monitor_filters, etc.)
	if (strings.HasPrefix(before, " ") || strings.HasPrefix(before, "\t")) && activeKey != "" {
		tokenStart := valueTokenStart(before)
		start := buf.Offset(editor.Pos{Line: pos.Line, Col: tokenStart})
		return start, valueCompletions(activeKey, sectionPlatform, sectionBoard, ctx)
	}

	// 3. Value completion right after '='
	if eq := strings.IndexByte(before, '='); eq >= 0 {
		key := strings.TrimSpace(before[:eq])
		tokenStart := valueTokenStart(before[eq+1:]) + eq + 1
		start := buf.Offset(editor.Pos{Line: pos.Line, Col: tokenStart})
		return start, valueCompletions(key, sectionPlatform, sectionBoard, ctx)
	}

	// 4. Key completion at start of line
	keyStart := len(before) - len(strings.TrimLeft(before, " \t"))
	start := buf.Offset(editor.Pos{Line: pos.Line, Col: keyStart})
	return start, keyCompletions(section)
}

func sectionCompletions(ctx INIContext) []editor.Completion {
	out := []editor.Completion{
		{Label: "[platformio]", Detail: "Global project configuration", Kind: editor.CompletionModule, Documentation: "Defines global project settings like `default_envs`, `src_dir`, `include_dir`."},
		{Label: "[env]", Detail: "Shared base environment", Kind: editor.CompletionModule, Documentation: "Options defined in `[env]` are inherited by every `[env:*]` environment."},
	}
	boards := ctx.Boards
	if len(boards) == 0 {
		boards = pio.PopularBoards()
	}
	limit := min(len(boards), 16)
	for _, b := range boards[:limit] {
		sn, _ := editor.ParseSnippet(fmt.Sprintf("[env:%s]\nplatform = %s\nboard = %s\nframework = %s\nmonitor_speed = 115200\n$0", b.ID, b.Platform, b.ID, firstOr(b.Frameworks, "arduino")))
		out = append(out, editor.Completion{
			Label:         "[env:" + b.ID + "]",
			Detail:        b.Name,
			Kind:          editor.CompletionSnippet,
			Snippet:       sn,
			Documentation: fmt.Sprintf("Create full environment for **%s** (`%s`, %s).", b.Name, b.Platform, b.MCU),
		})
	}
	return out
}

func keyCompletions(section string) []editor.Completion {
	isGlobal := section == "platformio"
	var out []editor.Completion
	for _, opt := range iniOptions {
		if isGlobal && opt.Section != "platformio" {
			continue
		}
		if !isGlobal && opt.Section == "platformio" {
			continue
		}
		insert := opt.Key + " = "
		if opt.Key == "lib_deps" || opt.Key == "build_flags" {
			insert = opt.Key + " =\n    "
		}
		out = append(out, editor.Completion{
			Label:         opt.Key,
			Detail:        opt.Summary,
			Kind:          editor.CompletionField,
			Insert:        insert,
			Documentation: opt.Doc,
		})
	}
	slices.SortFunc(out, func(a, b editor.Completion) int {
		return strings.Compare(a.Label, b.Label)
	})
	return out
}

func valueCompletions(key, sectionPlatform, sectionBoard string, ctx INIContext) []editor.Completion {
	spec, ok := iniOptionByKey[key]
	if !ok {
		return nil
	}

	var out []editor.Completion
	switch spec.ValueKind {
	case "platform":
		plats := ctx.Platforms
		if len(plats) == 0 {
			plats = pio.PopularPlatforms()
		}
		for _, p := range plats {
			detail := p.Title
			if p.Installed {
				detail += " (installed)"
			}
			out = append(out, editor.Completion{
				Label:         p.Name,
				Detail:        detail,
				Kind:          editor.CompletionModule,
				Documentation: p.Description,
			})
		}
		out = append(out, editor.Completion{
			Label:         "native",
			Detail:        "Host desktop native platform",
			Kind:          editor.CompletionModule,
			Documentation: "Compile and run unit tests natively on macOS/Linux/Windows without hardware.",
		})

	case "board":
		boards := ctx.Boards
		if len(boards) == 0 {
			boards = pio.PopularBoards()
		}
		for _, b := range boards {
			if sectionPlatform != "" && !strings.EqualFold(b.Platform, sectionPlatform) {
				continue
			}
			out = append(out, editor.Completion{
				Label:         b.ID,
				Detail:        fmt.Sprintf("%s · %s", b.Name, b.MCU),
				Kind:          editor.CompletionConstant,
				Documentation: formatBoardHover(b),
			})
		}
		// If filtering by platform yielded nothing, offer all boards
		if len(out) == 0 {
			for _, b := range boards {
				out = append(out, editor.Completion{
					Label:         b.ID,
					Detail:        fmt.Sprintf("%s · %s", b.Name, b.Platform),
					Kind:          editor.CompletionConstant,
					Documentation: formatBoardHover(b),
				})
			}
		}

	case "framework":
		fws := []string{"arduino", "espidf", "stm32cube", "zephyr", "cmsis", "mbed", "baremetal"}
		if sectionBoard != "" {
			for _, b := range allBoards(ctx) {
				if strings.EqualFold(b.ID, sectionBoard) && len(b.Frameworks) > 0 {
					fws = b.Frameworks
					break
				}
			}
		}
		for _, fw := range fws {
			out = append(out, editor.Completion{
				Label:  fw,
				Detail: "framework",
				Kind:   editor.CompletionKeyword,
			})
		}

	case "baud":
		for _, spd := range commonBaudStrs {
			detail := "baud"
			if spd == "115200" {
				detail = "baud (recommended default)"
			} else if spd == "74880" {
				detail = "baud (ESP8266 boot log)"
			}
			out = append(out, editor.Completion{
				Label:  spd,
				Detail: detail,
				Kind:   editor.CompletionConstant,
			})
		}

	case "port":
		for _, p := range ctx.Ports {
			if p == "auto" {
				continue
			}
			out = append(out, editor.Completion{
				Label:  p,
				Detail: "detected serial port",
				Kind:   editor.CompletionConstant,
			})
		}

	case "lib":
		seen := map[string]bool{}
		for _, l := range append(append([]pio.LibraryInfo(nil), ctx.Libraries...), pio.PopularLibraries()...) {
			sp := l.Spec()
			if seen[sp] {
				continue
			}
			seen[sp] = true
			out = append(out, editor.Completion{
				Label:         sp,
				Detail:        l.Version,
				Kind:          editor.CompletionModule,
				Documentation: l.Description,
			})
		}

	case "flag":
		for _, f := range commonBuildFlags {
			out = append(out, editor.Completion{
				Label:         f.Flag,
				Detail:        "compiler flag",
				Kind:          editor.CompletionSnippet,
				Documentation: f.Doc,
			})
		}

	case "enum":
		for _, v := range spec.Values {
			out = append(out, editor.Completion{
				Label:  v,
				Detail: spec.Key,
				Kind:   editor.CompletionConstant,
			})
		}
	}
	return out
}

// HoverPlatformIOINI returns rich hover documentation for keys, boards, platforms, and sections.
func HoverPlatformIOINI(buf *editor.Buffer, offset int, ctx INIContext) (string, int, int, bool) {
	pos := buf.Pos(offset)
	line := buf.Line(pos.Line)
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
		return "", 0, 0, false
	}

	lineStartOff := buf.Offset(editor.Pos{Line: pos.Line, Col: 0})

	// Section header hover
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		sec := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
		doc := fmt.Sprintf("[%s]\nPlatformIO configuration section.", sec)
		if sec == "platformio" {
			doc = "[platformio]\nGlobal project settings (default_envs, src_dir, include_dir, lib_dir)."
		} else if sec == "env" {
			doc = "[env]\nShared base environment inherited by every [env:*] target."
		} else if strings.HasPrefix(sec, "env:") {
			doc = fmt.Sprintf("[%s]\nBuild & deployment target environment \"%s\".", sec, strings.TrimPrefix(sec, "env:"))
		}
		return doc, lineStartOff, lineStartOff + len(line), true
	}

	// Key = Value line
	if eq := strings.IndexByte(line, '='); eq >= 0 && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if pos.Col <= eq {
			if spec, ok := iniOptionByKey[key]; ok {
				doc := fmt.Sprintf("%s — %s\n\n%s", spec.Key, spec.Summary, spec.Doc)
				if len(spec.Values) > 0 {
					doc += "\n\nAllowed/common values: " + strings.Join(spec.Values, ", ")
				}
				return doc, lineStartOff, lineStartOff + eq, true
			}
		} else {
			// Value hover (board / platform details!)
			if key == "board" {
				for _, b := range allBoards(ctx) {
					if strings.EqualFold(b.ID, val) {
						return formatBoardHover(b), lineStartOff + eq + 1, lineStartOff + len(line), true
					}
				}
			}
			if key == "platform" {
				for _, p := range allPlatforms(ctx) {
					if strings.EqualFold(p.Name, val) {
						status := "Not installed"
						if p.Installed {
							status = "Installed " + p.Version
						}
						return fmt.Sprintf("%s (%s) · %s\n\n%s", p.Title, p.Name, status, p.Description), lineStartOff + eq + 1, lineStartOff + len(line), true
					}
				}
			}
		}
	}
	return "", 0, 0, false
}

// DefinitionPlatformIOINI resolves Cmd+Click / F12 on lib_deps entries or CSV/script paths.
func DefinitionPlatformIOINI(buf *editor.Buffer, offset int, ctx INIContext) (string, int, int, bool) {
	if ctx.ProjectDir == "" {
		return "", 0, 0, false
	}
	pos := buf.Pos(offset)
	line := buf.Line(pos.Line)
	trimmed := strings.TrimSpace(line)
	_, _, _, activeKey := scanINIContext(buf, pos.Line)

	val := trimmed
	if eq := strings.IndexByte(trimmed, '='); eq >= 0 {
		activeKey = strings.TrimSpace(trimmed[:eq])
		val = strings.TrimSpace(trimmed[eq+1:])
	}
	if val == "" {
		return "", 0, 0, false
	}

	// 1. Click a library in lib_deps -> open its library.json or main header inside .pio/libdeps
	if activeKey == "lib_deps" {
		base := val
		if idx := strings.IndexAny(base, "@^~<>="); idx >= 0 {
			base = strings.TrimSpace(base[:idx])
		}
		if _, after, ok := strings.Cut(base, "/"); ok {
			base = after
		}
		envDir := ctx.EnvName
		if envDir == "" {
			envDir = "*"
		}
		patterns := []string{
			filepath.Join(ctx.ProjectDir, ".pio", "libdeps", envDir, base, "library.json"),
			filepath.Join(ctx.ProjectDir, ".pio", "libdeps", "*", base, "library.json"),
			filepath.Join(ctx.ProjectDir, ".pio", "libdeps", "*", base, "src", "*.h"),
		}
		for _, pat := range patterns {
			if matches, _ := filepath.Glob(pat); len(matches) > 0 {
				return matches[0], 0, 0, true
			}
		}
	}

	// 2. Click a relative file path (e.g. extra_scripts = pre:tools.py or board_build.partitions = my_part.csv)
	cleanVal := strings.TrimPrefix(strings.TrimPrefix(val, "pre:"), "post:")
	candidate := filepath.Join(ctx.ProjectDir, cleanVal)
	if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
		return candidate, 0, 0, true
	}
	return "", 0, 0, false
}

// DiagnosePlatformIOINI performs LSP-grade validation of platformio.ini:
// required keys, duplicate sections/keys, unknown option typos with suggestions,
// enum validation, baud validation, and syntax checks.
func DiagnosePlatformIOINI(filePath, content string) []ext.Diagnostic {
	if !IsPlatformIOINI(filePath) {
		return nil
	}
	var diags []ext.Diagnostic
	lines := strings.Split(content, "\n")

	seenSections := map[string]int{}
	seenKeysInSection := map[string]int{}

	var curSection string
	var curSectionLine int
	hasPlatform := false
	hasBoard := false
	isNativePlatform := false
	hasExtends := false

	checkEnv := func() {
		if !strings.HasPrefix(curSection, "env:") || hasExtends {
			return
		}
		if !hasPlatform {
			diags = append(diags, ext.Diagnostic{
				File: filePath, Line: curSectionLine, Col: 0, EndLine: curSectionLine, EndCol: len(lines[curSectionLine]),
				Severity: ext.SeverityError, Source: "pio-ini-lsp",
				Message: fmt.Sprintf("[%s] is missing required 'platform =' option", curSection),
			})
		}
		if !hasBoard && !isNativePlatform {
			diags = append(diags, ext.Diagnostic{
				File: filePath, Line: curSectionLine, Col: 0, EndLine: curSectionLine, EndCol: len(lines[curSectionLine]),
				Severity: ext.SeverityError, Source: "pio-ini-lsp",
				Message: fmt.Sprintf("[%s] is missing required 'board =' option", curSection),
			})
		}
	}

	for i, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t") {
			continue
		}

		// Section header
		if strings.HasPrefix(trimmed, "[") {
			if !strings.HasSuffix(trimmed, "]") {
				diags = append(diags, ext.Diagnostic{
					File: filePath, Line: i, Col: 0, EndLine: i, EndCol: len(raw),
					Severity: ext.SeverityError, Source: "pio-ini-lsp",
					Message: "Unclosed section header — missing ']'",
				})
				continue
			}
			checkEnv()
			sec := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			if prev, dup := seenSections[sec]; dup {
				diags = append(diags, ext.Diagnostic{
					File: filePath, Line: i, Col: 0, EndLine: i, EndCol: len(raw),
					Severity: ext.SeverityError, Source: "pio-ini-lsp",
					Message: fmt.Sprintf("Duplicate section [%s] (first declared on line %d)", sec, prev+1),
				})
			}
			seenSections[sec] = i
			seenKeysInSection = map[string]int{}
			curSection = sec
			curSectionLine = i
			hasPlatform = false
			hasBoard = false
			isNativePlatform = false
			hasExtends = false
			continue
		}

		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			diags = append(diags, ext.Diagnostic{
				File: filePath, Line: i, Col: 0, EndLine: i, EndCol: len(raw),
				Severity: ext.SeverityError, Source: "pio-ini-lsp",
				Message: "Expected 'option = value' assignment",
			})
			continue
		}

		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		// Strip trailing inline comment
		if idx := strings.Index(val, " ;"); idx >= 0 {
			val = strings.TrimSpace(val[:idx])
		}
		if idx := strings.Index(val, " #"); idx >= 0 {
			val = strings.TrimSpace(val[:idx])
		}

		if prev, dup := seenKeysInSection[key]; dup {
			diags = append(diags, ext.Diagnostic{
				File: filePath, Line: i, Col: 0, EndLine: i, EndCol: len(key),
				Severity: ext.SeverityWarning, Source: "pio-ini-lsp",
				Message: fmt.Sprintf("Duplicate option '%s' (already set on line %d)", key, prev+1),
			})
		}
		seenKeysInSection[key] = i

		switch key {
		case "platform":
			hasPlatform = val != ""
			isNativePlatform = strings.EqualFold(val, "native")
		case "board":
			hasBoard = val != ""
		case "extends":
			hasExtends = val != ""
		case "monitor_speed", "upload_speed", "test_speed":
			if val != "" && !strings.HasPrefix(val, "${") {
				if n, err := strconv.Atoi(val); err != nil || n < 300 || n > 12000000 {
					diags = append(diags, ext.Diagnostic{
						File: filePath, Line: i, Col: strings.Index(raw, "=") + 1, EndLine: i, EndCol: len(raw),
						Severity: ext.SeverityWarning, Source: "pio-ini-lsp",
						Message: fmt.Sprintf("Invalid baud speed %q for %s (e.g. 115200)", val, key),
					})
				}
			}
		}

		// Validate known keys & enum values (skip custom_*, board_*, dynamic ${...} variables)
		if curSection == "platformio" || curSection == "env" || strings.HasPrefix(curSection, "env:") {
			spec, known := iniOptionByKey[key]
			if !known {
				if !strings.HasPrefix(key, "custom_") && !strings.HasPrefix(key, "board_") && !strings.HasPrefix(key, "debug_") {
					msg := fmt.Sprintf("Unknown PlatformIO option '%s'", key)
					if suggestion := closestINIKey(key); suggestion != "" {
						msg += fmt.Sprintf(" — did you mean '%s'?", suggestion)
					}
					diags = append(diags, ext.Diagnostic{
						File: filePath, Line: i, Col: 0, EndLine: i, EndCol: len(key),
						Severity: ext.SeverityWarning, Source: "pio-ini-lsp",
						Message: msg,
					})
				}
			} else if spec.StrictEnum && val != "" && !strings.HasPrefix(val, "${") {
				if !slices.Contains(spec.Values, strings.ToLower(val)) {
					diags = append(diags, ext.Diagnostic{
						File: filePath, Line: i, Col: strings.Index(raw, "=") + 1, EndLine: i, EndCol: len(raw),
						Severity: ext.SeverityWarning, Source: "pio-ini-lsp",
						Message: fmt.Sprintf("Unexpected value %q for %s (expected: %s)", val, key, strings.Join(spec.Values, ", ")),
					})
				}
			}
		}
	}
	checkEnv()
	return diags
}

func scanINIContext(buf *editor.Buffer, curLine int) (section, platform, board, activeKey string) {
	for i := 0; i <= curLine && i < buf.LineCount(); i++ {
		raw := buf.Line(i)
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			platform = ""
			board = ""
			activeKey = ""
			continue
		}
		if strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t") {
			continue
		}
		if k, v, ok := strings.Cut(trimmed, "="); ok {
			key := strings.TrimSpace(k)
			val := strings.TrimSpace(v)
			activeKey = key
			if i < curLine {
				switch key {
				case "platform":
					platform = val
				case "board":
					board = val
				}
			}
		}
	}
	return section, platform, board, activeKey
}

func valueTokenStart(s string) int {
	// Start after last comma or leading whitespace
	if comma := strings.LastIndexByte(s, ','); comma >= 0 {
		rest := s[comma+1:]
		return comma + 1 + (len(rest) - len(strings.TrimLeft(rest, " \t")))
	}
	return len(s) - len(strings.TrimLeft(s, " \t"))
}

func allBoards(ctx INIContext) []pio.BoardInfo {
	if len(ctx.Boards) > 0 {
		return ctx.Boards
	}
	return pio.PopularBoards()
}

func allPlatforms(ctx INIContext) []pio.PlatformInfo {
	if len(ctx.Platforms) > 0 {
		return ctx.Platforms
	}
	return pio.PopularPlatforms()
}

func formatBoardHover(b pio.BoardInfo) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s (%s)\n", b.Name, b.ID)
	fmt.Fprintf(&sb, "Platform: %s · MCU: %s", b.Platform, b.MCU)
	if b.FCPU > 0 {
		fmt.Fprintf(&sb, " · %d MHz", b.FCPU/1_000_000)
	}
	if b.RAM > 0 || b.ROM > 0 {
		fmt.Fprintf(&sb, "\nRAM: %d KB · Flash: %d KB", b.RAM/1024, b.ROM/1024)
	}
	if len(b.Frameworks) > 0 {
		fmt.Fprintf(&sb, "\nFrameworks: %s", strings.Join(b.Frameworks, ", "))
	}
	return sb.String()
}

func firstOr(list []string, fallback string) string {
	if len(list) > 0 {
		return list[0]
	}
	return fallback
}

func closestINIKey(input string) string {
	best := ""
	bestDist := 3 // only suggest close typos (edit distance <= 2)
	low := strings.ToLower(input)
	for _, opt := range iniOptions {
		d := levenshtein(low, strings.ToLower(opt.Key))
		if d < bestDist {
			bestDist = d
			best = opt.Key
		}
	}
	return best
}

func levenshtein(a, b string) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			cur[j] = min(prev[j]+1, min(cur[j-1]+1, prev[j-1]+cost))
		}
		copy(prev, cur)
	}
	return prev[len(b)]
}

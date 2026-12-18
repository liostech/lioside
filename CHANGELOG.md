# Changelog

All notable changes to **lioside** are documented in this file.
Release notes for each version section (`## [x.y.z]`) are automatically embedded into MyGo's signed auto-updater manifests.

## [0.1.3] - 2026-12-19

### Added
- Full onboard hardware support across all 29 catalog MCU boards: live onboard displays (`esp32cyd` 320×240 ILI9341 + XPT2046 resistive touchscreen, `m5stack-core` 320×240 ILI9341, `m5stack-cardputer` 240×135 ST7789, `badger2350` 296×128 E-Paper, `microbit` 5×5 LED matrix), clickable onboard buttons (`BOOT`, `KEY`, `A`/`B`/`C`/`D`/`UP`/`DN`), onboard RGB/NeoPixel/Flash LEDs, onboard speakers, CYD LDR, and onboard microSD CS routing (`esp32cyd`, `esp32cam`, `xiao-esp32s3-sense`, `m5stack-core`, `m5stack-cardputer`).
- Custom workspace board support via `board.json` or `.lioside/boards/*.json` (custom pins, SVG, and onboard peripherals).
- Lioslab Copilot-style atomic `sim_apply_circuit` MCP tool (switch board + add/update parts + wire all terminals in a single call) plus `press_board_button` and `touch_screen` simulator controls.

### Fixed
- Composited all 70 Lioslab `fixed` onboard part SVGs (LCD bezels, CYD RGB/LDR/BOOT/speaker/SD, Cardputer 56-key QWERTY keyboard, ESP32-CAM/XIAO Sense OV2640 lens, micro:bit matrix, and DevKit LEDs/buttons) directly onto their board SVGs, and cleaned unexpanded template/placeholder tags across 22 catalog parts.

## [0.1.2] - 2026-12-18

### Fixed
- Silenced Python `NotOpenSSLWarning` (`urllib3`/LibreSSL on macOS) across PlatformIO CLI invocations (`PYTHONWARNINGS=ignore`) and separated stdout/stderr parsing in `pio --version` so the PlatformIO modal and status bar always display a clean single-line version.
- Updated Arch Linux `PKGBUILD` and `.SRCINFO` with `aarch64` support and pinned SHA256 checksums.

## [0.1.1] - 2026-12-18

### Added
- Optional 1-click cross-platform `clangd` C/C++ language server installer (macOS, Linux x86_64, Windows) in **Settings → Tools & LSP**, Status Bar, and Command Palette (`⌘K`), plus custom binary path override and clean uninstall.
- Real-time pure-Go workspace file monitor (`CGO_ENABLED=0`) that automatically reflects external/AI edits across the File Manager tree, open clean editor tabs (preserving unsaved local edits), `platformio.ini`, and live `lioslab.json` 2D simulator diagrams.
- Arch Linux packaging (`packaging/arch/PKGBUILD`, `.SRCINFO`, `.desktop`, and USB udev rules) supporting `x86_64` and `aarch64` (contributed by `@mushonnip` in #1).

### Fixed
- Fixed async UI-thread race in MCP `sim_control` (`add_part`, `set_wire`, `add_wire`, etc.) that caused AI agents to receive false `unknown component type` errors even when components were added to the canvas.
- Added component type & pin alias normalization (`piezo` → `buzzer`, `board.GPIO4` → `board.IO4`, `buzzer1:pos` → `buzzer1.+`), non-overlapping auto-placement in `AddPart`, richer pin metadata in `sim_status`, and buzzer `ActiveHz` visual redraw tracking.

## [0.1.0] - 2026-12-18

### Added
- Native GPU-rendered desktop embedded IDE built in Go (`CGO_ENABLED=0`) with MyGo and embedded JetBrains Mono fonts for macOS, Linux, and Windows.
- Full PlatformIO Core integration: build, flash, Unity unit tests, GDB hardware debugging, Registry v3 library & board manager, `clangd` + `platformio.ini` LSP, native serial monitor (macOS/Linux termios + Windows Win32 COM), USB `VID:PID` hardware detection, and Linux 1-click USB udev permission setup.
- Lioslab 2D Hardware Simulator powered by [liostech/lioslab](https://github.com/liostech/lioslab) with a bundled native Rust LLVM `-O3` SoC library (`libliosim_native`, `mmap` zero-on-demand RAM optimization) and automatic `wazero` WASM fallback across 30 MCU boards (AVR, ESP32/C3/S3/C6/H2/P4, RP2040/RP2350, STM32, nRF52).
- Lioslab-style 2D circuit workbench with Dock / Split / Full layouts, floating selection popovers, rounded orthogonal movable wires, manual bends, part rotation, scroll/pinch zoom, dedicated Stop power-off button, OLED/TFT displays, DWARF breakpoints, time-travel rewind, and VCD logic analyzer export.
- Virtual Wi-Fi & Network bridge (open + WPA2-PSK 4-way handshake, DHCP, ARP, ICMP, DNS, real host TCP/UDP bridge, HTTP/UDP tester, and multi-port LAN TCP Port Forwarder `0.0.0.0:port -> board:port`).
- Virtual Bluetooth / BLE HCI controller with advertising inspection and Virtual Phone GATT Read/Write/Notify.
- Native cross-platform I2S Audio (`cpal` speaker for `max98357a` / `buzzer`, virtual mic for `inmp441` with Live Mic, Tone/Noise, or `.wav` clip), OV2640 Camera module (`0x30` SCCB + JPEG photo/pattern feed), and 16 MB FAT16 microSD card mountable directly from any local folder with two-way file sync.
- ACP v1 & LiteLLM AI Assistant panel with background auto-connect, live model/thinking/mode selectors, persisted YOLO auto-approve mode, embedded MCP tools, and native Markdown rendering.
- Built-in signed native auto-updater (`mygo/plugins/updater/native`) backed by GitHub Releases.

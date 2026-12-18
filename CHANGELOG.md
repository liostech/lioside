# Changelog

All notable changes to **lioside** are documented in this file.
Release notes for each version section (`## [x.y.z]`) are automatically embedded into MyGo's signed auto-updater manifests.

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

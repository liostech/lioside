# Changelog

All notable changes to **lioside** are documented in this file.
Release notes for each version section (`## [x.y.z]`) are automatically embedded into MyGo's signed auto-updater manifests.

## [0.1.0] - 2026-12-18

### Added
- Native pure-Go (`CGO_ENABLED=0`) GPU-accelerated desktop embedded IDE built with MyGo and JetBrains Mono.
- Full PlatformIO Core integration: build, upload, library & board manager, `clangd` + `platformio.ini` LSP, serial monitor, GDB debugger, and Unity test runner (hardware + headless simulator).
- Lioslab 2D WASM Hardware Simulator (`avr`, `esp32/s3/c3/c6`, `rp2040`, `stm32`, `nrf52`) with 60 FPS GPU paint-only canvas, Retina static layer caching, persistent `wazevo` disk JIT cache, interactive pin wiring, animations, OLED/TFT displays, and VCD logic analyzer export.
- Integrated ACP v1 & LiteLLM AI Assistant panel with embedded MCP tools, thinking-level selector, and native Markdown rendering.
- Linux 1-click USB serial/JTAG/DFU permission auto-fix (`99-lioside-udev.rules` + `pkexec`) and USB `VID:PID` hardware auto-detection.
- Built-in signed native auto-updater (`mygo/plugins/updater/native`) backed by GitHub Releases.

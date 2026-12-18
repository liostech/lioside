<p align="left">
  <img src="assets/icon.svg" width="52" height="52" alt="lioside logo">
</p>

# lioside

Desktop IDE for embedded firmware development written in Go (`CGO_ENABLED=0`) with [MyGo](https://mygo.run), [PlatformIO Core](https://platformio.org), and the [Lioslab](https://github.com/liostech/lioslab) MCU simulation engine.

- **Try the simulator online:** [lioslab.dev](https://lioslab.dev)
- **Simulator engine source:** [github.com/liostech/lioslab](https://github.com/liostech/lioslab)
- **Downloads:** [GitHub Releases](https://github.com/liostech/lioside/releases)
- **License:** [GNU AGPL-3.0](LICENSE) · **Security & Code Signing:** [SECURITY.md](SECURITY.md)

---

## Installation

### macOS

Recommended via Homebrew (automatically clears macOS quarantine flags):

```bash
brew install --cask liostech/tap/lioside
```

Or download the `.dmg` / `.zip` from [GitHub Releases](https://github.com/liostech/lioside/releases), drag `lioside.app` to `/Applications`, and run once before opening:

```bash
xattr -cr /Applications/lioside.app
```

### Linux

- **Arch Linux:** `cd packaging/arch && makepkg -si`
- **Other distros:** Download `lioside-*-linux-{amd64,arm64}.tar.gz` from [GitHub Releases](https://github.com/liostech/lioside/releases) and extract.

### Windows

Download `lioside-*-windows-amd64.zip` from [GitHub Releases](https://github.com/liostech/lioside/releases), extract, and run `lioside.exe`. *(If Windows SmartScreen prompts on unsigned preview builds, click **More info → Run anyway**.)*

---

## Overview

`lioside` compiles to a native GPU-rendered binary (Metal on macOS, Vulkan/OpenGL on Linux, D3D11 on Windows) with no Electron or WebView layer. It pairs a PlatformIO C/C++ workspace with a local 2D hardware simulator and an ACP-compatible AI assistant panel.

### Firmware & PlatformIO

- **Project workflow:** Create, build (`⌘B`), flash (`⌘U`), run Unity unit tests (`⌘T`), and debug over GDB/MI (`⌘⇧D`) with gutter breakpoints.
- **LSP & diagnostics:** `clangd` JSON-RPC client with a `compile_commands.json` sanitizer for cross-compiler flags, plus a built-in language server for `platformio.ini` (completions, hover docs, diagnostics).
- **Package management:** Search and install PlatformIO Registry v3 libraries and platforms, manage boards/environments, and auto-detect USB serial hardware by VID/PID.
- **Serial monitor:** Native termios I/O supporting custom baud rates (`74880`, `921600`, etc.), timestamps, hex view, RTS/DTR reset, and virtual UART routing from the simulator.
- **PlatformIO setup:** Uses an existing system/Devbox `pio` binary or installs an isolated managed PlatformIO Core on first launch.

### 2D Hardware Simulator ([Lioslab](https://github.com/liostech/lioslab))

The built-in simulator is powered by [Lioslab](https://github.com/liostech/lioslab). If you want to try the simulator directly in a browser before installing the desktop IDE, open **[lioslab.dev](https://lioslab.dev)**.

- **Native Rust + WASM execution:** Runs Lioslab's 5 MCU SoC families (AVR, ESP32/C3/S3/C6/H2/P4, RP2040/RP2350, STM32F1/F4, nRF52 across 30 boards) via a native Rust cdylib (`modules/liosim`) loaded over MyGo FFI (`purego`, `CGO_ENABLED=0`), falling back to `wazero` WASM when the native library is absent.
- **2D workbench:** Dock, Split, or Full layouts with scroll/pinch zoom, pan, component rotation (`R`), orthogonal rounded wire routing with draggable segments and manual bends, live voltage coloring, and `lioslab.json` persistence.
- **Peripherals & debugging:** LEDs, buttons, switches, potentiometers, resistors, motors, servos, steppers, SSD1306 I2C OLED, ST7789/ILI9341 SPI TFT, sensors, DWARF source breakpoints, CPU register inspector, time-travel rewind, and Logic Analyzer `.vcd` export.
- **Virtual Wi-Fi & LAN bridge:** Emulates open (`lioslab`) and WPA2-PSK (`lioslab-wpa`) networks with full 4-way EAPOL handshake, DHCP, ARP, ICMP, DNS, and real host TCP/UDP bridging. Includes a multi-port **LAN TCP Port Forwarder** (`0.0.0.0:<hostPort> → board:<boardPort>`) so browsers or phones on the same Wi-Fi network can open web servers and WebSockets running on the simulated board.
- **Virtual Bluetooth / BLE:** H4 HCI controller with advertising inspection, a virtual phone GATT client (service/characteristic discovery, Read, Write, Notify), and live HCI log.
- **I2S Audio, OV2640 Camera & Folder-Mounted SD Card:** Native `cpal` audio output for I2S speakers (`max98357a`) and PWM buzzers, I2S microphone input (`inmp441` via live mic, tone/noise, or `.wav` clip), OV2640 camera sensor (`0x30` SCCB + JPEG frame feed from local photos or SMPTE bars), and a 16 MB FAT16 SPI microSD card that mounts directly from any local folder with two-way file sync.

### AI Assistant (ACP v1 & LiteLLM)

- **ACP stdio agents:** Connects to local [Agent Client Protocol](https://agentclientprotocol.com) CLIs (**Antigravity**, **Claude Code**, **Codex**, or custom commands) automatically when opened, exposing live model, thinking level, and mode selectors.
- **Embedded MCP tools:** Exposes PlatformIO build/test, serial monitor, and simulator state tools to connected ACP agents over a local loopback MCP server.
- **Permission control:** Supports per-action prompts, read-only auto-approval, and a persisted **YOLO** mode toggle that auto-approves tool calls and requests bypass/auto mode from the agent.
- **LiteLLM / OpenAI-compatible gateway:** Optional direct HTTP streaming provider with `/v1/models` lookup and workspace context chips (`+ File`, `+ Problems`, `+ pio.ini`, `+ Serial`, `+ Sim`).

---

## Building from Source

Requires Go 1.24+ and [PlatformIO Core](https://platformio.org). Rust (`cargo`) is optional; when present, `devbox run build` also compiles `libliosim_native` for native-speed simulation.

### Using Devbox

```bash
devbox run dev     # run from source
devbox run build   # build Rust simulator cdylib (if cargo is installed) + bin/lioside
devbox run test    # run go test and go vet
```

### Without Devbox

```bash
# Optional: build native Rust simulator library
cargo build --release --manifest-path modules/liosim/rust/Cargo.toml

# Build and run lioside (pure Go, CGO_ENABLED=0)
CGO_ENABLED=0 go build -ldflags="-s -w" -o bin/lioside ./cmd/lioside
./bin/lioside /path/to/your-pio-project
```

### Packaging Releases

```bash
# macOS (.app, .zip, .dmg, auto-update .tar.gz + bundled libliosim_native.dylib)
./scripts/package-macos.sh arm64 v0.1.0 dist

# Linux (.tar.gz with desktop entry, udev rules + bundled libliosim_native.so)
./scripts/package-linux.sh amd64 v0.1.0 dist

# Arch Linux (PKGBUILD builds the Go binary + Rust simulator library from source)
cd packaging/arch && makepkg -si

# Windows (.zip with GUI lioside.exe + bundled liosim_native.dll)
pwsh ./scripts/package-windows.ps1 -Arch amd64 -Version v0.1.0 -DistDir dist
```

---

## Repository Layout

```text
cmd/lioside/          Entrypoint, window setup, GC tuning, and MCP bridge mode
cmd/update-tool/      Ed25519 manifest signer for MyGo auto-updates
assets/               Embedded SVG/PNG app icons and JetBrains Mono font family
modules/liosim/       Native Rust Lioslab SoC cdylib + MyGo FFI (purego) bindings
internal/
  acp/                ACP v1 JSON-RPC stdio client, loopback MCP server, LiteLLM gateway
  config/             Persistent app state (state.json) and keybindings
  debug/              PlatformIO GDB/MI session manager
  extensions/         Built-in extensions (platformio.ini linter, firmware stats)
  ide/                Desktop UI (explorer, editor, dock, simulator workbench, AI panel)
  lang/               C/C++/Arduino and platformio.ini lexers
  lsp/                clangd client and platformio.ini language server
  pio/                PlatformIO CLI wrapper, Registry v3 client, compileDB sanitizer, installer
  serial/             Pure-Go termios serial monitor and USB VID/PID hardware detector
  sim/                SoC ABI bridge (native Rust + wazero WASM), 2D bench, wire router, Wi-Fi/WPA2/BLE
pkg/ext/              Public Go extension API (commands, hooks, diagnostics, event bus)
scripts/              macOS and Linux release packaging scripts
packaging/arch/       Arch Linux PKGBUILD, desktop entry, and udev rules
```

---

## Default Keyboard Shortcuts

Shortcuts can be remapped in **Settings → Keybindings** (`⌘,`).

| Action | Shortcut |
| --- | --- |
| Command Palette | `⌘K` |
| Save File | `⌘S` |
| Build Firmware | `⌘B` |
| Upload / Flash | `⌘U` |
| Run Unit Tests | `⌘T` |
| Run / Toggle Simulator | `⌘⇧R` |
| Toggle AI Assistant | `⌘⇧A` |
| Toggle Bottom Panel | `⌘J` |
| Start / Stop Debugger | `⌘⇧D` |
| Toggle Sidebar | `⌘\` |
| Close Active Tab | `⌘W` |
| Settings | `⌘,` |

---

## Extensions (`pkg/ext`)

Implement `ext.Extension` and register it with `app.Registry.Register(...)`. See [`internal/extensions/ini_linter.go`](internal/extensions/ini_linter.go) and [`internal/extensions/firmware_stats.go`](internal/extensions/firmware_stats.go) for working examples.

---

## Credits & License

- **Simulator engine:** Built on [Lioslab](https://github.com/liostech/lioslab) — try the web simulator at **[lioslab.dev](https://lioslab.dev)**.
- **License:** `lioside` is licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)**. See [`LICENSE`](LICENSE) for full terms and [`NOTICE`](NOTICE) for third-party attributions (MyGo, JetBrains Mono, PlatformIO Core, wazero, and Lioslab).

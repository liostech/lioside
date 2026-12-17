<p align="left">
  <img src="assets/icon.svg" width="56" height="56" alt="lioside logo">
</p>

# lioside

A lightweight, GPU-accelerated native desktop IDE for embedded firmware development — built in pure Go (`CGO_ENABLED=0`) with [MyGo](https://mygo.run) and backed by [PlatformIO Core](https://platformio.org).

## Features

- **Native & Ultra-Lightweight** — Single pure-Go binary rendered directly on the GPU (Metal on macOS, D3D11 on Windows, Vulkan/OpenGL on Linux) with embedded **JetBrains Mono** fonts and zero Electron or WebView overhead.
- **Zed-Inspired Interface** — Compact integrated titlebar with board/env, serial port, and baud selectors; flush editor tabs; resizable sidebar & bottom dock; bottom-right toast notifications; hover tooltips; Command Palette (`⌘K`); persistent app state & Recent Projects.
- **Full File Manager** — Create files & folders, rename/move (with live open-tab & LSP tracking), duplicate, delete with confirmation, copy relative path, and reveal in Finder/file manager via header actions, hover controls, or right-click context menus.
- **Automated Project Provisioning** — Create projects for ESP32, ESP32-S3, RP2040/Pico, Arduino, STM32, Teensy, and nRF52 with a live 4-step pipeline: scaffold → `pio pkg install` → `compile_commands.json` + sanitizer → `clangd` LSP indexing.
- **Boards, Platforms, Libraries & Devices Hub** — Live search against the PlatformIO Registry v3 API, 1-click install/uninstall for libraries & platforms (with automatic `include/lv_conf.h` setup for LVGL), board/environment management, and connected USB/serial device inspection.
- **Pure-Go Serial Monitor, Upload, GDB Debug & Unit Tests** — Native termios serial I/O with arbitrary baud rates (including `74880` & `921600`) and hardware RTS/DTR reset; 1-click Build (`⌘B`), Upload (`⌘U`), PlatformIO Unit Test Runner (`⌘T`), and hardware GDB debugging (`⌘⇧D`) with clickable gutter breakpoints.
- **Language Intelligence & Diagnostics** — C/C++/Arduino (`.ino`) syntax highlighting + `clangd` JSON-RPC 2.0 LSP (`compile_commands.json` sanitizer eliminates cross-compiler GCC flag false positives), plus built-in `platformio.ini` syntax highlighting, autocomplete, hover docs, go-to-definition, and live diagnostics.
- **Seamless PlatformIO Onboarding** — Detects system, Devbox, or bundled sidecar PlatformIO Core installations, or installs an isolated managed PlatformIO Core in 1 click directly from the IDE.
- **Configurable Settings & Keybindings** — Customize editor font, font size, line height, tab size, UI scale, soft wrap, relative line numbers, and record custom keyboard shortcuts (`⌘,`).
- **Extensible Plugin API (`pkg/ext`)** — Register custom commands, sidebar panels, pre/post build & upload hooks, real-time diagnostic providers, and event bus subscribers.

## Architecture

```text
cmd/lioside/          Application entrypoint, icon export, & window setup
assets/               Embedded SVG/PNG icon & JetBrains Mono TTF font family
internal/
  config/             Persistent app state (state.json) & configurable keybindings
  debug/              PlatformIO GDB/MI debug session manager
  extensions/         Built-in extensions (platformio.ini linter, firmware stats)
  ide/                Zed-style GPU UI (titlebar, file explorer, editor, dock, dialogs)
  lang/               C/C++/Arduino & platformio.ini language definitions & lexer
  lsp/                clangd JSON-RPC 2.0 client, embedded fallback, & platformio.ini LSP
  pio/                PlatformIO CLI wrapper, Registry v3 client, compileDB sanitizer, test runner, installer
  serial/             Pure-Go termios serial monitor & port discovery (macOS/Linux/other)
pkg/ext/              Public extension SDK (commands, hooks, diagnostics, event bus)
```

## Development Setup (Nix + Devbox)

The toolchain (`go` + `platformio-core`) is defined in [`devbox.json`](devbox.json):

```bash
# Run lioside directly
devbox run dev

# Open a specific PlatformIO project directory
devbox run -- go run ./cmd/lioside /path/to/your-pio-project

# Build stripped native binary (CGO_ENABLED=0)
devbox run build
./bin/lioside

# Run tests & go vet
devbox run test
```

## Default Keyboard Shortcuts

All shortcuts can be customized in **Settings → Keybindings** (`⌘,`).

| Action | Default Shortcut |
| --- | --- |
| Command Palette | `⌘K` |
| Save File | `⌘S` |
| Build Firmware | `⌘B` |
| Upload / Flash | `⌘U` |
| Run PlatformIO Tests | `⌘T` |
| Toggle Serial Monitor | `⌘J` |
| Start / Stop Debugger | `⌘⇧D` |
| Toggle Sidebar | `⌘\` |
| Close Active Tab | `⌘W` |
| Settings | `⌘,` |

## Extending lioside (`pkg/ext`)

Implement `ext.Extension` and register it via `app.Registry.Register(...)`:

```go
type MyExtension struct{}

func (e *MyExtension) Manifest() ext.Manifest {
	return ext.Manifest{
		ID:          "my.custom-tool",
		Name:        "Custom Embedded Tool",
		Version:     "0.1.0",
		Description: "Adds custom commands, panels, or build hooks.",
	}
}

func (e *MyExtension) Activate(api *ext.API) error {
	api.RegisterCommand(ext.Command{
		ID:    "my.custom.ping",
		Title: "Ping Board",
		Run: func(ctx context.Context) error {
			api.Notify("Ping", "Active port: "+api.Host().ActivePort(), false)
			return nil
		},
	})
	api.Events().Subscribe(ext.EventBuildFinished, func(ev ext.Event) {
		// React to build completions
	})
	return nil
}

func (e *MyExtension) Deactivate() error { return nil }
```

See built-in examples in [`internal/extensions/ini_linter.go`](internal/extensions/ini_linter.go) and [`internal/extensions/firmware_stats.go`](internal/extensions/firmware_stats.go).

## License

`lioside` is licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)** — see [`LICENSE`](LICENSE) for full terms and [`NOTICE`](NOTICE) for third-party dependency & embedded asset attributions (including MyGo MIT, JetBrains Mono OFL-1.1, PlatformIO Apache-2.0, and sibling [Lioslab](https://github.com/liostech/lioslab) AGPL-3.0).

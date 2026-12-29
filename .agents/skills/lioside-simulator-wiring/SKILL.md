---
name: lioside-simulator-wiring
description: Authoritative wiring, ERC checking, and 3D Studio scene skill for Lioside's Lioslab 2D/3D Simulator. Use whenever adding, removing, or wiring electronic components (servo, LED, resistor, buzzer, button, potentiometer, OLED, TFT, sensors, motors), auditing wiring/firmware consistency (ERC), editing lioslab.json, or generating 3D robotics scenes (scene.tsx). Prevents part-type, pin-name, and 3D JSX API hallucinations.
---

# Lioside Lioslab 2D Simulator Wiring Skill

Follow this workflow whenever the user asks to add, modify, wire, or debug components in Lioside's 2D Simulator.

## Mandatory Anti-Hallucination Workflow

1. **Inspect current state first** — Call `sim_status` (or read `<ide_context>` when already attached) to check the active board ID, exact board pin names (e.g. `IO4` vs `D4` vs `GP4`), existing parts, and already-used pins.
2. **Never guess component types or pin names** — Call `sim_part_info(query="<part>")` before wiring any component whose exact pin names are not already listed in `<ide_context>`. Call `sim_part_info(query="")` to see all 115 supported canonical part types grouped by category.
3. **Apply parts + wires atomically** — ALWAYS prefer `sim_apply_circuit(board?, replace?, parts, wires)` over hand-editing `lioslab.json` or calling `add_part` without wiring. Include EVERY required signal, power (`3V3`/`5V`), and `GND` wire in the same call. `sim_apply_circuit` automatically runs ERC auto-fixes and returns any remaining electrical warnings.
4. **Sync firmware pins & run ERC audit** — Update `src/main.cpp` / `include/config.h` so GPIO numbers match the exact wired board pins, then call `sim_erc_check(autoFix=true, includeCode=true)` to verify zero electrical shorts, zero missing VCC/GND/series resistors, and zero firmware-vs-wiring or virtual Wi-Fi mismatches. Run `pio_build` to verify compilation when PlatformIO is available.
5. **3D Studio scenes (`scene.tsx`)** — Whenever creating or modifying a 3D robotics world, call `sim_scene3d(action="guide")` first to read the exact `lioslab/3d` JSX API and the active 2D bench part IDs, then apply via `sim_scene3d(action="apply", code=...)` (or `action="template"` with `obstacle`, `line-follower`, `robot-arm`, or `conveyor-cam`). Root element MUST be `<Arena ...>` imported from `"lioslab/3d"` (NEVER `<World>`), units are centimeters (cm, Y-up, `+X` forward, rotations in degrees), and hardware components (`<Rover left="..." right="...">`, `<HCSR04 bind="...">`, `<SG90 bind="...">`, `<LED bind="...">`, `<Camera bind="...">`) MUST bind to exact 2D `lioslab.json` part IDs. Never reference browser/network globals (`window`, `document`, `fetch`, `eval`).

## Terminal Syntax

All wires use `"<owner>.<pin>"`:
- Board pins: `"board.<PIN>"` using exact names from `sim_status` (e.g. `"board.IO4"`, `"board.GPIO4"`, `"board.D9"`, `"board.GP15"`, `"board.3V3"`, `"board.5V"`, `"board.GND"`).
- Component pins: `"<partId>.<pinName>"` (e.g. `"servo1.PWM"`, `"servo1.V+"`, `"servo1.GND"`).

## Exact Pinout Reference (Common Components)

| `type` | Exact Pin Names | Required Electrical Wiring |
|---|---|---|
| `servo` | `GND`, `V+`, `PWM` | `V+` -> `board.5V` (or `board.3V3`), `GND` -> `board.GND`, `PWM` -> free PWM GPIO (50Hz 0.5–2.5ms pulse; ESP32: `ESP32Servo` or LEDC 50Hz) |
| `led` | `A`, `K` | **Always use a series `resistor` (220–330Ω)**: `board.<GPIO>` -> `led1.A`, `led1.K` -> `resistor1.1`, `resistor1.2` -> `board.GND` |
| `rgb-led` | `R`, `G`, `B`, `K` | Each color anode through a 220Ω `resistor` to GPIO; `K` -> `board.GND` |
| `resistor` | `1`, `2` | Non-polarized; set `props: {"resistance": "220"}` |
| `buzzer` | `+`, `-` | `+` -> GPIO (`tone()` / LEDC PWM), `-` -> `board.GND` |
| `button` | `1a`, `1b`, `2a`, `2b` | `1a` -> GPIO (`pinMode(pin, INPUT_PULLUP)`), `2a` -> `board.GND` (`1a`=`1b`, `2a`=`2b` internally) |
| `slide-switch` | `1`, `C`, `2` | `C` -> GPIO, `1` -> `board.GND`, `2` -> `board.3V3` |
| `potentiometer` | `1`, `W`, `2` | `1` -> `board.GND`, `W` -> ADC GPIO, `2` -> `board.3V3` / `board.5V` |
| `motor` | `+`, `-` | `+` -> PWM GPIO (or H-bridge `OUT1`), `-` -> `board.GND` (or `OUT2`) |
| `ws2812` | `DIN`, `DOUT`, `VDD`, `GND` | `DIN` -> GPIO, `VDD` -> `board.5V`, `GND` -> `board.GND` |
| `ssd1306` / `sh1106` | `VCC`, `GND`, `SCL`, `SDA` | `VCC` -> `board.3V3`, `GND` -> `board.GND`, `SCL`/`SDA` -> board I2C pins (addr `0x3C`) |
| `ili9341-touch` | `VCC`, `GND`, `CS`, `DC`, `MOSI`, `SCK`, `LED`, `T_CLK`, `T_CS`, `T_DIN`, `T_DO`, `T_IRQ` | Wire SPI bus + `CS`/`DC`/`LED` + XPT2046 touch pins |
| `hc-sr04` | `VCC`, `GND`, `TRIG`, `ECHO` | `VCC` -> `board.5V`, `GND` -> `board.GND`, `TRIG`/`ECHO` -> 2 free GPIOs |
| `dht22` / `dht11` | `VCC`, `DATA`, `GND` | `VCC` -> `board.3V3`, `DATA` -> GPIO, `GND` -> `board.GND` |
| `bme280` | `VCC`, `GND`, `SCL`, `SDA` | `VCC` -> `board.3V3`, `GND` -> `board.GND`, `SCL`/`SDA` -> board I2C pins (`0x76`) |
| `max98357a` | `VIN`, `GND`, `BCLK`, `LRC`, `DIN` | I2S audio amp: `VIN` -> `board.5V`/`3V3`, `GND` -> `board.GND`, `BCLK`/`LRC`/`DIN` -> 3 GPIOs |
| `inmp441` | `VDD`, `GND`, `SCK`, `WS`, `SD` | I2S mic: `VDD` -> `board.3V3`, `GND` -> `board.GND`, `SCK`/`WS`/`SD` -> 3 GPIOs |
| `sdcard` | `VCC`, `GND`, `CS`, `SCK`, `MOSI`, `MISO` | SPI microSD: `VCC` -> `board.3V3`, `GND` -> `board.GND`, `CS`/`SCK`/`MOSI`/`MISO` -> SPI pins |

## Boards with Built-in Onboard Hardware (Do NOT Add Duplicate External Parts)

- **`esp32cyd`** (ESP32 Cheap Yellow Display 2.8"): Built-in ILI9341 320x240 TFT (SPI `MOSI=13, MISO=12, SCK=14, CS=15, DC=2, BL=21`), XPT2046 resistive touch (`CLK=25, CS=33, DIN=32, DO=39, IRQ=36`), active-low RGB LED (`R=4, G=16, B=17`), LDR (`GPIO34`), speaker (`GPIO26`), microSD (`CS=5`).
- **`esp32s3cyd`** (LCDWIKI 2.8" ESP32-S3 Display `ES3C28P` / `ES3N28P`): Built-in ILI9341V 320x240 TFT (SPI `MOSI=11, MISO=13, SCK=12, CS=10, DC=46, BL=45`), FT6336G capacitive touch (I2C `0x38`, `SDA=16, SCL=15, INT=17, RST=18`), WS2812 RGB LED (`GPIO42`), ES8311 I2S audio (`AUDIO_EN=1, MCK=4, SCK=5, DI=6, LRC=7, DO=8`), microSD (`CLK=38, D0=39, CMD=40, D1=41, D3/CS=47, D2=48`), battery ADC (`GPIO9`), BOOT (`GPIO0`).
- **`m5stack-core`**: Built-in ILI9341 TFT (`CS=14, DC=27, RST=33, BL=32`), 3 buttons (`A=39, B=38, C=37`), speaker (`GPIO25`), microSD (`CS=4`).
- **`m5stack-cardputer`**: Built-in ST7789 240x135 TFT (`CS=37, DC=34, RST=33, BL=38`), speaker, microSD.
- **`esp32cam`**: Built-in OV2640 camera, flash LED (`GPIO4`), status LED (`GPIO33`), microSD.
- **`microbit`**: Built-in 5x5 LED matrix, Buttons A & B, speaker.

## Example: Adding a Servo on ESP32-S3

```json
{
  "parts": [
    { "id": "servo1", "type": "servo" }
  ],
  "wires": [
    { "from": "board.5V", "to": "servo1.V+", "color": "#ef4444" },
    { "from": "board.GND", "to": "servo1.GND", "color": "#1f2937" },
    { "from": "board.IO4", "to": "servo1.PWM", "color": "#f59e0b" }
  ]
}
```

Then configure firmware to drive GPIO 4 with a 50Hz PWM servo signal (or `ESP32Servo` / `ledcSetup` / `ledcAttach`), and run `pio_build`.

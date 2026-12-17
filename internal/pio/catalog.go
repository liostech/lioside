package pio

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BoardInfo describes an embedded hardware board target.
type BoardInfo struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Platform   string   `json:"platform"`
	MCU        string   `json:"mcu"`
	FCPU       int64    `json:"fcpu"`
	RAM        int64    `json:"ram"`
	ROM        int64    `json:"rom"`
	Frameworks []string `json:"frameworks"`
	Vendor     string   `json:"vendor"`
	URL        string   `json:"url"`
}

// PlatformInfo describes a PlatformIO development platform (e.g., espressif32, atmelavr).
type PlatformInfo struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Frameworks  []string `json:"frameworks"`
	Installed   bool     `json:"installed"`
}

// LibraryInfo describes an embedded C/C++ library from PlatformIO Registry or local project.
type LibraryInfo struct {
	ID          int      `json:"id"`
	Name        string   `json:"name"`
	Owner       string   `json:"owner"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Stars       int      `json:"stars"`
	Frameworks  []string `json:"frameworks"`
	Platforms   []string `json:"platforms"`
	Installed   bool     `json:"installed"`
}

// DeviceInfo describes a connected serial/USB embedded hardware device.
type DeviceInfo struct {
	Port        string `json:"port"`
	Description string `json:"description"`
	HWID        string `json:"hwid"`
}

// Spec returns the owner/name identifier for platformio.ini lib_deps.
func (l LibraryInfo) Spec() string {
	if l.Owner != "" {
		return l.Owner + "/" + l.Name
	}
	return l.Name
}

// PopularBoards returns a curated instant-access embedded board catalog.
func PopularBoards() []BoardInfo {
	return []BoardInfo{
		{ID: "esp32dev", Name: "Espressif ESP32 Dev Module", Platform: "espressif32", MCU: "ESP32", FCPU: 240000000, RAM: 327680, ROM: 4194304, Frameworks: []string{"arduino", "espidf"}, Vendor: "Espressif"},
		{ID: "esp32-s3-devkitc-1", Name: "Espressif ESP32-S3-DevKitC-1", Platform: "espressif32", MCU: "ESP32S3", FCPU: 240000000, RAM: 327680, ROM: 8388608, Frameworks: []string{"arduino", "espidf"}, Vendor: "Espressif"},
		{ID: "esp32-c3-devkitm-1", Name: "Espressif ESP32-C3-DevKitM-1", Platform: "espressif32", MCU: "ESP32C3", FCPU: 160000000, RAM: 327680, ROM: 4194304, Frameworks: []string{"arduino", "espidf"}, Vendor: "Espressif"},
		{ID: "seeed_xiao_esp32c3", Name: "Seeed Studio XIAO ESP32C3", Platform: "espressif32", MCU: "ESP32C3", FCPU: 160000000, RAM: 327680, ROM: 4194304, Frameworks: []string{"arduino", "espidf"}, Vendor: "Seeed"},
		{ID: "nodemcuv2", Name: "NodeMCU 1.0 (ESP-12E)", Platform: "espressif8266", MCU: "ESP8266", FCPU: 80000000, RAM: 81920, ROM: 4194304, Frameworks: []string{"arduino"}, Vendor: "ESP8266"},
		{ID: "d1_mini", Name: "WEMOS D1 mini", Platform: "espressif8266", MCU: "ESP8266", FCPU: 80000000, RAM: 81920, ROM: 4194304, Frameworks: []string{"arduino"}, Vendor: "WEMOS"},
		{ID: "uno", Name: "Arduino Uno", Platform: "atmelavr", MCU: "ATMEGA328P", FCPU: 16000000, RAM: 2048, ROM: 32256, Frameworks: []string{"arduino"}, Vendor: "Arduino"},
		{ID: "nanoatmega328", Name: "Arduino Nano ATmega328", Platform: "atmelavr", MCU: "ATMEGA328P", FCPU: 16000000, RAM: 2048, ROM: 30720, Frameworks: []string{"arduino"}, Vendor: "Arduino"},
		{ID: "megaatmega2560", Name: "Arduino Mega 2560", Platform: "atmelavr", MCU: "ATMEGA2560", FCPU: 16000000, RAM: 8192, ROM: 253952, Frameworks: []string{"arduino"}, Vendor: "Arduino"},
		{ID: "pico", Name: "Raspberry Pi Pico (RP2040)", Platform: "raspberrypi", MCU: "RP2040", FCPU: 133000000, RAM: 270336, ROM: 2097152, Frameworks: []string{"arduino", "baremetal"}, Vendor: "Raspberry Pi"},
		{ID: "blackpill_f411ce", Name: "WeAct Studio BlackPill V2.0 (STM32F411CE)", Platform: "ststm32", MCU: "STM32F411CEU6", FCPU: 100000000, RAM: 131072, ROM: 524288, Frameworks: []string{"arduino", "cmsis", "stm32cube", "zephyr"}, Vendor: "ST"},
		{ID: "nucleo_f401re", Name: "ST Nucleo F401RE", Platform: "ststm32", MCU: "STM32F401RET6", FCPU: 84000000, RAM: 98304, ROM: 524288, Frameworks: []string{"arduino", "cmsis", "mbed", "stm32cube", "zephyr"}, Vendor: "ST"},
		{ID: "teensy41", Name: "Teensy 4.1", Platform: "teensy", MCU: "IMXRT1062", FCPU: 600000000, RAM: 524288, ROM: 8126464, Frameworks: []string{"arduino", "zephyr"}, Vendor: "PJRC"},
		{ID: "adafruit_feather_nrf52840", Name: "Adafruit Feather nRF52840 Express", Platform: "nordicnrf52", MCU: "NRF52840", FCPU: 64000000, RAM: 248832, ROM: 815104, Frameworks: []string{"arduino", "zephyr"}, Vendor: "Adafruit"},
	}
}

// PopularPlatforms returns commonly used embedded platforms.
func PopularPlatforms() []PlatformInfo {
	return []PlatformInfo{
		{Name: "espressif32", Title: "Espressif 32", Description: "ESP32, ESP32-S2/S3, ESP32-C3/C6 Wi-Fi & BLE SoCs", Frameworks: []string{"arduino", "espidf"}},
		{Name: "espressif8266", Title: "Espressif 8266", Description: "ESP8266 low-cost Wi-Fi SoCs", Frameworks: []string{"arduino"}},
		{Name: "atmelavr", Title: "Atmel AVR", Description: "Arduino Uno, Nano, Mega, ATmega & ATtiny MCUs", Frameworks: []string{"arduino"}},
		{Name: "ststm32", Title: "ST STM32", Description: "ARM Cortex-M STM32F0/F1/F4/H7/G4/L4 family", Frameworks: []string{"arduino", "stm32cube", "zephyr", "cmsis"}},
		{Name: "raspberrypi", Title: "Raspberry Pi RP2040", Description: "Dual-core ARM Cortex-M0+ Pico & RP2040 boards", Frameworks: []string{"arduino", "baremetal"}},
		{Name: "teensy", Title: "Teensy", Description: "PJRC Teensy 3.x / 4.x high-performance ARM boards", Frameworks: []string{"arduino", "zephyr"}},
		{Name: "nordicnrf52", Title: "Nordic nRF52", Description: "BLE 5.0 / Thread / Zigbee ultra-low-power SoCs", Frameworks: []string{"arduino", "zephyr"}},
	}
}

// PopularLibraries returns frequently used embedded libraries.
func PopularLibraries() []LibraryInfo {
	return []LibraryInfo{
		{Name: "ArduinoJson", Owner: "bblanchon", Version: "7.x", Description: "Efficient JSON library for embedded C++", Frameworks: []string{"arduino", "espidf"}},
		{Name: "PubSubClient", Owner: "knolleary", Version: "2.8", Description: "Lightweight MQTT client for Arduino & ESP32", Frameworks: []string{"arduino"}},
		{Name: "Adafruit NeoPixel", Owner: "adafruit", Version: "1.12", Description: "WS2812/SK6812 addressable RGB LED driver", Frameworks: []string{"arduino"}},
		{Name: "FastLED", Owner: "fastled", Version: "3.9", Description: "High-performance LED animation engine", Frameworks: []string{"arduino"}},
		{Name: "U8g2", Owner: "olikraus", Version: "2.35", Description: "Monochrome OLED/LCD graphics library (SSD1306/SH1106)", Frameworks: []string{"arduino"}},
		{Name: "DHT sensor library", Owner: "adafruit", Version: "1.4", Description: "DHT11/DHT22 temperature & humidity sensors", Frameworks: []string{"arduino"}},
		{Name: "lvgl", Owner: "lvgl", Version: "9.2", Description: "Light and Versatile Embedded Graphics Library", Frameworks: []string{"arduino", "espidf", "zephyr"}},
		{Name: "ESPAsyncWebServer", Owner: "mathieucarbou", Version: "3.x", Description: "Async HTTP and WebSocket server for ESP32/ESP8266", Frameworks: []string{"arduino"}},
	}
}

// InferPlatformForBoard maps a board ID to its PlatformIO platform name.
func InferPlatformForBoard(boardID string) string {
	low := strings.ToLower(boardID)
	for _, b := range PopularBoards() {
		if strings.EqualFold(b.ID, low) {
			return b.Platform
		}
	}
	switch {
	case strings.Contains(low, "esp32"):
		return "espressif32"
	case strings.Contains(low, "esp8266") || strings.Contains(low, "nodemcu") || strings.Contains(low, "d1_mini"):
		return "espressif8266"
	case strings.Contains(low, "pico") || strings.Contains(low, "rp2040"):
		return "raspberrypi"
	case strings.Contains(low, "stm32") || strings.Contains(low, "nucleo") || strings.Contains(low, "blackpill") || strings.Contains(low, "bluepill"):
		return "ststm32"
	case strings.Contains(low, "teensy"):
		return "teensy"
	case strings.Contains(low, "nrf52"):
		return "nordicnrf52"
	default:
		return "atmelavr"
	}
}

// SearchBoards queries PlatformIO CLI for boards matching query, merging with the popular catalog.
func (c *Client) SearchBoards(ctx context.Context, query string) ([]BoardInfo, error) {
	if !c.Available() {
		return filterBoards(PopularBoards(), query), nil
	}
	args := []string{"boards", "--json-output"}
	if q := strings.TrimSpace(query); q != "" {
		args = append(args, q)
	}
	var boards []BoardInfo
	if err := c.RunJSON(ctx, "", args, &boards); err != nil {
		return filterBoards(PopularBoards(), query), err
	}
	if len(boards) == 0 {
		return filterBoards(PopularBoards(), query), nil
	}
	if len(boards) > 120 {
		boards = boards[:120]
	}
	return boards, nil
}

func filterBoards(list []BoardInfo, query string) []BoardInfo {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return list
	}
	var out []BoardInfo
	for _, b := range list {
		if strings.Contains(strings.ToLower(b.ID+" "+b.Name+" "+b.MCU+" "+b.Platform+" "+b.Vendor), q) {
			out = append(out, b)
		}
	}
	return out
}

// ListPlatforms scans installed PlatformIO platforms directly from ~/.platformio/platforms
// (instant, zero Python startup) and merges them with the popular platforms catalog.
func (c *Client) ListPlatforms(ctx context.Context) ([]PlatformInfo, error) {
	installedMap := map[string]PlatformInfo{}

	home, _ := os.UserHomeDir()
	platDir := filepath.Join(home, ".platformio", "platforms")
	if entries, err := os.ReadDir(platDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			manifestPath := filepath.Join(platDir, e.Name(), "platform.json")
			raw, err := os.ReadFile(manifestPath)
			if err != nil {
				continue
			}
			var pm struct {
				Name        string `json:"name"`
				Title       string `json:"title"`
				Version     string `json:"version"`
				Description string `json:"description"`
			}
			if err := json.Unmarshal(raw, &pm); err == nil && pm.Name != "" {
				installedMap[pm.Name] = PlatformInfo{
					Name:        pm.Name,
					Title:       pm.Title,
					Version:     pm.Version,
					Description: pm.Description,
					Installed:   true,
				}
			}
		}
	}

	seen := map[string]bool{}
	var out []PlatformInfo
	for _, p := range installedMap {
		seen[p.Name] = true
		out = append(out, p)
	}
	for _, pop := range PopularPlatforms() {
		if !seen[pop.Name] {
			out = append(out, pop)
		}
	}
	return out, nil
}

// InstallPlatform installs a PlatformIO platform globally (e.g. espressif32).
func (c *Client) InstallPlatform(ctx context.Context, name string, onLine func(string)) (string, error) {
	return c.RunStreaming(ctx, "", []string{"pkg", "install", "-g", "-p", name}, onLine)
}

// UninstallPlatform removes a global PlatformIO platform.
func (c *Client) UninstallPlatform(ctx context.Context, name string, onLine func(string)) (string, error) {
	return c.RunStreaming(ctx, "", []string{"pkg", "uninstall", "-g", "-p", name}, onLine)
}

// SearchLibraries queries the official PlatformIO Registry REST API v3 directly in Go
// (fast ~100ms search across all 15,000+ embedded libraries), falling back to PopularLibraries offline.
func (c *Client) SearchLibraries(ctx context.Context, query string) ([]LibraryInfo, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return PopularLibraries(), nil
	}

	endpoint := "https://api.registry.platformio.org/v3/search?limit=25&query=" + url.QueryEscape("type:library "+q)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return filterLibraries(PopularLibraries(), q), err
	}
	req.Header.Set("User-Agent", "lioside/1.0")

	httpClient := &http.Client{Timeout: 10 * time.Second}
	res, err := httpClient.Do(req)
	if err != nil {
		return filterLibraries(PopularLibraries(), q), err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return filterLibraries(PopularLibraries(), q), fmt.Errorf("registry returned HTTP %d", res.StatusCode)
	}

	var resp struct {
		Total int `json:"total"`
		Items []struct {
			ID          int    `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
			StarsCount  int    `json:"stars_count"`
			Owner       struct {
				Username string `json:"username"`
			} `json:"owner"`
			Version struct {
				Name string `json:"name"`
			} `json:"version"`
		} `json:"items"`
	}
	if err := json.NewDecoder(res.Body).Decode(&resp); err != nil {
		return filterLibraries(PopularLibraries(), q), err
	}
	out := make([]LibraryInfo, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, LibraryInfo{
			ID:          it.ID,
			Name:        it.Name,
			Owner:       it.Owner.Username,
			Version:     it.Version.Name,
			Description: it.Description,
			Stars:       it.StarsCount,
		})
	}
	return out, nil
}

func filterLibraries(list []LibraryInfo, query string) []LibraryInfo {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return list
	}
	var out []LibraryInfo
	for _, l := range list {
		if strings.Contains(strings.ToLower(l.Name+" "+l.Owner+" "+l.Description), q) {
			out = append(out, l)
		}
	}
	return out
}

// InstallLibrary installs a library into the active project (or globally if dir == "").
func (c *Client) InstallLibrary(ctx context.Context, dir, env, libSpec string, onLine func(string)) (string, error) {
	args := []string{"pkg", "install", "-l", libSpec}
	if dir == "" {
		args = []string{"pkg", "install", "-g", "-l", libSpec}
	} else if env != "" {
		args = append(args, "-e", env)
	}
	return c.RunStreaming(ctx, dir, args, onLine)
}

// UninstallLibrary removes a library from the active project.
func (c *Client) UninstallLibrary(ctx context.Context, dir, env, libSpec string, onLine func(string)) (string, error) {
	args := []string{"pkg", "uninstall", "-l", libSpec}
	if dir == "" {
		args = []string{"pkg", "uninstall", "-g", "-l", libSpec}
	} else if env != "" {
		args = append(args, "-e", env)
	}
	return c.RunStreaming(ctx, dir, args, onLine)
}

// ListDevices queries PlatformIO CLI for connected serial/USB devices.
func (c *Client) ListDevices(ctx context.Context) ([]DeviceInfo, error) {
	if !c.Available() {
		return nil, fmt.Errorf("PlatformIO CLI not found")
	}
	var devs []DeviceInfo
	if err := c.RunJSON(ctx, "", []string{"device", "list", "--json-output"}, &devs); err != nil {
		return nil, err
	}
	return devs, nil
}

package lsp

import (
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui/editor"
	"github.com/liostech/lioside/pkg/ext"
)

type embeddedSymbol struct {
	Label   string
	Detail  string
	Doc     string
	Kind    editor.CompletionKind
	Snippet string
}

var embeddedSymbols = []embeddedSymbol{
	{Label: "setup", Detail: "void setup()", Doc: "Arduino initialization routine run once after reset.", Kind: editor.CompletionSnippet, Snippet: "void setup() {\n\t$0\n}"},
	{Label: "loop", Detail: "void loop()", Doc: "Arduino main loop executed continuously.", Kind: editor.CompletionSnippet, Snippet: "void loop() {\n\t$0\n}"},
	{Label: "Serial.begin", Detail: "void Serial.begin(unsigned long baud)", Doc: "Initializes UART serial communication at the specified baud rate.", Kind: editor.CompletionMethod, Snippet: "Serial.begin(${1:115200});$0"},
	{Label: "Serial.println", Detail: "size_t Serial.println(val)", Doc: "Prints data to serial port followed by CRLF.", Kind: editor.CompletionMethod, Snippet: "Serial.println(${1:\"hello\"});$0"},
	{Label: "Serial.print", Detail: "size_t Serial.print(val)", Doc: "Prints formatted data to serial port without newline.", Kind: editor.CompletionMethod},
	{Label: "Serial.available", Detail: "int Serial.available()", Doc: "Returns the number of bytes available in the serial receive buffer.", Kind: editor.CompletionMethod},
	{Label: "Serial.readStringUntil", Detail: "String Serial.readStringUntil(char terminator)", Doc: "Reads characters from serial buffer until terminator.", Kind: editor.CompletionMethod},
	{Label: "pinMode", Detail: "void pinMode(uint8_t pin, uint8_t mode)", Doc: "Configures a GPIO pin as INPUT, INPUT_PULLUP, or OUTPUT.", Kind: editor.CompletionFunction, Snippet: "pinMode(${1:LED_BUILTIN}, ${2:OUTPUT});$0"},
	{Label: "digitalWrite", Detail: "void digitalWrite(uint8_t pin, uint8_t val)", Doc: "Writes HIGH or LOW to a digital output pin.", Kind: editor.CompletionFunction, Snippet: "digitalWrite(${1:LED_BUILTIN}, ${2:HIGH});$0"},
	{Label: "digitalRead", Detail: "int digitalRead(uint8_t pin)", Doc: "Reads the logic level (HIGH/LOW) from a digital pin.", Kind: editor.CompletionFunction},
	{Label: "analogRead", Detail: "int analogRead(uint8_t pin)", Doc: "Samples the ADC value on the specified analog input pin.", Kind: editor.CompletionFunction},
	{Label: "analogWrite", Detail: "void analogWrite(uint8_t pin, int value)", Doc: "Outputs a PWM duty cycle on the specified pin.", Kind: editor.CompletionFunction},
	{Label: "delay", Detail: "void delay(unsigned long ms)", Doc: "Pauses execution for ms milliseconds.", Kind: editor.CompletionFunction, Snippet: "delay(${1:500});$0"},
	{Label: "delayMicroseconds", Detail: "void delayMicroseconds(unsigned int us)", Doc: "Busy-waits for us microseconds.", Kind: editor.CompletionFunction},
	{Label: "millis", Detail: "unsigned long millis()", Doc: "Returns milliseconds elapsed since MCU boot.", Kind: editor.CompletionFunction},
	{Label: "micros", Detail: "unsigned long micros()", Doc: "Returns microseconds elapsed since MCU boot.", Kind: editor.CompletionFunction},
	{Label: "LED_BUILTIN", Detail: "macro · GPIO pin", Doc: "Board-defined onboard LED GPIO pin.", Kind: editor.CompletionConstant},
	{Label: "HIGH", Detail: "0x1", Doc: "Logic high pin state.", Kind: editor.CompletionConstant},
	{Label: "LOW", Detail: "0x0", Doc: "Logic low pin state.", Kind: editor.CompletionConstant},
	{Label: "OUTPUT", Detail: "pin mode", Doc: "Configures GPIO as push-pull output.", Kind: editor.CompletionConstant},
	{Label: "INPUT", Detail: "pin mode", Doc: "Configures GPIO as high-impedance input.", Kind: editor.CompletionConstant},
	{Label: "INPUT_PULLUP", Detail: "pin mode", Doc: "Configures GPIO as input with internal pull-up resistor.", Kind: editor.CompletionConstant},
	{Label: "Wire.begin", Detail: "bool Wire.begin(int sda, int scl)", Doc: "Initializes the I2C bus controller.", Kind: editor.CompletionMethod},
	{Label: "SPI.begin", Detail: "void SPI.begin()", Doc: "Initializes the hardware SPI peripheral.", Kind: editor.CompletionMethod},
	{Label: "WiFi.begin", Detail: "wl_status_t WiFi.begin(ssid, pass)", Doc: "Connects ESP32/ESP8266 station to a Wi-Fi AP.", Kind: editor.CompletionMethod, Snippet: "WiFi.begin(${1:ssid}, ${2:password});$0"},
	{Label: "xTaskCreate", Detail: "BaseType_t xTaskCreate(...)", Doc: "FreeRTOS task creation API (ESP-IDF / STM32 / RP2040).", Kind: editor.CompletionFunction, Snippet: "xTaskCreate(${1:taskFn}, \"${2:task}\", ${3:4096}, NULL, ${4:5}, NULL);$0"},
	{Label: "vTaskDelay", Detail: "void vTaskDelay(TickType_t ticks)", Doc: "Blocks the current FreeRTOS task for a number of ticks.", Kind: editor.CompletionFunction, Snippet: "vTaskDelay(pdMS_TO_TICKS(${1:1000}));$0"},
	{Label: "ESP_LOGI", Detail: "macro ESP_LOGI(tag, fmt, ...)", Doc: "ESP-IDF info-level structured log macro.", Kind: editor.CompletionFunction, Snippet: "ESP_LOGI(${1:TAG}, \"${2:message}\");$0"},
	{Label: "gpio_set_level", Detail: "esp_err_t gpio_set_level(gpio_num_t, uint32_t)", Doc: "ESP-IDF GPIO output level setter.", Kind: editor.CompletionFunction},
	{Label: "uint8_t", Detail: "8-bit unsigned integer", Doc: "Standard fixed-width unsigned 8-bit integer (<stdint.h>).", Kind: editor.CompletionType},
	{Label: "uint16_t", Detail: "16-bit unsigned integer", Doc: "Standard fixed-width unsigned 16-bit integer (<stdint.h>).", Kind: editor.CompletionType},
	{Label: "uint32_t", Detail: "32-bit unsigned integer", Doc: "Standard fixed-width unsigned 32-bit integer (<stdint.h>).", Kind: editor.CompletionType},
	{Label: "int32_t", Detail: "32-bit signed integer", Doc: "Standard fixed-width signed 32-bit integer (<stdint.h>).", Kind: editor.CompletionType},
}

// FallbackCompletions merges embedded API completions with local buffer words.
func FallbackCompletions(buf *editor.Buffer, prefix string) []editor.Completion {
	seen := map[string]bool{}
	var out []editor.Completion

	for _, sym := range embeddedSymbols {
		seen[sym.Label] = true
		comp := editor.Completion{
			Label:         sym.Label,
			Detail:        sym.Detail,
			Documentation: sym.Doc,
			Kind:          sym.Kind,
		}
		if sym.Snippet != "" {
			if sn, err := editor.ParseSnippet(sym.Snippet); err == nil {
				comp.Snippet = sn
			}
		}
		out = append(out, comp)
	}

	words := strings.FieldsFunc(buf.String(), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
	for _, w := range words {
		if len(w) < 3 || seen[w] || w == prefix {
			continue
		}
		seen[w] = true
		out = append(out, editor.Completion{
			Label:  w,
			Kind:   editor.CompletionVariable,
			Detail: "buffer",
		})
	}
	slices.SortFunc(out, func(a, b editor.Completion) int {
		return strings.Compare(a.Label, b.Label)
	})
	return out
}

// FallbackHover returns documentation for known embedded symbols when clangd has none.
func FallbackHover(word string) (string, bool) {
	for _, sym := range embeddedSymbols {
		if sym.Label == word || strings.HasSuffix(sym.Label, "."+word) {
			return sym.Detail + "\n\n" + sym.Doc, true
		}
	}
	return "", false
}

// ConvertLSPCompletions translates clangd CompletionItems into MyGo editor.Completions.
func ConvertLSPCompletions(items []CompletionItem) []editor.Completion {
	out := make([]editor.Completion, 0, len(items))
	for _, it := range items {
		kind := editor.CompletionText
		switch it.Kind {
		case 2:
			kind = editor.CompletionMethod
		case 3, 4:
			kind = editor.CompletionFunction
		case 5:
			kind = editor.CompletionField
		case 6:
			kind = editor.CompletionVariable
		case 7, 8, 22, 23:
			kind = editor.CompletionType
		case 9:
			kind = editor.CompletionModule
		case 14:
			kind = editor.CompletionKeyword
		case 15:
			kind = editor.CompletionSnippet
		case 21:
			kind = editor.CompletionConstant
		}
		out = append(out, editor.Completion{
			Label:         strings.TrimSpace(it.Label),
			Detail:        it.Detail,
			Kind:          kind,
			Insert:        it.InsertText,
			FilterText:    it.FilterText,
			Documentation: DocText(it.Documentation),
		})
	}
	return out
}

// QuickLocalDiagnostics performs fast static checks (TODO/FIXME hints & unmatched braces) for instant feedback.
func QuickLocalDiagnostics(filePath, content string) []ext.Diagnostic {
	var diags []ext.Diagnostic
	lines := strings.Split(content, "\n")
	depth := 0
	lastOpenLine := -1
	inBlockComment := false

	for i, line := range lines {
		if idx := strings.Index(line, "TODO"); idx >= 0 {
			diags = append(diags, ext.Diagnostic{
				File:     filePath,
				Line:     i,
				Col:      idx,
				EndLine:  i,
				EndCol:   len(line),
				Severity: ext.SeverityHint,
				Source:   "leos-lint",
				Message:  strings.TrimSpace(line[idx:]),
			})
		}
		if idx := strings.Index(line, "FIXME"); idx >= 0 {
			diags = append(diags, ext.Diagnostic{
				File:     filePath,
				Line:     i,
				Col:      idx,
				EndLine:  i,
				EndCol:   len(line),
				Severity: ext.SeverityWarning,
				Source:   "leos-lint",
				Message:  strings.TrimSpace(line[idx:]),
			})
		}

		// Lightweight brace balance check for C/C++ files
		inStr := byte(0)
		for j := 0; j < len(line); j++ {
			ch := line[j]
			if inBlockComment {
				if ch == '*' && j+1 < len(line) && line[j+1] == '/' {
					inBlockComment = false
					j++
				}
				continue
			}
			if inStr != 0 {
				if ch == '\\' {
					j++
					continue
				}
				if ch == inStr {
					inStr = 0
				}
				continue
			}
			if ch == '/' && j+1 < len(line) {
				if line[j+1] == '/' {
					break
				}
				if line[j+1] == '*' {
					inBlockComment = true
					j++
					continue
				}
			}
			if ch == '"' || ch == '\'' {
				inStr = ch
				continue
			}
			if ch == '{' {
				depth++
				lastOpenLine = i
			} else if ch == '}' {
				depth--
				if depth < 0 {
					diags = append(diags, ext.Diagnostic{
						File:     filePath,
						Line:     i,
						Col:      j,
						EndLine:  i,
						EndCol:   j + 1,
						Severity: ext.SeverityError,
						Source:   "leos-syntax",
						Message:  "Unexpected closing brace '}' without matching '{'",
					})
					depth = 0
				}
			}
		}
	}
	if depth > 0 && lastOpenLine >= 0 {
		diags = append(diags, ext.Diagnostic{
			File:     filePath,
			Line:     lastOpenLine,
			Col:      0,
			EndLine:  lastOpenLine,
			EndCol:   len(lines[lastOpenLine]),
			Severity: ext.SeverityError,
			Source:   "leos-syntax",
			Message:  "Unclosed '{' block in file",
		})
	}
	return diags
}

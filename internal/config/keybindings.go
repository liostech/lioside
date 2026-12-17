package config

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// ShortcutDef defines a configurable IDE action and its default binding string.
type ShortcutDef struct {
	ID       string
	Title    string
	Category string
	Default  string
}

// DefaultShortcuts lists every configurable shortcut in lioside.
var DefaultShortcuts = []ShortcutDef{
	{ID: "palette.open", Title: "Command Palette", Category: "General", Default: "Cmd+K"},
	{ID: "app.settings", Title: "Open Settings", Category: "General", Default: "Cmd+,"},
	{ID: "project.new", Title: "New Embedded Project", Category: "Workspace", Default: "Cmd+N"},
	{ID: "project.open", Title: "Open Project Folder", Category: "Workspace", Default: "Cmd+O"},
	{ID: "file.save", Title: "Save Active File", Category: "Editor", Default: "Cmd+S"},
	{ID: "file.close", Title: "Close Active Tab", Category: "Editor", Default: "Cmd+W"},
	{ID: "pio.build", Title: "Build Firmware", Category: "Embedded", Default: "Cmd+B"},
	{ID: "pio.upload", Title: "Upload / Flash Firmware", Category: "Embedded", Default: "Cmd+U"},
	{ID: "pio.test", Title: "Run Unit Tests", Category: "Embedded", Default: "Cmd+T"},
	{ID: "pio.simulate", Title: "Run / Toggle 2D Simulator", Category: "Embedded", Default: "Cmd+Shift+R"},
	{ID: "serial.toggle", Title: "Toggle Serial Monitor", Category: "Embedded", Default: "Cmd+Shift+M"},
	{ID: "debug.toggle", Title: "Start / Stop GDB Debugger", Category: "Embedded", Default: "Cmd+Shift+D"},
	{ID: "view.explorer", Title: "Focus Project Explorer", Category: "Panels", Default: "Cmd+Shift+E"},
	{ID: "view.libraries", Title: "Open Library Manager", Category: "Panels", Default: "Cmd+Shift+L"},
	{ID: "view.boards", Title: "Open Boards & Hardware", Category: "Panels", Default: "Cmd+Shift+H"},
	{ID: "view.sidebar", Title: "Toggle Left Sidebar", Category: "Panels", Default: "Cmd+Shift+B"},
	{ID: "view.bottom", Title: "Toggle Bottom Dock", Category: "Panels", Default: "Cmd+J"},
	{ID: "view.agent", Title: "Toggle AI Agent Panel", Category: "Panels", Default: "Cmd+Shift+A"},
	{ID: "editor.zoom_in", Title: "Increase Editor Font Size", Category: "Editor", Default: "Cmd+="},
	{ID: "editor.zoom_out", Title: "Decrease Editor Font Size", Category: "Editor", Default: "Cmd+-"},
	{ID: "editor.zoom_reset", Title: "Reset Editor Font Size", Category: "Editor", Default: "Cmd+0"},
}

var keyNameToKey = map[string]ui.Key{
	"A": ui.KeyA, "B": ui.KeyB, "C": ui.KeyC, "D": ui.KeyD, "E": ui.KeyE, "F": ui.KeyF,
	"G": ui.KeyG, "H": ui.KeyH, "I": ui.KeyI, "J": ui.KeyJ, "K": ui.KeyK, "L": ui.KeyL,
	"M": ui.KeyM, "N": ui.KeyN, "O": ui.KeyO, "P": ui.KeyP, "Q": ui.KeyQ, "R": ui.KeyR,
	"S": ui.KeyS, "T": ui.KeyT, "U": ui.KeyU, "V": ui.KeyV, "W": ui.KeyW, "X": ui.KeyX,
	"Y": ui.KeyY, "Z": ui.KeyZ,
	"0": ui.Key0, "1": ui.Key1, "2": ui.Key2, "3": ui.Key3, "4": ui.Key4,
	"5": ui.Key5, "6": ui.Key6, "7": ui.Key7, "8": ui.Key8, "9": ui.Key9,
	"F1": ui.KeyF1, "F2": ui.KeyF2, "F3": ui.KeyF3, "F4": ui.KeyF4,
	"F5": ui.KeyF5, "F6": ui.KeyF6, "F7": ui.KeyF7, "F8": ui.KeyF8,
	"F9": ui.KeyF9, "F10": ui.KeyF10, "F11": ui.KeyF11, "F12": ui.KeyF12,
	",": ui.KeyComma, "COMMA": ui.KeyComma,
	".": ui.KeyPeriod, "PERIOD": ui.KeyPeriod,
	"/": ui.KeySlash, "SLASH": ui.KeySlash,
	";":  ui.KeySemicolon,
	"'":  ui.KeyQuote,
	"[":  ui.KeyBracketLeft,
	"]":  ui.KeyBracketRight,
	"\\": ui.KeyBackslash,
	"`":  ui.KeyBackquote,
	"-":  ui.KeyMinus, "MINUS": ui.KeyMinus,
	"=": ui.KeyEqual, "EQUAL": ui.KeyEqual, "PLUS": ui.KeyEqual,
	"SPACE": ui.KeySpace, "ENTER": ui.KeyEnter, "TAB": ui.KeyTab,
	"BACKSPACE": ui.KeyBackspace, "DELETE": ui.KeyDelete,
	"UP": ui.KeyUp, "DOWN": ui.KeyDown, "LEFT": ui.KeyLeft, "RIGHT": ui.KeyRight,
	"HOME": ui.KeyHome, "END": ui.KeyEnd, "PAGEUP": ui.KeyPageUp, "PAGEDOWN": ui.KeyPageDown,
}

var keyToCanonicalName = func() map[ui.Key]string {
	m := map[ui.Key]string{
		ui.KeyComma: ",", ui.KeyPeriod: ".", ui.KeySlash: "/", ui.KeySemicolon: ";",
		ui.KeyQuote: "'", ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]",
		ui.KeyBackslash: "\\", ui.KeyBackquote: "`", ui.KeyMinus: "-", ui.KeyEqual: "=",
		ui.KeySpace: "Space", ui.KeyEnter: "Enter", ui.KeyTab: "Tab",
		ui.KeyBackspace: "Backspace", ui.KeyDelete: "Delete",
		ui.KeyUp: "Up", ui.KeyDown: "Down", ui.KeyLeft: "Left", ui.KeyRight: "Right",
		ui.KeyHome: "Home", ui.KeyEnd: "End", ui.KeyPageUp: "PageUp", ui.KeyPageDown: "PageDown",
	}
	for k := ui.KeyA; k <= ui.KeyZ; k++ {
		m[k] = string(rune('A' + int(k-ui.KeyA)))
	}
	for k := ui.Key0; k <= ui.Key9; k++ {
		m[k] = string(rune('0' + int(k-ui.Key0)))
	}
	for k := ui.KeyF1; k <= ui.KeyF12; k++ {
		m[k] = "F" + string(rune('0'+int(k-ui.KeyF1)+1))
	}
	m[ui.KeyF10] = "F10"
	m[ui.KeyF11] = "F11"
	m[ui.KeyF12] = "F12"
	return m
}()

// ParseShortcut converts a spec like "Cmd+Shift+M" or "F5" into MyGo Modifiers and Key.
func ParseShortcut(spec string) (ui.Modifiers, ui.Key, bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return 0, ui.KeyUnknown, false
	}
	parts := strings.Split(spec, "+")
	var mods ui.Modifiers
	keyPart := ""
	for i, raw := range parts {
		p := strings.TrimSpace(raw)
		if p == "" {
			// Handle literal '+' (e.g. "Cmd++" -> treat as Equal)
			if i == len(parts)-1 {
				keyPart = "="
			}
			continue
		}
		up := strings.ToUpper(p)
		switch up {
		case "CMD", "COMMAND", "SUPER", "META", "CMDORCTRL":
			mods |= ui.Cmd
		case "CTRL", "CONTROL":
			mods |= ui.Ctrl
		case "SHIFT":
			mods |= ui.Shift
		case "ALT", "OPT", "OPTION":
			mods |= ui.Alt
		default:
			keyPart = up
		}
	}
	if keyPart == "" {
		return 0, ui.KeyUnknown, false
	}
	k, ok := keyNameToKey[keyPart]
	if !ok {
		return 0, ui.KeyUnknown, false
	}
	return mods, k, true
}

// FormatShortcutSpec encodes (mods, key) into a clean portable spec string like "Cmd+Shift+M".
func FormatShortcutSpec(mods ui.Modifiers, key ui.Key) (string, bool) {
	name, ok := keyToCanonicalName[key]
	if !ok {
		return "", false
	}
	var parts []string
	if mods&ui.Cmd != 0 {
		parts = append(parts, "Cmd")
	}
	if mods&ui.Ctrl != 0 && ui.Cmd != ui.Ctrl {
		parts = append(parts, "Ctrl")
	}
	if mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	parts = append(parts, name)
	return strings.Join(parts, "+"), true
}

// DisplayShortcut formats a shortcut spec using native platform glyphs (e.g. "⌘⇧M" on macOS).
func DisplayShortcut(spec string) string {
	mods, key, ok := ParseShortcut(spec)
	if !ok {
		return spec
	}
	if txt := ui.ShortcutText(mods, key); txt != "" {
		return txt
	}
	return spec
}

// ShortcutSpec returns the effective binding string for actionID (user override or default).
func (s *AppState) ShortcutSpec(actionID string) string {
	if s.Keybindings != nil {
		if v, ok := s.Keybindings[actionID]; ok {
			return v
		}
	}
	for _, d := range DefaultShortcuts {
		if d.ID == actionID {
			return d.Default
		}
	}
	return ""
}

// Shortcut returns the parsed (Modifiers, Key, ok) for actionID.
func (s *AppState) Shortcut(actionID string) (ui.Modifiers, ui.Key, bool) {
	return ParseShortcut(s.ShortcutSpec(actionID))
}

// SetShortcut saves a custom shortcut override for actionID (removes override if equal to default).
func (s *AppState) SetShortcut(actionID, spec string) {
	if s.Keybindings == nil {
		s.Keybindings = make(map[string]string)
	}
	for _, d := range DefaultShortcuts {
		if d.ID == actionID && strings.EqualFold(d.Default, spec) {
			delete(s.Keybindings, actionID)
			return
		}
	}
	s.Keybindings[actionID] = spec
}

// ResetShortcut restores a single action to its default binding.
func (s *AppState) ResetShortcut(actionID string) {
	if s.Keybindings != nil {
		delete(s.Keybindings, actionID)
	}
}

// ResetAllShortcuts clears all custom keybinding overrides.
func (s *AppState) ResetAllShortcuts() {
	s.Keybindings = make(map[string]string)
}

package ide

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/liostech/lioside/assets"
)

// ZedColors matches Zed's iconic One Dark neutral slate palette.
type ZedColors struct {
	Chrome     ui.Color // Titlebar & status bar (#2f343e)
	TabBar     ui.Color // Tab strips & dock headers (#2b303a)
	EditorBg   ui.Color // Main editor canvas & active tab (#282c34)
	Dock       ui.Color // Sidebar & bottom dock body (#252931)
	Surface    ui.Color // Elevated popups, inputs, subtle cards (#313640)
	SurfaceHov ui.Color // Hover fill
	Selected   ui.Color // Selected list/tree row (#373e4a)
	Border     ui.Color // Crisp 1px Zed hairline (#3b414d)
	BorderSub  ui.Color // Extra subtle divider
	Text       ui.Color // Primary foreground (#dce0e5)
	TextMuted  ui.Color // Secondary labels (#8b93a2)
	TextDim    ui.Color // Dim metadata & line numbers (#5c6370)
	Accent     ui.Color // Zed One Dark blue (#61afef)
	AccentBg   ui.Color
	Success    ui.Color // One Dark green (#98c379)
	SuccessBg  ui.Color
	Warning    ui.Color // One Dark amber (#e5c07b)
	WarningBg  ui.Color
	Danger     ui.Color // One Dark coral (#e06c75)
	DangerBg   ui.Color
	Purple     ui.Color // One Dark purple (#c678dd)
}

// Colors holds the active Zed One Dark palette.
var Colors = ZedColors{
	Chrome:     ui.RGB(47, 52, 62),
	TabBar:     ui.RGB(43, 48, 58),
	EditorBg:   ui.RGB(40, 44, 52),
	Dock:       ui.RGB(37, 41, 49),
	Surface:    ui.RGB(49, 54, 64),
	SurfaceHov: ui.RGBA(255, 255, 255, 0.065),
	Selected:   ui.RGB(55, 62, 74),
	Border:     ui.RGB(58, 64, 76),
	BorderSub:  ui.RGBA(255, 255, 255, 0.06),
	Text:       ui.RGB(220, 224, 229),
	TextMuted:  ui.RGB(145, 153, 168),
	TextDim:    ui.RGB(94, 102, 117),
	Accent:     ui.RGB(97, 175, 239),
	AccentBg:   ui.RGBA(97, 175, 239, 0.16),
	Success:    ui.RGB(152, 195, 121),
	SuccessBg:  ui.RGBA(152, 195, 121, 0.14),
	Warning:    ui.RGB(229, 192, 123),
	WarningBg:  ui.RGBA(229, 192, 123, 0.14),
	Danger:     ui.RGB(224, 108, 117),
	DangerBg:   ui.RGBA(224, 108, 117, 0.16),
	Purple:     ui.RGB(198, 120, 221),
}

// NewZedTheme returns a compact MyGo UI Theme tuned directly to Zed One Dark.
func NewZedTheme() *ui.Theme {
	_ = assets.RegisterEmbeddedFonts()
	t := ui.DarkTheme()
	t.Dark = true
	t.Background = Colors.EditorBg
	t.Surface = Colors.Surface
	t.SurfaceHover = ui.RGB(58, 64, 76)
	t.SurfacePressed = ui.RGB(66, 73, 86)
	t.Border = Colors.Border
	t.Text = Colors.Text
	t.TextMuted = Colors.TextMuted
	t.Accent = Colors.Accent
	t.AccentHover = ui.RGB(118, 188, 245)
	t.AccentPressed = ui.RGB(78, 155, 220)
	t.AccentText = ui.RGB(20, 24, 30)
	t.Danger = Colors.Danger
	t.Warning = Colors.Warning
	t.Success = Colors.Success
	t.Selection = ui.RGBA(97, 175, 239, 0.25)
	t.Focus = Colors.Accent
	t.FocusRingWidth = 1
	t.Radius = 4
	t.Spacing = 2.5
	t.FontSize = 12
	t.ScrollbarWidth = 7
	t.Inverse = ui.RGB(56, 62, 74)
	t.InverseText = Colors.Text
	t.TooltipDelay = 450 * time.Millisecond
	return t
}

// NewEditorTheme customizes the code editor colors to match Zed One Dark.
func NewEditorTheme(t *ui.Theme) *editor.Theme {
	et := editor.DefaultTheme(t)
	et.Background = Colors.EditorBg
	et.Text = Colors.Text
	et.ActiveLine = ui.RGBA(255, 255, 255, 0.03)
	et.LineNumber = Colors.TextDim
	et.ActiveLineNumber = Colors.Text
	et.Selection = ui.RGBA(97, 175, 239, 0.25)
	et.Cursor = Colors.Accent
	et.Error = Colors.Danger
	et.Warning = Colors.Warning
	et.Info = Colors.Accent
	et.Hint = Colors.Purple
	et.IndentGuide = ui.RGBA(255, 255, 255, 0.06)
	et.ActiveIndentGuide = ui.RGBA(97, 175, 239, 0.35)
	return et
}

// zedIconBtn renders a borderless Zed-style icon button with translucent hover fill and tooltip.
func zedIconBtn(c *ui.Context, icon *ui.SVG, label string, active bool) ui.Element {
	el := ui.ButtonBase(c).
		Width(24).Height(24).
		Radius(4).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Cursor(ui.CursorPointer).
		Label(label).
		Tooltip(label)
	fg := Colors.TextMuted
	if active {
		el.Background(Colors.Selected)
		fg = Colors.Text
	} else if el.Hovered() {
		el.Background(Colors.SurfaceHov)
		fg = Colors.Text
	}
	el.Children(func() {
		ui.Icon(c, icon).FontSize(13).TextColor(fg)
	})
	return el
}

// zedGhostBtn renders a borderless Zed-style inline button (optional icon + compact label).
func zedGhostBtn(c *ui.Context, icon *ui.SVG, label string, active bool) ui.Element {
	el := ui.ButtonBase(c).
		Height(24).
		Padding(0, 7).
		Gap(5).
		Radius(4).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Cursor(ui.CursorPointer)
	if label != "" {
		el.Tooltip(label)
	}
	fg := Colors.TextMuted
	if active {
		el.Background(Colors.Selected)
		fg = Colors.Text
	} else if el.Hovered() {
		el.Background(Colors.SurfaceHov)
		fg = Colors.Text
	}
	el.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).FontSize(12.5).TextColor(fg)
		}
		if label != "" {
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).NoWrap()
		}
	})
	return el
}

// zedSelect renders a borderless Zed-style inline dropdown (like Zed's git branch selector) with tooltip.
func zedSelect(c *ui.Context, selected *string, options []string, icon *ui.SVG, label string) ui.Element {
	sel := ui.SelectBase(c, selected)
	sel.Trigger.
		Height(24).
		Padding(0, 6).
		Gap(5).
		Radius(4).
		AlignItems(ui.Center).
		Cursor(ui.CursorPointer).
		Label(label).
		Tooltip(label)
	if sel.Trigger.Hovered() || sel.Open() {
		sel.Trigger.Background(Colors.SurfaceHov)
	}
	sel.Trigger.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).FontSize(12).TextColor(Colors.TextMuted)
		}
		cur := *selected
		if cur == "" {
			cur = "none"
		}
		ui.Text(c, cur).FontSize(11.5).TextColor(Colors.Text).NoWrap()
		ui.Icon(c, icChevronDown).FontSize(10).TextColor(Colors.TextDim)
	})
	sel.Popup(func(panel ui.Element) {
		panel.
			Padding(4).
			MinWidth(140).
			MaxHeight(260).
			Radius(6).
			Background(Colors.Surface).
			Border(1, Colors.Border).
			Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.42)).
			Clip()
		renderItems := func() {
			for _, opt := range options {
				val := opt
				item := sel.Item(val).
					FillWidth().
					Padding(4, 8).
					Radius(4).
					Gap(6).
					AlignItems(ui.Center).
					Cursor(ui.CursorPointer)
				fg := Colors.Text
				if item.Hovered() || val == *selected {
					item.Background(Colors.Selected)
				}
				if val == *selected {
					fg = Colors.Accent
				}
				item.Children(func() {
					ui.Text(c, val).FontSize(11.5).TextColor(fg).NoWrap()
				})
			}
		}
		if len(options) > 9 {
			ui.Scroll(c).FillWidth().Height(248).Clip().Children(renderItems)
		} else {
			renderItems()
		}
	})
	return sel.Trigger
}

// compactBtn renders a subtle Zed control button (used in cards/modals).
func compactBtn(c *ui.Context, label string, active bool) ui.Element {
	el := ui.ButtonBase(c).
		Height(24).
		Padding(0, 8).
		Radius(4).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Cursor(ui.CursorPointer)
	bg := Colors.Surface
	fg := Colors.TextMuted
	if active {
		bg = Colors.Selected
		fg = Colors.Text
	} else if el.Hovered() {
		bg = ui.RGB(58, 64, 76)
		fg = Colors.Text
	}
	el.Background(bg).Border(1, Colors.BorderSub).Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).NoWrap()
	})
	return el
}

// accentPill renders a primary action button (Upload, Create Project, Start Coding).
func accentPill(c *ui.Context, label string, bg, fg ui.Color, disabled bool) ui.Element {
	return ui.ButtonBase(c).
		Height(24).
		Padding(0, 10).
		Radius(4).
		Background(bg).
		Cursor(ui.CursorPointer).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Disabled(disabled).
		Children(func() {
			ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(fg).NoWrap()
		})
}

// statusChip renders a quiet, low-glare inline badge.
func statusChip(c *ui.Context, label string, bg, fg ui.Color) ui.Element {
	return ui.Box(c).
		Padding(1, 6).
		Radius(3).
		Background(bg).
		AlignItems(ui.Center).
		Children(func() {
			ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(fg).NoWrap()
		})
}

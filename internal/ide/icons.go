package ide

import "github.com/egoist/mygo/ui"

func svgIcon(inner string) *ui.SVG {
	return ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` + inner + `</svg>`,
	))
}

// Zed-style crisp monochrome vector icons parsed once at startup.
var (
	icFolder       = svgIcon(`<path d="M1.8 4.2A1.2 1.2 0 0 1 3 3h2.8l1.3 1.4H13A1.2 1.2 0 0 1 14.2 5.6v6.2A1.2 1.2 0 0 1 13 13H3a1.2 1.2 0 0 1-1.2-1.2V4.2Z"/>`)
	icFolderOpen   = svgIcon(`<path d="M1.8 4.2A1.2 1.2 0 0 1 3 3h2.7l1.2 1.3H12.5A1.2 1.2 0 0 1 13.7 5.5v.8H3.4l-1.6 5.5V4.2Z"/><path d="M2 12.2 3.5 6.3h11l-1.4 5.7a1 1 0 0 1-1 .8H2.8a.8.8 0 0 1-.8-.6Z"/>`)
	icFile         = svgIcon(`<path d="M4 2h5.2L12.5 5.3V13a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1Z"/><path d="M9 2v3.5h3.5"/>`)
	icFileCode     = svgIcon(`<path d="M4 2h5.2L12.5 5.3V13a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1Z"/><path d="M6.4 8.2 5 9.6 6.4 11M9.6 8.2 11 9.6 9.6 11"/>`)
	icFileConfig   = svgIcon(`<circle cx="8" cy="8" r="2.2"/><path d="M8 2.2v1.4M8 12.4v1.4M3.9 3.9l1 1M11.1 11.1l1 1M2.2 8h1.4M12.4 8h1.4M3.9 12.1l1-1M11.1 4.9l1-1"/>`)
	icFileBraces   = svgIcon(`<path d="M5.5 3.2c-1 0-1.5.5-1.5 1.5v1.6c0 .9-.4 1.4-1.2 1.7.8.3 1.2.8 1.2 1.7v1.6c0 1 .5 1.5 1.5 1.5M10.5 3.2c1 0 1.5.5 1.5 1.5v1.6c0 .9.4 1.4 1.2 1.7-.8.3-1.2.8-1.2 1.7v1.6c0 1-.5 1.5-1.5 1.5"/>`)
	icChevronRight = svgIcon(`<path d="M6 4l4 4-4 4"/>`)
	icChevronDown  = svgIcon(`<path d="M4 6l4 4 4-4"/>`)
	icPlay         = svgIcon(`<path d="M4.5 3.2 12.5 8l-8 4.8V3.2Z"/>`)
	icPause        = svgIcon(`<rect x="4" y="3.2" width="2.8" height="9.6" rx="0.8"/><rect x="9.2" y="3.2" width="2.8" height="9.6" rx="0.8"/>`)
	icUpload       = svgIcon(`<path d="M8 11.8V3.2M4.5 6.4 8 2.9l3.5 3.5M3 13.2h10"/>`)
	icStop         = svgIcon(`<rect x="3.5" y="3.5" width="9" height="9" rx="1.2"/>`)
	icTerminal     = svgIcon(`<rect x="1.8" y="2.6" width="12.4" height="10.8" rx="1.6"/><path d="M4.8 6.4 7 8.4 4.8 10.4M8.5 10.4h3"/>`)
	icBug          = svgIcon(`<path d="M5.5 5.2a2.5 2.5 0 0 1 5 0v4.3a2.5 2.5 0 0 1-5 0V5.2Z"/><path d="M6 3 4.8 1.8M10 3l1.2-1.2M2.5 7.5h3M10.5 7.5h3M3 10.5l2.5-1M13 10.5l-2.5-1M3 4.8l2.5 1M13 4.8l-2.5 1"/>`)
	icCpu          = svgIcon(`<rect x="4.2" y="4.2" width="7.6" height="7.6" rx="1.2"/><rect x="6.5" y="6.5" width="3" height="3" rx="0.4"/><path d="M6.2 1.8v2.4M9.8 1.8v2.4M6.2 11.8v2.4M9.8 11.8v2.4M1.8 6.2h2.4M1.8 9.8h2.4M11.8 6.2h2.4M11.8 9.8h2.4"/>`)
	icPinout       = svgIcon(`<rect x="5" y="2.5" width="6" height="11" rx="1"/><path d="M1.8 5h3.2M1.8 8h3.2M1.8 11h3.2M11 5h3.2M11 8h3.2M11 11h3.2"/>`)
	icPlug         = svgIcon(`<path d="M6 2.5v3M10 2.5v3M4.5 5.5h7v2.2a3.5 3.5 0 0 1-7 0V5.5Z"/><path d="M8 11.2V14"/>`)
	icRefresh      = svgIcon(`<path d="M13 8a5 5 0 1 1-1.3-3.4M13 2.8v2.8h-2.8"/>`)
	icPlus         = svgIcon(`<path d="M8 3.2v9.6M3.2 8h9.6"/>`)
	icClose        = svgIcon(`<path d="M4.2 4.2l7.6 7.6M11.8 4.2l-7.6 7.6"/>`)
	icSearch       = svgIcon(`<circle cx="7.2" cy="7.2" r="4.4"/><path d="M10.5 10.5 13.5 13.5"/>`)
	icDiff         = svgIcon(`<path d="M4.5 3.2v9.6M11.5 3.2v9.6M2.2 6h4.6M9.2 10h4.6M4.5 3.8v4.4"/>`)
	icWrap         = svgIcon(`<path d="M2.5 4.2h11M2.5 8h8.5a2 2 0 0 1 0 4H8.5"/><path d="M10 10.5 8.2 12l1.8 1.5M2.5 11.8h3.5"/>`)
	icCommand      = svgIcon(`<path d="M5.5 5.5h5v5h-5v-5Z"/><path d="M5.5 5.5V4a1.5 1.5 0 1 0-1.5 1.5h1.5ZM10.5 5.5V4A1.5 1.5 0 1 1 12 5.5h-1.5ZM5.5 10.5V12A1.5 1.5 0 1 1 4 10.5h1.5ZM10.5 10.5V12a1.5 1.5 0 1 0 1.5-1.5h-1.5Z"/>`)
	icSidebar      = svgIcon(`<rect x="1.8" y="2.4" width="12.4" height="11.2" rx="1.6"/><path d="M5.6 2.4v11.2"/>`)
	icPanelBottom  = svgIcon(`<rect x="1.8" y="2.4" width="12.4" height="11.2" rx="1.6"/><path d="M1.8 9.8h12.4"/>`)
	icBlocks       = svgIcon(`<rect x="2.2" y="2.2" width="4.8" height="4.8" rx="1"/><rect x="9" y="2.2" width="4.8" height="4.8" rx="1"/><rect x="2.2" y="9" width="4.8" height="4.8" rx="1"/><path d="M11.4 9.2v4.4M9.2 11.4h4.4"/>`)
	icErrorCircle  = svgIcon(`<circle cx="8" cy="8" r="5.6"/><path d="M6.1 6.1l3.8 3.8M9.9 6.1l-3.8 3.8"/>`)
	icWarnTri      = svgIcon(`<path d="M8 2.4 13.8 12.8H2.2L8 2.4Z"/><path d="M8 6.4v2.8M8 11.1h.01"/>`)
	icTrash        = svgIcon(`<path d="M3 4.5h10M5.8 4.5V3.2h4.4v1.3M4.5 4.5l.6 8.3a1 1 0 0 0 1 .9h3.8a1 1 0 0 0 1-.9l.6-8.3"/>`)
	icSparkles     = svgIcon(`<path d="M8 2.2 9.2 6.2 13.2 7.4 9.2 8.6 8 12.6 6.8 8.6 2.8 7.4 6.8 6.2 8 2.2Z"/>`)
	icHash         = svgIcon(`<path d="M6 2.5 4.5 13.5M11.5 2.5 10 13.5M2.5 6h11M2 10h11"/>`)
	icCheck        = svgIcon(`<path d="M3.2 8.4 6.4 11.5 12.8 4.5"/>`)
	icFolderAdd    = svgIcon(`<path d="M1.8 4.2A1.2 1.2 0 0 1 3 3h2.8l1.3 1.4H13A1.2 1.2 0 0 1 14.2 5.6v6.2A1.2 1.2 0 0 1 13 13H3a1.2 1.2 0 0 1-1.2-1.2V4.2Z"/><path d="M8 6.8v4M6 8.8h4"/>`)
	icOpenFolder   = svgIcon(`<path d="M2 5.2V3.8A1.2 1.2 0 0 1 3 2.8h3l1.2 1.2H13a1 1 0 0 1 1 1v1"/><path d="M2 6.2h12l-1.2 6.2a1 1 0 0 1-1 .8H4.2a1 1 0 0 1-1-.8L2 6.2Z"/>`)
	icPackage      = svgIcon(`<path d="M8 2 13.5 5v6L8 14 2.5 11V5L8 2Z"/><path d="M2.5 5 8 8l5.5-3M8 8v6"/>`)
	icFlask        = svgIcon(`<path d="M6 2.2h4M6.8 2.2v3.6L3.2 12a1.4 1.4 0 0 0 1.2 2.1h7.2a1.4 1.4 0 0 0 1.2-2.1L9.2 5.8V2.2M5 9.8h6"/>`)
	icEdit         = svgIcon(`<path d="M11.3 2.7a1.5 1.5 0 0 1 2.1 2.1L5.8 12.4 2.5 13.5l1.1-3.3 7.7-7.5Z"/>`)
	icFilePlus     = svgIcon(`<path d="M4 2h5.2L12.5 5.3V13a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1Z"/><path d="M8 7v4M6 9h4"/>`)
	icSend         = svgIcon(`<path d="M13.8 2.2 7.2 8.8M13.8 2.2 9.6 13.8 7.2 8.8 2.2 6.4 13.8 2.2Z"/>`)
	icPanelRight   = svgIcon(`<rect x="1.8" y="2.4" width="12.4" height="11.2" rx="1.6"/><path d="M10.4 2.4v11.2"/>`)
	icInfo         = svgIcon(`<circle cx="8" cy="8" r="5.8"/><path d="M8 7.4v3.4M8 5.2h.01"/>`)
	icRotateCW     = svgIcon(`<path d="M13.2 7.8A5.2 5.2 0 1 1 11.7 4.1"/><path d="M13.2 2.6v3h-3"/>`)
	icCopy         = svgIcon(`<rect x="5.4" y="5.4" width="7.8" height="7.8" rx="1.4"/><path d="M3.8 10.6H3.4A1.4 1.4 0 0 1 2 9.2V3.4A1.4 1.4 0 0 1 3.4 2h5.8a1.4 1.4 0 0 1 1.4 1.4v.4"/>`)
	icActivity     = svgIcon(`<path d="M1.8 8h2.6l1.8-4.5 2.6 9 1.8-4.5h3.6"/>`)
	icShare        = svgIcon(`<circle cx="12" cy="3.8" r="1.8"/><circle cx="4" cy="8" r="1.8"/><circle cx="12" cy="12.2" r="1.8"/><path d="M5.6 7.1 10.4 4.7M5.6 8.9 10.4 11.3"/>`)
	icUser         = svgIcon(`<circle cx="8" cy="5.4" r="2.6"/><path d="M3.2 13.4c.7-2.4 2.6-3.6 4.8-3.6s4.1 1.2 4.8 3.6"/>`)
	icZap          = svgIcon(`<path d="M8.8 1.8 3.2 9h4.6l-.8 5.2 5.8-7.2H8.2l.6-5.2Z"/>`)
	icFit          = svgIcon(`<path d="M2.5 5.5V2.5h3M10.5 2.5h3v3M13.5 10.5v3h-3M5.5 13.5h-3v-3"/>`)
	icWifi         = svgIcon(`<path d="M2.2 6.2a8.2 8.2 0 0 1 11.6 0M4.5 8.8a5 5 0 0 1 7 0M6.8 11.4a1.8 1.8 0 0 1 2.4 0"/><circle cx="8" cy="13.2" r="0.6" fill="currentColor"/>`)
	icBluetooth    = svgIcon(`<path d="M5 4.8l6 6.2-3 2.8V2.2l3 2.8-6 6.2"/>`)
	icVolume       = svgIcon(`<path d="M2.4 6.2h2.4l3.2-2.8v9.2L4.8 9.8H2.4V6.2Z"/><path d="M10.4 5.6a3.4 3.4 0 0 1 0 4.8M12.2 3.8a5.8 5.8 0 0 1 0 8.4"/>`)
	icCamera       = svgIcon(`<path d="M2.2 5.2A1.4 1.4 0 0 1 3.6 3.8h1.5l1-1.3h3.8l1 1.3h1.5a1.4 1.4 0 0 1 1.4 1.4v6.6a1.4 1.4 0 0 1-1.4 1.4H3.6a1.4 1.4 0 0 1-1.4-1.4V5.2Z"/><circle cx="8" cy="8.4" r="2.4"/>`)
	icSDCard       = svgIcon(`<path d="M5 2.2h6.6a1.2 1.2 0 0 1 1.2 1.2v9.2a1.2 1.2 0 0 1-1.2 1.2H4.4a1.2 1.2 0 0 1-1.2-1.2V5.2L5 2.2Z"/><path d="M6.4 4.4v2M8.4 4.4v2M10.4 4.4v2"/>`)
)

func fileIconFor(name string) (*ui.SVG, ui.Color) {
	switch {
	case name == "platformio.ini" || name == ".clangd":
		return icFileConfig, Colors.Warning
	case len(name) > 5 && name[len(name)-5:] == ".json":
		return icFileBraces, Colors.Warning
	case len(name) > 4 && (name[len(name)-4:] == ".cpp" || name[len(name)-4:] == ".hpp" || name[len(name)-4:] == ".ino"):
		return icFileCode, Colors.Accent
	case len(name) > 2 && (name[len(name)-2:] == ".c" || name[len(name)-2:] == ".h"):
		return icFileCode, Colors.Success
	default:
		return icFile, Colors.TextMuted
	}
}

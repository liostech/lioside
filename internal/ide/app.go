package ide

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"

	"github.com/liostech/lioside/assets"
	"github.com/liostech/lioside/internal/config"
	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/serial"
	"github.com/liostech/lioside/pkg/ext"
)

// View renders the entire lioside native GPU window in a Zed-authentic layout.
func (a *App) View(c *ui.Context) {
	if !a.themeApplied {
		th := NewZedTheme()
		if a.Prefs.UIFontSize >= 10 && a.Prefs.UIFontSize <= 16 {
			th.FontSize = a.Prefs.UIFontSize
		}
		c.SetTheme(th)
		a.themeApplied = true
	}
	a.flushToasts(c)
	a.handleShortcuts(c)

	ui.Column(c).Fill().Background(Colors.EditorBg).Children(func() {
		a.renderTitleBar(c)

		// Pure Zed workspace: resizable left sidebar + main editor/dock + resizable right AI Agent panel
		ui.Box(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			renderWorkspaceCenter := func() {
				if a.ShowAgentPanel {
					if a.AgentPanelWidth < 260 || a.AgentPanelWidth > 780 {
						a.AgentPanelWidth = 380
					}
					ui.Split(c, &a.AgentPanelWidth,
						func() { a.renderMainColumn(c) },
						func() { a.renderAgentPanel(c) },
					).SplitSecond().SplitReset(380).SplitLimits(ui.SplitLimits{
						FirstMin:  300,
						SecondMin: 260,
						SecondMax: 780,
					}).Fill()
				} else {
					a.renderMainColumn(c)
				}
			}

			if a.ShowSidebar {
				if a.SidebarWidth < 170 || a.SidebarWidth > 540 {
					a.SidebarWidth = 248
				}
				ui.Split(c, &a.SidebarWidth,
					func() { a.renderSidebarPanel(c) },
					renderWorkspaceCenter,
				).SplitReset(248).SplitLimits(ui.SplitLimits{
					FirstMin:  170,
					FirstMax:  540,
					SecondMin: 360,
				}).Fill()
			} else {
				renderWorkspaceCenter()
			}
		})

		a.renderStatusBar(c)
	})

	// Command Palette, Modals & Bottom-Right Zed Notifications
	if chosen, ok := command.Palette(c, &a.Palette, a.paletteItems()); ok {
		a.dispatchCommand(chosen)
	}
	a.renderDialogs(c)
	a.renderZedToasts(c)
}

func (a *App) renderZedToasts(c *ui.Context) {
	ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		viewport.Padding(0, 14, 34, 14).AlignItems(ui.End).Gap(8)
		for _, t := range toasts {
			tb := ui.ToastBase(c, t)
			borderCol := Colors.Border
			accentCol := Colors.Accent
			if t.Type == "error" {
				borderCol = ui.RGBA(224, 108, 117, 0.55)
				accentCol = Colors.Danger
			}
			tb.Root.
				Width(340).
				Padding(10, 12).
				Gap(8).
				Radius(6).
				Background(ui.RGB(44, 49, 59)).
				Border(1, borderCol).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.48)).
				Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
						// Subtle status icon
						if t.Type == "error" {
							ui.Box(c).PaddingTop(2).Children(func() {
								ui.Icon(c, icErrorCircle).FontSize(13).TextColor(accentCol)
							})
						}
						ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
							if t.Title != "" {
								ui.Text(c, t.Title).FontSize(12).FontWeight(500).TextColor(Colors.Text)
							}
							if t.Description != "" {
								ui.Text(c, t.Description).FontSize(11.5).TextColor(Colors.TextMuted)
							}
						})
						closeBtn := tb.CloseButton().
							Width(20).Height(20).Radius(4).
							AlignItems(ui.Center).Justify(ui.Center).
							Cursor(ui.CursorPointer).
							Label("Dismiss notification")
						if closeBtn.Hovered() {
							closeBtn.Background(Colors.SurfaceHov)
						}
						closeBtn.Children(func() {
							ui.Icon(c, icClose).FontSize(11).TextColor(Colors.TextMuted)
						})
					})
				})
		}
	})
}

func (a *App) renderMainColumn(c *ui.Context) {
	// Full-page dedicated 2D Simulator Workbench mode
	if a.Sim != nil && a.Sim.Layout == SimLayoutFull {
		ui.Column(c).Fill().MinWidth(0).MinHeight(0).Children(func() {
			a.renderSimulatorTab(c)
		})
		return
	}

	// Top workspace area: Code Editor alone (Dock mode) OR Code Editor | 2D Simulator side-by-side (Split mode).
	// In both modes, the Bottom Dock (Serial Monitor, Output, Debug, Tests, Problems) stays full-width underneath!
	renderTopArea := func() {
		if a.Sim != nil && a.Sim.Layout == SimLayoutSide {
			if a.Sim.SplitWidth < 260 {
				a.Sim.SplitWidth = 520
			}
			ui.Split(c, &a.Sim.SplitWidth,
				func() { a.renderEditorPane(c) },
				func() {
					ui.Column(c).Fill().MinWidth(0).MinHeight(0).
						BorderWidth(0, 0, 0, 1).BorderColor(Colors.Border).
						Children(func() {
							a.renderSimulatorTab(c)
						})
				},
			).SplitReset(520).SplitLimits(ui.SplitLimits{
				FirstMin:  260,
				SecondMin: 340,
			}).Fill()
			return
		}
		a.renderEditorPane(c)
	}

	// Default Dock mode: release offscreen simulator GPU texture whenever the Simulator tab is hidden.
	if a.Sim != nil && a.Sim.Layout == SimLayoutDock && (!a.ShowBottom || a.BottomTab != BottomSimulator) && a.Sim.staticCanvas != nil {
		a.Sim.releaseGPUResources()
	}

	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Children(func() {
		if a.ShowBottom {
			ui.SplitVertical(c, &a.BottomHeight,
				renderTopArea,
				func() { a.renderBottomDock(c) },
			).SplitSecond().SplitReset(215).SplitLimits(ui.SplitLimits{
				FirstMin:  180,
				SecondMin: 120,
				SecondMax: 520,
			}).Fill()
		} else {
			renderTopArea()
		}
	})
}

func (a *App) handleShortcuts(c *ui.Context) {
	// While recording a custom keybinding in Settings, capture the pressed combo instead of triggering actions.
	if a.SettingsOpen && a.RecordingShortcutID != "" {
		a.captureShortcutRecording(c)
		return
	}
	if !a.SettingsOpen {
		a.RecordingShortcutID = ""
	}

	match := func(actionID string) bool {
		mods, key, ok := a.Prefs.Shortcut(actionID)
		return ok && c.Shortcut(mods, key)
	}

	if match("palette.open") || c.Shortcut(ui.Cmd|ui.Shift, ui.KeyP) {
		a.Palette.Open = !a.Palette.Open
	}
	if match("file.save") {
		a.SaveActiveFile()
	}
	if match("pio.build") {
		a.RunBuild()
	}
	if match("pio.upload") {
		a.RunUpload()
	}
	if match("pio.test") {
		a.RunTests("")
	}
	if match("pio.simulate") {
		a.ToggleSimulate()
	}
	if match("serial.toggle") {
		a.ToggleSerial()
	}
	if match("debug.toggle") {
		a.ToggleDebug()
	}
	if match("project.new") {
		a.NewProjOpen = true
	}
	if match("project.open") {
		a.OpenFolderDialog()
	}
	if match("view.bottom") {
		a.ShowBottom = !a.ShowBottom
		a.SaveAppState()
	}
	if match("view.sidebar") {
		a.ShowSidebar = !a.ShowSidebar
		a.SaveAppState()
	}
	if match("view.agent") {
		a.ToggleAgentPanel()
	}
	if a.ShowAgentPanel && !a.Agent.SettingsOpen && c.Shortcut(ui.Cmd, ui.KeyEnter) && strings.TrimSpace(a.Agent.Input) != "" {
		a.SendAgentPrompt()
	}
	if match("view.libraries") {
		a.OpenLibrariesQuick()
	}
	if match("view.boards") {
		a.OpenBoardsQuick()
	}
	if match("view.explorer") {
		a.ShowSidebar = true
		a.SidebarMode = SidebarExplorer
	}
	if match("app.settings") {
		a.SettingsOpen = !a.SettingsOpen
	}
	if match("editor.zoom_in") {
		a.Prefs.EditorFontSize = min(24, a.Prefs.EditorFontSize+1)
		a.ApplyEditorPrefs()
	}
	if match("editor.zoom_out") {
		a.Prefs.EditorFontSize = max(9, a.Prefs.EditorFontSize-1)
		a.ApplyEditorPrefs()
	}
	if match("editor.zoom_reset") {
		a.Prefs.EditorFontSize = 13
		a.ApplyEditorPrefs()
	}
	if match("file.close") {
		if tab := a.CurrentTab(); tab != nil {
			a.CloseTab(tab.Path)
		}
	}
}

func (a *App) captureShortcutRecording(c *ui.Context) {
	keys := c.KeysDown()
	if len(keys) == 0 {
		return
	}
	mods := c.Modifiers()
	for _, k := range keys {
		if k == ui.KeyEscape {
			a.RecordingShortcutID = ""
			return
		}
		if k == ui.KeyBackspace && mods == 0 {
			a.Prefs.SetShortcut(a.RecordingShortcutID, "")
			a.SaveAppState()
			a.RecordingShortcutID = ""
			return
		}
		// Require at least one modifier unless it's a function key F1..F12
		isFnKey := k >= ui.KeyF1 && k <= ui.KeyF12
		if mods == 0 && !isFnKey {
			continue
		}
		if spec, ok := config.FormatShortcutSpec(mods, k); ok {
			a.Prefs.SetShortcut(a.RecordingShortcutID, spec)
			a.SaveAppState()
			a.RecordingShortcutID = ""
			return
		}
	}
}

func (a *App) renderTitleBar(c *ui.Context) {
	tb := c.TitleBar()
	h := tb.Height
	if h < 34 {
		h = 34
	}
	leftPad := tb.Left + 8
	if leftPad < 12 {
		leftPad = 12
	}
	rightPad := tb.Right + 8
	if rightPad < 10 {
		rightPad = 10
	}

	ui.Row(c).
		DragWindow().
		FillWidth().
		Height(h).
		Padding(0, rightPad, 0, leftPad).
		Gap(4).
		AlignItems(ui.Center).
		Background(Colors.Chrome).
		BorderWidth(0, 0, 1, 0).
		BorderColor(Colors.Border).
		Shrink(0).
		Children(func() {
			// App icon + Project switcher dropdown (Recent Projects + Open Folder + New Project)
			ui.Image(c, assets.IconSVG()).Width(16).Height(16)
			a.renderProjectSwitcher(c)

			// Borderless inline Zed selectors for Env (+ Add Board…), Port, Baud
			if len(a.EnvNames) > 0 {
				envOpts := append(append([]string(nil), a.EnvNames...), "+ Add Board…")
				selectedEnv := a.ActiveEnv
				if zedSelect(c, &selectedEnv, envOpts, icCpu, "Switch Board Environment (or Add New Board)").Changed() {
					if selectedEnv == "+ Add Board…" {
						a.OpenBoardsQuick()
					} else {
						a.ActiveEnv = selectedEnv
						a.ReloadWorkspace()
						a.SyncSimDiagramForWorkspace()
						a.SaveAppState()
					}
				}
			} else if a.ProjectDir != "" {
				if zedGhostBtn(c, icCpu, "+ Board", false).Tooltip("Add Target Board (⌘⇧H)").Clicked() {
					a.OpenBoardsQuick()
				}
			}

			portTip := "Select USB Port or Simulator (Lioslab)"
			if pi, ok := a.SelectedPortInfo(); ok && pi.DetectedBoard != "" {
				portTip = fmt.Sprintf("%s · %s", pi.Path, pi.DetectedBoard)
				if pi.VID != "" && pi.PID != "" {
					portTip += fmt.Sprintf(" [%s:%s]", pi.VID, pi.PID)
				}
			}
			if zedSelect(c, &a.SelectedPort, a.PortOptions, icPlug, portTip).Changed() {
				a.Registry.Events().Emit(ext.EventPortChanged, map[string]any{"port": a.SelectedPort})
				a.SaveAppState()
				if a.SerialConnected {
					a.ConnectSerial()
				} else if !a.IsSimulatorPort() {
					a.SerialSimMode = false
				}
			}
			if pi, ok := a.SelectedPortInfo(); ok {
				if pi.PermissionDenied && serial.CanFixLinuxUSBPermissions() {
					if accentPill(c, "Fix USB", Colors.WarningBg, Colors.Warning, false).
						Tooltip("Linux Permission Denied on " + pi.Path + " — click to install udev rules via pkexec").Clicked() {
						a.openUSBPermDialog(pi.Path, "", fmt.Sprintf("Permission denied accessing %s on Linux.", pi.Path))
					}
				} else if pi.DetectedBoard != "" && !a.IsSimulatorPort() {
					chipText := pi.DetectedBoard
					if len(chipText) > 22 {
						chipText = chipText[:21] + "…"
					}
					statusChip(c, chipText, Colors.Surface, Colors.TextMuted).Tooltip(portTip)
				}
			}

			if zedSelect(c, &a.SelectedBaud, a.BaudOptions, nil, "Select Serial Monitor Baud Speed").Changed() {
				a.Registry.Events().Emit(ext.EventBaudChanged, map[string]any{"baud": a.ActiveBaud()})
				a.SaveAppState()
				if a.SerialConnected {
					a.ConnectSerial()
				}
			}

			if zedIconBtn(c, icRefresh, "Rescan USB / Serial Ports", false).Clicked() {
				a.RefreshPorts()
			}

			if zedIconBtn(c, icPackage, a.TipWithShortcut("Add / Manage Libraries", "view.libraries"), a.ShowSidebar && a.SidebarMode == SidebarPlatformIO && a.PIOTab == PIOTabLibraries).Clicked() {
				a.OpenLibrariesQuick()
			}

			ui.Box(c).Grow(1)

			// Right side: quiet borderless Zed controls
			ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
				if a.Activity.Active {
					actText := a.Activity.Title
					if a.Activity.Progress >= 0 {
						actText = fmt.Sprintf("%s · %d%%", a.Activity.Title, int(a.Activity.Progress*100+0.5))
					}
					actEl := ui.ButtonBase(c).
						Height(24).Padding(0, 8).Gap(6).Radius(4).
						Background(Colors.Surface).
						AlignItems(ui.Center).
						Cursor(ui.CursorPointer).
						Tooltip("Show Active Task Progress")
					actEl.Children(func() {
						ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label(a.Activity.Title)
						ui.Text(c, actText).FontSize(11.5).TextColor(Colors.Text).NoWrap()
						ui.Text(c, a.Activity.FormattedElapsed()).Font("monospace").FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
					})
					if actEl.Clicked() {
						if a.Setup.Running {
							a.Setup.ModalOpen = true
						} else {
							a.ShowBottom = true
							a.BottomTab = BottomOutput
						}
					}
					if zedIconBtn(c, icStop, "Stop Active Task", false).Clicked() {
						a.StopTask()
					}
				} else {
					if zedGhostBtn(c, icPlay, "Build", false).Label("Build Firmware").Tooltip(a.TipWithShortcut("Build Firmware", "pio.build")).Clicked() {
						a.RunBuild()
					}
					if zedGhostBtn(c, icFlask, "Test", false).Label("Run Unit Tests").Tooltip(a.TipWithShortcut("Run PlatformIO Unit Tests", "pio.test")).Clicked() {
						a.RunTests("")
					}
					// Subtle tinted Zed primary action for Upload (Hardware or Simulator)
					uploadTip := a.TipWithShortcut("Build & Upload Firmware to Board", "pio.upload")
					if a.IsSimulatorPort() {
						uploadTip = a.TipWithShortcut("Build & Flash Firmware to Lioslab Simulator", "pio.upload")
					}
					upBtn := ui.ButtonBase(c).
						Height(24).Padding(0, 8).Gap(5).Radius(4).
						Background(Colors.AccentBg).
						AlignItems(ui.Center).
						Cursor(ui.CursorPointer).
						Label("Upload Firmware").
						Tooltip(uploadTip)
					if upBtn.Hovered() {
						upBtn.Background(ui.RGBA(97, 175, 239, 0.25))
					}
					upBtn.Children(func() {
						ui.Icon(c, icUpload).FontSize(12).TextColor(Colors.Accent)
						ui.Text(c, "Upload").FontSize(11.5).FontWeight(500).TextColor(Colors.Accent).NoWrap()
					})
					if upBtn.Clicked() {
						a.RunUpload()
					}
				}

				if zedGhostBtn(c, icCpu, "Sim", a.Sim != nil && a.Sim.Running).Label("Toggle 2D Simulator").Tooltip(a.TipWithShortcut("Simulate Firmware in Lioslab 2D Workbench", "pio.simulate")).Clicked() {
					a.ToggleSimulate()
				}
				if zedGhostBtn(c, icTerminal, "Serial", a.SerialConnected).Label("Toggle Serial Monitor").Tooltip(a.TipWithShortcut("Toggle Serial Monitor", "serial.toggle")).Clicked() {
					a.ToggleSerial()
				}
				if zedGhostBtn(c, icBug, "Debug", a.DebugRunning).Label("Toggle Debugger").Tooltip(a.TipWithShortcut("Start / Stop Hardware GDB Debugger", "debug.toggle")).Clicked() {
					a.ToggleDebug()
				}
				if zedGhostBtn(c, icPackage, "Store", a.Cloud != nil && a.Cloud.StoreModalOpen).Tooltip("Browse & Publish Projects on store.lioslab.dev").Clicked() {
					a.OpenLioslabStoreModal(0)
				}
				if zedIconBtn(c, icShare, "Share Project on lioslab.dev", a.Cloud != nil && a.Cloud.ShareModalOpen).Clicked() {
					a.OpenShareProjectModal()
				}
				acctTip := "Sign in with Lioslab Account (Shared AI Credits & Store)"
				if a.Cloud != nil && a.Cloud.Authenticated && a.Cloud.User != nil {
					acctTip = fmt.Sprintf("%s (%s) — Lioslab Account & AI Credits", a.Cloud.User.Name, a.Cloud.User.Email)
				}
				if zedIconBtn(c, icUser, acctTip, a.Cloud != nil && (a.Cloud.AccountModalOpen || a.Cloud.Authenticated)).Clicked() {
					if a.Cloud != nil {
						a.Cloud.AccountModalOpen = true
						if a.Cloud.Authenticated {
							a.RefreshLioslabAccountAsync()
						}
					}
				}
				if zedGhostBtn(c, icSparkles, "AI", a.ShowAgentPanel).Label("Toggle AI Assistant").Tooltip(a.TipWithShortcut("Toggle AI Assistant (Lioslab AI / ACP / LiteLLM)", "view.agent")).Clicked() {
					a.ToggleAgentPanel()
				}
				if zedIconBtn(c, icCommand, a.TipWithShortcut("Command Palette", "palette.open"), a.Palette.Open).Clicked() {
					a.Palette.Open = true
				}
			})
		})
}

func (a *App) renderStatusBar(c *ui.Context) {
	errs, warns := a.DiagCounts()

	toggleSidebarMode := func(mode int) {
		if a.ShowSidebar && a.SidebarMode == mode {
			a.ShowSidebar = false
		} else {
			a.ShowSidebar = true
			a.SidebarMode = mode
			if mode == SidebarPlatformIO && a.PIOTab == PIOTabDevices {
				a.RefreshPorts()
			}
		}
	}

	ui.Row(c).
		FillWidth().
		Height(26).
		Padding(0, 6).
		Gap(4).
		AlignItems(ui.Center).
		Background(Colors.Chrome).
		BorderWidth(1, 0, 0, 0).
		BorderColor(Colors.Border).
		Shrink(0).
		Children(func() {
			// Zed-style left dock icons right inside the status bar!
			if zedIconBtn(c, icSidebar, "Project Explorer (⌘⇧E)", a.ShowSidebar && a.SidebarMode == SidebarExplorer).Clicked() {
				toggleSidebarMode(SidebarExplorer)
			}
			if zedIconBtn(c, icPackage, "Library Manager — Search & Install (⌘⇧L)", a.ShowSidebar && a.SidebarMode == SidebarPlatformIO && a.PIOTab == PIOTabLibraries).Clicked() {
				if a.ShowSidebar && a.SidebarMode == SidebarPlatformIO && a.PIOTab == PIOTabLibraries {
					a.ShowSidebar = false
				} else {
					a.OpenLibrariesQuick()
				}
			}
			if zedIconBtn(c, icCpu, "Boards, Platforms & Devices (⌘⇧H)", a.ShowSidebar && a.SidebarMode == SidebarPlatformIO && a.PIOTab != PIOTabLibraries).Clicked() {
				if a.ShowSidebar && a.SidebarMode == SidebarPlatformIO && a.PIOTab != PIOTabLibraries {
					a.ShowSidebar = false
				} else {
					a.OpenBoardsQuick()
				}
			}
			if zedIconBtn(c, icBlocks, "Extensions & Plugin API", a.ShowSidebar && a.SidebarMode == SidebarExtensions).Clicked() {
				toggleSidebarMode(SidebarExtensions)
			}

			// Diagnostics count pill (Zed style: icon + count)
			diagBtn := ui.ButtonBase(c).
				Height(22).Padding(0, 5).Gap(6).Radius(4).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Label("Diagnostics").
				Tooltip("Open Problems & Diagnostics Panel")
			if diagBtn.Hovered() {
				diagBtn.Background(Colors.SurfaceHov)
			}
			errCol := Colors.TextMuted
			if errs > 0 {
				errCol = Colors.Danger
			}
			warnCol := Colors.TextMuted
			if warns > 0 {
				warnCol = Colors.Warning
			}
			diagBtn.Children(func() {
				ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icErrorCircle).FontSize(11.5).TextColor(errCol)
					ui.Text(c, fmt.Sprintf("%d", errs)).FontSize(11).TextColor(errCol).NoWrap()
				})
				ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icWarnTri).FontSize(11.5).TextColor(warnCol)
					ui.Text(c, fmt.Sprintf("%d", warns)).FontSize(11).TextColor(warnCol).NoWrap()
				})
			})
			if diagBtn.Clicked() {
				a.ShowBottom = true
				a.BottomTab = BottomProblems
			}

			ui.Box(c).Width(1).Height(12).Background(Colors.Border)

			// Live activity indicator (like Zed's "Downloading json-language-server...") or LSP/PIO status
			if a.Activity.Active {
				label := a.Activity.Title
				if a.Activity.Detail != "" {
					label = a.Activity.Detail
				}
				actRow := ui.ButtonBase(c).Height(22).Padding(0, 6).Gap(5).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if actRow.Hovered() {
					actRow.Background(Colors.SurfaceHov)
				}
				actRow.Children(func() {
					ui.Spinner(c).FontSize(10.5).TextColor(Colors.Accent).Label(a.Activity.Title)
					ui.Text(c, label).FontSize(11).TextColor(Colors.Text).NoWrap()
					ui.Text(c, a.Activity.FormattedElapsed()).Font("monospace").FontSize(10.5).TextColor(Colors.TextDim).NoWrap()
				})
				if actRow.Clicked() {
					if a.Setup.Running {
						a.Setup.ModalOpen = true
					} else {
						a.ShowBottom = true
						a.BottomTab = BottomOutput
					}
				}
			} else {
				lspCol := Colors.TextMuted
				lspTip := "C/C++ Language Server (clangd — Optional) — Click to install or configure"
				if a.ClangdInstall.Installing {
					lspCol = Colors.Accent
					lspTip = "Installing clangd — Click to view progress"
				} else if strings.Contains(a.LSPStatus, "ready") {
					lspCol = Colors.Success
					lspTip = "clangd active — Click to inspect, restart, or manage"
				} else if !a.ClangdInstall.Status.Installed {
					lspTip = "clangd not installed (optional) — Click to enable full C/C++ autocomplete & go-to-definition"
				}
				lspBtn := ui.ButtonBase(c).
					Height(20).Padding(0, 5).Gap(4).Radius(4).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).
					Tooltip(lspTip)
				if lspBtn.Hovered() {
					lspBtn.Background(Colors.SurfaceHov)
				}
				lspBtn.Children(func() {
					if a.ClangdInstall.Installing {
						ui.Spinner(c).FontSize(10).TextColor(Colors.Accent).Label("Installing clangd")
						ui.Text(c, "Installing clangd…").FontSize(11).TextColor(Colors.Accent).NoWrap()
					} else {
						ui.Icon(c, icCheck).FontSize(11).TextColor(lspCol)
						ui.Text(c, a.LSPStatus).FontSize(11).TextColor(Colors.TextMuted).NoWrap()
					}
				})
				if lspBtn.Clicked() {
					a.OpenClangdSettings()
				}
				if a.PIOAvailable && a.PIOVersion != "" {
					ver := strings.Replace(a.PIOVersion, "PlatformIO Core, version ", "PIO ", 1)
					if zedGhostBtn(c, nil, ver, false).Tooltip("PlatformIO Core Runtime — Click to inspect or reinstall").Clicked() {
						a.OpenPIOInstaller()
					}
				} else if !a.PIOAvailable {
					missBtn := ui.ButtonBase(c).
						Height(20).Padding(0, 7).Gap(4).Radius(4).
						Background(Colors.WarningBg).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).
						Tooltip("PlatformIO Core not found — Click for 1-click install")
					missBtn.Children(func() {
						ui.Icon(c, icWarnTri).FontSize(11).TextColor(Colors.Warning)
						ui.Text(c, "Install PlatformIO").FontSize(10.5).FontWeight(600).TextColor(Colors.Warning).NoWrap()
					})
					if missBtn.Clicked() {
						a.OpenPIOInstaller()
					}
				}
			}

			ui.Box(c).Grow(1)

			// Right side: optional Update Available badge, Serial indicator, cursor, language, dock toggles
			if a.UpdateAvailableVersion != "" {
				if accentPill(c, "Update v"+strings.TrimPrefix(a.UpdateAvailableVersion, "v"), Colors.AccentBg, Colors.Accent, false).
					Tooltip("New lioside release available — click to inspect & install").Clicked() {
					a.CheckForUpdates()
				}
			}
			if a.SerialConnected {
				ui.Row(c).Gap(4).Padding(0, 5).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Width(6).Height(6).Radius(3).Background(Colors.Success)
					ui.Text(c, a.SerialStatus).FontSize(11).TextColor(Colors.Success).NoWrap()
				})
			}

			if tab := a.CurrentTab(); tab != nil && tab.Editor != nil {
				pos := tab.Editor.CursorPos()
				langName := "Plain Text"
				if l := tab.Editor.Buffer.Language(); l != nil {
					langName = l.Name
				}
				ui.Text(c, fmt.Sprintf("%d:%d", pos.Line+1, pos.Col+1)).Font("monospace").FontSize(11).TextColor(Colors.TextMuted).Padding(0, 4).NoWrap()
				ui.Text(c, langName).FontSize(11).TextColor(Colors.TextMuted).Padding(0, 4).NoWrap()
			}

			if zedIconBtn(c, icFileConfig, "Settings & Font Preferences (⌘,)", a.SettingsOpen).Clicked() {
				a.SettingsOpen = true
			}
			if zedIconBtn(c, icPanelBottom, "Toggle Bottom Dock (⌘J)", a.ShowBottom).Clicked() {
				a.ShowBottom = !a.ShowBottom
				a.SaveAppState()
			}
			if zedIconBtn(c, icPanelRight, a.TipWithShortcut("Toggle AI Assistant Panel", "view.agent"), a.ShowAgentPanel).Clicked() {
				a.ToggleAgentPanel()
			}
		})
}

func (a *App) paletteItems() []command.Item {
	hasProj := a.ProjectDir != ""
	hasTab := a.CurrentTab() != nil

	items := []command.Item{
		{ID: "app.settings", Title: "Open Settings & Font Preferences…", Detail: "Font family, size, line height, tab size, startup", Keywords: "settings preferences font size theme config", Shortcut: a.CmdShortcut("app.settings")},
		{ID: "app.check_updates", Title: "Check for Updates…", Detail: "Check GitHub Releases for newer signed lioside versions", Keywords: "update upgrade version release sparkle"},
		{ID: "app.keybindings", Title: "Configure Keybindings / Shortcuts…", Detail: "Customize any keyboard shortcut", Keywords: "shortcuts keybindings hotkeys remap keys"},
		{ID: "app.pio_install", Title: "PlatformIO: Install / Configure PlatformIO Core…", Detail: "1-click isolated installer or custom pio binary path", Keywords: "install setup platformio core runtime python pio"},
		{ID: "lsp.install_clangd", Title: "LSP: Install / Configure clangd (Optional C/C++ Autocomplete)…", Detail: "Optional 1-click LLVM clangd installer for macOS, Linux & Windows", Keywords: "lsp clangd install autocomplete intellisense c++ cpp language server"},
		{ID: "lsp.restart", Title: "LSP: Restart clangd Language Server", Detail: "Reload clangd and re-sync open C/C++ buffers", Keywords: "lsp clangd restart reload intellisense", Disabled: !hasProj},
		{ID: "lsp.uninstall_clangd", Title: "LSP: Remove Managed clangd", Detail: "Delete lioside's managed clangd files and revert to fallback/system", Keywords: "lsp clangd remove uninstall delete", Disabled: !a.ClangdInstall.Status.Managed},
		{ID: "view.agent", Title: "AI: Toggle AI Assistant Panel (ACP / LiteLLM)", Detail: "Antigravity, Claude Code, Codex, or LiteLLM Gateway", Keywords: "ai agent acp claude codex antigravity litellm assistant chat", Shortcut: a.CmdShortcut("view.agent")},
		{ID: "agent.settings", Title: "AI: Configure ACP Agents & LiteLLM Gateway…", Detail: "Set Base URL, API Key, Model, or custom ACP CLI", Keywords: "ai acp litellm openrouter gateway api key model"},
		{ID: "pio.simulate", Title: "Simulator: Run / Toggle Lioslab 2D Workbench", Detail: "Emulate MCU firmware with 2D board, parts, wiring & OLED/TFT", Keywords: "simulator sim lioslab wasm emulate board led oled tft", Shortcut: a.CmdShortcut("pio.simulate")},
		{ID: "sim.add_part", Title: "Simulator: Add 2D Component…", Detail: "Place LED, Button, Potentiometer, OLED, TFT, or Sensor", Keywords: "sim component part led button oled tft wire"},
		{ID: "sim.toggle_3d", Title: "Simulator: Toggle Optional 3D Studio", Detail: "Open or unload the lazy-loaded Three.js 3D robotics simulator", Keywords: "sim 3d robot studio three webview scene tsx"},
		{ID: "sim.export_vcd", Title: "Simulator: Export Logic Analyzer VCD", Detail: "Write sim_trace.vcd for GTKWave / PulseView", Keywords: "sim vcd logic analyzer waveform"},
		{ID: "lioslab.account", Title: "Lioslab: Account & Shared AI Credits…", Detail: "Sign in to lioslab.dev, check balance, or top up credits", Keywords: "lioslab login auth account credits billing topup"},
		{ID: "lioslab.share", Title: "Lioslab: Share Project Link…", Detail: "Create a short lioslab.dev/s/... link for code, 2D wiring & 3D scene", Keywords: "lioslab share link url export"},
		{ID: "lioslab.store", Title: "Lioslab: Browse Store & Library…", Detail: "Open or clone verified kits from store.lioslab.dev", Keywords: "lioslab store market catalog library clone"},
		{ID: "lioslab.publish", Title: "Lioslab: Publish Project to Store…", Detail: "Auto-verify and list this project on store.lioslab.dev", Keywords: "lioslab publish sell listing store marketplace"},
		{ID: "app.zoom_in", Title: "Editor: Increase Font Size", Detail: fmt.Sprintf("Current: %.0f px", a.Prefs.EditorFontSize), Keywords: "font zoom larger", Shortcut: a.CmdShortcut("editor.zoom_in")},
		{ID: "app.zoom_out", Title: "Editor: Decrease Font Size", Detail: fmt.Sprintf("Current: %.0f px", a.Prefs.EditorFontSize), Keywords: "font zoom smaller", Shortcut: a.CmdShortcut("editor.zoom_out")},
		{ID: "app.lvgl_fix", Title: "LVGL: Generate include/lv_conf.h & Build Flags", Detail: "Enable LVGL configuration automatically", Keywords: "lvgl lv_conf.h fix setup", Disabled: !hasProj},
		{ID: "project.new", Title: "New Embedded Project…", Detail: "Create PlatformIO workspace & auto-install deps", Keywords: "create init scaffold board esp32 arduino", Shortcut: a.CmdShortcut("project.new")},
		{ID: "project.open", Title: "Open Project Folder…", Detail: "Browse local directory", Keywords: "workspace load folder", Shortcut: a.CmdShortcut("project.open")},
		{ID: "file.new", Title: "New File in Workspace…", Detail: "Create C/C++/header file", Keywords: "add file cpp h", Disabled: !hasProj},
		{ID: "file.save", Title: "Save Active File", Detail: "Write buffer to disk", Keywords: "write persist", Shortcut: a.CmdShortcut("file.save"), Disabled: !hasTab},
		{ID: "pio.build", Title: "PlatformIO: Build Firmware", Detail: "Compile active environment", Keywords: "compile run build", Shortcut: a.CmdShortcut("pio.build"), Disabled: !hasProj},
		{ID: "pio.upload", Title: "PlatformIO: Upload / Flash Firmware", Detail: "Flash to " + a.SelectedPort, Keywords: "flash deploy burn upload", Shortcut: a.CmdShortcut("pio.upload"), Disabled: !hasProj},
		{ID: "pio.test", Title: "PlatformIO: Run All Unit Tests", Detail: "Execute pio test on active environment", Keywords: "test unity gtest run tests", Shortcut: a.CmdShortcut("pio.test"), Disabled: !hasProj},
		{ID: "pio.test.new", Title: "PlatformIO: Create Starter Unit Test", Detail: "Generate test/test_basic/test_main.cpp (Unity)", Keywords: "new test unity scaffold", Disabled: !hasProj},
		{ID: "pio.clean", Title: "PlatformIO: Clean Build Artifacts", Detail: "Remove .pio build files", Keywords: "clean reset", Disabled: !hasProj},
		{ID: "pio.compiledb", Title: "LSP: Generate compile_commands.json", Detail: "Index headers for clangd IntelliSense", Keywords: "lsp clangd intellisense compiledb", Disabled: !hasProj},
		{ID: "serial.toggle", Title: "Serial Monitor: Connect / Disconnect", Detail: fmt.Sprintf("%s @ %s baud", a.SelectedPort, a.SelectedBaud), Keywords: "uart monitor tty usb", Shortcut: a.CmdShortcut("serial.toggle")},
		{ID: "serial.refresh", Title: "Serial: Refresh USB / UART Ports", Detail: "Rescan connected hardware", Keywords: "ports devices scan"},
		{ID: "serial.reset", Title: "Serial: Reset Target Board (RTS/DTR)", Detail: "Hardware reboot via modem lines", Keywords: "reboot reset esp32 arduino", Disabled: !a.SerialConnected},
		{ID: "debug.toggle", Title: "Debugger: Start / Stop GDB Session", Detail: "PlatformIO hardware debug", Keywords: "gdb jtag stlink openocd debug", Shortcut: a.CmdShortcut("debug.toggle"), Disabled: !hasProj},
		{ID: "view.boards", Title: "Open Board Manager", Detail: "Browse & add embedded boards", Keywords: "boards esp32 stm32 rp2040 arduino", Shortcut: a.CmdShortcut("view.boards")},
		{ID: "view.platforms", Title: "Open Platform Manager", Detail: "Install/remove PlatformIO platforms", Keywords: "platforms toolchains espressif32 atmelavr"},
		{ID: "view.libraries", Title: "Open Library Manager", Detail: "Search & install PlatformIO libraries", Keywords: "libraries packages registry lib_deps", Shortcut: a.CmdShortcut("view.libraries")},
		{ID: "view.devices", Title: "Open Connected Devices", Detail: "Inspect USB/serial hardware", Keywords: "devices usb serial"},
		{ID: "view.extensions", Title: "Open Extensions & API", Detail: "Inspect loaded plugins and panels", Keywords: "plugins extensions api"},
		{ID: "view.sidebar", Title: "Toggle Left Sidebar", Detail: "Show or hide explorer dock", Keywords: "dock panel sidebar", Shortcut: a.CmdShortcut("view.sidebar")},
		{ID: "view.bottom", Title: "Toggle Bottom Dock", Detail: "Output, Serial, Debug, Problems", Keywords: "terminal console output dock", Shortcut: a.CmdShortcut("view.bottom")},
		{ID: "view.minimap", Title: "Toggle Relative Line Numbers", Detail: "Switch absolute / relative gutter numbers", Keywords: "line numbers relative gutter"},
		{ID: "view.diff", Title: "Toggle Editor / Diff View", Detail: "Inspect unsaved changes", Keywords: "diff changes"},
		{ID: "view.wrap", Title: "Toggle Soft Wrap", Detail: "Wrap long lines in editor", Keywords: "wrap soft"},
	}

	for _, rec := range a.Prefs.RecentProjects {
		items = append(items, command.Item{
			ID:       "recent:" + rec,
			Title:    "Recent Project: " + filepath.Base(rec),
			Detail:   rec,
			Keywords: "recent workspace open " + filepath.Base(rec),
		})
	}

	for _, cmd := range a.Registry.Commands() {
		title := cmd.Title
		if cmd.Category != "" {
			title = cmd.Category + ": " + title
		}
		items = append(items, command.Item{
			ID:       "extcmd:" + cmd.ID,
			Title:    title,
			Detail:   cmd.Detail,
			Keywords: cmd.Keywords,
		})
	}
	return items
}

func (a *App) dispatchCommand(id string) {
	if strings.HasPrefix(id, "extcmd:") {
		cmdID := strings.TrimPrefix(id, "extcmd:")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_, err := a.Registry.RunCommand(ctx, cmdID)
			if err != nil {
				a.queueToast("Extension Command Failed", err.Error(), true)
			}
		}()
		return
	}

	if strings.HasPrefix(id, "recent:") {
		a.OpenProject(strings.TrimPrefix(id, "recent:"))
		return
	}

	switch id {
	case "app.settings":
		a.SettingsTab = 0
		a.SettingsOpen = true
	case "app.check_updates":
		a.CheckForUpdates()
	case "app.keybindings":
		a.SettingsTab = 1
		a.SettingsOpen = true
	case "app.pio_install":
		a.OpenPIOInstaller()
	case "lsp.install_clangd":
		a.OpenClangdSettings()
	case "lsp.restart":
		a.RestartLSPAsync()
	case "lsp.uninstall_clangd":
		a.UninstallClangdAsync()
	case "app.zoom_in":
		a.Prefs.EditorFontSize = min(24, a.Prefs.EditorFontSize+1)
		a.ApplyEditorPrefs()
	case "app.zoom_out":
		a.Prefs.EditorFontSize = max(9, a.Prefs.EditorFontSize-1)
		a.ApplyEditorPrefs()
	case "app.lvgl_fix":
		if created, err := pio.EnsureLVGLConfig(a.ProjectDir, a.ActiveEnv); err != nil {
			a.queueToast("LVGL Setup Failed", err.Error(), true)
		} else {
			a.ReloadWorkspace()
			if created {
				a.queueToast("LVGL Configured", "Created include/lv_conf.h & updated platformio.ini.", false)
			} else {
				a.queueToast("LVGL Flags Updated", "Ensured -DLV_CONF_INCLUDE_SIMPLE & -Iinclude.", false)
			}
			a.RunCompileDB()
		}
	case "project.new":
		a.NewProjOpen = true
	case "project.open":
		a.OpenFolderDialog()
	case "file.new":
		a.NewFileName = "src/"
		a.NewFileOpen = true
	case "file.save":
		a.SaveActiveFile()
	case "pio.build":
		a.RunBuild()
	case "pio.upload":
		a.RunUpload()
	case "pio.test":
		a.RunTests("")
	case "pio.test.new":
		a.CreateStarterTestFile()
	case "pio.clean":
		a.RunClean()
	case "pio.compiledb":
		a.RunCompileDB()
	case "serial.toggle":
		a.ToggleSerial()
	case "serial.refresh":
		a.RefreshPorts()
	case "serial.reset":
		a.ResetBoard()
	case "debug.toggle":
		a.ToggleDebug()
	case "view.boards":
		a.ShowSidebar = true
		a.SidebarMode = SidebarPlatformIO
		a.PIOTab = PIOTabBoards
	case "view.platforms":
		a.ShowSidebar = true
		a.SidebarMode = SidebarPlatformIO
		a.PIOTab = PIOTabPlatforms
		a.RefreshPlatformsAsync()
	case "view.libraries":
		a.ShowSidebar = true
		a.SidebarMode = SidebarPlatformIO
		a.PIOTab = PIOTabLibraries
	case "view.devices":
		a.ShowSidebar = true
		a.SidebarMode = SidebarPlatformIO
		a.PIOTab = PIOTabDevices
		a.RefreshPorts()
	case "view.extensions":
		a.ShowSidebar = true
		a.SidebarMode = SidebarExtensions
	case "view.sidebar":
		a.ShowSidebar = !a.ShowSidebar
	case "view.bottom":
		a.ShowBottom = !a.ShowBottom
	case "view.agent":
		a.ToggleAgentPanel()
	case "agent.settings":
		a.ShowAgentPanel = true
		a.RefreshAgentProviders()
		a.Agent.SettingsOpen = true
	case "pio.simulate":
		a.ToggleSimulate()
	case "sim.add_part":
		a.OpenSimulator()
		a.Sim.AddModalOpen = true
	case "sim.toggle_3d":
		a.ToggleSim3D()
	case "sim.export_vcd":
		a.ExportSimVCD()
	case "lioslab.account":
		if a.Cloud != nil {
			a.Cloud.AccountModalOpen = true
			a.RefreshLioslabAccountAsync()
		}
	case "lioslab.share":
		a.OpenShareProjectModal()
	case "lioslab.store":
		a.OpenLioslabStoreModal(0)
	case "lioslab.publish":
		a.OpenLioslabStoreModal(2)
	case "view.minimap":
		a.ShowMinimap = !a.ShowMinimap
	case "view.diff":
		a.ShowDiff = !a.ShowDiff
	case "view.wrap":
		a.SoftWrap = !a.SoftWrap
		for _, t := range a.Tabs {
			t.Editor.SoftWrap = a.SoftWrap
			t.Diff.Wrap = a.SoftWrap
		}
	}
}

func shortRelPath(root, file string) string {
	if root != "" {
		if r, err := filepath.Rel(root, file); err == nil {
			return r
		}
	}
	return filepath.Base(file)
}

// renderProjectSwitcher shows the active project name in the titlebar and opens a Zed-style
// popover with Recent Projects, Open Folder, and New Project actions.
func (a *App) renderProjectSwitcher(c *ui.Context) {
	label := "lioside"
	if a.ProjectName != "" {
		label = a.ProjectName
	}
	const (
		actNew  = "__new__"
		actOpen = "__open__"
	)
	chosen := a.ProjectDir
	sel := ui.SelectBase(c, &chosen)
	sel.Trigger.
		Height(24).
		Padding(0, 6).
		Gap(5).
		Radius(4).
		AlignItems(ui.Center).
		Cursor(ui.CursorPointer).
		Label("Switch Workspace").
		Tooltip("Switch Recent Project or Open Folder (⌘O)")
	if sel.Trigger.Hovered() || sel.Open() {
		sel.Trigger.Background(Colors.SurfaceHov)
	}
	sel.Trigger.Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(Colors.Text).NoWrap()
		ui.Icon(c, icChevronDown).FontSize(10).TextColor(Colors.TextDim)
	})
	sel.Popup(func(panel ui.Element) {
		panel.
			Padding(4).
			MinWidth(240).
			MaxHeight(320).
			Radius(6).
			Background(Colors.Surface).
			Border(1, Colors.Border).
			Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.42))

		if len(a.Prefs.RecentProjects) > 0 {
			ui.Text(c, "RECENT PROJECTS").FontSize(9.5).FontWeight(700).TextColor(Colors.TextDim).Padding(4, 8, 2, 8)
			for _, rec := range a.Prefs.RecentProjects {
				p := rec
				it := sel.Item(p).FillWidth().Padding(5, 8).Radius(4).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if it.Hovered() || p == a.ProjectDir {
					it.Background(Colors.Selected)
				}
				fg := Colors.Text
				if p == a.ProjectDir {
					fg = Colors.Accent
				}
				it.Children(func() {
					ui.Icon(c, icFolder).FontSize(11.5).TextColor(fg)
					ui.Column(c).Grow(1).Children(func() {
						ui.Text(c, filepath.Base(p)).FontSize(11.5).FontWeight(500).TextColor(fg).NoWrap()
						ui.Text(c, p).FontSize(9.5).TextColor(Colors.TextDim).NoWrap()
					})
				})
			}
			ui.Box(c).FillWidth().Height(1).Background(Colors.BorderSub).Margin(4, 0)
		}

		newItem := sel.Item(actNew).FillWidth().Padding(5, 8).Radius(4).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if newItem.Hovered() {
			newItem.Background(Colors.Selected)
		}
		newItem.Children(func() {
			ui.Icon(c, icFolderAdd).FontSize(12).TextColor(Colors.Accent)
			ui.Text(c, "New Embedded Project…").FontSize(11.5).TextColor(Colors.Text).NoWrap()
		})

		openItem := sel.Item(actOpen).FillWidth().Padding(5, 8).Radius(4).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if openItem.Hovered() {
			openItem.Background(Colors.Selected)
		}
		openItem.Children(func() {
			ui.Icon(c, icOpenFolder).FontSize(12).TextColor(Colors.TextMuted)
			ui.Text(c, "Open Folder…").FontSize(11.5).TextColor(Colors.Text).NoWrap()
		})
	})

	if sel.Trigger.Changed() {
		switch chosen {
		case actNew:
			a.NewProjOpen = true
		case actOpen:
			a.OpenFolderDialog()
		default:
			if chosen != "" && chosen != a.ProjectDir {
				a.OpenProject(chosen)
			}
		}
	}
}

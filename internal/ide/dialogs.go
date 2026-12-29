package ide

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/liostech/lioside/assets"
	"github.com/liostech/lioside/internal/config"
	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/serial"
)

func (a *App) renderDialogs(c *ui.Context) {
	// 1. New Embedded Project Modal
	ui.Modal(c, &a.NewProjOpen, func() {
		ui.Column(c).Width(480).Gap(12).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "New Embedded Project").FontSize(15).Bold().TextColor(Colors.Text).Grow(1)
				statusChip(c, "Auto-Install & LSP", Colors.AccentBg, Colors.Accent)
			})
			ui.Text(c, "Automatically installs the board's platform, compiler toolchain, framework SDK, and indexes clangd autocomplete.").
				FontSize(11.5).TextColor(Colors.TextMuted)

			fieldLabel(c, "Project Name")
			nameInp := ui.TextInput(c, &a.NewProjName).Placeholder("my-arduino-app").FillWidth().AutoFocus()
			if nameInp.Submitted() {
				a.CreateProjectFromModal()
			}

			fieldLabel(c, "Parent Folder")
			ui.TextInput(c, &a.NewProjParent).Placeholder("/Users/.../lioside").FillWidth()

			// Quick board presets row
			fieldLabel(c, "Target Board ID")
			ui.TextInput(c, &a.NewProjBoard).Placeholder("uno, esp32dev, esp32-s3-devkitc-1, pico, blackpill_f411ce…").FillWidth()
			ui.Row(c).FillWidth().Gap(4).Children(func() {
				presets := []string{"uno", "esp32dev", "esp32-s3-devkitc-1", "pico", "blackpill_f411ce"}
				for _, bid := range presets {
					id := bid
					if compactBtn(c, id, a.NewProjBoard == id).Clicked() {
						a.NewProjBoard = id
					}
				}
			})

			ui.Row(c).FillWidth().Gap(10).Children(func() {
				ui.Column(c).Grow(1).Gap(4).Children(func() {
					fieldLabel(c, "Framework")
					zedSelect(c, &a.NewProjFramework, []string{"arduino", "espidf", "stm32cube", "zephyr", "cmsis", "baremetal"}, nil, "Select Framework").
						FillWidth().Height(28).Background(Colors.Surface).Border(1, Colors.Border)
				})
				ui.Column(c).Grow(1).Gap(4).Children(func() {
					fieldLabel(c, "Starter Template")
					zedSelect(c, &a.NewProjTemplate, []string{"blink", "serial", "sensor", "empty"}, nil, "Select Starter Template").
						FillWidth().Height(28).Background(Colors.Surface).Border(1, Colors.Border)
				})
				ui.Column(c).Width(110).Gap(4).Children(func() {
					fieldLabel(c, "Baud Speed")
					zedSelect(c, &a.NewProjBaud, a.BaudOptions, nil, "Select Monitor Baud Speed").
						FillWidth().Height(28).Background(Colors.Surface).Border(1, Colors.Border)
				})
			})

			ui.Text(c, "Platform to install: "+pio.InferPlatformForBoard(a.NewProjBoard)+" (compiler + SDK + clangd index)").
				FontSize(11).TextColor(Colors.TextDim)

			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).PaddingTop(6).Children(func() {
				if compactBtn(c, "Cancel", false).Padding(6, 14).Clicked() {
					a.NewProjOpen = false
				}
				if accentPill(c, "Create & Install Dependencies", Colors.Accent, ui.RGB(14, 18, 24), false).Padding(6, 16).Clicked() {
					a.CreateProjectFromModal()
				}
			})
		})
	})

	// 2. Live Project Provisioning Progress Modal
	ui.Modal(c, &a.Setup.ModalOpen, func() {
		a.renderProjectSetupModal(c)
	})

	// 3. New File Modal (Zed-clean)
	ui.DialogBase(c, &a.NewFileOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.48)).AlignItems(ui.Center).Justify(ui.Center)
		panel.Width(420).Radius(8).Background(Colors.EditorBg).Border(1, Colors.Border).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.5)).
			Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					ui.Row(c).FillWidth().Height(38).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).
						Background(Colors.Chrome).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
						Children(func() {
							ui.Icon(c, icFilePlus).FontSize(14).TextColor(Colors.Accent)
							ui.Text(c, "New File").FontSize(13).FontWeight(600).TextColor(Colors.Text).Grow(1)
							if zedIconBtn(c, icClose, "Cancel (Esc)", false).Clicked() {
								a.NewFileOpen = false
							}
						})
					ui.Column(c).FillWidth().Padding(14).Gap(8).Children(func() {
						fieldLabel(c, "Relative path (e.g. src/sensor.cpp or include/pins.h)")
						inp := ui.TextInput(c, &a.NewFileName).Placeholder("src/sensor.cpp").FillWidth().AutoFocus()
						if inp.Submitted() {
							a.CreateFileFromModal()
						}
					})
					ui.Row(c).FillWidth().Padding(10, 14).Justify(ui.End).Gap(8).
						Background(Colors.Chrome).BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
						Children(func() {
							if zedGhostBtn(c, nil, "Cancel", false).Clicked() {
								a.NewFileOpen = false
							}
							if accentPill(c, "Create File", Colors.Accent, ui.RGB(20, 24, 30), false).Padding(0, 14).Clicked() {
								a.CreateFileFromModal()
							}
						})
				})
			})
	})

	// 3b. New Folder Modal
	ui.DialogBase(c, &a.NewFolderOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.48)).AlignItems(ui.Center).Justify(ui.Center)
		panel.Width(420).Radius(8).Background(Colors.EditorBg).Border(1, Colors.Border).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.5)).
			Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					ui.Row(c).FillWidth().Height(38).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).
						Background(Colors.Chrome).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
						Children(func() {
							ui.Icon(c, icFolderAdd).FontSize(14).TextColor(Colors.Accent)
							ui.Text(c, "New Folder").FontSize(13).FontWeight(600).TextColor(Colors.Text).Grow(1)
							if zedIconBtn(c, icClose, "Cancel (Esc)", false).Clicked() {
								a.NewFolderOpen = false
							}
						})
					ui.Column(c).FillWidth().Padding(14).Gap(8).Children(func() {
						fieldLabel(c, "Relative folder path (e.g. src/drivers or include/hal)")
						inp := ui.TextInput(c, &a.NewFolderName).Placeholder("src/drivers").FillWidth().AutoFocus()
						if inp.Submitted() {
							a.CreateFolderFromModal()
						}
					})
					ui.Row(c).FillWidth().Padding(10, 14).Justify(ui.End).Gap(8).
						Background(Colors.Chrome).BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
						Children(func() {
							if zedGhostBtn(c, nil, "Cancel", false).Clicked() {
								a.NewFolderOpen = false
							}
							if accentPill(c, "Create Folder", Colors.Accent, ui.RGB(20, 24, 30), false).Padding(0, 14).Clicked() {
								a.CreateFolderFromModal()
							}
						})
				})
			})
	})

	// 3c. Rename File / Folder Modal
	ui.DialogBase(c, &a.RenameOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.48)).AlignItems(ui.Center).Justify(ui.Center)
		panel.Width(440).Radius(8).Background(Colors.EditorBg).Border(1, Colors.Border).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.5)).
			Children(func() {
				kind := "File"
				if a.RenameIsDir {
					kind = "Folder"
				}
				ui.Column(c).FillWidth().Children(func() {
					ui.Row(c).FillWidth().Height(38).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).
						Background(Colors.Chrome).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
						Children(func() {
							ui.Icon(c, icEdit).FontSize(13.5).TextColor(Colors.Accent)
							ui.Text(c, "Rename "+kind).FontSize(13).FontWeight(600).TextColor(Colors.Text).Grow(1)
							if zedIconBtn(c, icClose, "Cancel (Esc)", false).Clicked() {
								a.RenameOpen = false
							}
						})
					ui.Column(c).FillWidth().Padding(14).Gap(8).Children(func() {
						fieldLabel(c, "New relative path inside workspace (supports moving folders too)")
						inp := ui.TextInput(c, &a.RenameNewName).FillWidth().AutoFocus()
						if inp.Submitted() {
							a.RenameFromModal()
						}
					})
					ui.Row(c).FillWidth().Padding(10, 14).Justify(ui.End).Gap(8).
						Background(Colors.Chrome).BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
						Children(func() {
							if zedGhostBtn(c, nil, "Cancel", false).Clicked() {
								a.RenameOpen = false
							}
							if accentPill(c, "Rename", Colors.Accent, ui.RGB(20, 24, 30), false).Padding(0, 14).Clicked() {
								a.RenameFromModal()
							}
						})
				})
			})
	})

	// 3d. Delete File / Folder Confirmation Modal
	ui.DialogBase(c, &a.DeleteOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.52)).AlignItems(ui.Center).Justify(ui.Center)
		panel.Width(420).Radius(8).Background(Colors.EditorBg).Border(1, ui.RGBA(224, 108, 117, 0.45)).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				kind := "file"
				if a.DeleteIsDir {
					kind = "folder and all its contents"
				}
				rel := shortRelPath(a.ProjectDir, a.DeleteTargetPath)
				ui.Column(c).FillWidth().Children(func() {
					ui.Row(c).FillWidth().Height(38).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).
						Background(Colors.Chrome).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
						Children(func() {
							ui.Icon(c, icTrash).FontSize(13.5).TextColor(Colors.Danger)
							ui.Text(c, "Confirm Delete").FontSize(13).FontWeight(600).TextColor(Colors.Text).Grow(1)
							if zedIconBtn(c, icClose, "Cancel (Esc)", false).Clicked() {
								a.DeleteOpen = false
							}
						})
					ui.Column(c).FillWidth().Padding(14).Gap(8).Children(func() {
						ui.Text(c, fmt.Sprintf("Permanently delete this %s?", kind)).FontSize(12).TextColor(Colors.Text)
						ui.Box(c).FillWidth().Padding(8, 10).Radius(5).Background(Colors.Dock).Border(1, Colors.Border).Children(func() {
							ui.Text(c, rel).Font(a.MonoFont()).FontSize(11.5).TextColor(Colors.Danger)
						})
					})
					ui.Row(c).FillWidth().Padding(10, 14).Justify(ui.End).Gap(8).
						Background(Colors.Chrome).BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
						Children(func() {
							if zedGhostBtn(c, nil, "Cancel", false).Clicked() {
								a.DeleteOpen = false
							}
							if accentPill(c, "Delete", Colors.Danger, ui.RGB(20, 24, 30), false).Padding(0, 16).Clicked() {
								a.ConfirmDelete()
							}
						})
				})
			})
	})

	// 4. Settings & Font Preferences Modal (Cmd+,) — Zed-clean single-column row layout
	ui.DialogBase(c, &a.SettingsOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.48)).AlignItems(ui.Center).Justify(ui.Center)
		panel.
			Width(520).
			Radius(8).
			Background(Colors.EditorBg).
			Border(1, Colors.Border).
			Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				a.renderSettingsModal(c)
			})
	})

	// 5. 1-Click PlatformIO Core Setup / Runtime Modal
	ui.DialogBase(c, &a.PIOInstall.ModalOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.52)).AlignItems(ui.Center).Justify(ui.Center)
		panel.
			Width(520).
			Radius(8).
			Background(Colors.EditorBg).
			Border(1, Colors.Border).
			Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				a.renderPIOInstallModal(c)
			})
	})

	// 6. AI Assistant Settings (ACP v1 & LiteLLM Gateway)
	a.renderAgentSettingsDialog(c)

	// 7. 2D Simulator Add Component Dialog
	a.renderAddSimComponentDialog(c)
	a.renderBoardPinoutDialog(c)

	// 8. Linux 1-Click USB Port Permission Auto-Fix Dialog
	a.renderUSBPermDialog(c)

	// 9. Lioslab Cloud Account / Credits, Share, and Store Modals
	a.renderLioslabModals(c)
}

func (a *App) renderPIOInstallModal(c *ui.Context) {
	st := &a.PIOInstall
	ui.Column(c).FillWidth().Children(func() {
		// Clean Zed header
		ui.Row(c).FillWidth().Height(42).Padding(0, 12, 0, 16).Gap(8).AlignItems(ui.Center).
			Background(Colors.Chrome).
			BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
			Children(func() {
				ui.Image(c, assets.IconSVG()).Width(18).Height(18)
				ui.Text(c, "PlatformIO Core Runtime").FontSize(13).FontWeight(600).TextColor(Colors.Text).Grow(1)
				if a.PIOAvailable {
					statusChip(c, "Installed", Colors.SuccessBg, Colors.Success)
				} else if st.Running {
					statusChip(c, "Installing…", Colors.AccentBg, Colors.Accent)
				} else {
					statusChip(c, "Setup Required", Colors.WarningBg, Colors.Warning)
				}
				if !st.Running {
					if zedIconBtn(c, icClose, "Close (Esc)", false).Clicked() {
						st.ModalOpen = false
					}
				}
			})

		ui.Column(c).FillWidth().Padding(16).Gap(12).Children(func() {
			if st.Running || st.Done || st.Failed {
				// Live 3-step install progress view
				ui.Column(c).FillWidth().Padding(10).Gap(7).Radius(6).
					Background(Colors.Dock).Border(1, Colors.Border).
					Children(func() {
						for i, step := range st.Steps {
							ui.Row(c).Key(i).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
								switch step.Status {
								case StepDone:
									ui.Icon(c, icCheck).FontSize(12).TextColor(Colors.Success)
								case StepRunning:
									ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label(step.Title)
								case StepFailed:
									ui.Icon(c, icErrorCircle).FontSize(12).TextColor(Colors.Danger)
								default:
									ui.Text(c, "○").FontSize(11).TextColor(Colors.TextDim)
								}
								ui.Text(c, step.Title).FontSize(12).FontWeight(map[bool]int{true: 600, false: 400}[step.Status == StepRunning]).TextColor(Colors.Text)
								ui.Box(c).Grow(1)
								ui.Text(c, step.Detail).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
							})
						}
					})

				if st.Running {
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
							ui.Text(c, "Installing into ~/.platformio/penv (isolated, no sudo)…").FontSize(11.5).TextColor(Colors.TextMuted).Grow(1)
							ui.Text(c, a.Activity.FormattedElapsed()).Font(a.MonoFont()).FontSize(11).TextColor(Colors.TextDim)
						})
						ui.Progress(c, st.Progress).TextColor(Colors.Accent).Background(Colors.Surface).Height(4).FillWidth().Label("PlatformIO install progress")
					})
				} else if st.Done {
					ui.Row(c).FillWidth().Padding(10).Gap(8).Radius(6).
						Background(Colors.SuccessBg).Border(1, ui.RGBA(152, 195, 121, 0.35)).AlignItems(ui.Center).
						Children(func() {
							ui.Icon(c, icCheck).FontSize(14).TextColor(Colors.Success)
							ui.Text(c, "PlatformIO Core installed and verified ("+a.PIOVersion+") — ready to build & flash!").
								FontSize(11.5).FontWeight(500).TextColor(Colors.Success)
						})
				} else if st.Failed {
					ui.Column(c).FillWidth().Padding(10).Gap(4).Radius(6).
						Background(Colors.DangerBg).Border(1, ui.RGBA(224, 108, 117, 0.4)).
						Children(func() {
							ui.Text(c, "Installation failed:").FontSize(11.5).Bold().TextColor(Colors.Danger)
							ui.Text(c, st.ErrMsg).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.Text)
						})
				}

				if len(st.Logs) > 0 {
					ui.Column(c).FillWidth().Padding(8, 10).Gap(2).Radius(6).
						Background(Colors.Chrome).Border(1, Colors.Border).
						Children(func() {
							for i, ln := range st.Logs {
								ui.Text(c, ln).Key(i).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextMuted)
							}
						})
				}
			} else {
				// Clean 1-click onboarding / runtime status view
				if a.PIOAvailable {
					ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Radius(6).
						Background(Colors.SuccessBg).Border(1, ui.RGBA(152, 195, 121, 0.35)).
						Children(func() {
							ui.Text(c, a.PIOVersion).FontSize(12).FontWeight(600).TextColor(Colors.Success)
							ui.Text(c, a.PIO.Binary()).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextMuted)
						})
				} else {
					ui.Text(c, "lioside uses PlatformIO Core to compile firmware, flash boards, run unit tests, and manage SDK libraries. Click Install below to set it up automatically in an isolated ~/.platformio environment — no terminal or sudo required.").
						FontSize(12).TextColor(Colors.TextMuted)
				}

				// System preflight checks card
				ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Radius(6).
					Background(Colors.Dock).Border(1, Colors.Border).
					Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
							ui.Text(c, "SYSTEM PREFLIGHT").FontSize(10).FontWeight(700).TextColor(Colors.TextDim).Grow(1)
							if !st.PreflightLoading {
								if compactBtn(c, "Re-check", false).Tooltip("Re-scan Python 3 & PlatformIO paths").Clicked() {
									a.RefreshPIOPreflightAsync()
								}
							}
						})
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							if st.PreflightLoading {
								ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label("Checking Python 3")
								ui.Text(c, "Checking Python 3 environment…").FontSize(11.5).TextColor(Colors.TextMuted)
							} else if st.Preflight.HasPython {
								ui.Icon(c, icCheck).FontSize(12).TextColor(Colors.Success)
								ui.Text(c, st.Preflight.PythonVersion).FontSize(11.5).TextColor(Colors.Text)
								ui.Box(c).Grow(1)
								ui.Text(c, st.Preflight.PythonPath).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextDim)
							} else if st.Preflight.CanAutoPython {
								ui.Icon(c, icCheck).FontSize(12).TextColor(Colors.Accent)
								ui.Text(c, "Portable Python 3.12 (Auto-install)").FontSize(11.5).TextColor(Colors.Text)
								ui.Box(c).Grow(1)
								ui.Text(c, "Isolated ~21 MB, no manual setup").Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextDim)
							} else if st.Preflight.HasBrew {
								ui.Icon(c, icCheck).FontSize(12).TextColor(Colors.Warning)
								ui.Text(c, "Homebrew fallback ready").FontSize(11.5).TextColor(Colors.Text)
								ui.Box(c).Grow(1)
								ui.Text(c, st.Preflight.BrewPath).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextDim)
							} else {
								ui.Icon(c, icErrorCircle).FontSize(12).TextColor(Colors.Danger)
								ui.Text(c, "Python 3.6+ not found on PATH").FontSize(11.5).TextColor(Colors.Danger).Grow(1)
								if compactBtn(c, "Get Python 3…", false).Tooltip("Open python.org downloads").Clicked() {
									openExternalURL("https://www.python.org/downloads/")
								}
							}
						})
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icFolder).FontSize(12).TextColor(Colors.TextMuted)
							ui.Text(c, "Isolated install target").FontSize(11.5).TextColor(Colors.TextMuted)
							ui.Box(c).Grow(1)
							ui.Text(c, st.Preflight.TargetPath).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextDim)
						})
					})

				// Optional custom binary path input
				if st.CustomPathMode {
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						fieldLabel(c, "Custom PlatformIO CLI Binary Path (e.g. ~/.platformio/penv/bin/pio)")
						ui.Row(c).FillWidth().Gap(6).Children(func() {
							inp := ui.TextInput(c, &st.CustomPath).Placeholder("/path/to/pio").Grow(1)
							if inp.Submitted() {
								a.ApplyCustomPIOPath()
							}
							if accentPill(c, "Verify & Use", Colors.AccentBg, Colors.Accent, false).Clicked() {
								a.ApplyCustomPIOPath()
							}
						})
					})
				}
			}
		})

		// Clean Zed footer
		ui.Row(c).FillWidth().Padding(10, 16).Gap(8).AlignItems(ui.Center).
			Background(Colors.Chrome).
			BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
			Children(func() {
				if st.Running {
					if zedGhostBtn(c, nil, "Run in Background", false).Clicked() {
						st.ModalOpen = false
					}
					ui.Box(c).Grow(1)
					if accentPill(c, "Cancel Install", Colors.DangerBg, Colors.Danger, false).Padding(0, 14).Clicked() {
						a.CancelPIOInstall()
					}
				} else if st.Done {
					ui.Box(c).Grow(1)
					if accentPill(c, "Get Started →", Colors.Accent, ui.RGB(20, 24, 30), false).Padding(0, 18).Clicked() {
						st.Done = false
						st.ModalOpen = false
					}
				} else {
					if zedGhostBtn(c, icFolder, "Use Existing Path…", st.CustomPathMode).Tooltip("Point lioside to a custom pio binary").Clicked() {
						st.CustomPathMode = !st.CustomPathMode
					}
					ui.Box(c).Grow(1)
					if zedGhostBtn(c, nil, "Later", false).Clicked() {
						st.ModalOpen = false
					}
					btnLbl := "Install PlatformIO Core"
					if a.PIOAvailable {
						btnLbl = "Reinstall / Update Core"
					}
					if accentPill(c, btnLbl, Colors.Accent, ui.RGB(20, 24, 30), false).Padding(0, 16).Clicked() {
						a.StartPIOInstall()
					}
				}
			})
	})
}

func (a *App) renderSettingsModal(c *ui.Context) {
	settingRow := func(title, desc string, right func()) {
		ui.Row(c).FillWidth().Padding(9, 16).Gap(12).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
			Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(Colors.Text).NoWrap()
					if desc != "" {
						ui.Text(c, desc).FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
					}
				})
				ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(right)
			})
	}

	pillChoice := func(label string, active bool, onClick func()) {
		el := ui.ButtonBase(c).
			Height(24).Padding(0, 8).Radius(4).
			AlignItems(ui.Center).Justify(ui.Center).
			Cursor(ui.CursorPointer)
		fg := Colors.TextMuted
		if active {
			el.Background(Colors.AccentBg).Border(1, ui.RGBA(97, 175, 239, 0.45))
			fg = Colors.Accent
		} else {
			el.Background(Colors.Surface).Border(1, Colors.BorderSub)
			if el.Hovered() {
				el.Background(ui.RGB(58, 64, 76))
				fg = Colors.Text
			}
		}
		el.Children(func() {
			ui.Text(c, label).Font("monospace").FontSize(11).FontWeight(map[bool]int{true: 600, false: 400}[active]).TextColor(fg).NoWrap()
		})
		if el.Clicked() {
			onClick()
		}
	}

	ui.Column(c).FillWidth().Children(func() {
		// Clean Zed header bar with General | Keybindings tab switcher
		ui.Row(c).FillWidth().Height(40).Padding(0, 12, 0, 16).Gap(8).AlignItems(ui.Center).
			Background(Colors.Chrome).
			BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
			Children(func() {
				ui.Icon(c, icFileConfig).FontSize(14).TextColor(Colors.Accent)
				ui.Text(c, "Settings").FontSize(13).FontWeight(600).TextColor(Colors.Text)
				ui.Box(c).Width(1).Height(14).Background(Colors.Border)

				tabBtn := func(lbl string, idx int) {
					active := a.SettingsTab == idx
					if zedGhostBtn(c, nil, lbl, active).Clicked() {
						a.SettingsTab = idx
						a.RecordingShortcutID = ""
						if idx == 2 {
							a.RefreshClangdStatusAsync()
						}
					}
				}
				tabBtn("General", 0)
				tabBtn("Keybindings", 1)
				tabBtn("Tools & LSP", 2)

				ui.Box(c).Grow(1)
				ui.Text(c, a.ShortcutLabel("app.settings")).Font(a.MonoFont()).FontSize(11).TextColor(Colors.TextDim)
				if zedIconBtn(c, icClose, "Close Settings (Esc)", false).Clicked() {
					a.RecordingShortcutID = ""
					a.SaveAppState()
					a.SettingsOpen = false
				}
			})

		if a.SettingsTab == 1 {
			a.renderKeybindingsTab(c)
		} else if a.SettingsTab == 2 {
			a.renderToolsLSPTab(c)
		} else {
			// Section: Typography
			ui.Text(c, "EDITOR & TYPOGRAPHY").FontSize(10).FontWeight(700).TextColor(Colors.TextDim).Padding(12, 16, 4, 16)

			// Font Family row (input + preset pills neatly stacked inside 16px padding)
			ui.Column(c).FillWidth().Padding(8, 16, 10, 16).Gap(6).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
				Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Editor Font Family").FontSize(12).FontWeight(500).TextColor(Colors.Text).Grow(1)
						activeFont := a.MonoFont()
						if activeFont == "monospace" {
							activeFont = "System Monospace"
						}
						ui.Text(c, activeFont).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.Accent)
					})
					fontInp := ui.TextInput(c, &a.Prefs.EditorFont).Placeholder("JetBrains Mono (built-in), SF Mono, Fira Code, Menlo…").FillWidth()
					if fontInp.Changed() || fontInp.Submitted() {
						a.ApplyEditorPrefs()
					}
					ui.Row(c).FillWidth().Gap(4).Children(func() {
						presets := []struct {
							label string
							val   string
						}{
							{"JetBrains Mono", "JetBrains Mono"},
							{"SF Mono", "SF Mono"},
							{"Fira Code", "Fira Code"},
							{"Menlo", "Menlo"},
							{"System", "monospace"},
						}
						for _, p := range presets {
							pr := p
							pillChoice(pr.label, a.MonoFont() == pr.val, func() {
								a.Prefs.EditorFont = pr.val
								a.ApplyEditorPrefs()
							})
						}
					})
				})

			settingRow("Editor Font Size", "Zoom anytime with "+a.ShortcutLabel("editor.zoom_in")+" / "+a.ShortcutLabel("editor.zoom_out"), func() {
				if compactBtn(c, "−", false).Width(26).Tooltip(a.TipWithShortcut("Decrease Font Size", "editor.zoom_out")).Clicked() {
					a.Prefs.EditorFontSize = max(9, a.Prefs.EditorFontSize-1)
					a.ApplyEditorPrefs()
				}
				ui.Text(c, fmt.Sprintf("%.0f px", a.Prefs.EditorFontSize)).Font(a.MonoFont()).FontSize(11.5).TextColor(Colors.Text).Padding(0, 8)
				if compactBtn(c, "+", false).Width(26).Tooltip(a.TipWithShortcut("Increase Font Size", "editor.zoom_in")).Clicked() {
					a.Prefs.EditorFontSize = min(24, a.Prefs.EditorFontSize+1)
					a.ApplyEditorPrefs()
				}
			})

			settingRow("Line Height", "Vertical spacing multiplier between code lines", func() {
				for _, lh := range []float32{1.3, 1.4, 1.5, 1.6, 1.8} {
					v := lh
					active := a.Prefs.LineHeight >= v-0.05 && a.Prefs.LineHeight <= v+0.05
					pillChoice(fmt.Sprintf("%.1f", v), active, func() {
						a.Prefs.LineHeight = v
						a.ApplyEditorPrefs()
					})
				}
			})

			settingRow("Tab Size", "Spaces per indentation level", func() {
				for _, ts := range []int{2, 4, 8} {
					v := ts
					pillChoice(fmt.Sprintf("%d", v), a.Prefs.TabSize == v, func() {
						a.Prefs.TabSize = v
						a.ApplyEditorPrefs()
					})
				}
			})

			settingRow("UI Font Size", "Interface density for menus, labels & panels", func() {
				for _, sz := range []float32{11, 12, 13, 14} {
					v := sz
					active := a.Prefs.UIFontSize >= v-0.5 && a.Prefs.UIFontSize <= v+0.5
					pillChoice(fmt.Sprintf("%.0fpx", v), active, func() {
						a.Prefs.UIFontSize = v
						a.ApplyEditorPrefs()
					})
				}
			})

			// Section: Workspace & Editor Behavior
			ui.Text(c, "WORKSPACE & BEHAVIOR").FontSize(10).FontWeight(700).TextColor(Colors.TextDim).Padding(12, 16, 4, 16)

			settingRow("Reopen Last Project on Startup", "Restore previous workspace and open tabs automatically", func() {
				if ui.Switch(c, &a.Prefs.AutoOpenLast).Label("Reopen Last Project").Changed() {
					a.ApplyEditorPrefs()
				}
			})
			settingRow("Soft Wrap Lines", "Wrap long lines at the editor width", func() {
				if ui.Switch(c, &a.Prefs.SoftWrap).Label("Soft Wrap Lines").Changed() {
					a.ApplyEditorPrefs()
				}
			})
			settingRow("Relative Line Numbers", "Display relative offsets in the gutter", func() {
				if ui.Switch(c, &a.Prefs.RelativeLines).Label("Relative Line Numbers").Changed() {
					a.ApplyEditorPrefs()
				}
			})

			// Section: App Updates (MyGo Native Updater)
			ui.Text(c, "APP UPDATES").FontSize(10).FontWeight(700).TextColor(Colors.TextDim).Padding(12, 16, 4, 16)

			verStr := mygo.App.Version()
			if verStr == "" {
				verStr = "dev"
			}
			updDesc := fmt.Sprintf("Current version: %s · Signed GitHub Releases", verStr)
			if a.UpdateAvailableVersion != "" {
				updDesc = fmt.Sprintf("Version %s is available (running %s)", a.UpdateAvailableVersion, verStr)
			} else if !mygo.Updater.Enabled() {
				updDesc = fmt.Sprintf("Current version: %s · Self-update active in signed release builds", verStr)
			}
			settingRow("Software Update", updDesc, func() {
				btnLbl := "Check for Updates…"
				if a.UpdateAvailableVersion != "" {
					btnLbl = "Install v" + strings.TrimPrefix(a.UpdateAvailableVersion, "v")
				}
				if accentPill(c, btnLbl, Colors.AccentBg, Colors.Accent, false).Padding(0, 10).Clicked() {
					a.CheckForUpdates()
				}
			})
			if a.UpdaterActive {
				settingRow("Automatic Update Checks", "Check for signed releases daily in the background", func() {
					autoChk := a.UpdateAutoCheck
					if ui.Switch(c, &autoChk).Label("Automatic Update Checks").Changed() {
						a.SetUpdateAutoCheck(autoChk)
					}
				})
				settingRow("Automatically Download & Install", "Apply signed updates in background for next launch", func() {
					autoDl := a.UpdateAutoDownload
					if ui.Switch(c, &autoDl).Label("Automatic Download Updates").Changed() {
						a.SetUpdateAutoDownload(autoDl)
					}
				})
			}
		}

		// Clean Zed footer bar
		ui.Row(c).FillWidth().Padding(10, 16).Gap(8).AlignItems(ui.Center).
			Background(Colors.Chrome).
			BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
			Children(func() {
				if zedGhostBtn(c, icFileBraces, "Open state.json", false).Tooltip("Edit persisted state.json directly in editor").Clicked() {
					a.RecordingShortcutID = ""
					a.SaveAppState()
					a.SettingsOpen = false
					a.OpenFile(config.StatePath())
				}
				if a.SettingsTab == 1 {
					if zedGhostBtn(c, icRefresh, "Reset All Keys", false).Tooltip("Restore all keyboard shortcuts to defaults").Clicked() {
						a.RecordingShortcutID = ""
						a.Prefs.ResetAllShortcuts()
						a.SaveAppState()
					}
				} else if a.SettingsTab == 2 {
					if zedGhostBtn(c, icRefresh, "Refresh Status", false).Tooltip("Re-check clangd and PlatformIO Core availability").Clicked() {
						a.RefreshClangdStatusAsync()
					}
				} else {
					if zedGhostBtn(c, icRefresh, "Reset Defaults", false).Tooltip("Restore default font and layout preferences").Clicked() {
						recents := a.Prefs.RecentProjects
						lastProj := a.Prefs.LastProject
						keys := a.Prefs.Keybindings
						clangdPath := a.Prefs.ClangdPath
						a.Prefs = config.DefaultState()
						a.Prefs.RecentProjects = recents
						a.Prefs.LastProject = lastProj
						a.Prefs.Keybindings = keys
						a.Prefs.ClangdPath = clangdPath
						a.ApplyEditorPrefs()
					}
				}
				ui.Box(c).Grow(1)
				if accentPill(c, "Done", Colors.Accent, ui.RGB(20, 24, 30), false).Padding(0, 16).Clicked() {
					a.RecordingShortcutID = ""
					a.SaveAppState()
					a.SettingsOpen = false
				}
			})
	})
}

func (a *App) renderKeybindingsTab(c *ui.Context) {
	// Count duplicate bindings for live conflict detection
	counts := map[string]int{}
	for _, def := range config.DefaultShortcuts {
		sp := strings.ToLower(strings.TrimSpace(a.Prefs.ShortcutSpec(def.ID)))
		if sp != "" {
			counts[sp]++
		}
	}

	ui.Column(c).FillWidth().Children(func() {
		ui.Row(c).FillWidth().Padding(10, 16).Gap(8).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
			Children(func() {
				ui.TextInput(c, &a.ShortcutFilter).Placeholder("Filter shortcuts (build, upload, test, serial…)").Grow(1)
				if a.RecordingShortcutID != "" {
					statusChip(c, "Press key combo · Esc cancel · ⌫ clear", Colors.AccentBg, Colors.Accent)
				} else {
					ui.Text(c, "Click any key badge to rebind").FontSize(10.5).TextColor(Colors.TextDim).NoWrap()
				}
			})

		q := strings.ToLower(strings.TrimSpace(a.ShortcutFilter))
		ui.Scroll(c).Height(340).FillWidth().Children(func() {
			for _, def := range config.DefaultShortcuts {
				d := def
				if q != "" && !strings.Contains(strings.ToLower(d.Title+" "+d.Category+" "+d.ID+" "+a.Prefs.ShortcutSpec(d.ID)), q) {
					continue
				}
				spec := a.Prefs.ShortcutSpec(d.ID)
				isRecording := a.RecordingShortcutID == d.ID
				isCustom := !strings.EqualFold(spec, d.Default)
				isConflict := spec != "" && counts[strings.ToLower(strings.TrimSpace(spec))] > 1

				row := ui.Row(c).Key("kb-"+d.ID).FillWidth().Padding(7, 16).Gap(10).AlignItems(ui.Center).
					BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub)
				if isRecording {
					row.Background(ui.RGBA(97, 175, 239, 0.1))
				} else if row.Hovered() {
					row.Background(Colors.SurfaceHov)
				}
				row.Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, d.Title).FontSize(12).FontWeight(500).TextColor(Colors.Text).NoWrap()
							if isConflict {
								statusChip(c, "Conflict", Colors.WarningBg, Colors.Warning)
							}
						})
						ui.Text(c, d.Category+" · "+d.ID).Font(a.MonoFont()).FontSize(10).TextColor(Colors.TextDim).NoWrap()
					})

					if isCustom && !isRecording {
						if zedIconBtn(c, icRefresh, "Reset to "+config.DisplayShortcut(d.Default), false).Clicked() {
							a.Prefs.ResetShortcut(d.ID)
							a.SaveAppState()
						}
					}

					badgeLbl := config.DisplayShortcut(spec)
					if badgeLbl == "" {
						badgeLbl = "Unbound"
					}
					if isRecording {
						badgeLbl = "Press keys…"
					}
					btn := ui.ButtonBase(c).
						Height(24).MinWidth(82).Padding(0, 10).Radius(4).
						AlignItems(ui.Center).Justify(ui.Center).
						Cursor(ui.CursorPointer).
						Tooltip("Click then press a new key combination (Esc to cancel, Backspace to clear)")
					fg := Colors.Text
					if isRecording {
						btn.Background(Colors.Accent).Border(1, Colors.Accent)
						fg = ui.RGB(18, 22, 28)
					} else if isConflict {
						btn.Background(Colors.WarningBg).Border(1, Colors.Warning)
						fg = Colors.Warning
					} else if isCustom {
						btn.Background(Colors.AccentBg).Border(1, ui.RGBA(97, 175, 239, 0.45))
						fg = Colors.Accent
					} else {
						btn.Background(Colors.Surface).Border(1, Colors.Border)
						if btn.Hovered() {
							btn.Background(ui.RGB(58, 64, 76))
						}
					}
					btn.Children(func() {
						ui.Text(c, badgeLbl).Font(a.MonoFont()).FontSize(11).FontWeight(500).TextColor(fg).NoWrap()
					})
					if btn.Clicked() {
						if isRecording {
							a.RecordingShortcutID = ""
						} else {
							a.RecordingShortcutID = d.ID
						}
					}
				})
			}
		})
	})
}

func (a *App) renderToolsLSPTab(c *ui.Context) {
	ci := &a.ClangdInstall
	st := ci.Status

	ui.Column(c).FillWidth().Padding(12, 16, 16, 16).Gap(12).Children(func() {
		// Section: Optional clangd C/C++ Language Server
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "C/C++ LANGUAGE SERVER (CLANGD)").FontSize(10).FontWeight(700).TextColor(Colors.TextDim).Grow(1)
			statusChip(c, "Optional", Colors.Surface, Colors.TextMuted)
		})

		ui.Text(c, "Enable full C/C++ autocompletion, hover docs, go-to-definition, and live diagnostics on macOS, Linux, and Windows. Installing clangd is completely optional — lioside works without it using its built-in fallback.").
			FontSize(11.5).TextColor(Colors.TextMuted)

		// Status summary card
		ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Radius(6).
			Background(Colors.Dock).Border(1, Colors.Border).
			Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					if st.Installed {
						ui.Icon(c, icCheck).FontSize(13).TextColor(Colors.Success)
						lbl := "Installed (System)"
						if st.Managed {
							lbl = "Installed (Managed by lioside)"
						} else if strings.TrimSpace(a.Prefs.ClangdPath) != "" {
							lbl = "Installed (Custom Path)"
						}
						ui.Text(c, lbl).FontSize(12).FontWeight(600).TextColor(Colors.Success).Grow(1)
						if st.Version != "" {
							statusChip(c, st.Version, Colors.SuccessBg, Colors.Success)
						}
					} else {
						ui.Icon(c, icInfo).FontSize(13).TextColor(Colors.TextMuted)
						ui.Text(c, "Not Installed (Using built-in fallback)").FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
					}
				})

				if st.Path != "" {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, "Binary:").FontSize(10.5).TextColor(Colors.TextDim)
						ui.Text(c, st.Path).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextMuted)
					})
				}
				if st.ManagedDir != "" {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, "Managed dir:").FontSize(10.5).TextColor(Colors.TextDim)
						ui.Text(c, st.ManagedDir).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextMuted)
					})
				}
				if st.PlatformHint != "" {
					ui.Text(c, st.PlatformHint).FontSize(10.5).TextColor(Colors.TextDim)
				}
			})

		// Live install progress bar
		if ci.Installing {
			ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Radius(6).
				Background(Colors.Surface).Border(1, Colors.Border).
				Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label("Installing clangd")
						stage := ci.Stage
						if stage == "" {
							stage = "Installing clangd…"
						}
						ui.Text(c, stage).FontSize(11.5).FontWeight(500).TextColor(Colors.Text).Grow(1)
						if ci.TotalBytes > 0 {
							pct := float64(ci.DoneBytes) / float64(ci.TotalBytes) * 100
							ui.Text(c, fmt.Sprintf("%.1f / %.1f MB (%.0f%%)", float64(ci.DoneBytes)/(1024*1024), float64(ci.TotalBytes)/(1024*1024), pct)).
								Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
						} else if ci.DoneBytes > 0 {
							ui.Text(c, fmt.Sprintf("%.1f MB", float64(ci.DoneBytes)/(1024*1024))).
								Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
						}
					})
					prog := -1.0
					if ci.TotalBytes > 0 {
						prog = float64(ci.DoneBytes) / float64(ci.TotalBytes)
						if prog > 1 {
							prog = 1
						}
					}
					ui.Progress(c, prog).TextColor(Colors.Accent).Background(Colors.Chrome).Height(4).FillWidth().Label("clangd download progress")
					ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
						if compactBtn(c, "Cancel", false).Padding(0, 10).Clicked() {
							a.CancelClangdInstall()
						}
					})
				})
		} else {
			// Action buttons row
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				if st.CanAutoInstall {
					lbl := "Install clangd"
					bg := Colors.Accent
					fg := ui.RGB(20, 24, 30)
					if st.Installed {
						lbl = "Reinstall / Update Managed"
						bg = Colors.AccentBg
						fg = Colors.Accent
					}
					if accentPill(c, lbl, bg, fg, false).Padding(0, 14).Clicked() {
						a.InstallClangdAsync()
					}
				}
				if st.Installed {
					if compactBtn(c, "Restart LSP", false).Padding(0, 10).Tooltip("Restart clangd for the active project").Clicked() {
						a.RestartLSPAsync()
					}
				}
				if st.Managed {
					if accentPill(c, "Remove Managed", Colors.DangerBg, Colors.Danger, false).Padding(0, 10).Tooltip("Delete lioside's managed clangd files").Clicked() {
						a.UninstallClangdAsync()
					}
				}
			})
		}

		// Optional custom binary path override
		ui.Column(c).FillWidth().Gap(5).PaddingTop(4).
			BorderWidth(1, 0, 0, 0).BorderColor(Colors.BorderSub).
			Children(func() {
				ui.Text(c, "Custom clangd Binary Path (Optional Override)").FontSize(11).FontWeight(500).TextColor(Colors.TextMuted).PaddingTop(6)
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					inp := ui.TextInput(c, &ci.CustomPath).Placeholder("Leave empty for auto-detect, or set /path/to/clangd").Grow(1)
					if inp.Submitted() {
						a.ApplyCustomClangdPath()
					}
					if accentPill(c, "Apply", Colors.AccentBg, Colors.Accent, false).Padding(0, 10).Clicked() {
						a.ApplyCustomClangdPath()
					}
					if strings.TrimSpace(a.Prefs.ClangdPath) != "" {
						if compactBtn(c, "Clear", false).Padding(0, 8).Clicked() {
							ci.CustomPath = ""
							a.ApplyCustomClangdPath()
						}
					}
				})
			})

		if ci.Error != "" {
			ui.Box(c).FillWidth().Padding(8, 10).Radius(5).
				Background(Colors.DangerBg).Border(1, ui.RGBA(224, 108, 117, 0.45)).
				Children(func() {
					ui.Text(c, ci.Error).Font(a.MonoFont()).FontSize(10.5).TextColor(Colors.Danger)
				})
		}

		// Companion section: PlatformIO Core
		ui.Column(c).FillWidth().Gap(6).PaddingTop(8).
			BorderWidth(1, 0, 0, 0).BorderColor(Colors.BorderSub).
			Children(func() {
				ui.Text(c, "PLATFORMIO CORE").FontSize(10).FontWeight(700).TextColor(Colors.TextDim)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					pioDesc := "Not found"
					if a.PIOAvailable {
						pioDesc = a.PIOVersion
						if pioDesc == "" {
							pioDesc = a.PIO.Binary()
						}
					}
					ui.Text(c, pioDesc).Font(a.MonoFont()).FontSize(11).TextColor(Colors.TextMuted).Grow(1)
					if compactBtn(c, "Configure PlatformIO…", false).Padding(0, 10).Clicked() {
						a.SettingsOpen = false
						a.OpenPIOInstaller()
					}
				})
			})
	})
}

func (a *App) renderProjectSetupModal(c *ui.Context) {
	st := &a.Setup
	ui.Column(c).Width(520).Gap(12).Children(func() {
		// Header
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			if st.Running {
				ui.Spinner(c).FontSize(14).TextColor(Colors.Accent).Label("Setting up project")
				ui.Text(c, "Setting up "+st.ProjectName).FontSize(15).Bold().TextColor(Colors.Text).Grow(1)
				ui.Text(c, a.Activity.FormattedElapsed()).Font("monospace").FontSize(11.5).TextColor(Colors.TextMuted)
			} else if st.Done {
				ui.Text(c, "✓ "+st.ProjectName+" is Ready").FontSize(15).Bold().TextColor(Colors.Success).Grow(1)
				statusChip(c, st.Board, Colors.SuccessBg, Colors.Success)
			} else {
				ui.Text(c, "Setup Interrupted — "+st.ProjectName).FontSize(15).Bold().TextColor(Colors.Danger).Grow(1)
			}
		})

		ui.Text(c, fmt.Sprintf("Board: %s · Platform: %s · Framework: %s", st.Board, st.Platform, st.Framework)).
			FontSize(11.5).TextColor(Colors.TextMuted)

		// 4-step live checklist
		ui.Column(c).FillWidth().Padding(10).Gap(7).Radius(7).
			Background(Colors.Dock).Border(1, Colors.Border).
			Children(func() {
				for i, step := range st.Steps {
					ui.Row(c).Key(i).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						switch step.Status {
						case StepDone:
							ui.Text(c, "✓").FontSize(12).Bold().TextColor(Colors.Success).Width(16)
						case StepRunning:
							ui.Box(c).Width(16).AlignItems(ui.Center).Children(func() {
								ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label(step.Title)
							})
						case StepFailed:
							ui.Text(c, "✕").FontSize(12).Bold().TextColor(Colors.Danger).Width(16)
						default:
							ui.Text(c, "○").FontSize(11).TextColor(Colors.TextDim).Width(16)
						}
						titleCol := Colors.TextMuted
						if step.Status == StepRunning || step.Status == StepDone {
							titleCol = Colors.Text
						} else if step.Status == StepFailed {
							titleCol = Colors.Danger
						}
						ui.Text(c, step.Title).FontSize(12).FontWeight(map[bool]int{true: 600, false: 400}[step.Status == StepRunning]).TextColor(titleCol)
						ui.Box(c).Grow(1)
						ui.Text(c, step.Detail).FontSize(11).TextColor(Colors.TextDim).NoWrap()
					})
				}
			})

		// Active download/package progress card
		if st.Running {
			ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(7).
				Background(ui.RGBA(97, 175, 239, 0.08)).
				Border(1, ui.RGBA(97, 175, 239, 0.3)).
				Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						action := st.CurrentAction
						if action == "" {
							action = "Working"
						}
						pkg := st.CurrentPkg
						if pkg == "" {
							pkg = "Preparing environment…"
						}
						ui.Text(c, action+": "+pkg).FontSize(11.5).FontWeight(600).TextColor(Colors.Text).Grow(1)
						if st.Progress >= 0 {
							pct := fmt.Sprintf("%d%%", int(st.Progress*100+0.5))
							statusChip(c, pct, Colors.AccentBg, Colors.Accent)
						} else {
							statusChip(c, "Working…", Colors.AccentBg, Colors.Accent)
						}
					})
					ui.Progress(c, st.Progress).
						TextColor(Colors.Accent).
						Background(Colors.Surface).
						Height(5).
						FillWidth().
						Label("Package download progress")
				})
		} else if st.Done {
			ui.Row(c).FillWidth().Padding(10).Gap(8).Radius(7).
				Background(Colors.SuccessBg).Border(1, ui.RGBA(133, 212, 138, 0.35)).
				AlignItems(ui.Center).
				Children(func() {
					ui.Text(c, "All dependencies installed. Build, Upload, and clangd Autocomplete are ready to use!").
						FontSize(11.5).FontWeight(500).TextColor(Colors.Success)
				})
		} else if st.Failed {
			ui.Column(c).FillWidth().Padding(10).Gap(4).Radius(7).
				Background(Colors.DangerBg).Border(1, ui.RGBA(235, 111, 118, 0.35)).
				Children(func() {
					ui.Text(c, "Setup error:").FontSize(11.5).Bold().TextColor(Colors.Danger)
					ui.Text(c, st.ErrMsg).Font("monospace").FontSize(11).TextColor(Colors.Text)
				})
		}

		// Completed packages pills
		if len(st.InstalledPkgs) > 0 {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, fmt.Sprintf("INSTALLED PACKAGES (%d)", len(st.InstalledPkgs))).
					FontSize(10).FontWeight(700).TextColor(Colors.TextDim)
				ui.Scroll(c).MaxHeight(68).FillWidth().Gap(3).Children(func() {
					for i, pkg := range st.InstalledPkgs {
						ui.Text(c, "✓ "+pkg).Key(i).Font("monospace").FontSize(10.5).TextColor(Colors.Success)
					}
				})
			})
		}

		// Compact live log tail
		if len(st.RecentLogs) > 0 {
			ui.Column(c).FillWidth().Padding(8, 10).Gap(2).Radius(6).
				Background(Colors.Chrome).Border(1, Colors.Border).
				Children(func() {
					for i, ln := range st.RecentLogs {
						ui.Text(c, ln).Key(i).Font("monospace").FontSize(10.5).TextColor(Colors.TextMuted)
					}
				})
		}

		// Action footer
		ui.Row(c).FillWidth().Justify(ui.End).Gap(8).PaddingTop(4).Children(func() {
			if st.Running {
				if compactBtn(c, "Run in Background", false).Padding(6, 14).Clicked() {
					st.ModalOpen = false
				}
				if accentPill(c, "■ Cancel Setup", Colors.DangerBg, Colors.Danger, false).Padding(6, 14).Clicked() {
					a.StopTask()
				}
			} else if st.Done {
				if accentPill(c, "Start Coding →", Colors.Accent, ui.RGB(14, 18, 24), false).Padding(6, 18).Clicked() {
					st.ModalOpen = false
				}
			} else {
				if compactBtn(c, "Open Anyway", false).Padding(6, 14).Clicked() {
					st.ModalOpen = false
				}
				if accentPill(c, "Retry Setup", Colors.Accent, ui.RGB(14, 18, 24), false).Padding(6, 16).Clicked() {
					a.RetryProjectSetup()
				}
			}
		})
	})
}

func fieldLabel(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(11).FontWeight(500).TextColor(Colors.TextMuted)
}

func (a *App) renderUSBPermDialog(c *ui.Context) {
	if !a.USBPermOpen {
		return
	}
	ui.DialogBase(c, &a.USBPermOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.55)).AlignItems(ui.Center).Justify(ui.Center)
		panel.
			Width(500).
			Radius(8).
			Background(Colors.EditorBg).
			Border(1, Colors.Border).
			Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.55)).
			Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					// Header
					ui.Row(c).FillWidth().Height(42).Padding(0, 12, 0, 16).Gap(8).AlignItems(ui.Center).
						Background(Colors.Chrome).
						BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).
						Children(func() {
							ui.Icon(c, icPlug).FontSize(14).TextColor(Colors.Warning)
							ui.Text(c, "Linux USB Port Permission Required").FontSize(13).FontWeight(600).TextColor(Colors.Text).Grow(1)
							if !a.USBPermFixing {
								if zedIconBtn(c, icClose, "Close", false).Clicked() {
									a.USBPermOpen = false
								}
							}
						})

					// Body
					ui.Column(c).FillWidth().Padding(16).Gap(10).Children(func() {
						portLabel := a.USBPermPort
						if portLabel == "" || portLabel == "auto" {
							portLabel = "/dev/ttyACM* / /dev/ttyUSB*"
						}
						ui.Text(c, a.USBPermReason).FontSize(12).TextColor(Colors.Text)

						// Port & detected hardware info card
						ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Radius(6).
							Background(Colors.Surface).Border(1, Colors.BorderSub).
							Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Text(c, "Device:").FontSize(11).TextColor(Colors.TextMuted)
									ui.Text(c, portLabel).Font("monospace").FontSize(11.5).FontWeight(600).TextColor(Colors.Warning)
								})
								if pi, ok := a.SelectedPortInfo(); ok && pi.DetectedBoard != "" {
									hwText := pi.DetectedBoard
									if pi.VID != "" && pi.PID != "" {
										hwText += fmt.Sprintf(" [%s:%s]", pi.VID, pi.PID)
									}
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
										ui.Text(c, "Hardware:").FontSize(11).TextColor(Colors.TextMuted)
										ui.Text(c, hwText).FontSize(11.5).TextColor(Colors.Accent)
									})
								}
							})

						ui.Text(c, "Click Fix below to install /etc/udev/rules.d/99-lioside-udev.rules (with TAG+=\"uaccess\" & ModemManager ignore), reload udevadm immediately without logout, and add your user to dialout/uucp.").
							FontSize(11).TextColor(Colors.TextMuted)

						if a.USBPermError != "" {
							ui.Box(c).FillWidth().Padding(8, 10).Radius(5).
								Background(Colors.DangerBg).Border(1, Colors.Danger).
								Children(func() {
									ui.Text(c, a.USBPermError).Font("monospace").FontSize(10.5).TextColor(Colors.Danger)
								})
						}

						// Action buttons
						ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(8).PaddingTop(4).Children(func() {
							if a.USBPermFixing {
								ui.Spinner(c).FontSize(11.5).TextColor(Colors.Accent).Label("Waiting for Polkit password & applying udev rules…")
								return
							}
							if zedGhostBtn(c, icTerminal, "Copy sudo Command", false).Tooltip("Copy terminal fallback command to clipboard").Clicked() {
								mygo.Clipboard.WriteText(serial.ManualLinuxFixCommand(a.USBPermPort))
								a.queueToast("Copied to Clipboard", "Paste in your Linux terminal to grant USB serial access.", false)
							}
							if compactBtn(c, "Cancel", false).Padding(6, 12).Clicked() {
								a.USBPermOpen = false
							}
							fixLbl := "Fix USB Permissions"
							if a.USBPermAction == "upload" {
								fixLbl = "Fix Permissions & Retry Upload"
							} else if a.USBPermAction == "serial" {
								fixLbl = "Fix Permissions & Connect"
							}
							if accentPill(c, fixLbl, Colors.Accent, ui.RGB(14, 18, 24), false).Padding(6, 14).Clicked() {
								a.RunLinuxUSBPermFix()
							}
						})
					})
				})
			})
	})
}

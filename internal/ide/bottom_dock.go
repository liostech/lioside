package ide

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/liostech/lioside/internal/pio"
)

func (a *App) renderBottomDock(c *ui.Context) {
	ui.Column(c).Fill().Background(Colors.Dock).
		BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).
		Children(func() {
			// Flush Zed-style 30px bottom dock tab bar (matches top header rhythm)
			ui.Row(c).
				FillWidth().
				Height(30).
				AlignItems(ui.Stretch).
				Background(Colors.TabBar).
				BorderWidth(0, 0, 1, 0).
				BorderColor(Colors.Border).
				Shrink(0).
				Children(func() {
					errs, warns := a.DiagCounts()
					probLbl := "Problems"
					if errs+warns > 0 {
						probLbl = fmt.Sprintf("Problems (%d)", errs+warns)
					}

					testLbl := "Tests"
					if total := a.TestSummary.Passed + a.TestSummary.Failed + a.TestSummary.Ignored; total > 0 {
						testLbl = fmt.Sprintf("Tests (%d/%d)", a.TestSummary.Passed, total)
					}

					simInDock := a.Sim == nil || a.Sim.Layout == SimLayoutDock
					if !simInDock && a.BottomTab == BottomSimulator {
						a.BottomTab = BottomSerial
					}

					type dockTabItem struct {
						icon  *ui.SVG
						label string
						id    int
						dot   bool
					}
					dockTabs := []dockTabItem{
						{icTerminal, "Output", BottomOutput, a.Activity.Active && a.Activity.Kind != "test"},
						{icPlug, "Serial Monitor", BottomSerial, a.SerialConnected},
						{icBug, "Debug", BottomDebug, a.DebugRunning},
						{icFlask, testLbl, BottomTests, (a.Activity.Active && a.Activity.Kind == "test") || a.TestSummary.Failed > 0},
					}
					if simInDock {
						dockTabs = append(dockTabs, dockTabItem{icCpu, "Simulator", BottomSimulator, a.Sim != nil && a.Sim.Running})
					}
					dockTabs = append(dockTabs, dockTabItem{icErrorCircle, probLbl, BottomProblems, errs > 0})
					for _, dt := range dockTabs {
						active := a.BottomTab == dt.id
						el := ui.Row(c).
							FillHeight().
							Padding(0, 11).
							Gap(6).
							AlignItems(ui.Center).
							BorderWidth(0, 1, 0, 0).
							BorderColor(Colors.Border).
							Cursor(ui.CursorPointer)
						fg := Colors.TextMuted
						if active {
							el.Background(Colors.Dock)
							fg = Colors.Text
						} else if el.Hovered() {
							el.Background(Colors.SurfaceHov)
						}
						el.Children(func() {
							ui.Icon(c, dt.icon).FontSize(12).TextColor(fg)
							ui.Text(c, dt.label).FontSize(11.5).FontWeight(map[bool]int{true: 500, false: 400}[active]).TextColor(fg).NoWrap()
							if dt.dot {
								dotCol := Colors.Success
								if dt.id == BottomProblems || (dt.id == BottomTests && a.TestSummary.Failed > 0) {
									dotCol = Colors.Danger
								} else if dt.id == BottomOutput || (dt.id == BottomTests && a.Activity.Active) {
									dotCol = Colors.Accent
								}
								ui.Box(c).Width(6).Height(6).Radius(3).Background(dotCol)
							}
						})
						if el.Clicked() {
							a.BottomTab = dt.id
							a.SaveAppState()
						}
					}

					ui.Box(c).Grow(1)

					// Quiet borderless Zed dock controls on the right (Serial & Debug use their own clean inner toolbar)
					ui.Row(c).Padding(0, 6).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
						switch a.BottomTab {
						case BottomOutput:
							if a.Activity.Active {
								if zedIconBtn(c, icStop, "Stop Running Task", false).Clicked() {
									a.StopTask()
								}
							}
							if zedGhostBtn(c, nil, "Clean", false).Tooltip("Clean Build Artifacts (pio run -t clean)").Clicked() {
								a.RunClean()
							}
							if zedGhostBtn(c, icSparkles, "CompileDB", false).Tooltip("Regenerate compile_commands.json & Re-index clangd").Clicked() {
								a.RunCompileDB()
							}
							if zedIconBtn(c, icTrash, "Clear Output Logs", false).Clicked() {
								a.OutputLines = nil
							}
						}

						if zedIconBtn(c, icClose, "Close Bottom Panel (⌘J)", false).Clicked() {
							a.ShowBottom = false
							a.SaveAppState()
						}
					})
				})

			// Active dock tab body
			switch a.BottomTab {
			case BottomOutput:
				a.renderOutputTab(c)
			case BottomSerial:
				a.renderSerialTab(c)
			case BottomDebug:
				a.renderDebugTab(c)
			case BottomTests:
				a.renderTestsTab(c)
			case BottomSimulator:
				a.renderSimulatorTab(c)
			case BottomProblems:
				a.renderProblemsDockTab(c)
			}
		})
}

func (a *App) renderOutputTab(c *ui.Context) {
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		if a.Activity.Active {
			ui.Column(c).
				FillWidth().
				Padding(7, 12).
				Gap(5).
				Background(ui.RGBA(97, 175, 239, 0.07)).
				BorderWidth(0, 0, 1, 0).
				BorderColor(Colors.BorderSub).
				Shrink(0).
				Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).FontSize(11.5).TextColor(Colors.Accent).Label(a.Activity.Title)
						ui.Text(c, a.Activity.Title).FontSize(11.5).FontWeight(600).TextColor(Colors.Text).NoWrap()
						if a.Activity.Detail != "" {
							ui.Text(c, "— "+a.Activity.Detail).FontSize(11.5).TextColor(Colors.TextMuted).Grow(1)
						} else {
							ui.Box(c).Grow(1)
						}
						if a.Activity.Progress >= 0 {
							ui.Text(c, fmt.Sprintf("%d%%", int(a.Activity.Progress*100+0.5))).
								Font("monospace").FontSize(11).TextColor(Colors.Accent).NoWrap()
						}
						ui.Text(c, a.Activity.FormattedElapsed()).Font(a.MonoFont()).FontSize(11).TextColor(Colors.TextDim).NoWrap()
					})
					ui.Progress(c, a.Activity.Progress).
						TextColor(Colors.Accent).
						Background(Colors.Surface).
						Height(3).
						FillWidth().
						Label(a.Activity.Title)
				})
		}

		ui.Scroll(c).TrackScroll(&a.OutputScroll).Grow(1).FillWidth().Padding(8, 12).Gap(2).Children(func() {
			if len(a.OutputLines) == 0 {
				ui.Text(c, "Build, upload, and PlatformIO CLI logs appear here. Press ⌘B to build or ⌘U to upload.").
					Font("monospace").FontSize(11.5).TextColor(Colors.TextDim)
				return
			}
			start := 0
			if len(a.OutputLines) > 400 {
				start = len(a.OutputLines) - 400
			}
			for i := start; i < len(a.OutputLines); i++ {
				line := a.OutputLines[i]
				col := Colors.Text
				low := strings.ToLower(line)
				switch {
				case strings.Contains(low, "error:") || strings.HasPrefix(line, "[FAILED]") || strings.HasPrefix(line, "[error]"):
					col = Colors.Danger
				case strings.Contains(low, "warning:"):
					col = Colors.Warning
				case strings.HasPrefix(line, "[OK]") || strings.Contains(low, "[success]"):
					col = Colors.Success
				case strings.HasPrefix(line, "───") || strings.HasPrefix(line, "$ "):
					col = Colors.Accent
				}
				ui.Text(c, line).Key(i).Font(a.MonoFont()).FontSize(11.5).TextColor(col).Selectable()
			}
		})
	})
}

func (a *App) renderSerialTab(c *ui.Context) {
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		// Dedicated Serial Monitor toolbar (aligned 26px sub-bar)
		ui.Row(c).
			FillWidth().Height(26).Padding(0, 10).Gap(5).
			AlignItems(ui.Center).
			Background(Colors.Dock).
			BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
			Shrink(0).
			Children(func() {
				if zedSelect(c, &a.SelectedPort, a.PortOptions, icPlug, "Select Serial Port or Simulator (Lioslab)").Changed() {
					a.SaveAppState()
					if a.SerialConnected {
						a.ConnectSerial()
					} else if !a.IsSimulatorPort() {
						a.SerialSimMode = false
					}
				}
				if a.SerialConnected {
					if zedGhostBtn(c, icStop, "Disconnect", true).Tooltip("Disconnect Serial Port (⌘⇧M)").Clicked() {
						a.ToggleSerial()
					}
					if zedGhostBtn(c, icRefresh, "Reset", false).Tooltip("Reset Board / Simulated MCU").Clicked() {
						a.ResetBoard()
					}
				} else {
					if zedGhostBtn(c, icPlay, "Connect", false).Tooltip("Connect Serial Monitor (⌘⇧M)").Clicked() {
						a.ConnectSerial()
					}
				}
				ui.Box(c).Grow(1)
				if zedGhostBtn(c, nil, "Time", a.SerialShowTime).Tooltip("Toggle Timestamps").Clicked() {
					a.SerialShowTime = !a.SerialShowTime
					a.SaveAppState()
				}
				if zedGhostBtn(c, nil, "Hex", a.SerialShowHex).Tooltip("Toggle Raw Hex Byte View").Clicked() {
					a.SerialShowHex = !a.SerialShowHex
					a.SaveAppState()
				}
				if zedGhostBtn(c, nil, map[bool]string{true: "Resume", false: "Pause"}[a.SerialPaused], a.SerialPaused).Tooltip("Pause / Resume Serial Output").Clicked() {
					a.SerialPaused = !a.SerialPaused
				}
				if zedIconBtn(c, icTrash, "Clear Serial Monitor", false).Clicked() {
					a.SerialLines = nil
				}
			})

		ui.Scroll(c).TrackScroll(&a.SerialScroll).Grow(1).FillWidth().Padding(6, 12).Gap(2).Children(func() {
			if len(a.SerialLines) == 0 {
				ui.Text(c, fmt.Sprintf("Serial Monitor ready (%s @ %s baud). Click Connect or press ⌘⇧M.", a.SelectedPort, a.SelectedBaud)).
					Font("monospace").FontSize(11.5).TextColor(Colors.TextDim)
				return
			}
			start := 0
			if len(a.SerialLines) > 500 {
				start = len(a.SerialLines) - 500
			}
			for i := start; i < len(a.SerialLines); i++ {
				entry := a.SerialLines[i]
				col := Colors.Text
				switch entry.Direction {
				case "tx":
					col = Colors.Accent
				case "sys":
					col = Colors.Success
				}
				var sb strings.Builder
				if a.SerialShowTime {
					sb.WriteString(entry.Timestamp.Format("15:04:05.000 "))
				}
				if a.SerialShowHex && entry.RawHex != "" {
					sb.WriteString("[")
					sb.WriteString(entry.RawHex)
					sb.WriteString("] ")
				}
				sb.WriteString(entry.Text)
				ui.Text(c, sb.String()).Key(i).Font(a.MonoFont()).FontSize(11.5).TextColor(col).Selectable()
			}
		})

		ui.Row(c).FillWidth().Padding(5, 10).Gap(6).AlignItems(ui.Center).
			Background(Colors.TabBar).BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).Shrink(0).
			Children(func() {
				inp := ui.TextInput(c, &a.SerialInput).
					Placeholder("Send message to serial port… (Enter to transmit)").
					Grow(1)
				if inp.Submitted() {
					a.SendSerial()
				}
				zedSelect(c, &a.SerialLineEnding, []string{"NL (\\n)", "CRLF (\\r\\n)", "CR (\\r)", "None"}, nil, "Line Ending")
				if accentPill(c, "Send", Colors.AccentBg, Colors.Accent, !a.SerialConnected).Clicked() {
					a.SendSerial()
				}
			})
	})
}

func (a *App) renderDebugTab(c *ui.Context) {
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		// Dedicated Debug toolbar (aligned 26px sub-bar)
		ui.Row(c).
			FillWidth().Height(26).Padding(0, 10).Gap(4).
			AlignItems(ui.Center).
			Background(Colors.Dock).
			BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
			Shrink(0).
			Children(func() {
				if a.DebugRunning {
					if zedGhostBtn(c, icPlay, "Cont", false).Tooltip("Continue Execution (GDB continue)").Clicked() {
						_ = a.Debug.Continue()
					}
					if zedGhostBtn(c, nil, "Next", false).Tooltip("Step Over Line (GDB next)").Clicked() {
						_ = a.Debug.StepOver()
					}
					if zedGhostBtn(c, nil, "Step", false).Tooltip("Step Into Function (GDB step)").Clicked() {
						_ = a.Debug.StepInto()
					}
					if zedGhostBtn(c, nil, "Out", false).Tooltip("Step Out of Function (GDB finish)").Clicked() {
						_ = a.Debug.StepOut()
					}
					if zedGhostBtn(c, nil, "Halt", false).Tooltip("Pause Target CPU (SIGINT)").Clicked() {
						_ = a.Debug.Halt()
					}
					if zedGhostBtn(c, nil, "BT", false).Tooltip("Print Call Stack Backtrace (GDB bt)").Clicked() {
						_ = a.Debug.Backtrace()
					}
					if zedGhostBtn(c, nil, "Regs", false).Tooltip("Dump CPU Registers (GDB info registers)").Clicked() {
						_ = a.Debug.Registers()
					}
					if zedIconBtn(c, icStop, "Stop Debug Session (⌘⇧D)", false).Clicked() {
						a.ToggleDebug()
					}
				} else {
					if zedGhostBtn(c, icPlay, "Start GDB", false).Tooltip("Start PlatformIO GDB Hardware Debugger (⌘⇧D)").Clicked() {
						a.ToggleDebug()
					}
				}
				ui.Box(c).Grow(1)
				if zedIconBtn(c, icTrash, "Clear Debug Console", false).Clicked() {
					a.DebugLines = nil
				}
			})

		ui.Scroll(c).TrackScroll(&a.DebugScroll).Grow(1).FillWidth().Padding(6, 12).Gap(2).Children(func() {
			if len(a.DebugLines) == 0 {
				ui.Text(c, "Click gutter line numbers to toggle breakpoints, then Start GDB (⌘⇧D) to launch `pio debug --interface=gdb`.").
					Font("monospace").FontSize(11.5).TextColor(Colors.TextDim)
				return
			}
			start := 0
			if len(a.DebugLines) > 400 {
				start = len(a.DebugLines) - 400
			}
			for i := start; i < len(a.DebugLines); i++ {
				line := a.DebugLines[i]
				col := Colors.Text
				if strings.HasPrefix(line, "(gdb)") {
					col = Colors.Purple
				} else if strings.HasPrefix(line, "[error]") {
					col = Colors.Danger
				}
				ui.Text(c, line).Key(i).Font(a.MonoFont()).FontSize(11.5).TextColor(col).Selectable()
			}
		})

		ui.Row(c).FillWidth().Padding(5, 10).Gap(6).AlignItems(ui.Center).
			Background(Colors.TabBar).BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).Shrink(0).
			Children(func() {
				ui.Text(c, "(gdb)").Font(a.MonoFont()).FontSize(11.5).TextColor(Colors.Purple)
				inp := ui.TextInput(c, &a.DebugInput).
					Placeholder("Enter GDB command (e.g. info locals, monitor reset)…").
					Grow(1)
				if inp.Submitted() {
					a.SendDebugCommand()
				}
				if zedGhostBtn(c, icPlay, "Run", false).Disabled(!a.DebugRunning).Clicked() {
					a.SendDebugCommand()
				}
			})
	})
}

func (a *App) renderTestsTab(c *ui.Context) {
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		// Live test progress banner when pio test is running
		if a.Activity.Active && a.Activity.Kind == "test" {
			ui.Column(c).FillWidth().Padding(7, 12).Gap(5).
				Background(ui.RGBA(97, 175, 239, 0.07)).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).Shrink(0).
				Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).FontSize(11.5).TextColor(Colors.Accent).Label("Running tests")
						ui.Text(c, a.Activity.Title).FontSize(11.5).FontWeight(600).TextColor(Colors.Text).NoWrap()
						if a.Activity.Detail != "" {
							ui.Text(c, "— "+a.Activity.Detail).FontSize(11.5).TextColor(Colors.TextMuted).Grow(1)
						} else {
							ui.Box(c).Grow(1)
						}
						ui.Text(c, a.Activity.FormattedElapsed()).Font(a.MonoFont()).FontSize(11).TextColor(Colors.TextDim).NoWrap()
					})
					ui.Progress(c, a.Activity.Progress).TextColor(Colors.Accent).Background(Colors.Surface).Height(3).FillWidth().Label("Test progress")
				})
		}

		// Compact summary & discovered suites strip
		ui.Row(c).FillWidth().Padding(5, 12).Gap(8).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).Shrink(0).
			Children(func() {
				if len(a.TestSummary.Cases) > 0 {
					statusChip(c, fmt.Sprintf("✓ %d Passed", a.TestSummary.Passed), Colors.SuccessBg, Colors.Success)
					if a.TestSummary.Failed > 0 {
						statusChip(c, fmt.Sprintf("✕ %d Failed", a.TestSummary.Failed), Colors.DangerBg, Colors.Danger)
					}
					if a.TestSummary.Ignored > 0 {
						statusChip(c, fmt.Sprintf("– %d Ignored", a.TestSummary.Ignored), Colors.WarningBg, Colors.Warning)
					}
				} else {
					ui.Text(c, "Suites:").FontSize(11).TextColor(Colors.TextDim).NoWrap()
				}

				if len(a.TestSuites) == 0 {
					ui.Text(c, "No test suites in test/ yet").FontSize(11).TextColor(Colors.TextMuted)
				} else {
					for _, s := range a.TestSuites {
						suite := s
						lbl := suite
						if lbl == "*" {
							lbl = "test/*"
						}
						if zedGhostBtn(c, icPlay, lbl, false).Tooltip("Run only suite " + lbl).Clicked() {
							a.RunTests(suite)
						}
					}
				}
				ui.Box(c).Grow(1)
				if a.Activity.Active && a.Activity.Kind == "test" {
					if zedIconBtn(c, icStop, "Stop Test Run", false).Clicked() {
						a.StopTask()
					}
				} else {
					if zedGhostBtn(c, icPlay, "Run All", false).Tooltip("Run All PlatformIO Unit Tests (⌘T)").Clicked() {
						a.RunTests("")
					}
				}
				if zedGhostBtn(c, icPlus, "New Test", false).Tooltip("Create Starter Unity Test (test/test_basic/test_main.cpp)").Clicked() {
					a.CreateStarterTestFile()
				}
				if zedGhostBtn(c, icTerminal, "Raw Log", a.TestShowLog).Tooltip("Toggle Raw `pio test` Console Output").Clicked() {
					a.TestShowLog = !a.TestShowLog
				}
				if zedIconBtn(c, icTrash, "Clear Test Results", false).Clicked() {
					a.TestSummary = pio.TestSummary{}
					a.TestLogs = nil
				}
			})

		// Body: Structured test cases OR raw pio test logs
		ui.Scroll(c).TrackScroll(&a.TestScroll).Grow(1).FillWidth().Children(func() {
			if !a.TestShowLog && len(a.TestSummary.Cases) > 0 {
				for i, tc := range a.TestSummary.Cases {
					testCase := tc
					badge := "PASS"
					badgeCol := Colors.Success
					switch testCase.Status {
					case pio.TestFailed:
						badge = "FAIL"
						badgeCol = Colors.Danger
					case pio.TestIgnored:
						badge = "SKIP"
						badgeCol = Colors.Warning
					}
					row := ui.Row(c).Key(i).FillWidth().Padding(5, 12).Gap(10).
						BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if row.Hovered() {
						row.Background(Colors.SurfaceHov)
					}
					row.Children(func() {
						ui.Text(c, badge).Font(a.MonoFont()).FontSize(10.5).Bold().TextColor(badgeCol).Width(36)
						ui.Text(c, testCase.Name).Font(a.MonoFont()).FontSize(11.5).FontWeight(500).TextColor(Colors.Text).NoWrap()
						if testCase.Message != "" {
							ui.Text(c, "— "+testCase.Message).FontSize(11).TextColor(Colors.Danger).Grow(1)
						} else {
							ui.Box(c).Grow(1)
						}
						ui.Text(c, fmt.Sprintf("%s:%d", shortRelPath(a.ProjectDir, testCase.File), testCase.Line+1)).
							Font("monospace").FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
					})
					if row.Clicked() {
						a.OpenFileAt(testCase.File, testCase.Line, 0)
					}
				}
				return
			}

			if len(a.TestLogs) == 0 {
				ui.Column(c).FillWidth().Padding(12).Gap(8).Children(func() {
					ui.Text(c, "Run PlatformIO unit tests (pio test) with ⌘T, or generate a starter Unity test file.").
						FontSize(11.5).TextColor(Colors.TextMuted)
					ui.Row(c).Gap(8).Children(func() {
						if accentPill(c, "Run All Tests (⌘T)", Colors.AccentBg, Colors.Accent, a.ProjectDir == "").Clicked() {
							a.RunTests("")
						}
						if compactBtn(c, "+ Create Starter Unity Test", false).Disabled(a.ProjectDir == "").Clicked() {
							a.CreateStarterTestFile()
						}
					})
				})
				return
			}

			ui.Column(c).FillWidth().Padding(8, 12).Gap(2).Children(func() {
				for i, line := range a.TestLogs {
					col := Colors.Text
					low := strings.ToLower(line)
					switch {
					case strings.Contains(line, "[PASSED]") || strings.Contains(line, ":PASS"):
						col = Colors.Success
					case strings.Contains(line, "[FAILED]") || strings.Contains(line, ":FAIL") || strings.Contains(low, "error:"):
						col = Colors.Danger
					case strings.Contains(line, "[IGNORED]") || strings.Contains(low, "warning:"):
						col = Colors.Warning
					case strings.HasPrefix(line, "$ "):
						col = Colors.Accent
					}
					ui.Text(c, line).Key(i).Font(a.MonoFont()).FontSize(11.5).TextColor(col).Selectable()
				}
			})
		})
	})
}

func (a *App) renderProblemsDockTab(c *ui.Context) {
	diags := a.AllDiagnostics()
	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		if len(diags) == 0 {
			ui.Text(c, "No diagnostics reported by clangd, compiler, or extensions.").
				FontSize(11.5).TextColor(Colors.TextDim).Padding(10, 12)
			return
		}
		for i, d := range diags {
			diag := d
			sevLbl, sevCol := diagBadge(diag.Severity)
			row := ui.Row(c).Key(i).FillWidth().Padding(5, 12).Gap(10).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
				Cursor(ui.CursorPointer).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(Colors.SurfaceHov)
			}
			row.Children(func() {
				ui.Text(c, sevLbl).FontSize(10.5).Bold().TextColor(sevCol).Width(36)
				ui.Text(c, diag.Message).FontSize(11.5).TextColor(Colors.Text).Grow(1)
				ui.Text(c, fmt.Sprintf("%s:%d:%d", shortRelPath(a.ProjectDir, diag.File), diag.Line+1, diag.Col+1)).
					Font("monospace").FontSize(10.5).TextColor(Colors.TextMuted).NoWrap()
				ui.Text(c, diag.Source).FontSize(10).TextColor(Colors.TextDim).NoWrap()
			})
			if row.Clicked() {
				a.OpenFileAt(diag.File, diag.Line, diag.Col)
			}
		}
	})
}

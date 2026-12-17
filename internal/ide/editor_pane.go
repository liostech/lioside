package ide

import (
	"fmt"
	"path/filepath"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/liostech/lioside/assets"
)

func (a *App) renderEditorPane(c *ui.Context) {
	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Background(Colors.EditorBg).Children(func() {
		tab := a.CurrentTab()
		if tab == nil {
			a.renderWelcomeScreen(c)
			return
		}

		// Flush Zed square tab strip (30px)
		a.renderTabStrip(c, tab)

		// Seamless Zed breadcrumb + quick icon toolbar (26px)
		a.renderBreadcrumbs(c, tab)

		// Apply Zed editor theme and sync live edits to LSP + analyzers
		tab.Editor.Theme = NewEditorTheme(c.Theme())
		tab.Editor.SoftWrap = a.SoftWrap
		if a.ShowMinimap {
			tab.Editor.LineNumbers = editor.LineNumbersRelative
		} else {
			tab.Editor.LineNumbers = editor.LineNumbersOn
		}
		tab.Diff.Wrap = a.SoftWrap
		a.SyncActiveTabEdits(tab)

		// Editor or Diff canvas
		if a.ShowDiff {
			tab.Diff.Layout = editor.DiffLayout(a.DiffLayout)
			if len(tab.Diff.Hunks()) == 0 && !tab.Diff.Comparing() {
				ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Gap(6).Children(func() {
					ui.Text(c, "No unsaved changes").FontSize(14).FontWeight(500).TextColor(Colors.Text)
					ui.Text(c, "Edit "+tab.Name+" to compare against saved disk state.").FontSize(12).TextColor(Colors.TextMuted)
				})
			} else {
				editor.DiffView(c, tab.Diff).Grow(1).FillWidth().MinHeight(0)
			}
		} else {
			editor.View(c, tab.Editor).Grow(1).FillWidth().MinHeight(0).AutoFocus()
		}
	})
}

func (a *App) renderTabStrip(c *ui.Context, active *OpenTab) {
	ui.Row(c).
		FillWidth().
		Height(30).
		AlignItems(ui.Stretch).
		Background(Colors.TabBar).
		BorderWidth(0, 0, 1, 0).
		BorderColor(Colors.Border).
		Shrink(0).
		Children(func() {
			ui.ScrollHorizontal(c).Grow(1).FillHeight().Scrollbars(false).Children(func() {
				ui.Row(c).FillHeight().AlignItems(ui.Stretch).Children(func() {
					for _, t := range a.Tabs {
						tb := t
						isActive := tb.Path == active.Path
						bg := Colors.TabBar
						fg := Colors.TextMuted
						if isActive {
							bg = Colors.EditorBg
							fg = Colors.Text
						}

						tabEl := ui.Row(c).
							Key(tb.Path).
							FillHeight().
							Padding(0, 8, 0, 11).
							Gap(7).
							AlignItems(ui.Center).
							Background(bg).
							BorderWidth(0, 1, 0, 0).
							BorderColor(Colors.Border).
							Cursor(ui.CursorPointer)
						if !isActive && tabEl.Hovered() {
							tabEl.Background(Colors.SurfaceHov)
						}
						ic, icCol := fileIconFor(tb.Name)
						tabEl.Children(func() {
							ui.Icon(c, ic).FontSize(12).TextColor(icCol)
							ui.Text(c, tb.Name).FontSize(12).FontWeight(map[bool]int{true: 500, false: 400}[isActive]).TextColor(fg).NoWrap()
							if tb.Editor.Buffer.Modified() {
								ui.Box(c).Width(6).Height(6).Radius(3).Background(Colors.Accent)
							}
							closeBtn := ui.Box(c).Width(16).Height(16).Radius(3).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Tooltip("Close Tab (⌘W)")
							if closeBtn.Hovered() {
								closeBtn.Background(Colors.SurfaceHov)
							}
							closeBtn.Children(func() {
								ui.Icon(c, icClose).FontSize(10).TextColor(Colors.TextDim)
							})
							if closeBtn.Clicked() {
								a.CloseTab(tb.Path)
							}
						})
						if tabEl.Clicked() {
							a.ActiveTab = tb.Path
							a.SelectedFile = tb.Path
						}
					}
				})
			})

			// Minimal right tab-bar actions (only Save dot when dirty)
			if active.Editor.Buffer.Modified() {
				ui.Row(c).Padding(0, 6).AlignItems(ui.Center).Shrink(0).Children(func() {
					if zedGhostBtn(c, icCheck, "Save", false).Label("Save File").Tooltip("Save Active File (⌘S)").Clicked() {
						a.SaveActiveFile()
					}
				})
			}
		})
}

func (a *App) renderBreadcrumbs(c *ui.Context, tab *OpenTab) {
	ui.Row(c).
		FillWidth().
		Height(26).
		Padding(0, 8, 0, 12).
		Gap(4).
		AlignItems(ui.Center).
		Background(Colors.EditorBg).
		BorderWidth(0, 0, 1, 0).
		BorderColor(Colors.BorderSub).
		Shrink(0).
		Children(func() {
			// Clean Zed-style path breadcrumb ("src/main.cpp")
			ui.Text(c, tab.RelPath).FontSize(11.5).TextColor(Colors.TextMuted).NoWrap()
			if n := len(tab.Breakpoints); n > 0 {
				ui.Text(c, fmt.Sprintf("· %d bp", n)).FontSize(11).TextColor(Colors.Danger).NoWrap()
			}
			ui.Box(c).Grow(1)

			if a.ShowDiff {
				ui.Segmented(c, &a.DiffLayout, "Split", "Unified")
			}

			// Zed-style tiny monochrome icon buttons on the right edge of breadcrumb bar
			if zedIconBtn(c, icSparkles, "Index LSP (CompileDB)", false).Clicked() {
				a.RunCompileDB()
			}
			if zedIconBtn(c, icDiff, "Toggle Diff View", a.ShowDiff).Clicked() {
				a.ShowDiff = !a.ShowDiff
			}
			if zedIconBtn(c, icHash, "Toggle Relative Line Numbers", a.ShowMinimap).Clicked() {
				a.ShowMinimap = !a.ShowMinimap
			}
			if zedIconBtn(c, icWrap, "Toggle Soft Wrap", a.SoftWrap).Clicked() {
				a.SoftWrap = !a.SoftWrap
			}
		})
}

func (a *App) renderWelcomeScreen(c *ui.Context) {
	ui.Column(c).
		Fill().
		AlignItems(ui.Center).
		Justify(ui.Center).
		Padding(28).
		Gap(16).
		Background(Colors.EditorBg).
		Children(func() {
			ui.Column(c).MaxWidth(440).FillWidth().Gap(12).Children(func() {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Image(c, assets.IconSVG()).Width(34).Height(34)
					ui.Text(c, "lioside").FontSize(22).Bold().TextColor(Colors.Text)
				})
				ui.Text(c, "Lightweight native embedded IDE built with Go, MyGo GPU UI, and PlatformIO.").
					FontSize(12.5).TextColor(Colors.TextMuted)

				// Inline 1-click PlatformIO setup banner when pio is missing on a fresh device
				if !a.PIOAvailable {
					ui.Row(c).FillWidth().Padding(10, 12).Gap(10).Radius(6).
						Background(Colors.WarningBg).Border(1, ui.RGBA(229, 192, 123, 0.35)).
						AlignItems(ui.Center).
						Children(func() {
							ui.Icon(c, icWarnTri).FontSize(15).TextColor(Colors.Warning)
							ui.Column(c).Grow(1).Gap(2).Children(func() {
								ui.Text(c, "PlatformIO Core not installed yet").FontSize(12).FontWeight(600).TextColor(Colors.Text)
								ui.Text(c, "Install in 1 click into ~/.platformio/penv — no sudo needed.").FontSize(11).TextColor(Colors.TextMuted)
							})
							if accentPill(c, "Install Now", Colors.Warning, ui.RGB(20, 24, 30), false).Padding(0, 12).Clicked() {
								a.OpenPIOInstaller()
							}
						})
				}

				ui.Row(c).Gap(8).PaddingTop(4).Children(func() {
					if accentPill(c, "New Embedded Project", Colors.Accent, ui.RGB(20, 24, 30), false).Height(28).Padding(0, 14).Tooltip("Create a new PlatformIO project (⌘N)").Clicked() {
						a.NewProjOpen = true
					}
					if compactBtn(c, "Open Folder…", false).Height(28).Padding(0, 14).Tooltip("Open an existing project folder (⌘O)").Clicked() {
						a.OpenFolderDialog()
					}
					if compactBtn(c, "Settings (⌘,)", false).Height(28).Padding(0, 12).Tooltip("Configure font, tab size & startup preferences").Clicked() {
						a.SettingsOpen = true
					}
				})

				// Recent Projects card
				if len(a.Prefs.RecentProjects) > 0 {
					ui.Column(c).FillWidth().Padding(10).Gap(4).Radius(6).
						Background(Colors.Dock).Border(1, Colors.Border).
						Children(func() {
							ui.Text(c, "RECENT PROJECTS").FontSize(10).FontWeight(700).TextColor(Colors.TextDim).Padding(2, 4, 4, 4)
							for _, rec := range a.Prefs.RecentProjects {
								p := rec
								row := ui.Row(c).Key("welcome-rec-"+p).FillWidth().Padding(5, 6).Gap(8).Radius(4).
									AlignItems(ui.Center).Cursor(ui.CursorPointer)
								if row.Hovered() {
									row.Background(Colors.SurfaceHov)
								}
								row.Children(func() {
									ui.Icon(c, icFolder).FontSize(12.5).TextColor(Colors.Accent)
									ui.Column(c).Grow(1).Children(func() {
										ui.Text(c, filepath.Base(p)).FontSize(12).FontWeight(500).TextColor(Colors.Text).NoWrap()
										ui.Text(c, p).FontSize(10).TextColor(Colors.TextDim).NoWrap()
									})
									if zedIconBtn(c, icClose, "Remove from Recent Projects", false).Clicked() {
										a.Prefs.RemoveRecent(p)
										a.SaveAppState()
									}
								})
								if row.Clicked() {
									a.OpenProject(p)
								}
							}
						})
				}

				ui.Column(c).FillWidth().Padding(12).Gap(6).Radius(6).
					Background(Colors.Dock).Border(1, Colors.Border).
					Children(func() {
						shortcutRow(c, a.ShortcutLabel("palette.open"), "Command Palette")
						shortcutRow(c, a.ShortcutLabel("app.settings"), "Settings & Keybindings")
						shortcutRow(c, a.ShortcutLabel("project.new")+" / "+a.ShortcutLabel("project.open"), "New Project / Open Folder")
						shortcutRow(c, a.ShortcutLabel("pio.build")+" / "+a.ShortcutLabel("pio.upload")+" / "+a.ShortcutLabel("pio.test"), "Build / Upload / Run Tests")
						shortcutRow(c, a.ShortcutLabel("view.libraries")+" / "+a.ShortcutLabel("view.boards"), "Libraries / Boards Manager")
					})
			})
		})
}

func shortcutRow(c *ui.Context, keys, desc string) {
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, keys).Font("monospace").FontSize(11).TextColor(Colors.Accent).Width(105).NoWrap()
		ui.Text(c, desc).FontSize(11.5).TextColor(Colors.TextMuted)
	})
}

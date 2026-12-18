package ide

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/internal/serial"
	"github.com/liostech/lioside/internal/sim"
	"github.com/liostech/lioside/pkg/ext"
)

func (a *App) renderSidebarPanel(c *ui.Context) {
	ui.Column(c).Fill().Background(Colors.Dock).MinWidth(0).
		BorderWidth(0, 1, 0, 0).BorderColor(Colors.Border).
		Children(func() {
			// Always-visible 30px Zed top mode strip inside sidebar for 1-click Files / Libs / Boards / Ext switching
			a.renderSidebarTopTabs(c)

			switch a.SidebarMode {
			case SidebarExplorer:
				a.renderExplorerPanel(c)
			case SidebarPlatformIO:
				a.renderPlatformIOPanel(c)
			case SidebarProblems:
				a.renderProblemsSidebar(c)
			case SidebarExtensions:
				a.renderExtensionsPanel(c)
			}
		})
}

func (a *App) renderSidebarTopTabs(c *ui.Context) {
	ui.Row(c).FillWidth().Height(30).Background(Colors.TabBar).
		BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).Shrink(0).
		Children(func() {
			type navItem struct {
				icon   *ui.SVG
				label  string
				tip    string
				active bool
				click  func()
			}
			items := []navItem{
				{
					icon: icFolder, label: "Files", tip: "Project Files (⌘⇧E)",
					active: a.SidebarMode == SidebarExplorer,
					click:  func() { a.SidebarMode = SidebarExplorer },
				},
				{
					icon: icPackage, label: "Libs", tip: "Search & Install Libraries (⌘⇧L)",
					active: a.SidebarMode == SidebarPlatformIO && a.PIOTab == PIOTabLibraries,
					click:  func() { a.OpenLibrariesQuick() },
				},
				{
					icon: icCpu, label: "Boards", tip: "Boards, Platforms & Devices (⌘⇧H)",
					active: a.SidebarMode == SidebarPlatformIO && a.PIOTab != PIOTabLibraries,
					click: func() {
						a.SidebarMode = SidebarPlatformIO
						if a.PIOTab == PIOTabLibraries {
							a.PIOTab = PIOTabBoards
						}
					},
				},
				{
					icon: icBlocks, label: "Ext", tip: "Extensions & Plugin API",
					active: a.SidebarMode == SidebarExtensions,
					click:  func() { a.SidebarMode = SidebarExtensions },
				},
			}
			for _, it := range items {
				item := it
				el := ui.Row(c).Grow(1).FillHeight().Gap(4).
					AlignItems(ui.Center).Justify(ui.Center).
					BorderWidth(0, 1, 0, 0).BorderColor(Colors.BorderSub).
					Cursor(ui.CursorPointer).
					Tooltip(item.tip)
				fg := Colors.TextMuted
				if item.active {
					el.Background(Colors.Dock)
					fg = Colors.Text
				} else if el.Hovered() {
					el.Background(Colors.SurfaceHov)
				}
				el.Children(func() {
					ui.Icon(c, item.icon).FontSize(11.5).TextColor(fg)
					ui.Text(c, item.label).FontSize(11).FontWeight(map[bool]int{true: 600, false: 400}[item.active]).TextColor(fg).NoWrap()
				})
				if el.Clicked() {
					item.click()
				}
			}
		})
}

func (a *App) renderExplorerPanel(c *ui.Context) {
	// Compact project action bar (aligned 26px Row 2 across all IDE panels)
	ui.Row(c).FillWidth().Height(26).Padding(0, 6, 0, 10).Gap(3).AlignItems(ui.Center).
		Background(Colors.Dock).
		BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).Shrink(0).
		Children(func() {
			title := "No Workspace"
			if a.ProjectName != "" {
				title = a.ProjectName
			}
			ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(Colors.Text).NoWrap().Grow(1)
			if a.ProjectDir != "" {
				if zedIconBtn(c, icFilePlus, "New File in Workspace", false).Clicked() {
					a.PromptNewFileIn("src")
				}
				if zedIconBtn(c, icFolderAdd, "New Folder in Workspace", false).Clicked() {
					a.PromptNewFolderIn("")
				}
			}
			if zedIconBtn(c, icOpenFolder, "Open Project Folder (⌘O)", false).Clicked() {
				a.OpenFolderDialog()
			}
			if a.ProjectDir != "" {
				if zedIconBtn(c, icRefresh, "Reload Workspace Files", false).Clicked() {
					a.ReloadWorkspace()
				}
			}
		})

	if a.ProjectDir == "" {
		ui.Column(c).Grow(1).FillWidth().Padding(14).Gap(8).Children(func() {
			ui.Text(c, "No folder open").FontSize(12).FontWeight(500).TextColor(Colors.Text)
			ui.Text(c, "Create an embedded project or open an existing PlatformIO workspace.").
				FontSize(11.5).TextColor(Colors.TextMuted)
			if accentPill(c, "New Embedded Project", Colors.AccentBg, Colors.Accent, false).FillWidth().Tooltip("Create a new PlatformIO project (⌘N)").Clicked() {
				a.NewProjOpen = true
			}
			if compactBtn(c, "Open Folder…", false).FillWidth().Tooltip("Open an existing project folder (⌘O)").Clicked() {
				a.OpenFolderDialog()
			}
		})
		return
	}

	// Crisp 24px Zed-style file tree rows with monochrome vector icons, hover actions & native context menu
	scroll := ui.Scroll(c).Grow(1).FillWidth().Padding(4, 0)
	scroll.ContextMenu(func(m *ui.Menu) {
		if m.Item("New File…").Chosen() {
			a.PromptNewFileIn("")
		}
		if m.Item("New Folder…").Chosen() {
			a.PromptNewFolderIn("")
		}
		m.Separator()
		if m.Item("Reload Workspace").Chosen() {
			a.ReloadWorkspace()
		}
		if m.Item("Reveal Project in Finder").Chosen() {
			a.RevealInFileManager(a.ProjectDir)
		}
	})
	scroll.Children(func() {
		a.renderZedFileNodes(c, a.Files, 0)
	})

	// Quick-access Hardware & Libraries summary at bottom of Explorer (1 click to add board/lib!)
	depCount := 0
	if a.Config != nil {
		for _, env := range a.Config.Envs {
			if env.Name == a.ActiveEnv || a.ActiveEnv == "" {
				depCount = len(env.LibDeps)
				break
			}
		}
	}
	ui.Column(c).FillWidth().Padding(6, 8).Gap(4).
		BorderWidth(1, 0, 0, 0).BorderColor(Colors.Border).Shrink(0).
		Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, icCpu).FontSize(11.5).TextColor(Colors.TextMuted)
				boardTxt := a.ActiveEnv
				if boardTxt == "" {
					boardTxt = "No board env"
				}
				ui.Text(c, boardTxt).FontSize(11).TextColor(Colors.TextMuted).NoWrap().Grow(1)
				if zedGhostBtn(c, icPlus, "Board", false).Tooltip("Add Board or Manage Platforms (⌘⇧H)").Clicked() {
					a.OpenBoardsQuick()
				}
			})
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, icPackage).FontSize(11.5).TextColor(Colors.TextMuted)
				ui.Text(c, fmt.Sprintf("Libraries (%d)", depCount)).FontSize(11).TextColor(Colors.TextMuted).NoWrap().Grow(1)
				if zedGhostBtn(c, icPlus, "Library", false).Tooltip("Search & Install Libraries (⌘⇧L)").Clicked() {
					a.OpenLibrariesQuick()
				}
			})
		})
}

func (a *App) renderZedFileNodes(c *ui.Context, nodes []*pio.FileNode, depth int) {
	indent := float32(10 + depth*14)
	tinyRowIcon := func(icon *ui.SVG, tip string, col ui.Color) bool {
		b := ui.ButtonBase(c).
			Width(18).Height(18).Radius(3).
			AlignItems(ui.Center).Justify(ui.Center).
			Cursor(ui.CursorPointer).
			Label(tip).Tooltip(tip)
		if b.Hovered() {
			b.Background(Colors.Surface)
		}
		b.Children(func() {
			ui.Icon(c, icon).FontSize(11).TextColor(col)
		})
		return b.Clicked()
	}

	for _, n := range nodes {
		node := n
		if node.IsDir {
			open := a.ExpandedDirs[node.Rel]
			row := ui.Row(c).
				Key("dir-"+node.Path).
				FillWidth().
				Height(24).
				Padding(0, 6, 0, indent).
				Gap(4).
				AlignItems(ui.Center).
				Cursor(ui.CursorPointer)
			hovered := row.Hovered()
			if hovered {
				row.Background(Colors.SurfaceHov)
			}
			actionHit := false
			row.Children(func() {
				chev := icChevronRight
				fld := icFolder
				if open {
					chev = icChevronDown
					fld = icFolderOpen
				}
				ui.Icon(c, chev).FontSize(10).TextColor(Colors.TextDim)
				ui.Icon(c, fld).FontSize(12.5).TextColor(Colors.TextMuted)
				ui.Text(c, node.Name).FontSize(12).TextColor(Colors.Text).NoWrap().Grow(1)
				if hovered {
					if tinyRowIcon(icFilePlus, "New File in "+node.Name, Colors.TextMuted) {
						actionHit = true
						a.PromptNewFileIn(node.Rel)
					}
					if tinyRowIcon(icEdit, "Rename "+node.Name, Colors.TextMuted) {
						actionHit = true
						a.PromptRename(node.Path, true)
					}
					if tinyRowIcon(icTrash, "Delete "+node.Name, Colors.Danger) {
						actionHit = true
						a.PromptDelete(node.Path, true)
					}
				}
			})
			row.ContextMenu(func(m *ui.Menu) {
				if m.Item("New File Here…").Chosen() {
					a.PromptNewFileIn(node.Rel)
				}
				if m.Item("New Folder Here…").Chosen() {
					a.PromptNewFolderIn(node.Rel)
				}
				m.Separator()
				if m.Item("Rename…").Chosen() {
					a.PromptRename(node.Path, true)
				}
				if m.Item("Copy Relative Path").Chosen() {
					a.CopyRelPath(node.Path)
				}
				if m.Item("Reveal in Finder").Chosen() {
					a.RevealInFileManager(node.Path)
				}
				m.Separator()
				if m.Item("Delete Folder…").Chosen() {
					a.PromptDelete(node.Path, true)
				}
			})
			if !actionHit && row.Clicked() {
				a.ExpandedDirs[node.Rel] = !open
			}
			if open {
				a.renderZedFileNodes(c, node.Kids, depth+1)
			}
		} else {
			selected := a.ActiveTab == node.Path
			modified := false
			for _, tab := range a.Tabs {
				if tab.Path == node.Path && tab.Editor.Buffer.Modified() {
					modified = true
					break
				}
			}
			row := ui.Row(c).
				Key("file-"+node.Path).
				FillWidth().
				Height(24).
				Padding(0, 6, 0, indent+14).
				Gap(5).
				AlignItems(ui.Center).
				Cursor(ui.CursorPointer)
			hovered := row.Hovered()
			if selected {
				row.Background(Colors.Selected)
			} else if hovered {
				row.Background(Colors.SurfaceHov)
			}
			ic, icCol := fileIconFor(node.Name)
			nameCol := Colors.TextMuted
			if selected {
				nameCol = Colors.Text
			} else if modified {
				nameCol = Colors.Warning
			}
			actionHit := false
			row.Children(func() {
				ui.Icon(c, ic).FontSize(12.5).TextColor(icCol)
				ui.Text(c, node.Name).FontSize(12).TextColor(nameCol).NoWrap().Grow(1)
				if hovered {
					if tinyRowIcon(icEdit, "Rename "+node.Name, Colors.TextMuted) {
						actionHit = true
						a.PromptRename(node.Path, false)
					}
					if tinyRowIcon(icTrash, "Delete "+node.Name, Colors.Danger) {
						actionHit = true
						a.PromptDelete(node.Path, false)
					}
				} else if modified {
					ui.Box(c).Width(6).Height(6).Radius(3).Background(Colors.Warning)
				}
			})
			parentRel := filepath.Dir(node.Rel)
			row.ContextMenu(func(m *ui.Menu) {
				if m.Item("Open").Chosen() {
					a.OpenFile(node.Path)
				}
				if m.Item("Rename…").Chosen() {
					a.PromptRename(node.Path, false)
				}
				if m.Item("Duplicate").Chosen() {
					a.DuplicateFile(node.Path)
				}
				m.Separator()
				if m.Item("New File in Folder…").Chosen() {
					a.PromptNewFileIn(parentRel)
				}
				if m.Item("New Folder in Folder…").Chosen() {
					a.PromptNewFolderIn(parentRel)
				}
				m.Separator()
				if m.Item("Copy Relative Path").Chosen() {
					a.CopyRelPath(node.Path)
				}
				if m.Item("Reveal in Finder").Chosen() {
					a.RevealInFileManager(node.Path)
				}
				m.Separator()
				if m.Item("Delete File…").Chosen() {
					a.PromptDelete(node.Path, false)
				}
			})
			if !actionHit && (row.Clicked() || row.DoubleClicked()) {
				a.OpenFile(node.Path)
			}
		}
	}
}

func (a *App) renderPlatformIOPanel(c *ui.Context) {
	// If in Libraries mode, go straight to Libraries without an extra sub-tab row!
	if a.PIOTab == PIOTabLibraries {
		a.renderLibrariesManager(c)
		return
	}

	// Sub-tabs for hardware management: Boards | Platforms | Devices
	ui.Row(c).FillWidth().Height(26).Background(Colors.Dock).
		BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).Shrink(0).
		Children(func() {
			tabs := []struct {
				label string
				tip   string
				id    int
			}{
				{"Boards", "Browse & Add Target Boards to platformio.ini", PIOTabBoards},
				{"Platforms", "Install or Remove PlatformIO SDK Platforms", PIOTabPlatforms},
				{"Devices", "View Connected USB / Serial Hardware", PIOTabDevices},
			}
			for _, tb := range tabs {
				active := a.PIOTab == tb.id
				el := ui.Box(c).Grow(1).FillHeight().
					AlignItems(ui.Center).Justify(ui.Center).
					BorderWidth(0, 1, 0, 0).BorderColor(Colors.BorderSub).
					Cursor(ui.CursorPointer).
					Tooltip(tb.tip)
				fg := Colors.TextMuted
				if active {
					el.Background(Colors.Selected)
					fg = Colors.Text
				} else if el.Hovered() {
					el.Background(Colors.SurfaceHov)
				}
				el.Children(func() {
					ui.Text(c, tb.label).FontSize(11).FontWeight(map[bool]int{true: 600, false: 400}[active]).TextColor(fg).NoWrap()
				})
				if el.Clicked() {
					a.PIOTab = tb.id
					if tb.id == PIOTabPlatforms {
						a.RefreshPlatformsAsync()
					} else if tb.id == PIOTabDevices {
						a.RefreshPorts()
					}
				}
			}
		})

	switch a.PIOTab {
	case PIOTabBoards:
		a.renderBoardsManager(c)
	case PIOTabPlatforms:
		a.renderPlatformsManager(c)
	case PIOTabDevices:
		a.renderDevicesManager(c)
	}
}

func (a *App) renderBoardsManager(c *ui.Context) {
	ui.Row(c).FillWidth().Padding(6, 8).Gap(4).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).Shrink(0).
		Children(func() {
			inp := ui.TextInput(c, &a.BoardQuery).Placeholder("Search boards (uno, esp32, stm32…)").Grow(1)
			if a.focusBoardSearch {
				inp.AutoFocus()
				a.focusBoardSearch = false
			}
			if inp.Submitted() {
				a.SearchBoardsAsync()
			}
			if a.CatalogLoading {
				ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label("Searching boards")
			} else if zedIconBtn(c, icSearch, "Search All PlatformIO Boards", false).Clicked() {
				a.SearchBoardsAsync()
			}
		})

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		q := strings.ToLower(strings.TrimSpace(a.BoardQuery))
		for _, b := range a.Boards {
			board := b
			if q != "" && !strings.Contains(strings.ToLower(board.ID+" "+board.Name+" "+board.MCU+" "+board.Platform), q) {
				continue
			}
			row := ui.Column(c).Key(board.ID).FillWidth().Padding(7, 10).Gap(3).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub)
			if row.Hovered() {
				row.Background(Colors.SurfaceHov)
			}
			row.Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, board.Name).FontSize(12).FontWeight(500).TextColor(Colors.Text).Grow(1)
					if sim.ResolvePlatformIOBoard(board.ID).Supported {
						statusChip(c, "Sim", Colors.SuccessBg, Colors.Success)
					}
					actionLbl := "+ Add"
					actionTip := "Add [env:" + board.ID + "] to platformio.ini"
					if a.ProjectDir == "" {
						actionLbl = "Use"
						actionTip = "Create a new project using " + board.Name
					}
					if zedGhostBtn(c, nil, actionLbl, false).Tooltip(actionTip).Clicked() {
						a.AddBoardEnv(board)
					}
				})
				meta := fmt.Sprintf("%s · %s · %s", board.ID, board.Platform, board.MCU)
				ui.Text(c, meta).FontSize(10.5).TextColor(Colors.TextMuted)
			})
		}
	})
}

func (a *App) renderPlatformsManager(c *ui.Context) {
	ui.Row(c).FillWidth().Padding(6, 10).Gap(6).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).Shrink(0).
		Children(func() {
			ui.Text(c, "Platforms & Toolchains").FontSize(11).TextColor(Colors.TextMuted).Grow(1)
			if zedIconBtn(c, icRefresh, "Refresh Platforms", false).Clicked() {
				a.RefreshPlatformsAsync()
			}
		})

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		for _, p := range a.Platforms {
			plat := p
			row := ui.Column(c).Key(plat.Name).FillWidth().Padding(8, 10).Gap(3).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub)
			if row.Hovered() {
				row.Background(Colors.SurfaceHov)
			}
			row.Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					title := plat.Title
					if title == "" {
						title = plat.Name
					}
					ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(Colors.Text).Grow(1)
					if plat.Installed {
						statusChip(c, "Installed", Colors.SuccessBg, Colors.Success)
					}
				})
				if plat.Description != "" {
					ui.Text(c, plat.Description).FontSize(10.5).TextColor(Colors.TextMuted)
				}
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).PaddingTop(2).Children(func() {
					ver := plat.Name
					if plat.Version != "" {
						ver += " v" + plat.Version
					}
					ui.Text(c, ver).Font("monospace").FontSize(10.5).TextColor(Colors.TextDim).Grow(1)
					busyThis := a.Activity.Active && a.Activity.Target == plat.Name &&
						(a.Activity.Kind == "install-platform" || a.Activity.Kind == "uninstall-platform")
					if busyThis {
						ui.Row(c).Gap(5).Padding(2, 6).Radius(4).Background(Colors.AccentBg).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).FontSize(10).TextColor(Colors.Accent).Label("Working")
							lbl := "Installing…"
							if a.Activity.Kind == "uninstall-platform" {
								lbl = "Removing…"
							}
							if a.Activity.Progress >= 0 {
								lbl = fmt.Sprintf("%d%%", int(a.Activity.Progress*100+0.5))
							}
							ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(Colors.Accent).NoWrap()
						})
					} else if plat.Installed {
						if zedGhostBtn(c, nil, "Remove", false).Tooltip("Uninstall PlatformIO platform " + plat.Name).Disabled(a.Activity.Active).Clicked() {
							a.UninstallPlatformAsync(plat.Name)
						}
					} else {
						if accentPill(c, "Install", Colors.AccentBg, Colors.Accent, a.Activity.Active).Tooltip("Install PlatformIO platform " + plat.Name).Clicked() {
							a.InstallPlatformAsync(plat.Name)
						}
					}
				})
			})
		}
	})
}

func (a *App) renderLibrariesManager(c *ui.Context) {
	ui.Row(c).FillWidth().Padding(6, 8).Gap(4).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).Shrink(0).
		Children(func() {
			inp := ui.TextInput(c, &a.LibQuery).Placeholder("Search libraries (LovyanGFX, mqtt, json…)").Grow(1)
			if a.focusLibSearch {
				inp.AutoFocus()
				a.focusLibSearch = false
			}
			if inp.Changed() {
				a.ScheduleLibSearch()
			}
			if inp.Submitted() {
				a.SearchLibrariesAsync()
			}
			if a.CatalogLoading {
				ui.Spinner(c).FontSize(11).TextColor(Colors.Accent).Label("Searching registry")
			} else if zedIconBtn(c, icSearch, "Search PlatformIO Library Registry", false).Clicked() {
				a.SearchLibrariesAsync()
			}
		})

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		// Build normalized map of libraries currently installed in active env's lib_deps
		installedDeps := map[string]bool{}
		var projectDeps []string
		if a.Config != nil {
			for _, env := range a.Config.Envs {
				if env.Name == a.ActiveEnv || a.ActiveEnv == "" {
					for _, dep := range env.LibDeps {
						clean := strings.TrimSpace(dep)
						if clean == "" {
							continue
						}
						projectDeps = append(projectDeps, clean)
						base := clean
						if idx := strings.IndexAny(base, "@^~<>="); idx >= 0 {
							base = strings.TrimSpace(base[:idx])
						}
						installedDeps[strings.ToLower(base)] = true
						if _, after, ok := strings.Cut(base, "/"); ok {
							installedDeps[strings.ToLower(after)] = true
						}
					}
					break
				}
			}
		}

		// When search is empty and project has installed libraries, show them cleanly at the top!
		if strings.TrimSpace(a.LibQuery) == "" && len(projectDeps) > 0 {
			ui.Text(c, fmt.Sprintf("INSTALLED IN PROJECT (%d)", len(projectDeps))).
				FontSize(10).FontWeight(600).TextColor(Colors.TextDim).Padding(8, 10, 4, 10)
			for _, dep := range projectDeps {
				spec := dep
				base := dep
				if idx := strings.IndexAny(base, "@^~<>="); idx >= 0 {
					base = strings.TrimSpace(base[:idx])
				}
				owner, name, hasOwner := strings.Cut(base, "/")
				if !hasOwner {
					name = base
					owner = ""
				}
				lib := pio.LibraryInfo{Name: name, Owner: owner}
				row := ui.Row(c).Key("inst-"+spec).FillWidth().Padding(6, 10).Gap(6).
					AlignItems(ui.Center).
					BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub)
				if row.Hovered() {
					row.Background(Colors.SurfaceHov)
				}
				row.Children(func() {
					ui.Column(c).Grow(1).Gap(1).Children(func() {
						ui.Text(c, name).FontSize(11.5).FontWeight(500).TextColor(Colors.Text)
						ui.Text(c, spec).Font("monospace").FontSize(10).TextColor(Colors.TextDim)
					})
					busyRm := a.Activity.Active && a.Activity.Kind == "uninstall-library" && a.Activity.Target == lib.Spec()
					if busyRm {
						ui.Spinner(c).FontSize(10.5).TextColor(Colors.Danger).Label("Removing")
					} else if zedGhostBtn(c, nil, "Uninstall", false).Disabled(a.Activity.Active).Clicked() {
						a.UninstallLibraryAsync(lib)
					}
				})
			}
			ui.Text(c, "POPULAR / REGISTRY").
				FontSize(10).FontWeight(600).TextColor(Colors.TextDim).Padding(10, 10, 4, 10)
		}

		if len(a.Libraries) == 0 {
			msg := "No libraries found."
			if strings.TrimSpace(a.LibQuery) != "" {
				msg = fmt.Sprintf("No libraries found for %q.", a.LibQuery)
			}
			ui.Column(c).FillWidth().Padding(12).Gap(4).Children(func() {
				ui.Text(c, msg).FontSize(11.5).TextColor(Colors.TextMuted)
				if a.CatalogStatus != "" {
					ui.Text(c, a.CatalogStatus).FontSize(10.5).TextColor(Colors.TextDim)
				}
			})
			return
		}

		for _, l := range a.Libraries {
			lib := l
			spec := lib.Spec()
			isAdded := installedDeps[strings.ToLower(spec)] || installedDeps[strings.ToLower(lib.Name)]
			row := ui.Column(c).Key(spec).FillWidth().Padding(8, 10).Gap(3).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub)
			if row.Hovered() {
				row.Background(Colors.SurfaceHov)
			}
			row.Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, lib.Name).FontSize(12).FontWeight(500).TextColor(Colors.Text).Grow(1)
					if isAdded {
						statusChip(c, "Installed", Colors.SuccessBg, Colors.Success)
					} else if lib.Version != "" {
						ui.Text(c, lib.Version).Font("monospace").FontSize(10.5).TextColor(Colors.TextDim)
					}
				})
				if lib.Description != "" {
					desc := lib.Description
					if len(desc) > 120 {
						desc = strings.TrimSpace(desc[:117]) + "…"
					}
					ui.Text(c, desc).FontSize(10.5).TextColor(Colors.TextMuted)
				}
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).PaddingTop(2).Children(func() {
					meta := spec
					if lib.Stars > 0 {
						meta += fmt.Sprintf(" · ★ %d", lib.Stars)
					}
					ui.Text(c, meta).Font("monospace").FontSize(10).TextColor(Colors.TextDim).Grow(1)
					busyLib := a.Activity.Active && a.Activity.Target == spec &&
						(a.Activity.Kind == "install-library" || a.Activity.Kind == "uninstall-library")
					if busyLib {
						ui.Row(c).Gap(5).Padding(2, 6).Radius(4).Background(Colors.AccentBg).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).FontSize(10).TextColor(Colors.Accent).Label("Working")
							lbl := "Installing…"
							if a.Activity.Kind == "uninstall-library" {
								lbl = "Removing…"
							}
							if a.Activity.Progress >= 0 {
								lbl = fmt.Sprintf("%d%%", int(a.Activity.Progress*100+0.5))
							}
							ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(Colors.Accent).NoWrap()
						})
					} else if isAdded {
						if accentPill(c, "Uninstall", Colors.DangerBg, Colors.Danger, a.Activity.Active).Tooltip("Remove " + spec + " from project & re-index LSP").Clicked() {
							a.UninstallLibraryAsync(lib)
						}
					} else if accentPill(c, "Install", Colors.AccentBg, Colors.Accent, a.Activity.Active).Tooltip("Install " + spec + " into project & index headers for autocomplete").Clicked() {
						a.InstallLibraryAsync(lib)
					}
				})
			})
		}
	})
}

func (a *App) renderDevicesManager(c *ui.Context) {
	ui.Row(c).FillWidth().Padding(6, 10).Gap(6).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).Shrink(0).
		Children(func() {
			ui.Text(c, fmt.Sprintf("%d serial device(s)", len(a.Ports))).FontSize(11).TextColor(Colors.TextMuted).Grow(1)
			if zedIconBtn(c, icRefresh, "Rescan Ports", false).Clicked() {
				a.RefreshPorts()
			}
		})

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		if len(a.Ports) == 0 {
			ui.Column(c).FillWidth().Padding(14).Gap(4).Children(func() {
				ui.Text(c, "No USB/serial boards detected").FontSize(12).FontWeight(500).TextColor(Colors.Text)
				ui.Text(c, "Connect your ESP32, Arduino, STM32, or RP2040 and refresh.").FontSize(11).TextColor(Colors.TextMuted)
			})
			return
		}
		for _, p := range a.Ports {
			port := p
			selected := a.SelectedPort == port.Path
			row := ui.Column(c).Key(port.Path).FillWidth().Padding(8, 10).Gap(3).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub)
			if selected {
				row.Background(Colors.Selected)
			} else if row.Hovered() {
				row.Background(Colors.SurfaceHov)
			}
			row.Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, icPlug).FontSize(12).TextColor(map[bool]ui.Color{true: Colors.Accent, false: Colors.TextMuted}[selected])
					ui.Text(c, port.Path).Font("monospace").FontSize(11.5).FontWeight(500).TextColor(Colors.Text).Grow(1)
					if port.VID != "" && port.PID != "" {
						ui.Text(c, port.VID+":"+port.PID).Font("monospace").FontSize(9.5).TextColor(Colors.TextDim).NoWrap()
					}
				})
				if port.DetectedBoard != "" {
					ui.Text(c, port.DetectedBoard).FontSize(10.5).FontWeight(500).TextColor(Colors.Accent)
				} else if port.Description != "" && port.Description != "n/a" {
					ui.Text(c, port.Description).FontSize(10.5).TextColor(Colors.TextMuted)
				}
				ui.Row(c).FillWidth().Gap(4).PaddingTop(2).Children(func() {
					if zedGhostBtn(c, nil, "Select", selected).Clicked() {
						a.SelectedPort = port.Path
					}
					if zedGhostBtn(c, icTerminal, "Monitor", false).Clicked() {
						a.SelectedPort = port.Path
						a.ConnectSerial()
					}
					if port.PermissionDenied && serial.CanFixLinuxUSBPermissions() {
						if accentPill(c, "Fix USB", Colors.WarningBg, Colors.Warning, false).
							Tooltip("Grant immediate udev / dialout permission on Linux").Clicked() {
							a.openUSBPermDialog(port.Path, "", fmt.Sprintf("Permission denied accessing %s on Linux.", port.Path))
						}
					}
				})
			})
		}
	})
}

func (a *App) renderProblemsSidebar(c *ui.Context) {
	diags := a.AllDiagnostics()
	ui.Row(c).FillWidth().Height(30).Padding(0, 6, 0, 10).Gap(6).AlignItems(ui.Center).
		Background(Colors.TabBar).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).Shrink(0).
		Children(func() {
			ui.Text(c, fmt.Sprintf("Problems (%d)", len(diags))).FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
			if zedIconBtn(c, icSparkles, "Index LSP (CompileDB)", false).Clicked() {
				a.RunCompileDB()
			}
		})

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		if len(diags) == 0 {
			ui.Text(c, "No errors or warnings.").FontSize(11.5).TextColor(Colors.TextMuted).Padding(12)
			return
		}
		for i, d := range diags {
			diag := d
			sevLabel, sevCol := diagBadge(diag.Severity)
			row := ui.Column(c).Key(i).FillWidth().Padding(7, 10).Gap(2).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(Colors.SurfaceHov)
			}
			row.Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, sevLabel).FontSize(10).Bold().TextColor(sevCol)
					ui.Text(c, fmt.Sprintf("%s:%d", shortRelPath(a.ProjectDir, diag.File), diag.Line+1)).
						Font("monospace").FontSize(10.5).TextColor(Colors.TextMuted).Grow(1)
					ui.Text(c, diag.Source).FontSize(10).TextColor(Colors.TextDim)
				})
				ui.Text(c, diag.Message).FontSize(11.5).TextColor(Colors.Text)
			})
			if row.Clicked() {
				a.OpenFileAt(diag.File, diag.Line, diag.Col)
			}
		}
	})
}

func (a *App) renderExtensionsPanel(c *ui.Context) {
	exts := a.Registry.Extensions()
	panels := a.Registry.Panels()
	cmds := a.Registry.Commands()

	ui.Row(c).FillWidth().Height(30).Padding(0, 8, 0, 10).Gap(6).AlignItems(ui.Center).
		Background(Colors.TabBar).BorderWidth(0, 0, 1, 0).BorderColor(Colors.Border).Shrink(0).
		Children(func() {
			ui.Icon(c, icBlocks).FontSize(12.5).TextColor(Colors.Accent)
			ui.Text(c, fmt.Sprintf("Extensions (%d)", len(exts))).FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
			ui.Text(c, "pkg/ext").Font("monospace").FontSize(10.5).TextColor(Colors.TextDim)
		})

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		for _, p := range panels {
			panel := p
			ui.Column(c).Key("panel-"+panel.ID).FillWidth().Padding(9, 10).Gap(5).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
				Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, panel.Title).FontSize(12).FontWeight(600).TextColor(Colors.Text).Grow(1)
						if panel.Badge != nil {
							statusChip(c, panel.Badge(), Colors.AccentBg, Colors.Accent)
						}
					})
					if panel.Summary != nil {
						ui.Text(c, panel.Summary()).FontSize(11).TextColor(Colors.TextMuted)
					}
					if panel.Lines != nil {
						for _, ln := range panel.Lines() {
							ui.Text(c, ln).Font("monospace").FontSize(11).TextColor(Colors.Text)
						}
					}
					if panel.Render != nil {
						panel.Render()
					}
					for _, act := range panel.Actions {
						action := act
						if compactBtn(c, action.Label, false).FillWidth().Clicked() {
							go func() {
								ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
								defer cancel()
								_ = action.Run(ctx)
							}()
						}
					}
				})
		}

		for _, rec := range exts {
			ui.Column(c).Key(rec.Manifest.ID).FillWidth().Padding(8, 10).Gap(2).
				BorderWidth(0, 0, 1, 0).BorderColor(Colors.BorderSub).
				Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, rec.Manifest.Name).FontSize(11.5).FontWeight(500).TextColor(Colors.Text).Grow(1)
						if rec.Active {
							ui.Text(c, "v"+rec.Manifest.Version).Font("monospace").FontSize(10.5).TextColor(Colors.Success)
						} else {
							ui.Text(c, "error").FontSize(10.5).TextColor(Colors.Danger)
						}
					})
					ui.Text(c, rec.Manifest.Description).FontSize(10.5).TextColor(Colors.TextMuted)
				})
		}

		if len(cmds) > 0 {
			ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Children(func() {
				ui.Text(c, "Commands").FontSize(10.5).FontWeight(600).TextColor(Colors.TextDim)
				for _, cmd := range cmds {
					cc := cmd
					if zedGhostBtn(c, icPlay, cc.Title, false).FillWidth().Justify(ui.Start).Clicked() {
						a.dispatchCommand("extcmd:" + cc.ID)
					}
				}
			})
		}
	})
}

func diagBadge(sev ext.DiagnosticSeverity) (string, ui.Color) {
	switch sev {
	case ext.SeverityError:
		return "ERR", Colors.Danger
	case ext.SeverityWarning:
		return "WARN", Colors.Warning
	case ext.SeverityHint:
		return "HINT", Colors.Purple
	default:
		return "INFO", Colors.Accent
	}
}

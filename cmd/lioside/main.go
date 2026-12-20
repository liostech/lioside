package main

import (
	"fmt"
	"log"
	"os"
	"runtime/debug"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	updaternative "github.com/egoist/mygo/plugins/updater/native"
	"github.com/egoist/mygo/ui"

	"github.com/liostech/lioside/assets"
	"github.com/liostech/lioside/internal/acp"
	"github.com/liostech/lioside/internal/extensions"
	"github.com/liostech/lioside/internal/ide"
	"github.com/liostech/lioside/internal/pio"
)

// appVersion can be overridden at build time via: -ldflags="-X main.appVersion=v0.1.0"
var appVersion = "0.1.0"

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Printf("lioside %s\n", appVersion)
		return
	}
	// Tune Go GC for low-footprint desktop IDE usage (~25% heap growth headroom, 80 MB soft ceiling)
	// unless the user explicitly overrides via GOGC / GOMEMLIMIT.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(25)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(80 << 20)
	}

	if len(os.Args) == 3 && os.Args[1] == "--sanitize-cdb" {
		if err := pio.SanitizeCompileDB(os.Args[2]); err != nil {
			fmt.Fprintf(os.Stderr, "sanitize compile_commands.json: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--export-icon" {
		if err := os.WriteFile(os.Args[2], assets.IconPNG(512), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "export icon: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--mcp-bridge" {
		if err := acp.RunMCPStdioBridge(os.Args[2]); err != nil {
			fmt.Fprintf(os.Stderr, "mcp bridge: %v\n", err)
			os.Exit(1)
		}
		return
	}

	mygo.App.SetName("lioside")
	mygo.App.SetVersion(appVersion)
	iconPNG := assets.IconPNG(512)
	mygo.Use(updaternative.New(updater.Options{
		Icon: iconPNG,
	}))
	if err := assets.RegisterEmbeddedFonts(); err != nil {
		log.Printf("warning: embedded fonts: %v", err)
	}

	app := ide.NewApp()
	app.EnableUpdater()

	// Register built-in extensions via the public pkg/ext plugin API.
	_ = app.Registry.Register(extensions.NewINILinter())
	_ = app.Registry.Register(extensions.NewFirmwareStats())

	// Optional workspace path passed via CLI: `lioside /path/to/project`
	// Otherwise automatically restore the last opened project & tabs if enabled in preferences.
	if len(os.Args) > 1 && os.Args[1] != "" {
		app.OpenProject(os.Args[1])
	} else {
		app.RestoreLastSession()
	}

	mygo.App.WhenReady(func() {
		updater.OnChange(func() {
			app.SyncUpdaterState()
		})
		app.SyncUpdaterState()

		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{
				Label: "lioside",
				Submenu: []*mygo.MenuItem{
					{Role: mygo.RoleAbout},
					updater.MenuItem(),
					mygo.Separator(),
					{Label: "Settings…", Accelerator: "CmdOrCtrl+,", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.SettingsOpen = true })
					}},
					mygo.Separator(),
					{Role: mygo.RoleHide},
					{Role: mygo.RoleHideOthers},
					mygo.Separator(),
					{Role: mygo.RoleQuit},
				},
			},
			{
				Label: "File",
				Submenu: []*mygo.MenuItem{
					{Label: "New Embedded Project…", Accelerator: "CmdOrCtrl+N", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.NewProjOpen = true })
					}},
					{Label: "Open Project Folder…", Accelerator: "CmdOrCtrl+O", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.OpenFolderDialog()
					}},
					mygo.Separator(),
					{Label: "Save", Accelerator: "CmdOrCtrl+S", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.SaveActiveFile() })
					}},
					{Label: "Settings…", Accelerator: "CmdOrCtrl+,", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.SettingsOpen = true })
					}},
				},
			},
			{Role: mygo.RoleEditMenu},
			{
				Label: "Embedded",
				Submenu: []*mygo.MenuItem{
					{Label: "Build Firmware", Accelerator: "CmdOrCtrl+B", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.RunBuild() })
					}},
					{Label: "Upload Firmware", Accelerator: "CmdOrCtrl+U", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.RunUpload() })
					}},
					{Label: "Run Unit Tests", Accelerator: "CmdOrCtrl+T", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.RunTests("") })
					}},
					{Label: "Create Starter Unity Test", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.CreateStarterTestFile() })
					}},
					{Label: "Toggle Serial Monitor", Accelerator: "CmdOrCtrl+Shift+M", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.ToggleSerial() })
					}},
					{Label: "Toggle Debugger", Accelerator: "CmdOrCtrl+Shift+D", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.ToggleDebug() })
					}},
					mygo.Separator(),
					{Label: "Generate compile_commands.json (LSP)", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.Win.Update(func() { app.RunCompileDB() })
					}},
					{Label: "Refresh Serial Ports", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
						app.RefreshPorts()
					}},
				},
			},
			{Role: mygo.RoleWindowMenu},
		}))

		_ = mygo.App.Dock.SetIcon(iconPNG)

		app.Win = mygo.NewWindow(mygo.WindowOptions{
			Title:           "lioside",
			Width:           1360,
			Height:          860,
			MinWidth:        920,
			MinHeight:       580,
			TitleBarStyle:   mygo.TitleBarHidden,
			TitleBarHeight:  36,
			AutoHideMenuBar: true,
			BackgroundColor: "#1e222a",
			StateKey:        "lioside-main",
			Content:         ui.View(app.View),
		})
		_ = app.Win.SetIcon(iconPNG)
		app.StartBootstrap()
	})

	defer app.Shutdown()

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

package extensions

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/liostech/lioside/internal/lsp"
	"github.com/liostech/lioside/pkg/ext"
)

// INILinterExtension is a built-in extension showcasing the public pkg/ext API.
// It runs LSP-grade validation on platformio.ini in real time and exposes a Command Palette action.
type INILinterExtension struct {
	api *ext.API
}

func NewINILinter() *INILinterExtension { return &INILinterExtension{} }

func (e *INILinterExtension) Manifest() ext.Manifest {
	return ext.Manifest{
		ID:          "leos.ini-linter",
		Name:        "PlatformIO Config LSP & Validator",
		Version:     "1.1.0",
		Description: "Validates platformio.ini options, detects typos, enum errors, and missing keys.",
		Author:      "lioside",
	}
}

func (e *INILinterExtension) Activate(api *ext.API) error {
	e.api = api
	api.RegisterDiagnosticProvider(ext.DiagnosticProvider{
		ID:      "leos.ini-linter.provider",
		Name:    "platformio.ini LSP validator",
		Provide: lsp.DiagnosePlatformIOINI,
	})
	api.RegisterCommand(ext.Command{
		ID:       "ext.ini-linter.validate",
		Title:    "Validate platformio.ini",
		Detail:   "Check environments, option typos, board IDs, and monitor speeds",
		Keywords: "platformio ini lint check config lsp",
		Category: "PlatformIO",
		Run: func(ctx context.Context) error {
			dir := api.Host().ProjectDir()
			if dir == "" {
				api.Notify("No Project Open", "Open or create a PlatformIO project first.", true)
				return nil
			}
			iniPath := filepath.Join(dir, "platformio.ini")
			data, err := os.ReadFile(iniPath)
			if err != nil {
				api.Notify("platformio.ini Missing", err.Error(), true)
				return err
			}
			diags := lsp.DiagnosePlatformIOINI(iniPath, string(data))
			api.Host().PublishDiagnostics("ini-linter", iniPath, diags)
			if len(diags) == 0 {
				api.Notify("platformio.ini Valid", "No configuration issues found.", false)
			} else {
				api.Notify("platformio.ini Issues", fmt.Sprintf("Found %d issue(s) — check Problems panel.", len(diags)), true)
			}
			return nil
		},
	})
	return nil
}

func (e *INILinterExtension) Deactivate() error { return nil }

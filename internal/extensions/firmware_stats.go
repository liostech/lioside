package extensions

import (
	"context"
	"fmt"
	"sync"

	"github.com/liostech/lioside/internal/pio"
	"github.com/liostech/lioside/pkg/ext"
)

// FirmwareStatsExtension tracks RAM & Flash footprint from PlatformIO builds using pkg/ext.
type FirmwareStatsExtension struct {
	mu      sync.RWMutex
	metrics pio.BuildMetrics
	lastEnv string
	unsub   func()
}

func NewFirmwareStats() *FirmwareStatsExtension { return &FirmwareStatsExtension{} }

func (e *FirmwareStatsExtension) Manifest() ext.Manifest {
	return ext.Manifest{
		ID:          "leos.firmware-stats",
		Name:        "Firmware Memory Inspector",
		Version:     "1.0.0",
		Description: "Parses RAM & Flash utilization from builds and exposes quick memory reports.",
		Author:      "lioside",
	}
}

func (e *FirmwareStatsExtension) Activate(api *ext.API) error {
	e.unsub = api.Events().Subscribe(ext.EventBuildFinished, func(ev ext.Event) {
		out := ev.String("output")
		m := pio.ParseBuildMetrics(out)
		if m.HasRAM || m.HasFlash {
			e.mu.Lock()
			e.metrics = m
			e.lastEnv = ev.String("env")
			e.mu.Unlock()
		}
	})

	api.RegisterPanel(ext.Panel{
		ID:    "leos.firmware-stats.panel",
		Title: "Firmware Footprint",
		Badge: func() string {
			e.mu.RLock()
			defer e.mu.RUnlock()
			if e.metrics.HasFlash {
				return fmt.Sprintf("%.0f%% Flash", e.metrics.Flash.Percent)
			}
			return "No build"
		},
		Summary: func() string {
			e.mu.RLock()
			defer e.mu.RUnlock()
			if !e.metrics.HasRAM && !e.metrics.HasFlash {
				return "Run Build (Cmd+B) to inspect RAM & Flash usage."
			}
			return fmt.Sprintf("Last build target: %s", e.lastEnv)
		},
		Lines: func() []string {
			e.mu.RLock()
			defer e.mu.RUnlock()
			if !e.metrics.HasRAM && !e.metrics.HasFlash {
				return nil
			}
			var lines []string
			if e.metrics.HasRAM {
				lines = append(lines, fmt.Sprintf("RAM:   %5.1f%% (%d / %d B)", e.metrics.RAM.Percent, e.metrics.RAM.UsedBytes, e.metrics.RAM.MaxBytes))
			}
			if e.metrics.HasFlash {
				lines = append(lines, fmt.Sprintf("Flash: %5.1f%% (%d / %d B)", e.metrics.Flash.Percent, e.metrics.Flash.UsedBytes, e.metrics.Flash.MaxBytes))
			}
			return lines
		},
		Actions: []ext.PanelAction{
			{
				Label: "Generate compile_commands.json (LSP)",
				Run: func(ctx context.Context) error {
					args := []string{"run", "-t", "compiledb"}
					if env := api.Host().ActiveEnv(); env != "" {
						args = append(args, "-e", env)
					}
					api.Host().LogOutput("$ pio " + fmt.Sprint(args))
					out, err := api.Host().RunPIO(ctx, args...)
					if out != "" {
						api.Host().LogOutput(out)
					}
					if err != nil {
						api.Notify("CompileDB Failed", err.Error(), true)
						return err
					}
					api.Notify("CompileDB Ready", "clangd index refreshed.", false)
					return nil
				},
			},
		},
	})

	api.RegisterCommand(ext.Command{
		ID:       "ext.firmware-stats.report",
		Title:    "Show Firmware Memory Report",
		Detail:   "Display last parsed RAM & Flash usage",
		Keywords: "ram flash memory footprint size",
		Category: "Embedded",
		Run: func(ctx context.Context) error {
			e.mu.RLock()
			m := e.metrics
			e.mu.RUnlock()
			if !m.HasRAM && !m.HasFlash {
				api.Notify("Firmware Footprint", "Build the project first to compute RAM/Flash usage.", false)
				return nil
			}
			api.Notify(
				"Firmware Memory Report",
				fmt.Sprintf("RAM %.1f%% (%d B) · Flash %.1f%% (%d B)", m.RAM.Percent, m.RAM.UsedBytes, m.Flash.Percent, m.Flash.UsedBytes),
				false,
			)
			return nil
		},
	})
	return nil
}

func (e *FirmwareStatsExtension) Deactivate() error {
	if e.unsub != nil {
		e.unsub()
	}
	return nil
}

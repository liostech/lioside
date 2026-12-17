package ext_test

import (
	"context"
	"testing"

	"github.com/liostech/lioside/internal/extensions"
	"github.com/liostech/lioside/pkg/ext"
)

type mockHost struct {
	notified int
}

func (m *mockHost) ProjectDir() string                                  { return "/tmp/proj" }
func (m *mockHost) ActiveEnv() string                                   { return "esp32dev" }
func (m *mockHost) ActivePort() string                                  { return "/dev/cu.usbserial-0001" }
func (m *mockHost) ActiveBaud() int                                     { return 115200 }
func (m *mockHost) RunPIO(context.Context, ...string) (string, error)   { return "ok", nil }
func (m *mockHost) LogOutput(string)                                    {}
func (m *mockHost) Notify(string, string, bool)                         { m.notified++ }
func (m *mockHost) PublishDiagnostics(string, string, []ext.Diagnostic) {}

func TestExtensionRegistryAndBuiltins(t *testing.T) {
	host := &mockHost{}
	reg := ext.NewRegistry(host)

	if err := reg.Register(extensions.NewINILinter()); err != nil {
		t.Fatalf("register ini linter: %v", err)
	}
	if err := reg.Register(extensions.NewFirmwareStats()); err != nil {
		t.Fatalf("register firmware stats: %v", err)
	}

	if got := len(reg.Extensions()); got != 2 {
		t.Fatalf("expected 2 extensions, got %d", got)
	}
	if got := len(reg.Commands()); got < 2 {
		t.Fatalf("expected >=2 commands, got %d", got)
	}

	// Verify INI diagnostic provider flags missing board/platform
	diags := reg.CollectDiagnostics("/tmp/proj/platformio.ini", "[env:bad]\nmonitor_speed = 99\n")
	if len(diags) < 2 {
		t.Fatalf("expected INI linter diagnostics, got %+v", diags)
	}

	// Verify FirmwareStats listens to EventBuildFinished and updates its panel
	reg.Events().Emit(ext.EventBuildFinished, map[string]any{
		"env":    "esp32dev",
		"output": "RAM:   [== ]  12.5% (used 40960 bytes from 327680 bytes)\nFlash: [=== ] 25.0% (used 327680 bytes from 1310720 bytes)\n",
	})
	panels := reg.Panels()
	if len(panels) != 1 || panels[0].Badge() != "25% Flash" {
		t.Fatalf("unexpected firmware stats panel: %+v", panels)
	}

	ok, err := reg.RunCommand(context.Background(), "ext.firmware-stats.report")
	if !ok || err != nil || host.notified == 0 {
		t.Fatalf("expected command to run and notify: ok=%v err=%v notified=%d", ok, err, host.notified)
	}

	reg.Shutdown()
}

package sim

import (
	"strings"
	"testing"
)

func TestPartGuideCatalogAndContext(t *testing.T) {
	// 1. Exact part lookup returns Lioslab pin names & electrical descriptions
	servoInfo := FormatPartCatalogQuery("servo")
	for _, want := range []string{`type="servo"`, "<id>.GND", "<id>.V+", "<id>.PWM"} {
		if !strings.Contains(servoInfo, want) {
			t.Fatalf("expected %q in servo info, got:\n%s", want, servoInfo)
		}
	}

	// 2. Empty query lists all categories & valid component types
	catalog := FormatPartCatalogQuery("")
	if !strings.Contains(catalog, "servo") || !strings.Contains(catalog, "buzzer") || !strings.Contains(catalog, "ssd1306") {
		t.Fatalf("expected full catalog summary, got:\n%s", catalog)
	}

	// 3. Prompt context auto-injects mentioned + placed part pinouts
	d := DefaultDiagram("esp32s3")
	ctx := FormatPartsContextForPrompt("Help Me add servo on this simulator", d)
	if !strings.Contains(ctx, `type="servo"`) || !strings.Contains(ctx, "<id>.PWM") || !strings.Contains(ctx, "<id>.V+") {
		t.Fatalf("expected servo pinout in prompt context, got:\n%s", ctx)
	}
	if !strings.Contains(ctx, `type="led"`) {
		t.Fatalf("expected already-placed led pinout in prompt context, got:\n%s", ctx)
	}

	// 4. Hardware prompt detection (English + Indonesian)
	for _, p := range []string{
		"Help Me add servo on this simulator",
		"tolong pasang buzzer di pin 4",
		"connect oled ssd1306 to esp32",
	} {
		if !PromptMentionsHardware(p) {
			t.Fatalf("expected PromptMentionsHardware(%q) = true", p)
		}
	}
	if PromptMentionsHardware("explain C++ pointers") {
		t.Fatalf("expected pure software question not to trigger hardware context")
	}

	// 5. Servo terminal alias normalization (VCC->V+, SIG->PWM, GND->GND)
	inst, ok := d.AddPart("servo")
	if !ok {
		t.Fatalf("failed to add servo")
	}
	bd := BoardByID("esp32s3")
	cases := map[string]string{
		inst.ID + ".VCC": inst.ID + ".V+",
		inst.ID + ".SIG": inst.ID + ".PWM",
		inst.ID + ".GND": inst.ID + ".GND",
	}
	for in, want := range cases {
		got, err := d.NormalizeTerminal(bd, in)
		if err != nil {
			t.Fatalf("NormalizeTerminal(%q) error: %v", in, err)
		}
		if got != want {
			t.Fatalf("NormalizeTerminal(%q) = %q, want %q", in, got, want)
		}
	}
}

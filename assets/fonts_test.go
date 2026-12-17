package assets

import "testing"

func TestRegisterEmbeddedFonts(t *testing.T) {
	if err := RegisterEmbeddedFonts(); err != nil {
		t.Fatalf("RegisterEmbeddedFonts failed: %v", err)
	}
	if len(jbMonoRegular) == 0 || len(jbMonoBold) == 0 || len(jbMonoMedium) == 0 || len(jbMonoItalic) == 0 {
		t.Fatal("expected all 4 JetBrains Mono TTF faces embedded")
	}
}

func TestIconSVGAndPNG(t *testing.T) {
	svg := IconSVG()
	if svg == nil {
		t.Fatal("expected parsed icon SVG")
	}
	if unsup := svg.Unsupported(); len(unsup) > 0 {
		t.Fatalf("icon SVG uses unsupported primitives: %v", unsup)
	}
	pngBytes := IconPNG(512)
	if len(pngBytes) < 100 {
		t.Fatalf("expected non-empty 512x512 PNG, got %d bytes", len(pngBytes))
	}
}

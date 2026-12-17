package lang

import (
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func TestLanguageDetectionAndINITokenizer(t *testing.T) {
	iniLang := LanguageForFile("platformio.ini", "")
	if iniLang == nil || iniLang.Name != "PlatformIO INI" {
		t.Fatalf("expected PlatformIO INI language, got %v", iniLang)
	}

	inoLang := LanguageForFile("sketch.ino", "void setup() {}")
	if inoLang == nil {
		t.Fatalf("expected C++ language for .ino file")
	}

	toks, _ := iniLang.Tokenizer.Tokenize("[env:esp32dev]", 0, nil)
	if len(toks) == 0 || toks[0].Kind != editor.TokenKeyword {
		t.Fatalf("expected section header token keyword, got %+v", toks)
	}

	toks2, _ := iniLang.Tokenizer.Tokenize("monitor_speed = 115200", 0, nil)
	if len(toks2) < 3 || toks2[0].Kind != editor.TokenProperty || toks2[2].Kind != editor.TokenNumber {
		t.Fatalf("unexpected key=number tokens: %+v", toks2)
	}
}

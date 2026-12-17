package assets

import (
	_ "embed"
	"fmt"
	"sync"

	"github.com/egoist/mygo/ui"
)

// DefaultMonoFont is the embedded JetBrains Mono family name.
const DefaultMonoFont = "JetBrains Mono"

//go:embed fonts/JetBrainsMono-Regular.ttf
var jbMonoRegular []byte

//go:embed fonts/JetBrainsMono-Medium.ttf
var jbMonoMedium []byte

//go:embed fonts/JetBrainsMono-Bold.ttf
var jbMonoBold []byte

//go:embed fonts/JetBrainsMono-Italic.ttf
var jbMonoItalic []byte

var (
	fontsOnce sync.Once
	fontsErr  error
)

// RegisterEmbeddedFonts registers the embedded JetBrains Mono family (Regular, Medium, Bold, Italic)
// with MyGo's native text shaper so it works out of the box without system installation.
func RegisterEmbeddedFonts() error {
	fontsOnce.Do(func() {
		faces := []struct {
			name string
			data []byte
		}{
			{"Regular", jbMonoRegular},
			{"Medium", jbMonoMedium},
			{"Bold", jbMonoBold},
			{"Italic", jbMonoItalic},
		}
		for _, f := range faces {
			if err := ui.RegisterFont(f.data, DefaultMonoFont); err != nil {
				fontsErr = fmt.Errorf("register JetBrains Mono %s: %w", f.name, err)
				return
			}
		}
	})
	return fontsErr
}

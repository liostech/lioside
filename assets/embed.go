package assets

import (
	"bytes"
	_ "embed"
	"image/color"
	"image/png"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed icon.svg
var IconSVGBytes []byte

var (
	iconOnce sync.Once
	iconSVG  *ui.SVG
)

// IconSVG returns the parsed vector SVG for the lioside app icon.
func IconSVG() *ui.SVG {
	iconOnce.Do(func() {
		iconSVG = ui.MustParseSVG(IconSVGBytes)
	})
	return iconSVG
}

// IconPNG renders the embedded SVG icon into an RGBA PNG of size x size pixels.
func IconPNG(size int) []byte {
	img := IconSVG().Image(size, size, color.White)
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

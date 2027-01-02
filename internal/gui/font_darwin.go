//go:build darwin

package gui

import (
	"os"
	"path/filepath"
	"sync"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/font/opentype"
)

var (
	sysFontsOnce sync.Once
	sysFontsList []font.FontFace
)

// LoadSystemFonts loads native macOS San Francisco / Helvetica Neue, Persian/Arabic (GeezaPro), and Menlo fonts.
func LoadSystemFonts() []font.FontFace {
	sysFontsOnce.Do(func() {
		home, _ := os.UserHomeDir()
		candidates := []string{
			"/System/Library/Fonts/SFNS.ttf",
			"/System/Library/Fonts/SFNSRounded.ttf",
			"/System/Library/Fonts/HelveticaNeue.ttc",
			"/System/Library/Fonts/GeezaPro.ttc",
			"/System/Library/Fonts/SFNSMono.ttf",
			"/System/Library/Fonts/Menlo.ttc",
		}
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, "Library", "Fonts", "Vazirmatn-Regular.ttf"),
				filepath.Join(home, "Library", "Fonts", "Vazirmatn-VariableFont_wght.ttf"),
			)
		}
		var loaded []font.FontFace
		for _, p := range candidates {
			raw, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			if faces, err := opentype.ParseCollection(raw); err == nil && len(faces) > 0 {
				loaded = append(loaded, faces...)
			}
		}
		if len(loaded) == 0 {
			sysFontsList = gofont.Collection()
			return
		}
		sysFontsList = append(loaded, gofont.Collection()...)
	})
	return sysFontsList
}

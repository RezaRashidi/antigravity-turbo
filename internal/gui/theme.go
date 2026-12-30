package gui

import (
	"image"
	"image/color"
	"sync"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// ApplePalette holds Google Material Design 3 + Antigravity Design Language tokens for Light and Dark themes.
type ApplePalette struct {
	Dark        bool
	Bg          color.NRGBA
	Sidebar     color.NRGBA
	Card        color.NRGBA
	CardAlt     color.NRGBA
	Track       color.NRGBA
	Border      color.NRGBA
	Text        color.NRGBA
	Muted       color.NRGBA
	Accent      color.NRGBA
	PrimaryBtn  color.NRGBA
	PrimaryTxt  color.NRGBA
	TonalBtn    color.NRGBA
	TonalTxt    color.NRGBA
	Green       color.NRGBA
	Amber       color.NRGBA
	Red         color.NRGBA
	SuccessBg   color.NRGBA
	WarnBg      color.NRGBA
	ErrorBg     color.NRGBA
	SelectedBg  color.NRGBA
	SelectedTxt color.NRGBA
	Selection   color.NRGBA
	SidebarTxt  color.NRGBA
}

// Palette returns Light or Dark Material Design 3 theme color tokens.
func Palette(dark bool) ApplePalette {
	if dark {
		return ApplePalette{
			Dark:        true,
			Bg:          color.NRGBA{R: 0x0E, G: 0x11, B: 0x17, A: 0xFF},
			Sidebar:     color.NRGBA{R: 0x13, G: 0x17, B: 0x20, A: 0xFF},
			Card:        color.NRGBA{R: 0x17, G: 0x1C, B: 0x26, A: 0xFF},
			CardAlt:     color.NRGBA{R: 0x1F, G: 0x26, B: 0x34, A: 0xFF},
			Track:       color.NRGBA{R: 0x26, G: 0x2E, B: 0x3F, A: 0xFF},
			Border:      color.NRGBA{R: 0x29, G: 0x32, B: 0x44, A: 0xFF},
			Text:        color.NRGBA{R: 0xEC, G: 0xEF, B: 0xF6, A: 0xFF},
			Muted:       color.NRGBA{R: 0x9C, G: 0xA8, B: 0xBE, A: 0xFF},
			Accent:      color.NRGBA{R: 0x5B, G: 0x9B, B: 0xF8, A: 0xFF},
			PrimaryBtn:  color.NRGBA{R: 0x25, G: 0x63, B: 0xEB, A: 0xFF},
			PrimaryTxt:  color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF},
			TonalBtn:    color.NRGBA{R: 0x24, G: 0x2C, B: 0x3D, A: 0xFF},
			TonalTxt:    color.NRGBA{R: 0xEA, G: 0xEF, B: 0xF7, A: 0xFF},
			Green:       color.NRGBA{R: 0x34, G: 0xD3, B: 0x99, A: 0xFF},
			Amber:       color.NRGBA{R: 0xFB, G: 0xBF, B: 0x24, A: 0xFF},
			Red:         color.NRGBA{R: 0xF8, G: 0x71, B: 0x71, A: 0xFF},
			SuccessBg:   color.NRGBA{R: 0x10, G: 0xB9, B: 0x81, A: 0x24},
			WarnBg:      color.NRGBA{R: 0xF5, G: 0x9E, B: 0x0B, A: 0x24},
			ErrorBg:     color.NRGBA{R: 0xEF, G: 0x44, B: 0x44, A: 0x26},
			SelectedBg:  color.NRGBA{R: 0x1A, G: 0x2E, B: 0x52, A: 0xFF},
			SelectedTxt: color.NRGBA{R: 0xDB, G: 0xEA, B: 0xFE, A: 0xFF},
			Selection:   color.NRGBA{R: 0x1A, G: 0x2E, B: 0x52, A: 0xFF},
			SidebarTxt:  color.NRGBA{R: 0xDB, G: 0xEA, B: 0xFE, A: 0xFF},
		}
	}
	return ApplePalette{
		Dark:        false,
		Bg:          color.NRGBA{R: 0xF3, G: 0xF5, B: 0xF9, A: 0xFF},
		Sidebar:     color.NRGBA{R: 0xEA, G: 0xEE, B: 0xF5, A: 0xFF},
		Card:        color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF},
		CardAlt:     color.NRGBA{R: 0xF8, G: 0xFA, B: 0xFC, A: 0xFF},
		Track:       color.NRGBA{R: 0xEB, G: 0xF0, B: 0xF7, A: 0xFF},
		Border:      color.NRGBA{R: 0xDF, G: 0xE5, B: 0xEF, A: 0xFF},
		Text:        color.NRGBA{R: 0x14, G: 0x19, B: 0x23, A: 0xFF},
		Muted:       color.NRGBA{R: 0x5B, G: 0x66, B: 0x7A, A: 0xFF},
		Accent:      color.NRGBA{R: 0x25, G: 0x63, B: 0xEB, A: 0xFF},
		PrimaryBtn:  color.NRGBA{R: 0x25, G: 0x63, B: 0xEB, A: 0xFF},
		PrimaryTxt:  color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF},
		TonalBtn:    color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF},
		TonalTxt:    color.NRGBA{R: 0x1E, G: 0x29, B: 0x3B, A: 0xFF},
		Green:       color.NRGBA{R: 0x15, G: 0x80, B: 0x3D, A: 0xFF},
		Amber:       color.NRGBA{R: 0xB4, G: 0x53, B: 0x09, A: 0xFF},
		Red:         color.NRGBA{R: 0xDC, G: 0x26, B: 0x26, A: 0xFF},
		SuccessBg:   color.NRGBA{R: 0x16, G: 0xA3, B: 0x4A, A: 0x1A},
		WarnBg:      color.NRGBA{R: 0xD9, G: 0x77, B: 0x06, A: 0x1A},
		ErrorBg:     color.NRGBA{R: 0xDC, G: 0x26, B: 0x26, A: 0x18},
		SelectedBg:  color.NRGBA{R: 0xDB, G: 0xEA, B: 0xFE, A: 0xFF},
		SelectedTxt: color.NRGBA{R: 0x1E, G: 0x3A, B: 0x8A, A: 0xFF},
		Selection:   color.NRGBA{R: 0xDB, G: 0xEA, B: 0xFE, A: 0xFF},
		SidebarTxt:  color.NRGBA{R: 0x1E, G: 0x3A, B: 0x8A, A: 0xFF},
	}
}

var (
	cachedShaperOnce sync.Once
	cachedShaper     *text.Shaper
	lightThemeOnce   sync.Once
	darkThemeOnce    sync.Once
	lightTheme       *material.Theme
	darkTheme        *material.Theme
)

func getSystemShaper() *text.Shaper {
	cachedShaperOnce.Do(func() {
		cachedShaper = text.NewShaper(text.WithCollection(LoadSystemFonts()))
	})
	return cachedShaper
}

func buildAppleTheme(dark bool) *material.Theme {
	th := material.NewTheme()
	th.Shaper = getSystemShaper()
	th.TextSize = unit.Sp(16)
	pal := Palette(dark)
	th.Bg = pal.Bg
	th.Fg = pal.Text
	th.ContrastBg = pal.PrimaryBtn
	th.ContrastFg = pal.PrimaryTxt
	return th
}

// NewAppleTheme returns the cached singleton Gio Material theme backed by OS system fonts and M3 palette colors.
func NewAppleTheme(dark bool) (*material.Theme, ApplePalette) {
	pal := Palette(dark)
	if dark {
		darkThemeOnce.Do(func() {
			darkTheme = buildAppleTheme(true)
		})
		return darkTheme, pal
	}
	lightThemeOnce.Do(func() {
		lightTheme = buildAppleTheme(false)
	})
	return lightTheme, pal
}

func fillRect(gtx layout.Context, size image.Point, radius unit.Dp, fill, border color.NRGBA) {
	fillRectStroke(gtx, size, radius, fill, border, 1)
}

func fillRectStroke(gtx layout.Context, size image.Point, radius unit.Dp, fill, border color.NRGBA, strokeWidthDp float32) {
	if size.X <= 0 || size.Y <= 0 {
		return
	}
	r := gtx.Dp(radius)
	if r > size.Y/2 && size.Y > 0 {
		r = size.Y / 2
	}
	if r > size.X/2 && size.X > 0 {
		r = size.X / 2
	}
	rr := clip.UniformRRect(image.Rectangle{Max: size}, r)
	stack := rr.Push(gtx.Ops)
	paint.ColorOp{Color: fill}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	stack.Pop()

	if border.A > 0 && strokeWidthDp > 0 {
		stroke := clip.Stroke{Path: rr.Path(gtx.Ops), Width: float32(gtx.Dp(unit.Dp(strokeWidthDp)))}.Op().Push(gtx.Ops)
		paint.ColorOp{Color: border}.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		stroke.Pop()
	}
}

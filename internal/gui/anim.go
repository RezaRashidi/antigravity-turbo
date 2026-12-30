package gui

import (
	"image"
	"image/color"
	"math"
	"os"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// animFloat interpolates smoothly toward a target value using ease-out cubic
// and stops requesting frames completely once settled (zero idle CPU usage).
type animFloat struct {
	init      bool
	start     float32
	target    float32
	val       float32
	startedAt time.Time
	dur       time.Duration
}

func (a *animFloat) SetImmediate(v float32) {
	a.init = true
	a.start = v
	a.target = v
	a.val = v
	a.dur = 0
}

func (a *animFloat) Set(now time.Time, target float32, dur time.Duration) {
	if !a.init {
		a.SetImmediate(target)
		return
	}
	if a.target == target {
		return
	}
	a.start = a.val
	a.target = target
	a.startedAt = now
	if dur <= 0 {
		a.SetImmediate(target)
		return
	}
	a.dur = dur
}

func (a *animFloat) Value(gtx layout.Context) float32 {
	if !a.init {
		return 0
	}
	if a.dur <= 0 || a.val == a.target || gtx.Now.IsZero() {
		a.val = a.target
		return a.val
	}
	elapsed := gtx.Now.Sub(a.startedAt)
	if elapsed <= 0 {
		scheduleAnimFrame(gtx)
		return a.start
	}
	if elapsed >= a.dur {
		a.val = a.target
		return a.val
	}
	t := float32(elapsed) / float32(a.dur)
	// Ease-out cubic: crisp initial velocity with gentle landing.
	inv := 1 - t
	eased := 1 - inv*inv*inv
	a.val = a.start + (a.target-a.start)*eased
	scheduleAnimFrame(gtx)
	return a.val
}

func (a *animFloat) Active() bool {
	return a.init && a.dur > 0 && a.val != a.target
}

func scheduleAnimFrame(gtx layout.Context) {
	if gtx.Now.IsZero() || os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return
	}
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(24 * time.Millisecond)})
}

// uiAnimState stores lightweight frame-driven transition state owned by the UI thread.
type uiAnimState struct {
	lastSection   int
	tabAnim       animFloat
	tabScroll     [len(navLabels)]layout.Position
	toastAnim     animFloat
	lastToastTxt  string
	lastToastKind string
	hoverAnims    map[string]*animFloat
	progressAnims map[string]*animFloat
	cliList       widget.List
	logTailList   widget.List
	cliClearBtn   widget.Clickable
	browseAppBtn  widget.Clickable
	browseIdeBtn  widget.Clickable
	browseImpBtn  widget.Clickable
}

func (u *uiAnimState) init() {
	u.tabAnim.SetImmediate(1)
	u.toastAnim.SetImmediate(0)
	u.hoverAnims = map[string]*animFloat{}
	u.progressAnims = map[string]*animFloat{}
	u.cliList.Axis = layout.Vertical
	u.logTailList.Axis = layout.Vertical
}

func (u *uiAnimState) hoverProgress(gtx layout.Context, key string, active bool) float32 {
	if u.hoverAnims == nil {
		u.hoverAnims = map[string]*animFloat{}
	}
	a := u.hoverAnims[key]
	if a == nil {
		a = &animFloat{}
		if active {
			a.SetImmediate(1)
		} else {
			a.SetImmediate(0)
		}
		u.hoverAnims[key] = a
	}
	target := float32(0)
	if active {
		target = 1
	}
	a.Set(gtx.Now, target, 120*time.Millisecond)
	return a.Value(gtx)
}

func (u *uiAnimState) smoothProgress(gtx layout.Context, key string, frac float32) float32 {
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}
	if u.progressAnims == nil {
		u.progressAnims = map[string]*animFloat{}
	}
	a := u.progressAnims[key]
	if a == nil {
		a = &animFloat{}
		a.SetImmediate(frac)
		u.progressAnims[key] = a
		return frac
	}
	a.Set(gtx.Now, frac, 220*time.Millisecond)
	return a.Value(gtx)
}

func (u *uiAnimState) triggerTabTransition(now time.Time, prevSection int, prevScroll layout.Position, nextSection int) layout.Position {
	if prevSection >= 0 && prevSection < len(u.tabScroll) {
		u.tabScroll[prevSection] = prevScroll
	}
	u.lastSection = nextSection
	u.tabAnim.SetImmediate(0)
	u.tabAnim.Set(now, 1, 170*time.Millisecond)
	if nextSection >= 0 && nextSection < len(u.tabScroll) {
		return u.tabScroll[nextSection]
	}
	return layout.Position{}
}

func mixColor(a, b color.NRGBA, t float32) color.NRGBA {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	lerp := func(x, y uint8) uint8 {
		return uint8(float32(x) + (float32(y)-float32(x))*t + 0.5)
	}
	return color.NRGBA{
		R: lerp(a.R, b.R),
		G: lerp(a.G, b.G),
		B: lerp(a.B, b.B),
		A: lerp(a.A, b.A),
	}
}

func withAlpha(c color.NRGBA, factor float32) color.NRGBA {
	if factor < 0 {
		factor = 0
	} else if factor > 1 {
		factor = 1
	}
	c.A = uint8(float32(c.A)*factor + 0.5)
	return c
}

// drawSpinner renders a crisp Material-style circular rotating arc spinner.
func drawSpinner(gtx layout.Context, col color.NRGBA, sizeDp unit.Dp) layout.Dimensions {
	px := gtx.Dp(sizeDp)
	if px < 10 {
		px = 10
	}
	var angle float64
	if !gtx.Now.IsZero() {
		sec := float64(gtx.Now.UnixNano()%int64(900*time.Millisecond)) / float64(900*time.Millisecond)
		angle = sec * 2 * math.Pi
		scheduleAnimFrame(gtx)
	}
	center := f32.Pt(float32(px)/2, float32(px)/2)
	radius := float32(px)/2 - float32(gtx.Dp(1.5))
	if radius < 3 {
		radius = 3
	}
	strokeW := float32(gtx.Dp(2))
	if strokeW < 1.5 {
		strokeW = 1.5
	}

	// Subtle background ring
	var bgPath clip.Path
	bgPath.Begin(gtx.Ops)
	bgPath.MoveTo(f32.Pt(center.X+radius, center.Y))
	bgPath.ArcTo(center, center, 2*math.Pi)
	bgStroke := clip.Stroke{Path: bgPath.End(), Width: strokeW}.Op().Push(gtx.Ops)
	paint.ColorOp{Color: withAlpha(col, 0.22)}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	bgStroke.Pop()

	// Active 240-degree rotating arc
	startX := center.X + radius*float32(math.Cos(angle))
	startY := center.Y + radius*float32(math.Sin(angle))
	var arcPath clip.Path
	arcPath.Begin(gtx.Ops)
	arcPath.MoveTo(f32.Pt(startX, startY))
	arcPath.ArcTo(center, center, float32(1.35*math.Pi))
	arcStroke := clip.Stroke{Path: arcPath.End(), Width: strokeW}.Op().Push(gtx.Ops)
	paint.ColorOp{Color: col}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	arcStroke.Pop()

	return layout.Dimensions{Size: image.Point{X: px, Y: px}}
}

// drawIndeterminateBar renders a sleek Material 3 indeterminate progress bar across full width.
func drawIndeterminateBar(gtx layout.Context, pal ApplePalette, fill color.NRGBA) layout.Dimensions {
	w := gtx.Constraints.Max.X
	if w <= 0 {
		w = gtx.Dp(320)
	}
	h := gtx.Dp(3)
	if h < 2 {
		h = 2
	}
	size := image.Point{X: w, Y: h}
	fillRectStroke(gtx, size, unit.Dp(2), withAlpha(fill, 0.18), color.NRGBA{}, 0)

	var phase float32 = 0.25
	if !gtx.Now.IsZero() {
		const period = 1350 * time.Millisecond
		phase = float32(gtx.Now.UnixNano()%int64(period)) / float32(period)
		scheduleAnimFrame(gtx)
	}
	barW := int(float32(w) * 0.34)
	if barW < gtx.Dp(48) {
		barW = gtx.Dp(48)
	}
	// Smooth ease-in-out sweep across the full track width.
	t := phase
	eased := t * t * (3 - 2*t)
	startX := int(float32(w+barW)*eased) - barW
	endX := startX + barW
	if startX < 0 {
		startX = 0
	}
	if endX > w {
		endX = w
	}
	if endX > startX {
		rr := clip.UniformRRect(image.Rectangle{
			Min: image.Point{X: startX, Y: 0},
			Max: image.Point{X: endX, Y: h},
		}, h/2)
		st := rr.Push(gtx.Ops)
		paint.ColorOp{Color: fill}.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		st.Pop()
	}
	return layout.Dimensions{Size: size}
}

// layoutScrollableTextCard renders a height-capped vertically scrollable read-only text block
// so long logs or CLI outputs never stretch the page infinitely.
func layoutScrollableTextCard(gtx layout.Context, th *material.Theme, pal ApplePalette, lst *widget.List, maxHeightDp unit.Dp, content layout.Widget) layout.Dimensions {
	cg := gtx
	maxPx := gtx.Dp(maxHeightDp)
	if cg.Constraints.Max.Y <= 0 || cg.Constraints.Max.Y > maxPx {
		cg.Constraints.Max.Y = maxPx
	}
	cg.Constraints.Min.Y = 0
	return material.List(th, lst).Layout(cg, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		return content(gtx)
	})
}

func (s *AppState) layoutCliOutputCard(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	cliOut := s.getCLIOutput()
	if strings.TrimSpace(cliOut) == "" {
		return layout.Dimensions{}
	}
	return appleCard(gtx, pal, unit.Dp(16), func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Bottom: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							h := m3Sub(th, pal, "Last Command / Benchmark Output")
							h.Font.Weight = font.SemiBold
							return h.Layout(gtx)
						}),
						layout.Rigid(s.actionButtonWidget(th, pal, &s.anim.cliClearBtn, "Clear", "", false)),
					)
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layoutScrollableTextCard(gtx, th, pal, &s.anim.cliList, unit.Dp(220), func(gtx layout.Context) layout.Dimensions {
					l := withSel(m3Body(th, pal, cliOut), pal, s.sel("cli:out"))
					l.TextSize = unit.Sp(13.5)
					return l.Layout(gtx)
				})
			}),
		)
	})
}

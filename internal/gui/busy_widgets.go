package gui

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/ncruces/zenity"
)

type busySnapshotState struct {
	jobRunning     bool
	startupLoading bool
	remoteRunning  bool
	guiUpdating    bool
	activeKey      string
	activeLabel    string
	queueLen       int
}

func (s *AppState) busySnapshot() busySnapshotState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return busySnapshotState{
		jobRunning:     s.jobRunning,
		startupLoading: s.startupLoading,
		remoteRunning:  s.remoteCheckRunning,
		guiUpdating:    s.guiUpdating,
		activeKey:      s.activeJobKey,
		activeLabel:    s.activeJobLabel,
		queueLen:       len(s.jobQueue),
	}
}

func (s *AppState) isActionBusy() bool {
	bs := s.busySnapshot()
	return bs.jobRunning || bs.startupLoading || bs.guiUpdating
}

// isConfirmArmedScheduled reports whether a confirm-twice key is armed and schedules an automatic
// frame invalidation at its expiry timestamp so confirm buttons never stay visually stuck.
func (s *AppState) isConfirmArmedScheduled(gtx layout.Context, key string) bool {
	exp, ok := s.confirmKeys[key]
	if !ok {
		return false
	}
	now := time.Now()
	if now.After(exp) {
		delete(s.confirmKeys, key)
		return false
	}
	if !gtx.Now.IsZero() && os.Getenv("ANTIGRAVITY_TEST") != "1" {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Until(exp) + 25*time.Millisecond)})
	}
	return true
}

func (s *AppState) confirmBtnLabel(gtx layout.Context, key, normalLbl, armedLbl string) (string, bool) {
	if s.isConfirmArmedScheduled(gtx, key) {
		return armedLbl, true
	}
	return normalLbl, false
}

// actionButtonWidget renders a Material 3 action button with smooth hover/press feedback,
// automatic gtx.Disabled() locking while background jobs run, and an inline spinner when this button's job is active.
func (s *AppState) actionButtonWidget(th *material.Theme, pal ApplePalette, clk *widget.Clickable, label, jobKey string, primary bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return s.renderActionButton(gtx, th, pal, clk, label, jobKey, primary, false, false)
	}
}

// dangerButtonWidget renders a destructive action button that locks cleanly during active jobs.
func (s *AppState) dangerButtonWidget(th *material.Theme, pal ApplePalette, clk *widget.Clickable, label, jobKey string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return s.renderActionButton(gtx, th, pal, clk, label, jobKey, false, true, false)
	}
}

// disabledButtonWidget renders a button that is explicitly disabled (e.g. already active or boundary move).
func (s *AppState) disabledButtonWidget(th *material.Theme, pal ApplePalette, clk *widget.Clickable, label string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return s.renderActionButton(gtx, th, pal, clk, label, "", false, false, true)
	}
}

func (s *AppState) renderActionButton(
	gtx layout.Context, th *material.Theme, pal ApplePalette,
	clk *widget.Clickable, label, jobKey string,
	primary, danger, forceDisabled bool,
) layout.Dimensions {
	bs := s.busySnapshot()
	isThisActive := false
	switch {
	case jobKey == "remote:check" && bs.remoteRunning:
		isThisActive = true
	case jobKey == "gui:update" && bs.guiUpdating:
		isThisActive = true
	case jobKey != "" && bs.jobRunning && (bs.activeKey == jobKey || (bs.activeKey == "" && bs.activeLabel == jobKey)):
		isThisActive = true
	}

	disabled := forceDisabled || isThisActive
	if !disabled && jobKey != "" {
		if jobKey == "remote:check" {
			disabled = bs.remoteRunning || bs.startupLoading || bs.guiUpdating
		} else {
			disabled = bs.jobRunning || bs.startupLoading || bs.guiUpdating
		}
	}

	bg := pal.TonalBtn
	fg := pal.TonalTxt
	border := mixColor(pal.Border, pal.Text, 0.18)
	if primary {
		bg = pal.PrimaryBtn
		fg = pal.PrimaryTxt
		border = color.NRGBA{}
	} else if danger {
		bg = pal.ErrorBg
		fg = pal.Red
		border = withAlpha(pal.Red, 0.45)
	}

	if isThisActive {
		if primary {
			bg = mixColor(pal.PrimaryBtn, pal.Accent, 0.35)
			fg = pal.PrimaryTxt
		} else {
			bg = pal.SelectedBg
			fg = pal.SelectedTxt
			border = withAlpha(pal.Accent, 0.55)
		}
	} else if disabled {
		bg = mixColor(pal.Track, pal.CardAlt, 0.5)
		fg = withAlpha(pal.Muted, 0.72)
		border = withAlpha(pal.Border, 0.7)
	} else {
		// Smooth hover & press feedback
		hoverKey := fmt.Sprintf("btn:%p", clk)
		hovT := s.anim.hoverProgress(gtx, hoverKey, clk.Hovered())
		if hovT > 0 {
			if primary {
				bg = mixColor(bg, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}, 0.12*hovT)
			} else if danger {
				bg = mixColor(bg, pal.Red, 0.14*hovT)
			} else {
				bg = mixColor(bg, pal.SelectedBg, 0.55*hovT)
				border = mixColor(border, pal.Accent, 0.5*hovT)
			}
		}
		if clk.Pressed() {
			if primary {
				bg = mixColor(bg, pal.Bg, 0.16)
			} else {
				bg = mixColor(bg, pal.Accent, 0.22)
				border = pal.Accent
			}
		}
	}

	btnGtx := gtx
	if disabled {
		btnGtx = gtx.Disabled()
	}

	return clk.Layout(btnGtx, func(gtx layout.Context) layout.Dimensions {
		macro := op.Record(gtx.Ops)
		dims := layout.Inset{Top: unit.Dp(8), Bottom: unit.Dp(8), Left: unit.Dp(14), Right: unit.Dp(14)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			txt := label
			if isThisActive && !strings.HasSuffix(txt, "...") {
				txt = busyActionLabel(label)
			}
			lbl := material.Body2(th, txt)
			lbl.TextSize = unit.Sp(14.5)
			lbl.Font.Weight = font.Medium
			lbl.Color = fg
			if !isThisActive {
				return lbl.Layout(gtx)
			}
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return drawSpinner(gtx, fg, unit.Dp(14))
				}),
				layout.Rigid(layout.Spacer{Width: unit.Dp(7)}.Layout),
				layout.Rigid(lbl.Layout),
			)
		})
		call := macro.Stop()
		fillRectStroke(gtx, dims.Size, unit.Dp(16), bg, border, 1)
		call.Add(gtx.Ops)
		return dims
	})
}

func busyActionLabel(label string) string {
	low := strings.ToLower(label)
	switch {
	case strings.Contains(low, "apply"):
		return "Applying..."
	case strings.Contains(low, "update"):
		return "Updating..."
	case strings.Contains(low, "check"):
		return "Checking..."
	case strings.Contains(low, "install") || strings.Contains(low, "downgrade"):
		return "Installing..."
	case strings.Contains(low, "save"):
		return "Saving..."
	case strings.Contains(low, "refresh") || strings.Contains(low, "sync"):
		return "Syncing..."
	case strings.Contains(low, "bench"):
		return "Benchmarking..."
	case strings.Contains(low, "backup") || strings.Contains(low, "export"):
		return "Exporting..."
	case strings.Contains(low, "restore") || strings.Contains(low, "import"):
		return "Restoring..."
	case strings.Contains(low, "unpatch"):
		return "Unpatching..."
	default:
		return label + "..."
	}
}

// busySwitch renders a Material switch that disables automatically while a background job runs.
func (s *AppState) busySwitch(gtx layout.Context, th *material.Theme, sw *widget.Bool, label string, enabledColor color.NRGBA) layout.Dimensions {
	cg := gtx
	if s.isActionBusy() {
		cg = gtx.Disabled()
	}
	w := material.Switch(th, sw, label)
	w.Color.Enabled = enabledColor
	return w.Layout(cg)
}

// layoutTopActivityBar renders a sleek, zero-lag floating header notification pill overlaid
// at the top-center of the main workspace (never shifts page content).
// While busy: slim 3dp indeterminate bar + spinner chip.
// When finished: zero-CPU static pill with status dot and single-click dismiss (click anywhere or ✕).
func (s *AppState) layoutTopActivityBar(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	bs := s.busySnapshot()
	busy := bs.jobRunning || bs.startupLoading || bs.remoteRunning || bs.guiUpdating
	if busy {
		statusTxt := bs.activeLabel
		if statusTxt == "" {
			switch {
			case bs.guiUpdating:
				statusTxt = "Updating Antigravity Turbo GUI"
			case bs.startupLoading:
				statusTxt = "Loading installed instances & accounts"
			case bs.remoteRunning:
				statusTxt = "Checking updates & releases"
			default:
				statusTxt = "Working"
			}
		}
		if bs.queueLen > 0 {
			statusTxt = fmt.Sprintf("%s (+%d queued)", statusTxt, bs.queueLen)
		}
		return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return drawIndeterminateBar(gtx, pal, pal.Accent)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: unit.Dp(10), Left: unit.Dp(16), Right: unit.Dp(16)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					maxW := gtx.Dp(540)
					if gtx.Constraints.Max.X > 0 && gtx.Constraints.Max.X < maxW {
						maxW = gtx.Constraints.Max.X
					}
					gtx.Constraints.Max.X = maxW
					gtx.Constraints.Min.X = 0
					macro := op.Record(gtx.Ops)
					dims := layout.Inset{Top: unit.Dp(8), Bottom: unit.Dp(8), Left: unit.Dp(14), Right: unit.Dp(16)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return drawSpinner(gtx, pal.Accent, unit.Dp(14))
							}),
							layout.Rigid(layout.Spacer{Width: unit.Dp(9)}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								l := m3BodyBold(th, pal, statusTxt+"...")
								l.TextSize = unit.Sp(13.5)
								l.Color = pal.Text
								return l.Layout(gtx)
							}),
						)
					})
					call := macro.Stop()
					fillRectStroke(gtx, dims.Size, unit.Dp(999), pal.Card, withAlpha(pal.Accent, 0.55), 1.2)
					call.Add(gtx.Ops)
					return dims
				})
			}),
		)
	}

	s.mu.Lock()
	banner, errMsg, expires, kind := s.jobBanner, s.jobErr, s.toastExpires, s.toastKind
	if (errMsg != "" || banner != "") && !expires.IsZero() {
		if time.Now().After(expires) {
			s.jobBanner = ""
			s.jobErr = ""
			s.toastKind = ""
			s.toastDuration = 0
			s.toastExpires = time.Time{}
			banner, errMsg = "", ""
		} else if !gtx.Now.IsZero() && os.Getenv("ANTIGRAVITY_TEST") != "1" {
			gtx.Execute(op.InvalidateCmd{At: expires})
		}
	}
	s.mu.Unlock()
	if banner == "" && errMsg == "" {
		return layout.Dimensions{}
	}
	txt := banner
	if kind == "" {
		kind = "success"
	}
	if errMsg != "" {
		txt = errMsg
		kind = "error"
	}
	dotClr := pal.Accent
	switch kind {
	case "success":
		dotClr = pal.Green
	case "warning":
		dotClr = pal.Amber
	case "error":
		dotClr = pal.Red
	}
	return layout.Inset{Top: unit.Dp(12), Left: unit.Dp(16), Right: unit.Dp(16)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		maxW := gtx.Dp(580)
		if gtx.Constraints.Max.X > 0 && gtx.Constraints.Max.X < maxW {
			maxW = gtx.Constraints.Max.X
		}
		gtx.Constraints.Max.X = maxW
		gtx.Constraints.Min.X = 0
		return s.toastCloseBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			macro := op.Record(gtx.Ops)
			dims := layout.Inset{Top: unit.Dp(9), Bottom: unit.Dp(9), Left: unit.Dp(14), Right: unit.Dp(12)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						sz := gtx.Dp(9)
						fillRectStroke(gtx, image.Point{X: sz, Y: sz}, unit.Dp(999), dotClr, color.NRGBA{}, 0)
						return layout.Dimensions{Size: image.Point{X: sz, Y: sz}}
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						l := m3BodyBold(th, pal, txt)
						l.TextSize = unit.Sp(13.5)
						l.Color = pal.Text
						return l.Layout(gtx)
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						xBg := pal.Track
						xFg := pal.Muted
						if s.toastCloseBtn.Hovered() {
							xBg = pal.SelectedBg
							xFg = pal.Accent
						}
						m := op.Record(gtx.Ops)
						d := layout.Inset{Top: unit.Dp(3), Bottom: unit.Dp(3), Left: unit.Dp(8), Right: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							xl := material.Body2(th, "✕")
							xl.TextSize = unit.Sp(12.5)
							xl.Font.Weight = font.Bold
							xl.Color = xFg
							return xl.Layout(gtx)
						})
						c := m.Stop()
						fillRectStroke(gtx, d.Size, unit.Dp(999), xBg, color.NRGBA{}, 0)
						c.Add(gtx.Ops)
						return d
					}),
				)
			})
			call := macro.Stop()
			pillBg := pal.Card
			if s.toastCloseBtn.Hovered() {
				pillBg = pal.CardAlt
			}
			fillRectStroke(gtx, dims.Size, unit.Dp(999), pillBg, withAlpha(dotClr, 0.55), 1.3)
			call.Add(gtx.Ops)
			return dims
		})
	})
}

// layoutTargetSwitcherBanner renders an inline App / IDE target switcher for addon tabs when Independent Mode
// is enabled or when a patch guard targets s.activeTarget.
func (s *AppState) layoutTargetSwitcherBanner(gtx layout.Context, th *material.Theme, pal ApplePalette, showAlways bool) layout.Dimensions {
	if !showAlways && s.accSnapshot.SharedAppIde {
		return layout.Dimensions{}
	}
	return layout.Inset{Bottom: unit.Dp(10)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return m3WrapRow(gtx, unit.Dp(10), unit.Dp(6),
			func(gtx layout.Context) layout.Dimensions {
				return m3SegmentedTabs(gtx, th, pal, []m3SegTab{
					{Click: &s.targetAppBtn, Label: "Antigravity App", Active: s.activeTarget == "app"},
					{Click: &s.targetIdeBtn, Label: "Antigravity IDE", Active: s.activeTarget == "ide"},
				})
			},
			m3Sub(th, pal, fmt.Sprintf("Target scope: %s (Independent App & IDE mode)", strings.ToUpper(s.activeTarget))).Layout,
		)
	})
}

// browseDirectoryAsync opens a native OS directory picker without blocking the UI thread.
func (s *AppState) browseDirectoryAsync(title string, onPicked func(path string)) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return
	}
	go func() {
		dir, err := zenity.SelectFile(zenity.Title(title), zenity.Directory())
		if err != nil || strings.TrimSpace(dir) == "" {
			return
		}
		s.postUI(func() {
			onPicked(dir)
		})
	}()
}

// browseArchiveAsync opens a native OS archive file picker without blocking the UI thread.
func (s *AppState) browseArchiveAsync(title string, onPicked func(path string)) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return
	}
	go func() {
		fp, err := zenity.SelectFile(
			zenity.Title(title),
			zenity.FileFilter{Name: "Backup Archives", Patterns: []string{"*.tar.gz", "*.tgz", "*.zip"}},
		)
		if err != nil || strings.TrimSpace(fp) == "" {
			return
		}
		s.postUI(func() {
			onPicked(fp)
		})
	}()
}

func (s *AppState) handleShellExtrasEvents(gtx layout.Context) {
	if s.anim.cliClearBtn.Clicked(gtx) {
		s.mu.Lock()
		s.cliOutput = ""
		s.mu.Unlock()
	}
	if s.anim.browseAppBtn.Clicked(gtx) {
		s.browseDirectoryAsync("Select Antigravity App Directory", func(dir string) {
			s.appDirIn.SetText(dir)
		})
	}
	if s.anim.browseIdeBtn.Clicked(gtx) {
		s.browseDirectoryAsync("Select Antigravity IDE Directory", func(dir string) {
			s.ideDirIn.SetText(dir)
		})
	}
	if s.anim.browseImpBtn.Clicked(gtx) {
		s.browseArchiveAsync("Select Backup Archive (.tar.gz)", func(fp string) {
			s.importPathIn.SetText(fp)
		})
	}
}

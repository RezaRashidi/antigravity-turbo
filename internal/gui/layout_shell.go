package gui

import (
	"fmt"
	"image"
	"image/color"
	"runtime"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

func (s *AppState) layoutRoot(gtx layout.Context) {
	th, pal := NewAppleTheme(s.dark)
	fillRect(gtx, gtx.Constraints.Max, unit.Dp(0), pal.Bg, color.NRGBA{})

	if gtx.Constraints.Max.X < gtx.Dp(760) {
		layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return s.layoutCompactTopNav(gtx, th, pal)
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return s.layoutMain(gtx, th, pal)
			}),
		)
		return
	}

	layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.layoutSidebar(gtx, th, pal)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return s.layoutMain(gtx, th, pal)
		}),
	)
}

func displayOSName() string {
	if runtime.GOOS == "darwin" {
		return "macOS"
	}
	return strings.ToUpper(runtime.GOOS[:1]) + runtime.GOOS[1:]
}

func (s *AppState) layoutCompactTopNav(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	osDisplay := displayOSName()
	macro := op.Record(gtx.Ops)
	dims := layout.Inset{Top: unit.Dp(10), Bottom: unit.Dp(10), Left: unit.Dp(14), Right: unit.Dp(14)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		navWidgets := make([]layout.Widget, 0, len(navLabels))
		for _, grp := range navGroups {
			for _, tabIdx := range grp.tabs {
				idx := tabIdx
				navWidgets = append(navWidgets, func(gtx layout.Context) layout.Dimensions {
					active := s.section == idx
					return s.navBtns[idx].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						m := op.Record(gtx.Ops)
						d := layout.Inset{Top: unit.Dp(6), Bottom: unit.Dp(6), Left: unit.Dp(11), Right: unit.Dp(11)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							lbl := material.Body2(th, s.navLabelWithBadge(idx))
							lbl.TextSize = unit.Sp(13.5)
							if active {
								lbl.Font.Weight = font.SemiBold
								lbl.Color = pal.SelectedTxt
							} else {
								lbl.Color = pal.Muted
							}
							return lbl.Layout(gtx)
						})
						c := m.Stop()
						if active {
							fillRectStroke(gtx, d.Size, unit.Dp(999), pal.SelectedBg, color.NRGBA{}, 0)
						} else {
							ht := s.anim.hoverProgress(gtx, fmt.Sprintf("topnav:%d", idx), s.navBtns[idx].Hovered())
							if s.navBtns[idx].Pressed() {
								fillRectStroke(gtx, d.Size, unit.Dp(999), mixColor(pal.CardAlt, pal.SelectedBg, 0.5), color.NRGBA{}, 0)
							} else if ht > 0.01 {
								fillRectStroke(gtx, d.Size, unit.Dp(999), mixColor(pal.Sidebar, pal.CardAlt, ht), color.NRGBA{}, 0)
							}
						}
						c.Add(gtx.Ops)
						return d
					})
				})
			}
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Bottom: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6),
						func(gtx layout.Context) layout.Dimensions {
							t := material.Body1(th, "Antigravity Turbo v"+version.Current()+" • "+osDisplay)
							t.TextSize = unit.Sp(17)
							t.Font.Weight = font.Bold
							t.Color = pal.Text
							return t.Layout(gtx)
						},
						appleButton(th, pal, &s.themeBtn, map[bool]string{true: "Light", false: "Dark"}[s.dark], false).Layout,
						s.refreshActionWidget(th, pal),
						appleButton(th, pal, &s.githubBtn, "Star GitHub", false).Layout,
					)
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6), navWidgets...)
			}),
		)
	})
	call := macro.Stop()
	fillRectStroke(gtx, dims.Size, unit.Dp(0), pal.Sidebar, pal.Border, 1)
	call.Add(gtx.Ops)
	return dims
}

func (s *AppState) layoutSidebar(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	wPx := gtx.Dp(246)
	if gtx.Constraints.Max.X < gtx.Dp(960) {
		wPx = gtx.Dp(216)
	}
	gtx.Constraints.Min.X = wPx
	gtx.Constraints.Max.X = wPx
	fillRectStroke(gtx, gtx.Constraints.Max, unit.Dp(0), pal.Sidebar, pal.Border, 1)

	osDisplay := displayOSName()
	return layout.UniformInset(unit.Dp(16)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				t := material.Body1(th, "Antigravity Turbo")
				t.TextSize = unit.Sp(19)
				t.Font.Weight = font.Bold
				t.Color = pal.Text
				return t.Layout(gtx)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				sub := material.Caption(th, "v"+version.Current()+" • "+osDisplay)
				sub.TextSize = unit.Sp(14)
				sub.Color = pal.Muted
				return layout.Inset{Top: unit.Dp(3), Bottom: unit.Dp(16)}.Layout(gtx, sub.Layout)
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return material.List(th, &s.navList).Layout(gtx, len(navGroups), func(gtx layout.Context, gIdx int) layout.Dimensions {
					grp := navGroups[gIdx]
					var groupItems []layout.FlexChild
					topPad := unit.Dp(2)
					if gIdx > 0 {
						topPad = unit.Dp(12)
						groupItems = append(groupItems, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Top: unit.Dp(6), Bottom: unit.Dp(2), Left: unit.Dp(8), Right: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								sz := image.Point{X: gtx.Constraints.Max.X, Y: 1}
								fillRectStroke(gtx, sz, 0, withAlpha(pal.Border, 0.8), color.NRGBA{}, 0)
								return layout.Dimensions{Size: sz}
							})
						}))
					}
					groupItems = append(groupItems, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: topPad, Bottom: unit.Dp(5), Left: unit.Dp(12), Right: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							h := material.Caption(th, grp.title)
							h.TextSize = unit.Sp(11.5)
							h.Font.Weight = font.Bold
							h.Color = withAlpha(pal.Muted, 0.85)
							return h.Layout(gtx)
						})
					}))
					for _, tabIdx := range grp.tabs {
						idx := tabIdx
						active := s.section == idx
						groupItems = append(groupItems, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Bottom: unit.Dp(3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								return s.navBtns[idx].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
									macro := op.Record(gtx.Ops)
									dims := layout.Inset{Top: unit.Dp(9), Bottom: unit.Dp(9), Left: unit.Dp(13), Right: unit.Dp(13)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
										gtx.Constraints.Min.X = gtx.Constraints.Max.X
										lbl := material.Body2(th, s.navLabelWithBadge(idx))
										lbl.TextSize = unit.Sp(15)
										if active {
											lbl.Font.Weight = font.SemiBold
											lbl.Color = pal.SelectedTxt
										} else {
											lbl.Color = pal.Muted
										}
										return lbl.Layout(gtx)
									})
									call := macro.Stop()
									if active {
										fillRectStroke(gtx, dims.Size, unit.Dp(10), pal.SelectedBg, withAlpha(pal.Accent, 0.28), 1)
										barH := dims.Size.Y - gtx.Dp(14)
										if barH > gtx.Dp(8) {
											bs := op.Offset(image.Pt(0, (dims.Size.Y-barH)/2)).Push(gtx.Ops)
											fillRectStroke(gtx, image.Point{X: gtx.Dp(3), Y: barH}, unit.Dp(2), pal.Accent, color.NRGBA{}, 0)
											bs.Pop()
										}
									} else {
										ht := s.anim.hoverProgress(gtx, fmt.Sprintf("sidenav:%d", idx), s.navBtns[idx].Hovered())
										if s.navBtns[idx].Pressed() {
											fillRectStroke(gtx, dims.Size, unit.Dp(10), mixColor(pal.CardAlt, pal.SelectedBg, 0.45), color.NRGBA{}, 0)
										} else if ht > 0.01 {
											fillRectStroke(gtx, dims.Size, unit.Dp(10), mixColor(pal.Sidebar, pal.CardAlt, ht), color.NRGBA{}, 0)
										}
									}
									call.Add(gtx.Ops)
									return dims
								})
							})
						}))
					}
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx, groupItems...)
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Bottom: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return appleButton(th, pal, &s.githubBtn, "Star on GitHub", false).Layout(gtx)
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				themeTxt := "Light"
				if s.dark {
					themeTxt = "Dark"
				}
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								sw := material.Switch(th, &s.themeBool, "Toggle dark or light theme")
								sw.Color.Enabled = pal.Accent
								return sw.Layout(gtx)
							}),
							layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return s.themeBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
									m := op.Record(gtx.Ops)
									d := layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(4), Left: unit.Dp(6), Right: unit.Dp(6)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
										l := m3BodyBold(th, pal, themeTxt)
										l.TextSize = unit.Sp(13.5)
										return l.Layout(gtx)
									})
									c := m.Stop()
									if s.themeBtn.Hovered() {
										fillRectStroke(gtx, d.Size, unit.Dp(8), pal.CardAlt, color.NRGBA{}, 0)
									}
									c.Add(gtx.Ops)
									return d
								})
							}),
						)
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
					layout.Flexed(1, s.refreshActionWidget(th, pal)),
				)
			}),
		)
	})
}

func (s *AppState) refreshActionWidget(th *material.Theme, pal ApplePalette) layout.Widget {
	if s.getSelfCheck().UpdateAvailable {
		return s.actionButtonWidget(th, pal, &s.refreshBtn, "Update GUI", "gui:update", true)
	}
	return s.actionButtonWidget(th, pal, &s.refreshBtn, "Refresh", "remote:check", false)
}

func (s *AppState) layoutMain(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	return layout.Stack{Alignment: layout.N}.Layout(gtx,
		layout.Expanded(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Inset{Top: unit.Dp(22), Bottom: unit.Dp(22), Left: unit.Dp(24), Right: unit.Dp(24)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				maxContentW := gtx.Dp(1040)
				if gtx.Constraints.Max.X > maxContentW {
					padX := gtx.Metric.PxToDp((gtx.Constraints.Max.X - maxContentW) / 2)
					return layout.Inset{Left: padX, Right: padX}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return s.layoutMainScroll(gtx, th, pal)
					})
				}
				return s.layoutMainScroll(gtx, th, pal)
			})
		}),
		layout.Stacked(func(gtx layout.Context) layout.Dimensions {
			return s.layoutTopActivityBar(gtx, th, pal)
		}),
	)
}

func (s *AppState) layoutMainScroll(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	tabP := s.anim.tabAnim.Value(gtx)
	yOff := int(float32(gtx.Dp(10)) * (1 - tabP))
	if yOff > 0 {
		defer op.Offset(image.Pt(0, yOff)).Push(gtx.Ops).Pop()
	}
	return material.List(th, &s.list).Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		content := func(gtx layout.Context) layout.Dimensions {
			switch s.section {
			case secControl:
				return s.layoutControlCenter(gtx, th, pal)
			case secAccounts:
				return s.layoutAccountsAndQuotas(gtx, th, pal)
			case secCustomModels:
				return s.layoutCustomModelsTab(gtx, th, pal)
			case secCodex:
				return s.layoutCodexTab(gtx, th, pal)
			case secGeminiKey:
				return s.layoutGeminiKeyTab(gtx, th, pal)
			case secPatches:
				return s.layoutPatchesAndUpdates(gtx, th, pal)
			case secRTL:
				return s.layoutRtlAndReading(gtx, th, pal)
			case secUsage:
				return s.layoutUsageTab(gtx, th, pal)
			case secFlags:
				return s.layoutFlagsTab(gtx, th, pal)
			case secBackups:
				return s.layoutBackupsAndData(gtx, th, pal)
			case secNetwork:
				return s.layoutNetworkAndUsage(gtx, th, pal)
			default:
				return s.layoutErrorsAndTraffic(gtx, th, pal)
			}
		}
		sc := s.getSelfCheck()
		s.mu.Lock()
		guiUpd := s.guiUpdating
		guiPct := s.guiUpdatePct
		guiStage := s.guiUpdateStage
		s.mu.Unlock()
		hasTargetRestart := s.hasTargetRestartPending()
		if !sc.UpdateAvailable && !guiUpd && !hasTargetRestart {
			return content(gtx)
		}
		var shellStack []layout.FlexChild
		if sc.UpdateAvailable || guiUpd {
			latV := fallbackDash(sc.LatestVersion)
			reason := sc.Reason
			if reason == "" {
				reason = fmt.Sprintf("Antigravity Turbo GUI is outdated (installed v%s -> v%s available).", version.Current(), latV)
			}
			hdrText := fmt.Sprintf("GUI Outdated — Update Available (v%s -> v%s)", version.Current(), latV)
			hdrColor := pal.Amber
			cardBg, cardBorder := pal.WarnBg, pal.Amber
			if guiUpd {
				hdrText = fmt.Sprintf("Updating Antigravity Turbo GUI (%d%%)", guiPct)
				if strings.TrimSpace(guiStage) != "" {
					reason = guiStage
				} else {
					reason = "Downloading updated release binary..."
				}
				hdrColor = pal.Accent
				cardBg, cardBorder = pal.CardAlt, pal.Accent
			}
			shellStack = append(shellStack, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Bottom: unit.Dp(12)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					macro := op.Record(gtx.Ops)
					dims := layout.UniformInset(unit.Dp(12)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						txtCol := func(gtx layout.Context) layout.Dimensions {
							var colItems []layout.FlexChild
							colItems = append(colItems,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									h := m3BodyBold(th, pal, hdrText)
									h.Color = hdrColor
									return h.Layout(gtx)
								}),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									sub := m3Sub(th, pal, reason)
									sub.Color = pal.Text
									return layout.Inset{Top: unit.Dp(2)}.Layout(gtx, sub.Layout)
								}),
							)
							if guiUpd {
								colItems = append(colItems, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
										barW := gtx.Constraints.Max.X
										if barW <= 0 {
											barW = gtx.Dp(320)
										}
										barH := gtx.Dp(8)
										fillRectStroke(gtx, image.Point{X: barW, Y: barH}, unit.Dp(4), pal.Bg, pal.Border, 1)
										fillW := (barW * guiPct) / 100
										if fillW > 0 {
											if fillW < gtx.Dp(6) && guiPct > 0 {
												fillW = gtx.Dp(6)
											}
											fillRectStroke(gtx, image.Point{X: fillW, Y: barH}, unit.Dp(4), pal.Accent, color.NRGBA{}, 0)
										}
										return layout.Dimensions{Size: image.Point{X: barW, Y: barH}}
									})
								}))
							}
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx, colItems...)
						}
						if guiUpd {
							return txtCol(gtx)
						}
						updBtn := s.actionButtonWidget(th, pal, &s.guiUpdateBtn, "Update & Restart GUI", "gui:update", true)
						if gtx.Constraints.Max.X < gtx.Dp(540) {
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(txtCol),
								layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
								layout.Rigid(updBtn),
							)
						}
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, txtCol),
							layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
							layout.Rigid(updBtn),
						)
					})
					call := macro.Stop()
					fillRectStroke(gtx, dims.Size, unit.Dp(12), cardBg, cardBorder, 1.2)
					call.Add(gtx.Ops)
					return dims
				})
			}))
		}
		if hasTargetRestart {
			shellStack = append(shellStack, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return s.layoutTargetRestartBanners(gtx, th, pal)
			}))
		}
		shellStack = append(shellStack, layout.Rigid(content))
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, shellStack...)
	})
}

func (s *AppState) sectionHeading(th *material.Theme, pal ApplePalette, title string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		l := material.H6(th, title)
		l.TextSize = unit.Sp(23)
		l.Color = pal.Text
		l.Font.Weight = font.Bold
		return layout.Inset{Bottom: unit.Dp(12)}.Layout(gtx, l.Layout)
	}
}

func (s *AppState) layoutEditor(th *material.Theme, pal ApplePalette, ed *widget.Editor, hint string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		macro := op.Record(gtx.Ops)
		dims := layout.UniformInset(unit.Dp(9)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			e := material.Editor(th, ed, hint)
			e.Color = pal.Text
			e.HintColor = pal.Muted
			e.TextSize = unit.Sp(14)
			return e.Layout(gtx)
		})
		call := macro.Stop()
		fillRect(gtx, dims.Size, unit.Dp(10), pal.CardAlt, pal.Border)
		call.Add(gtx.Ops)
		return dims
	}
}

func drawProgressBar(gtx layout.Context, pal ApplePalette, fill color.NRGBA, frac float32) layout.Dimensions {
	w := gtx.Constraints.Max.X
	if w <= 0 {
		w = gtx.Dp(320)
	}
	h := gtx.Dp(6)
	size := image.Point{X: w, Y: h}
	fillRect(gtx, size, unit.Dp(3), pal.CardAlt, color.NRGBA{})
	fw := int(float32(w) * frac)
	if fw > 0 {
		rr := clip.UniformRRect(image.Rectangle{Max: image.Point{X: fw, Y: h}}, gtx.Dp(3))
		st := rr.Push(gtx.Ops)
		paint.ColorOp{Color: fill}.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		st.Pop()
	}
	return layout.Dimensions{Size: size}
}

package gui

import (
	"fmt"
	"image/color"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// Section: RTL & Reading Typography
func (s *AppState) layoutRtlAndReading(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	var children []layout.FlexChild
	children = append(children, layout.Rigid(s.sectionHeading(th, pal, "RTL & Reading Typography (Alt+R)")))
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return appleCard(gtx, pal, unit.Dp(18), func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Bottom: unit.Dp(14)}.Layout(gtx, m3Sub(th, pal, "Configures Persian/Arabic BiDi formatting and readable fonts for both App & IDE (~/.config/antigravity/rtl_config.json).").Layout)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, m3BodyBold(th, pal, "Enable RTL Formatting (Alt+R)").Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return s.busySwitch(gtx, th, &s.rtlEnableBool, "Enable RTL", pal.Green)
						}),
					)
				}),
				layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, m3BodyBold(th, pal, "Force RTL Direction (Keep tables & code LTR)").Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return s.busySwitch(gtx, th, &s.rtlForceBool, "Force RTL", pal.Accent)
						}),
					)
				}),
				layout.Rigid(layout.Spacer{Height: unit.Dp(14)}.Layout),
				layout.Rigid(s.layoutEditor(th, pal, &s.rtlFaIn, "FA / AR Font (default: Vazirmatn)")),
				layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
				layout.Rigid(s.layoutEditor(th, pal, &s.rtlEnIn, "EN Font (default: System)")),
				layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
				layout.Rigid(s.layoutEditor(th, pal, &s.rtlCodeIn, "Code Font (default: System Monospace)")),
				layout.Rigid(layout.Spacer{Height: unit.Dp(14)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6),
						s.actionButtonWidget(th, pal, &s.rtlFsBtn, "Font Size: "+s.rtlCfg.FS+"px", "rtl:fs", false),
						s.actionButtonWidget(th, pal, &s.rtlLhBtn, "Line Height: "+s.rtlCfg.LH, "rtl:lh", false),
						s.actionButtonWidget(th, pal, &s.rtlSaveBtn, "Save Fonts & RTL Config", "rtl:save", true),
					)
				}),
			)
		})
	}))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// Section: Usage & Telemetry (Dedicated tab separated from Experiment Flags)
func (s *AppState) layoutUsageTab(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	rg := s.rangeUsage
	if rg.Range == "" && s.todayUsage.Range != "" {
		rg = s.todayUsage
	}
	allTot := rg.AllAccountsTotals
	if allTot.TotalTokens == 0 {
		allTot = rg.Totals
	}
	allTok := allTot.TotalTokens
	if allTok == 0 {
		allTok = allTot.InputTokens + allTot.CacheReadTokens + allTot.OutputTokens
	}
	promptTot := allTot.InputTokens + allTot.CacheReadTokens
	hitPct := 0.0
	if promptTot > 0 {
		hitPct = float64(allTot.CacheReadTokens) * 100 / float64(promptTot)
	}
	allMods := rg.AllModels
	if len(allMods) == 0 {
		allMods = rg.Models
	}

	makeKpi := func(key, title, bigVal, subVal string, valColor color.NRGBA) m3GridCard {
		return m3GridCard{
			bg:     pal.Card,
			border: pal.Border,
			stroke: 1,
			radius: unit.Dp(14),
			pad:    layout.Inset{Top: unit.Dp(14), Bottom: unit.Dp(14), Left: unit.Dp(16), Right: unit.Dp(16)},
			body: func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(withSel(m3Sub(th, pal, title), pal, s.sel("ukpi:"+key+":t")).Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						v := withSel(m3Title(th, pal, bigVal), pal, s.sel("ukpi:"+key+":v"))
						v.TextSize = unit.Sp(20)
						v.Color = valColor
						return layout.Inset{Top: unit.Dp(5), Bottom: unit.Dp(3)}.Layout(gtx, v.Layout)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						sl := withSel(m3Sub(th, pal, subVal), pal, s.sel("ukpi:"+key+":s"))
						sl.TextSize = unit.Sp(13)
						return sl.Layout(gtx)
					}),
				)
			},
		}
	}

	var children []layout.FlexChild
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Bottom: unit.Dp(14)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							l := material.H6(th, "Usage & Telemetry")
							l.TextSize = unit.Sp(23)
							l.Color = pal.Text
							l.Font.Weight = font.Bold
							return l.Layout(gtx)
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, m3Sub(th, pal, "Live token consumption, cache efficiency, and estimated spend across accounts.").Layout)
						}),
					)
				}),
				layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
				layout.Rigid(s.actionButtonWidget(th, pal, &s.usageDashRefreshBtn, "↻ Refresh", "", false)),
			)
		})
	}))

	// Range selector bar directly on canvas
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Bottom: unit.Dp(14)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			var rRows []layout.FlexChild
			rRows = append(rRows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6),
					s.actionButtonWidget(th, pal, &s.usageRangeBtns[0], "Today", "", s.usageRange == "today"),
					s.actionButtonWidget(th, pal, &s.usageRangeBtns[1], "Yesterday", "", s.usageRange == "yesterday"),
					s.actionButtonWidget(th, pal, &s.usageRangeBtns[2], "48h", "", s.usageRange == "48h"),
					s.actionButtonWidget(th, pal, &s.usageRangeBtns[3], "7 Days", "", s.usageRange == "7d" || s.usageRange == ""),
					s.actionButtonWidget(th, pal, &s.usageRangeBtns[4], "30 Days", "", s.usageRange == "30d"),
					s.actionButtonWidget(th, pal, &s.usageRangeBtns[5], "All Time", "", s.usageRange == "all"),
					s.actionButtonWidget(th, pal, &s.usageRangeBtns[6], "Custom", "", s.usageRange == "custom"),
				)
			}))
			if s.usageRange == "custom" {
				rRows = append(rRows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6),
							func(gtx layout.Context) layout.Dimensions {
								gtx.Constraints.Min.X = gtx.Dp(135)
								gtx.Constraints.Max.X = gtx.Dp(155)
								return s.layoutEditor(th, pal, &s.usageFromIn, "From YYYY-MM-DD")(gtx)
							},
							func(gtx layout.Context) layout.Dimensions {
								gtx.Constraints.Min.X = gtx.Dp(135)
								gtx.Constraints.Max.X = gtx.Dp(155)
								return s.layoutEditor(th, pal, &s.usageToIn, "To YYYY-MM-DD")(gtx)
							},
							s.actionButtonWidget(th, pal, &s.usageCustomApplyBtn, "Apply Range", "", true),
						)
					})
				}))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rRows...)
		})
	}))

	// 4 Equal-Height KPI Cards directly on canvas
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Bottom: unit.Dp(16)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return m3EqualCardGrid(gtx, unit.Dp(175), unit.Dp(12), unit.Dp(12),
				makeKpi("tot", "Total Tokens", formatCompactTokensGo(allTok), fmt.Sprintf("%d turns • %d chats", allTot.Turns, allTot.Sessions), pal.Text),
				makeKpi("io", "Input / Output", formatCompactTokensGo(allTot.InputTokens)+" / "+formatCompactTokensGo(allTot.OutputTokens), "Direct prompt & completion", pal.Text),
				makeKpi("cache", "Cache Read", formatCompactTokensGo(allTot.CacheReadTokens), fmt.Sprintf("%.1f%% cache hit rate", hitPct), pal.Green),
				makeKpi("cost", "Estimated Spend", fmt.Sprintf("$%.4f", allTot.CostUsd), "Selected range total", pal.Accent),
			)
		})
	}))

	if len(allMods) > 0 {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return appleCard(gtx, pal, unit.Dp(18), func(gtx layout.Context) layout.Dimensions {
				var rows []layout.FlexChild
				rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Bottom: unit.Dp(8)}.Layout(gtx, m3Title(th, pal, "Models Breakdown").Layout)
				}))
				for idx, m := range allMods {
					mod := m
					isLast := idx == len(allMods)-1
					rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return m3DividerRow(gtx, pal, isLast, func(gtx layout.Context) layout.Dimensions {
							leftW := func(gtx layout.Context) layout.Dimensions {
								return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
									layout.Rigid(withSel(m3BodyBold(th, pal, mod.Model), pal, s.sel(fmt.Sprintf("u:gm:%d:n", idx))).Layout),
									layout.Rigid(func(gtx layout.Context) layout.Dimensions {
										sub := withSel(m3Sub(th, pal, fmt.Sprintf("In %s · Out %s · Cache %s · %d turns",
											formatCompactTokensGo(mod.InputTokens), formatCompactTokensGo(mod.OutputTokens), formatCompactTokensGo(mod.CacheReadTokens), mod.Turns)), pal, s.sel(fmt.Sprintf("u:gm:%d:s", idx)))
										sub.TextSize = unit.Sp(13)
										return layout.Inset{Top: unit.Dp(2)}.Layout(gtx, sub.Layout)
									}),
								)
							}
							rightW := func(gtx layout.Context) layout.Dimensions {
								return m3WrapRow(gtx, unit.Dp(6), unit.Dp(4),
									m3TonalPillWidget(th, pal.Track, pal.Text, formatCompactTokensGo(mod.TotalTokens)+" tok"),
									m3TonalPillWidget(th, pal.SelectedBg, pal.SelectedTxt, fmt.Sprintf("$%.4f", mod.CostUsd)),
								)
							}
							return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
								layout.Flexed(1, leftW),
								layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
								layout.Rigid(rightW),
							)
						})
					}))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
			})
		}))
	}

	var activeUsageAccounts []UsageAccountItem
	for _, a := range rg.Accounts {
		tok := a.TotalTokens
		if tok == 0 {
			tok = a.InputTokens + a.CacheReadTokens + a.OutputTokens
		}
		if tok > 0 || a.Turns > 0 {
			activeUsageAccounts = append(activeUsageAccounts, a)
		}
	}
	if len(activeUsageAccounts) > 0 {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return appleCard(gtx, pal, unit.Dp(18), func(gtx layout.Context) layout.Dimensions {
				var rows []layout.FlexChild
				rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Bottom: unit.Dp(8)}.Layout(gtx, m3Title(th, pal, "Usage by Account").Layout)
				}))
				for aIdx, a := range activeUsageAccounts {
					acc := a
					idx := aIdx
					isLast := idx == len(activeUsageAccounts)-1
					rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return m3DividerRow(gtx, pal, isLast, func(gtx layout.Context) layout.Dimensions {
							var aRows []layout.FlexChild
							aRows = append(aRows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
									layout.Flexed(1, withSel(m3BodyBold(th, pal, acc.Email), pal, s.sel(fmt.Sprintf("u:acc:%d", idx))).Layout),
									layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
									layout.Rigid(m3TonalPillWidget(th, pal.Track, pal.Text, fmt.Sprintf("%s tok • %d chats • $%.4f", formatCompactTokensGo(acc.TotalTokens), acc.Sessions, acc.CostUsd))),
								)
							}))
							if len(acc.Models) > 0 {
								var mChips []layout.Widget
								for _, am := range acc.Models {
									curM := am
									mChips = append(mChips, m3TonalPillWidget(th, pal.CardAlt, pal.Muted, fmt.Sprintf("%s: %s ($%.3f)", curM.Model, formatCompactTokensGo(curM.TotalTokens), curM.CostUsd)))
								}
								aRows = append(aRows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
										return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6), mChips...)
									})
								}))
							}
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx, aRows...)
						})
					}))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
			})
		}))
	}

	if len(s.usageDayBtns) > 0 {
		var barWidgets []layout.Widget
		for i := range s.usageDayBtns {
			idx := i
			b := s.usageDayBtns[idx]
			if b.bar.TotalTokens <= 0 && b.bar.Turns <= 0 {
				continue
			}
			lbl := b.bar.Label
			if lbl == "" {
				lbl = b.bar.Day
				if len(lbl) > 5 {
					lbl = lbl[5:]
				}
			}
			btnTxt := fmt.Sprintf("%s (%s)", lbl, formatCompactTokensGo(b.bar.TotalTokens))
			barWidgets = append(barWidgets, s.actionButtonWidget(th, pal, &b.btn, btnTxt, "", s.selectedUsageDay == idx))
		}
		if len(barWidgets) > 0 {
			tlHdr := rg.TimelineLabel
			if strings.TrimSpace(tlHdr) == "" {
				tlHdr = "Usage Timeline"
			}
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return appleCard(gtx, pal, unit.Dp(18), func(gtx layout.Context) layout.Dimensions {
					var tRows []layout.FlexChild
					tRows = append(tRows,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Bottom: unit.Dp(10)}.Layout(gtx, m3Title(th, pal, tlHdr).Layout)
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6), barWidgets...)
						}),
					)
					if s.selectedUsageDay >= 0 && s.selectedUsageDay < len(s.usageDayBtns) {
						sb := s.usageDayBtns[s.selectedUsageDay].bar
						var detLines []string
						detLines = append(detLines, fmt.Sprintf("%s  •  %s total (In %s · Out %s · Cache %s)  •  %d turns  •  $%.4f",
							sb.Day, formatCompactTokensGo(sb.TotalTokens), formatCompactTokensGo(sb.Inp), formatCompactTokensGo(sb.Out), formatCompactTokensGo(sb.Cache), sb.Turns, sb.CostUsd))
						if len(sb.ModelAccountMatrix) > 0 {
							for _, p := range sb.ModelAccountMatrix {
								detLines = append(detLines, fmt.Sprintf("%s  (%s):  %s tok  ·  %dt  ·  $%.4f",
									p.Model, p.Account, formatCompactTokensGo(p.TotalTokens), p.Turns, p.CostUsd))
							}
						} else {
							for em, da := range sb.Accounts {
								detLines = append(detLines, fmt.Sprintf("%s: %s tok (%dt · $%.4f)", em, formatCompactTokensGo(da.TotalTokens), da.Turns, da.CostUsd))
							}
							for mn, mt := range sb.ModelsTokens {
								detLines = append(detLines, fmt.Sprintf("%s: %s tok", mn, formatCompactTokensGo(mt)))
							}
						}
						tRows = append(tRows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Top: unit.Dp(12)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								macro := op.Record(gtx.Ops)
								dims := layout.Inset{Top: unit.Dp(10), Bottom: unit.Dp(10), Left: unit.Dp(12), Right: unit.Dp(12)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
									gtx.Constraints.Min.X = gtx.Constraints.Max.X
									l := withSel(m3Sub(th, pal, strings.Join(detLines, "\n")), pal, s.sel("u:daydetail"))
									l.Color = pal.Text
									return l.Layout(gtx)
								})
								call := macro.Stop()
								fillRectStroke(gtx, dims.Size, unit.Dp(10), pal.CardAlt, pal.Border, 1)
								call.Add(gtx.Ops)
								return dims
							})
						}))
					}
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx, tRows...)
				})
			}))
		}
	}

	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.layoutCliOutputCard(gtx, th, pal) }))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// Section: Experiment Flags & Model Pricing (Dedicated tab separated from Usage)
func (s *AppState) layoutFlagsTab(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	flagCards := make([]m3GridCard, 0, len(s.expToggles))
	for _, ef := range s.expToggles {
		item := ef
		borderClr := pal.Border
		if item.toggle.Value {
			borderClr = withAlpha(pal.Accent, 0.42)
		}
		flagCards = append(flagCards, m3GridCard{
			bg:     pal.Card,
			border: borderClr,
			stroke: 1,
			radius: unit.Dp(14),
			pad:    layout.Inset{Top: unit.Dp(13), Bottom: unit.Dp(13), Left: unit.Dp(16), Right: unit.Dp(14)},
			body: func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						l := m3BodyBold(th, pal, item.label)
						l.TextSize = unit.Sp(14.5)
						return l.Layout(gtx)
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return s.busySwitch(gtx, th, &item.toggle, item.label, pal.Accent)
					}),
				)
			},
		})
	}

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Bottom: unit.Dp(16)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								l := material.H6(th, "Experiment Flags")
								l.TextSize = unit.Sp(23)
								l.Color = pal.Text
								l.Font.Weight = font.Bold
								return l.Layout(gtx)
							}),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, m3Sub(th, pal, "Toggle experimental Antigravity features (experiments.json) and configure pricing overrides.").Layout)
							}),
						)
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
					layout.Rigid(s.actionButtonWidget(th, pal, &s.saveExpBtn, "Save Flags", "exp:save", true)),
				)
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Bottom: unit.Dp(18)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return m3EqualCardGrid(gtx, unit.Dp(275), unit.Dp(12), unit.Dp(12), flagCards...)
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.layoutDefaultPricingCard(gtx, th, pal)
		}),
	)
}

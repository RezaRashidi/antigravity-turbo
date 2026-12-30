package gui

import (
	"fmt"
	"image/color"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/patcher"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

// Section 0: Control Center — Unified Antigravity Suite Overview + Today's Usage + Paths
func (s *AppState) layoutControlCenter(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	s.mu.Lock()
	appPatches := append([]patcher.TargetPatchStatus(nil), s.appPatches...)
	idePatches := append([]patcher.TargetPatchStatus(nil), s.idePatches...)
	s.mu.Unlock()
	appTotal, appPatched, appOutdated, appMissing, _, _ := patcher.SummarizeTargetPatches(appPatches)
	ideTotal, idePatched, ideOutdated, ideMissing, _, _ := patcher.SummarizeTargetPatches(idePatches)

	var children []layout.FlexChild
	children = append(children, layout.Rigid(s.sectionHeading(th, pal, "Control Center")))
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.layoutOverviewCard(gtx, th, pal, appTotal, appPatched, appOutdated, appMissing, ideTotal, idePatched, ideOutdated, ideMissing)
	}))
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.layoutTodayUsageCard(gtx, th, pal)
	}))
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.layoutCustomPathsCard(gtx, th, pal)
	}))
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.layoutCliOutputCard(gtx, th, pal)
	}))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func (s *AppState) layoutOverviewCard(
	gtx layout.Context, th *material.Theme, pal ApplePalette,
	appTotal, appPatched, appOutdated, appMissing int,
	ideTotal, idePatched, ideOutdated, ideMissing int,
) layout.Dimensions {
	s.mu.Lock()
	appLat := "?"
	if len(s.appReleases) > 0 {
		appLat = s.appReleases[0].Version
	}
	ideLat := "?"
	if len(s.ideReleases) > 0 {
		ideLat = s.ideReleases[0].Version
	}
	appInfo := s.appInfo
	ideInfo := s.ideInfo
	accSnap := s.accSnapshot
	proxyMode := s.proxyCfg.Mode
	sc := s.selfCheck
	instBtns := append([]*instanceRowBtn(nil), s.instBtns...)
	s.mu.Unlock()

	var appBtnSet, ideBtnSet *instanceRowBtn
	for _, ib := range instBtns {
		if ib.inst.Kind == "app" && appBtnSet == nil {
			appBtnSet = ib
		} else if ib.inst.Kind == "ide" && ideBtnSet == nil {
			ideBtnSet = ib
		}
	}

	routerState := "Offline (Disk)"
	routerBg, routerFg := pal.WarnBg, pal.Amber
	if accSnap.RouterOnline {
		routerState = "Online (:41999)"
		routerBg, routerFg = pal.SuccessBg, pal.Green
	}
	totalOutdated := 0
	totalMissing := 0
	if appInfo.Installed {
		totalOutdated += appOutdated
		totalMissing += appMissing
	}
	if ideInfo.Installed {
		totalOutdated += ideOutdated
		totalMissing += ideMissing
	}
	anyUnpatched := (appInfo.Installed && appPatched == 0) || (ideInfo.Installed && idePatched == 0)
	updPatchLbl := "Check Patch Updates"
	updPatchAccent := false
	if anyUnpatched {
		updPatchLbl = "Apply All Patches"
		updPatchAccent = true
	} else if totalOutdated > 0 {
		updPatchLbl = fmt.Sprintf("Update Patches (%d)", totalOutdated)
		updPatchAccent = true
	} else if totalMissing > 0 {
		updPatchLbl = fmt.Sprintf("Apply Missing (%d)", totalMissing)
		updPatchAccent = true
	}

	turboPillTxt := "Up to Date"
	turboPillBg, turboPillFg := pal.SuccessBg, pal.Green
	if sc.UpdateAvailable {
		turboPillTxt = fmt.Sprintf("Update -> v%s", fallbackDash(sc.LatestVersion))
		turboPillBg, turboPillFg = pal.WarnBg, pal.Amber
	}

	makeHealthCard := func(key, title, mainVal, subVal, pillTxt string, pillBg, pillFg color.NRGBA) m3GridCard {
		return m3GridCard{
			bg:     pal.Card,
			border: pal.Border,
			stroke: 1,
			radius: unit.Dp(14),
			pad:    layout.Inset{Top: unit.Dp(14), Bottom: unit.Dp(14), Left: unit.Dp(16), Right: unit.Dp(16)},
			body: func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, withSel(m3Sub(th, pal, title), pal, s.sel("kpi:"+key+":t")).Layout),
							layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
							layout.Rigid(m3TonalPillWidget(th, pillBg, pillFg, pillTxt)),
						)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						v := withSel(m3BodyBold(th, pal, mainVal), pal, s.sel("kpi:"+key+":v"))
						v.TextSize = unit.Sp(16)
						return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, v.Layout)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						sl := withSel(m3Sub(th, pal, subVal), pal, s.sel("kpi:"+key+":s"))
						sl.TextSize = unit.Sp(13)
						return layout.Inset{Top: unit.Dp(2)}.Layout(gtx, sl.Layout)
					}),
				)
			},
		}
	}

	hdrTitle := func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(withSel(m3Title(th, pal, "Antigravity Suite Overview"), pal, s.sel("cc:hdr")).Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: unit.Dp(2)}.Layout(gtx, m3Sub(th, pal, "Manage Antigravity App, IDE, patches, and engine health.").Layout)
			}),
		)
	}
	hdrActions := func(gtx layout.Context) layout.Dimensions {
		return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6),
			s.actionButtonWidget(th, pal, &s.updAllPatchesBtn, updPatchLbl, "patch:all", updPatchAccent),
			s.actionButtonWidget(th, pal, &s.checkAllUpdBtn, "Check Updates", "remote:check", !updPatchAccent),
		)
	}

	return layout.Inset{Bottom: unit.Dp(18)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if gtx.Constraints.Max.X < gtx.Dp(640) {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(hdrTitle),
						layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout),
						layout.Rigid(hdrActions),
					)
				}
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, hdrTitle),
					layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
					layout.Rigid(hdrActions),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(14)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return m3EqualCardGrid(gtx, unit.Dp(290), unit.Dp(14), unit.Dp(14),
					s.buildUnifiedTargetCard(th, pal, "app", "Antigravity App", appInfo, appLat, appTotal, appPatched, appOutdated, appMissing, appBtnSet, &s.appKpiUpdateBtn),
					s.buildUnifiedTargetCard(th, pal, "ide", "Antigravity IDE", ideInfo, ideLat, ideTotal, idePatched, ideOutdated, ideMissing, ideBtnSet, &s.ideKpiUpdateBtn),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(14)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return m3EqualCardGrid(gtx, unit.Dp(240), unit.Dp(14), unit.Dp(12),
					makeHealthCard("router", "Active Account & Router", fallbackDash(accSnap.ActiveDefault), "Proxy mode: "+strings.ToUpper(proxyMode), routerState, routerBg, routerFg),
					makeHealthCard("turbo", "Turbo Engine", "v"+version.Current(), "Latest available: v"+fallbackDash(sc.LatestVersion), turboPillTxt, turboPillBg, turboPillFg),
				)
			}),
		)
	})
}

func (s *AppState) layoutTodayUsageCard(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	td := s.todayUsage
	tot := td.AllAccountsTotals
	if tot.TotalTokens == 0 {
		tot = td.Totals
	}
	totTok := tot.TotalTokens
	if totTok == 0 {
		totTok = tot.InputTokens + tot.CacheReadTokens + tot.OutputTokens
	}
	promptTot := tot.InputTokens + tot.CacheReadTokens
	hitPct := 0.0
	if promptTot > 0 {
		hitPct = float64(tot.CacheReadTokens) * 100 / float64(promptTot)
	}
	mods := td.AllModels
	if len(mods) == 0 {
		mods = td.Models
	}
	topModName := "-"
	topModSub := "No turns recorded today"
	if len(mods) > 0 {
		topModName = mods[0].Model
		topModSub = fmt.Sprintf("%s tok • %d turns", formatCompactTokensGo(mods[0].TotalTokens), mods[0].Turns)
	}
	makeUsageTile := func(key, title, val, sub string, tone color.NRGBA) m3GridCard {
		return m3GridCard{
			bg:     pal.CardAlt,
			border: pal.Border,
			stroke: 1,
			radius: unit.Dp(12),
			pad:    layout.Inset{Top: unit.Dp(12), Bottom: unit.Dp(12), Left: unit.Dp(14), Right: unit.Dp(14)},
			body: func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(withSel(m3Sub(th, pal, title), pal, s.sel("ccu:"+key+":t")).Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						v := withSel(m3Title(th, pal, val), pal, s.sel("ccu:"+key+":v"))
						v.TextSize = unit.Sp(17.5)
						return layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(3)}.Layout(gtx, v.Layout)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						sl := withSel(m3Sub(th, pal, sub), pal, s.sel("ccu:"+key+":s"))
						sl.Color = tone
						sl.Font.Weight = font.SemiBold
						sl.TextSize = unit.Sp(13)
						return sl.Layout(gtx)
					}),
				)
			},
		}
	}

	var chips []layout.Widget
	for i, a := range td.Accounts {
		if i >= 4 {
			break
		}
		aTok := a.TotalTokens
		if aTok == 0 {
			aTok = a.InputTokens + a.CacheReadTokens + a.OutputTokens
		}
		if aTok <= 0 && a.Turns <= 0 {
			continue
		}
		chips = append(chips, func(gtx layout.Context) layout.Dimensions {
			return m3TonalPill(gtx, th, pal.Track, pal.Text, fmt.Sprintf("%s: %s", strings.Split(a.Email, "@")[0], formatCompactTokensGo(aTok)))
		})
	}
	for i, m := range mods {
		if i >= 3 {
			break
		}
		chips = append(chips, func(gtx layout.Context) layout.Dimensions {
			return m3TonalPill(gtx, th, pal.SelectedBg, pal.SelectedTxt, fmt.Sprintf("%s: %s", m.Model, formatCompactTokensGo(m.TotalTokens)))
		})
	}

	return appleCard(gtx, pal, unit.Dp(18), func(gtx layout.Context) layout.Dimensions {
		var cardRows []layout.FlexChild
		cardRows = append(cardRows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6),
				m3Title(th, pal, "Today's Usage").Layout,
				func(gtx layout.Context) layout.Dimensions {
					return m3TonalPill(gtx, th, pal.Track, pal.Muted, fmt.Sprintf("%d turns • %d chats", tot.Turns, tot.Sessions))
				},
				s.actionButtonWidget(th, pal, &s.todayUsageRefBtn, "↻ Refresh", "", false),
				s.actionButtonWidget(th, pal, &s.openUsageTabBtn, "Open Usage", "", true),
			)
		}))
		cardRows = append(cardRows, layout.Rigid(layout.Spacer{Height: unit.Dp(12)}.Layout))
		cardRows = append(cardRows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return m3EqualCardGrid(gtx, unit.Dp(190), unit.Dp(10), unit.Dp(10),
				makeUsageTile("tot", "Total Tokens", formatCompactTokensGo(totTok), fmt.Sprintf("In %s • Out %s", formatCompactTokensGo(tot.InputTokens), formatCompactTokensGo(tot.OutputTokens)), pal.Accent),
				makeUsageTile("cost", "Cache & Est. Spend", fmt.Sprintf("$%.4f", tot.CostUsd), fmt.Sprintf("Cache %s (%.1f%% hit)", formatCompactTokensGo(tot.CacheReadTokens), hitPct), pal.Green),
				makeUsageTile("mod", fmt.Sprintf("Top Model (%d acct)", len(td.Accounts)), topModName, topModSub, pal.Text),
			)
		}))
		if len(chips) > 0 {
			cardRows = append(cardRows, layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout))
			cardRows = append(cardRows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6), chips...)
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, cardRows...)
	})
}

func (s *AppState) layoutTargetRestartBanners(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	s.mu.Lock()
	appPend, idePend := s.restartAppPending, s.restartIdePending
	appMsg, ideMsg := s.restartAppMsg, s.restartIdeMsg
	s.mu.Unlock()
	type item struct {
		title   string
		msg     string
		btnLbl  string
		btn     *widget.Clickable
		dismiss *widget.Clickable
	}
	var items []item
	if appPend {
		items = append(items, item{
			title:   "Antigravity App Updated — Restart Required",
			msg:     fallbackDash(appMsg),
			btnLbl:  "↻ Restart App Now",
			btn:     &s.restartAppBtn,
			dismiss: &s.dismissRestartAppBtn,
		})
	}
	if idePend {
		items = append(items, item{
			title:   "Antigravity IDE Updated — Restart Required",
			msg:     fallbackDash(ideMsg),
			btnLbl:  "↻ Restart IDE Now",
			btn:     &s.restartIdeBtn,
			dismiss: &s.dismissRestartIdeBtn,
		})
	}
	if len(items) == 0 {
		return layout.Dimensions{}
	}
	var rows []layout.FlexChild
	for _, it := range items {
		cur := it
		rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Bottom: unit.Dp(10)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				macro := op.Record(gtx.Ops)
				dims := layout.UniformInset(unit.Dp(12)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return m3WrapRow(gtx, unit.Dp(8), unit.Dp(8),
						func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									h := m3BodyBold(th, pal, cur.title)
									h.Color = pal.Amber
									return h.Layout(gtx)
								}),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									sub := m3Sub(th, pal, cur.msg)
									sub.Color = pal.Text
									return layout.Inset{Top: unit.Dp(2)}.Layout(gtx, sub.Layout)
								}),
							)
						},
						appleButton(th, pal, cur.dismiss, "Dismiss", false).Layout,
						s.actionButtonWidget(th, pal, cur.btn, cur.btnLbl, "restart:"+strings.ToLower(cur.btnLbl), true),
					)
				})
				call := macro.Stop()
				fillRectStroke(gtx, dims.Size, unit.Dp(12), pal.WarnBg, pal.Amber, 1.2)
				call.Add(gtx.Ops)
				return dims
			})
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}

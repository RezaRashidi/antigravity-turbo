package gui

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget/material"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/features"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/patcher"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

// Section 2: Patches & Updates — Clean Card-on-Canvas Modular Patch Manager + Releases
func (s *AppState) layoutPatchesAndUpdates(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	s.mu.Lock()
	patches := append([]patcher.TargetPatchStatus(nil), s.appPatches...)
	rels := append([]*releaseBtn(nil), s.appRelBtns...)
	if s.activeTarget == "ide" {
		patches = append([]patcher.TargetPatchStatus(nil), s.idePatches...)
		rels = append([]*releaseBtn(nil), s.ideRelBtns...)
	}
	appLat := "?"
	if len(s.appReleases) > 0 {
		appLat = s.appReleases[0].Version
	}
	ideLat := "?"
	if len(s.ideReleases) > 0 {
		ideLat = s.ideReleases[0].Version
	}
	appVer := s.appInfo.Version
	ideVer := s.ideInfo.Version
	scLatest := s.selfCheck.LatestVersion
	modelsOnline := s.modelsOnline[41999]
	s.mu.Unlock()

	var visiblePatches []patcher.TargetPatchStatus
	var outdatedNames []string
	for _, p := range patches {
		if p.SupportedOnCurrentOS {
			visiblePatches = append(visiblePatches, p)
			if p.Installed && p.Outdated {
				outdatedNames = append(outdatedNames, fmt.Sprintf("%s (v%s -> v%s)", p.Label, fallbackDash(p.InstalledVersion), p.LatestVersion))
			}
		}
	}
	if len(outdatedNames) > 0 {
		var sortedOut, sortedRest []patcher.TargetPatchStatus
		for _, p := range visiblePatches {
			if p.Installed && p.Outdated {
				sortedOut = append(sortedOut, p)
			} else {
				sortedRest = append(sortedRest, p)
			}
		}
		visiblePatches = append(sortedOut, sortedRest...)
	}

	tgtTotal, tgtPatched, tgtOutdated, tgtMissing, _, _ := patcher.SummarizeTargetPatches(patches)
	upperTarget := strings.ToUpper(s.activeTarget)
	curTargetVer := appVer
	curLatestVer := appLat
	if s.activeTarget == "ide" {
		curTargetVer = ideVer
		curLatestVer = ideLat
	}

	var children []layout.FlexChild
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Bottom: unit.Dp(16)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := material.H6(th, "Patches & Updates")
					l.TextSize = unit.Sp(23)
					l.Color = pal.Text
					l.Font.Weight = font.Bold
					return l.Layout(gtx)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					sub := m3Sub(th, pal, "Modular, reversible patches with automatic app.asar.orig backup and IDE checksum sync.")
					return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, sub.Layout)
				}),
			)
		})
	}))

	// Unified Target & Engine Toolbar Card
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return appleCard(gtx, pal, unit.Dp(16), func(gtx layout.Context) layout.Dimensions {
			appTabLbl := "Antigravity App"
			if appVer != "" {
				appTabLbl = "App v" + appVer
			}
			ideTabLbl := "Antigravity IDE"
			if ideVer != "" {
				ideTabLbl = "IDE v" + ideVer
			}
			segW := func(gtx layout.Context) layout.Dimensions {
				return m3SegmentedTabs(gtx, th, pal, []m3SegTab{
					{Click: &s.targetAppBtn, Label: appTabLbl, Active: s.activeTarget == "app"},
					{Click: &s.targetIdeBtn, Label: ideTabLbl, Active: s.activeTarget == "ide"},
				})
			}
			var topActs []layout.Widget
			topActs = append(topActs,
				s.actionButtonWidget(th, pal, &s.checkReleasesBtn, "Check Updates", "remote:check", true),
				s.actionButtonWidget(th, pal, &s.selfUpdateBtn, "Self-Update Turbo", "gui:update", false),
			)
			if s.isFeatureVisible("wizard_repo") {
				topActs = append(topActs, s.actionButtonWidget(th, pal, &s.updateRepoBtn, "Update Repo", "repo:update", false))
			}
			daemonTxt, daemonBg, daemonFg := "Router: Stopped", pal.Track, pal.Muted
			if modelsOnline {
				daemonTxt, daemonBg, daemonFg = "Router: Online (:41999)", pal.SuccessBg, pal.Green
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if gtx.Constraints.Max.X < gtx.Dp(680) {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(segW),
							layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6), topActs...)
							}),
						)
					}
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(segW),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{} }),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6), topActs...)
						}),
					)
				}),
				layout.Rigid(layout.Spacer{Height: unit.Dp(12)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6),
						m3TonalPillWidget(th, pal.Track, pal.Text, fmt.Sprintf("Turbo v%s (Latest v%s)", version.Current(), fallbackDash(scLatest))),
						m3TonalPillWidget(th, pal.Track, pal.Text, fmt.Sprintf("%s v%s -> v%s", upperTarget, fallbackDash(curTargetVer), curLatestVer)),
						m3TonalPillWidget(th, daemonBg, daemonFg, daemonTxt),
					)
				}),
			)
		})
	}))

	// Outdated patches alert banner (only when needed)
	if len(outdatedNames) > 0 {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Bottom: unit.Dp(14)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				macro := op.Record(gtx.Ops)
				dims := layout.UniformInset(unit.Dp(14)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					txtCol := func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								h := m3BodyBold(th, pal, fmt.Sprintf("%d Outdated %s Patch(es) Available", len(outdatedNames), upperTarget))
								h.Color = pal.Amber
								return h.Layout(gtx)
							}),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								sub := m3Sub(th, pal, strings.Join(outdatedNames, "  •  "))
								sub.Color = pal.Text
								return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, sub.Layout)
							}),
						)
					}
					btn := s.actionButtonWidget(th, pal, &s.updTargetBtn, fmt.Sprintf("Update Outdated (%d)", len(outdatedNames)), "patch:"+s.activeTarget, true)
					if gtx.Constraints.Max.X < gtx.Dp(560) {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(txtCol),
							layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout),
							layout.Rigid(btn),
						)
					}
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, txtCol),
						layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
						layout.Rigid(btn),
					)
				})
				call := macro.Stop()
				fillRectStroke(gtx, dims.Size, unit.Dp(14), pal.WarnBg, pal.Amber, 1.2)
				call.Add(gtx.Ops)
				return dims
			})
		}))
	}

	mainPatchLbl := "Check Patch Updates"
	mainPatchAccent := false
	if tgtPatched == 0 {
		mainPatchLbl = "Apply All Patches"
		mainPatchAccent = true
	} else if tgtOutdated > 0 {
		mainPatchLbl = fmt.Sprintf("Update Patches (%d)", tgtOutdated)
		mainPatchAccent = true
	} else if tgtMissing > 0 {
		mainPatchLbl = fmt.Sprintf("Apply Missing (%d)", tgtMissing)
		mainPatchAccent = true
	}

	// Clean section header directly on canvas (eliminates box-in-box clutter)
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: unit.Dp(6), Bottom: unit.Dp(12)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			unpatchLbl, _ := s.confirmBtnLabel(gtx, "unpatch-all:"+s.activeTarget, "Unpatch All", "Confirm Unpatch?")
			titleGroup := func(gtx layout.Context) layout.Dimensions {
				return m3WrapRow(gtx, unit.Dp(10), unit.Dp(4),
					m3Title(th, pal, upperTarget+" Patch Modules").Layout,
					m3TonalPillWidget(th, pal.SelectedBg, pal.SelectedTxt, fmt.Sprintf("%d / %d Active", tgtPatched, tgtTotal)),
				)
			}
			bulkBtns := []layout.Widget{
				s.actionButtonWidget(th, pal, &s.patchAllBtn, mainPatchLbl, "patch:"+s.activeTarget, mainPatchAccent),
				s.actionButtonWidget(th, pal, &s.forceRepatchBtn, "Force Re-Patch", "patch:force:"+s.activeTarget, false),
				s.dangerButtonWidget(th, pal, &s.unpatchAllBtn, unpatchLbl, "unpatch:"+s.activeTarget),
			}
			if s.activeTarget == "ide" {
				bulkBtns = append(bulkBtns, s.actionButtonWidget(th, pal, &s.syncChecksumsBtn, "Sync Checksums", "checksums:ide", false))
			}
			if gtx.Constraints.Max.X < gtx.Dp(740) {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(titleGroup),
					layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6), bulkBtns...)
					}),
				)
			}
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(titleGroup),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{} }),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6), bulkBtns...)
				}),
			)
		})
	}))

	// Individual crisp elevated Patch Cards directly on page canvas
	labelByID := map[string]string{}
	for _, vp := range visiblePatches {
		labelByID[vp.ID] = vp.Label
	}
	for _, p := range visiblePatches {
		item := p
		key := s.activeTarget + ":" + item.ID
		cs := s.patchToggles[key]

		var statusTxt string
		statusBg, statusFg := pal.Track, pal.Muted
		accentStripe := color.NRGBA{}
		cardBorder := pal.Border
		var cardStroke float32 = 1
		if item.Installed && item.Outdated {
			statusTxt = fmt.Sprintf("v%s -> v%s", fallbackDash(item.InstalledVersion), item.LatestVersion)
			statusBg, statusFg = pal.WarnBg, pal.Amber
			accentStripe = pal.Amber
			cardBorder = withAlpha(pal.Amber, 0.55)
			cardStroke = 1.2
		} else if item.Installed {
			statusTxt = "Applied • v" + fallbackDash(item.InstalledVersion)
			statusBg, statusFg = pal.SuccessBg, pal.Green
			accentStripe = pal.Green
		} else {
			statusTxt = "Inactive • v" + item.LatestVersion
		}

		depTxt := ""
		depBg, depFg := pal.Track, pal.Muted
		if len(item.Requires) > 0 {
			var rNames []string
			for _, rid := range item.Requires {
				if lbl := labelByID[rid]; lbl != "" {
					rNames = append(rNames, lbl)
				} else {
					rNames = append(rNames, rid)
				}
			}
			if len(item.MissingPrereqs) > 0 {
				depTxt = "Requires: " + strings.Join(rNames, ", ") + " (Missing)"
				depBg, depFg = pal.WarnBg, pal.Amber
			} else {
				depTxt = "Requires: " + strings.Join(rNames, ", ") + " ✓"
				depBg, depFg = pal.SuccessBg, pal.Green
			}
		} else if len(item.RequiredBy) > 0 {
			depTxt = fmt.Sprintf("Base Module • %d add-ons", len(item.RequiredBy))
		}

		osTag := features.FormatPlatforms(item.Platforms)
		testedTag := ""
		if item.TestedVersions != nil {
			if v, ok := item.TestedVersions[s.activeTarget]; ok && v != "" {
				testedTag = fmt.Sprintf(" • Tested on %s v%s", upperTarget, v)
			}
		}

		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Bottom: unit.Dp(10)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				macro := op.Record(gtx.Ops)
				dims := layout.Inset{Top: unit.Dp(16), Bottom: unit.Dp(16), Left: unit.Dp(20), Right: unit.Dp(18)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					var inner []layout.FlexChild
					inner = append(inner, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						leftHdr := func(gtx layout.Context) layout.Dimensions {
							return m3WrapRow(gtx, unit.Dp(8), unit.Dp(4),
								func(gtx layout.Context) layout.Dimensions {
									t := withSel(m3BodyBold(th, pal, item.Label), pal, s.sel("patch:"+key+":lbl"))
									t.TextSize = unit.Sp(16)
									return t.Layout(gtx)
								},
								m3TonalPillWidget(th, statusBg, statusFg, statusTxt),
							)
						}
						rightHdr := func(gtx layout.Context) layout.Dimensions {
							var rItems []layout.FlexChild
							if cs != nil && item.Installed && item.Outdated {
								rItems = append(rItems,
									layout.Rigid(s.actionButtonWidget(th, pal, &cs.updateBtn, "Update", "patch:single:"+key, true)),
									layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
								)
							}
							if cs != nil {
								rItems = append(rItems, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									return s.busySwitch(gtx, th, &cs.toggle, item.Label, pal.Green)
								}))
							}
							return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, rItems...)
						}
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, leftHdr),
							layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
							layout.Rigid(rightHdr),
						)
					}))
					if strings.TrimSpace(item.Description) != "" {
						inner = append(inner, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							desc := withSel(m3Sub(th, pal, item.Description), pal, s.sel("patch:"+key+":desc"))
							desc.TextSize = unit.Sp(14)
							return layout.Inset{Top: unit.Dp(7)}.Layout(gtx, desc.Layout)
						}))
					}
					inner = append(inner, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						var metaWidgets []layout.Widget
						if depTxt != "" {
							metaWidgets = append(metaWidgets, m3TonalPillWidget(th, depBg, depFg, depTxt))
						}
						metaLbl := withSel(m3Sub(th, pal, osTag+testedTag), pal, s.sel("patch:"+key+":meta"))
						metaLbl.TextSize = unit.Sp(13)
						metaWidgets = append(metaWidgets, metaLbl.Layout)
						return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return m3WrapRow(gtx, unit.Dp(8), unit.Dp(4), metaWidgets...)
						})
					}))
					inner = append(inner, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return s.layoutPatchConfirmBanner(gtx, th, pal, item.ID)
					}))
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx, inner...)
				})
				call := macro.Stop()
				fillRectStroke(gtx, dims.Size, unit.Dp(14), pal.Card, cardBorder, cardStroke)
				if accentStripe.A > 0 && dims.Size.Y > gtx.Dp(24) {
					stripeH := dims.Size.Y - gtx.Dp(22)
					st := op.Offset(image.Pt(gtx.Dp(4), gtx.Dp(11))).Push(gtx.Ops)
					fillRectStroke(gtx, image.Point{X: gtx.Dp(3), Y: stripeH}, unit.Dp(2), accentStripe, color.NRGBA{}, 0)
					st.Pop()
				}
				call.Add(gtx.Ops)
				return dims
			})
		}))
	}

	children = append(children, layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout))
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.layoutReleasesCard(gtx, th, pal, upperTarget, curTargetVer, rels)
	}))
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.layoutCliOutputCard(gtx, th, pal)
	}))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

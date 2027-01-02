package gui

import (
	"fmt"
	"runtime"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/patcher"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

func (s *AppState) buildUnifiedTargetCard(
	th *material.Theme, pal ApplePalette,
	kind, title string, info paths.InstallInfo, latestVer string,
	totalPatches, patchedCnt, outdatedCnt, missingCnt int,
	btnSet *instanceRowBtn, kpiUpdBtn *widget.Clickable,
) m3GridCard {
	upperKind := strings.ToUpper(kind)
	verLine := "Not installed on this machine"
	pathLine := "Install latest v" + latestVer + " with Turbo patches ready."
	pillTxt := "Not Installed"
	pillBg, pillFg := pal.Track, pal.Muted
	hasUpdate := false

	if info.Installed {
		if latestVer != "?" && patcher.CompareVersions(latestVer, info.Version) > 0 {
			hasUpdate = true
		}
		verLine = fmt.Sprintf("v%s  •  %d/%d patches active", fallbackDash(info.Version), patchedCnt, totalPatches)
		if hasUpdate {
			verLine = fmt.Sprintf("v%s  ->  v%s available", fallbackDash(info.Version), latestVer)
		}
		pathLine = fallbackDash(info.Dir)
		switch {
		case hasUpdate:
			pillTxt, pillBg, pillFg = "Update Available", pal.SelectedBg, pal.Accent
		case patchedCnt == 0:
			pillTxt, pillBg, pillFg = "Unpatched", pal.ErrorBg, pal.Red
		case outdatedCnt > 0:
			pillTxt, pillBg, pillFg = fmt.Sprintf("%d Outdated", outdatedCnt), pal.WarnBg, pal.Amber
		case missingCnt > 0:
			pillTxt, pillBg, pillFg = fmt.Sprintf("%d Missing", missingCnt), pal.WarnBg, pal.Amber
		default:
			pillTxt, pillBg, pillFg = "✓ Up to Date", pal.SuccessBg, pal.Green
		}
	}

	borderClr := pal.Border
	var stroke float32 = 1
	if hasUpdate || (info.Installed && (patchedCnt == 0 || outdatedCnt > 0)) {
		borderClr = withAlpha(pal.Accent, 0.45)
		stroke = 1.2
	}

	return m3GridCard{
		bg:     pal.Card,
		border: borderClr,
		stroke: stroke,
		radius: unit.Dp(14),
		pad:    layout.Inset{Top: unit.Dp(16), Bottom: unit.Dp(16), Left: unit.Dp(18), Right: unit.Dp(18)},
		minH:   unit.Dp(152),
		body: func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							t := withSel(m3Title(th, pal, title), pal, s.sel("tgt:"+kind+":hdr"))
							t.TextSize = unit.Sp(17)
							return t.Layout(gtx)
						}),
						layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
						layout.Rigid(m3TonalPillWidget(th, pillBg, pillFg, pillTxt)),
					)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					v := withSel(m3BodyBold(th, pal, verLine), pal, s.sel("tgt:"+kind+":ver"))
					v.TextSize = unit.Sp(14.5)
					if hasUpdate {
						v.Color = pal.Accent
					} else if !info.Installed {
						v.Color = pal.Muted
						v.Font.Weight = font.Normal
					}
					return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, v.Layout)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					p := withSel(m3Sub(th, pal, pathLine), pal, s.sel("tgt:"+kind+":sub"))
					p.TextSize = unit.Sp(13)
					return layout.Inset{Top: unit.Dp(3)}.Layout(gtx, p.Layout)
				}),
			)
		},
		footer: func(gtx layout.Context) layout.Dimensions {
			var acts []layout.Widget
			if !info.Installed {
				if btnSet != nil {
					acts = append(acts, s.actionButtonWidget(th, pal, &btnSet.installBtn, "Install "+upperKind, "install:"+kind, true))
				}
			} else {
				patchLbl := "Update Patches"
				patchPrimary := false
				if patchedCnt == 0 {
					patchLbl = "Apply Patches"
					patchPrimary = true
				} else if outdatedCnt > 0 {
					patchLbl = fmt.Sprintf("Update Patches (%d)", outdatedCnt)
					patchPrimary = true
				} else if missingCnt > 0 {
					patchLbl = fmt.Sprintf("Apply Missing (%d)", missingCnt)
					patchPrimary = true
				} else {
					patchLbl = "Check Patches"
				}
				if hasUpdate && kpiUpdBtn != nil {
					acts = append(acts, s.actionButtonWidget(th, pal, kpiUpdBtn, "Update "+upperKind+" -> v"+latestVer, "install:"+kind, true))
				}
				if btnSet != nil {
					acts = append(acts, s.actionButtonWidget(th, pal, &btnSet.patchBtn, patchLbl, "patch:"+kind, patchPrimary && !hasUpdate))
				}
				if btnSet != nil && info.Executable != "" {
					acts = append(acts, s.actionButtonWidget(th, pal, &btnSet.launchBtn, "Launch", "", !patchPrimary && !hasUpdate))
				}
			}
			return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6), acts...)
		},
	}
}

func (s *AppState) layoutCustomPathsCard(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	pathTitle := "Installation Paths & Shortcuts"
	pathSub := "Set custom App/IDE directories if installed outside standard Windows Programs folders."
	if runtime.GOOS == "darwin" {
		pathSub = "Set custom App/IDE directories if installed outside /Applications or ~/Applications."
	} else if runtime.GOOS != "windows" {
		pathSub = "Set custom App/IDE directories if installed outside /opt or standard folders."
	}
	return appleCard(gtx, pal, unit.Dp(16), func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(m3Title(th, pal, pathTitle).Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: unit.Dp(3), Bottom: unit.Dp(10)}.Layout(gtx, m3Sub(th, pal, pathSub).Layout)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, s.layoutEditor(th, pal, &s.appDirIn, "App Directory")),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Rigid(appleButton(th, pal, &s.anim.browseAppBtn, "Browse", false).Layout),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, s.layoutEditor(th, pal, &s.ideDirIn, "IDE Directory")),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Rigid(appleButton(th, pal, &s.anim.browseIdeBtn, "Browse", false).Layout),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				pActs := []layout.Widget{
					s.actionButtonWidget(th, pal, &s.applyDirBtn, "Save & Scan Paths", "paths:save", false),
					s.actionButtonWidget(th, pal, &s.shortcutBtn, "Repair Shortcuts", "shortcuts:apply", false),
				}
				if s.isFeatureVisible("instances_isolation") {
					pActs = append(pActs, s.actionButtonWidget(th, pal, &s.detectRelocBtn, "Scan Installed Paths", "paths:scan", false))
				}
				return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6), pActs...)
			}),
		)
	})
}

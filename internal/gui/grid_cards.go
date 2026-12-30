package gui

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget/material"
	"github.com/Masterminds/semver/v3"
)

type m3GridCard struct {
	bg     color.NRGBA
	border color.NRGBA
	stroke float32
	radius unit.Dp
	pad    layout.Inset
	minH   unit.Dp
	body   layout.Widget
	footer layout.Widget
}

// m3EqualCardGrid renders cards in equal-width columns with identical row heights and
// optional bottom-pinned footers in a single layout pass (no double widget evaluation).
func m3EqualCardGrid(gtx layout.Context, minColW, hGap, vGap unit.Dp, cards ...m3GridCard) layout.Dimensions {
	if len(cards) == 0 {
		return layout.Dimensions{}
	}
	maxW := gtx.Constraints.Max.X
	if maxW <= 0 {
		maxW = gtx.Dp(600)
	}
	gapX := gtx.Dp(hGap)
	gapY := gtx.Dp(vGap)
	minPx := gtx.Dp(minColW)
	if minPx <= 0 {
		minPx = gtx.Dp(200)
	}
	cols := (maxW + gapX) / (minPx + gapX)
	if cols < 1 {
		cols = 1
	}
	if cols > len(cards) {
		cols = len(cards)
	}
	colW := (maxW - (cols-1)*gapX) / cols
	if colW < 1 {
		colW = maxW
	}

	y := 0
	footerGap := gtx.Dp(12)
	for start := 0; start < len(cards); start += cols {
		end := start + cols
		if end > len(cards) {
			end = len(cards)
		}
		type recCard struct {
			spec       m3GridCard
			padL, padT int
			padR, padB int
			bodyCall   op.CallOp
			bodySz     image.Point
			footCall   op.CallOp
			footSz     image.Point
			hasFoot    bool
		}
		row := make([]recCard, 0, end-start)
		rowH := 0
		for idx := start; idx < end; idx++ {
			sp := cards[idx]
			pL, pR := gtx.Dp(sp.pad.Left), gtx.Dp(sp.pad.Right)
			pT, pB := gtx.Dp(sp.pad.Top), gtx.Dp(sp.pad.Bottom)
			innerW := colW - pL - pR
			if innerW < 1 {
				innerW = 1
			}
			cg := gtx
			cg.Constraints.Min = image.Point{X: innerW, Y: 0}
			cg.Constraints.Max = image.Point{X: innerW, Y: gtx.Constraints.Max.Y}

			rc := recCard{spec: sp, padL: pL, padT: pT, padR: pR, padB: pB}
			if sp.body != nil {
				m := op.Record(gtx.Ops)
				rc.bodySz = sp.body(cg).Size
				rc.bodyCall = m.Stop()
			}
			h := pT + rc.bodySz.Y + pB
			if sp.footer != nil {
				m := op.Record(gtx.Ops)
				rc.footSz = sp.footer(cg).Size
				rc.footCall = m.Stop()
				if rc.footSz.Y > 0 {
					rc.hasFoot = true
					h += footerGap + rc.footSz.Y
				}
			}
			if minH := gtx.Dp(sp.minH); minH > h {
				h = minH
			}
			if h > rowH {
				rowH = h
			}
			row = append(row, rc)
		}
		for ci, rc := range row {
			x := ci * (colW + gapX)
			cardSt := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
			rad := rc.spec.radius
			if rad <= 0 {
				rad = unit.Dp(12)
			}
			stroke := rc.spec.stroke
			if stroke <= 0 {
				stroke = 1
			}
			fillRectStroke(gtx, image.Point{X: colW, Y: rowH}, rad, rc.spec.bg, rc.spec.border, stroke)
			if rc.spec.body != nil {
				bs := op.Offset(image.Pt(rc.padL, rc.padT)).Push(gtx.Ops)
				rc.bodyCall.Add(gtx.Ops)
				bs.Pop()
			}
			if rc.hasFoot {
				footY := rowH - rc.padB - rc.footSz.Y
				if minY := rc.padT + rc.bodySz.Y + footerGap; footY < minY {
					footY = minY
				}
				fs := op.Offset(image.Pt(rc.padL, footY)).Push(gtx.Ops)
				rc.footCall.Add(gtx.Ops)
				fs.Pop()
			}
			cardSt.Pop()
		}
		y += rowH
		if end < len(cards) {
			y += gapY
		}
	}
	return layout.Dimensions{Size: image.Point{X: maxW, Y: y}}
}

func (s *AppState) layoutReleasesCard(
	gtx layout.Context, th *material.Theme, pal ApplePalette,
	upperTarget, curTargetVer string, rels []*releaseBtn,
) layout.Dimensions {
	prevRelVer := findPrevReleaseVersion(rels, curTargetVer)
	downgradeLbl := "Downgrade " + upperTarget
	if prevRelVer != "" {
		downgradeLbl = fmt.Sprintf("Downgrade -> v%s", prevRelVer)
	}
	return appleCard(gtx, pal, unit.Dp(18), func(gtx layout.Context) layout.Dimensions {
		var relChildren []layout.FlexChild
		relChildren = append(relChildren,
			layout.Rigid(m3Title(th, pal, upperTarget+" Releases & Version Rollback").Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: unit.Dp(3), Bottom: unit.Dp(12)}.Layout(gtx, m3Sub(th, pal, "Upgrade, downgrade, force-reinstall, or install from a custom archive URL.").Layout)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				dgLbl, dgArmed := s.confirmBtnLabel(gtx, "downgrade:"+s.activeTarget, downgradeLbl, "Confirm Downgrade?")
				frLbl, frArmed := s.confirmBtnLabel(gtx, "reinstall:"+s.activeTarget, "Force Reinstall", "Confirm Reinstall?")
				dgBtn := s.actionButtonWidget(th, pal, &s.downgradeBtn, dgLbl, "install:"+s.activeTarget, false)
				if dgArmed {
					dgBtn = s.dangerButtonWidget(th, pal, &s.downgradeBtn, dgLbl, "install:"+s.activeTarget)
				}
				frBtn := s.actionButtonWidget(th, pal, &s.forceReinstBtn, frLbl, "install:"+s.activeTarget, false)
				if frArmed {
					frBtn = s.dangerButtonWidget(th, pal, &s.forceReinstBtn, frLbl, "install:"+s.activeTarget)
				}
				return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6),
					s.actionButtonWidget(th, pal, &s.installLatestBtn, "Update "+upperTarget+" Latest", "install:"+s.activeTarget, true),
					dgBtn,
					frBtn,
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(12)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				urlLbl, urlArmed := s.confirmBtnLabel(gtx, "install-url:"+s.activeTarget, "Install URL", "Confirm Install URL?")
				urlBtn := s.actionButtonWidget(th, pal, &s.installUrlBtn, urlLbl, "install:"+s.activeTarget, false)
				if urlArmed {
					urlBtn = s.dangerButtonWidget(th, pal, &s.installUrlBtn, urlLbl, "install:"+s.activeTarget)
				}
				if gtx.Constraints.Max.X < gtx.Dp(540) {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(s.layoutEditor(th, pal, &s.customURLIn, "Custom .tar.gz / .zip / .exe URL...")),
						layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
						layout.Rigid(urlBtn),
					)
				}
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, s.layoutEditor(th, pal, &s.customURLIn, "Custom .tar.gz / .zip / .exe URL...")),
					layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
					layout.Rigid(urlBtn),
				)
			}),
		)
		maxRels := len(rels)
		if maxRels > 10 {
			maxRels = 10
		}
		if maxRels > 0 {
			relChildren = append(relChildren, layout.Rigid(layout.Spacer{Height: unit.Dp(14)}.Layout))
			if len(rels) > maxRels {
				relChildren = append(relChildren, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, m3Sub(th, pal, fmt.Sprintf("Showing latest %d of %d releases", maxRels, len(rels))).Layout)
				}))
			}
		}
		for i := 0; i < maxRels; i++ {
			item := rels[i]
			isLast := i == maxRels-1
			tag := classifyReleaseActionLabel(item.rel.Version, curTargetVer, item.rel.Cached)
			relKey := "install-rel:" + s.activeTarget + ":" + item.rel.Version
			isCurrent := strings.TrimPrefix(strings.TrimSpace(item.rel.Version), "v") == strings.TrimPrefix(strings.TrimSpace(curTargetVer), "v") && curTargetVer != ""
			relChildren = append(relChildren, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				btnLbl, armed := s.confirmBtnLabel(gtx, relKey, tag, "Confirm "+tag+"?")
				btnW := s.actionButtonWidget(th, pal, &item.btn, btnLbl, "install:"+s.activeTarget, false)
				if armed {
					btnW = s.dangerButtonWidget(th, pal, &item.btn, btnLbl, "install:"+s.activeTarget)
				}
				return m3DividerRow(gtx, pal, isLast, func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
								var lbls []layout.Widget
								lbls = append(lbls, m3BodyBold(th, pal, upperTarget+" v"+item.rel.Version).Layout)
								if isCurrent {
									lbls = append(lbls, m3TonalPillWidget(th, pal.SuccessBg, pal.Green, "Current"))
								}
								if item.rel.Cached {
									lbls = append(lbls, m3TonalPillWidget(th, pal.Track, pal.Muted, "Cached"))
								}
								return m3WrapRow(gtx, unit.Dp(8), unit.Dp(4), lbls...)
							}),
							layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
							layout.Rigid(btnW),
						)
					})
				})
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, relChildren...)
	})
}

func findPrevReleaseVersion(rels []*releaseBtn, curVer string) string {
	curClean := strings.TrimPrefix(strings.TrimSpace(curVer), "v")
	curSV, curErr := semver.NewVersion(curClean)
	for i, rb := range rels {
		rvClean := strings.TrimPrefix(strings.TrimSpace(rb.rel.Version), "v")
		if rvClean == curClean && i+1 < len(rels) {
			return rels[i+1].rel.Version
		}
		if curErr == nil {
			if rv, err := semver.NewVersion(rvClean); err == nil && rv.LessThan(curSV) {
				return rb.rel.Version
			}
		}
	}
	return ""
}

func classifyReleaseActionLabel(relVer, curVer string, cached bool) string {
	relClean := strings.TrimPrefix(strings.TrimSpace(relVer), "v")
	curClean := strings.TrimPrefix(strings.TrimSpace(curVer), "v")
	label := "Install / Rollback"
	if curClean != "" && curClean != "?" && curClean != "Unknown" {
		if relClean == curClean {
			label = "Reinstall (Current)"
		} else if rv, e1 := semver.NewVersion(relClean); e1 == nil {
			if cv, e2 := semver.NewVersion(curClean); e2 == nil {
				if rv.LessThan(cv) {
					label = "Downgrade"
				} else if rv.GreaterThan(cv) {
					label = "Upgrade"
				}
			}
		}
	}
	if cached {
		return label + " (Cached)"
	}
	return label
}

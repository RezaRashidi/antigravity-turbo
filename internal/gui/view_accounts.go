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

// Section 1: Accounts & Quotas (Account Selector Parity + Set Primary + Add/Remove + Bind App/IDE)
func (s *AppState) layoutAccountsAndQuotas(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	var children []layout.FlexChild
	children = append(children, layout.Rigid(s.sectionHeading(th, pal, "Accounts, Quotas & Active Selection")))
	primaryAcc := ""
	for _, a := range s.accSnapshot.Accounts {
		if a.IsPrimary {
			primaryAcc = a.Email
			break
		}
	}
	isSharedScope := s.accSnapshot.SharedAppIde
	activeAppEmail := fallbackDash(s.accSnapshot.ActiveApp)
	activeIdeEmail := fallbackDash(s.accSnapshot.ActiveIde)
	if activeAppEmail == "-" {
		activeAppEmail = fallbackDash(s.accSnapshot.ActiveDefault)
	}
	if activeIdeEmail == "-" {
		activeIdeEmail = fallbackDash(s.accSnapshot.ActiveDefault)
	}
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return appleCard(gtx, pal, unit.Dp(14), func(gtx layout.Context) layout.Dimensions {
			routerTxt := "Router Offline (Disk state)"
			if s.accSnapshot.RouterOnline {
				routerTxt = "Router Online (:41999)"
			}
			polHint := "Smart Failover: skips 429 & 0% buckets"
			if s.failoverPolicy == "manual" {
				polHint = "Strict Manual: never auto-switches"
			}
			sharedBtnLbl := "Shared App & IDE: ON (Click to Separate)"
			sharedDesc := "Both Antigravity App & Antigravity IDE share the same active account pool"
			sharedBg, sharedFg := pal.SuccessBg, pal.Green
			if !isSharedScope {
				sharedBtnLbl = "Shared App & IDE: OFF (Independent Mode)"
				sharedDesc = "App and IDE use separate active accounts below"
				sharedBg, sharedFg = pal.WarnBg, pal.Amber
			}
			renderScopeBox := func(key, title, email, desc string, badgeBg, badgeFg color.NRGBA) layout.Widget {
				return func(gtx layout.Context) layout.Dimensions {
					minH := gtx.Dp(102)
					macro := op.Record(gtx.Ops)
					dims := layout.UniformInset(unit.Dp(10)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								l := withSel(m3Sub(th, pal, title), pal, s.sel("scope:"+key+":t"))
								l.Font.Weight = font.Medium
								return l.Layout(gtx)
							}),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								e := withSel(m3Body(th, pal, email), pal, s.sel("scope:"+key+":v"))
								e.Font.Weight = font.Bold
								return layout.Inset{Top: unit.Dp(3), Bottom: unit.Dp(4)}.Layout(gtx, e.Layout)
							}),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return m3TonalPill(gtx, th, badgeBg, badgeFg, desc)
							}),
						)
					})
					call := macro.Stop()
					if dims.Size.Y < minH {
						dims.Size.Y = minH
					}
					fillRectStroke(gtx, dims.Size, unit.Dp(12), pal.CardAlt, pal.Border, 1)
					call.Add(gtx.Ops)
					return dims
				}
			}
			appScopeTag := "Shared w/ IDE • " + routerTxt
			ideScopeTag := "Shared w/ App • " + routerTxt
			if !isSharedScope {
				appScopeTag = "App Only (Independent)"
				ideScopeTag = "IDE Only (Independent)"
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Bottom: unit.Dp(10)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6),
							s.actionButtonWidget(th, pal, &s.accSharedBtn, sharedBtnLbl, "acc:shared", isSharedScope),
							m3TonalPillWidget(th, sharedBg, sharedFg, sharedDesc),
						)
					})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return m3ResponsiveGrid(gtx, unit.Dp(210), unit.Dp(8), unit.Dp(8),
						renderScopeBox("app", "Antigravity App Active", activeAppEmail, appScopeTag, pal.SelectedBg, pal.SelectedTxt),
						renderScopeBox("ide", "Antigravity IDE Active", activeIdeEmail, ideScopeTag, pal.SelectedBg, pal.SelectedTxt),
						renderScopeBox("prim", "★ Startup Default (Fallback)", fallbackDash(primaryAcc), polHint, pal.Track, pal.Muted),
					)
				}),
				layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6),
						m3Sub(th, pal, "Failover Policy:").Layout,
						s.actionButtonWidget(th, pal, &s.policySmartBtn, "Smart Quota Failover", "acc:policy:smart", s.failoverPolicy != "manual"),
						s.actionButtonWidget(th, pal, &s.policyManualBtn, "Strict Manual", "acc:policy:manual", s.failoverPolicy == "manual"),
						s.actionButtonWidget(th, pal, &s.smartSwitchBtn, "Smart Switch Best", "acc:smart-switch", false),
						s.actionButtonWidget(th, pal, &s.accAddOAuthBtn, "+ Add Google Account", "acc:oauth", true),
						s.actionButtonWidget(th, pal, &s.accRefreshAllBtn, "↻ Refresh & Sync", "acc:refresh-all", false),
					)
				}),
			)
		})
	}))
	children = append(children, layout.Rigid(s.layoutProviderControls(th, pal)))

	if len(s.accSnapshot.Accounts) == 0 {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return appleCard(gtx, pal, unit.Dp(14), m3Body(th, pal, "No multi-account JSON files found yet. Click '+ Add Google Account' to add an account.").Layout)
		}))
	}

	for i, acc := range s.accSnapshot.Accounts {
		if i >= len(s.accRows) {
			break
		}
		a := acc
		row := s.accRows[i]
		isAppAct := strings.EqualFold(a.Email, activeAppEmail)
		isIdeAct := strings.EqualFold(a.Email, activeIdeEmail)
		isAnyAct := isAppAct || isIdeAct
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return appleCard(gtx, pal, unit.Dp(14), func(gtx layout.Context) layout.Dimensions {
				var inner []layout.FlexChild
				tierLabel := a.TierType
				if tierLabel == "" {
					tierLabel = a.Tier
				}
				if tierLabel == "" {
					tierLabel = a.Plan
				}
				statusBadge := "Healthy"
				statusBg := pal.SuccessBg
				statusColor := pal.Green
				switch a.LicenseStatus {
				case "verify_required":
					statusBadge, statusBg, statusColor = "VERIFY REQUIRED", pal.ErrorBg, pal.Red
				case "tos_violation":
					statusBadge, statusBg, statusColor = "TOS DISABLED", pal.ErrorBg, pal.Red
				case "google_blocked":
					lbl := strings.TrimSpace(a.ErrorBadge)
					if lbl == "" {
						lbl = strings.TrimSpace(a.ReasonCode)
					}
					if lbl == "" {
						lbl = "RESTRICTED"
					}
					statusBadge, statusBg, statusColor = lbl, pal.ErrorBg, pal.Red
				case "auth_failed":
					statusBadge, statusBg, statusColor = "LOGGED OUT", pal.ErrorBg, pal.Red
				case "no_license":
					statusBadge, statusBg, statusColor = "NO LICENSE", pal.WarnBg, pal.Amber
				case "exhausted":
					statusBadge, statusBg, statusColor = "QUOTA EXHAUSTED", pal.WarnBg, pal.Amber
				case "refresh_failed", "network_error", "forbidden_transient":
					statusBadge, statusBg, statusColor = "REFRESH ERR", pal.WarnBg, pal.Amber
				}
				if a.RateLimitError != nil {
					statusBadge = fmt.Sprintf("HTTP 429 (%s)", fallbackDash(a.RateLimitError.Model))
					statusBg = pal.ErrorBg
					statusColor = pal.Red
				}

				inner = append(inner, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					var hdrItems []layout.Widget
					hdrItems = append(hdrItems, func(gtx layout.Context) layout.Dimensions {
						disp := strings.TrimSpace(a.DisplayEmail)
						if disp == "" {
							if a.Provider == "codex_oauth" && strings.HasPrefix(strings.ToLower(a.Email), "codex-") && strings.Contains(a.Email[6:], "@") {
								disp = a.Email[6:]
							} else {
								disp = a.Email
							}
						}
						l := withSel(m3Title(th, pal, fmt.Sprintf("#%d  %s", i+1, disp)), pal, s.sel("acc:"+a.Email+":hdr"))
						if isAnyAct {
							l.Color = pal.Accent
						}
						return l.Layout(gtx)
					})
					if isSharedScope && isAppAct && isIdeAct {
						hdrItems = append(hdrItems, m3TonalPillWidget(th, pal.SelectedBg, pal.SelectedTxt, "✓ Active in App & IDE (Shared)"))
					} else {
						if isAppAct {
							hdrItems = append(hdrItems, m3TonalPillWidget(th, pal.SelectedBg, pal.SelectedTxt, "✓ App Active"))
						}
						if isIdeAct {
							hdrItems = append(hdrItems, m3TonalPillWidget(th, pal.SelectedBg, pal.SelectedTxt, "✓ IDE Active"))
						}
						if !isAppAct && !isIdeAct {
							hdrItems = append(hdrItems, m3TonalPillWidget(th, pal.Track, pal.Muted, "App & IDE Pool"))
						}
					}
					if a.IsPrimary {
						hdrItems = append(hdrItems, m3TonalPillWidget(th, pal.Track, pal.Text, "★ Startup Default"))
					}
					if pLbl := accountProviderPill(a); pLbl != "" {
						hdrItems = append(hdrItems, m3TonalPillWidget(th, pal.Track, pal.Muted, pLbl))
					}
					hdrItems = append(hdrItems, m3TonalPillWidget(th, statusBg, statusColor, fmt.Sprintf("%s • %s • %d models", fallbackDash(tierLabel), statusBadge, a.ModelCount)))
					return m3WrapRow(gtx, unit.Dp(8), unit.Dp(6), hdrItems...)
				}))

				if errTxt := a.LicenseMessage; errTxt != "" || a.RefreshError != "" || a.RateLimitError != nil {
					msg := errTxt
					if msg == "" {
						msg = a.RefreshError
					}
					if a.RateLimitError != nil && a.RateLimitError.Message != "" {
						msg = a.RateLimitError.Message
					}
					inner = append(inner, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						e := withSel(m3Sub(th, pal, msg), pal, s.sel("acc:"+a.Email+":err"))
						e.Color = pal.Red
						return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, e.Layout)
					}))
				}

				if len(a.Quotas) > 0 {
					inner = append(inner, layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout))
					seen := map[string]bool{}
					for _, qb := range a.Quotas {
						key := qb.Family + ":" + qb.Window
						if seen[key] {
							continue
						}
						seen[key] = true
						q := qb
						pct := q.Percent
						if pct == 0 && q.Fraction > 0 {
							pct = int(q.Fraction * 100)
						}
						if pct < 0 {
							pct = 0
						} else if pct > 100 {
							pct = 100
						}
						barColor := pal.Green
						if pct < 20 {
							barColor = pal.Red
						} else if pct < 50 {
							barColor = pal.Amber
						}
						inner = append(inner, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Bottom: unit.Dp(4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
									layout.Rigid(func(gtx layout.Context) layout.Dimensions {
										lbl := withSel(m3Sub(th, pal, fmt.Sprintf("%s (%s) — %d%%", strings.ToUpper(q.Family), q.Window, pct)), pal, s.sel("acc:"+a.Email+":q:"+key))
										return lbl.Layout(gtx)
									}),
									layout.Rigid(func(gtx layout.Context) layout.Dimensions {
										smFrac := s.anim.smoothProgress(gtx, "accq:"+a.Email+":"+key, float32(pct)/100.0)
										return drawProgressBar(gtx, pal, barColor, smFrac)
									}),
								)
							})
						}))
					}
				}

				rowIdx := i
				totalAccs := len(s.accSnapshot.Accounts)
				// Action buttons row (wrapped cleanly on resize)
				inner = append(inner, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						var btns []layout.Widget
						if isSharedScope {
							if isAppAct && isIdeAct {
								btns = append(btns, s.disabledButtonWidget(th, pal, &row.setActive, "✓ Active in App & IDE"))
							} else {
								btns = append(btns, s.actionButtonWidget(th, pal, &row.setActive, "Use in App & IDE", "acc:active:"+a.Email, true))
							}
						} else {
							if isAppAct {
								btns = append(btns, s.disabledButtonWidget(th, pal, &row.setApp, "✓ App Active"))
							} else {
								btns = append(btns, s.actionButtonWidget(th, pal, &row.setApp, "Use in App", "acc:app:"+a.Email, true))
							}
							if isIdeAct {
								btns = append(btns, s.disabledButtonWidget(th, pal, &row.setIde, "✓ IDE Active"))
							} else {
								btns = append(btns, s.actionButtonWidget(th, pal, &row.setIde, "Use in IDE", "acc:ide:"+a.Email, true))
							}
						}
						btns = append(btns, s.actionButtonWidget(th, pal, &row.refreshOne, "↻ Refresh", "acc:ref:"+a.Email, false))
						if a.IsPrimary {
							btns = append(btns, s.disabledButtonWidget(th, pal, &row.setPrim, "★ Startup Default"))
						} else {
							btns = append(btns, s.actionButtonWidget(th, pal, &row.setPrim, "Set ★ Startup Default", "acc:prim:"+a.Email, false))
						}
						if rowIdx == 0 {
							btns = append(btns, s.disabledButtonWidget(th, pal, &row.moveUp, "↑"))
						} else {
							btns = append(btns, s.actionButtonWidget(th, pal, &row.moveUp, "↑", "acc:up:"+a.Email, false))
						}
						if rowIdx >= totalAccs-1 {
							btns = append(btns, s.disabledButtonWidget(th, pal, &row.moveDown, "↓"))
						} else {
							btns = append(btns, s.actionButtonWidget(th, pal, &row.moveDown, "↓", "acc:down:"+a.Email, false))
						}
						if a.ActionURL != "" || a.AppealURL != "" || a.VerifyURL != "" {
							urlLbl := "Copy Action URL"
							if a.ActionLabel != "" {
								urlLbl = "Copy " + a.ActionLabel + " URL"
							} else if a.LicenseStatus == "tos_violation" || a.AppealURL != "" {
								urlLbl = "Copy Appeal URL"
							} else if a.VerifyURL != "" {
								urlLbl = "Copy Verify URL"
							}
							btns = append(btns, appleButton(th, pal, &row.copyVerify, urlLbl, false).Layout)
						}
						rmLbl, _ := s.confirmBtnLabel(gtx, "remove-acc:"+a.Email, "Remove", "Confirm Remove?")
						btns = append(btns, s.dangerButtonWidget(th, pal, &row.remove, rmLbl, "acc:rm:"+a.Email))
						return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6), btns...)
					})
				}))
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, inner...)
			})
		}))
	}
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.layoutCliOutputCard(gtx, th, pal)
	}))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

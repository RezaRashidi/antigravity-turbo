package gui

import (
	"fmt"
	"io"
	"regexp"
	"strings"

	"gioui.org/io/clipboard"
	"gioui.org/layout"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/shortcut"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
)

var reValidInstanceID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func isValidInstanceID(id string) bool {
	return reValidInstanceID.MatchString(id)
}

func (s *AppState) handleEvents(gtx layout.Context) {
	s.uiLoopActive.Store(true)
	s.flushPendingUI()
	s.mu.Lock()
	s.lastErrQuery = s.errSearchIn.Text()
	s.lastUsageFrom = strings.TrimSpace(s.usageFromIn.Text())
	s.lastUsageTo = strings.TrimSpace(s.usageToIn.Text())
	s.mu.Unlock()
	s.handleNavAndUsageEvents(gtx)
	s.handleInstanceEvents(gtx)
	s.handleAccountEvents(gtx)
	s.handleAddonEvents(gtx)
	s.handlePatchAndUpdateEvents(gtx)
	s.handleRtlBackupNetworkEvents(gtx)
	s.handleDynamicWidgetEvents(gtx)
}

func (s *AppState) handleNavAndUsageEvents(gtx layout.Context) {
	for i := range s.navBtns {
		if s.navBtns[i].Clicked(gtx) && i != s.section {
			s.list.Position = s.anim.triggerTabTransition(gtx.Now, s.section, s.list.Position, i)
			s.section = i
		}
	}
	if s.toastCloseBtn.Clicked(gtx) {
		s.dismissBanner()
	}
	s.handleShellExtrasEvents(gtx)
	if s.githubBtn.Clicked(gtx) || s.ccGithubBtn.Clicked(gtx) {
		if err := openExternalURL(updater.RepoURL); err != nil {
			s.setToast("error", "", err.Error(), false)
		} else {
			s.setToast("success", "Opened GitHub repository — thank you for starring!", "", false)
		}
	}
	if s.guiUpdateBtn.Clicked(gtx) {
		s.UpdateAndRestartGUI()
	}
	if s.restartAppBtn.Clicked(gtx) {
		s.RestartTargetAppOrIDE("app")
	}
	if s.restartIdeBtn.Clicked(gtx) {
		s.RestartTargetAppOrIDE("ide")
	}
	if s.dismissRestartAppBtn.Clicked(gtx) {
		s.clearTargetRestartPending("app")
	}
	if s.dismissRestartIdeBtn.Clicked(gtx) {
		s.clearTargetRestartPending("ide")
	}
	if s.appKpiUpdateBtn.Clicked(gtx) {
		s.InstallTargetVersion("app", "latest", false)
	}
	if s.ideKpiUpdateBtn.Clicked(gtx) {
		s.InstallTargetVersion("ide", "latest", false)
	}
	if s.checkAllUpdBtn.Clicked(gtx) {
		s.FetchRemoteChecksAsync()
	}
	if s.updAllPatchesBtn.Clicked(gtx) {
		s.UpdateTargetPatches("all")
	}
	if s.themeBool.Update(gtx) {
		s.dark = s.themeBool.Value
		dark := s.dark
		applyPlatformWindowTheme(dark)
		go func() { _ = writeGuiThemePref(dark) }()
	}
	if s.themeBtn.Clicked(gtx) {
		s.dark = !s.dark
		s.themeBool.Value = s.dark
		dark := s.dark
		applyPlatformWindowTheme(dark)
		go func() { _ = writeGuiThemePref(dark) }()
	}
	if s.refreshBtn.Clicked(gtx) {
		if s.getSelfCheck().UpdateAvailable {
			s.UpdateAndRestartGUI()
		} else {
			s.FetchRemoteChecksAsync()
		}
	}
	if s.targetAppBtn.Clicked(gtx) {
		s.activeTarget = "app"
	}
	if s.targetIdeBtn.Clicked(gtx) {
		s.activeTarget = "ide"
	}
	if s.updTargetBtn.Clicked(gtx) {
		s.UpdateTargetPatches(s.activeTarget)
	}
	if s.todayUsageRefBtn.Clicked(gtx) {
		s.mu.Lock()
		ur := s.usageRange
		s.mu.Unlock()
		if ur == "" {
			ur = "7d"
		}
		s.refreshUsageAsyncInternal(ur, true)
	}
	if s.openUsageTabBtn.Clicked(gtx) {
		if s.section != secUsage {
			s.list.Position = s.anim.triggerTabTransition(gtx.Now, s.section, s.list.Position, secUsage)
			s.section = secUsage
		}
		s.mu.Lock()
		ur := s.usageRange
		s.mu.Unlock()
		s.RefreshUsageAsync(ur)
	}
	if s.usageDashRefreshBtn.Clicked(gtx) {
		s.mu.Lock()
		ur := s.usageRange
		s.mu.Unlock()
		s.refreshUsageAsyncInternal(ur, true)
	}
	usageRanges := [7]string{"today", "yesterday", "48h", "7d", "30d", "all", "custom"}
	for i := range s.usageRangeBtns {
		if s.usageRangeBtns[i].Clicked(gtx) {
			s.mu.Lock()
			s.usageRange = usageRanges[i]
			s.mu.Unlock()
			s.selectedUsageDay = -1
			if usageRanges[i] != "custom" {
				s.RefreshUsageAsync(usageRanges[i])
			}
		}
	}
	if s.usageCustomApplyBtn.Clicked(gtx) {
		fromS := strings.TrimSpace(s.usageFromIn.Text())
		toS := strings.TrimSpace(s.usageToIn.Text())
		if len(fromS) != 10 || len(toS) != 10 || fromS > toS {
			s.setToast("warning", "Enter valid YYYY-MM-DD dates (From <= To)", "", false)
		} else {
			s.mu.Lock()
			s.usageRange = "custom"
			s.lastUsageFrom = fromS
			s.lastUsageTo = toS
			s.mu.Unlock()
			s.selectedUsageDay = -1
			s.refreshUsageAsyncInternal("custom", true)
		}
	}
	for i := range s.usageDayBtns {
		if s.usageDayBtns[i].btn.Clicked(gtx) {
			s.selectedUsageDay = i
		}
	}
}

func (s *AppState) handleInstanceEvents(gtx layout.Context) {
	// Primary App & IDE card actions (Install / Update / Patch / Launch)
	for i, ib := range s.instBtns {
		item := ib.inst
		if ib.installBtn.Clicked(gtx) || ib.updateBtn.Clicked(gtx) {
			s.selectedInst = i
			s.InstallTargetVersion(item.Kind, "latest", false)
		} else if ib.patchBtn.Clicked(gtx) {
			s.selectedInst = i
			s.UpdateTargetPatches(item.Kind)
		} else if ib.launchBtn.Clicked(gtx) {
			s.selectedInst = i
			launchItem := item
			if strings.TrimSpace(launchItem.Executable) == "" {
				s.mu.Lock()
				appOv, ideOv := s.appOv, s.ideOv
				s.mu.Unlock()
				if launchItem.Kind == "ide" {
					launchItem.Executable = paths.DetectIDE(ideOv).Executable
				} else {
					launchItem.Executable = paths.DetectApp(appOv).Executable
				}
			}
			if err := launchInstanceDetached(launchItem); err != nil {
				s.setToast("error", "", "Launch failed: "+err.Error(), false)
			} else {
				s.setBanner("Launched "+launchItem.Name, "", false)
			}
		} else if ib.selectBtn.Clicked(gtx) {
			s.selectedInst = i
		}
	}

	if s.applyDirBtn.Clicked(gtx) {
		appDir := strings.TrimSpace(s.appDirIn.Text())
		ideDir := strings.TrimSpace(s.ideDirIn.Text())
		s.mu.Lock()
		s.appOv = appDir
		s.ideOv = ideDir
		s.mu.Unlock()
		s.runAsyncKey("paths:save", "Saving App/IDE installation directories", func() (string, error) {
			if err := paths.SaveInstallOverrides(appDir, ideDir); err != nil {
				return "", err
			}
			return "Saved App/IDE installation directories", nil
		})
	}
	if s.detectRelocBtn.Clicked(gtx) {
		s.runAsyncKey("paths:scan", "Scanning installed instances", func() (string, error) {
			_, _, appOv, ideOv := s.getInstallDirs()
			return detectInstallSummaryGo(appOv, ideOv), nil
		})
	}
	if s.shortcutBtn.Clicked(gtx) {
		s.runAsyncKey("shortcuts:apply", "Creating Desktop & Menu shortcuts", func() (string, error) {
			_, _, appOv, ideOv := s.getInstallDirs()
			created, err := shortcut.Apply(shortcut.Options{Desktop: true, Menu: true, TurboExe: preferredShortcutTurboExe(), AppDir: appOv, IDEDir: ideOv})
			return fmt.Sprintf("Created/updated %d shortcut(s)", len(created)), err
		})
	}
}

func (s *AppState) handleAccountEvents(gtx layout.Context) {
	s.handleProviderEvents(gtx)
	if s.policySmartBtn.Clicked(gtx) {
		s.runAsync("Setting failover policy to Smart Quota-Aware", func() (string, error) {
			if err := writeFailoverPolicyFile("smart"); err != nil {
				return "", err
			}
			return "Failover policy set to Smart Quota-Aware", nil
		})
	}
	if s.policyManualBtn.Clicked(gtx) {
		s.runAsync("Setting failover policy to Strict Manual", func() (string, error) {
			if err := writeFailoverPolicyFile("manual"); err != nil {
				return "", err
			}
			return "Failover policy set to Strict Manual", nil
		})
	}

	if s.accSharedBtn.Clicked(gtx) {
		nextShared := !s.accSnapshot.SharedAppIde
		lbl := "Shared App & IDE Accounts: ON"
		if !nextShared {
			lbl = "Independent App & IDE Accounts: ON (Separate)"
		}
		s.runAsync("Updating App/IDE account sharing", func() (string, error) {
			return lbl, accounts.SetSharedAppIde(nextShared)
		})
	}
	if s.accAddOAuthBtn.Clicked(gtx) {
		s.runAsyncKey("acc:oauth", "Starting Google OAuth sign-in", func() (string, error) {
			out, err := accounts.StartOAuthLogin()
			if err != nil {
				return "", err
			}
			if strings.HasPrefix(strings.TrimSpace(out), "http") {
				s.mu.Lock()
				s.cliOutput = "Google OAuth URL:\n" + strings.TrimSpace(out)
				s.mu.Unlock()
				return "Browser opened for Google sign-in — complete login in browser", nil
			}
			return out, nil
		})
	}
	if s.accRefreshAllBtn.Clicked(gtx) {
		s.runAsyncKey("acc:refresh-all", "Syncing App/IDE logins & refreshing quotas", func() (string, error) {
			snap, err := accounts.RefreshAll(true)
			if err != nil {
				return "", err
			}
			if !snap.RouterOnline {
				if snap.ImportedCount > 0 {
					return fmt.Sprintf("Imported %d new account(s) from App/IDE (%d total; start App/IDE for live quotas)", snap.ImportedCount, len(snap.Accounts)), nil
				}
				return fmt.Sprintf("Synced %d local account(s) (Router offline — start App/IDE for live quotas)", len(snap.Accounts)), nil
			}
			if snap.ImportedCount > 0 {
				return fmt.Sprintf("Imported %d new account(s) & refreshed %d account(s)", snap.ImportedCount, len(snap.Accounts)), nil
			}
			return fmt.Sprintf("Refreshed %d account(s) & live quotas", len(snap.Accounts)), nil
		})
	}
	if s.smartSwitchBtn.Clicked(gtx) {
		s.runAsync("Smart switching to best healthy account", func() (string, error) {
			chosen, err := accounts.SmartSwitch()
			if err != nil {
				return "", err
			}
			return "Switched to " + chosen, nil
		})
	}
	for _, row := range s.accRows {
		r := row
		if r.refreshOne.Clicked(gtx) {
			s.runAsync("Refreshing quota & status for "+r.email, func() (string, error) {
				if _, err := accounts.RefreshAccount(r.email, true); err != nil {
					return "", err
				}
				return "Refreshed " + r.email, nil
			})
		}
		if r.setActive.Clicked(gtx) {
			s.runAsync("Setting active account for App & IDE to "+r.email, func() (string, error) {
				return "Active account for App & IDE set to " + r.email, accounts.SetActiveTarget(r.email, "both")
			})
		}
		if r.setApp.Clicked(gtx) {
			s.runAsync("Setting App active account to "+r.email, func() (string, error) {
				return "Antigravity App account set to " + r.email, accounts.SetActiveTarget(r.email, "app")
			})
		}
		if r.setIde.Clicked(gtx) {
			s.runAsync("Setting IDE active account to "+r.email, func() (string, error) {
				return "Antigravity IDE account set to " + r.email, accounts.SetActiveTarget(r.email, "ide")
			})
		}
		if r.setPrim.Clicked(gtx) {
			s.runAsync("Promoting "+r.email+" to Primary", func() (string, error) {
				return r.email + " promoted to ★ Primary account", accounts.SetPrimary(r.email)
			})
		}
		if r.moveUp.Clicked(gtx) {
			s.runAsync("Moving "+r.email+" up", func() (string, error) {
				return "Updated priority order", accounts.MoveOrder(r.email, -1)
			})
		}
		if r.moveDown.Clicked(gtx) {
			s.runAsync("Moving "+r.email+" down", func() (string, error) {
				return "Updated priority order", accounts.MoveOrder(r.email, +1)
			})
		}
		if r.copyVerify.Clicked(gtx) && r.verifyURL != "" {
			gtx.Execute(clipboard.WriteCmd{Type: "text/plain", Data: io.NopCloser(strings.NewReader(r.verifyURL))})
			s.setBanner("Copied verification URL for "+r.email, "", false)
		}
		if r.remove.Clicked(gtx) {
			if s.armOrConsumeConfirm("remove-acc:"+r.email, "Click Remove again within 4s to confirm removing "+r.email) {
				s.runAsync("Removing account "+r.email, func() (string, error) {
					if err := accounts.Remove(r.email); err != nil {
						return "", err
					}
					return "Removed " + r.email, nil
				})
			}
		}
	}
}

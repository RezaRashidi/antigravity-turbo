package gui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/backups"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/checksums"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/patcher"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/shortcut"
)

func (s *AppState) handlePatchAndUpdateEvents(gtx layout.Context) {
	if s.patchAllBtn.Clicked(gtx) {
		s.UpdateTargetPatchesWithForce(s.activeTarget, false)
	}
	if s.forceRepatchBtn.Clicked(gtx) {
		s.UpdateTargetPatchesWithForce(s.activeTarget, true)
	}
	if s.unpatchAllBtn.Clicked(gtx) {
		tgt := s.activeTarget
		if s.armOrConsumeConfirm("unpatch-all:"+tgt, "Click Unpatch All again within 4s to confirm restoring "+strings.ToUpper(tgt)) {
			s.runAsyncKey("unpatch:"+tgt, "Restoring unpatched "+strings.ToUpper(tgt), func() (string, error) {
				appDir, ideDir, _, _ := s.getInstallDirs()
				if tgt == "ide" {
					if strings.TrimSpace(ideDir) == "" {
						return "", fmt.Errorf("Antigravity IDE is not installed — set its path in Control Center")
					}
					if err := patcher.UnpatchIDE(ideDir); err != nil {
						return "", err
					}
					s.setTargetRestartPendingIfRunning("ide", "IDE restored to original — restart Antigravity IDE to load changes.")
					return "IDE restored to original", nil
				}
				if strings.TrimSpace(appDir) == "" {
					return "", fmt.Errorf("Antigravity App is not installed — set its path in Control Center")
				}
				if err := patcher.UnpatchApp(appDir); err != nil {
					return "", err
				}
				s.setTargetRestartPendingIfRunning("app", "App restored to original — restart Antigravity App to load changes.")
				return "App restored to original", nil
			})
		}
	}
	if s.syncChecksumsBtn.Clicked(gtx) {
		s.runAsyncKey("checksums:ide", "Verifying IDE product.json checksums", func() (string, error) {
			_, ideDir, _, _ := s.getInstallDirs()
			if strings.TrimSpace(ideDir) == "" {
				return "", fmt.Errorf("Antigravity IDE is not installed — set its path in Control Center")
			}
			u, tot, err := checksums.Sync(ideDir, false)
			if err != nil {
				return "", err
			}
			return checksums.FormatSyncSummary(u, tot), nil
		})
	}
	for _, ef := range s.expToggles {
		if ef.toggle.Update(gtx) {
			s.mu.Lock()
			s.expDirty = true
			s.mu.Unlock()
		}
	}
	s.handlePricingEvents(gtx)
	if s.saveExpBtn.Clicked(gtx) {
		nextFlags := map[string]bool{}
		for k, v := range s.expFlags {
			nextFlags[k] = v
		}
		for _, ef := range s.expToggles {
			nextFlags[ef.id] = ef.toggle.Value
		}
		s.runAsyncKey("exp:save", "Saving Experiment Flags", func() (string, error) {
			if err := writeExperimentsFlagsFile(nextFlags); err != nil {
				return "", err
			}
			s.mu.Lock()
			s.expDirty = false
			s.mu.Unlock()
			return "Saved Experiment Flags to experiments.json", nil
		})
	}

	if s.selfUpdateBtn.Clicked(gtx) {
		s.UpdateAndRestartGUI()
	}
	if s.checkReleasesBtn.Clicked(gtx) {
		s.FetchRemoteChecksAsync()
	}
	if s.installLatestBtn.Clicked(gtx) {
		s.InstallTargetVersion(s.activeTarget, "latest", false)
	}
	if s.downgradeBtn.Clicked(gtx) {
		tgt := s.activeTarget
		if s.armOrConsumeConfirm("downgrade:"+tgt, "Click Downgrade again within 4s to confirm rolling back "+strings.ToUpper(tgt)) {
			s.InstallTargetVersion(tgt, "downgrade", false)
		}
	}
	if s.forceReinstBtn.Clicked(gtx) {
		tgt := s.activeTarget
		if s.armOrConsumeConfirm("reinstall:"+tgt, "Click Force Reinstall again within 4s to confirm overwriting "+strings.ToUpper(tgt)) {
			s.InstallTargetVersion(tgt, "latest", true)
		}
	}
	if s.updateRepoBtn.Clicked(gtx) {
		s.runAsyncKey("repo:update", "Updating Suite repository", func() (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			return pullSuiteRepo(ctx)
		})
	}
	if s.installUrlBtn.Clicked(gtx) {
		u := strings.TrimSpace(s.customURLIn.Text())
		if u == "" {
			s.setToast("warning", "Enter a .tar.gz / .zip / .exe URL first", "", false)
		} else if s.armOrConsumeConfirm("install-url:"+s.activeTarget, "Click Install URL again within 4s to confirm installing from custom URL") {
			s.InstallTargetVersion(s.activeTarget, u, true)
		}
	}
}

func (s *AppState) handleRtlBackupNetworkEvents(gtx layout.Context) {
	// RTL & Reading handlers
	if s.rtlEnableBool.Update(gtx) {
		s.rtlCfg.IsRTL = s.rtlEnableBool.Value
		cfg := s.rtlCfg
		s.runAsync("Saving RTL mode", func() (string, error) {
			if err := writeRtlConfigFile(cfg); err != nil {
				return "", err
			}
			return fmt.Sprintf("RTL Mode %s", map[bool]string{true: "enabled", false: "disabled"}[cfg.IsRTL]), nil
		})
	}
	if s.rtlForceBool.Update(gtx) {
		s.rtlCfg.ForceRTL = s.rtlForceBool.Value
		cfg := s.rtlCfg
		s.runAsync("Saving Force RTL setting", func() (string, error) {
			if err := writeRtlConfigFile(cfg); err != nil {
				return "", err
			}
			return fmt.Sprintf("Force RTL %s", map[bool]string{true: "enabled", false: "disabled"}[cfg.ForceRTL]), nil
		})
	}
	if s.rtlFsBtn.Clicked(gtx) {
		sizes := []string{"14", "15", "16", "17", "18"}
		next := (slices.Index(sizes, s.rtlCfg.FS) + 1) % len(sizes)
		s.rtlCfg.FS = sizes[next]
		cfg := s.rtlCfg
		s.runAsync("Updating RTL font size", func() (string, error) {
			if err := writeRtlConfigFile(cfg); err != nil {
				return "", err
			}
			return "RTL Font Size set to " + cfg.FS + "px", nil
		})
	}
	if s.rtlLhBtn.Clicked(gtx) {
		lhs := []string{"1.5", "1.6", "1.75", "1.9"}
		next := (slices.Index(lhs, s.rtlCfg.LH) + 1) % len(lhs)
		s.rtlCfg.LH = lhs[next]
		cfg := s.rtlCfg
		s.runAsync("Updating RTL line height", func() (string, error) {
			if err := writeRtlConfigFile(cfg); err != nil {
				return "", err
			}
			return "RTL Line Height set to " + cfg.LH, nil
		})
	}
	if s.rtlSaveBtn.Clicked(gtx) {
		s.rtlCfg.FaFont = strings.TrimSpace(s.rtlFaIn.Text())
		s.rtlCfg.EnFont = strings.TrimSpace(s.rtlEnIn.Text())
		s.rtlCfg.CodeFont = strings.TrimSpace(s.rtlCodeIn.Text())
		cfg := s.rtlCfg
		s.runAsync("Saving RTL & Reading config", func() (string, error) {
			if err := writeRtlConfigFile(cfg); err != nil {
				return "", err
			}
			return "Saved RTL & Reading settings to rtl_config.json", nil
		})
	}

	// Backups, Export/Import, Data Cleanup, Uninstall & Icons
	for i := range s.backupCatBtns {
		if s.backupCatBtns[i].Clicked(gtx) {
			s.selectedBackupIdx = i
		}
	}
	if s.backupCreateBtn.Clicked(gtx) {
		cat := "all"
		if s.selectedBackupIdx >= 0 && s.selectedBackupIdx < len(s.backupManifest) {
			cat = s.backupManifest[s.selectedBackupIdx].ID
		}
		lbl := strings.TrimSpace(s.backupLabelIn.Text())
		s.runAsync("Creating "+cat+" backup", func() (string, error) {
			e, err := backups.Create(cat, lbl)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Backup created: %s (%d KB)", e.Name, e.Size/1024), nil
		})
	}
	if s.backupRefreshBtn.Clicked(gtx) {
		s.runAsync("Refreshing backup archives", func() (string, error) {
			list, err := backups.List()
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Found %d backup archive(s)", len(list)), nil
		})
	}
	for _, br := range s.backupRows {
		row := br
		if row.restore.Clicked(gtx) {
			if !s.armOrConsumeConfirm("restore:"+row.entry.Path, "Click Restore again within 4s to confirm restoring "+row.entry.Name) {
				break
			}
			s.runAsync("Restoring backup "+row.entry.Name, func() (string, error) {
				n, err := backups.Restore(row.entry.Path)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("Restored %d file(s) from %s", n, row.entry.Name), nil
			})
		}
	}
	expKinds := [3]string{"history", "suite", "all"}
	for i := range s.exportBtns {
		if s.exportBtns[i].Clicked(gtx) {
			k := expKinds[i]
			s.runAsync("Exporting "+k+" bundle", func() (string, error) {
				e, err := backups.Create(k, "export")
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("Exported %s -> %s", k, e.Path), nil
			})
		}
	}
	if s.importArchiveBtn.Clicked(gtx) {
		p := strings.TrimSpace(s.importPathIn.Text())
		if p == "" {
			s.setToast("warning", "Enter an archive path (.tar.gz) first", "", false)
		} else if s.armOrConsumeConfirm("import:"+p, "Click Import Archive again within 4s to overwrite current files") {
			s.runAsync("Importing archive "+filepath.Base(p), func() (string, error) {
				n, err := backups.Restore(p)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("Imported %d file(s) from %s", n, p), nil
			})
		}
	}
	if s.cleanCacheBtn.Clicked(gtx) {
		s.runAsync("Cleaning cached downloads", func() (string, error) {
			n, err := backups.CleanCache()
			return fmt.Sprintf("Removed %d cached archive(s)", n), err
		})
	}
	cleanScopes := [3]string{"app", "ide", "history"}
	for i := range s.cleanDataBtns {
		if s.cleanDataBtns[i].Clicked(gtx) {
			sc := cleanScopes[i]
			if !s.armOrConsumeConfirm("clean:"+sc, "Click again within 4s to confirm cleaning "+strings.ToUpper(sc)+" data") {
				break
			}
			s.runAsync("Cleaning "+sc+" cache/data", func() (string, error) {
				n, err := backups.CleanData(sc)
				return fmt.Sprintf("Cleaned %d directory target(s) for %s", n, sc), err
			})
		}
	}
	if s.uninstallBtns[0].Clicked(gtx) {
		if s.armOrConsumeConfirm("unpatch:app", "Click again within 4s to confirm unpatching App & removing shortcuts") {
			s.runAsyncKey("unpatch:app", "Unpatching & removing App shortcuts (keeping data)", func() (string, error) {
				appDir, _, appOv, ideOv := s.getInstallDirs()
				if _, err := shortcut.Apply(shortcut.Options{Desktop: true, Menu: true, Remove: true, AppDir: appOv, IDEDir: ideOv}); err != nil {
					return "", err
				}
				if strings.TrimSpace(appDir) != "" {
					if err := patcher.UnpatchApp(appDir); err != nil {
						return "", err
					}
					s.setTargetRestartPendingIfRunning("app", "App restored to original — restart Antigravity App to load changes.")
				}
				return "Restored unpatched App & removed shortcuts (user data kept)", nil
			})
		}
	}
	if s.migrateChatsBtn.Clicked(gtx) {
		s.runAsync("Migrating legacy chats (v2.5.5 -> v2.6.0)", func() (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			return migrateLegacyChats(ctx)
		})
	}
	if s.iconAcc1CycleBtn.Clicked(gtx) {
		if s.iconAcc1Theme == "black" {
			s.iconAcc1Theme = "white"
		} else {
			s.iconAcc1Theme = "black"
		}
	}
	if s.iconAcc2CycleBtn.Clicked(gtx) {
		if s.iconAcc2Theme == "black" {
			s.iconAcc2Theme = "white"
		} else {
			s.iconAcc2Theme = "black"
		}
	}
	if s.iconIdeCycleBtn.Clicked(gtx) {
		if s.iconIdeTheme == "white" {
			s.iconIdeTheme = "black"
		} else {
			s.iconIdeTheme = "white"
		}
	}
	if s.iconApplyBtn.Clicked(gtx) {
		a1, a2, id := s.iconAcc1Theme, s.iconAcc2Theme, s.iconIdeTheme
		s.runAsync("Applying Desktop Icon Themes", func() (string, error) {
			if err := saveIconThemesFile(a1, a2, id); err != nil {
				return "", err
			}
			_, _, appOv, ideOv := s.getInstallDirs()
			created, err := shortcut.Apply(shortcut.Options{Desktop: true, Menu: true, TurboExe: preferredShortcutTurboExe(), AppDir: appOv, IDEDir: ideOv})
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Saved & applied icons (%s/%s/%s) across %d shortcut(s)", a1, a2, id, len(created)), nil
		})
	}

	// Network, Benchmarks, Usage & Services
	modes := [6]string{"auto", "direct", "dns", "hosts", "http", "socks5"}
	for i := range s.proxyModeBtns {
		if s.proxyModeBtns[i].Clicked(gtx) {
			m := modes[i]
			if m == "dns" || m == "hosts" {
				s.dnsPanelOpen = m == "dns"
				s.hostsPanelOpen = m == "hosts"
				s.invalidate()
				continue
			}
			s.dnsPanelOpen, s.hostsPanelOpen = false, false
			rawU := strings.TrimSpace(s.proxyURLIn.Text())
			if (m == "http" || m == "socks5") && rawU == "" {
				s.setToast("warning", "Enter a "+strings.ToUpper(m)+" proxy URL first before enabling "+strings.ToUpper(m)+" mode", "", false)
				continue
			}
			s.runAsyncKey("proxy:mode:"+m, "Setting proxy mode "+strings.ToUpper(m), func() (string, error) {
				if err := writeProxyConfigFile(m, rawU); err != nil {
					return "", err
				}
				return "Proxy mode set to " + strings.ToUpper(m), nil
			})
		}
	}
	s.handleDNSNetworkEvents(gtx)
	s.handleHostsNetworkEvents(gtx)
	if s.proxySaveBtn.Clicked(gtx) {
		rawU := strings.TrimSpace(s.proxyURLIn.Text())
		m := s.proxyCfg.Mode
		if rawU == "" {
			if m == "http" || m == "socks5" {
				m = "auto"
			}
		} else if strings.HasPrefix(strings.ToLower(rawU), "socks") {
			m = "socks5"
		} else if m == "direct" || m == "auto" || m == "tun" {
			m = "http"
		}
		s.runAsyncKey("proxy:save", "Saving proxy URL", func() (string, error) {
			if err := writeProxyConfigFile(m, rawU); err != nil {
				return "", err
			}
			if rawU == "" {
				return "Cleared proxy URL (mode: " + strings.ToUpper(m) + ")", nil
			}
			return "Saved proxy URL: " + netprobe.RedactProxyURL(rawU), nil
		})
	}
	if s.netScanBtn.Clicked(gtx) {
		s.runAsyncKey("net:scan", "Scanning proxy ports & TUN interfaces", func() (string, error) {
			netprobe.ResetCache()
			rep := netprobe.Discover()
			if rep.TunActive {
				return fmt.Sprintf("TUN active (%s), %d local candidate(s)", strings.Join(rep.TunNames, ", "), len(rep.Candidates)), nil
			}
			return fmt.Sprintf("No TUN, found %d local proxy candidate(s)", len(rep.Candidates)), nil
		})
	}
	if s.benchGoBtn.Clicked(gtx) {
		s.runAsyncKey("bench:go", "Running Pure-Go latency benchmark", func() (string, error) {
			return runGoNetworkBenchmark(s.getProxyURL())
		})
	}
	if s.benchFullBtn.Clicked(gtx) {
		s.runAsyncKey("bench:full", "Running Full Suite AI Benchmark", func() (string, error) {
			return runFullBenchmarkGo(s.getProxyURL())
		})
	}
	if s.usageBtn.Clicked(gtx) {
		s.runAsyncKey("net:usage", "Loading Token Usage & Cost Report", func() (string, error) {
			rep := readUsageReportGo()
			s.mu.Lock()
			s.cliOutput = rep
			s.mu.Unlock()
			return "Loaded Token Usage report (see output below)", nil
		})
	}
	if s.restartSvcBtn.Clicked(gtx) {
		s.runAsyncKey("svc:restart", "Restarting Systemd & X11 Daemons", func() (string, error) {
			_, _, appOv, ideOv := s.getInstallDirs()
			return restartServicesGo(appOv, ideOv)
		})
	}

	// Errors & Traffic (handled cleanly in events_errors.go)
	s.handleErrorTabEvents(gtx)
}

func (s *AppState) handleDynamicWidgetEvents(gtx layout.Context) {
	s.mu.Lock()
	for _, cs := range s.patchToggles {
		if cs.updateBtn.Clicked(gtx) {
			tgt, pid := cs.target, cs.patchID
			s.mu.Unlock()
			s.UpdateSinglePatch(tgt, pid)
			s.mu.Lock()
			break
		}
		if cs.toggle.Update(gtx) {
			tgt, pid, val := cs.target, cs.patchID, cs.toggle.Value
			s.mu.Unlock()
			s.requestPatchToggle(tgt, pid, val)
			s.mu.Lock()
			break
		}
	}
	for _, rb := range s.appRelBtns {
		if rb.btn.Clicked(gtx) {
			ver := rb.rel.Version
			s.mu.Unlock()
			if s.armOrConsumeConfirm("install-rel:app:"+ver, "Click again within 4s to confirm installing App v"+ver) {
				s.InstallTargetVersion("app", ver, false)
			}
			s.mu.Lock()
			break
		}
	}
	for _, rb := range s.ideRelBtns {
		if rb.btn.Clicked(gtx) {
			ver := rb.rel.Version
			s.mu.Unlock()
			if s.armOrConsumeConfirm("install-rel:ide:"+ver, "Click again within 4s to confirm installing IDE v"+ver) {
				s.InstallTargetVersion("ide", ver, false)
			}
			s.mu.Lock()
			break
		}
	}
	for _, cb := range s.candBtns {
		if cb.btn.Clicked(gtx) {
			u := cb.cand.URL
			s.proxyURLIn.SetText(u)
			m := "http"
			if strings.HasPrefix(strings.ToLower(u), "socks") {
				m = "socks5"
			}
			s.mu.Unlock()
			redacted := netprobe.RedactProxyURL(u)
			s.runAsync("Selecting proxy "+redacted, func() (string, error) {
				if err := writeProxyConfigFile(m, u); err != nil {
					return "", err
				}
				return "Selected proxy " + redacted, nil
			})
			s.mu.Lock()
			break
		}
	}
	s.mu.Unlock()
}

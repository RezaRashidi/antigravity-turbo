package gui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/installer"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/proc"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
)

// runAsync runs a background job while allowing rapid same-label config saves to coalesce into a single trailing run.
func (s *AppState) runAsync(label string, fn func() (string, error)) {
	s.runAsyncImpl("", label, fn, true)
}

// runAsyncKey runs a keyed action job and rejects duplicate re-clicks while the exact same action key is already executing.
func (s *AppState) runAsyncKey(key, label string, fn func() (string, error)) {
	s.runAsyncImpl(key, label, fn, false)
}

func (s *AppState) runAsyncImpl(key, label string, fn func() (string, error), allowTrailingCoalesce bool) {
	if fn == nil {
		return
	}
	effKey := key
	if effKey == "" {
		effKey = label
	}
	s.mu.Lock()
	if s.jobRunning {
		if !allowTrailingCoalesce && key != "" && (s.activeJobKey == key || s.activeJobLabel == label) {
			s.toastKind = "info"
			s.jobBanner = s.activeJobLabel + "..."
			s.toastExpires = time.Time{}
			s.publishSnapshotLocked()
			s.mu.Unlock()
			s.invalidate()
			return
		}
		for i := range s.jobQueue {
			if s.jobQueue[i].key == effKey || s.jobQueue[i].label == label {
				s.jobQueue[i].fn = fn
				s.toastKind = "info"
				s.jobBanner = fmt.Sprintf("%s... (%d queued)", s.activeJobLabel, len(s.jobQueue))
				s.toastExpires = time.Time{}
				s.publishSnapshotLocked()
				s.mu.Unlock()
				s.invalidate()
				return
			}
		}
		s.jobQueue = append(s.jobQueue, asyncJob{key: effKey, label: label, fn: fn})
		s.toastKind = "info"
		s.jobBanner = fmt.Sprintf("%s... (+%d queued: %s)", s.activeJobLabel, len(s.jobQueue), label)
		s.toastExpires = time.Time{}
		s.publishSnapshotLocked()
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.jobRunning = true
	s.activeJobKey = effKey
	s.activeJobLabel = label
	s.toastKind = "info"
	s.jobBanner = label + "..."
	s.jobErr = ""
	s.toastShownAt = time.Now()
	s.toastDuration = 0
	s.toastExpires = time.Time{}
	s.publishSnapshotLocked()
	s.mu.Unlock()
	s.invalidate()

	go func(curKey, curLabel string, curFn func() (string, error)) {
		var completed []string
		var errs []string
		for {
			out, err := curFn()
			s.RefreshSync()
			s.mu.Lock()
			if err != nil {
				errs = append(errs, summarizeToastText(err.Error()))
			} else if out == asyncToastHandled {
				// Toast and cliOutput were already updated on the UI thread via postUI.
			} else if out != "" {
				s.cliOutput = out
				completed = append(completed, summarizeToastText(out))
			}
			if len(s.jobQueue) > 0 {
				next := s.jobQueue[0]
				s.jobQueue = s.jobQueue[1:]
				curKey = next.key
				curLabel = next.label
				curFn = next.fn
				s.activeJobKey = curKey
				s.activeJobLabel = curLabel
				s.toastKind = "info"
				if len(s.jobQueue) > 0 {
					s.jobBanner = fmt.Sprintf("%s... (%d more queued)", curLabel, len(s.jobQueue))
				} else {
					s.jobBanner = curLabel + "..."
				}
				s.jobErr = ""
				s.toastExpires = time.Time{}
				s.publishSnapshotLocked()
				s.mu.Unlock()
				s.invalidate()
				continue
			}
			s.jobRunning = false
			s.activeJobKey = ""
			s.activeJobLabel = ""
			now := time.Now()
			if len(errs) > 0 {
				s.toastKind = "error"
				msg := strings.Join(errs, " | ")
				if len(completed) > 0 {
					msg = fmt.Sprintf("%s (also done: %s)", msg, strings.Join(completed, ", "))
				}
				s.jobErr = summarizeToastText(msg)
				s.jobBanner = ""
				s.toastShownAt = now
				s.toastDuration = 9 * time.Second
				s.toastExpires = now.Add(s.toastDuration)
			} else if out != asyncToastHandled || len(completed) > 0 {
				s.toastKind = "success"
				if len(completed) > 1 {
					s.jobBanner = summarizeToastText(strings.Join(completed, " | "))
				} else if len(completed) == 1 {
					s.jobBanner = completed[0]
				} else {
					s.jobBanner = ""
				}
				s.jobErr = ""
				if s.jobBanner != "" {
					s.toastShownAt = now
					s.toastDuration = 4500 * time.Millisecond
					s.toastExpires = now.Add(s.toastDuration)
				}
			}
			s.publishSnapshotLocked()
			s.mu.Unlock()
			s.invalidate()
			return
		}
	}(effKey, label, fn)
}

func mergeReleaseButtons(prev []*releaseBtn, rels []installer.Release) []*releaseBtn {
	byVer := make(map[string]*releaseBtn, len(prev))
	for _, b := range prev {
		byVer[b.rel.Version] = b
	}
	next := make([]*releaseBtn, 0, len(rels))
	for _, r := range rels {
		if ex := byVer[r.Version]; ex != nil {
			ex.rel = r
			next = append(next, ex)
		} else {
			next = append(next, &releaseBtn{rel: r})
		}
	}
	return next
}

func (s *AppState) setGuiUpdateProgress(active bool, pct int, stage string) {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	s.mu.Lock()
	s.guiUpdating = active
	s.guiUpdatePct = pct
	s.guiUpdateStage = stage
	if active && stage != "" {
		s.jobBanner = fmt.Sprintf("[%d%%] %s", pct, stage)
	}
	s.mu.Unlock()
	s.invalidate()
}

// UpdateAndRestartGUI updates the antigravity-turbo binary + repo and relaunches the new GUI window cleanly.
func (s *AppState) UpdateAndRestartGUI() {
	s.mu.Lock()
	if s.guiUpdating {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.runAsyncKey("gui:update", "Updating & restarting Antigravity Turbo GUI", func() (string, error) {
		s.setGuiUpdateProgress(true, 2, "Preparing GUI update...")
		defer s.setGuiUpdateProgress(false, 0, "")
		// Resolve the real binary path BEFORE overwriting on disk so Linux does not append " (deleted)".
		launchExe := updater.ResolveExecutablePath()
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		res, err := updater.ApplySelfWithProgress(ctx, func(pct int, stage string) {
			s.setGuiUpdateProgress(true, pct, stage)
		})
		if err != nil {
			return "", err
		}
		if launchExe == "" || strings.HasSuffix(launchExe, " (deleted)") {
			launchExe = updater.ResolveExecutablePath()
		}
		if launchExe != "" && os.Getenv("ANTIGRAVITY_TEST") != "1" {
			s.setGuiUpdateProgress(true, 100, "Relaunching updated Antigravity Turbo GUI...")
			_ = os.Setenv("ANTIGRAVITY_RELAUNCHED", "1")
			// Release single-instance lock BEFORE spawning replacement so the updated GUI never exits as duplicate.
			s.mu.Lock()
			rel := s.releaseSingleInstance
			s.releaseSingleInstance = nil
			s.mu.Unlock()
			if rel != nil {
				rel()
			}
			if sErr := proc.Relaunch(0, launchExe, []string{"gui"}); sErr == nil {
				go func() {
					time.Sleep(250 * time.Millisecond)
					os.Exit(0)
				}()
			} else {
				if newRel, ok := acquireSingleInstanceLock(); ok {
					s.mu.Lock()
					s.releaseSingleInstance = newRel
					s.mu.Unlock()
				}
				return "", fmt.Errorf("updated v%s -> v%s, but relaunch failed (%s): %w", res.CurrentVersion, res.LatestVersion, launchExe, sErr)
			}
		}
		return fmt.Sprintf("Updated GUI binary v%s -> v%s", res.CurrentVersion, res.LatestVersion), nil
	})
}

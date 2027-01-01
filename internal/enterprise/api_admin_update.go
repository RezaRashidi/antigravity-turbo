package enterprise

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

func (h *Hub) mountUpdateAndNetLabRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/enterprise/api/admin/update", h.handleAdminUpdateStatus)
	mux.HandleFunc("/enterprise/api/admin/update/apply", h.handleAdminUpdateApply)
	mux.HandleFunc("/enterprise/api/admin/update/restart", h.handleAdminUpdateRestart)
	mux.HandleFunc("/enterprise/api/admin/netlab/state", h.handleAdminNetLabState)
	mux.HandleFunc("/enterprise/api/admin/netlab/run", h.handleAdminNetLabRun)
	mux.HandleFunc("/enterprise/api/admin/netlab/cancel", h.handleAdminNetLabCancel)
	mux.HandleFunc("/enterprise/api/admin/netlab/tuning", h.handleAdminNetLabTuning)
}

func (h *Hub) handleAdminUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	exePath := enterpriseExecutablePath()
	writable, writableReason := updater.IsExecutableWritable(exePath)
	activeStreams := 0
	if h.quota != nil {
		activeStreams, _, _, _ = h.quota.ActiveStreamsSnapshot()
	}
	status := h.readUpdateStatus()

	resp := map[string]any{
		"ok":                    true,
		"current_version":       version.Current(),
		"os":                    runtime.GOOS,
		"arch":                  runtime.GOARCH,
		"pid":                   os.Getpid(),
		"binary_path":           exePath,
		"writable":              writable,
		"writable_reason":       writableReason,
		"zero_downtime_capable": h.ZeroDowntimeCapable(),
		"draining":              h.IsDraining(),
		"active_streams":        activeStreams,
		"cli_command":           "sudo antigravity-turbo enterprise update && sudo systemctl reload antigravity-enterprise",
		"status":                status,
	}

	if r.URL.Query().Get("status") == "1" {
		h.updateMu.Lock()
		c := h.updateCheckCache
		h.updateMu.Unlock()
		if c != nil {
			resp["latest_version"] = c.result.LatestVersion
			resp["update_available"] = c.result.UpdateAvailable
			resp["release_available"] = c.result.ReleaseAvailable
			resp["release_url"] = c.result.ReleaseURL
			resp["asset_name"] = c.result.AssetName
		} else {
			resp["latest_version"] = version.Current()
			resp["update_available"] = false
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	force := r.URL.Query().Get("force") == "1"
	chk := h.cachedUpdateCheck(r.Context(), force)
	resp["latest_version"] = chk.LatestVersion
	resp["update_available"] = chk.UpdateAvailable
	resp["release_available"] = chk.ReleaseAvailable
	resp["release_url"] = chk.ReleaseURL
	resp["asset_name"] = chk.AssetName
	resp["check_reason"] = chk.Reason
	if chk.Error != "" {
		resp["check_error"] = redact.Text(chk.Error)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Hub) handleAdminUpdateApply(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		Force           bool   `json:"force"`
		Restart         *bool  `json:"restart"`
		DrainTimeoutSec int    `json:"drain_timeout_sec"`
		StepUpPassword  string `json:"step_up_password"`
		StepUpTOTP      string `json:"step_up_totp"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	cfg := h.GetConfig()
	if !h.verifyStepUpReauth(r, clientIP, cfg, in.StepUpPassword, in.StepUpTOTP) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": ErrStepUpRequired.Error()})
		return
	}
	restart := true
	if in.Restart != nil {
		restart = *in.Restart
	}
	drainSec := clampDrainTimeoutSec(in.DrainTimeoutSec)

	exePath := enterpriseExecutablePath()
	isTest := os.Getenv("ANTIGRAVITY_TEST") == "1"
	if !isTest {
		if writable, reason := updater.IsExecutableWritable(exePath); !writable {
			writeJSON(w, http.StatusForbidden, map[string]any{
				"ok":          false,
				"error":       "binary_read_only: " + reason,
				"cli_command": "sudo antigravity-turbo enterprise update && sudo systemctl reload antigravity-enterprise",
			})
			return
		}
	}

	h.updateMu.Lock()
	if h.updateRunning {
		h.updateMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok":     false,
			"error":  "update_already_in_progress",
			"status": h.readUpdateStatus(),
		})
		return
	}
	h.updateRunning = true
	h.updateMu.Unlock()

	_ = h.audit.Append(r.Context(), sess.Username, "server_update_started", version.Current(), clientIP, map[string]any{
		"force":             in.Force,
		"restart":           restart,
		"drain_timeout_sec": drainSec,
		"zero_downtime":     h.ZeroDowntimeCapable(),
	})
	h.hubLog.Info("system", "enterprise server update initiated", map[string]any{"actor": sess.Username, "force": in.Force, "restart": restart})

	if isTest {
		h.updateMu.Lock()
		h.updateRunning = false
		h.updateMu.Unlock()
		h.writeUpdateStatus(map[string]any{
			"updating":        false,
			"stage":           "done",
			"progress":        100,
			"current_version": version.Current(),
			"target_version":  version.Current(),
			"zero_downtime":   h.ZeroDowntimeCapable(),
			"message":         "Dry-run update completed",
			"error":           "",
		})
		writeJSON(w, http.StatusAccepted, map[string]any{
			"ok":            true,
			"dry_test":      true,
			"started":       true,
			"zero_downtime": h.ZeroDowntimeCapable(),
			"status":        h.readUpdateStatus(),
		})
		return
	}

	h.writeUpdateStatus(map[string]any{
		"updating":        true,
		"stage":           "checking",
		"progress":        5,
		"current_version": version.Current(),
		"zero_downtime":   h.ZeroDowntimeCapable(),
		"message":         "Checking latest verified GitHub Release...",
		"error":           "",
	})

	go h.runAsyncEnterpriseUpdate(sess.Username, clientIP, exePath, in.Force, restart, time.Duration(drainSec)*time.Second)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":            true,
		"started":       true,
		"zero_downtime": h.ZeroDowntimeCapable(),
		"status":        h.readUpdateStatus(),
	})
}

func (h *Hub) runAsyncEnterpriseUpdate(actor, clientIP, exePath string, force, restart bool, drainTimeout time.Duration) {
	defer func() {
		h.updateMu.Lock()
		h.updateRunning = false
		h.updateCheckCache = nil
		h.updateMu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	failUpdate := func(stage string, rolledBack bool, err error) {
		msg := redact.Text(err.Error())
		h.writeUpdateStatus(map[string]any{
			"updating":        false,
			"stage":           "error",
			"progress":        0,
			"current_version": version.Current(),
			"rolled_back":     rolledBack,
			"zero_downtime":   h.ZeroDowntimeCapable(),
			"error":           msg,
			"message":         "",
		})
		action := "server_update_failed"
		if rolledBack {
			action = "server_update_rollback"
		}
		_ = h.audit.Append(context.Background(), actor, action, stage, clientIP, map[string]any{"error": msg, "rolled_back": rolledBack})
		h.hubLog.Error("system", "enterprise server update failed", map[string]any{"stage": stage, "rolled_back": rolledBack, "error": msg})
	}

	opts := h.BuildUpdaterOptions(ctx)
	stagedFile, err := os.CreateTemp(filepath.Dir(exePath), ".antigravity-turbo-staged-*")
	if err != nil {
		failUpdate("stage_prepare", false, err)
		return
	}
	stagedPath := stagedFile.Name()
	_ = stagedFile.Close()
	defer os.Remove(stagedPath)

	res, err := updater.DownloadVerifiedReleaseBinary(ctx, opts, stagedPath, force, func(pct int, msg string) {
		scaled := 8 + (pct * 70 / 100)
		stage := "downloading"
		if strings.Contains(strings.ToLower(msg), "check") {
			stage = "checking"
		}
		h.writeUpdateStatus(map[string]any{
			"updating":        true,
			"stage":           stage,
			"progress":        scaled,
			"current_version": version.Current(),
			"zero_downtime":   h.ZeroDowntimeCapable(),
			"message":         msg,
			"error":           "",
		})
	})
	if err != nil {
		failUpdate("download_verify", false, err)
		return
	}
	if res != nil && !res.UpdateAvailable && !force {
		h.writeUpdateStatus(map[string]any{
			"updating":        false,
			"stage":           "up_to_date",
			"progress":        100,
			"current_version": version.Current(),
			"target_version":  res.LatestVersion,
			"zero_downtime":   h.ZeroDowntimeCapable(),
			"message":         fmt.Sprintf("Already up to date (v%s)", version.Current()),
			"error":           "",
		})
		return
	}

	targetVer := version.Current()
	if res != nil && strings.TrimSpace(res.LatestVersion) != "" {
		targetVer = res.LatestVersion
	}

	h.writeUpdateStatus(map[string]any{
		"updating":        true,
		"stage":           "smoke_testing",
		"progress":        82,
		"current_version": version.Current(),
		"target_version":  targetVer,
		"zero_downtime":   h.ZeroDowntimeCapable(),
		"message":         fmt.Sprintf("Running pre-swap smoke test on v%s...", targetVer),
		"error":           "",
	})
	if _, err := updater.SmokeTestBinary(ctx, stagedPath); err != nil {
		failUpdate("smoke_test", false, err)
		return
	}

	h.writeUpdateStatus(map[string]any{
		"updating":        true,
		"stage":           "installing",
		"progress":        88,
		"current_version": version.Current(),
		"target_version":  targetVer,
		"zero_downtime":   h.ZeroDowntimeCapable(),
		"message":         fmt.Sprintf("Atomically installing v%s (with rollback backup)...", targetVer),
		"error":           "",
	})
	backupPath := exePath + ".prev"
	if err := updater.SwapExecutableWithBackup(stagedPath, exePath, backupPath); err != nil {
		failUpdate("atomic_swap", false, err)
		return
	}

	h.reloadMu.RLock()
	reloadFn := h.reloadFn
	zdCap := h.zeroDowntimeOK
	h.reloadMu.RUnlock()

	if !restart || reloadFn == nil {
		_ = os.Remove(backupPath)
		h.writeUpdateStatus(map[string]any{
			"updating":        false,
			"stage":           "done",
			"progress":        100,
			"current_version": version.Current(),
			"target_version":  targetVer,
			"zero_downtime":   zdCap,
			"message":         fmt.Sprintf("Installed v%s on disk — trigger reload/restart to activate.", targetVer),
			"error":           "",
		})
		_ = h.audit.Append(context.Background(), actor, "server_update_completed", targetVer, clientIP, map[string]any{"reloaded": false})
		return
	}

	h.writeUpdateStatus(map[string]any{
		"updating":        true,
		"stage":           "reloading",
		"progress":        94,
		"current_version": version.Current(),
		"target_version":  targetVer,
		"previous_pid":    os.Getpid(),
		"zero_downtime":   zdCap,
		"message":         fmt.Sprintf("Spawning v%s worker on live socket (zero-downtime handoff)...", targetVer),
		"error":           "",
	})

	relRes, err := reloadFn(drainTimeout, backupPath)
	if err != nil {
		failUpdate("zero_downtime_reload", true, err)
		return
	}
	_ = h.audit.Append(context.Background(), actor, "server_update_completed", targetVer, clientIP, map[string]any{
		"reloaded": true,
		"new_pid":  relRes.NewPID,
		"method":   relRes.Method,
	})
	h.hubLog.Info("system", "enterprise server zero-downtime update handed off", map[string]any{
		"target_version": targetVer,
		"new_pid":        relRes.NewPID,
		"method":         relRes.Method,
	})
}

func (h *Hub) handleAdminUpdateRestart(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		DrainTimeoutSec int    `json:"drain_timeout_sec"`
		StepUpPassword  string `json:"step_up_password"`
		StepUpTOTP      string `json:"step_up_totp"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	cfg := h.GetConfig()
	if !h.verifyStepUpReauth(r, clientIP, cfg, in.StepUpPassword, in.StepUpTOTP) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": ErrStepUpRequired.Error()})
		return
	}
	drainSec := clampDrainTimeoutSec(in.DrainTimeoutSec)

	h.reloadMu.RLock()
	reloadFn := h.reloadFn
	zdCap := h.zeroDowntimeOK
	h.reloadMu.RUnlock()

	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		_ = h.audit.Append(r.Context(), sess.Username, "server_restarted", version.Current(), clientIP, map[string]any{"dry_test": true, "drain_timeout_sec": drainSec})
		writeJSON(w, http.StatusAccepted, map[string]any{
			"ok":                true,
			"dry_test":          true,
			"reloading":         true,
			"zero_downtime":     zdCap,
			"drain_timeout_sec": drainSec,
		})
		return
	}
	if reloadFn == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "supervisor_not_active: start server via `antigravity-turbo enterprise serve` for zero-downtime reload"})
		return
	}

	_ = h.audit.Append(r.Context(), sess.Username, "server_restarted", version.Current(), clientIP, map[string]any{"drain_timeout_sec": drainSec, "zero_downtime": zdCap})
	h.hubLog.Info("system", "enterprise zero-downtime reload initiated by admin", map[string]any{"actor": sess.Username, "drain_timeout_sec": drainSec})
	h.writeUpdateStatus(map[string]any{
		"updating":        true,
		"stage":           "reloading",
		"progress":        90,
		"current_version": version.Current(),
		"previous_pid":    os.Getpid(),
		"zero_downtime":   zdCap,
		"message":         "Performing zero-downtime worker reload (draining active streams)...",
		"error":           "",
	})

	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":                true,
		"reloading":         true,
		"zero_downtime":     zdCap,
		"drain_timeout_sec": drainSec,
	})
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}

	go func() {
		time.Sleep(150 * time.Millisecond)
		if _, err := reloadFn(time.Duration(drainSec)*time.Second, ""); err != nil {
			h.writeUpdateStatus(map[string]any{
				"updating":        false,
				"stage":           "error",
				"progress":        0,
				"current_version": version.Current(),
				"zero_downtime":   zdCap,
				"error":           redact.Text(err.Error()),
			})
		}
	}()
}

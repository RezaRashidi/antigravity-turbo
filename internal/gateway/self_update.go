package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dlog"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/errlog"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/serverctl"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

const selfUpdateCheckTTL = 5 * time.Minute

type selfCheckCacheEntry struct {
	fetchedAt time.Time
	data      map[string]any
	err       error
}

func selfUpdateStatusPath() string {
	return filepath.Join(paths.CacheDir(), "self_update_status.json")
}

func writeSelfUpdateStatus(v map[string]any) {
	if v == nil {
		return
	}
	if _, ok := v["updatedAt"]; !ok {
		v["updatedAt"] = time.Now().UTC().Format(time.RFC3339)
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	p := selfUpdateStatusPath()
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = safefs.WriteFileAtomic(p, append(raw, '\n'), 0o600)
}

func (d *DaemonServer) readSelfUpdateStatus() map[string]any {
	out := map[string]any{
		"updating": false,
		"stage":    "idle",
		"progress": 0,
	}
	raw, err := os.ReadFile(selfUpdateStatusPath())
	if err == nil {
		var parsed map[string]any
		if json.Unmarshal(raw, &parsed) == nil && parsed != nil {
			out = parsed
		}
	}
	d.selfUpdateMu.Lock()
	running := d.selfUpdateRunning
	d.selfUpdateMu.Unlock()
	if upd, _ := out["updating"].(bool); upd && !running {
		if ts, ok := out["updatedAt"].(string); ok {
			if parsedTS, pErr := time.Parse(time.RFC3339, ts); pErr == nil && time.Since(parsedTS) > 15*time.Minute {
				out["updating"] = false
				out["stage"] = "idle"
			}
		}
	}
	return out
}

func (d *DaemonServer) markBootedAfterRestart() {
	raw, err := os.ReadFile(selfUpdateStatusPath())
	if err != nil {
		return
	}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) != nil || parsed == nil {
		return
	}
	stage, _ := parsed["stage"].(string)
	restarting, _ := parsed["restarting"].(bool)
	if !strings.EqualFold(stage, "restarting") && !restarting {
		return
	}
	cur := version.Current()
	parsed["updating"] = false
	parsed["restarting"] = false
	parsed["restartScheduled"] = false
	parsed["stage"] = "done"
	parsed["progress"] = 100
	parsed["currentVersion"] = cur
	parsed["message"] = "Server restarted on v" + cur
	parsed["updatedAt"] = time.Now().UTC().Format(time.RFC3339)
	writeSelfUpdateStatus(parsed)
}

func (d *DaemonServer) cachedSelfCheck(ctx context.Context, force bool) (map[string]any, error) {
	d.selfUpdateMu.Lock()
	if !force && d.selfUpdateCache != nil && time.Since(d.selfUpdateCache.fetchedAt) < selfUpdateCheckTTL {
		c := d.selfUpdateCache
		d.selfUpdateMu.Unlock()
		return c.data, c.err
	}
	if d.selfCheckInFlight && d.selfCheckDone != nil {
		ch := d.selfCheckDone
		d.selfUpdateMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		d.selfUpdateMu.Lock()
		c := d.selfUpdateCache
		d.selfUpdateMu.Unlock()
		if c != nil {
			return c.data, c.err
		}
		return nil, context.Canceled
	}
	ch := make(chan struct{})
	d.selfCheckInFlight = true
	d.selfCheckDone = ch
	d.selfUpdateMu.Unlock()

	chkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	res, err := d.checkSelfUpdateWithMirror(chkCtx)
	cancel()

	var entry *selfCheckCacheEntry
	if err != nil {
		entry = &selfCheckCacheEntry{fetchedAt: time.Now(), err: err}
	} else {
		norm := normalizeSelfCheckPayload(res)
		norm["checkedAt"] = time.Now().UTC().Format(time.RFC3339)
		entry = &selfCheckCacheEntry{fetchedAt: time.Now(), data: norm}
	}
	d.selfUpdateMu.Lock()
	d.selfUpdateCache = entry
	d.selfCheckInFlight = false
	d.selfCheckDone = nil
	d.selfUpdateMu.Unlock()
	close(ch)
	return entry.data, entry.err
}

func (d *DaemonServer) refreshSelfCheckAsync() {
	d.selfUpdateMu.Lock()
	c := d.selfUpdateCache
	running := d.selfUpdateRunning
	inFlight := d.selfCheckInFlight
	d.selfUpdateMu.Unlock()
	if running || inFlight || (c != nil && time.Since(c.fetchedAt) < selfUpdateCheckTTL) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		_, _ = d.cachedSelfCheck(ctx, false)
	}()
}

func (d *DaemonServer) buildTurboSelfMeta(ctx context.Context, exe string, force bool) map[string]any {
	meta := map[string]any{
		"version":         version.Current(),
		"installed":       exe != "",
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"updateAvailable": false,
		"latestVersion":   version.Current(),
		"service":         serverctl.QueryServiceStatus(),
		"status":          d.readSelfUpdateStatus(),
	}
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return meta
	}
	if force {
		if chk, err := d.cachedSelfCheck(ctx, true); err == nil && chk != nil {
			mergeSelfCheckMeta(meta, chk)
		}
		return meta
	}
	d.selfUpdateMu.Lock()
	c := d.selfUpdateCache
	d.selfUpdateMu.Unlock()
	if c != nil && time.Since(c.fetchedAt) < selfUpdateCheckTTL {
		mergeSelfCheckMeta(meta, c.data)
		return meta
	}
	d.refreshSelfCheckAsync()
	return meta
}

func mergeSelfCheckMeta(dst, chk map[string]any) {
	for _, k := range []string{"updateAvailable", "releaseAvailable", "latestVersion", "repoVersion", "releaseUrl", "assetName", "downloadUrl", "sha256", "source", "reason", "error", "checkedAt"} {
		if v, ok := chk[k]; ok {
			dst[k] = v
		}
	}
}

func parseOptionalBool(m map[string]any, key string, defVal bool) bool {
	if raw, exists := m[key]; exists {
		if b, ok := raw.(bool); ok {
			return b
		}
	}
	return defVal
}

func (d *DaemonServer) handleTurboSelfUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if r.URL.Query().Get("status") == "1" {
			writeJSONDaemon(w, http.StatusOK, map[string]any{
				"ok":      true,
				"version": version.Current(),
				"service": serverctl.QueryServiceStatus(),
				"status":  d.readSelfUpdateStatus(),
			})
			return
		}
		force := r.URL.Query().Get("force") == "1"
		chk, err := d.cachedSelfCheck(r.Context(), force)
		if err != nil {
			writeJSONDaemon(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		out := map[string]any{
			"ok":      true,
			"check":   chk,
			"version": version.Current(),
			"service": serverctl.QueryServiceStatus(),
			"status":  d.readSelfUpdateStatus(),
		}
		for _, k := range []string{"updateAvailable", "latestVersion", "currentVersion", "repoVersion", "releaseUrl", "releaseAvailable"} {
			if v, exists := chk[k]; exists {
				out[k] = v
			}
		}
		writeJSONDaemon(w, http.StatusOK, out)
		return
	}

	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}

	var m map[string]any
	if r.Body != nil && r.ContentLength != 0 {
		decoded, ok := decodeBodyMap(w, r)
		if !ok {
			return
		}
		m = decoded
	}
	if m == nil {
		m = map[string]any{}
	}
	force, _ := boolField(m, "force")
	restart := parseOptionalBool(m, "restart", true)
	patchInstalled := parseOptionalBool(m, "patchInstalled", true)

	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok":               true,
			"dryTest":          true,
			"started":          true,
			"restartRequested": restart,
			"patchInstalled":   patchInstalled,
			"version":          version.Current(),
			"status":           d.readSelfUpdateStatus(),
		})
		return
	}

	d.selfUpdateMu.Lock()
	if d.selfUpdateRunning {
		d.selfUpdateMu.Unlock()
		writeJSONDaemon(w, http.StatusConflict, map[string]any{
			"ok":     false,
			"error":  "Self-update already in progress",
			"status": d.readSelfUpdateStatus(),
		})
		return
	}
	exe := d.admin().TurboExecutable()
	if exe == "" {
		d.selfUpdateMu.Unlock()
		writeJSONDaemon(w, http.StatusNotFound, map[string]any{"ok": false, "error": "antigravity-turbo executable not found"})
		return
	}
	d.selfUpdateRunning = true
	d.selfUpdateMu.Unlock()

	writeSelfUpdateStatus(map[string]any{
		"updating":       true,
		"stage":          "starting",
		"message":        "Starting Antigravity Turbo self-update...",
		"progress":       4,
		"currentVersion": version.Current(),
		"error":          "",
	})

	args := []string{
		"detached-self-update",
		fmtBoolFlag("patch-installed", patchInstalled),
		fmtBoolFlag("force", force),
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		d.selfUpdateMu.Lock()
		d.selfUpdateRunning = false
		d.selfUpdateMu.Unlock()
		writeSelfUpdateStatus(map[string]any{
			"updating":       false,
			"stage":          "error",
			"message":        "",
			"progress":       0,
			"currentVersion": version.Current(),
			"error":          err.Error(),
		})
		_, _ = errlog.Log(errlog.Record{
			Source:   "go_daemon",
			Category: "updater_error",
			Phase:    "updater",
			CorrID:   CorrelationIDFromContext(r.Context()),
			Path:     r.URL.Path,
			Error:    err.Error(),
		}, errlog.Options{})
		writeJSONDaemon(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	go d.waitSelfUpdateAndMaybeRestart(cmd, force, restart)
	writeJSONDaemon(w, http.StatusOK, map[string]any{
		"ok":               true,
		"started":          true,
		"restartRequested": restart,
		"patchInstalled":   patchInstalled,
		"version":          version.Current(),
		"status":           d.readSelfUpdateStatus(),
	})
}

func fmtBoolFlag(name string, v bool) string {
	if v {
		return "--" + name + "=true"
	}
	return "--" + name + "=false"
}

func (d *DaemonServer) waitSelfUpdateAndMaybeRestart(cmd *exec.Cmd, force, restart bool) {
	waitErr := cmd.Wait()
	st := d.readSelfUpdateStatus()

	d.selfUpdateMu.Lock()
	d.selfUpdateRunning = false
	d.selfUpdateCache = nil
	d.selfUpdateMu.Unlock()

	if waitErr != nil {
		dlog.Warnf("[self-update] worker exited with error: %v", waitErr)
		if errTxt, _ := st["error"].(string); errTxt == "" {
			st["updating"] = false
			st["stage"] = "error"
			st["error"] = waitErr.Error()
			st["updatedAt"] = time.Now().UTC().Format(time.RFC3339)
			writeSelfUpdateStatus(st)
		}
		return
	}

	stage, _ := st["stage"].(string)
	patchedApp, _ := st["patchedApp"].(bool)
	patchedIDE, _ := st["patchedIde"].(bool)
	shouldRestart := restart && stage != "error" && (stage == "done" || force || patchedApp || patchedIDE)
	if !shouldRestart {
		return
	}

	targetVer, _ := st["targetVersion"].(string)
	if strings.TrimSpace(targetVer) == "" {
		targetVer = version.Current()
	}
	writeSelfUpdateStatus(map[string]any{
		"updating":         false,
		"stage":            "restarting",
		"message":          "Updated to v" + targetVer + " — restarting server...",
		"progress":         98,
		"currentVersion":   version.Current(),
		"targetVersion":    targetVer,
		"patchedApp":       patchedApp,
		"patchedIde":       patchedIDE,
		"restarting":       true,
		"restartScheduled": true,
		"error":            "",
	})
	dlog.Infof("[self-update] triggering server restart for v%s", targetVer)
	time.Sleep(1200 * time.Millisecond)
	d.executeDaemonRestart()
}

func (d *DaemonServer) handleTurboDaemonRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	svc := serverctl.QueryServiceStatus()
	method := "exec"
	if svc.Supported && svc.Active {
		method = "systemd"
	} else if runtime.GOOS == "windows" {
		method = "spawn"
	}

	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok":         true,
			"dryTest":    true,
			"restarting": true,
			"method":     method,
			"service":    svc,
			"version":    version.Current(),
		})
		return
	}

	if !d.restartInFlight.CompareAndSwap(false, true) {
		writeJSONDaemon(w, http.StatusConflict, map[string]any{"ok": false, "error": "Server restart already in progress"})
		return
	}

	writeSelfUpdateStatus(map[string]any{
		"updating":         false,
		"stage":            "restarting",
		"message":          "Restarting Antigravity server...",
		"progress":         100,
		"currentVersion":   version.Current(),
		"restarting":       true,
		"restartScheduled": true,
		"restartMethod":    method,
		"error":            "",
	})
	dlog.Infof("[daemon-restart] restart requested via API (method=%s)", method)

	writeJSONDaemon(w, http.StatusOK, map[string]any{
		"ok":         true,
		"restarting": true,
		"method":     method,
		"service":    svc,
		"version":    version.Current(),
	})
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}

	go func() {
		time.Sleep(250 * time.Millisecond)
		d.executeDaemonRestart()
	}()
}

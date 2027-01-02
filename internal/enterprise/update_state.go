package enterprise

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

const entUpdateCheckTTL = 5 * time.Minute

type entUpdateCheckCache struct {
	fetchedAt time.Time
	result    updater.SelfCheckResult
}

func (h *Hub) updateStatusPath() string {
	dir := strings.TrimSpace(h.dataDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "enterprise_update_status.json")
}

func (h *Hub) writeUpdateStatus(v map[string]any) {
	p := h.updateStatusPath()
	if p == "" || v == nil {
		return
	}
	if _, ok := v["updated_at"]; !ok {
		v["updated_at"] = time.Now().UTC().Format(time.RFC3339)
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = safefs.WriteFileAtomic(p, append(raw, '\n'), 0o600)
}

func (h *Hub) readUpdateStatus() map[string]any {
	out := map[string]any{
		"updating":        false,
		"stage":           "idle",
		"progress":        0,
		"current_version": version.Current(),
		"pid":             os.Getpid(),
	}
	p := h.updateStatusPath()
	if p != "" {
		if raw, err := os.ReadFile(p); err == nil {
			var parsed map[string]any
			if json.Unmarshal(raw, &parsed) == nil && parsed != nil {
				out = parsed
			}
		}
	}
	h.updateMu.Lock()
	running := h.updateRunning
	h.updateMu.Unlock()
	if upd, _ := out["updating"].(bool); upd && !running {
		if ts, ok := out["updated_at"].(string); ok {
			if parsedTS, pErr := time.Parse(time.RFC3339, ts); pErr == nil && time.Since(parsedTS) > 15*time.Minute {
				out["updating"] = false
				out["stage"] = "idle"
			}
		}
	}
	return out
}

func (h *Hub) markUpdateBootComplete() {
	p := h.updateStatusPath()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) != nil || parsed == nil {
		return
	}
	stage, _ := parsed["stage"].(string)
	if !strings.EqualFold(stage, "reloading") && !strings.EqualFold(stage, "restarting") {
		return
	}
	cur := version.Current()
	parsed["updating"] = false
	parsed["stage"] = "done"
	parsed["progress"] = 100
	parsed["current_version"] = cur
	parsed["pid"] = os.Getpid()
	parsed["zero_downtime"] = h.ZeroDowntimeCapable()
	parsed["error"] = ""
	parsed["message"] = fmt.Sprintf("Zero-downtime switchover complete on v%s (PID %d)", cur, os.Getpid())
	parsed["updated_at"] = time.Now().UTC().Format(time.RFC3339)
	h.writeUpdateStatus(parsed)
}

// BuildUpdaterProxySummary returns a password-free summary of the proxy or custom DNS route used for self-updates.
func (h *Hub) BuildUpdaterProxySummary() string {
	cfg := h.GetConfig()
	if cfg.ProxyMode == "" || cfg.ProxyMode == "direct" {
		return "direct"
	}
	if cfg.ProxyMode == "dns" && len(cfg.DNSServers) > 0 {
		return dnsresolve.Summary(cfg.DNSServers)
	}
	if cfg.ProxyMode == "hosts" && (strings.TrimSpace(cfg.HostIP) != "" || len(cfg.HostRules) > 0) {
		parsed, _ := dnsresolve.ParseHostRuleLines(cfg.HostRules, false)
		return dnsresolve.HostsSummary(cfg.HostIP, parsed)
	}
	if _, summary, err := BuildProxyURL(cfg.ProxyMode, cfg.ProxyHost, cfg.ProxyPort, cfg.ProxyUsername, ""); err == nil && summary != "" {
		return summary
	}
	return "direct"
}

func enterpriseUpdateCLICommand(dataDir string) string {
	d := strings.TrimSpace(dataDir)
	if d != "" {
		return fmt.Sprintf("sudo antigravity-turbo enterprise update --data-dir %s && sudo systemctl reload antigravity-hub", d)
	}
	return "sudo antigravity-turbo enterprise update && sudo systemctl reload antigravity-hub"
}

// BuildUpdaterOptions resolves updater.Options routed through Enterprise Hub's configured outbound proxy or custom DNS.
func (h *Hub) BuildUpdaterOptions(ctx context.Context) updater.Options {
	cfg := h.GetConfig()
	opts := updater.Options{
		ProxyURL:       "direct",
		SkipPatchCheck: true,
		SkipLocalRepo:  true,
	}
	if cfg.ProxyMode == "dns" && len(cfg.DNSServers) > 0 {
		opts.DNSServers = append([]string(nil), cfg.DNSServers...)
		opts.DNSBootstrap = cfg.DNSBootstrap
		opts.DNSPreferIPv4 = cfg.EffectiveDNSPreferIPv4()
		return opts
	}
	if cfg.ProxyMode == "hosts" && (strings.TrimSpace(cfg.HostIP) != "" || len(cfg.HostRules) > 0) {
		opts.HostIP = cfg.HostIP
		opts.HostRules = append([]string(nil), cfg.HostRules...)
		return opts
	}
	if cfg.ProxyMode != "" && cfg.ProxyMode != "direct" {
		pass := ""
		if cfg.ProxyHasPassword && h.store != nil {
			if sec, err := h.store.GetSecret(ctx, secretKeyUpstreamProxyPass); err == nil {
				pass = string(sec)
				sec.Clear()
			}
		}
		if pURL, _, err := BuildProxyURL(cfg.ProxyMode, cfg.ProxyHost, cfg.ProxyPort, cfg.ProxyUsername, pass); err == nil && pURL != nil {
			opts.ProxyURL = pURL.String()
		}
	}
	return opts
}

func (h *Hub) cachedUpdateCheck(ctx context.Context, force bool) updater.SelfCheckResult {
	if !force {
		h.updateMu.Lock()
		c := h.updateCheckCache
		h.updateMu.Unlock()
		if c != nil && time.Since(c.fetchedAt) < entUpdateCheckTTL {
			return c.result
		}
	}
	chkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res := updater.CheckSelfWithOptions(chkCtx, h.BuildUpdaterOptions(chkCtx))
	h.updateMu.Lock()
	h.updateCheckCache = &entUpdateCheckCache{fetchedAt: time.Now(), result: res}
	h.updateMu.Unlock()
	return res
}

func (h *Hub) cachedUpdateMetaNonBlocking() map[string]any {
	cur := version.Current()
	out := map[string]any{
		"current_version":  cur,
		"latest_version":   cur,
		"update_available": false,
		"zero_downtime":    h.ZeroDowntimeCapable(),
		"pid":              os.Getpid(),
	}
	h.updateMu.Lock()
	c := h.updateCheckCache
	h.updateMu.Unlock()
	if c != nil && time.Since(c.fetchedAt) < entUpdateCheckTTL {
		out["latest_version"] = c.result.LatestVersion
		out["update_available"] = c.result.UpdateAvailable
		out["release_url"] = c.result.ReleaseURL
		return out
	}
	if os.Getenv("ANTIGRAVITY_TEST") != "1" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			_ = h.cachedUpdateCheck(ctx, false)
		}()
	}
	return out
}

func enterpriseExecutablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return updater.CleanExecutablePath(exe)
}

func clampDrainTimeoutSec(v int) int {
	if v <= 0 {
		return 120
	}
	if v < 5 {
		return 5
	}
	if v > 900 {
		return 900
	}
	return v
}

package gateway

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

func readHostRulesField(m map[string]any, key string) []string {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		var out []string
		for _, line := range strings.Split(t, "\n") {
			if s := strings.TrimSpace(line); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return append([]string(nil), t...)
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}

func extractHostsFieldsFromMap(m map[string]any, fallback map[string]any) (hostIP string, rawRules []string) {
	if fallback != nil {
		if ip, ok := fallback["host_ip"].(string); ok {
			hostIP = strings.TrimSpace(ip)
		}
		rawRules = readHostRulesField(fallback, "host_rules")
	}
	if _, hasIP := m["host_ip"]; hasIP {
		hostIP = strings.TrimSpace(strField(m, "host_ip"))
	} else if _, hasRules := m["host_rules"]; !hasRules {
		if rawURL := strings.TrimSpace(strField(m, "url")); rawURL != "" {
			hostIP = strings.TrimPrefix(rawURL, "hosts://")
		}
	}
	if _, hasR := m["host_rules"]; hasR {
		rawRules = readHostRulesField(m, "host_rules")
	}
	return hostIP, rawRules
}

func (d *DaemonServer) handleProxyTestHosts(w http.ResponseWriter, r *http.Request, m map[string]any) {
	existing := map[string]any{}
	if raw, err := paths.ReadProxyConfigBytes(); err == nil {
		_ = json.Unmarshal(raw, &existing)
	}
	rawIP, rawRules := extractHostsFieldsFromMap(m, existing)
	normIP, err := dnsresolve.NormalizeHostIP(rawIP, false)
	if err != nil {
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok": false, "redactedProxy": "hosts://invalid", "proxyUrl": "hosts://invalid",
			"latencyMs": int64(0), "ms": int64(0), "blocked403": false, "error": err.Error(),
		})
		return
	}
	parsedRules, err := dnsresolve.ParseHostRuleLines(rawRules, false)
	if err != nil {
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok": false, "redactedProxy": "hosts://invalid", "proxyUrl": "hosts://invalid",
			"latencyMs": int64(0), "ms": int64(0), "blocked403": false, "error": err.Error(),
		})
		return
	}
	if normIP == "" && len(parsedRules) == 0 {
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok": false, "redactedProxy": "hosts://invalid", "proxyUrl": "hosts://invalid",
			"latencyMs": int64(0), "ms": int64(0), "blocked403": false, "error": "target host IP or at least one host rule is required",
		})
		return
	}

	summary := dnsresolve.HostsSummary(normIP, parsedRules)
	t0 := time.Now()
	hres, err := dnsresolve.NewHostsResolver(dnsresolve.HostsConfig{
		DefaultIP:   normIP,
		Rules:       parsedRules,
		DialTimeout: 10 * time.Second,
	})
	if err != nil {
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok": false, "redactedProxy": summary, "proxyUrl": summary,
			"latencyMs": time.Since(t0).Milliseconds(), "ms": time.Since(t0).Milliseconds(),
			"blocked403": false, "error": redact.Text(err.Error()),
		})
		return
	}

	probeCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	probes := hres.Probe(probeCtx, dnsresolve.DefaultProbeDomains())
	dnsMs := time.Since(t0).Milliseconds()

	tr := &http.Transport{
		Proxy:               nil,
		DialContext:         hres.DialContext,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 8 * time.Second,
		DisableCompression:  true,
	}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 12 * time.Second}
	req, _ := http.NewRequestWithContext(probeCtx, http.MethodHead, d.getUpstreamOrigin()+"/v1internal", nil)
	resp, hErr := cl.Do(req)
	ms := time.Since(t0).Milliseconds()
	if hErr != nil {
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok": false, "redactedProxy": summary, "proxyUrl": summary,
			"latencyMs": ms, "ms": ms, "dnsLatencyMs": dnsMs, "dnsProbes": probes,
			"blocked403": false, "error": redact.Text(hErr.Error()),
		})
		return
	}
	_ = resp.Body.Close()
	blocked403 := resp.StatusCode == http.StatusForbidden
	okResp := !blocked403 && resp.StatusCode < 500
	errStr := ""
	if blocked403 {
		errStr = "HTTP 403"
	} else if !okResp {
		errStr = "HTTP " + strconv.Itoa(resp.StatusCode)
	}
	writeJSONDaemon(w, http.StatusOK, map[string]any{
		"ok": okResp, "statusCode": resp.StatusCode, "blocked403": blocked403,
		"redactedProxy": summary, "proxyUrl": summary,
		"latencyMs": ms, "ms": ms, "dnsLatencyMs": dnsMs, "dnsProbes": probes, "error": errStr,
	})
}

func (d *DaemonServer) handleProxyConfigHosts(w http.ResponseWriter, r *http.Request, m, existing map[string]any) {
	rawIP, rawRules := extractHostsFieldsFromMap(m, existing)
	normIP, err := dnsresolve.NormalizeHostIP(rawIP, false)
	if err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	parsedRules, err := dnsresolve.ParseHostRuleLines(rawRules, false)
	if err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if normIP == "" && len(parsedRules) == 0 {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "target host IP or at least one host rule is required"})
		return
	}
	if _, hErr := dnsresolve.NewHostsResolver(dnsresolve.HostsConfig{DefaultIP: normIP, Rules: parsedRules}); hErr != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": hErr.Error()})
		return
	}

	resNet, _ := existing["resilientNetwork"].(bool)
	if rv, hasRN := m["resilientNetwork"].(bool); hasRN {
		resNet = rv
	}
	formattedRules := dnsresolve.FormatHostRuleLines(parsedRules)
	summary := dnsresolve.HostsSummary(normIP, parsedRules)
	cfg := map[string]any{
		"mode":             "hosts",
		"enabled":          true,
		"protocol":         "hosts",
		"host":             existing["host"],
		"port":             existing["port"],
		"username":         existing["username"],
		"password":         existing["password"],
		"url":              "",
		"dns_servers":      existing["dns_servers"],
		"dns_bootstrap":    existing["dns_bootstrap"],
		"dns_prefer_ipv4":  existing["dns_prefer_ipv4"],
		"dns_summary":      existing["dns_summary"],
		"host_ip":          normIP,
		"host_rules":       formattedRules,
		"hosts_summary":    summary,
		"resilientNetwork": resNet,
		"tuning":           existing["tuning"],
	}
	raw, _ := json.MarshalIndent(cfg, "", "  ")
	if err := safefs.WriteFileAtomic(paths.ProxyConfigPath(), append(raw, '\n'), 0o600); err != nil {
		writeJSONDaemon(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = safefs.WriteFileAtomic(paths.LegacyProxyConfigPath(), append(raw, '\n'), 0o600)
	d.resetAllProxyState()
	rep := netprobe.Discover()

	dryTest := os.Getenv("ANTIGRAVITY_TEST") == "1" && d.upstreamOrigin == "" && d.upstreamClient == nil
	var probeRes proxyCheckResult
	if dryTest {
		probeRes = proxyCheckResult{URL: summary, RedactedProxy: summary, Source: "saved", OK: true, StatusCode: 200}
	} else {
		pCtx, pCancel := context.WithTimeout(r.Context(), 5*time.Second)
		pOpts := readActiveProxyClientOptions(false)
		probeRes = d.probeProxyTarget(pCtx, pOpts, "saved", "Configured Host IP")
		probeRes.RedactedProxy = summary
		probeRes.URL = summary
		pCancel()
	}
	vpnStat := "ok"
	if !probeRes.OK {
		vpnStat = "vpn_disconnected"
	}
	d.proxyMu.Lock()
	d.lastProxyState = &proxyProbeSnapshot{
		VPNStatus:         vpnStat,
		ActiveProxy:       summary,
		ViaTun:            rep.TunActive,
		LastStatusCode:    probeRes.StatusCode,
		LastError:         probeRes.Error,
		CheckedCandidates: []proxyCheckResult{probeRes},
	}
	d.lastTunSig = tunSignature(rep)
	d.lastNetWall = time.Now()
	d.proxyMu.Unlock()

	if probeRes.OK {
		d.healAccountsAfterVPNRecoveryAsync()
	}
	writeJSONDaemon(w, http.StatusOK, map[string]any{
		"ok":          true,
		"error":       "",
		"summary":     summary,
		"probeResult": probeRes,
		"status":      d.buildProxyStatusPayload(rep),
	})
}

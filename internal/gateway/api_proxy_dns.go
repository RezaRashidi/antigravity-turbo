package gateway

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/url"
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

func readSanitizedProxyMap() map[string]any {
	cfg := map[string]any{
		"mode": "auto", "enabled": false, "url": "", "protocol": "socks5",
		"host": "127.0.0.1", "port": 1080, "hasPassword": false, "resilientNetwork": false,
		"dns_servers": []string{}, "dns_bootstrap": "", "dns_prefer_ipv4": true,
		"host_ip": "", "host_rules": []string{}, "hosts_summary": "",
	}
	if raw, err := paths.ReadProxyConfigBytes(); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	if u, _ := cfg["url"].(string); u != "" {
		if parsed, err := url.Parse(strings.TrimSpace(u)); err == nil && parsed.Host != "" {
			if sc := strings.ToLower(parsed.Scheme); sc == "http" || sc == "https" || sc == "socks5" || sc == "socks5h" {
				if sc == "socks5h" {
					sc = "socks5"
				}
				cfg["protocol"] = sc
			}
			if h := strings.Trim(parsed.Hostname(), "[]"); h != "" {
				cfg["host"] = h
			}
			if ps := parsed.Port(); ps != "" {
				if pn, err := strconv.Atoi(ps); err == nil && pn > 0 && pn <= 65535 {
					cfg["port"] = pn
				}
			}
		}
		cfg["url"] = redact.ProxyURL(u)
	}
	if p, _ := cfg["password"].(string); p != "" {
		cfg["hasPassword"] = true
		cfg["password"] = "***"
	}
	srvs := readStringSliceField(cfg, "dns_servers")
	if len(srvs) > 0 {
		cfg["dns_summary"] = dnsresolve.Summary(srvs)
	} else {
		cfg["dns_summary"] = ""
	}
	cfg["dns_presets"] = dnsresolve.Presets()
	hostIP, _ := cfg["host_ip"].(string)
	hostRulesRaw := readHostRulesField(cfg, "host_rules")
	if parsed, err := dnsresolve.ParseHostRuleLines(hostRulesRaw, false); err == nil {
		cfg["hosts_summary"] = dnsresolve.HostsSummary(hostIP, parsed)
	} else if strings.TrimSpace(hostIP) != "" {
		cfg["hosts_summary"] = dnsresolve.HostsSummary(hostIP, nil)
	} else {
		cfg["hosts_summary"] = ""
	}
	cfg["default_host_patterns"] = dnsresolve.DefaultAntigravityHostPatterns()
	return cfg
}

func activeRouteSummaryFromMap(cfg map[string]any) string {
	mode := strings.ToLower(strings.TrimSpace(strField(cfg, "mode")))
	if mode == "dns" {
		if sum, _ := cfg["dns_summary"].(string); sum != "" {
			return sum
		}
		return "dns"
	}
	if mode == "hosts" || mode == "sni" || mode == "custom_hosts" {
		if sum, _ := cfg["hosts_summary"].(string); sum != "" {
			return sum
		}
		return "hosts"
	}
	return ""
}

func extractDNSFieldsFromMap(m map[string]any, fallback map[string]any) (servers []string, bootstrap string, preferIPv4 bool) {
	preferIPv4 = true
	if fallback != nil {
		if pv, ok := fallback["dns_prefer_ipv4"].(bool); ok {
			preferIPv4 = pv
		}
		if b, ok := fallback["dns_bootstrap"].(string); ok {
			bootstrap = strings.TrimSpace(b)
		}
		servers = readStringSliceField(fallback, "dns_servers")
	}
	if _, hasS := m["dns_servers"]; hasS {
		servers = readStringSliceField(m, "dns_servers")
	} else if rawURL := strField(m, "url"); rawURL != "" {
		servers = strings.Split(rawURL, ",")
	}
	if _, hasB := m["dns_bootstrap"]; hasB {
		bootstrap = strField(m, "dns_bootstrap")
	}
	if pv, hasP := boolField(m, "dns_prefer_ipv4"); hasP {
		preferIPv4 = pv
	}
	return servers, strings.TrimSpace(bootstrap), preferIPv4
}

func readStringSliceField(m map[string]any, key string) []string {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return strings.Split(t, ",")
	case []string:
		return t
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

func (d *DaemonServer) handleProxyTestDNS(w http.ResponseWriter, r *http.Request, m map[string]any) {
	existing := map[string]any{}
	if raw, err := paths.ReadProxyConfigBytes(); err == nil {
		_ = json.Unmarshal(raw, &existing)
	}
	rawSrvs, boot, prefV4 := extractDNSFieldsFromMap(m, existing)
	normSrvs, err := dnsresolve.NormalizeServers(rawSrvs)
	if err != nil {
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok": false, "redactedProxy": "dns://invalid", "proxyUrl": "dns://invalid",
			"latencyMs": int64(0), "ms": int64(0), "blocked403": false, "error": err.Error(),
		})
		return
	}
	normBoot, err := dnsresolve.ValidateBootstrap(boot)
	if err != nil {
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok": false, "redactedProxy": dnsresolve.Summary(normSrvs), "proxyUrl": dnsresolve.Summary(normSrvs),
			"latencyMs": int64(0), "ms": int64(0), "blocked403": false, "error": err.Error(),
		})
		return
	}
	summary := dnsresolve.Summary(normSrvs)
	t0 := time.Now()
	res, err := dnsresolve.NewResolver(dnsresolve.Config{
		Servers:     normSrvs,
		Bootstrap:   normBoot,
		PreferIPv4:  prefV4,
		Timeout:     4 * time.Second,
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
	defer res.Close()

	probeCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	dnsProbes := res.Probe(probeCtx, dnsresolve.DefaultProbeDomains())
	dnsMs := time.Since(t0).Milliseconds()
	dnsOK := len(dnsProbes) > 0
	var firstDNSErr string
	for _, pr := range dnsProbes {
		if pr.Error != "" || len(pr.IPs) == 0 {
			dnsOK = false
			if firstDNSErr == "" {
				if pr.Error != "" {
					firstDNSErr = pr.Host + ": " + pr.Error
				} else {
					firstDNSErr = pr.Host + ": empty answer"
				}
			}
		}
	}

	tr := &http.Transport{
		Proxy:               nil,
		DialContext:         res.DialContext,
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
		errTxt := redact.Text(hErr.Error())
		if !dnsOK && firstDNSErr != "" {
			errTxt = "DNS: " + firstDNSErr
		}
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"ok": false, "redactedProxy": summary, "proxyUrl": summary,
			"latencyMs": ms, "ms": ms, "dnsLatencyMs": dnsMs, "dnsProbes": dnsProbes,
			"blocked403": false, "error": errTxt,
		})
		return
	}
	_ = resp.Body.Close()
	blocked403 := resp.StatusCode == http.StatusForbidden
	okResp := dnsOK && !blocked403 && resp.StatusCode < 500
	errStr := ""
	if !dnsOK && firstDNSErr != "" {
		errStr = "DNS: " + firstDNSErr
	} else if blocked403 {
		errStr = "HTTP 403"
	} else if !okResp {
		errStr = "HTTP " + strconv.Itoa(resp.StatusCode)
	}
	writeJSONDaemon(w, http.StatusOK, map[string]any{
		"ok": okResp, "statusCode": resp.StatusCode, "blocked403": blocked403,
		"redactedProxy": summary, "proxyUrl": summary,
		"latencyMs": ms, "ms": ms, "dnsLatencyMs": dnsMs, "dnsProbes": dnsProbes, "error": errStr,
	})
}

func (d *DaemonServer) handleProxyConfigDNS(w http.ResponseWriter, r *http.Request, m, existing map[string]any) {
	rawSrvs, boot, prefV4 := extractDNSFieldsFromMap(m, existing)
	normSrvs, err := dnsresolve.NormalizeServers(rawSrvs)
	if err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	normBoot, err := dnsresolve.ValidateBootstrap(boot)
	if err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if testRes, rErr := dnsresolve.NewResolver(dnsresolve.Config{Servers: normSrvs, Bootstrap: normBoot, PreferIPv4: prefV4}); rErr != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": rErr.Error()})
		return
	} else {
		_ = testRes.Close()
	}

	resNet, _ := existing["resilientNetwork"].(bool)
	if rv, hasRN := m["resilientNetwork"].(bool); hasRN {
		resNet = rv
	}
	summary := dnsresolve.Summary(normSrvs)
	cfg := map[string]any{
		"mode":             "dns",
		"enabled":          true,
		"protocol":         "dns",
		"host":             existing["host"],
		"port":             existing["port"],
		"username":         existing["username"],
		"password":         existing["password"],
		"url":              "",
		"dns_servers":      normSrvs,
		"dns_bootstrap":    normBoot,
		"dns_prefer_ipv4":  prefV4,
		"dns_summary":      summary,
		"host_ip":          existing["host_ip"],
		"host_rules":       existing["host_rules"],
		"hosts_summary":    existing["hosts_summary"],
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
		probeRes = d.probeProxyTarget(pCtx, pOpts, "saved", "Configured DNS")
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

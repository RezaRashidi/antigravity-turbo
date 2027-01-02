package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/dlog"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

// summarizeEnterpriseError extracts the actual network/proxy root cause from verbose Go url.Error strings
// (e.g. `Post "https://hub.example.org/enterprise/v1internal:...": i/o timeout` -> `i/o timeout`)
// so UI banners show the real reason instead of truncating inside the URL path.
func summarizeEnterpriseError(raw string) string {
	s := strings.TrimSpace(redact.Text(raw))
	if s == "" {
		return ""
	}
	for _, verb := range []string{"Post \"", "Get \"", "Head \"", "Put \"", "Delete \"", "Patch \""} {
		if strings.HasPrefix(s, verb) {
			rest := s[len(verb):]
			if idx := strings.Index(rest, "\": "); idx >= 0 {
				if tail := strings.TrimSpace(rest[idx+3:]); tail != "" {
					s = tail
				}
			}
			break
		}
	}
	return s
}

type enterpriseProxyTarget struct {
	Scope     string // "google", "enterprise_lan", "enterprise_domain"
	Email     string
	ServerURL string
	HealthURL string
	Host      string
	IsLAN     bool
	TLSPin    string
}

func (d *DaemonServer) enterpriseProxyTargetForRecord(rec *accounts.RawAccountRecord) enterpriseProxyTarget {
	if rec == nil || rec.Provider != "enterprise_hub" {
		return enterpriseProxyTarget{Scope: "google"}
	}
	rawURL := strings.TrimSpace(rec.BaseURL)
	allowLAN := false
	tlsPin := ""
	if rec.RawDoc != nil {
		if rawURL == "" {
			rawURL, _ = rec.RawDoc["enterprise_url"].(string)
			rawURL = strings.TrimSpace(rawURL)
		}
		allowLAN, _ = rec.RawDoc["allow_lan_http"].(bool)
		tlsPin, _ = rec.RawDoc["tls_pin_sha256"].(string)
	}
	serverURL, isLAN, err := accounts.ValidateEnterpriseServerURL(context.Background(), rawURL, allowLAN)
	if err != nil {
		host := rawURL
		if u, pErr := url.Parse(rawURL); pErr == nil && u.Host != "" {
			host = u.Host
		}
		return enterpriseProxyTarget{
			Scope: "enterprise_domain",
			Email: rec.Email,
			Host:  host,
		}
	}
	host := serverURL
	if u, pErr := url.Parse(serverURL); pErr == nil && u.Host != "" {
		host = u.Host
	}
	scope := "enterprise_domain"
	if isLAN {
		scope = "enterprise_lan"
	}
	return enterpriseProxyTarget{
		Scope:     scope,
		Email:     rec.Email,
		ServerURL: serverURL,
		HealthURL: serverURL + "/enterprise/healthz",
		Host:      host,
		IsLAN:     isLAN,
		TLSPin:    tlsPin,
	}
}

func (d *DaemonServer) activeEnterpriseProxyTargetFor(clientTarget string) enterpriseProxyTarget {
	store := d.accountsLoad()
	cached := accounts.GetCachedStore()
	if cached == nil {
		return enterpriseProxyTarget{Scope: "google"}
	}
	var order []string
	switch strings.ToLower(strings.TrimSpace(clientTarget)) {
	case "ide":
		order = []string{store.ActiveIde, store.ActiveDefault}
	case "app":
		order = []string{store.ActiveApp, store.ActiveDefault}
	default:
		order = []string{store.ActiveDefault, store.ActiveApp, store.ActiveIde}
	}
	for _, em := range order {
		k := strings.ToLower(strings.TrimSpace(em))
		if k == "" {
			continue
		}
		rec := cached.ByID[k]
		if rec == nil {
			continue
		}
		if rec.Provider == "enterprise_hub" {
			return d.enterpriseProxyTargetForRecord(rec)
		}
		if clientTarget != "" {
			return enterpriseProxyTarget{Scope: "google"}
		}
	}
	return enterpriseProxyTarget{Scope: "google"}
}

func (d *DaemonServer) activeEnterpriseProxyTarget() enterpriseProxyTarget {
	return d.activeEnterpriseProxyTargetFor("")
}

func (d *DaemonServer) probeEnterpriseHealth(ctx context.Context, tgt enterpriseProxyTarget) proxyCheckResult {
	res := proxyCheckResult{
		URL:           tgt.Host,
		RedactedProxy: tgt.Host,
		Source:        "enterprise",
		Label:         "Enterprise Hub",
	}
	if tgt.HealthURL == "" {
		res.Error = "invalid enterprise server URL"
		return res
	}
	var client HTTPDoer
	if d.upstreamClient != nil {
		client = d.upstreamClient
	} else {
		client = accounts.BuildEnterpriseHTTPClient(tgt.TLSPin, tgt.IsLAN, 4*time.Second)
	}
	pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	t0 := time.Now()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, tgt.HealthURL, nil)
	if err != nil {
		res.Error = redact.Text(err.Error())
		return res
	}
	resp, err := client.Do(req)
	res.LatencyMs = time.Since(t0).Milliseconds()
	if err != nil {
		res.Error = redact.Text(err.Error())
		return res
	}
	_ = resp.Body.Close()
	res.StatusCode = resp.StatusCode
	res.Blocked403 = resp.StatusCode == http.StatusForbidden
	res.OK = resp.StatusCode >= 200 && resp.StatusCode < 300
	if !res.OK {
		res.Error = "HTTP " + strconv.Itoa(resp.StatusCode)
	}
	return res
}

func (d *DaemonServer) recordEnterpriseHealthFailure(tgt enterpriseProxyTarget, statusCode int, errMsg string) {
	if tgt.Scope != "enterprise_domain" {
		return
	}
	msg := summarizeEnterpriseError(errMsg)
	if msg == "" {
		if statusCode > 0 {
			msg = "HTTP " + strconv.Itoa(statusCode)
		} else {
			msg = "hub unreachable"
		}
	}
	d.proxyMu.Lock()
	wasDisc := d.lastEntHealthState != nil && d.lastEntHealthState.ActiveProxy == tgt.Host && d.lastEntHealthState.VPNStatus == "vpn_disconnected"
	d.lastEntHealthState = &proxyProbeSnapshot{
		VPNStatus:      "vpn_disconnected",
		ActiveProxy:    tgt.Host,
		LastStatusCode: statusCode,
		LastError:      msg,
	}
	d.proxyMu.Unlock()
	if !wasDisc {
		dlog.Warnf("enterprise_hub health transitioned to unreachable host=%s code=%d err=%s", tgt.Host, statusCode, msg)
		d.EmitUIEvent(UIEvent{Type: "proxy_status", Reason: "vpn_disconnected", Message: msg})
	}
}

func (d *DaemonServer) recordEnterpriseHealthSuccess(tgt enterpriseProxyTarget, statusCode int) {
	if tgt.Scope != "enterprise_domain" {
		return
	}
	d.proxyMu.Lock()
	wasDisc := d.lastEntHealthState != nil && d.lastEntHealthState.ActiveProxy == tgt.Host && d.lastEntHealthState.VPNStatus == "vpn_disconnected"
	if statusCode <= 0 {
		statusCode = http.StatusOK
	}
	d.lastEntHealthState = &proxyProbeSnapshot{
		VPNStatus:      "ok",
		ActiveProxy:    tgt.Host,
		LastStatusCode: statusCode,
	}
	d.proxyMu.Unlock()
	if wasDisc {
		dlog.Infof("enterprise_hub health recovered host=%s", tgt.Host)
		d.EmitUIEvent(UIEvent{Type: "proxy_status", Reason: "ok"})
	}
}

func (d *DaemonServer) noteEnterpriseUpstreamResult(rec *accounts.RawAccountRecord, statusCode int, err error) {
	tgt := d.enterpriseProxyTargetForRecord(rec)
	if tgt.Scope != "enterprise_domain" {
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		d.recordEnterpriseHealthFailure(tgt, 0, err.Error())
		return
	}
	if statusCode >= 200 && statusCode < 400 {
		d.recordEnterpriseHealthSuccess(tgt, statusCode)
		return
	}
	if statusCode == http.StatusBadGateway || statusCode == http.StatusServiceUnavailable || statusCode == http.StatusGatewayTimeout {
		d.recordEnterpriseHealthFailure(tgt, statusCode, "HTTP "+strconv.Itoa(statusCode))
	}
}

func (d *DaemonServer) probeEnterpriseDomainAsync(tgt enterpriseProxyTarget) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" && d.upstreamClient == nil {
		return
	}
	d.proxyMu.Lock()
	if d.probeInFlight {
		d.proxyMu.Unlock()
		return
	}
	d.probeInFlight = true
	d.proxyMu.Unlock()

	run := func() {
		defer func() {
			d.proxyMu.Lock()
			d.probeInFlight = false
			d.proxyMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		res := d.probeEnterpriseHealth(ctx, tgt)
		if res.OK {
			d.recordEnterpriseHealthSuccess(tgt, res.StatusCode)
		} else {
			d.recordEnterpriseHealthFailure(tgt, res.StatusCode, res.Error)
		}
	}
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		run()
		return
	}
	go run()
}

func (d *DaemonServer) buildEnterpriseProxyStatusPayload(tgt enterpriseProxyTarget, rep netprobe.Report) map[string]any {
	for i := range rep.Candidates {
		rep.Candidates[i].URL = redact.ProxyURL(rep.Candidates[i].URL)
	}
	cfg := readSanitizedProxyMap()
	mode, _ := cfg["mode"].(string)
	if mode == "" {
		mode = "auto"
	}
	primaryIface := ""
	if len(rep.TunNames) > 0 {
		primaryIface = rep.TunNames[0]
	}
	if tgt.Scope == "enterprise_lan" {
		return map[string]any{
			"ok":                true,
			"vpnStatus":         "ok",
			"enterpriseScope":   "lan",
			"proxyRequired":     false,
			"targetHost":        tgt.Host,
			"activeProxy":       "direct",
			"viaTun":            false,
			"tun":               map[string]any{"active": rep.TunActive, "primaryInterface": primaryIface, "interfaces": rep.TunNames, "defaultRoute": rep.TunActive},
			"lastStatusCode":    http.StatusOK,
			"lastError":         "",
			"scanning":          false,
			"checkedCandidates": []proxyCheckResult{},
			"config":            cfg,
			"mode":              mode,
			"activeUrl":         cfg["url"],
			"tunActive":         rep.TunActive,
			"tunNames":          rep.TunNames,
			"candidates":        rep.Candidates,
		}
	}
	d.proxyMu.Lock()
	snap := d.lastEntHealthState
	if snap != nil && snap.ActiveProxy != tgt.Host {
		snap = nil
	}
	triggerEntRecovery := false
	if snap != nil && snap.VPNStatus == "vpn_disconnected" && !d.probeInFlight &&
		(os.Getenv("ANTIGRAVITY_TEST") != "1" || d.upstreamClient != nil) &&
		time.Since(d.lastRecoveryProbe) >= 10*time.Second {
		d.lastRecoveryProbe = time.Now()
		triggerEntRecovery = true
	}
	d.proxyMu.Unlock()
	if triggerEntRecovery {
		d.probeEnterpriseDomainAsync(tgt)
		d.proxyMu.Lock()
		if d.lastEntHealthState != nil && d.lastEntHealthState.ActiveProxy == tgt.Host {
			snap = d.lastEntHealthState
		}
		d.proxyMu.Unlock()
	}

	vpnStatus := "ok"
	lastCode := 0
	lastErr := ""
	checked := []proxyCheckResult{}
	if snap != nil {
		vpnStatus = snap.VPNStatus
		lastCode = snap.LastStatusCode
		lastErr = snap.LastError
		if len(snap.CheckedCandidates) > 0 {
			checked = append(checked, snap.CheckedCandidates...)
		}
	} else {
		d.probeEnterpriseDomainAsync(tgt)
		d.proxyMu.Lock()
		if d.lastEntHealthState != nil && d.lastEntHealthState.ActiveProxy == tgt.Host {
			vpnStatus = d.lastEntHealthState.VPNStatus
			lastCode = d.lastEntHealthState.LastStatusCode
			lastErr = d.lastEntHealthState.LastError
		}
		d.proxyMu.Unlock()
	}
	return map[string]any{
		"ok":                true,
		"vpnStatus":         vpnStatus,
		"enterpriseScope":   "domain",
		"proxyRequired":     false,
		"targetHost":        tgt.Host,
		"activeProxy":       tgt.Host,
		"viaTun":            false,
		"tun":               map[string]any{"active": rep.TunActive, "primaryInterface": primaryIface, "interfaces": rep.TunNames, "defaultRoute": rep.TunActive},
		"lastStatusCode":    lastCode,
		"lastError":         lastErr,
		"scanning":          false,
		"checkedCandidates": checked,
		"config":            cfg,
		"mode":              mode,
		"activeUrl":         cfg["url"],
		"tunActive":         rep.TunActive,
		"tunNames":          rep.TunNames,
		"candidates":        rep.Candidates,
	}
}

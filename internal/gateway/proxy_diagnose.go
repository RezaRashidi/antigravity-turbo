package gateway

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dlog"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

func (d *DaemonServer) buildDiagInput(rep netprobe.Report, statusCode int, errMsg string, upstreamOK bool) netprobe.DiagInput {
	cfg := readSanitizedProxyMap()
	mode, _ := cfg["mode"].(string)
	if mode == "" {
		mode = "auto"
	}
	activeProxy := readActiveProxyURL()
	if mode == "dns" {
		if sum, _ := cfg["dns_summary"].(string); sum != "" {
			activeProxy = sum
		} else {
			activeProxy = "dns"
		}
	} else if mode == "direct" || mode == "tun" {
		activeProxy = "direct"
	} else if activeProxy == "" {
		if auto := netprobe.CurrentAutoProxyURL(); auto != "" {
			activeProxy = auto
		} else if rep.TunActive {
			activeProxy = "direct"
		} else if len(rep.Candidates) > 0 && rep.Candidates[0].Running {
			activeProxy = rep.Candidates[0].URL
		} else {
			activeProxy = "auto"
		}
	}
	tgt := d.activeEnterpriseProxyTarget()
	return netprobe.DiagInput{
		Mode:            mode,
		ActiveProxy:     activeProxy,
		Report:          rep,
		UpstreamOK:      upstreamOK,
		Blocked403:      statusCode == http.StatusForbidden,
		UpstreamCode:    statusCode,
		UpstreamError:   errMsg,
		SkipExternalWAN: tgt.Scope == "enterprise_lan",
	}
}

func (d *DaemonServer) diagnoseProxyFailureAsync(rep netprobe.Report, statusCode int, errMsg, autoProxyQuarantined string) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		res := netprobe.DiagnoseConnectivity(ctx, d.buildDiagInput(rep, statusCode, errMsg, false))
		// Never keep a healthy auto-proxy quarantined when the root cause is Wi-Fi or ISP/WAN outage.
		if autoProxyQuarantined != "" && (res.State == netprobe.DiagLocalNetworkDown || res.State == netprobe.DiagInternetDown) {
			netprobe.ReportProxySuccess(autoProxyQuarantined)
		}
		d.proxyMu.Lock()
		changed := false
		if d.lastProxyState != nil && d.lastProxyState.VPNStatus == "vpn_disconnected" {
			changed = d.lastProxyState.Diag.State != res.State
			d.lastProxyState.Diag = res
		}
		d.proxyMu.Unlock()
		if changed {
			dlog.Warnf("connectivity diagnosis: state=%s sub=%s lan=%v wan=%v proxyOpen=%v via=%s",
				res.State, res.SubReason, res.LANUp, res.WANUp, res.ProxyPortOpen, res.WANProbeSource)
			d.EmitUIEvent(UIEvent{Type: "proxy_status", Reason: res.State, Message: res.Summary})
		}
	}()
}

func (d *DaemonServer) applyDiagToProxyPayload(out map[string]any, snap *proxyProbeSnapshot, vpnStatus string) {
	var diag netprobe.DiagResult
	if snap != nil && snap.Diag.State != "" {
		diag = snap.Diag
	} else if vpnStatus == "ok" {
		diag = netprobe.DiagResult{State: netprobe.DiagOK, Summary: "Connected", LANUp: true, WANUp: true, ProxyPortOpen: true}
	}
	if diag.State == "" && vpnStatus == "vpn_disconnected" {
		diag.State = netprobe.DiagVPNTunnelDown
	}
	out["diagState"] = diag.State
	out["diagSubReason"] = diag.SubReason
	out["diagSummary"] = diag.Summary
	out["lanUp"] = diag.LANUp
	out["wanUp"] = diag.WANUp
	out["proxyPortOpen"] = diag.ProxyPortOpen
	if diag.SuggestedProxy != "" {
		out["suggestedProxy"] = diag.SuggestedProxy
	}
	if diag.WANProbeSource != "" {
		out["wanProbeSource"] = diag.WANProbeSource
	}
	if diag.CheckedAt > 0 {
		out["diagCheckedAt"] = diag.CheckedAt
	}
}

func (d *DaemonServer) isOfflineDiagState() bool {
	d.proxyMu.Lock()
	defer d.proxyMu.Unlock()
	if d.lastProxyState == nil || d.lastProxyState.VPNStatus != "vpn_disconnected" {
		return false
	}
	st := strings.TrimSpace(d.lastProxyState.Diag.State)
	return st == netprobe.DiagLocalNetworkDown || st == netprobe.DiagInternetDown
}

func (d *DaemonServer) probeProxyTarget(ctx context.Context, proxyOpts egress.ClientOptions, source, label string) proxyCheckResult {
	redacted := redact.ProxyURL(proxyOpts.ProxyURL)
	if strings.EqualFold(strings.TrimSpace(proxyOpts.ProxyURL), "dns") {
		if sum := netprobe.ActiveDNSSummary(); sum != "" {
			redacted = sum
		} else {
			redacted = "dns"
		}
	} else if redacted == "" {
		if proxyOpts.AutoProxy {
			redacted = "auto"
		} else {
			redacted = "direct"
		}
	}
	res := proxyCheckResult{
		URL:           redacted,
		RedactedProxy: redacted,
		Source:        source,
		Label:         label,
	}
	var client HTTPDoer
	var cErr error
	if d.upstreamClient != nil {
		client = d.upstreamClient
	} else {
		client, cErr = egress.NewHTTPClientWithOptions(proxyOpts)
	}
	if cErr != nil {
		res.Error = redact.Text(cErr.Error())
		return res
	}
	pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	t0 := time.Now()
	req, _ := http.NewRequestWithContext(pCtx, http.MethodHead, d.getUpstreamOrigin()+"/v1internal", nil)
	resp, err := client.Do(req)
	res.LatencyMs = time.Since(t0).Milliseconds()
	if err != nil {
		res.Error = redact.Text(err.Error())
		return res
	}
	_ = resp.Body.Close()
	res.StatusCode = resp.StatusCode
	res.Blocked403 = resp.StatusCode == http.StatusForbidden
	res.OK = !res.Blocked403 && resp.StatusCode < 500
	if res.Blocked403 {
		res.Error = "HTTP 403"
	} else if !res.OK {
		res.Error = "HTTP " + strconv.Itoa(resp.StatusCode)
	}
	return res
}

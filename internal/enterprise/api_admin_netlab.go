package enterprise

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netlab"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

type entNetLabLastResult struct {
	OK           bool            `json:"ok"`
	RanAt        int64           `json:"ran_at"`
	RouteSource  string          `json:"route_source"`
	ProxySummary string          `json:"proxy_summary"`
	ProxyCheck   ProxyTestResult `json:"proxy_check"`
	Report       *netlab.Report  `json:"report,omitempty"`
	Error        string          `json:"error,omitempty"`
}

func (h *Hub) setNetLabProgress(step, total int, stage string) {
	h.netLabMu.Lock()
	h.netLabStep = step
	h.netLabTotal = total
	h.netLabStage = stage
	h.netLabMu.Unlock()
}

func (h *Hub) handleAdminNetLabState(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	cfg := h.GetConfig()
	var rawTun egress.NetworkTuning
	if cfg.NetworkTuning != nil {
		rawTun = *cfg.NetworkTuning
	}
	proxySummary := "direct"
	if h.isoPool != nil {
		proxySummary = h.isoPool.ProxySummary()
	}

	h.netLabMu.Lock()
	running := h.netLabRunning
	stage := h.netLabStage
	step := h.netLabStep
	total := h.netLabTotal
	last := h.netLabLast
	h.netLabMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"resilient_network": cfg.ResilientNetwork,
		"tuning":            rawTun.Normalized(cfg.ResilientNetwork),
		"proxy_summary":     proxySummary,
		"presets":           netlab.DefaultChaosPresets(),
		"running":           running,
		"stage":             stage,
		"step":              step,
		"steps_total":       total,
		"last_result":       last,
	})
}

func (h *Hub) handleAdminNetLabRun(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		RouteSource string `json:"route_source"` // "active" (default) | "draft"
		Proxy       *struct {
			Mode          string   `json:"mode"`
			Host          string   `json:"host"`
			Port          int      `json:"port"`
			Username      string   `json:"username"`
			Password      string   `json:"password"`
			ClearPassword bool     `json:"clear_password"`
			DNSServers    []string `json:"dns_servers"`
			DNSBootstrap  string   `json:"dns_bootstrap"`
			DNSPreferIPv4 *bool    `json:"dns_prefer_ipv4"`
		} `json:"proxy"`
		Bench netlab.BenchRequest `json:"bench"`
	}
	if err := DecodeStrictJSON(w, r, 64<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	cfg := h.GetConfig()
	routeSource := strings.ToLower(strings.TrimSpace(in.RouteSource))
	if routeSource == "" {
		routeSource = "active"
	}

	mode := cfg.ProxyMode
	host := cfg.ProxyHost
	port := cfg.ProxyPort
	user := cfg.ProxyUsername
	pass := ""
	dnsServers := append([]string(nil), cfg.DNSServers...)
	dnsBootstrap := cfg.DNSBootstrap
	dnsPreferIPv4 := cfg.EffectiveDNSPreferIPv4()
	if routeSource == "draft" && in.Proxy != nil {
		normMode, err := NormalizeProxyMode(in.Proxy.Mode)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		mode = normMode
		host = strings.TrimSpace(in.Proxy.Host)
		port = in.Proxy.Port
		user = strings.TrimSpace(in.Proxy.Username)
		pass = in.Proxy.Password
		if normMode == "dns" {
			dnsServers = append([]string(nil), in.Proxy.DNSServers...)
			dnsBootstrap = strings.TrimSpace(in.Proxy.DNSBootstrap)
			if in.Proxy.DNSPreferIPv4 != nil {
				dnsPreferIPv4 = *in.Proxy.DNSPreferIPv4
			} else {
				dnsPreferIPv4 = true
			}
		} else if in.Proxy.ClearPassword {
			pass = ""
		} else if pass == "" && cfg.ProxyHasPassword {
			// Same anti-exfiltration guard as handleAdminProxyTest: only reuse saved password on identical target.
			if normMode == cfg.ProxyMode &&
				strings.EqualFold(host, strings.TrimSpace(cfg.ProxyHost)) &&
				port == cfg.ProxyPort &&
				user == strings.TrimSpace(cfg.ProxyUsername) {
				if existing, gErr := h.store.GetSecret(r.Context(), secretKeyUpstreamProxyPass); gErr == nil {
					pass = string(existing)
					existing.Clear()
				}
			}
		}
	} else {
		routeSource = "active"
		if mode != "" && mode != "direct" && mode != "dns" && cfg.ProxyHasPassword {
			if existing, gErr := h.store.GetSecret(r.Context(), secretKeyUpstreamProxyPass); gErr == nil {
				pass = string(existing)
				existing.Clear()
			}
		}
	}

	var baseProxy, summary string
	if mode == "dns" {
		normServers, sErr := dnsresolve.NormalizeServers(dnsServers)
		if sErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": sErr.Error()})
			return
		}
		normBoot, bErr := dnsresolve.ValidateBootstrap(dnsBootstrap)
		if bErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": bErr.Error()})
			return
		}
		dnsServers = normServers
		dnsBootstrap = normBoot
		baseProxy = "direct"
		summary = dnsresolve.Summary(normServers)
	} else {
		pURL, s, err := BuildProxyURL(mode, host, port, user, pass)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		summary = s
		baseProxy = "direct"
		if pURL != nil {
			baseProxy = pURL.String()
		}
	}

	// Enterprise safety invariant: Chaos simulation NEVER mutates live team router traffic.
	benchReq := in.Bench
	benchReq.Chaos.ApplyToRouter = false

	h.netLabMu.Lock()
	if h.netLabRunning {
		h.netLabMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "network benchmark already running"})
		return
	}
	runCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	h.netLabRunning = true
	h.netLabStep = 1
	h.netLabTotal = 4
	h.netLabStage = "Initializing Enterprise network stress test..."
	h.netLabCancel = cancel
	h.netLabMu.Unlock()

	h.hubLog.Info("proxy", "enterprise network stress test started", map[string]any{
		"actor":        sess.Username,
		"route_source": routeSource,
		"proxy":        summary,
		"use_chaos":    benchReq.UseChaos,
	})

	outbound := OutboundConfig{
		Mode:          mode,
		Host:          host,
		Port:          port,
		Username:      user,
		Password:      pass,
		DNSServers:    dnsServers,
		DNSBootstrap:  dnsBootstrap,
		DNSPreferIPv4: dnsPreferIPv4,
	}
	go h.runAsyncEnterpriseNetLab(runCtx, cancel, routeSource, outbound, baseProxy, summary, benchReq)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":            true,
		"started":       true,
		"route_source":  routeSource,
		"proxy_summary": summary,
	})
}

func (h *Hub) runAsyncEnterpriseNetLab(
	ctx context.Context,
	cancel context.CancelFunc,
	routeSource string,
	outbound OutboundConfig,
	baseProxy, summary string,
	req netlab.BenchRequest,
) {
	defer cancel()
	defer func() {
		h.netLabMu.Lock()
		h.netLabRunning = false
		h.netLabStep = 0
		h.netLabTotal = 0
		h.netLabStage = ""
		h.netLabCancel = nil
		h.netLabMu.Unlock()
	}()

	var proxyCheck ProxyTestResult
	if h.isoPool != nil && (os.Getenv("ANTIGRAVITY_TEST") != "1" || strings.TrimSpace(req.TestTargetURL) == "") {
		if os.Getenv("ANTIGRAVITY_TEST") == "1" {
			proxyCheck = ProxyTestResult{OK: true, ProxySummary: summary, OAuthReachable: true, OAuthStatus: 200, CloudCodeReachable: true, CloudCodeStatus: 200}
		} else if outbound.Mode == "dns" {
			proxyCheck = h.isoPool.TestDNS(ctx, outbound.DNSServers, outbound.DNSBootstrap, outbound.DNSPreferIPv4)
		} else {
			proxyCheck = h.isoPool.TestProxy(ctx, outbound.Mode, outbound.Host, outbound.Port, outbound.Username, outbound.Password)
		}
	}

	report := netlab.RunBenchmark(ctx, req, netlab.RunOptions{
		BaseProxy:  baseProxy,
		RouteLabel: summary,
		DiagFn: func(dCtx context.Context) netprobe.DiagResult {
			return netprobe.DiagnoseConnectivity(dCtx, netprobe.DiagInput{
				Mode:            outbound.Mode,
				ActiveProxy:     baseProxy,
				UpstreamOK:      proxyCheck.CloudCodeReachable,
				SkipExternalWAN: os.Getenv("ANTIGRAVITY_TEST") == "1",
			})
		},
		LiveAIFn: h.runEnterpriseLivePoolAIProbe,
		OnStage:  h.setNetLabProgress,
	})

	res := &entNetLabLastResult{
		OK:           ctx.Err() == nil && report.OK,
		RanAt:        time.Now().UnixMilli(),
		RouteSource:  routeSource,
		ProxySummary: summary,
		ProxyCheck:   proxyCheck,
		Report:       &report,
	}
	if ctx.Err() != nil {
		res.Error = redact.Text(ctx.Err().Error())
	}

	h.netLabMu.Lock()
	h.netLabLast = res
	h.netLabMu.Unlock()

	h.hubLog.Info("proxy", "enterprise network stress test finished", map[string]any{
		"proxy": summary,
		"score": report.Recommendation.Score,
		"grade": report.Recommendation.Grade,
		"ms":    report.DurationMs,
	})
}

func (h *Hub) runEnterpriseLivePoolAIProbe(ctx context.Context, out *netlab.ChatProbeSummary) {
	const probeModel = "gemini-2.5-flash"
	out.LiveAIModel = probeModel
	if h.upstream == nil {
		out.LiveAIError = "Upstream pool unavailable"
		return
	}
	bodyObj := map[string]any{
		"model": probeModel,
		"request": map[string]any{
			"contents": []any{
				map[string]any{
					"role":  "user",
					"parts": []any{map[string]any{"text": "Reply with only OK."}},
				},
			},
			"generationConfig": map[string]any{
				"maxOutputTokens": 24,
				"temperature":     0,
			},
		},
	}
	raw, _ := json.Marshal(bodyObj)
	cfg := h.GetConfig()
	lCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	started := time.Now()
	fwd, err := h.upstream.ForwardCloudCode(lCtx, UpstreamForwardRequest{
		Path:              "/v1internal:streamGenerateContent",
		RawQuery:          "alt=sse",
		Body:              raw,
		ModelID:           probeModel,
		IsGeneration:      true,
		Stream:            true,
		UpstreamMode:      cfg.UpstreamMode,
		PreferredAccounts: cfg.UpstreamAccounts,
	})
	if err != nil {
		out.LiveAIDurationMs = max(1, int(time.Since(started).Milliseconds()))
		out.LiveAIError = netlab.TrimErrMsg(redact.Text(err.Error()), 120)
		return
	}
	defer fwd.Body.Close()

	cw := &netlab.TTFTCaptureWriter{Started: started}
	cw.WriteHeader(fwd.StatusCode)
	_, _ = io.Copy(cw, io.LimitReader(fwd.Body, 256*1024))
	durMs := max(1, int(time.Since(started).Milliseconds()))
	out.LiveAIDurationMs = durMs

	if fwd.StatusCode != http.StatusOK {
		if fwd.StatusCode == http.StatusForbidden {
			out.GeoBlocked = true
			out.LiveAIError = "HTTP 403 Geo-Blocked during live pool AI stream"
		} else {
			out.LiveAIError = netlab.TrimErrMsg(fmt.Sprintf("HTTP %d: %s", fwd.StatusCode, redact.Text(cw.Buf.String())), 120)
		}
		return
	}
	out.LiveAIChunks = cw.Chunks
	if cw.FirstByteMs > 0 {
		out.LiveAITTFTMs = cw.FirstByteMs
	} else {
		out.LiveAITTFTMs = durMs
	}
	if cw.Chunks > 0 || cw.Buf.Len() > 0 {
		out.LiveAICompleted = true
		estTokens := max(4, cw.Chunks*4)
		streamSec := float64(max(50, durMs-out.LiveAITTFTMs)) / 1000.0
		out.LiveAITokPerSec = math.Round((float64(estTokens)/streamSec)*10) / 10
	} else {
		out.LiveAIError = "Empty SSE stream received from upstream pool"
	}
}

func (h *Hub) handleAdminNetLabCancel(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	h.netLabMu.Lock()
	cancel := h.netLabCancel
	h.netLabMu.Unlock()
	if cancel != nil {
		cancel()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "canceled": cancel != nil})
}

func (h *Hub) handleAdminNetLabTuning(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		ResilientNetwork *bool                 `json:"resilient_network"`
		Reset            bool                  `json:"reset"`
		Tuning           *egress.NetworkTuning `json:"tuning"`
		StepUpPassword   string                `json:"step_up_password"`
		StepUpTOTP       string                `json:"step_up_totp"`
	}
	if err := DecodeStrictJSON(w, r, 32<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	cfg := h.GetConfig()
	if !h.verifyStepUpReauth(r, clientIP, cfg, in.StepUpPassword, in.StepUpTOTP) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": ErrStepUpRequired.Error()})
		return
	}

	if in.Reset {
		cfg.ResilientNetwork = false
		cfg.NetworkTuning = nil
	} else {
		if in.ResilientNetwork != nil {
			cfg.ResilientNetwork = *in.ResilientNetwork
		}
		if in.Tuning != nil {
			norm := in.Tuning.Normalized(cfg.ResilientNetwork)
			cfg.NetworkTuning = &norm
		}
	}
	if err := h.SaveConfig(r.Context(), cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": redact.Text(err.Error())})
		return
	}
	if h.isoPool != nil {
		pass := ""
		if cfg.ProxyMode != "" && cfg.ProxyMode != "direct" && cfg.ProxyMode != "dns" && cfg.ProxyHasPassword {
			if sec, gErr := h.store.GetSecret(r.Context(), secretKeyUpstreamProxyPass); gErr == nil {
				pass = string(sec)
				sec.Clear()
			}
		}
		if _, aErr := h.isoPool.ApplyOutboundWithTuning(OutboundConfigFromHubConfig(cfg, pass), cfg.ResilientNetwork, cfg.NetworkTuning); aErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": redact.Text(aErr.Error())})
			return
		}
	}

	var eff egress.NetworkTuning
	if cfg.NetworkTuning != nil {
		eff = cfg.NetworkTuning.Normalized(cfg.ResilientNetwork)
	} else {
		eff = eff.Normalized(cfg.ResilientNetwork)
	}
	_ = h.audit.Append(r.Context(), sess.Username, "network_tuning_updated", fmt.Sprintf("resilient=%v h1=%v", cfg.ResilientNetwork, eff.PreferHTTP1), clientIP, map[string]any{
		"resilient_network": cfg.ResilientNetwork,
		"reset":             in.Reset,
		"dial_sec":          eff.DialTimeoutSec,
		"tls_sec":           eff.TLSTimeoutSec,
		"header_sec":        eff.HeaderTimeoutSec,
		"prefer_http1":      eff.PreferHTTP1,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"resilient_network": cfg.ResilientNetwork,
		"tuning":            eff,
	})
}

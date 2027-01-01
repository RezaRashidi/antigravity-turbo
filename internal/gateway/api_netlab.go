package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netlab"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

// Type aliases preserve full internal/gateway compatibility while keeping internal/netlab as single source of truth.
type (
	ChaosConfig            = netlab.ChaosConfig
	ChaosPreset            = netlab.ChaosPreset
	ChaosStatus            = netlab.ChaosStatus
	NetLabBenchRequest     = netlab.BenchRequest
	NetLabLatencyStats     = netlab.LatencyStats
	NetLabDNSSummary       = netlab.DNSSummary
	NetLabProtoSummary     = netlab.ProtoSummary
	NetLabChatProbeSummary = netlab.ChatProbeSummary
	NetLabStreamSummary    = netlab.StreamSummary
	NetLabWSSummary        = netlab.WSSummary
	NetLabRecommendation   = netlab.Recommendation
	NetLabReport           = netlab.Report
)

var analyzeNetLabReport = netlab.AnalyzeReport

var (
	globalChaosMu   sync.RWMutex
	globalChaosInst *netlab.ChaosProxy

	netLabRunMu      sync.Mutex
	netLabRunning    bool
	netLabStage      string
	netLabStep       int
	netLabStepsTotal int
	netLabLastMu     sync.RWMutex
	netLabLastRes    *NetLabReport
)

func setNetLabStage(step, total int, stage string) {
	netLabRunMu.Lock()
	netLabStep = step
	netLabStepsTotal = total
	netLabStage = stage
	netLabRunMu.Unlock()
}

func activeChaosRouterProxyURL() string {
	globalChaosMu.RLock()
	inst := globalChaosInst
	globalChaosMu.RUnlock()
	return inst.ActiveRouterURL()
}

func getGlobalChaosStatus() ChaosStatus {
	globalChaosMu.RLock()
	inst := globalChaosInst
	globalChaosMu.RUnlock()
	if inst == nil {
		return (*netlab.ChaosProxy)(nil).Status()
	}
	st := inst.Status()
	if !st.Running {
		stopGlobalChaosProxy()
		return (*netlab.ChaosProxy)(nil).Status()
	}
	return st
}

func stopGlobalChaosProxy() {
	globalChaosMu.Lock()
	inst := globalChaosInst
	globalChaosInst = nil
	globalChaosMu.Unlock()
	if inst != nil {
		inst.Stop()
	}
}

func (d *DaemonServer) registerNetLabRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/turbo/net-lab/state", d.handleNetLabState)
	mux.HandleFunc("/api/turbo/net-lab/tuning", d.handleNetLabTuning)
	mux.HandleFunc("/api/turbo/net-lab/chaos", d.handleNetLabChaos)
	mux.HandleFunc("/api/turbo/net-lab/run", d.handleNetLabRun)
}

func (d *DaemonServer) handleNetLabState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	_, _, _, resNet, tuning := readCachedProxyConfigWithTuning()
	netLabLastMu.RLock()
	last := netLabLastRes
	netLabLastMu.RUnlock()
	netLabRunMu.Lock()
	running := netLabRunning
	stage := netLabStage
	step := netLabStep
	total := netLabStepsTotal
	netLabRunMu.Unlock()
	writeJSONDaemon(w, http.StatusOK, map[string]any{
		"ok":               true,
		"resilientNetwork": resNet,
		"tuning":           tuning.Normalized(resNet),
		"chaos":            getGlobalChaosStatus(),
		"presets":          netlab.DefaultChaosPresets(),
		"benchRunning":     running,
		"benchStage":       stage,
		"benchStep":        step,
		"benchStepsTotal":  total,
		"lastResult":       last,
	})
}

func (d *DaemonServer) handleNetLabTuning(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	var body struct {
		ResilientNetwork *bool                 `json:"resilientNetwork"`
		Reset            bool                  `json:"reset"`
		Tuning           *egress.NetworkTuning `json:"tuning"`
	}
	if !decodeJSONStrict(w, r, 64<<10, &body, "invalid tuning payload") {
		return
	}

	existing := map[string]any{"mode": "auto", "enabled": true, "url": ""}
	if raw, err := paths.ReadProxyConfigBytes(); err == nil {
		_ = json.Unmarshal(raw, &existing)
	}
	resNet, _ := existing["resilientNetwork"].(bool)
	if body.ResilientNetwork != nil {
		resNet = *body.ResilientNetwork
	}
	if body.Reset {
		resNet = false
		delete(existing, "tuning")
	} else if body.Tuning != nil {
		norm := body.Tuning.Normalized(resNet)
		existing["tuning"] = norm
	}
	existing["resilientNetwork"] = resNet

	fp := paths.ProxyConfigPath()
	b, _ := json.MarshalIndent(existing, "", "  ")
	if err := safefs.WriteFileAtomic(fp, append(b, '\n'), 0o600); err != nil {
		writeJSONDaemon(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	invalidateProxyConfigCache()
	d.resetAllProxyState()
	accounts.ResetProxyTransportPools()

	_, _, _, curRes, curTun := readCachedProxyConfigWithTuning()
	writeJSONDaemon(w, http.StatusOK, map[string]any{
		"ok":               true,
		"resilientNetwork": curRes,
		"tuning":           curTun.Normalized(curRes),
	})
}

func (d *DaemonServer) handleNetLabChaos(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	var body struct {
		Action string      `json:"action"`
		Config ChaosConfig `json:"config"`
	}
	if !decodeJSONStrict(w, r, 64<<10, &body, "invalid chaos payload") {
		return
	}
	act := strings.ToLower(strings.TrimSpace(body.Action))
	if act == "stop" || act == "off" {
		stopGlobalChaosProxy()
		d.resetAllProxyState()
		accounts.ResetProxyTransportPools()
		writeJSONDaemon(w, http.StatusOK, map[string]any{"ok": true, "chaos": getGlobalChaosStatus()})
		return
	}

	mode, enabled, savedURL, _ := readCachedProxyConfigFull()
	upstream := "auto"
	upLabel := "Auto Proxy / System"
	if !enabled || mode == "direct" || mode == "tun" {
		upstream = "direct"
		upLabel = strings.ToUpper(mode)
	} else if savedURL != "" {
		upstream = savedURL
		upLabel = netprobe.RedactProxyURL(savedURL)
	}

	stopGlobalChaosProxy()
	cfg := netlab.SanitizeChaosConfig(body.Config)
	inst, err := netlab.StartChaosProxy(cfg, upstream, upLabel, os.Getenv("ANTIGRAVITY_TEST") == "1")
	if err != nil {
		writeJSONDaemon(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	inst.SetAutoStop(time.Duration(cfg.AutoStopMin)*time.Minute, func() {
		globalChaosMu.Lock()
		if globalChaosInst == inst {
			globalChaosInst = nil
		}
		globalChaosMu.Unlock()
		d.resetAllProxyState()
		accounts.ResetProxyTransportPools()
	})

	globalChaosMu.Lock()
	globalChaosInst = inst
	globalChaosMu.Unlock()
	if cfg.ApplyToRouter {
		d.resetAllProxyState()
		accounts.ResetProxyTransportPools()
	}
	writeJSONDaemon(w, http.StatusOK, map[string]any{"ok": true, "chaos": inst.Status()})
}

func (d *DaemonServer) handleNetLabRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	var req NetLabBenchRequest
	if !decodeJSONStrict(w, r, 64<<10, &req, "invalid benchmark request") {
		return
	}
	netLabRunMu.Lock()
	if netLabRunning {
		netLabRunMu.Unlock()
		writeJSONDaemon(w, http.StatusConflict, map[string]any{"ok": false, "error": "network benchmark already running"})
		return
	}
	netLabRunning = true
	netLabStep = 1
	netLabStepsTotal = 4
	netLabStage = "Initializing network stress test..."
	netLabRunMu.Unlock()
	defer func() {
		netLabRunMu.Lock()
		netLabRunning = false
		netLabStep = 0
		netLabStepsTotal = 0
		netLabStage = ""
		netLabRunMu.Unlock()
	}()

	bCtx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	report := d.runNetworkLabBenchmark(bCtx, req)

	netLabLastMu.Lock()
	repCopy := report
	netLabLastRes = &repCopy
	netLabLastMu.Unlock()
	writeJSONDaemon(w, http.StatusOK, report)
}

func (d *DaemonServer) runNetworkLabBenchmark(ctx context.Context, req NetLabBenchRequest) NetLabReport {
	mode, enabled, savedURL, _ := readCachedProxyConfigFull()
	baseProxy := "auto"
	routeLabel := "Auto Proxy / System"
	if !enabled || mode == "direct" || mode == "tun" {
		baseProxy = "direct"
		routeLabel = strings.ToUpper(mode)
	} else if savedURL != "" {
		baseProxy = savedURL
		routeLabel = netprobe.RedactProxyURL(savedURL)
	}

	var liveChaosURL string
	var liveChaosCfg *ChaosConfig
	globalChaosMu.RLock()
	if globalChaosInst != nil {
		if u := globalChaosInst.ActiveRouterURL(); u != "" {
			liveChaosURL = u
			cp := globalChaosInst.Config()
			liveChaosCfg = &cp
		}
	}
	globalChaosMu.RUnlock()

	return netlab.RunBenchmark(ctx, req, netlab.RunOptions{
		BaseProxy:    baseProxy,
		RouteLabel:   routeLabel,
		LiveChaosURL: liveChaosURL,
		LiveChaosCfg: liveChaosCfg,
		DiagFn: func(dCtx context.Context) netprobe.DiagResult {
			rep := d.discoverForStatusPoll()
			return netprobe.DiagnoseConnectivity(dCtx, netprobe.DiagInput{
				Mode:            mode,
				ActiveProxy:     savedURL,
				Report:          rep,
				UpstreamOK:      false,
				SkipExternalWAN: os.Getenv("ANTIGRAVITY_TEST") == "1",
			})
		},
		LiveAIFn: d.runLiveAIChatStreamProbe,
		OnStage:  setNetLabStage,
	})
}

func (d *DaemonServer) runLiveAIChatStreamProbe(ctx context.Context, out *NetLabChatProbeSummary) {
	const probeModel = "gemini-2.5-flash"
	out.LiveAIModel = probeModel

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

	lCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(lCtx, http.MethodPost, "http://127.0.0.1:41999/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(raw))
	if err != nil {
		out.LiveAIError = netlab.TrimErrMsg(err.Error(), 120)
		return
	}
	req.Host = "127.0.0.1:41999"
	req.Header.Set("Content-Type", "application/json")

	cw := &netlab.TTFTCaptureWriter{Started: time.Now()}
	d.Handler().ServeHTTP(cw, req)
	durMs := max(1, int(time.Since(cw.Started).Milliseconds()))
	out.LiveAIDurationMs = durMs

	if cw.Code != http.StatusOK {
		msg := strings.TrimSpace(cw.Buf.String())
		if cw.Code == http.StatusUnauthorized || strings.Contains(strings.ToLower(msg), "no account") {
			out.LiveAIError = "No active signed-in Google account available"
		} else if cw.Code == http.StatusForbidden {
			out.GeoBlocked = true
			out.LiveAIError = "HTTP 403 Geo-Blocked during live AI stream"
		} else {
			out.LiveAIError = netlab.TrimErrMsg(fmt.Sprintf("HTTP %d: %s", cw.Code, msg), 120)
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
		out.LiveAIError = "Empty SSE stream received from router"
	}
}

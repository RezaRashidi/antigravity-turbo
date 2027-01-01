package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

var (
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

func (d *DaemonServer) registerNetLabRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/turbo/net-lab/state", d.handleNetLabState)
	mux.HandleFunc("/api/turbo/net-lab/tuning", d.handleNetLabTuning)
	mux.HandleFunc("/api/turbo/net-lab/chaos", d.handleNetLabChaos)
	mux.HandleFunc("/api/turbo/net-lab/run", d.handleNetLabRun)
}

func getGlobalChaosStatus() ChaosStatus {
	globalChaosMu.RLock()
	inst := globalChaosInst
	globalChaosMu.RUnlock()
	if inst == nil {
		return (*chaosProxyInstance)(nil).status()
	}
	st := inst.status()
	if !st.Running {
		stopGlobalChaosProxy()
		return (*chaosProxyInstance)(nil).status()
	}
	return st
}

func stopGlobalChaosProxy() {
	globalChaosMu.Lock()
	inst := globalChaosInst
	globalChaosInst = nil
	globalChaosMu.Unlock()
	if inst != nil {
		inst.stop()
	}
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
		"presets":          defaultChaosPresets(),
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
	cfg := sanitizeChaosConfig(body.Config)
	inst, err := startChaosProxyInstance(cfg, upstream, upLabel, os.Getenv("ANTIGRAVITY_TEST") == "1")
	if err != nil {
		writeJSONDaemon(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	inst.mu.Lock()
	inst.stopTimer = time.AfterFunc(time.Duration(cfg.AutoStopMin)*time.Minute, func() {
		globalChaosMu.Lock()
		if globalChaosInst == inst {
			globalChaosInst = nil
		}
		globalChaosMu.Unlock()
		inst.stop()
		d.resetAllProxyState()
		accounts.ResetProxyTransportPools()
	})
	inst.mu.Unlock()

	globalChaosMu.Lock()
	globalChaosInst = inst
	globalChaosMu.Unlock()
	if cfg.ApplyToRouter {
		d.resetAllProxyState()
		accounts.ResetProxyTransportPools()
	}
	writeJSONDaemon(w, http.StatusOK, map[string]any{"ok": true, "chaos": inst.status()})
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

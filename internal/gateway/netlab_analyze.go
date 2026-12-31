package gateway

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
)

// ChaosConfig defines non-invasive local impairment parameters for the loopback Chaos Proxy.
type ChaosConfig struct {
	Preset           string `json:"preset,omitempty"`
	LatencyMs        int    `json:"latencyMs"`
	JitterMs         int    `json:"jitterMs"`
	BandwidthKBps    int    `json:"bandwidthKBps"`
	DropPreHeaderPct int    `json:"dropPreHeaderPct"`
	DropMidStreamPct int    `json:"dropMidStreamPct"`
	BlackoutMs       int    `json:"blackoutMs"`
	WSDropEverySec   int    `json:"wsDropEverySec"`
	AutoStopMin      int    `json:"autoStopMin"`
	ApplyToRouter    bool   `json:"applyToRouter"`
}

// ChaosPreset describes a named one-click impairment profile for the Network Lab UI.
type ChaosPreset struct {
	ID          string      `json:"id"`
	Label       string      `json:"label"`
	Description string      `json:"description"`
	Config      ChaosConfig `json:"config"`
}

// ChaosStatus reports live state and counters for the local loopback Chaos Simulator.
type ChaosStatus struct {
	Running        bool        `json:"running"`
	ListenURL      string      `json:"listenUrl,omitempty"`
	ApplyToRouter  bool        `json:"applyToRouter"`
	UpstreamLabel  string      `json:"upstreamLabel,omitempty"`
	Config         ChaosConfig `json:"config"`
	StartedAt      int64       `json:"startedAt,omitempty"`
	ExpiresAt      int64       `json:"expiresAt,omitempty"`
	RemainingSec   int         `json:"remainingSec,omitempty"`
	TotalConns     int64       `json:"totalConns"`
	DroppedPre     int64       `json:"droppedPre"`
	DroppedMid     int64       `json:"droppedMid"`
	Blackouts      int64       `json:"blackouts"`
	BytesForwarded int64       `json:"bytesForwarded"`
}

// NetLabBenchRequest configures a multi-stage network & resilience stress test.
type NetLabBenchRequest struct {
	Samples           int         `json:"samples"`
	TimeoutSec        int         `json:"timeoutSec"`
	UseChaos          bool        `json:"useChaos"`
	Chaos             ChaosConfig `json:"chaos"`
	IncludeH2Compare  bool        `json:"includeH2Compare"`
	IncludeStreamTest bool        `json:"includeStreamTest"`
	IncludeWSProbe    bool        `json:"includeWSProbe"`
	StreamBytesKB     int         `json:"streamBytesKB"`
	TestTargetURL     string      `json:"testTargetUrl,omitempty"`
}

// NetLabLatencyStats summarizes latency distribution across probe samples.
type NetLabLatencyStats struct {
	MinMs    int `json:"minMs"`
	P50Ms    int `json:"p50Ms"`
	P95Ms    int `json:"p95Ms"`
	MaxMs    int `json:"maxMs"`
	JitterMs int `json:"jitterMs"`
}

// NetLabProtoSummary compares HTTP/2 vs HTTP/1.1 stability and TTFB.
type NetLabProtoSummary struct {
	Samples        int                `json:"samples"`
	Succeeded      int                `json:"succeeded"`
	SuccessRatePct int                `json:"successRatePct"`
	PreHeaderDrops int                `json:"preHeaderDrops"`
	TCP            NetLabLatencyStats `json:"tcp"`
	TLS            NetLabLatencyStats `json:"tls"`
	TTFB           NetLabLatencyStats `json:"ttfb"`
	Errors         []string           `json:"errors,omitempty"`
}

// NetLabStreamSummary captures sustained streaming endurance and retry recovery metrics.
type NetLabStreamSummary struct {
	Attempted      int     `json:"attempted"`
	Completed      int     `json:"completed"`
	MidStreamDrops int     `json:"midStreamDrops"`
	RetryRecovered int     `json:"retryRecovered"`
	BandwidthKBps  float64 `json:"bandwidthKBps"`
	TotalBytes     int64   `json:"totalBytes"`
	DurationMs     int64   `json:"durationMs"`
}

// NetLabWSSummary captures WebSocket handshake, ping jitter, and reconnect recovery latency.
type NetLabWSSummary struct {
	Tested         bool   `json:"tested"`
	HandshakeMs    int    `json:"handshakeMs"`
	PingP50Ms      int    `json:"pingP50Ms"`
	PingJitterMs   int    `json:"pingJitterMs"`
	ReconnectOk    bool   `json:"reconnectOk"`
	ReconnectMs    int    `json:"reconnectMs"`
	SimulatedDrops int    `json:"simulatedDrops"`
	Error          string `json:"error,omitempty"`
}

// NetLabRecommendation holds auto-analyzed tuning values and plain-English reasoning.
type NetLabRecommendation struct {
	Score             int                  `json:"score"`
	Grade             string               `json:"grade"`
	Headline          string               `json:"headline"`
	Findings          []string             `json:"findings"`
	ResilientNetwork  bool                 `json:"resilientNetwork"`
	RecommendedTuning egress.NetworkTuning `json:"recommendedTuning"`
}

// NetLabReport is the complete benchmark result returned to the Network & Proxy tab.
type NetLabReport struct {
	OK             bool                 `json:"ok"`
	RanAt          int64                `json:"ranAt"`
	DurationMs     int64                `json:"durationMs"`
	RouteLabel     string               `json:"routeLabel"`
	UsedChaos      bool                 `json:"usedChaos"`
	ChaosPreset    string               `json:"chaosPreset,omitempty"`
	Diag           netprobe.DiagResult  `json:"diag"`
	HTTP2          NetLabProtoSummary   `json:"http2"`
	HTTP1          NetLabProtoSummary   `json:"http1"`
	Stream         NetLabStreamSummary  `json:"stream"`
	WebSocket      NetLabWSSummary      `json:"websocket"`
	Recommendation NetLabRecommendation `json:"recommendation"`
}

func defaultChaosPresets() []ChaosPreset {
	return []ChaosPreset{
		{
			ID:          "normal",
			Label:       "Clean Passthrough",
			Description: "0ms impairment — measure your real network/VPN baseline",
			Config:      ChaosConfig{Preset: "normal", AutoStopMin: 10},
		},
		{
			ID:          "mobile_jitter",
			Label:       "Mobile 4G Jitter",
			Description: "350ms latency, 550ms jitter, 120 KB/s cap, 8% drops",
			Config:      ChaosConfig{Preset: "mobile_jitter", LatencyMs: 350, JitterMs: 550, BandwidthKBps: 120, DropPreHeaderPct: 8, DropMidStreamPct: 5, WSDropEverySec: 25, AutoStopMin: 10},
		},
		{
			ID:          "iran_weak_vpn",
			Label:       "Weak VPN / Throttled",
			Description: "700ms latency, 1100ms jitter, 45 KB/s cap, 18% pre-header + 12% mid-stream drops",
			Config:      ChaosConfig{Preset: "iran_weak_vpn", LatencyMs: 700, JitterMs: 1100, BandwidthKBps: 45, DropPreHeaderPct: 18, DropMidStreamPct: 12, BlackoutMs: 2500, WSDropEverySec: 15, AutoStopMin: 10},
		},
		{
			ID:          "flapping_vpn",
			Label:       "Flapping VPN / Handoff",
			Description: "Frequent TCP resets before headers (35%) and WebSocket drops every 10s",
			Config:      ChaosConfig{Preset: "flapping_vpn", LatencyMs: 250, JitterMs: 450, DropPreHeaderPct: 35, DropMidStreamPct: 15, WSDropEverySec: 10, AutoStopMin: 10},
		},
		{
			ID:          "blackout_freeze",
			Label:       "VPN Freeze / Blackout",
			Description: "Silent 6s half-open TCP stalls with high latency spikes",
			Config:      ChaosConfig{Preset: "blackout_freeze", LatencyMs: 400, JitterMs: 800, BlackoutMs: 6000, DropPreHeaderPct: 10, WSDropEverySec: 18, AutoStopMin: 10},
		},
		{
			ID:          "midstream_drop",
			Label:       "Mid-Stream SSE Drop",
			Description: "Allows handshake & headers, then aborts 45% of streams mid-transfer",
			Config:      ChaosConfig{Preset: "midstream_drop", LatencyMs: 180, JitterMs: 220, BandwidthKBps: 80, DropMidStreamPct: 45, AutoStopMin: 10},
		},
	}
}

func sanitizeChaosConfig(in ChaosConfig) ChaosConfig {
	clamp := func(v, lo, hi int) int {
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	out := ChaosConfig{
		Preset:           strings.TrimSpace(in.Preset),
		LatencyMs:        clamp(in.LatencyMs, 0, 5000),
		JitterMs:         clamp(in.JitterMs, 0, 3000),
		BandwidthKBps:    clamp(in.BandwidthKBps, 0, 4096),
		DropPreHeaderPct: clamp(in.DropPreHeaderPct, 0, 90),
		DropMidStreamPct: clamp(in.DropMidStreamPct, 0, 90),
		BlackoutMs:       clamp(in.BlackoutMs, 0, 20000),
		WSDropEverySec:   clamp(in.WSDropEverySec, 0, 120),
		AutoStopMin:      clamp(in.AutoStopMin, 1, 15),
		ApplyToRouter:    in.ApplyToRouter,
	}
	if in.AutoStopMin <= 0 {
		out.AutoStopMin = 10
	}
	if out.Preset == "" {
		out.Preset = "custom"
	}
	return out
}

func sanitizeBenchRequest(in NetLabBenchRequest) NetLabBenchRequest {
	if in.Samples <= 0 {
		in.Samples = 5
	}
	if in.Samples < 2 {
		in.Samples = 2
	}
	if in.Samples > 12 {
		in.Samples = 12
	}
	if in.TimeoutSec <= 0 {
		in.TimeoutSec = 10
	}
	if in.TimeoutSec < 2 {
		in.TimeoutSec = 2
	}
	if in.TimeoutSec > 25 {
		in.TimeoutSec = 25
	}
	if in.StreamBytesKB <= 0 {
		in.StreamBytesKB = 48
	}
	if in.StreamBytesKB < 8 {
		in.StreamBytesKB = 8
	}
	if in.StreamBytesKB > 256 {
		in.StreamBytesKB = 256
	}
	if !in.IncludeH2Compare && !in.IncludeStreamTest && !in.IncludeWSProbe {
		in.IncludeH2Compare = true
		in.IncludeStreamTest = true
		in.IncludeWSProbe = true
	}
	in.Chaos = sanitizeChaosConfig(in.Chaos)
	return in
}

func computeLatencyStats(vals []int) NetLabLatencyStats {
	if len(vals) == 0 {
		return NetLabLatencyStats{}
	}
	cp := append([]int(nil), vals...)
	sort.Ints(cp)
	p50 := cp[len(cp)/2]
	p95Idx := int(math.Ceil(0.95*float64(len(cp)))) - 1
	if p95Idx < 0 {
		p95Idx = 0
	}
	if p95Idx >= len(cp) {
		p95Idx = len(cp) - 1
	}
	var sum float64
	for _, v := range cp {
		sum += float64(v)
	}
	mean := sum / float64(len(cp))
	var mad float64
	for _, v := range cp {
		mad += math.Abs(float64(v) - mean)
	}
	return NetLabLatencyStats{
		MinMs:    cp[0],
		P50Ms:    p50,
		P95Ms:    cp[p95Idx],
		MaxMs:    cp[len(cp)-1],
		JitterMs: int(math.Round(mad / float64(len(cp)))),
	}
}

func analyzeNetLabReport(diag netprobe.DiagResult, h2, h1 NetLabProtoSummary, stream NetLabStreamSummary, ws NetLabWSSummary, req NetLabBenchRequest) NetLabRecommendation {
	rec := NetLabRecommendation{
		Score: 100,
		RecommendedTuning: egress.NetworkTuning{
			DialTimeoutSec:   15,
			TLSTimeoutSec:    15,
			HeaderTimeoutSec: 30,
			H2IdleSec:        20,
			H2PingSec:        12,
			MaxRetries:       2,
			WSGraceSec:       18,
			SSEKeepaliveSec:  18,
		},
	}

	if h2.Succeeded == 0 && h1.Succeeded == 0 {
		rec.Score = 0
		rec.Grade = "Offline"
		rec.Headline = diag.Summary
		if rec.Headline == "" {
			rec.Headline = "Upstream unreachable — check ISP/VPN before tuning timeouts"
		}
		rec.Findings = append(rec.Findings, "0% of HTTP/2 and HTTP/1.1 probes reached upstream ("+diag.State+").")
		rec.ResilientNetwork = true
		rec.RecommendedTuning = egress.NetworkTuning{
			DialTimeoutSec: 25, TLSTimeoutSec: 25, HeaderTimeoutSec: 55,
			H2IdleSec: 30, H2PingSec: 15, MaxRetries: 3, WSGraceSec: 45, SSEKeepaliveSec: 15,
		}
		return rec
	}

	bestTTFB := h2.TTFB.P50Ms
	if h1.Samples > 0 && h1.Succeeded > 0 && (bestTTFB == 0 || h1.TTFB.P50Ms < bestTTFB) {
		bestTTFB = h1.TTFB.P50Ms
	}
	jitter := max(h2.TTFB.JitterMs, h1.TTFB.JitterMs)
	p95 := max(h2.TTFB.P95Ms, h1.TTFB.P95Ms)
	dropRate := 100 - h2.SuccessRatePct
	if h1.Samples > 0 && (100-h1.SuccessRatePct) < dropRate {
		dropRate = 100 - h1.SuccessRatePct
	}

	if dropRate > 0 {
		rec.Score -= minInt(45, dropRate)
		rec.Findings = append(rec.Findings, fmt.Sprintf("Pre-header packet/socket drops detected (%d%%) — raise retries & enable Poor-Network Mode.", dropRate))
	}
	if p95 >= 1200 || bestTTFB >= 700 {
		rec.Score -= 18
		rec.Findings = append(rec.Findings, fmt.Sprintf("High latency tail (TTFB p50=%dms, p95=%dms) — extend Dial/TLS/Header timeouts.", bestTTFB, p95))
	} else if bestTTFB >= 350 {
		rec.Score -= 8
	}
	if jitter >= 250 {
		rec.Score -= 15
		rec.Findings = append(rec.Findings, fmt.Sprintf("High jitter (%dms) — widen HTTP/2 Ping & WebSocket reconnect grace window.", jitter))
	}
	if h1.Samples > 0 && h1.SuccessRatePct >= h2.SuccessRatePct+15 {
		rec.Score -= 12
		rec.RecommendedTuning.PreferHTTP1 = true
		rec.Findings = append(rec.Findings, fmt.Sprintf("HTTP/1.1 succeeded %d%% vs HTTP/2 %d%% — recommend enabling Prefer HTTP/1.1.", h1.SuccessRatePct, h2.SuccessRatePct))
	} else if h1.Samples > 0 && h2.Succeeded > 0 && h1.Succeeded > 0 && h2.TTFB.P50Ms > h1.TTFB.P50Ms+350 {
		rec.RecommendedTuning.PreferHTTP1 = true
		rec.Findings = append(rec.Findings, fmt.Sprintf("HTTP/2 TTFB (%dms) lags HTTP/1.1 (%dms) significantly — Prefer HTTP/1.1 recommended.", h2.TTFB.P50Ms, h1.TTFB.P50Ms))
	}
	if stream.MidStreamDrops > 0 {
		rec.Score -= minInt(20, stream.MidStreamDrops*6)
		rec.Findings = append(rec.Findings, fmt.Sprintf("Mid-stream SSE drops observed (%d drops, %d auto-recovered) — tighten SSE keepalive to 10-12s & extend WS grace.", stream.MidStreamDrops, stream.RetryRecovered))
	}
	if req.UseChaos && req.Chaos.BlackoutMs >= 3000 {
		rec.Score -= 12
		rec.Findings = append(rec.Findings, fmt.Sprintf("Simulated %dms half-open blackout — extend Header Timeout (>=65s) & WS Grace (>=60s).", req.Chaos.BlackoutMs))
	}
	if ws.SimulatedDrops > 0 {
		rec.Findings = append(rec.Findings, fmt.Sprintf("WebSocket recovered after drop in %dms (ping p50=%dms, jitter=%dms).", ws.ReconnectMs, ws.PingP50Ms, ws.PingJitterMs))
	}

	if rec.Score < 0 {
		rec.Score = 0
	}
	switch {
	case rec.Score >= 85:
		rec.Grade = "Excellent"
		rec.Headline = "Fast & stable connection — standard snappy settings are optimal"
		rec.ResilientNetwork = false
		if len(rec.Findings) == 0 {
			rec.Findings = append(rec.Findings, fmt.Sprintf("Low latency (p50=%dms, jitter=%dms) and 100%% probe reliability — keep Poor-Network Mode OFF for fast failover.", bestTTFB, jitter))
		}
	case rec.Score >= 68:
		rec.Grade = "Good"
		rec.Headline = "Usable with moderate latency — mild resilience tuning recommended"
		rec.ResilientNetwork = true
		rec.RecommendedTuning.DialTimeoutSec = 20
		rec.RecommendedTuning.TLSTimeoutSec = 20
		rec.RecommendedTuning.HeaderTimeoutSec = 45
		rec.RecommendedTuning.H2IdleSec = 25
		rec.RecommendedTuning.H2PingSec = 14
		rec.RecommendedTuning.MaxRetries = 3
		rec.RecommendedTuning.WSGraceSec = 35
		rec.RecommendedTuning.SSEKeepaliveSec = 15
	case rec.Score >= 45:
		rec.Grade = "Unstable"
		rec.Headline = "Unstable/high-jitter link — enable Poor-Network Mode with patient retries"
		rec.ResilientNetwork = true
		rec.RecommendedTuning.DialTimeoutSec = 28
		rec.RecommendedTuning.TLSTimeoutSec = 28
		rec.RecommendedTuning.HeaderTimeoutSec = 60
		rec.RecommendedTuning.H2IdleSec = 35
		rec.RecommendedTuning.H2PingSec = 18
		rec.RecommendedTuning.MaxRetries = 4
		rec.RecommendedTuning.WSGraceSec = 55
		rec.RecommendedTuning.SSEKeepaliveSec = 12
	default:
		rec.Grade = "Poor"
		rec.Headline = "Severe packet loss or stalls — aggressive Poor-Network & HTTP/1.1 tuning recommended"
		rec.ResilientNetwork = true
		rec.RecommendedTuning.DialTimeoutSec = 35
		rec.RecommendedTuning.TLSTimeoutSec = 35
		rec.RecommendedTuning.HeaderTimeoutSec = 75
		rec.RecommendedTuning.H2IdleSec = 40
		rec.RecommendedTuning.H2PingSec = 20
		rec.RecommendedTuning.MaxRetries = 5
		rec.RecommendedTuning.WSGraceSec = 75
		rec.RecommendedTuning.SSEKeepaliveSec = 10
		if h1.Succeeded >= h2.Succeeded && h1.Samples > 0 {
			rec.RecommendedTuning.PreferHTTP1 = true
		}
	}
	if stream.MidStreamDrops > 0 && rec.RecommendedTuning.SSEKeepaliveSec > 12 {
		rec.RecommendedTuning.SSEKeepaliveSec = 12
	}
	if req.UseChaos && req.Chaos.BlackoutMs >= 4000 {
		if rec.RecommendedTuning.HeaderTimeoutSec < 65 {
			rec.RecommendedTuning.HeaderTimeoutSec = 65
		}
		if rec.RecommendedTuning.WSGraceSec < 60 {
			rec.RecommendedTuning.WSGraceSec = 60
		}
	}
	return rec
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

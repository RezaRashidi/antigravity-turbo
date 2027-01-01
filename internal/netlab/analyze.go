package netlab

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
)

// DefaultChaosPresets returns the standard one-click impairment presets for Network Lab UIs.
func DefaultChaosPresets() []ChaosPreset {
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

// SanitizeChaosConfig bounds chaos simulator parameters to safe values.
func SanitizeChaosConfig(in ChaosConfig) ChaosConfig {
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

// SanitizeBenchRequest bounds sample counts, timeouts, and stream sizes safely.
func SanitizeBenchRequest(in BenchRequest) BenchRequest {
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
		if in.UseChaos {
			in.StreamBytesKB = 48
		} else {
			in.StreamBytesKB = 128
		}
	}
	if in.StreamBytesKB < 8 {
		in.StreamBytesKB = 8
	}
	if in.StreamBytesKB > 512 {
		in.StreamBytesKB = 512
	}
	if !in.IncludeH2Compare && !in.IncludeStreamTest && !in.IncludeWSProbe {
		in.IncludeH2Compare = true
		in.IncludeStreamTest = true
		in.IncludeWSProbe = true
	}
	in.Chaos = SanitizeChaosConfig(in.Chaos)
	return in
}

// ComputeLatencyStats computes min, p50, p95, max, and MAD jitter in milliseconds.
func ComputeLatencyStats(vals []int) LatencyStats {
	if len(vals) == 0 {
		return LatencyStats{}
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
	return LatencyStats{
		MinMs:    cp[0],
		P50Ms:    p50,
		P95Ms:    p95IdxVal(cp, p95Idx),
		MaxMs:    cp[len(cp)-1],
		JitterMs: int(math.Round(mad / float64(len(cp)))),
	}
}

func p95IdxVal(sorted []int, idx int) int {
	if len(sorted) == 0 {
		return 0
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// AnalyzeReport scores benchmark telemetry and produces recommended network resilience tuning.
func AnalyzeReport(diag netprobe.DiagResult, dns DNSSummary, h2, h1 ProtoSummary, chat ChatProbeSummary, stream StreamSummary, ws WSSummary, req BenchRequest) Recommendation {
	rec := Recommendation{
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

	if h2.GeoBlocked || h1.GeoBlocked || chat.GeoBlocked {
		rec.Score = 15
		rec.Grade = "Blocked"
		rec.Headline = "VPN exit IP blocked by Google (HTTP 403) — switch VPN server/location"
		rec.Findings = append(rec.Findings, "Google returned HTTP 403 Geo-Block on your current exit IP — increasing timeouts will not fix an IP block; change VPN node or country.")
		appendDNSFindings(&rec, dns, h2)
		return rec
	}

	if h2.Succeeded == 0 && h1.Succeeded == 0 {
		rec.Score = 0
		rec.Grade = "Offline"
		rec.Headline = diag.Summary
		if rec.Headline == "" {
			rec.Headline = "Upstream unreachable — check ISP/VPN before tuning timeouts"
		}
		rec.Findings = append(rec.Findings, "0% of HTTP/2 and HTTP/1.1 probes reached upstream ("+diag.State+").")
		appendDNSFindings(&rec, dns, h2)
		rec.ResilientNetwork = true
		rec.RecommendedTuning = egress.NetworkTuning{
			DialTimeoutSec: 25, TLSTimeoutSec: 25, HeaderTimeoutSec: 55,
			H2IdleSec: 30, H2PingSec: 15, MaxRetries: 3, WSGraceSec: 45, SSEKeepaliveSec: 15,
		}
		return rec
	}

	appendDNSFindings(&rec, dns, h2)
	if dns.DNSPoisoned {
		rec.Score -= 10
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

	var wantTLSMin, wantDialMin, wantHdrMin, wantWSMin, wantRetriesMin int
	var preferH1 bool

	if dropRate > 0 {
		rec.Score -= minInt(45, dropRate)
		rec.Findings = append(rec.Findings, fmt.Sprintf("Pre-header packet/socket drops detected (%d%%) — raise retries & enable Poor-Network Mode.", dropRate))
	}
	if h2.TLS.P50Ms >= 900 || h2.TLS.P95Ms >= 1300 {
		rec.Score -= 15
		wantTLSMin = 30
		wantDialMin = 25
		rec.Findings = append(rec.Findings, fmt.Sprintf("Very slow TLS handshake to Google (p50=%dms, p95=%dms) — raise TLS & Dial timeouts.", h2.TLS.P50Ms, h2.TLS.P95Ms))
	} else if h2.TLS.P50Ms >= 550 || h2.TLS.P95Ms >= 800 {
		rec.Score -= 10
		wantTLSMin = 25
		wantDialMin = 22
		rec.Findings = append(rec.Findings, fmt.Sprintf("Slow TLS handshake to Google (p50=%dms, p95=%dms) — raise TLS timeout to prevent handshake drops.", h2.TLS.P50Ms, h2.TLS.P95Ms))
	}
	if p95 >= 1200 || bestTTFB >= 700 {
		rec.Score -= 16
		rec.Findings = append(rec.Findings, fmt.Sprintf("High latency tail (TTFB p50=%dms, p95=%dms) — extend Dial/TLS/Header timeouts.", bestTTFB, p95))
	} else if bestTTFB >= 350 {
		rec.Score -= 8
	}
	if jitter >= 250 {
		rec.Score -= 15
		rec.Findings = append(rec.Findings, fmt.Sprintf("High jitter (%dms) — widen HTTP/2 Ping & WebSocket reconnect grace window.", jitter))
	}
	if h2.H2Downgraded {
		rec.Score -= 8
		preferH1 = true
		rec.Findings = append(rec.Findings, fmt.Sprintf("Proxy silently downgraded HTTP/2 to %s — enabling Prefer HTTP/1.1 avoids HTTP/2 stall loops.", h2.NegotiatedProto))
	}
	if h1.Samples > 0 && h1.SuccessRatePct >= h2.SuccessRatePct+15 {
		rec.Score -= 12
		preferH1 = true
		rec.Findings = append(rec.Findings, fmt.Sprintf("HTTP/1.1 succeeded %d%% vs HTTP/2 %d%% — recommend enabling Prefer HTTP/1.1.", h1.SuccessRatePct, h2.SuccessRatePct))
	} else if h1.Samples > 0 && h2.Succeeded > 0 && h1.Succeeded > 0 && h2.TTFB.P50Ms > h1.TTFB.P50Ms+350 {
		preferH1 = true
		rec.Findings = append(rec.Findings, fmt.Sprintf("HTTP/2 TTFB (%dms) lags HTTP/1.1 (%dms) significantly — Prefer HTTP/1.1 recommended.", h2.TTFB.P50Ms, h1.TTFB.P50Ms))
	}
	if chat.Tested {
		if chat.MTUSuspected {
			rec.Score -= 22
			preferH1 = true
			wantRetriesMin = 4
			rec.Findings = append(rec.Findings, fmt.Sprintf("12 KB chat-sized POST upload failed (%s) while small GET succeeded — likely TUN MTU fragmentation or DPI POST stall; Prefer HTTP/1.1 & retries recommended.", chat.PostError))
		} else if chat.PostOK && chat.PostUploadMs >= 2000 {
			rec.Score -= 8
			wantHdrMin = 50
			rec.Findings = append(rec.Findings, fmt.Sprintf("Slow 12 KB chat upload (%dms) — extend Header Timeout to avoid upload stalls.", chat.PostUploadMs))
		}
		if chat.LiveAIRequested {
			if chat.LiveAICompleted {
				rec.Findings = append(rec.Findings, fmt.Sprintf("Live AI stream (%s): TTFT %dms, %.1f tok/s (%d SSE chunks).", chat.LiveAIModel, chat.LiveAITTFTMs, chat.LiveAITokPerSec, chat.LiveAIChunks))
			} else if chat.LiveAIError != "" {
				rec.Findings = append(rec.Findings, "Live AI stream probe did not complete: "+chat.LiveAIError+".")
			}
		}
	}
	if stream.Mode == "real_vpn" && stream.Completed == 0 && stream.Error != "" {
		rec.Score -= 12
		rec.Findings = append(rec.Findings, "Real-VPN stream download failed ("+stream.Error+") — check proxy stability or bandwidth throttling.")
	} else if stream.Mode == "real_vpn" && stream.BandwidthKBps > 0 && stream.BandwidthKBps < 80 {
		rec.Score -= 10
		rec.Findings = append(rec.Findings, fmt.Sprintf("Low real-VPN stream bandwidth (%.1f KB/s) — enable Poor-Network Mode & extended timeouts.", stream.BandwidthKBps))
	}
	if stream.MidStreamDrops > 0 {
		rec.Score -= minInt(20, stream.MidStreamDrops*6)
		rec.Findings = append(rec.Findings, fmt.Sprintf("Mid-stream drops observed (%d drops, %d auto-recovered) — tighten SSE keepalive to 10-12s & extend WS grace.", stream.MidStreamDrops, stream.RetryRecovered))
	}
	if req.UseChaos && req.Chaos.BlackoutMs >= 3000 {
		rec.Score -= 12
		rec.Findings = append(rec.Findings, fmt.Sprintf("Simulated %dms half-open blackout — extend Header Timeout (>=65s) & WS Grace (>=60s).", req.Chaos.BlackoutMs))
	}
	if ws.Tested {
		if ws.Reachable {
			if !ws.ReconnectOk {
				rec.Score -= 12
				wantWSMin = 45
				rec.Findings = append(rec.Findings, "WebSocket reconnect failed after close — widen WebSocket grace window.")
			} else if ws.PingJitterMs >= 150 || ws.ReconnectMs >= 1200 {
				rec.Score -= 8
				wantWSMin = 35
				rec.Findings = append(rec.Findings, fmt.Sprintf("High WebSocket latency/jitter (ping p50=%dms, jitter=%dms, reconnect=%dms) — widen WS grace window.", ws.PingP50Ms, ws.PingJitterMs, ws.ReconnectMs))
			} else if ws.SimulatedDrops > 0 {
				rec.Findings = append(rec.Findings, fmt.Sprintf("WebSocket recovered after drop in %dms (ping p50=%dms, jitter=%dms).", ws.ReconnectMs, ws.PingP50Ms, ws.PingJitterMs))
			}
		} else if ws.SkippedReason != "" {
			rec.Findings = append(rec.Findings, "WebSocket probe note: "+ws.SkippedReason+".")
		}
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
			preferH1 = true
		}
	}

	if preferH1 {
		rec.RecommendedTuning.PreferHTTP1 = true
	}
	if wantDialMin > rec.RecommendedTuning.DialTimeoutSec {
		rec.RecommendedTuning.DialTimeoutSec = wantDialMin
	}
	if wantTLSMin > rec.RecommendedTuning.TLSTimeoutSec {
		rec.RecommendedTuning.TLSTimeoutSec = wantTLSMin
	}
	if wantHdrMin > rec.RecommendedTuning.HeaderTimeoutSec {
		rec.RecommendedTuning.HeaderTimeoutSec = wantHdrMin
	}
	if wantWSMin > rec.RecommendedTuning.WSGraceSec {
		rec.RecommendedTuning.WSGraceSec = wantWSMin
	}
	if wantRetriesMin > rec.RecommendedTuning.MaxRetries {
		rec.RecommendedTuning.MaxRetries = wantRetriesMin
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

func appendDNSFindings(rec *Recommendation, dns DNSSummary, h2 ProtoSummary) {
	if dns.DNSPoisoned {
		if dns.RealIP != "" {
			rec.Findings = append(rec.Findings, fmt.Sprintf("System DNS poisoned (%s); Encrypted %s resolved real Google IP %s (%dms).", dns.SystemIP, dns.DoHProvider, dns.RealIP, dns.DoHMs))
		} else {
			rec.Findings = append(rec.Findings, fmt.Sprintf("System DNS returned known poison sinkhole IP %s.", dns.SystemIP))
		}
		return
	}
	if dns.FakeIPDetected {
		realPart := "Encrypted DoH unavailable"
		if dns.RealIP != "" {
			realPart = fmt.Sprintf("Encrypted %s resolved real IP %s (%dms)", dns.DoHProvider, dns.RealIP, dns.DoHMs)
		}
		hopPart := ""
		if h2.TCPLocalHop && h2.EstimatedRTTMs > 0 {
			hopPart = fmt.Sprintf(" — TCP %dms is local TUN/proxy hop (est. real RTT ~%dms)", h2.TCP.P50Ms, h2.EstimatedRTTMs)
		}
		rec.Findings = append(rec.Findings, fmt.Sprintf("Fake-IP DNS pool detected (OS returned %s; %s)%s.", dns.SystemIP, realPart, hopPart))
	} else if dns.LocalProxyHop && h2.EstimatedRTTMs > 0 {
		rec.Findings = append(rec.Findings, fmt.Sprintf("Local proxy hop detected (TCP %dms vs TLS %dms) — estimated real RTT to Google ~%dms.", h2.TCP.P50Ms, h2.TLS.P50Ms, h2.EstimatedRTTMs))
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

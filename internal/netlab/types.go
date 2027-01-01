// Package netlab provides shared multi-stage network diagnostics, encrypted DNS/Fake-IP
// detection, HTTP/2 vs HTTP/1.1 probing, chat-shaped MTU tests, sustained stream and
// WebSocket resilience probes, optional loopback chaos simulation, and auto-tuning analysis
// reused across both Desktop/Server Gateway and Enterprise Hub.
package netlab

import (
	"context"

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

// BenchRequest configures a multi-stage network and resilience stress test.
type BenchRequest struct {
	Samples           int         `json:"samples"`
	TimeoutSec        int         `json:"timeoutSec"`
	UseChaos          bool        `json:"useChaos"`
	Chaos             ChaosConfig `json:"chaos"`
	IncludeH2Compare  bool        `json:"includeH2Compare"`
	IncludeStreamTest bool        `json:"includeStreamTest"`
	IncludeWSProbe    bool        `json:"includeWSProbe"`
	IncludeChatProbe  *bool       `json:"includeChatProbe,omitempty"`
	IncludeLiveAIChat bool        `json:"includeLiveAIChat"`
	StreamBytesKB     int         `json:"streamBytesKB"`

	// Test-only injectable hooks (honored exclusively when ANTIGRAVITY_TEST=1).
	TestTargetURL string `json:"testTargetUrl,omitempty"`
	TestDoHURL    string `json:"testDoHUrl,omitempty"`
	TestStreamURL string `json:"testStreamUrl,omitempty"`
	TestWSURL     string `json:"testWsUrl,omitempty"`
	TestSystemIP  string `json:"testSystemIp,omitempty"`
	TestControlIP string `json:"testControlIp,omitempty"`
}

// LatencyStats summarizes latency distribution across probe samples.
type LatencyStats struct {
	MinMs    int `json:"minMs"`
	P50Ms    int `json:"p50Ms"`
	P95Ms    int `json:"p95Ms"`
	MaxMs    int `json:"maxMs"`
	JitterMs int `json:"jitterMs"`
}

// DNSSummary captures OS DNS vs Encrypted DNS (DoH) resolution and 4-signal Fake-IP diagnostics.
type DNSSummary struct {
	TargetHost         string   `json:"targetHost"`
	SystemIP           string   `json:"systemIp,omitempty"`
	SystemIPv6         string   `json:"systemIpv6,omitempty"`
	ControlHost        string   `json:"controlHost,omitempty"`
	ControlIP          string   `json:"controlIp,omitempty"`
	DoHProvider        string   `json:"dohProvider,omitempty"`
	DoHMs              int      `json:"dohMs"`
	RealIP             string   `json:"realIp,omitempty"`
	RealIPs            []string `json:"realIps,omitempty"`
	RealIPv6           string   `json:"realIpv6,omitempty"`
	DoHError           string   `json:"dohError,omitempty"`
	FakeIPDetected     bool     `json:"fakeIpDetected"`
	FakeIPReasons      []string `json:"fakeIpReasons,omitempty"`
	DNSPoisoned        bool     `json:"dnsPoisoned"`
	LocalProxyHop      bool     `json:"localProxyHop"`
	IPv6Supported      bool     `json:"ipv6Supported"`
	IPv6Blackhole      bool     `json:"ipv6Blackhole"`
	EstimatedRealRTTMs int      `json:"estimatedRealRttMs,omitempty"`
}

// ProtoSummary compares HTTP/2 vs HTTP/1.1 stability, negotiated protocol, and cold vs warm TTFB.
type ProtoSummary struct {
	Samples               int          `json:"samples"`
	Succeeded             int          `json:"succeeded"`
	SuccessRatePct        int          `json:"successRatePct"`
	PreHeaderDrops        int          `json:"preHeaderDrops"`
	ProxyOrUpstreamErrors int          `json:"proxyOrUpstreamErrors"`
	GeoBlocked            bool         `json:"geoBlocked"`
	NegotiatedProto       string       `json:"negotiatedProto,omitempty"`
	H2Downgraded          bool         `json:"h2Downgraded"`
	TCPLocalHop           bool         `json:"tcpLocalHop"`
	EstimatedRTTMs        int          `json:"estimatedRttMs,omitempty"`
	StatusCodes           []int        `json:"statusCodes,omitempty"`
	TCP                   LatencyStats `json:"tcp"`
	TLS                   LatencyStats `json:"tls"`
	TTFB                  LatencyStats `json:"ttfb"`
	WarmTTFB              LatencyStats `json:"warmTtfb"`
	Errors                []string     `json:"errors,omitempty"`
}

// ChatProbeSummary tests realistic chat-sized JSON POST uploads (MTU/DPI/H2 flow control) and optional live AI stream turns.
type ChatProbeSummary struct {
	Tested           bool    `json:"tested"`
	PostBytes        int     `json:"postBytes"`
	PostUploadMs     int     `json:"postUploadMs"`
	PostStatus       int     `json:"postStatus"`
	PostProto        string  `json:"postProto,omitempty"`
	PostOK           bool    `json:"postOk"`
	MTUSuspected     bool    `json:"mtuSuspected"`
	GeoBlocked       bool    `json:"geoBlocked"`
	PostError        string  `json:"postError,omitempty"`
	LiveAIRequested  bool    `json:"liveAiRequested"`
	LiveAICompleted  bool    `json:"liveAiCompleted"`
	LiveAIModel      string  `json:"liveAiModel,omitempty"`
	LiveAITTFTMs     int     `json:"liveAiTtftMs,omitempty"`
	LiveAIDurationMs int     `json:"liveAiDurationMs,omitempty"`
	LiveAIChunks     int     `json:"liveAiChunks,omitempty"`
	LiveAITokPerSec  float64 `json:"liveAiTokPerSec,omitempty"`
	LiveAIError      string  `json:"liveAiError,omitempty"`
}

// StreamSummary captures sustained streaming endurance and retry recovery metrics.
type StreamSummary struct {
	Mode           string  `json:"mode,omitempty"`
	TargetHost     string  `json:"targetHost,omitempty"`
	Attempted      int     `json:"attempted"`
	Completed      int     `json:"completed"`
	MidStreamDrops int     `json:"midStreamDrops"`
	RetryRecovered int     `json:"retryRecovered"`
	BandwidthKBps  float64 `json:"bandwidthKBps"`
	ChunkJitterMs  int     `json:"chunkJitterMs"`
	TotalBytes     int64   `json:"totalBytes"`
	DurationMs     int64   `json:"durationMs"`
	Error          string  `json:"error,omitempty"`
}

// WSSummary captures WebSocket handshake, ping jitter, and reconnect recovery latency.
type WSSummary struct {
	Tested         bool   `json:"tested"`
	Mode           string `json:"mode,omitempty"`
	TargetHost     string `json:"targetHost,omitempty"`
	Reachable      bool   `json:"reachable"`
	SkippedReason  string `json:"skippedReason,omitempty"`
	HandshakeMs    int    `json:"handshakeMs"`
	PingP50Ms      int    `json:"pingP50Ms"`
	PingJitterMs   int    `json:"pingJitterMs"`
	ReconnectOk    bool   `json:"reconnectOk"`
	ReconnectMs    int    `json:"reconnectMs"`
	SimulatedDrops int    `json:"simulatedDrops"`
	Error          string `json:"error,omitempty"`
}

// Recommendation holds auto-analyzed tuning values and plain-English reasoning.
type Recommendation struct {
	Score             int                  `json:"score"`
	Grade             string               `json:"grade"`
	Headline          string               `json:"headline"`
	Findings          []string             `json:"findings"`
	ResilientNetwork  bool                 `json:"resilientNetwork"`
	RecommendedTuning egress.NetworkTuning `json:"recommendedTuning"`
}

// Report is the complete benchmark result returned to Network & Proxy UIs.
type Report struct {
	OK             bool                `json:"ok"`
	RanAt          int64               `json:"ranAt"`
	DurationMs     int64               `json:"durationMs"`
	RouteLabel     string              `json:"routeLabel"`
	UsedChaos      bool                `json:"usedChaos"`
	ChaosPreset    string              `json:"chaosPreset,omitempty"`
	Diag           netprobe.DiagResult `json:"diag"`
	DNS            DNSSummary          `json:"dns"`
	HTTP2          ProtoSummary        `json:"http2"`
	HTTP1          ProtoSummary        `json:"http1"`
	ChatProbe      ChatProbeSummary    `json:"chatProbe"`
	Stream         StreamSummary       `json:"stream"`
	WebSocket      WSSummary           `json:"websocket"`
	Recommendation Recommendation      `json:"recommendation"`
}

// RunOptions wires host-specific proxy, diagnostics, stage progress, and optional live AI probe callbacks.
type RunOptions struct {
	// BaseProxy is "direct", "auto", or an explicit http/https/socks5/socks5h proxy URL.
	BaseProxy string
	// RouteLabel is a redacted display label for the tested route.
	RouteLabel string
	// LiveChaosURL is an optional already-running loopback chaos proxy URL (Desktop/Gateway only).
	LiveChaosURL string
	// LiveChaosCfg is the config of LiveChaosURL when LiveChaosURL != "".
	LiveChaosCfg *ChaosConfig
	// DiagFn computes host connectivity preflight diagnostics.
	DiagFn func(ctx context.Context) netprobe.DiagResult
	// LiveAIFn executes an optional live AI stream turn probe when BenchRequest.IncludeLiveAIChat is true.
	LiveAIFn func(ctx context.Context, out *ChatProbeSummary)
	// OnStage receives progress stage updates (step, total, description).
	OnStage func(step, total int, stage string)
}

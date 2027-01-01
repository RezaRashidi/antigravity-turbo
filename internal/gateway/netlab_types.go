package gateway

import (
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

// NetLabLatencyStats summarizes latency distribution across probe samples.
type NetLabLatencyStats struct {
	MinMs    int `json:"minMs"`
	P50Ms    int `json:"p50Ms"`
	P95Ms    int `json:"p95Ms"`
	MaxMs    int `json:"maxMs"`
	JitterMs int `json:"jitterMs"`
}

// NetLabDNSSummary captures OS DNS vs Encrypted DNS (DoH) resolution and 4-signal Fake-IP diagnostics.
type NetLabDNSSummary struct {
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

// NetLabProtoSummary compares HTTP/2 vs HTTP/1.1 stability, real negotiated protocol, and cold vs warm TTFB.
type NetLabProtoSummary struct {
	Samples               int                `json:"samples"`
	Succeeded             int                `json:"succeeded"`
	SuccessRatePct        int                `json:"successRatePct"`
	PreHeaderDrops        int                `json:"preHeaderDrops"`
	ProxyOrUpstreamErrors int                `json:"proxyOrUpstreamErrors"`
	GeoBlocked            bool               `json:"geoBlocked"`
	NegotiatedProto       string             `json:"negotiatedProto,omitempty"`
	H2Downgraded          bool               `json:"h2Downgraded"`
	TCPLocalHop           bool               `json:"tcpLocalHop"`
	EstimatedRTTMs        int                `json:"estimatedRttMs,omitempty"`
	StatusCodes           []int              `json:"statusCodes,omitempty"`
	TCP                   NetLabLatencyStats `json:"tcp"`
	TLS                   NetLabLatencyStats `json:"tls"`
	TTFB                  NetLabLatencyStats `json:"ttfb"`
	WarmTTFB              NetLabLatencyStats `json:"warmTtfb"`
	Errors                []string           `json:"errors,omitempty"`
}

// NetLabChatProbeSummary tests realistic chat-sized JSON POST uploads (MTU/DPI/H2 flow control) and optional live AI stream turns.
type NetLabChatProbeSummary struct {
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

// NetLabStreamSummary captures sustained streaming endurance and retry recovery metrics.
type NetLabStreamSummary struct {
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

// NetLabWSSummary captures WebSocket handshake, ping jitter, and reconnect recovery latency.
type NetLabWSSummary struct {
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
	OK             bool                   `json:"ok"`
	RanAt          int64                  `json:"ranAt"`
	DurationMs     int64                  `json:"durationMs"`
	RouteLabel     string                 `json:"routeLabel"`
	UsedChaos      bool                   `json:"usedChaos"`
	ChaosPreset    string                 `json:"chaosPreset,omitempty"`
	Diag           netprobe.DiagResult    `json:"diag"`
	DNS            NetLabDNSSummary       `json:"dns"`
	HTTP2          NetLabProtoSummary     `json:"http2"`
	HTTP1          NetLabProtoSummary     `json:"http1"`
	ChatProbe      NetLabChatProbeSummary `json:"chatProbe"`
	Stream         NetLabStreamSummary    `json:"stream"`
	WebSocket      NetLabWSSummary        `json:"websocket"`
	Recommendation NetLabRecommendation   `json:"recommendation"`
}

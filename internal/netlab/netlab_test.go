package netlab

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
)

func TestRunBenchmarkFakeIPDoHChatAndAnalyze(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")

	dohSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		_, _ = io.WriteString(w, `{"Answer":[{"type":1,"data":"142.250.180.14"}]}`)
	}))
	defer dohSrv.Close()

	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	up.EnableHTTP2 = true
	up.StartTLS()
	defer up.Close()

	stages := 0
	liveAICalled := false
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	includeChat := true
	rep := RunBenchmark(ctx, BenchRequest{
		Samples:           3,
		TimeoutSec:        5,
		IncludeH2Compare:  true,
		IncludeChatProbe:  &includeChat,
		IncludeStreamTest: true,
		IncludeWSProbe:    true,
		IncludeLiveAIChat: true,
		StreamBytesKB:     16,
		TestTargetURL:     up.URL,
		TestDoHURL:        dohSrv.URL,
		TestSystemIP:      "198.18.19.26",
		TestControlIP:     "198.18.19.99",
	}, RunOptions{
		BaseProxy:  "direct",
		RouteLabel: "DIRECT",
		OnStage:    func(step, total int, stage string) { stages++ },
		LiveAIFn: func(_ context.Context, out *ChatProbeSummary) {
			liveAICalled = true
			out.LiveAIModel = "gemini-2.5-flash"
			out.LiveAICompleted = true
			out.LiveAITTFTMs = 120
			out.LiveAIChunks = 4
			out.LiveAITokPerSec = 42.5
		},
	})

	if !rep.OK {
		t.Fatalf("expected rep.OK=true, got %+v", rep)
	}
	if stages < 4 {
		t.Fatalf("expected 4 progress stages, got %d", stages)
	}
	if !liveAICalled || !rep.ChatProbe.LiveAICompleted {
		t.Fatalf("expected live AI probe callback completed, got %+v", rep.ChatProbe)
	}
	if !rep.DNS.FakeIPDetected || rep.DNS.RealIP != "142.250.180.14" {
		t.Fatalf("expected Fake-IP detected with DoH real IP 142.250.180.14, got %+v", rep.DNS)
	}
	if rep.HTTP2.Succeeded != 3 || rep.HTTP1.Succeeded != 3 {
		t.Fatalf("expected 3/3 H2 and H1 probes succeeded, got h2=%+v h1=%+v", rep.HTTP2, rep.HTTP1)
	}
	if !rep.ChatProbe.PostOK || rep.ChatProbe.PostBytes != 12*1024 {
		t.Fatalf("expected 12KB chat POST OK, got %+v", rep.ChatProbe)
	}
}

func TestAnalyzeReportGradesAndHelpers(t *testing.T) {
	if !IsLoopbackHost("127.0.0.1:42000") || !IsLoopbackHost("localhost") || IsLoopbackHost("example.org") {
		t.Fatal("IsLoopbackHost classification mismatch")
	}
	presets := DefaultChaosPresets()
	if len(presets) < 5 {
		t.Fatalf("expected >=5 presets, got %d", len(presets))
	}
	geo := AnalyzeReport(
		netprobe.DiagResult{State: netprobe.DiagVPNTunnelDown},
		DNSSummary{SystemIP: "10.10.34.35", DNSPoisoned: true},
		ProtoSummary{Samples: 3, GeoBlocked: true},
		ProtoSummary{},
		ChatProbeSummary{},
		StreamSummary{},
		WSSummary{},
		BenchRequest{},
	)
	if geo.Grade != "Blocked" || !strings.Contains(geo.Headline, "403") {
		t.Fatalf("expected Blocked grade on 403, got %+v", geo)
	}
}

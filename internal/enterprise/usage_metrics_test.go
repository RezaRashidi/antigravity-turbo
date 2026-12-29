package enterprise

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestComputeTurnSpeeds_BufferedBurstUsesE2E(t *testing.T) {
	// Real outlier from production DB: genMs=30ms previously reported 64,200 tok/s.
	e2e, dec := computeTurnSpeeds(1883, 43, 7686, 7716, true, false, 200)
	if e2e < 249 || e2e > 250 {
		t.Fatalf("expected buffer-safe e2e ~249.6 tok/s, got %.1f", e2e)
	}
	if dec != 0 {
		t.Fatalf("expected decode tok/s suppressed when genMs < 500ms, got %.1f", dec)
	}

	e2eOK, decOK := computeTurnSpeeds(900, 100, 2000, 10000, true, false, 200)
	if e2eOK != 100.0 || decOK != 125.0 {
		t.Fatalf("expected e2e=100.0 dec=125.0, got e2e=%.1f dec=%.1f", e2eOK, decOK)
	}
}

func TestUsageKPIs_ConcurrentStreamsAndBackfill(t *testing.T) {
	store, _, _, _, _ := setupTestEnv(t)
	h := &Hub{store: store}
	ctx := context.Background()

	u, err := h.store.CreateUser(ctx, CreateUserInput{
		Username:    "alice",
		DisplayName: "Alice",
		Password:    "StrongPassphrase!2026",
		UseBaseline: true,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	now := time.Now().UTC()
	insert := func(model string, out, th, ttft, dur int64, oldTPS float64, status, aborted int, end time.Time) {
		t.Helper()
		_, err := h.store.writerDB.ExecContext(ctx, `
			INSERT INTO enterprise_usage_ledger (
				user_id, token_id, model_id, family, input_tokens, output_tokens, thoughts_tokens,
				effective_tokens, ttft_ms, duration_ms, tok_per_sec, upstream_account, status_code, aborted, created_at
			) VALUES (?, 't1', ?, 'gemini', 1000, ?, ?, 1000, ?, ?, ?, 'up@example.com', ?, ?, ?)
		`, u.ID, model, out, th, ttft, dur, oldTPS, status, aborted, end.Format(time.RFC3339Nano))
		if err != nil {
			t.Fatalf("insert ledger: %v", err)
		}
	}

	// 3 overlapping concurrent streams, each genuinely 100 tok/s for 10s (1000 tokens each).
	insert("gemini-4-neon-high", 900, 100, 2000, 10000, 64200, 200, 0, now)
	insert("gemini-4-neon-high", 950, 50, 2500, 10000, 58039, 200, 0, now.Add(-1*time.Second))
	insert("gemini-4-neon-high", 800, 200, 3000, 10000, 38193, 200, 0, now.Add(-2*time.Second))
	// Noisy rows that must not distort KPIs when exclude_utility=true.
	insert("tab_flash_lite_preview", 500, 0, 100, 200, 2500, 200, 0, now)
	insert("gemini-4-neon-high", 500, 0, 100, 150, 3333, 200, 1, now)
	insert("gemini-4-neon-high", 500, 0, 100, 150, 3333, 500, 0, now)

	// Re-run backfill migration cleanly (reset marker first to simulate upgrade from older DB).
	_, _ = h.store.writerDB.ExecContext(ctx, `DELETE FROM enterprise_schema_migrations WHERE id = 'speed_e2e_v1'`)
	migrateUsageSpeedTelemetry(ctx, h.store.writerDB)
	var fixedTPS float64
	_ = h.store.readerDB.QueryRowContext(ctx, `SELECT tok_per_sec FROM enterprise_usage_ledger WHERE model_id='gemini-4-neon-high' AND status_code=200 AND aborted=0 LIMIT 1`).Scan(&fixedTPS)
	if fixedTPS != 100.0 {
		t.Fatalf("expected backfilled tok_per_sec=100.0, got %.1f", fixedTPS)
	}

	stats := h.querySpeedAndConcurrencyKPIs(ctx, "WHERE 1=1", nil, true)
	if stats.E2ETokPerSec != 100.0 {
		t.Fatalf("expected concurrent E2E speed 100.0 (no 3x inflation), got %.1f", stats.E2ETokPerSec)
	}
	if stats.PeakConcurrent != 3 {
		t.Fatalf("expected peak concurrent 3, got %d", stats.PeakConcurrent)
	}
	if stats.P50TTFTMs != 2500 {
		t.Fatalf("expected p50 TTFT 2500ms, got %.0f", stats.P50TTFTMs)
	}
	if stats.SampleCount != 3 {
		t.Fatalf("expected 3 clean non-tab samples, got %d", stats.SampleCount)
	}
	if stats.ByModel["tab_flash_lite_preview"].E2ETokPerSec != 2500 {
		t.Fatalf("expected tab model still present in by_model map, got %+v", stats.ByModel["tab_flash_lite_preview"])
	}
}

func TestLiveStreamsSnapshot_LiveSpeedAndKeepaliveTTFT(t *testing.T) {
	ctx := context.Background()
	stream := strings.Join([]string{
		": keepalive ping",
		"",
		`data: {"response":{"candidates":[{"content":{"parts":[{"text":"Hello world, this is streaming output text!"}]}}]}}`,
		"",
		`data: {"response":{"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":12,"thoughtsTokenCount":3}}}`,
		"",
	}, "\n") + "\n"
	rec := httptest.NewRecorder()
	start := time.Now().Add(-150 * time.Millisecond)
	var seenProgress bool
	var gotTok int64
	res := CopySSEAndMeterFromWithProgress(ctx, rec, strings.NewReader(stream), start, func(b, est int64, exact, hasContent bool) {
		if hasContent {
			seenProgress = true
			gotTok = est
		}
	})
	if !seenProgress || gotTok <= 0 {
		t.Fatalf("expected live progress callback with positive est tokens, seen=%v tok=%d", seenProgress, gotTok)
	}
	if res.TTFTMs < 100 {
		t.Fatalf("expected TTFTMs >= 100ms relative to start, got %d", res.TTFTMs)
	}

	qe := &QuotaEngine{users: map[string]*userQuotaState{}, nowFn: func() time.Time { return start.Add(10 * time.Second) }}
	st := qe.getOrCreateUserState("u1")
	st.activeStreams = 3
	st.liveStreams = map[uint64]LiveStreamInfo{
		1: {UserID: "u1", Username: "a", ModelID: "m", StartedAt: start.Format(time.RFC3339Nano), EstTokens: 1000, firstContentAt: start.Add(1 * time.Second), lastChunkAt: start.Add(9 * time.Second)},
		2: {UserID: "u1", Username: "b", ModelID: "m", StartedAt: start.Format(time.RFC3339Nano), EstTokens: 1000, firstContentAt: start.Add(1 * time.Second), lastChunkAt: start.Add(9 * time.Second)},
		3: {UserID: "u1", Username: "c", ModelID: "m", StartedAt: start.Format(time.RFC3339Nano), firstContentAt: time.Time{}},
	}
	total, _, _, details := qe.ActiveStreamsSnapshot()
	if total != 3 || len(details) != 3 {
		t.Fatalf("expected 3 live streams, got total=%d details=%d", total, len(details))
	}
	var sumTPS float64
	var waiting int
	for _, d := range details {
		if d.WaitingContent {
			waiting++
		} else {
			sumTPS += d.LiveTokPerSec
		}
	}
	if waiting != 1 || sumTPS < 195 || sumTPS > 205 {
		t.Fatalf("expected 1 waiting stream and ~200 tok/s combined live speed, got waiting=%d sumTPS=%.1f", waiting, sumTPS)
	}

	// Short 2-char chunk must yield estTokens >= 1 (never 0) and attemptStartAt must anchor live speed.
	rec2 := httptest.NewRecorder()
	var shortTok int64
	CopySSEAndMeterFromWithProgress(ctx, rec2, strings.NewReader("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Hi\"}]}}]}}\n\n"), start, func(_, est int64, _, hasContent bool) {
		if hasContent {
			shortTok = est
		}
	})
	if shortTok != 1 {
		t.Fatalf("expected short 2-char chunk estTokens=1, got %d", shortTok)
	}
	st.liveStreams[1] = LiveStreamInfo{
		UserID: "u1", Username: "a", ModelID: "m",
		StartedAt:      start.Format(time.RFC3339Nano),
		attemptStartAt: start.Add(5 * time.Second),
		EstTokens:      500,
		firstContentAt: start.Add(6 * time.Second),
		lastChunkAt:    start.Add(9 * time.Second),
	}
	_, _, _, det2 := qe.ActiveStreamsSnapshot()
	for _, d := range det2 {
		if d.Username == "a" && (d.LiveTokPerSec != 100.0 || d.TTFTMs != 1000) {
			t.Fatalf("expected retry-anchored speed=100.0 & TTFT=1000ms, got speed=%.1f ttft=%d", d.LiveTokPerSec, d.TTFTMs)
		}
	}
}

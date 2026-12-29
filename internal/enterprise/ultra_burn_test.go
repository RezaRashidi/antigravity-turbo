package enterprise

import (
	"context"
	"testing"
	"time"
)

func TestIsTehranBusinessHours(t *testing.T) {
	// Asia/Tehran is permanently UTC+03:30 (10:00 IRST = 06:30 UTC, 18:00 IRST = 14:30 UTC).
	cases := []struct {
		utc  string
		want bool
	}{
		{"2026-12-29T06:29:59Z", false}, // 09:59:59 Tehran
		{"2026-12-29T06:30:00Z", true},  // 10:00:00 Tehran
		{"2026-12-29T10:00:00Z", true},  // 13:30:00 Tehran
		{"2026-12-29T14:29:59Z", true},  // 17:59:59 Tehran
		{"2026-12-29T14:30:00Z", false}, // 18:00:00 Tehran
		{"2026-12-29T20:00:00Z", false}, // 23:30:00 Tehran
	}
	for _, tc := range cases {
		tm, err := time.Parse(time.RFC3339, tc.utc)
		if err != nil {
			t.Fatal(err)
		}
		if got := isTehranBusinessHours(tm); got != tc.want {
			t.Fatalf("utc=%s: got %v, want %v", tc.utc, got, tc.want)
		}
	}
}

func TestComputeUltraBurnReport_WeeklyResetAndJitterAndConfidence(t *testing.T) {
	store, _, _, _, _ := setupTestEnv(t)
	h := &Hub{store: store}
	ctx := context.Background()

	u, err := store.CreateUser(ctx, CreateUserInput{
		Username: "reza", DisplayName: "Reza", Password: "StrongPassphrase!2026", UseBaseline: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	insSnap := func(win, resetAt string, rem float64, inT, cT, effT int64, at string) {
		t.Helper()
		_, err := store.writerDB.ExecContext(ctx, `
			INSERT INTO enterprise_upstream_quota_snapshots (
				account_id, email, family, window, remaining_frac, reset_at,
				sum_input_tokens, sum_cached_tokens, sum_effective_tokens, recorded_at
			) VALUES ('up1', 'ultra@example.com', 'gemini', ?, ?, ?, ?, ?, ?, ?)
		`, win, rem, resetAt, inT, cT, effT, at)
		if err != nil {
			t.Fatal(err)
		}
	}
	insCost := func(usd float64, at string) {
		t.Helper()
		_, err := store.writerDB.ExecContext(ctx, `
			INSERT INTO enterprise_usage_ledger (
				user_id, token_id, model_id, family, input_tokens, output_tokens, effective_tokens, cost_usd_display, upstream_account_id, upstream_account, status_code, created_at
			) VALUES (?, 't1', 'gemini-4-neon-high', 'gemini', 1000, 100, 1000, ?, 'up1', 'ultra@example.com', 200, ?)
		`, u.ID, usd, at)
		if err != nil {
			t.Fatal(err)
		}
	}

	// 1. Weekly segment resets UP (94.21% -> 100.00%) on the SAME reset_at timestamp!
	insSnap("weekly", "2027-01-04T09:33:08Z", 0.9441, 9_000_000, 8_000_000, 13_000_000, "2026-12-28T19:39:57Z")
	insSnap("weekly", "2027-01-04T09:33:08Z", 0.9421, 19_000_000, 18_000_000, 22_000_000, "2026-12-28T20:41:07Z")
	// Post-reset monotonic weekly segment with small +0.5% upward bounce:
	insSnap("weekly", "2027-01-04T09:33:08Z", 1.0000, 20_000_000, 19_000_000, 22_000_000, "2026-12-29T06:31:07Z")
	insSnap("weekly", "2027-01-04T09:33:08Z", 0.9800, 90_000_000, 85_000_000, 90_000_000, "2026-12-29T08:31:07Z")
	insSnap("weekly", "2027-01-04T09:33:08Z", 0.9850, 110_000_000, 104_000_000, 110_000_000, "2026-12-29T08:41:07Z")
	insSnap("weekly", "2027-01-04T09:33:08Z", 0.9650, 170_000_000, 162_000_000, 162_000_000, "2026-12-29T11:36:33Z")
	insCost(35.0, "2026-12-29T09:00:00Z")

	// 2. High-confidence 5h segment (10% drop, 5 samples):
	for i, rem := range []float64{1.00, 0.98, 0.96, 0.93, 0.90} {
		insSnap("5h", "2026-12-29T11:28:11Z", rem, int64(i*35_000_000), int64(i*33_000_000), int64(i*30_000_000), time.Date(2026, 12, 29, 6, 30+i*30, 0, 0, time.UTC).Format(time.RFC3339))
	}
	// 3. Low-confidence 5h segment (0.2% drop, 2 samples) — must NOT enter capacity summary.
	insSnap("5h", "2026-12-28T19:33:08Z", 0.8470, 5_000_000, 4_500_000, 9_000_000, "2026-12-28T19:19:57Z")
	insSnap("5h", "2026-12-28T19:33:08Z", 0.8450, 8_000_000, 7_500_000, 12_000_000, "2026-12-28T19:29:57Z")

	segs, summary := h.computeUltraBurnReport(ctx, time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC))
	foundWeekly := false
	foundLow := false
	for _, s := range segs {
		if s["window"] == "weekly" && s["gross_drop_pct"].(float64) >= 3.5 {
			foundWeekly = true
			if s["net_drop_pct"].(float64) != 3.5 || s["gross_drop_pct"].(float64) != 4.0 {
				t.Fatalf("unexpected weekly net/gross drop: net=%v gross=%v", s["net_drop_pct"], s["gross_drop_pct"])
			}
			if s["confidence"] != "medium" {
				t.Fatalf("expected medium confidence for 4%% weekly drop, got %v", s["confidence"])
			}
		}
		if s["window"] == "5h" && s["gross_drop_pct"].(float64) < 0.5 {
			foundLow = true
			if s["confidence"] != "low" {
				t.Fatalf("expected low confidence for 0.2%% drop, got %v", s["confidence"])
			}
		}
	}
	if !foundWeekly || !foundLow {
		t.Fatalf("expected both weekly post-reset segment and low-conf 5h segment, segs=%+v", segs)
	}
	if len(summary) != 1 {
		t.Fatalf("expected 1 summary row, got %d (%+v)", len(summary), summary)
	}
	s5 := summary[0]["window_5h"].(map[string]any)
	sw := summary[0]["window_weekly"].(map[string]any)
	if s5["segment_count"].(int) != 1 || s5["est_100pct_eff_gross"].(int64) != 1_200_000_000 {
		t.Fatalf("expected 5h summary excluding low-conf (1.2B eff), got %+v", s5)
	}
	if sw["est_100pct_eff_gross"].(int64) != 3_500_000_000 {
		t.Fatalf("expected weekly gross summary 3.5B eff, got %+v", sw)
	}
	if summary[0]["ratio_weekly_to_5h"].(float64) != 2.9 {
		t.Fatalf("expected weekly/5h ratio 2.9, got %v", summary[0]["ratio_weekly_to_5h"])
	}
}

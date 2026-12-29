package enterprise

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
)

type speedKPIStats struct {
	E2ETokPerSec    float64
	DecodeTokPerSec float64
	AvgTTFTMs       float64
	P50TTFTMs       float64
	SampleCount     int64
	PeakConcurrent  int
	AvgConcurrent   float64
	ByModel         map[string]groupSpeedStat
	ByUpstream      map[string]groupSpeedStat
}

type groupSpeedStat struct {
	E2ETokPerSec float64
	P50TTFTMs    float64
}

func isUtilityModelID(modelID string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(modelID)), "tab_")
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

// computeTurnSpeeds computes buffer-safe E2E output speed and optional decode speed (only when genMs >= 500ms).
func computeTurnSpeeds(outTok, thinkTok, ttftMs, durationMs int64, isStream, aborted bool, statusCode int) (e2eTPS, decodeTPS float64) {
	totalOut := outTok + thinkTok
	if totalOut <= 0 || durationMs <= 0 {
		return 0, 0
	}
	e2eTPS = round1(float64(totalOut) * 1000.0 / float64(durationMs))
	if isStream && !aborted && statusCode == http.StatusOK && ttftMs > 0 {
		if genMs := durationMs - ttftMs; genMs >= 500 {
			decodeTPS = round1(float64(totalOut) * 1000.0 / float64(genMs))
		}
	}
	return e2eTPS, decodeTPS
}

func calcMedianInt64(vals []int64) float64 {
	n := len(vals)
	if n == 0 {
		return 0
	}
	sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
	if n%2 == 1 {
		return float64(vals[n/2])
	}
	return float64(vals[n/2-1]+vals[n/2]) / 2.0
}

func sweepPeakConcurrent(rows []struct {
	end time.Time
	dur int64
	cAt int
}) (peak int, avg float64) {
	if len(rows) == 0 {
		return 0, 0
	}
	type ev struct {
		t time.Time
		d int
	}
	events := make([]ev, 0, len(rows)*2)
	sumC := 0
	hasExplicit := false
	for _, r := range rows {
		if r.cAt > 0 {
			hasExplicit = true
			if r.cAt > peak {
				peak = r.cAt
			}
			sumC += r.cAt
		}
		if r.dur > 0 && !r.end.IsZero() {
			start := r.end.Add(-time.Duration(r.dur) * time.Millisecond)
			events = append(events, ev{t: start, d: 1}, ev{t: r.end, d: -1})
		}
	}
	if len(events) > 0 {
		sort.Slice(events, func(i, j int) bool {
			if !events[i].t.Equal(events[j].t) {
				return events[i].t.Before(events[j].t)
			}
			return events[i].d < events[j].d
		})
		cur := 0
		for _, e := range events {
			cur += e.d
			if cur > peak {
				peak = cur
			}
		}
	}
	if hasExplicit {
		avg = round1(float64(sumC) / float64(len(rows)))
	}
	return peak, avg
}

func (h *Hub) querySpeedAndConcurrencyKPIs(ctx context.Context, where string, args []any, excludeUtility bool) speedKPIStats {
	stats := speedKPIStats{
		ByModel:    map[string]groupSpeedStat{},
		ByUpstream: map[string]groupSpeedStat{},
	}
	filtWhere := where
	if strings.TrimSpace(filtWhere) == "" {
		filtWhere = "WHERE 1=1"
	}
	filtWhere += " AND l.status_code = 200 AND l.aborted = 0 AND l.duration_ms > 0 AND (l.output_tokens + l.thoughts_tokens) > 0"
	kpiWhere := filtWhere
	if excludeUtility {
		kpiWhere += " AND l.model_id NOT LIKE 'tab_%'"
	}

	var sumOut, sumDur, sumDecOut, sumDecMs, sumTTFT, cntTTFT int64
	_ = h.store.readerDB.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(l.output_tokens + l.thoughts_tokens), 0),
		       COALESCE(SUM(l.duration_ms), 0),
		       COALESCE(SUM(CASE WHEN l.decode_tok_per_sec > 0 THEN l.output_tokens + l.thoughts_tokens ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN l.decode_tok_per_sec > 0 AND l.duration_ms > l.ttft_ms THEN l.duration_ms - l.ttft_ms ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN l.ttft_ms > 0 THEN l.ttft_ms ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN l.ttft_ms > 0 THEN 1 ELSE 0 END), 0)
		FROM enterprise_usage_ledger l
		JOIN enterprise_users u ON u.id = l.user_id
		`+kpiWhere, args...).Scan(&stats.SampleCount, &sumOut, &sumDur, &sumDecOut, &sumDecMs, &sumTTFT, &cntTTFT)
	if sumDur > 0 && sumOut > 0 {
		stats.E2ETokPerSec = round1(float64(sumOut) * 1000.0 / float64(sumDur))
	}
	if sumDecMs > 0 && sumDecOut > 0 {
		stats.DecodeTokPerSec = round1(float64(sumDecOut) * 1000.0 / float64(sumDecMs))
	}
	if cntTTFT > 0 {
		stats.AvgTTFTMs = math.Round(float64(sumTTFT) / float64(cntTTFT))
	}

	// Pull bounded recent rows for exact p50 TTFT, peak concurrency sweep-line, and per-group speed stats.
	rows, err := h.store.readerDB.QueryContext(ctx, `
		SELECT l.model_id, l.upstream_account, l.output_tokens + l.thoughts_tokens,
		       l.duration_ms, l.ttft_ms, l.concurrent_at_start, l.created_at
		FROM enterprise_usage_ledger l
		JOIN enterprise_users u ON u.id = l.user_id
		`+filtWhere+` ORDER BY l.created_at DESC LIMIT 5000`, args...)
	if err == nil {
		defer rows.Close()
		var kpiTTFTs []int64
		var concSamples []struct {
			end time.Time
			dur int64
			cAt int
		}
		type grpAcc struct {
			out, dur int64
			ttfts    []int64
		}
		modMap := map[string]*grpAcc{}
		upMap := map[string]*grpAcc{}
		for rows.Next() {
			var mod, up, ts string
			var outT, dur, ttft int64
			var cAt int
			if rows.Scan(&mod, &up, &outT, &dur, &ttft, &cAt, &ts) != nil {
				continue
			}
			isUtil := isUtilityModelID(mod)
			if !(excludeUtility && isUtil) {
				if ttft > 0 {
					kpiTTFTs = append(kpiTTFTs, ttft)
				}
				if len(concSamples) < 2000 {
					end, _ := time.Parse(time.RFC3339Nano, ts)
					if end.IsZero() {
						end, _ = time.Parse(time.RFC3339, ts)
					}
					concSamples = append(concSamples, struct {
						end time.Time
						dur int64
						cAt int
					}{end: end, dur: dur, cAt: cAt})
				}
			}
			if mod != "" {
				g := modMap[mod]
				if g == nil {
					g = &grpAcc{}
					modMap[mod] = g
				}
				g.out += outT
				g.dur += dur
				if ttft > 0 {
					g.ttfts = append(g.ttfts, ttft)
				}
			}
			if up != "" && !(excludeUtility && isUtil) {
				g := upMap[up]
				if g == nil {
					g = &grpAcc{}
					upMap[up] = g
				}
				g.out += outT
				g.dur += dur
				if ttft > 0 {
					g.ttfts = append(g.ttfts, ttft)
				}
			}
		}
		stats.P50TTFTMs = math.Round(calcMedianInt64(kpiTTFTs))
		stats.PeakConcurrent, stats.AvgConcurrent = sweepPeakConcurrent(concSamples)
		for k, g := range modMap {
			var e2e float64
			if g.dur > 0 && g.out > 0 {
				e2e = round1(float64(g.out) * 1000.0 / float64(g.dur))
			}
			stats.ByModel[k] = groupSpeedStat{E2ETokPerSec: e2e, P50TTFTMs: math.Round(calcMedianInt64(g.ttfts))}
		}
		for k, g := range upMap {
			var e2e float64
			if g.dur > 0 && g.out > 0 {
				e2e = round1(float64(g.out) * 1000.0 / float64(g.dur))
			}
			stats.ByUpstream[k] = groupSpeedStat{E2ETokPerSec: e2e, P50TTFTMs: math.Round(calcMedianInt64(g.ttfts))}
		}
	}
	return stats
}

// migrateUsageSpeedTelemetry runs a one-time idempotent backfill recomputing tok_per_sec as buffer-safe E2E speed.
func migrateUsageSpeedTelemetry(ctx context.Context, db *sql.DB) {
	_, _ = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS enterprise_schema_migrations (id TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`)
	var exists string
	if db.QueryRowContext(ctx, `SELECT id FROM enterprise_schema_migrations WHERE id = 'speed_e2e_v1'`).Scan(&exists) == nil {
		return
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()
	_, err1 := tx.ExecContext(ctx, `
		UPDATE enterprise_usage_ledger
		SET tok_per_sec = CASE
			WHEN duration_ms > 0 AND (output_tokens + thoughts_tokens) > 0
			THEN ROUND((output_tokens + thoughts_tokens) * 1000.0 / duration_ms, 1)
			ELSE 0
		END,
		decode_tok_per_sec = CASE
			WHEN status_code = 200 AND aborted = 0 AND ttft_ms > 0 AND (duration_ms - ttft_ms) >= 500 AND (output_tokens + thoughts_tokens) > 0
			THEN ROUND((output_tokens + thoughts_tokens) * 1000.0 / (duration_ms - ttft_ms), 1)
			ELSE 0
		END
	`)
	_, err2 := tx.ExecContext(ctx, `INSERT OR IGNORE INTO enterprise_schema_migrations (id, applied_at) VALUES ('speed_e2e_v1', ?)`, time.Now().UTC().Format(time.RFC3339))
	if err1 == nil && err2 == nil {
		_ = tx.Commit()
	}
}

func (h *Hub) queryUsageGroup(ctx context.Context, groupCol, where string, args []any) []map[string]any {
	out := make([]map[string]any, 0, 16)
	rows, err := h.store.readerDB.QueryContext(ctx, `
		SELECT `+groupCol+` AS k, COUNT(*), COALESCE(SUM(l.input_tokens),0), COALESCE(SUM(l.cache_read_tokens),0),
		       COALESCE(SUM(l.output_tokens),0), COALESCE(SUM(l.thoughts_tokens),0),
		       COALESCE(SUM(l.effective_tokens),0), COALESCE(SUM(l.cost_usd_display),0),
		       COALESCE(SUM(l.cache_savings_usd),0)
		FROM enterprise_usage_ledger l
		JOIN enterprise_users u ON u.id = l.user_id
		`+where+` GROUP BY k ORDER BY SUM(l.effective_tokens) DESC LIMIT 100`, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var reqs, inT, cT, outT, thT, effT int64
		var usd, sav float64
		if rows.Scan(&key, &reqs, &inT, &cT, &outT, &thT, &effT, &usd, &sav) == nil {
			hit := 0.0
			if inT > 0 {
				hit = round1(float64(cT) * 100.0 / float64(inT))
			}
			out = append(out, map[string]any{
				"key": key, "requests": reqs, "input_tokens": inT, "cache_read_tokens": cT,
				"cache_hit_pct": hit, "output_tokens": outT, "thoughts_tokens": thT,
				"effective_tokens": effT, "cost_usd_display": math.Round(usd*10000) / 10000,
				"cache_savings_usd": math.Round(sav*10000) / 10000,
			})
		}
	}
	return out
}

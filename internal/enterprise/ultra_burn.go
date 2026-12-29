package enterprise

import (
	"context"
	"math"
	"sort"
	"time"
)

type ultraSnapRow struct {
	accID, email, fam, win, resetAt, at string
	rem                                 float64
	sumIn, sumCache, sumEff             int64
}

func classifyBurnConfidence(grossDropPct float64, sampleCount int) string {
	if grossDropPct >= 5.0 && sampleCount >= 5 {
		return "high"
	}
	if grossDropPct >= 1.5 && sampleCount >= 3 {
		return "medium"
	}
	return "low"
}

func splitUltraSegments(list []ultraSnapRow) [][]ultraSnapRow {
	if len(list) == 0 {
		return nil
	}
	var segs [][]ultraSnapRow
	cur := []ultraSnapRow{list[0]}
	for i := 1; i < len(list); i++ {
		prev, next := list[i-1], list[i]
		// Collapse consecutive idle 100% snapshots (reset_at="") so only the latest 100% anchor precedes active burn.
		if prev.resetAt == "" && next.resetAt == "" {
			cur = []ultraSnapRow{next}
			continue
		}
		// Transition from active window back to idle (reset_at=""): close active segment and keep idle anchor.
		if prev.resetAt != "" && next.resetAt == "" {
			if len(cur) >= 2 {
				segs = append(segs, cur)
			}
			cur = []ultraSnapRow{next}
			continue
		}
		// Transition from idle 100% baseline (reset_at="") into first active burn snapshot (reset_at!=""):
		// keep the 100% baseline as segment start so the initial burn is never lost.
		if prev.resetAt == "" && next.resetAt != "" {
			if prev.rem >= 0.999 && next.rem < prev.rem && next.sumEff >= prev.sumEff {
				cur = append(cur, next)
			} else {
				cur = []ultraSnapRow{next}
			}
			continue
		}
		// Break segment on reset_at boundary, genuine reset/refresh (> +2% jump), or ledger window reset.
		if prev.resetAt != next.resetAt || (next.rem-prev.rem) > 0.02 || next.sumEff < prev.sumEff {
			if len(cur) >= 2 {
				segs = append(segs, cur)
			}
			cur = []ultraSnapRow{next}
			continue
		}
		cur = append(cur, next)
	}
	if len(cur) >= 2 {
		segs = append(segs, cur)
	}
	return segs
}

func (h *Hub) computeUltraBurnReport(ctx context.Context, since time.Time) ([]map[string]any, []map[string]any) {
	rows, err := h.store.readerDB.QueryContext(ctx, `
		SELECT account_id, email, family, window, remaining_frac, reset_at,
		       sum_input_tokens, sum_cached_tokens, sum_effective_tokens, recorded_at
		FROM enterprise_upstream_quota_snapshots
		WHERE recorded_at >= ?
		ORDER BY account_id, family, window, recorded_at ASC
		LIMIT 5000
	`, since.Format(time.RFC3339))
	if err != nil {
		return []map[string]any{}, []map[string]any{}
	}
	defer rows.Close()

	grouped := map[string][]ultraSnapRow{}
	for rows.Next() {
		var r ultraSnapRow
		if rows.Scan(&r.accID, &r.email, &r.fam, &r.win, &r.rem, &r.resetAt, &r.sumIn, &r.sumCache, &r.sumEff, &r.at) == nil {
			k := r.accID + "|" + r.fam + "|" + r.win
			grouped[k] = append(grouped[k], r)
		}
	}

	type winAgg struct {
		grossDrop, netDrop    float64
		deltaEff, deltaIn     int64
		deltaEffNet           int64
		deltaUSD, deltaUSDNet float64
		segCount, sampleCount int
		highCount, medCount   int
	}
	type famAgg struct {
		email, fam string
		w5h, wWeek winAgg
	}
	famMap := map[string]*famAgg{}
	segments := make([]map[string]any, 0, len(grouped))

	for _, list := range grouped {
		for _, seg := range splitUltraSegments(list) {
			first, last := seg[0], seg[len(seg)-1]
			netDrop := (first.rem - last.rem) * 100.0
			grossDrop := 0.0
			for i := 1; i < len(seg); i++ {
				if step := (seg[i-1].rem - seg[i].rem) * 100.0; step > 0 {
					grossDrop += step
				}
			}
			deltaIn := last.sumIn - first.sumIn
			deltaCache := last.sumCache - first.sumCache
			deltaEff := last.sumEff - first.sumEff
			if grossDrop <= 0.1 || deltaEff <= 0 {
				continue
			}

			var deltaUSD float64
			fromTS, toTS := first.at, last.at
			if ft, err := time.Parse(time.RFC3339Nano, first.at); err == nil {
				fromTS = ft.UTC().Format(time.RFC3339Nano)
			}
			if lt, err := time.Parse(time.RFC3339Nano, last.at); err == nil {
				if lt.Nanosecond() == 0 {
					lt = lt.Add(time.Second - time.Nanosecond)
				}
				toTS = lt.UTC().Format(time.RFC3339Nano)
			}
			_ = h.store.readerDB.QueryRowContext(ctx, `
				SELECT COALESCE(SUM(cost_usd_display), 0)
				FROM enterprise_usage_ledger
				WHERE (upstream_account_id = ? OR upstream_account = ?) AND family = ?
				  AND created_at > ? AND created_at <= ?
			`, last.accID, last.email, last.fam, fromTS, toTS).Scan(&deltaUSD)

			conf := classifyBurnConfidence(grossDrop, len(seg))
			effPer1PctGross := int64(math.Round(float64(deltaEff) / grossDrop))
			est100EffGross := effPer1PctGross * 100
			est100RawGross := int64(0)
			if deltaIn > 0 {
				est100RawGross = int64(math.Round(float64(deltaIn) * 100.0 / grossDrop))
			}
			est100USDGross := math.Round((deltaUSD*100.0/grossDrop)*100) / 100

			est100EffNet := int64(0)
			est100USDNet := 0.0
			if netDrop > 0.1 {
				est100EffNet = int64(math.Round(float64(deltaEff) * 100.0 / netDrop))
				est100USDNet = math.Round((deltaUSD*100.0/netDrop)*100) / 100
			}
			cachePct := 0.0
			if deltaIn > 0 {
				cachePct = round1(float64(deltaCache) * 100.0 / float64(deltaIn))
			}
			segments = append(segments, map[string]any{
				"account_email":      last.email,
				"family":             last.fam,
				"window":             last.win,
				"reset_at":           last.resetAt,
				"from_at":            first.at,
				"to_at":              last.at,
				"delta_pct":          round1(grossDrop),
				"gross_drop_pct":     round1(grossDrop),
				"net_drop_pct":       round1(netDrop),
				"delta_tokens":       deltaEff,
				"delta_input_tokens": deltaIn,
				"delta_usd":          math.Round(deltaUSD*100) / 100,
				"tokens_per_1pct":    effPer1PctGross,
				"est_100pct_tokens":  est100EffGross,
				"est_100pct_eff_net": est100EffNet,
				"est_100pct_raw":     est100RawGross,
				"est_100pct_usd":     est100USDGross,
				"est_100pct_usd_net": est100USDNet,
				"avg_cache_hit_pct":  cachePct,
				"confidence":         conf,
				"sample_count":       len(seg),
			})

			if conf == "low" {
				continue
			}
			fk := last.email + "|" + last.fam
			fa := famMap[fk]
			if fa == nil {
				fa = &famAgg{email: last.email, fam: last.fam}
				famMap[fk] = fa
			}
			var wa *winAgg
			if last.win == "weekly" {
				wa = &fa.wWeek
			} else {
				wa = &fa.w5h
			}
			wa.grossDrop += grossDrop
			wa.deltaEff += deltaEff
			wa.deltaIn += deltaIn
			wa.deltaUSD += deltaUSD
			if netDrop > 0.1 {
				wa.netDrop += netDrop
				wa.deltaEffNet += deltaEff
				wa.deltaUSDNet += deltaUSD
			}
			wa.segCount++
			wa.sampleCount += len(seg)
			if conf == "high" {
				wa.highCount++
			} else {
				wa.medCount++
			}
		}
	}

	sort.Slice(segments, func(i, j int) bool {
		return segments[i]["to_at"].(string) > segments[j]["to_at"].(string)
	})

	summarizeWin := func(wa winAgg) map[string]any {
		if wa.grossDrop <= 0 || wa.segCount == 0 {
			return nil
		}
		conf := "medium"
		if wa.highCount > 0 {
			conf = "high"
		}
		effGross := int64(math.Round(float64(wa.deltaEff) * 100.0 / wa.grossDrop))
		rawGross := int64(math.Round(float64(wa.deltaIn) * 100.0 / wa.grossDrop))
		usdGross := math.Round((wa.deltaUSD*100.0/wa.grossDrop)*100) / 100
		var effNet int64
		var usdNet float64
		if wa.netDrop > 0.1 && wa.deltaEffNet > 0 {
			effNet = int64(math.Round(float64(wa.deltaEffNet) * 100.0 / wa.netDrop))
			usdNet = math.Round((wa.deltaUSDNet*100.0/wa.netDrop)*100) / 100
		}
		return map[string]any{
			"est_100pct_eff_gross": effGross,
			"est_100pct_eff_net":   effNet,
			"est_100pct_raw_gross": rawGross,
			"est_100pct_usd_gross": usdGross,
			"est_100pct_usd_net":   usdNet,
			"total_gross_drop_pct": round1(wa.grossDrop),
			"total_net_drop_pct":   round1(wa.netDrop),
			"segment_count":        wa.segCount,
			"sample_count":         wa.sampleCount,
			"confidence":           conf,
		}
	}

	summary := make([]map[string]any, 0, len(famMap))
	for _, fa := range famMap {
		s5 := summarizeWin(fa.w5h)
		sw := summarizeWin(fa.wWeek)
		ratio := 0.0
		if s5 != nil && sw != nil {
			if e5 := s5["est_100pct_eff_gross"].(int64); e5 > 0 {
				ratio = round1(float64(sw["est_100pct_eff_gross"].(int64)) / float64(e5))
			}
		}
		summary = append(summary, map[string]any{
			"account_email":      fa.email,
			"family":             fa.fam,
			"window_5h":          s5,
			"window_weekly":      sw,
			"ratio_weekly_to_5h": ratio,
		})
	}
	sort.Slice(summary, func(i, j int) bool {
		if summary[i]["family"].(string) != summary[j]["family"].(string) {
			return summary[i]["family"].(string) > summary[j]["family"].(string) // gemini first
		}
		return summary[i]["account_email"].(string) < summary[j]["account_email"].(string)
	})
	return segments, summary
}

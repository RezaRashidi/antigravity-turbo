package enterprise

import (
	"context"
	"encoding/csv"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type usageQueryFilter struct {
	From            time.Time
	To              time.Time
	RangeLabel      string
	UserID          string
	Family          string
	ModelID         string
	UpstreamAccount string
	CacheStatus     string
	StatusClass     string
	Search          string
	Page            int
	Limit           int
}

func parseUsageFilter(r *http.Request) usageQueryFilter {
	q := r.URL.Query()
	now := time.Now().UTC()
	rng := strings.ToLower(strings.TrimSpace(q.Get("range")))
	if rng == "" {
		if days, err := strconv.Atoi(q.Get("days")); err == nil && days > 0 {
			rng = fmt.Sprintf("%dd", days)
		} else {
			rng = "7d"
		}
	}
	var from, to time.Time
	to = now
	switch rng {
	case "1h":
		from = now.Add(-1 * time.Hour)
	case "5h":
		from = now.Add(-5 * time.Hour)
	case "24h", "1d":
		from = now.Add(-24 * time.Hour)
	case "30d":
		from = now.AddDate(0, 0, -30)
	case "90d":
		from = now.AddDate(0, 0, -90)
	case "custom":
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(q.Get("from"))); err == nil {
			from = t.UTC()
		} else if t, err := time.Parse("2006-01-02", strings.TrimSpace(q.Get("from"))); err == nil {
			from = t.UTC()
		}
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(q.Get("to"))); err == nil {
			to = t.UTC()
		} else if t, err := time.Parse("2006-01-02", strings.TrimSpace(q.Get("to"))); err == nil {
			to = t.UTC().Add(24 * time.Hour)
		}
		if from.IsZero() {
			from = now.AddDate(0, 0, -7)
		}
	default:
		from = now.AddDate(0, 0, -7)
		rng = "7d"
	}
	if to.Sub(from) > 95*24*time.Hour {
		from = to.AddDate(0, 0, -95)
	}
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	return usageQueryFilter{
		From:            from,
		To:              to,
		RangeLabel:      rng,
		UserID:          strings.TrimSpace(q.Get("user_id")),
		Family:          strings.ToLower(strings.TrimSpace(q.Get("family"))),
		ModelID:         strings.TrimSpace(q.Get("model_id")),
		UpstreamAccount: strings.TrimSpace(q.Get("upstream_account")),
		CacheStatus:     strings.ToUpper(strings.TrimSpace(q.Get("cache_status"))),
		StatusClass:     strings.ToLower(strings.TrimSpace(q.Get("status_class"))),
		Search:          strings.TrimSpace(q.Get("q")),
		Page:            page,
		Limit:           limit,
	}
}

func buildUsageWhere(f usageQueryFilter) (string, []any) {
	conds := []string{"l.created_at >= ?", "l.created_at <= ?"}
	args := []any{f.From.Format(time.RFC3339), f.To.Format(time.RFC3339Nano)}
	if f.UserID != "" && f.UserID != "all" {
		conds = append(conds, "(l.user_id = ? OR u.username = ?)")
		args = append(args, f.UserID, f.UserID)
	}
	if f.Family != "" && f.Family != "all" {
		conds = append(conds, "l.family = ?")
		args = append(args, f.Family)
	}
	if f.ModelID != "" && f.ModelID != "all" {
		conds = append(conds, "l.model_id = ?")
		args = append(args, f.ModelID)
	}
	if f.UpstreamAccount != "" && f.UpstreamAccount != "all" {
		conds = append(conds, "(l.upstream_account = ? OR l.upstream_account_id = ?)")
		args = append(args, f.UpstreamAccount, f.UpstreamAccount)
	}
	if f.CacheStatus != "" && f.CacheStatus != "ALL" {
		conds = append(conds, "l.cache_status = ?")
		args = append(args, f.CacheStatus)
	}
	switch f.StatusClass {
	case "2xx":
		conds = append(conds, "l.status_code >= 200 AND l.status_code < 300 AND l.aborted = 0")
	case "429":
		conds = append(conds, "l.status_code = 429")
	case "4xx":
		conds = append(conds, "l.status_code >= 400 AND l.status_code < 500")
	case "5xx":
		conds = append(conds, "l.status_code >= 500")
	case "aborted":
		conds = append(conds, "l.aborted = 1")
	}
	if f.Search != "" {
		like := "%" + f.Search + "%"
		conds = append(conds, "(u.username LIKE ? OR l.model_id LIKE ? OR l.upstream_account LIKE ? OR l.client_ip LIKE ?)")
		args = append(args, like, like, like, like)
	}
	return "WHERE " + strings.Join(conds, " AND "), args
}

func (h *Hub) handleAdminUsage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	f := parseUsageFilter(r)
	where, args := buildUsageWhere(f)
	rows, err := h.store.readerDB.QueryContext(r.Context(), `
		SELECT u.username, l.model_id, COUNT(*), COALESCE(SUM(l.input_tokens),0), COALESCE(SUM(l.cache_read_tokens),0),
		       COALESCE(SUM(l.output_tokens),0), COALESCE(SUM(l.thoughts_tokens),0), COALESCE(SUM(l.effective_tokens),0),
		       COALESCE(SUM(l.cost_usd_display),0)
		FROM enterprise_usage_ledger l
		JOIN enterprise_users u ON u.id = l.user_id
		`+where+`
		GROUP BY u.username, l.model_id
		ORDER BY SUM(l.effective_tokens) DESC
		LIMIT 200
	`, args...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "usage_query_failed"})
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0, 32)
	for rows.Next() {
		var uname, mod string
		var reqs, inT, cT, outT, thT, effT int64
		var usd float64
		if rows.Scan(&uname, &mod, &reqs, &inT, &cT, &outT, &thT, &effT, &usd) == nil {
			out = append(out, map[string]any{
				"username": uname, "model_id": mod, "requests": reqs,
				"input_tokens": inT, "cache_read_tokens": cT, "output_tokens": outT,
				"thoughts_tokens": thT, "effective_tokens": effT, "cost_usd_display": usd,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "range": f.RangeLabel, "rows": out})
}

func (h *Hub) handleAdminUsageSummary(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	f := parseUsageFilter(r)
	where, args := buildUsageWhere(f)

	var reqs, inT, uncachedT, cacheT, cacheCreT, outT, thT, effT, abortCnt, errCnt int64
	var costUSD, savUSD, avgTTFT, avgTPS float64
	_ = h.store.readerDB.QueryRowContext(r.Context(), `
		SELECT COUNT(*), COALESCE(SUM(l.input_tokens),0), COALESCE(SUM(l.uncached_input_tokens),0),
		       COALESCE(SUM(l.cache_read_tokens),0), COALESCE(SUM(l.cache_creation_tokens),0),
		       COALESCE(SUM(l.output_tokens),0), COALESCE(SUM(l.thoughts_tokens),0),
		       COALESCE(SUM(l.effective_tokens),0), COALESCE(SUM(l.cost_usd_display),0),
		       COALESCE(SUM(l.cache_savings_usd),0),
		       COALESCE(AVG(CASE WHEN l.ttft_ms > 0 THEN l.ttft_ms END),0),
		       COALESCE(AVG(CASE WHEN l.tok_per_sec > 0 THEN l.tok_per_sec END),0),
		       COALESCE(SUM(CASE WHEN l.aborted = 1 THEN 1 ELSE 0 END),0),
		       COALESCE(SUM(CASE WHEN l.status_code >= 400 THEN 1 ELSE 0 END),0)
		FROM enterprise_usage_ledger l
		JOIN enterprise_users u ON u.id = l.user_id
		`+where, args...).Scan(
		&reqs, &inT, &uncachedT, &cacheT, &cacheCreT, &outT, &thT, &effT,
		&costUSD, &savUSD, &avgTTFT, &avgTPS, &abortCnt, &errCnt,
	)
	hitPct := 0.0
	if inT > 0 {
		hitPct = math.Round((float64(cacheT)*100.0/float64(inT))*10) / 10
	}

	bucketLen := 10 // YYYY-MM-DD
	if f.To.Sub(f.From) <= 48*time.Hour {
		bucketLen = 13 // YYYY-MM-DDTHH
	}
	timeline := make([]map[string]any, 0, 32)
	if rows, err := h.store.readerDB.QueryContext(r.Context(), fmt.Sprintf(`
		SELECT substr(l.created_at, 1, %d) AS bkt, COUNT(*), COALESCE(SUM(l.input_tokens),0),
		       COALESCE(SUM(l.cache_read_tokens),0), COALESCE(SUM(l.output_tokens + l.thoughts_tokens),0),
		       COALESCE(SUM(l.effective_tokens),0)
		FROM enterprise_usage_ledger l
		JOIN enterprise_users u ON u.id = l.user_id
		%s GROUP BY bkt ORDER BY bkt ASC LIMIT 120
	`, bucketLen, where), args...); err == nil {
		for rows.Next() {
			var bkt string
			var bReq, bIn, bC, bOut, bEff int64
			if rows.Scan(&bkt, &bReq, &bIn, &bC, &bOut, &bEff) == nil {
				timeline = append(timeline, map[string]any{
					"bucket": bkt, "requests": bReq, "input_tokens": bIn,
					"cache_read_tokens": bC, "output_tokens": bOut, "effective_tokens": bEff,
				})
			}
		}
		_ = rows.Close()
	}

	byUser := h.queryUsageGroup(r.Context(), "u.username", where, args)
	byModel := h.queryUsageGroup(r.Context(), "l.model_id", where, args)
	byUpstream := h.queryUsageGroup(r.Context(), "l.upstream_account", where, args)
	ultraBurn := h.computeUltraBurnAnalytics(r.Context(), f.From)

	// Populate dropdown filter choices cleanly.
	usersList, _ := h.store.ListUsers(r.Context())
	uOpts := make([]map[string]string, 0, len(usersList))
	for _, u := range usersList {
		uOpts = append(uOpts, map[string]string{"id": u.ID, "username": u.Username})
	}
	upList, _ := h.store.ListUpstreamAccountsCached(r.Context())
	upOpts := make([]string, 0, len(upList))
	for _, a := range upList {
		upOpts = append(upOpts, a.Email)
	}
	mOpts := make([]string, 0, 16)
	if rows, err := h.store.readerDB.QueryContext(r.Context(), `SELECT DISTINCT model_id FROM enterprise_usage_ledger ORDER BY model_id ASC LIMIT 100`); err == nil {
		for rows.Next() {
			var m string
			if rows.Scan(&m) == nil && m != "" {
				mOpts = append(mOpts, m)
			}
		}
		_ = rows.Close()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"range": f.RangeLabel,
		"totals": map[string]any{
			"requests": reqs, "input_tokens": inT, "uncached_input_tokens": uncachedT,
			"cache_read_tokens": cacheT, "cache_creation_tokens": cacheCreT,
			"output_tokens": outT, "thoughts_tokens": thT, "effective_tokens": effT,
			"cache_hit_pct": hitPct, "cache_savings_usd": math.Round(savUSD*10000) / 10000,
			"cost_usd_display": math.Round(costUSD*10000) / 10000,
			"avg_ttft_ms":      math.Round(avgTTFT), "avg_tok_per_sec": math.Round(avgTPS*10) / 10,
			"aborted_count": abortCnt, "error_count": errCnt,
		},
		"timeline":    timeline,
		"by_user":     byUser,
		"by_model":    byModel,
		"by_upstream": byUpstream,
		"ultra_burn":  ultraBurn,
		"filters":     map[string]any{"users": uOpts, "models": mOpts, "upstreams": upOpts},
	})
}

func (h *Hub) queryUsageGroup(ctx context.Context, groupCol, where string, args []any) []map[string]any {
	out := make([]map[string]any, 0, 16)
	rows, err := h.store.readerDB.QueryContext(ctx, fmt.Sprintf(`
		SELECT %s AS k, COUNT(*), COALESCE(SUM(l.input_tokens),0), COALESCE(SUM(l.cache_read_tokens),0),
		       COALESCE(SUM(l.output_tokens),0), COALESCE(SUM(l.thoughts_tokens),0),
		       COALESCE(SUM(l.effective_tokens),0), COALESCE(SUM(l.cost_usd_display),0),
		       COALESCE(SUM(l.cache_savings_usd),0)
		FROM enterprise_usage_ledger l
		JOIN enterprise_users u ON u.id = l.user_id
		%s GROUP BY k ORDER BY SUM(l.effective_tokens) DESC LIMIT 100
	`, groupCol, where), args...)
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
				hit = math.Round((float64(cT)*100.0/float64(inT))*10) / 10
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

func (h *Hub) computeUltraBurnAnalytics(ctx context.Context, since time.Time) []map[string]any {
	rows, err := h.store.readerDB.QueryContext(ctx, `
		SELECT account_id, email, family, window, remaining_frac, reset_at,
		       sum_input_tokens, sum_cached_tokens, sum_effective_tokens, recorded_at
		FROM enterprise_upstream_quota_snapshots
		WHERE recorded_at >= ?
		ORDER BY account_id, family, window, reset_at, recorded_at ASC
		LIMIT 1000
	`, since.Format(time.RFC3339))
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()

	type snapRow struct {
		accID, email, fam, win, resetAt, at string
		rem                                 float64
		sumIn, sumCache, sumEff             int64
	}
	grouped := map[string][]snapRow{}
	for rows.Next() {
		var r snapRow
		if rows.Scan(&r.accID, &r.email, &r.fam, &r.win, &r.rem, &r.resetAt, &r.sumIn, &r.sumCache, &r.sumEff, &r.at) == nil {
			k := r.accID + "|" + r.fam + "|" + r.win + "|" + r.resetAt
			grouped[k] = append(grouped[k], r)
		}
	}
	out := make([]map[string]any, 0, len(grouped))
	for _, list := range grouped {
		if len(list) < 2 {
			continue
		}
		first, last := list[0], list[len(list)-1]
		deltaPct := (first.rem - last.rem) * 100.0
		deltaIn := last.sumIn - first.sumIn
		deltaCache := last.sumCache - first.sumCache
		deltaEff := last.sumEff - first.sumEff
		if deltaPct <= 0.1 || deltaEff <= 0 {
			continue
		}
		tokPer1Pct := int64(math.Round(float64(deltaEff) / deltaPct))
		cachePct := 0.0
		if deltaIn > 0 {
			cachePct = math.Round((float64(deltaCache)*100.0/float64(deltaIn))*10) / 10
		}
		out = append(out, map[string]any{
			"account_email":     last.email,
			"family":            last.fam,
			"window":            last.win,
			"delta_pct":         math.Round(deltaPct*10) / 10,
			"delta_tokens":      deltaEff,
			"tokens_per_1pct":   tokPer1Pct,
			"est_100pct_tokens": tokPer1Pct * 100,
			"avg_cache_hit_pct": cachePct,
			"sample_count":      len(list),
			"from_at":           first.at,
			"to_at":             last.at,
		})
	}
	return out
}

func (h *Hub) handleAdminUsageTurns(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	f := parseUsageFilter(r)
	where, args := buildUsageWhere(f)

	var total int64
	_ = h.store.readerDB.QueryRowContext(r.Context(), `
		SELECT COUNT(*) FROM enterprise_usage_ledger l
		JOIN enterprise_users u ON u.id = l.user_id `+where, args...).Scan(&total)

	offset := (f.Page - 1) * f.Limit
	qArgs := append(append([]any{}, args...), f.Limit, offset)
	rows, err := h.store.readerDB.QueryContext(r.Context(), `
		SELECT l.id, u.username, l.model_id, l.family, l.input_tokens, l.uncached_input_tokens,
		       l.cache_read_tokens, l.output_tokens, l.thoughts_tokens, l.effective_tokens,
		       l.cache_hit_pct, l.cache_status, l.cache_savings_usd, l.cost_usd_display,
		       l.ttft_ms, l.duration_ms, l.tok_per_sec, l.upstream_account,
		       l.upstream_5h_rem_pct, l.upstream_week_rem_pct, l.status_code, l.aborted, l.client_ip, l.created_at
		FROM enterprise_usage_ledger l
		JOIN enterprise_users u ON u.id = l.user_id
		`+where+` ORDER BY l.created_at DESC, l.id DESC LIMIT ? OFFSET ?
	`, qArgs...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "turns_query_failed"})
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0, f.Limit)
	for rows.Next() {
		var id, inT, uncT, cT, outT, thT, effT, ttft, dur int64
		var uname, mod, fam, cStat, upAcc, cip, ts string
		var hitPct, savUSD, costUSD, tps, rem5, remW float64
		var sc, ab int
		if rows.Scan(&id, &uname, &mod, &fam, &inT, &uncT, &cT, &outT, &thT, &effT,
			&hitPct, &cStat, &savUSD, &costUSD, &ttft, &dur, &tps, &upAcc, &rem5, &remW, &sc, &ab, &cip, &ts) == nil {
			list = append(list, map[string]any{
				"id": id, "username": uname, "model_id": mod, "family": fam,
				"input_tokens": inT, "uncached_input_tokens": uncT, "cache_read_tokens": cT,
				"output_tokens": outT, "thoughts_tokens": thT, "effective_tokens": effT,
				"cache_hit_pct": hitPct, "cache_status": cStat, "cache_savings_usd": savUSD,
				"cost_usd_display": costUSD, "ttft_ms": ttft, "duration_ms": dur, "tok_per_sec": tps,
				"upstream_account": upAcc, "upstream_5h_rem_pct": rem5, "upstream_week_rem_pct": remW,
				"status_code": sc, "aborted": ab != 0, "client_ip": cip, "created_at": ts,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "total": total, "page": f.Page, "limit": f.Limit, "rows": list})
}

func (h *Hub) handleAdminUsageExport(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	f := parseUsageFilter(r)
	where, args := buildUsageWhere(f)
	rows, err := h.store.readerDB.QueryContext(r.Context(), `
		SELECT u.username, u.display_name, l.model_id, l.family, l.input_tokens, l.uncached_input_tokens,
		       l.cache_read_tokens, l.output_tokens, l.thoughts_tokens, l.effective_tokens,
		       l.cache_hit_pct, l.cache_status, l.cache_savings_usd, l.cost_usd_display,
		       l.ttft_ms, l.duration_ms, l.tok_per_sec, l.upstream_account, l.status_code, l.aborted, l.created_at
		FROM enterprise_usage_ledger l JOIN enterprise_users u ON u.id = l.user_id
		`+where+` ORDER BY l.id DESC LIMIT 5000
	`, args...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "export_failed"})
		return
	}
	defer rows.Close()

	if format == "json" {
		list := make([]map[string]any, 0, 64)
		for rows.Next() {
			var u, dn, m, fam, cStat, upAcc, ts string
			var inT, uncT, cT, outT, thT, effT, ttft, dur int64
			var hit, sav, usd, tps float64
			var sc, ab int
			if rows.Scan(&u, &dn, &m, &fam, &inT, &uncT, &cT, &outT, &thT, &effT, &hit, &cStat, &sav, &usd, &ttft, &dur, &tps, &upAcc, &sc, &ab, &ts) == nil {
				list = append(list, map[string]any{
					"username": u, "display_name": dn, "model_id": m, "family": fam,
					"input_tokens": inT, "uncached_input_tokens": uncT, "cache_read_tokens": cT,
					"output_tokens": outT, "thoughts_tokens": thT, "effective_tokens": effT,
					"cache_hit_pct": hit, "cache_status": cStat, "cache_savings_usd": sav,
					"cost_usd_display": usd, "ttft_ms": ttft, "duration_ms": dur, "tok_per_sec": tps,
					"upstream_account": upAcc, "status_code": sc, "aborted": ab != 0, "created_at": ts,
				})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rows": list})
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="enterprise-usage.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"username", "display_name", "model_id", "family", "input_tokens", "uncached_input_tokens", "cache_read_tokens", "output_tokens", "thoughts_tokens", "effective_tokens", "cache_hit_pct", "cache_status", "cache_savings_usd", "cost_usd_display", "ttft_ms", "duration_ms", "tok_per_sec", "upstream_account", "status_code", "aborted", "created_at"})
	for rows.Next() {
		var u, dn, m, fam, cStat, upAcc, ts string
		var inT, uncT, cT, outT, thT, effT, ttft, dur int64
		var hit, sav, usd, tps float64
		var sc, ab int
		if rows.Scan(&u, &dn, &m, &fam, &inT, &uncT, &cT, &outT, &thT, &effT, &hit, &cStat, &sav, &usd, &ttft, &dur, &tps, &upAcc, &sc, &ab, &ts) == nil {
			_ = cw.Write([]string{
				SanitizeCSVCell(u), SanitizeCSVCell(dn), SanitizeCSVCell(m), SanitizeCSVCell(fam),
				strconv.FormatInt(inT, 10), strconv.FormatInt(uncT, 10), strconv.FormatInt(cT, 10),
				strconv.FormatInt(outT, 10), strconv.FormatInt(thT, 10), strconv.FormatInt(effT, 10),
				fmt.Sprintf("%.1f", hit), SanitizeCSVCell(cStat), fmt.Sprintf("%.6f", sav), fmt.Sprintf("%.6f", usd),
				strconv.FormatInt(ttft, 10), strconv.FormatInt(dur, 10), fmt.Sprintf("%.1f", tps),
				SanitizeCSVCell(upAcc), strconv.Itoa(sc), strconv.Itoa(ab), ts,
			})
		}
	}
	cw.Flush()
}

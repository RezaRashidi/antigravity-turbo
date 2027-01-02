package enterprise

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/usage"
	"github.com/tidwall/gjson"
)

// RefreshAccount probes CloudCode loadCodeAssist, fetchAvailableModels, and retrieveUserQuotaSummary for one upstream account.
func (p *IsolatedUpstreamPool) RefreshAccount(ctx context.Context, id string) error {
	sec, err := p.store.GetUpstreamSecretByID(ctx, id)
	if err != nil {
		return err
	}
	defer sec.Clear()

	tok, err := p.getCachedAccessToken(ctx, id, false)
	if err != nil {
		_ = p.store.UpdateUpstreamTelemetry(ctx, id, "", "", "", "auth_failed", err.Error(), sec.View.Quotas, sec.View.Models)
		return err
	}

	origin := strings.TrimRight(p.cloudCodeOriginOverride, "/")
	if origin == "" {
		origin = cloudCodeDailyOrigin
	}
	effUA := p.EffectiveUserAgent()
	doCC := func(path string, body []byte) (int, []byte, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", effUA)
		req.Header.Set("Accept-Encoding", "gzip")
		if strings.EqualFold(sec.View.AuthMethod, "consumer") || strings.HasPrefix(sec.View.ClientID, "884354919052-") || strings.HasPrefix(sec.View.ClientID, "1071006060591-") {
			req.Header.Set("X-Aicode-Account-Track", "consumer")
		}
		resp, dErr := p.client().Do(req)
		if dErr != nil {
			p.hubLog.Error("upstream", "CloudCode probe request failed", map[string]any{"account": sec.View.Email, "path": path, "proxy": p.ProxySummary(), "error": dErr.Error()})
			return 0, nil, dErr
		}
		defer resp.Body.Close()
		raw, _ := readDecodedBodyBounded(resp, 4<<20)
		return resp.StatusCode, raw, nil
	}

	proj := strings.TrimSpace(sec.View.ProjectID)
	tier, plan := sec.View.Tier, sec.View.Plan
	lcaBody, _ := json.Marshal(map[string]any{
		"metadata": map[string]string{
			"ideType":  "ANTIGRAVITY",
			"platform": canonicalClientPlatform(),
		},
	})
	var lcaStatus, lcaMsg string
	if code, raw, lErr := doCC("/v1internal:loadCodeAssist", lcaBody); lErr == nil {
		if code == http.StatusOK {
			if pr := strings.TrimSpace(gjson.GetBytes(raw, "cloudaicompanionProject").String()); pr != "" {
				proj = pr
			}
			paidID := strings.ToLower(gjson.GetBytes(raw, "paidTier.id").String())
			paidName := strings.TrimSpace(gjson.GetBytes(raw, "paidTier.name").String())
			if paidName != "" {
				plan = paidName
			}
			switch {
			case strings.Contains(paidID, "ultra"):
				tier = "Ultra"
			case strings.Contains(paidID, "pro"):
				tier = "Paid Pro"
			case paidID != "":
				tier = paidID
			case tier == "":
				tier = "Free"
			}
			lcaStatus, lcaMsg = classifyEnterpriseLCARestriction(raw)
		} else if code >= 400 && !accounts.IsUpstreamProxyOrEdgeBlock(code, raw) {
			dec := accounts.ClassifyGoogleHTTPStatus(code, raw)
			if isRestrictedUpstreamLicenseStatus(dec.Reason) {
				lcaStatus, lcaMsg = dec.Reason, dec.Message
			}
		}
	}
	// Stop immediately on loadCodeAssist TOS/verify/auth restriction so we never hammer follow-up RPCs.
	if isRestrictedUpstreamLicenseStatus(lcaStatus) {
		cd := 10 * time.Minute
		if lcaStatus == "verify_required" {
			cd = 30 * time.Minute
		} else if lcaStatus == "tos_violation" {
			cd = 24 * time.Hour
		}
		cdUntil := time.Now().Add(cd)
		p.setCooldown(id, "", cd)
		if lcaStatus == "tos_violation" {
			return p.store.DisableUpstreamAccountWithStatus(ctx, id, lcaStatus, lcaMsg, cdUntil)
		}
		_ = p.store.SetUpstreamCooldown(ctx, id, cdUntil)
		return p.store.UpdateUpstreamTelemetry(ctx, id, tier, plan, proj, lcaStatus, lcaMsg, sec.View.Quotas, sec.View.Models)
	}
	if proj == "" {
		proj = "aicode-consumers"
	}
	projBody, _ := json.Marshal(map[string]string{"project": proj})

	models := sec.View.Models
	var rawCatalog []byte
	var mStatus, mMsg string
	if mCode, mRaw, mErr := doCC("/v1internal:fetchAvailableModels", projBody); mErr == nil {
		if mCode == http.StatusOK {
			rawCatalog = mRaw
			models = nil
			gjson.GetBytes(mRaw, "models").ForEach(func(k, _ gjson.Result) bool {
				if mid := strings.TrimSpace(k.String()); mid != "" {
					models = append(models, mid)
				}
				return true
			})
		} else if mCode >= 400 && !accounts.IsUpstreamProxyOrEdgeBlock(mCode, mRaw) {
			dec := accounts.ClassifyGoogleHTTPStatus(mCode, mRaw)
			if dec.Reason == "tos_violation" {
				cdUntil := time.Now().Add(24 * time.Hour)
				p.setCooldown(id, "", 24*time.Hour)
				return p.store.DisableUpstreamAccountWithStatus(ctx, id, dec.Reason, dec.Message, cdUntil)
			}
			if isRestrictedUpstreamLicenseStatus(dec.Reason) {
				mStatus, mMsg = dec.Reason, dec.Message
			}
		}
	}

	// Preserve prior restriction status, models, and quotas on transient network/edge failures; only mark "ok" on verified HTTP 200.
	status, msg := sec.View.LicenseStatus, sec.View.LicenseMessage
	if mStatus != "" {
		status, msg = mStatus, mMsg
	} else if status == "" {
		status = "ok"
	}
	prevQuotas := append([]QuotaBucketView(nil), sec.View.Quotas...)
	quotas := sec.View.Quotas
	gotFreshQuotas := false
	if qCode, qRaw, qErr := doCC("/v1internal:retrieveUserQuotaSummary", projBody); qErr == nil {
		if qCode == http.StatusOK {
			gotFreshQuotas = true
			if mStatus == "" {
				status, msg = "ok", ""
				p.clearCooldown(id)
			}
			quotas = nil
			for _, b := range accounts.ParseQuotaSummaryBuckets(qRaw) {
				quotas = append(quotas, QuotaBucketView{
					Family: b.Family, Window: b.Window, Fraction: b.Fraction, Percent: b.Percent,
					Label: b.Label, ResetTime: b.ResetTime, Description: b.Description,
				})
			}
			sortQuotaBuckets(quotas)
		} else if qCode >= 400 && !accounts.IsUpstreamProxyOrEdgeBlock(qCode, qRaw) {
			dec := accounts.ClassifyGoogleHTTPStatus(qCode, qRaw)
			status, msg = dec.Reason, dec.Message
			if dec.Reason == "tos_violation" {
				cdUntil := time.Now().Add(24 * time.Hour)
				p.setCooldown(id, "", 24*time.Hour)
				_ = p.store.DisableUpstreamAccountWithStatus(ctx, id, dec.Reason, dec.Message, cdUntil)
				return nil
			}
		}
	}
	if len(rawCatalog) > 0 {
		_ = p.store.UpdateUpstreamCatalog(ctx, id, rawCatalog)
		p.InvalidateCatalogCache()
	}
	if err := p.store.UpdateUpstreamTelemetry(ctx, id, tier, plan, proj, status, msg, quotas, models); err != nil {
		return err
	}
	p.recordQuotaSnapshots(ctx, sec.View.ID, sec.View.Email, quotas)
	if p.onAccountsUpdated != nil {
		if list, lErr := p.store.ListUpstreamAccountsCached(ctx); lErr == nil {
			p.onAccountsUpdated(list)
		}
	}
	if gotFreshQuotas && p.onQuotaResetDetected != nil {
		if resets := DetectUpstreamQuotaResets(prevQuotas, quotas); len(resets) > 0 {
			p.onQuotaResetDetected(ctx, sec.View.ID, sec.View.Email, resets)
		}
	}
	return nil
}

func (p *IsolatedUpstreamPool) recordQuotaSnapshots(ctx context.Context, accountID, email string, quotas []QuotaBucketView) {
	if p == nil || p.store == nil || len(quotas) == 0 {
		return
	}
	now := time.Now().UTC()
	nowS := now.Format(time.RFC3339)
	for _, q := range quotas {
		if q.Window != Window5h && q.Window != WindowWeekly {
			continue
		}
		dur := window5hDuration
		if q.Window == WindowWeekly {
			dur = windowWeeklyDuration
		}
		winStart := now.Add(-dur)
		if rt, err := time.Parse(time.RFC3339, strings.TrimSpace(q.ResetTime)); err == nil && rt.After(now) {
			winStart = rt.Add(-dur)
		}
		var sumIn, sumCache, sumUncached, sumOut, sumThink, sumEff, reqCnt int64
		_ = p.store.readerDB.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(input_tokens),0), COALESCE(SUM(cache_read_tokens),0),
			       COALESCE(SUM(uncached_input_tokens),0), COALESCE(SUM(output_tokens),0),
			       COALESCE(SUM(thoughts_tokens),0), COALESCE(SUM(effective_tokens),0), COUNT(*)
			FROM enterprise_usage_ledger
			WHERE (upstream_account_id = ? OR upstream_account = ?) AND family = ? AND created_at >= ?
		`, accountID, email, q.Family, winStart.UTC().Format(time.RFC3339)).Scan(
			&sumIn, &sumCache, &sumUncached, &sumOut, &sumThink, &sumEff, &reqCnt,
		)
		mix := map[string]int64{}
		if rows, rErr := p.store.readerDB.QueryContext(ctx, `
			SELECT model_id, COALESCE(SUM(effective_tokens),0)
			FROM enterprise_usage_ledger
			WHERE (upstream_account_id = ? OR upstream_account = ?) AND family = ? AND created_at >= ?
			GROUP BY model_id
		`, accountID, email, q.Family, winStart.UTC().Format(time.RFC3339)); rErr == nil {
			for rows.Next() {
				var mid string
				var eff int64
				if rows.Scan(&mid, &eff) == nil && mid != "" {
					mix[mid] = eff
				}
			}
			_ = rows.Close()
		}
		mixB, _ := json.Marshal(mix)
		_, _ = p.store.writerDB.ExecContext(ctx, `
			INSERT INTO enterprise_upstream_quota_snapshots (
				account_id, email, family, window, remaining_frac, reset_at,
				sum_input_tokens, sum_cached_tokens, sum_uncached_tokens,
				sum_output_tokens, sum_thoughts_tokens, sum_effective_tokens,
				request_count, model_mix_json, recorded_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, accountID, email, q.Family, q.Window, q.Fraction, q.ResetTime,
			sumIn, sumCache, sumUncached, sumOut, sumThink, sumEff, reqCnt, string(mixB), nowS)
	}
}

// RefreshActiveAccountsBackground refreshes healthy enabled upstream accounts if traffic occurred recently,
// skipping any account in auth_failed/verify_required/tos_violation or active cooldown.
func (p *IsolatedUpstreamPool) RefreshActiveAccountsBackground(ctx context.Context) {
	if p == nil {
		return
	}
	lastT := p.lastTraffic.Load()
	if lastT == 0 || time.Since(time.Unix(lastT, 0)) > 20*time.Minute {
		return
	}
	cands, err := p.store.ListUpstreamAccountsCached(ctx)
	if err != nil {
		return
	}
	now := time.Now()
	polled := 0
	for _, c := range cands {
		if !c.Enabled || isRestrictedUpstreamLicenseStatus(c.LicenseStatus) {
			continue
		}
		if _, cooled := p.activeCooldown(c.ID, "", now); cooled {
			continue
		}
		if c.CooldownUntil != nil && now.Before(*c.CooldownUntil) {
			continue
		}
		if polled > 0 && !waitBackgroundRefreshJitter(ctx, 1500) {
			return
		}
		polled++
		rCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		_ = p.RefreshAccount(rCtx, c.ID)
		cancel()
	}
}

// GetCatalogJSON returns the in-memory cached authentic Google fetchAvailableModels JSON,
// lazily refreshing via singleflight if missing (0 SQLite reads on hot path).
func (p *IsolatedUpstreamPool) GetCatalogJSON(ctx context.Context, preferred []string) []byte {
	if p == nil || p.store == nil {
		return nil
	}
	p.catalogMu.RLock()
	if len(p.catalogRaw) > 0 && time.Since(p.catalogAt) < 5*time.Minute {
		cp := make([]byte, len(p.catalogRaw))
		copy(cp, p.catalogRaw)
		p.catalogMu.RUnlock()
		return cp
	}
	p.catalogMu.RUnlock()

	v, _, _ := p.sf.Do("catalog", func() (any, error) {
		if raw, err := p.store.GetFirstHealthyCatalog(context.WithoutCancel(ctx), preferred); err == nil && len(raw) > 0 {
			p.catalogMu.Lock()
			p.catalogRaw = raw
			p.catalogAt = time.Now()
			p.catalogMu.Unlock()
			return raw, nil
		}
		cands, err := p.activeOrderedAccounts(context.WithoutCancel(ctx), preferred, "")
		if err != nil || len(cands) == 0 {
			return nil, nil
		}
		now := time.Now()
		targetID := ""
		for _, cand := range cands {
			if _, cooled := p.activeCooldown(cand.ID, "", now); cooled || (cand.CooldownUntil != nil && now.Before(*cand.CooldownUntil)) {
				continue
			}
			targetID = cand.ID
			break
		}
		if targetID == "" {
			return nil, nil
		}
		rCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_ = p.RefreshAccount(rCtx, targetID)
		raw, _ := p.store.GetFirstHealthyCatalog(rCtx, preferred)
		if len(raw) > 0 {
			p.catalogMu.Lock()
			p.catalogRaw = raw
			p.catalogAt = time.Now()
			p.catalogMu.Unlock()
		}
		return raw, nil
	})
	raw, _ := v.([]byte)
	return raw
}

// ListUpstreamModels lists deduplicated models across enabled server accounts in enterprise.db (cached).
func (p *IsolatedUpstreamPool) ListUpstreamModels(ctx context.Context, preferred []string) ([]UpstreamModelMeta, error) {
	cands, err := p.activeOrderedAccounts(ctx, preferred, "")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]UpstreamModelMeta, 0, 32)
	for _, c := range cands {
		for _, id := range c.Models {
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, UpstreamModelMeta{ID: id, DisplayName: id, Family: InferModelFamily(id)})
		}
	}
	return out, nil
}

// UpstreamQuotaStates aggregates live 5h/weekly quota fractions across enabled server accounts (0 SQLite reads on hit).
func (p *IsolatedUpstreamPool) UpstreamQuotaStates(ctx context.Context, preferred []string) (map[string]UpstreamQuotaState, error) {
	cands, err := p.activeOrderedAccounts(ctx, preferred, "")
	if err != nil {
		return nil, err
	}
	out := map[string]UpstreamQuotaState{}
	for _, c := range cands {
		for _, q := range c.Quotas {
			st := out[q.Family]
			st.Family = q.Family
			st.TotalAccounts++
			if c.LicenseStatus == "ok" {
				st.HealthyAccounts++
			}
			rt, _ := time.Parse(time.RFC3339, q.ResetTime)
			if q.Window == Window5h && q.Fraction > st.Remaining5hFrac {
				st.Remaining5hFrac = q.Fraction
				st.Reset5hAt = rt
			}
			if q.Window == WindowWeekly && q.Fraction > st.RemainingWeekFrac {
				st.RemainingWeekFrac = q.Fraction
				st.ResetWeekAt = rt
			}
			out[q.Family] = st
		}
	}
	return out, nil
}

// SelectProjectForUpstream returns the project ID of the first enabled server account (cached).
func (p *IsolatedUpstreamPool) SelectProjectForUpstream(ctx context.Context, preferred []string) string {
	cands, _ := p.activeOrderedAccounts(ctx, preferred, "")
	for _, c := range cands {
		if strings.TrimSpace(c.ProjectID) != "" {
			return strings.TrimSpace(c.ProjectID)
		}
	}
	return "aicode-consumers"
}

// EstimateDisplayCostUSD computes display-only estimated USD for admin usage reports.
func (p *IsolatedUpstreamPool) EstimateDisplayCostUSD(modelID string, inTok, cacheReadTok, outTok, thoughtsTok int64) float64 {
	return usage.ComputeCostUSD(modelID, int(inTok), int(cacheReadTok), int(outTok+thoughtsTok))
}

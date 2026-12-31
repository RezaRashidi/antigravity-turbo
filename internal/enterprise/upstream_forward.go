package enterprise

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func upstreamAccountQuotaPcts(c UpstreamAccountView, fam string) (rem5h, remW float64) {
	rem5h, remW = -1, -1
	for _, q := range c.Quotas {
		if !strings.EqualFold(q.Family, fam) {
			continue
		}
		if q.Window == Window5h {
			rem5h = q.Fraction * 100.0
		}
		if q.Window == WindowWeekly {
			remW = q.Fraction * 100.0
		}
	}
	return rem5h, remW
}

// ForwardCloudCode forwards requests with canonical anti-ban headers/payloads, strict single- and multi-account
// cooldown enforcement, safe 401/5xx retry/failover preserving warm prompt caches, and true LRU sticky affinity.
func (p *IsolatedUpstreamPool) ForwardCloudCode(ctx context.Context, req UpstreamForwardRequest) (*UpstreamForwardResult, error) {
	p.lastTraffic.Store(time.Now().Unix())
	cands, err := p.activeOrderedAccounts(ctx, req.PreferredAccounts, req.UpstreamMode)
	if err != nil || len(cands) == 0 {
		return nil, fmt.Errorf("no enabled server Google accounts configured in Enterprise Hub")
	}

	stickyID := ""
	if req.CacheAffinityKey != "" && len(cands) > 1 && req.UpstreamMode != "pinned" {
		p.stickyMu.Lock()
		if se, ok := p.stickyAccount[req.CacheAffinityKey]; ok && se.accountID != "" {
			stickyID = se.accountID
			se.lastSeen = time.Now()
			p.stickyAccount[req.CacheAffinityKey] = se
		}
		p.stickyMu.Unlock()
		if stickyID != "" {
			for i := range cands {
				if cands[i].ID == stickyID && i > 0 {
					reordered := make([]UpstreamAccountView, 0, len(cands))
					reordered = append(reordered, cands[i])
					reordered = append(reordered, cands[:i]...)
					reordered = append(reordered, cands[i+1:]...)
					cands = reordered
					break
				}
			}
		}
	}

	origin := strings.TrimRight(p.cloudCodeOriginOverride, "/")
	if origin == "" {
		origin = cloudCodeDailyOrigin
	}
	target := origin + req.Path
	if req.RawQuery != "" {
		target += "?" + req.RawQuery
	}
	fam := InferModelFamily(req.ModelID)
	cdScope := modelCooldownScope(fam, req.ModelID)
	effUA := p.EffectiveUserAgent()
	waitDur := p.slotWaitOverride
	if waitDur <= 0 {
		waitDur = defaultSlotWaitTimeout
	}

	var lastErr error
	var earliestCD time.Time
	hadTransient5xxFailover := false
	hadSlotSaturation := false
	now := time.Now()
	for idx, c := range cands {
		// Enforce cooldown STRICTLY (account-wide 401/403 + family/model-scoped 429 + SQLite persisted) even for 1-account pools.
		if cdUntil, cooled := p.activeCooldown(c.ID, fam, now); cooled {
			if earliestCD.IsZero() || cdUntil.Before(earliestCD) {
				earliestCD = cdUntil
			}
			continue
		}
		if cdScope != fam {
			if cdUntil, cooled := p.activeCooldown(c.ID, cdScope, now); cooled {
				if earliestCD.IsZero() || cdUntil.Before(earliestCD) {
					earliestCD = cdUntil
				}
				continue
			}
		}
		if c.CooldownUntil != nil && now.Before(*c.CooldownUntil) {
			if earliestCD.IsZero() || c.CooldownUntil.Before(earliestCD) {
				earliestCD = *c.CooldownUntil
			}
			continue
		}
		var releaseSlot func()
		var slotOK bool
		if len(cands) > 1 && idx < len(cands)-1 {
			releaseSlot, slotOK = p.tryAcquireUpstreamSlot(c.ID)
		} else {
			releaseSlot, slotOK = p.acquireUpstreamSlot(ctx, c.ID, waitDur)
		}
		if !slotOK {
			hadSlotSaturation = true
			continue
		}
		tok, tErr := p.getCachedAccessToken(ctx, c.ID, false)
		if tErr != nil || tok == "" {
			releaseSlot()
			lastErr = tErr
			continue
		}
		acctProj := strings.TrimSpace(c.ProjectID)
		if acctProj == "" {
			acctProj = "aicode-consumers"
		}
		acctBody := rewriteCloudCodeBodyForAccountWithUA(req.Body, acctProj, req.MaxOutputTokensCap, req.IsGeneration, p.store.keys, c.ID, req.UserID, effUA, req.ConvID)
		var gzBody []byte
		useGzip := false
		if req.IsGeneration {
			if gz, ok := compressEnterpriseGzip(acctBody); ok {
				gzBody, useGzip = gz, true
			}
		}

		sendOnce := func(bearer string, compressed bool) (*http.Response, error) {
			bodyBytes := acctBody
			if compressed {
				bodyBytes = gzBody
			}
			upReq, rErr := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(bodyBytes))
			if rErr != nil {
				return nil, rErr
			}
			copySafeEnterpriseLSHeaders(upReq.Header, req.Headers, p.store.keys, c.ID, req.UserID)
			upReq.Header.Set("Authorization", "Bearer "+bearer)
			upReq.Header.Set("Content-Type", "application/json")
			if compressed {
				upReq.Header.Set("Content-Encoding", "gzip")
			}
			upReq.Header.Set("User-Agent", effUA)
			if strings.EqualFold(c.AuthMethod, "consumer") || strings.HasPrefix(c.ClientID, "884354919052-") || strings.HasPrefix(c.ClientID, "1071006060591-") {
				upReq.Header.Set("X-Aicode-Account-Track", "consumer")
			}
			if req.Stream {
				upReq.Header.Set("Accept", "text/event-stream")
				upReq.Header.Set("Accept-Encoding", "identity")
			} else {
				upReq.Header.Set("Accept", "application/json")
				upReq.Header.Set("Accept-Encoding", "gzip")
			}
			return p.client().Do(upReq)
		}

		start := time.Now()
		if req.OnAccountSelected != nil {
			req.OnAccountSelected(c.Email)
		}
		attemptStart := time.Now()
		resp, dErr := sendOnce(tok, useGzip)
		if dErr == nil && resp.StatusCode == http.StatusUnauthorized {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			fresh, rErr := p.getCachedAccessToken(ctx, c.ID, true)
			if rErr != nil || fresh == "" {
				releaseSlot()
				lastErr = rErr
				if lastErr == nil {
					lastErr = fmt.Errorf("upstream token refresh failed")
				}
				continue
			}
			tok = fresh
			attemptStart = time.Now()
			resp, dErr = sendOnce(tok, useGzip)
			if dErr == nil && resp.StatusCode == http.StatusUnauthorized {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				cd := 10 * time.Minute
				p.setCooldown(c.ID, "", cd)
				_ = p.store.SetUpstreamCooldown(ctx, c.ID, time.Now().Add(cd))
				releaseSlot()
				lastErr = fmt.Errorf("upstream 401 after refresh")
				continue
			}
		}
		if dErr == nil && useGzip && (resp.StatusCode == http.StatusUnsupportedMediaType || resp.StatusCode == http.StatusBadRequest) {
			shouldRetryPlain := resp.StatusCode == http.StatusUnsupportedMediaType
			var peek []byte
			if !shouldRetryPlain {
				peek, _ = readDecodedBodyBounded(resp, 8<<10)
				low := strings.ToLower(string(peek))
				shouldRetryPlain = strings.Contains(low, "gzip") || strings.Contains(low, "content-encoding") || strings.Contains(low, "decompress")
			} else {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			}
			_ = resp.Body.Close()
			if shouldRetryPlain {
				useGzip = false
				resp, dErr = sendOnce(tok, false)
			} else {
				// Restore read 400 body without double-sending a genuine client 400.
				resp.Body = io.NopCloser(bytes.NewReader(peek))
				resp.Header.Del("Content-Encoding")
			}
		}
		if dErr == nil && isTransientUpstream5xx(resp.StatusCode) {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			// Retry once on the warm sticky (or single) account first so prompt cache stays intact.
			if c.ID == stickyID || len(cands) == 1 || req.UpstreamMode == "pinned" {
				select {
				case <-time.After(400 * time.Millisecond):
					attemptStart = time.Now()
					resp, dErr = sendOnce(tok, useGzip)
				case <-ctx.Done():
					releaseSlot()
					return nil, ctx.Err()
				}
			}
			if dErr == nil && isTransientUpstream5xx(resp.StatusCode) && len(cands) > 1 && req.UpstreamMode != "pinned" {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				p.setCooldown(c.ID, fam, 10*time.Second)
				hadTransient5xxFailover = true
				releaseSlot()
				lastErr = fmt.Errorf("upstream %d", resp.StatusCode)
				continue
			}
		}
		if dErr != nil {
			releaseSlot()
			p.hubLog.Error("cloudcode", "upstream CloudCode request failed", map[string]any{"account": c.Email, "model": req.ModelID, "proxy": p.ProxySummary(), "latency_ms": time.Since(start).Milliseconds(), "error": dErr.Error()})
			lastErr = dErr
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusPreconditionFailed {
			errBody, _ := readDecodedBodyBounded(resp, 64<<10)
			_ = resp.Body.Close()
			releaseSlot()
			if !req.SkipCooldown {
				if resp.StatusCode == http.StatusTooManyRequests {
					rem5, remW := upstreamAccountQuotaPcts(c, fam)
					hasQuota := rem5 > 0 || remW > 0
					cd := parseRetryCooldownFromResponse(resp.Header, errBody, hasQuota, 60*time.Second)
					p.setCooldown(c.ID, cdScope, cd)
					cdUntil := time.Now().Add(cd)
					if earliestCD.IsZero() || cdUntil.Before(earliestCD) {
						earliestCD = cdUntil
					}
					p.hubLog.Warn("cloudcode", "upstream account cooled down after Google 429", map[string]any{"account": c.Email, "model": req.ModelID, "cooldown_sec": int(cd.Seconds())})
				} else {
					if !accounts.IsUpstreamProxyOrEdgeBlock(resp.StatusCode, errBody) {
						dec := accounts.ClassifyGoogleHTTPStatus(resp.StatusCode, errBody)
						if dec.Reason == "google_blocked" {
							// Transient proxy/location block: short in-memory cooldown only (never permanently brick account).
							p.setCooldown(c.ID, "", 2*time.Minute)
						} else {
							cd := 10 * time.Minute
							if dec.Reason == "verify_required" {
								cd = 30 * time.Minute
							} else if dec.Reason == "tos_violation" {
								cd = 24 * time.Hour
							}
							cdUntil := time.Now().Add(cd)
							p.setCooldown(c.ID, "", cd)
							if dec.Reason == "tos_violation" {
								_ = p.store.DisableUpstreamAccountWithStatus(ctx, c.ID, dec.Reason, dec.Message, cdUntil)
							} else {
								_ = p.store.SetUpstreamCooldown(ctx, c.ID, cdUntil)
								if dec.Reason != "" {
									_ = p.store.UpdateUpstreamTelemetry(ctx, c.ID, c.Tier, c.Plan, acctProj, dec.Reason, dec.Message, c.Quotas, c.Models)
								}
							}
						}
					} else {
						p.setCooldown(c.ID, "", 30*time.Second)
					}
					p.hubLog.Warn("cloudcode", "upstream account cooled down after Google 403/412", map[string]any{"account": c.Email, "status": resp.StatusCode, "model": req.ModelID})
				}
			}
			if idx < len(cands)-1 && req.UpstreamMode != "pinned" {
				lastErr = fmt.Errorf("upstream %d", resp.StatusCode)
				continue
			}
			rem5, remW := upstreamAccountQuotaPcts(c, fam)
			return &UpstreamForwardResult{
				StatusCode:         resp.StatusCode,
				ContentType:        "application/json",
				UpstreamAccountID:  c.ID,
				UpstreamAccount:    c.Email,
				Upstream5hRemPct:   rem5,
				UpstreamWeekRemPct: remW,
				Body:               io.NopCloser(bytes.NewReader(errBody)),
			}, nil
		}

		// Preserve warm sticky account across transient 5xx failover; bind only on primary hit or fresh conversation.
		if req.CacheAffinityKey != "" && resp.StatusCode < 400 && (!hadTransient5xxFailover || stickyID == "") {
			p.recordSticky(req.CacheAffinityKey, c.ID, time.Now())
		}
		bodyRC := resp.Body
		if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
			gr, gErr := gzip.NewReader(resp.Body)
			if gErr != nil {
				_ = resp.Body.Close()
				releaseSlot()
				return nil, fmt.Errorf("invalid gzip response from upstream: %w", gErr)
			}
			bodyRC = &gzipReadCloser{Reader: gr, orig: resp.Body}
		}
		bodyRC = &slotReleaseReadCloser{ReadCloser: bodyRC, release: releaseSlot}
		rem5, remW := upstreamAccountQuotaPcts(c, fam)
		return &UpstreamForwardResult{
			StatusCode:         resp.StatusCode,
			ContentType:        resp.Header.Get("Content-Type"),
			UpstreamAccountID:  c.ID,
			UpstreamAccount:    c.Email,
			Upstream5hRemPct:   rem5,
			UpstreamWeekRemPct: remW,
			AttemptStart:       attemptStart,
			Body:               bodyRC,
		}, nil
	}
	if hadSlotSaturation {
		return nil, &QuotaDeniedError{
			Reason:    "UPSTREAM_CONCURRENCY_LIMIT",
			ModelID:   req.ModelID,
			Window:    "upstream",
			ResetAt:   time.Now().UTC().Add(5 * time.Second),
			Message:   "Upstream Google account concurrency limit reached. Retry shortly.",
			StatusNum: http.StatusTooManyRequests,
		}
	}
	if !earliestCD.IsZero() {
		return nil, &QuotaDeniedError{
			Reason:    "UPSTREAM_COOLDOWN",
			ModelID:   req.ModelID,
			Window:    "upstream",
			ResetAt:   earliestCD,
			Message:   "Organization upstream pool is temporarily cooling down. Retry shortly.",
			StatusNum: http.StatusTooManyRequests,
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("upstream unavailable")
	}
	return nil, lastErr
}

func isTransientUpstream5xx(code int) bool {
	return code == http.StatusInternalServerError || code == http.StatusBadGateway || code == http.StatusServiceUnavailable || code == 529
}

// recordSticky maintains a true LRU-evicted conversation->account cache (oldest lastSeen evicted first).
func (p *IsolatedUpstreamPool) recordSticky(key, acctID string, now time.Time) {
	p.stickyMu.Lock()
	defer p.stickyMu.Unlock()
	if len(p.stickyAccount) >= 2000 {
		for k, v := range p.stickyAccount {
			if now.Sub(v.lastSeen) > 2*time.Hour {
				delete(p.stickyAccount, k)
			}
		}
		if len(p.stickyAccount) >= 2000 {
			type kv struct {
				k string
				t time.Time
			}
			all := make([]kv, 0, len(p.stickyAccount))
			for k, v := range p.stickyAccount {
				all = append(all, kv{k: k, t: v.lastSeen})
			}
			sort.Slice(all, func(i, j int) bool { return all[i].t.Before(all[j].t) })
			evictN := len(all) - 1500
			for i := 0; i < evictN && i < len(all); i++ {
				delete(p.stickyAccount, all[i].k)
			}
		}
	}
	p.stickyAccount[key] = stickyEntry{accountID: acctID, lastSeen: now}
}

type gzipReadCloser struct {
	*gzip.Reader
	orig io.Closer
}

func (g *gzipReadCloser) Close() error {
	e1 := g.Reader.Close()
	e2 := g.orig.Close()
	if e1 != nil {
		return e1
	}
	return e2
}

func readDecodedBodyBounded(resp *http.Response, maxBytes int64) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	var r io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		if gr, err := gzip.NewReader(resp.Body); err == nil {
			defer gr.Close()
			r = gr
		}
	}
	return io.ReadAll(io.LimitReader(r, maxBytes))
}

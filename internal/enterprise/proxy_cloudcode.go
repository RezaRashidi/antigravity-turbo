package enterprise

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

func (h *Hub) handleCloudCodeProxy(w http.ResponseWriter, r *http.Request) {
	user, tok, clientIP, ok := h.authenticateBearer(w, r)
	if !ok {
		return
	}
	if h.isoPool != nil {
		h.isoPool.ObserveClientUserAgent(r.Header.Get("User-Agent"))
	}
	cfg := h.GetConfig()

	p := normalizeCloudCodeRPCPath(r.URL.Path)
	switch p {
	case "/enterprise/v1internal:loadCodeAssist":
		h.serveSyntheticLoadCodeAssist(w, cfg, user)
		return
	case "/enterprise/v1internal:fetchAvailableModels":
		h.serveFilteredAvailableModels(w, r, cfg, user)
		return
	case "/enterprise/v1internal:retrieveUserQuotaSummary":
		h.serveSyntheticQuotaSummary(w, r, cfg, user)
		return
	case "/enterprise/v1internal:countTokens":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
			return
		}
		h.serveCountTokensProxy(w, r, cfg, user)
		return
	case "/enterprise/v1internal:streamGenerateContent",
		"/enterprise/v1internal:streamGenerateChat":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
			return
		}
		isSSE := r.URL.Query().Get("alt") == "" || strings.EqualFold(r.URL.Query().Get("alt"), "sse")
		h.serveGenerateProxy(w, r, cfg, user, tok, clientIP, isSSE, strings.TrimPrefix(p, "/enterprise"))
		return
	case "/enterprise/v1internal:generateContent",
		"/enterprise/v1internal:generateChat",
		"/enterprise/v1internal:tabChat",
		"/enterprise/v1internal:completeCode",
		"/enterprise/v1internal:generateCode",
		"/enterprise/v1internal:transformCode",
		"/enterprise/v1internal:internalAtomicAgenticChat":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
			return
		}
		isSSE := strings.EqualFold(r.URL.Query().Get("alt"), "sse")
		h.serveGenerateProxy(w, r, cfg, user, tok, clientIP, isSSE, strings.TrimPrefix(p, "/enterprise"))
		return
	}

	if isAllowedAuxiliaryCloudCodeRPC(p) {
		h.serveAuxiliaryCloudCodeRPC(w, r, cfg, user, strings.TrimPrefix(p, "/enterprise"))
		return
	}

	if h.tryServeSyntheticOrTelemetryRPC(w, r, cfg, user) {
		return
	}
	h.hubLog.Warn("rpc", "unsupported enterprise CloudCode RPC", map[string]any{"user": user.Username, "method": r.Method, "path": p})
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "unsupported_rpc"})
}

func normalizeCloudCodeRPCPath(p string) string {
	if strings.HasPrefix(p, "/enterprise/v1main:") {
		return "/enterprise/v1internal:" + strings.TrimPrefix(p, "/enterprise/v1main:")
	}
	if strings.HasPrefix(p, "/enterprise/v1main/") {
		return "/enterprise/v1internal/" + strings.TrimPrefix(p, "/enterprise/v1main/")
	}
	return p
}

func (h *Hub) serveCountTokensProxy(w http.ResponseWriter, r *http.Request, cfg Config, user *User) {
	if h.upstream == nil {
		writeGoogleError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "UPSTREAM_UNAVAILABLE", "Enterprise upstream pool is not configured.", "", time.Time{})
		return
	}
	if ok, retry := h.countTokRL.Allow("ct:" + user.ID); !ok {
		writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "RATE_LIMITED", "Too many token count requests.", "", time.Now().UTC().Add(retry))
		return
	}
	select {
	case h.countSem <- struct{}{}:
		defer func() { <-h.countSem }()
	default:
		writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "SERVER_BUSY", "Token counter busy. Retry shortly.", "", time.Now().UTC().Add(5*time.Second))
		return
	}

	maxMB := cfg.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 12
	}
	rawBody, err := readBoundedProxyBody(w, r, int64(maxMB)<<20)
	if err != nil {
		writeBodyReadError(w, err)
		return
	}
	if err := ValidateStrictJSONZeroTree(rawBody); err != nil {
		code := "INVALID_JSON"
		if errors.Is(err, ErrDuplicateJSONKey) {
			code = "DUPLICATE_JSON_KEY"
		}
		writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", code, "Malformed request payload.", "", time.Time{})
		return
	}
	modelID := strings.TrimPrefix(strings.TrimSpace(gjson.GetBytes(rawBody, "request.model").String()), "models/")
	if modelID == "" {
		modelID = strings.TrimPrefix(strings.TrimSpace(gjson.GetBytes(rawBody, "model").String()), "models/")
	}
	if modelID == "" {
		writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "MISSING_MODEL", "Model field is required.", "", time.Time{})
		return
	}
	effCfg := h.EffectiveConfigForUser(r.Context(), cfg, user)
	if !IsModelAllowed(effCfg.Baseline, user, modelID) {
		h.activity.RecordDebounced(r.Context(), "mod_deny:"+user.ID+":"+modelID, activityQuotaDenyDebounce, UserActivityInput{
			UserID: user.ID, Username: user.Username, EventType: "user_model_denied", Status: "warn", Reason: "MODEL_NOT_ALLOWED", IP: ExtractClientIP(r, cfg.TrustedProxyCIDRs), Detail: map[string]any{"model": modelID},
		})
		writeGoogleError(w, http.StatusForbidden, "PERMISSION_DENIED", "MODEL_NOT_ALLOWED", fmt.Sprintf("Model %q is not enabled for your enterprise account.", modelID), modelID, time.Time{})
		return
	}

	upResp, upErr := h.upstream.ForwardCloudCode(r.Context(), UpstreamForwardRequest{
		Path:              "/v1internal:countTokens",
		RawQuery:          "",
		ModelID:           modelID,
		UserID:            user.ID,
		Body:              rawBody,
		IsGeneration:      false,
		SkipCooldown:      false,
		PreferredAccounts: cfg.UpstreamAccounts,
		UpstreamMode:      cfg.UpstreamMode,
		Headers:           r.Header,
	})
	if upErr != nil {
		var denied *QuotaDeniedError
		if errors.As(upErr, &denied) {
			writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", denied.Reason, denied.Message, modelID, denied.ResetAt)
			return
		}
		writeGoogleError(w, http.StatusBadGateway, "UNAVAILABLE", "UPSTREAM_ERROR", "Upstream token counter temporarily unavailable.", modelID, time.Time{})
		return
	}
	defer upResp.Body.Close()

	if upResp.StatusCode >= 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(upResp.Body, 256<<10))
		if upResp.StatusCode == http.StatusTooManyRequests {
			writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "UPSTREAM_RATE_LIMITED", "Organization upstream pool is temporarily rate limited.", modelID, time.Now().UTC().Add(30*time.Second))
			return
		}
		if upResp.StatusCode == http.StatusBadRequest {
			writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "INVALID_REQUEST", "Token count request rejected by upstream.", modelID, time.Time{})
			return
		}
		writeGoogleError(w, http.StatusBadGateway, "UNAVAILABLE", "UPSTREAM_UNAVAILABLE", "Upstream token counter returned an error.", modelID, time.Time{})
		return
	}
	if upResp.ContentType != "" {
		w.Header().Set("Content-Type", upResp.ContentType)
	}
	w.WriteHeader(upResp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(upResp.Body, 2<<20))
}

func (h *Hub) serveGenerateProxy(w http.ResponseWriter, r *http.Request, cfg Config, user *User, tok *Token, clientIP string, isStream bool, upPath string) {
	if h.upstream == nil {
		writeGoogleError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "UPSTREAM_UNAVAILABLE", "Enterprise upstream pool is not configured.", "", time.Time{})
		return
	}
	if !h.tryAcquireGlobalStream(cfg.GlobalMaxStreams) {
		writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "SERVER_BUSY", "Enterprise hub capacity reached. Retry shortly.", "", time.Now().UTC().Add(10*time.Second))
		return
	}
	defer h.activeStreams.Add(-1)

	select {
	case h.bodySem <- struct{}{}:
	case <-r.Context().Done():
		return
	default:
		writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "SERVER_BUSY", "Request ingestion queue full. Retry shortly.", "", time.Now().UTC().Add(3*time.Second))
		return
	}
	maxMB := cfg.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 12
	}
	rawBody, err := readBoundedProxyBody(w, r, int64(maxMB)<<20)
	<-h.bodySem
	if err != nil {
		writeBodyReadError(w, err)
		return
	}

	if err := ValidateStrictJSONZeroTree(rawBody); err != nil {
		code := "INVALID_JSON"
		if errors.Is(err, ErrDuplicateJSONKey) {
			code = "DUPLICATE_JSON_KEY"
		}
		writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", code, "Malformed request payload.", "", time.Time{})
		return
	}

	modelID := strings.TrimPrefix(strings.TrimSpace(gjson.GetBytes(rawBody, "model").String()), "models/")
	if modelID == "" {
		writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "MISSING_MODEL", "Model field is required.", "", time.Time{})
		return
	}

	effCfg := h.EffectiveConfigForUser(r.Context(), cfg, user)
	if !IsModelAllowed(effCfg.Baseline, user, modelID) {
		h.activity.RecordDebounced(r.Context(), "mod_deny:"+user.ID+":"+modelID, activityQuotaDenyDebounce, UserActivityInput{
			UserID: user.ID, Username: user.Username, EventType: "user_model_denied", Status: "warn", Reason: "MODEL_NOT_ALLOWED", IP: clientIP, DeviceInfo: tok.DeviceInfo, TokenPrefix: tok.TokenPrefix, Detail: map[string]any{"model": modelID},
		})
		writeGoogleError(w, http.StatusForbidden, "PERMISSION_DENIED", "MODEL_NOT_ALLOWED", fmt.Sprintf("Model %q is not enabled for your enterprise account.", modelID), modelID, time.Time{})
		return
	}

	estInTok := estimatePromptTokens(rawBody)
	if effCfg.Baseline.MaxInputTokensPerRequest > 0 && estInTok > effCfg.Baseline.MaxInputTokensPerRequest {
		writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "INPUT_TOO_LARGE", "Prompt exceeds maximum allowed input tokens.", modelID, time.Time{})
		return
	}

	fam := InferModelFamily(modelID)
	if upStates, err := h.upstream.UpstreamQuotaStates(r.Context(), cfg.UpstreamAccounts); err == nil {
		if st, ok := upStates[fam]; ok {
			if rErr := CheckReserveGate(user, fam, st, cfg.Boost); rErr != nil {
				writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "EMERGENCY_RESERVE_MODE", rErr.Error(), modelID, st.ResetWeekAt)
				return
			}
		}
	}

	res, qErr := h.quota.ReserveWithConfig(effCfg, user, tok.ID, modelID, estInTok)
	if qErr != nil {
		var denied *QuotaDeniedError
		if errors.As(qErr, &denied) {
			h.hubLog.Warn("quota", "user request denied by quota gate", map[string]any{"user": user.Username, "model": modelID, "reason": denied.Reason, "ip": clientIP})
			h.activity.RecordDebounced(r.Context(), "q_deny:"+user.ID+":"+modelID+":"+denied.Reason, activityQuotaDenyDebounce, UserActivityInput{
				UserID: user.ID, Username: user.Username, EventType: "user_quota_denied", Status: "warn", Reason: denied.Reason, IP: clientIP, DeviceInfo: tok.DeviceInfo, TokenPrefix: tok.TokenPrefix, Detail: map[string]any{"model": modelID, "window": denied.Window},
			})
			writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", denied.Reason, denied.Message, modelID, denied.ResetAt)
			return
		}
		h.hubLog.Warn("quota", "user request denied by policy", map[string]any{"user": user.Username, "model": modelID, "ip": clientIP, "error": qErr.Error()})
		writeGoogleError(w, http.StatusForbidden, "PERMISSION_DENIED", "ACCESS_DENIED", "Request denied by enterprise policy.", modelID, time.Time{})
		return
	}

	startTime := time.Now()
	outcome := CommitOutcome{
		StatusCode:         http.StatusBadGateway,
		IsStream:           isStream,
		ConcurrentAtStart:  1,
		ClientIP:           clientIP,
		Upstream5hRemPct:   -1,
		UpstreamWeekRemPct: -1,
	}
	// Register Commit immediately after ReserveWithConfig so activeStreams and inFlight tokens can never leak.
	defer func() {
		if outcome.DurationMs == 0 {
			outcome.DurationMs = time.Since(startTime).Milliseconds()
		}
		h.quota.Commit(effCfg.Baseline, user, res, outcome)
	}()

	convID := extractConversationID(rawBody, r.Header)
	outcome.CascadeHash = shortCascadeHash(user.ID, convID)
	affinityKey := ""
	if convID != "" {
		affinityKey = h.store.keys.HMACCacheAffinity(user.ID, convID)
	}
	mult := ResolveModelMultiplier(effCfg.Baseline, user, modelID)
	dynMaxOutCap := DynamicMaxOutputCap(effCfg.Baseline.MaxOutputTokensCap, res.RemainingEff, mult)

	maxDur := time.Duration(cfg.MaxStreamDurationSec) * time.Second
	if maxDur <= 0 {
		maxDur = 15 * time.Minute
	}
	streamCtx, cancel := context.WithTimeout(r.Context(), maxDur)
	defer cancel()
	if res.CountsAsStream {
		h.quota.RegisterLiveStream(res, user.Username, cancel)
	}
	if concAtStart, _ := h.quota.ActiveStreamCounts(); concAtStart >= 1 {
		outcome.ConcurrentAtStart = concAtStart
	}

	fwdBody := rawBody
	if h.upstream != h.isoPool {
		realProj := h.upstream.SelectProjectForUpstream(streamCtx, cfg.UpstreamAccounts)
		fwdBody = rewriteCloudCodeBodyForAccount(rawBody, realProj, dynMaxOutCap, true, h.store.keys, "custom", user.ID, convID)
	}
	rawQuery := ""
	if isStream {
		rawQuery = "alt=sse"
	}
	upResp, upErr := h.upstream.ForwardCloudCode(streamCtx, UpstreamForwardRequest{
		Path:               upPath,
		RawQuery:           rawQuery,
		ModelID:            modelID,
		UserID:             user.ID,
		ConvID:             convID,
		Body:               fwdBody,
		MaxOutputTokensCap: dynMaxOutCap,
		IsGeneration:       true,
		CacheAffinityKey:   affinityKey,
		PreferredAccounts:  cfg.UpstreamAccounts,
		UpstreamMode:       cfg.UpstreamMode,
		Stream:             isStream,
		Headers:            r.Header,
		OnAccountSelected: func(em string) {
			h.quota.SetStreamUpstream(res, em)
		},
	})
	if upErr != nil {
		outcome.UpstreamErr = true
		var denied *QuotaDeniedError
		if errors.As(upErr, &denied) {
			outcome.StatusCode = http.StatusTooManyRequests
			writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", denied.Reason, denied.Message, modelID, denied.ResetAt)
			return
		}
		outcome.StatusCode = http.StatusBadGateway
		writeGoogleError(w, http.StatusBadGateway, "UNAVAILABLE", "UPSTREAM_ERROR", "Upstream AI provider temporarily unavailable.", modelID, time.Time{})
		return
	}
	defer upResp.Body.Close()

	outcome.UpstreamAccountID = upResp.UpstreamAccountID
	outcome.UpstreamAccount = upResp.UpstreamAccount
	h.quota.SetStreamUpstream(res, upResp.UpstreamAccount)
	outcome.Upstream5hRemPct = upResp.Upstream5hRemPct
	outcome.UpstreamWeekRemPct = upResp.UpstreamWeekRemPct
	outcome.StatusCode = upResp.StatusCode

	if upResp.StatusCode >= 400 {
		outcome.UpstreamErr = true
		_, _ = io.Copy(io.Discard, io.LimitReader(upResp.Body, 256<<10))
		if upResp.StatusCode == http.StatusUnauthorized || upResp.StatusCode == http.StatusForbidden {
			h.audit.SendSecurityWebhook(cfg.WebhookAlertURL, "upstream_auth_error", fmt.Sprintf("upstream=%s status=%d", upResp.UpstreamAccount, upResp.StatusCode))
		}
		if upResp.StatusCode == http.StatusTooManyRequests {
			writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "UPSTREAM_RATE_LIMITED", "Organization upstream pool is temporarily rate limited.", modelID, time.Now().UTC().Add(60*time.Second))
			return
		}
		if upResp.StatusCode == http.StatusBadRequest {
			writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "INVALID_REQUEST", "Request rejected by upstream model.", modelID, time.Time{})
			return
		}
		writeGoogleError(w, http.StatusBadGateway, "UNAVAILABLE", "UPSTREAM_UNAVAILABLE", "Upstream AI provider returned an error.", modelID, time.Time{})
		return
	}

	if isStream {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		if rc := http.NewResponseController(w); rc.Flush() != nil {
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
		meterStart := startTime
		if !upResp.AttemptStart.IsZero() {
			meterStart = upResp.AttemptStart
		}
		h.quota.SetStreamAttemptStart(res, meterStart)
		meter := CopySSEAndMeterFromWithProgress(streamCtx, w, upResp.Body, meterStart, func(p StreamProgress) {
			h.quota.UpdateStreamProgress(res, p)
		})
		outcome.InputTokens = meter.InputTokens
		outcome.CacheReadTokens = meter.CacheReadTokens
		outcome.CacheCreationTokens = meter.CacheCreationTokens
		outcome.OutputTokens = meter.OutputTokens
		outcome.ThoughtsTokens = meter.ThoughtsTokens
		outcome.BytesStreamed = meter.BytesStreamed
		outcome.TTFTMs = meter.TTFTMs
		outcome.DurationMs = meter.DurationMs
		outcome.HasUsageMeta = meter.HasUsageMeta
		outcome.Aborted = meter.ClientAborted
		outcome.UpstreamErr = meter.UpstreamErr
		return
	}

	respBytes, rErr := io.ReadAll(io.LimitReader(upResp.Body, 32<<20))
	if rErr != nil {
		outcome.UpstreamErr = true
		writeGoogleError(w, http.StatusBadGateway, "UNAVAILABLE", "UPSTREAM_READ_ERROR", "Upstream response interrupted.", modelID, time.Time{})
		return
	}
	meter := ExtractUsageFromJSON(respBytes)
	outcome.InputTokens = meter.InputTokens
	outcome.CacheReadTokens = meter.CacheReadTokens
	outcome.CacheCreationTokens = meter.CacheCreationTokens
	outcome.OutputTokens = meter.OutputTokens
	outcome.ThoughtsTokens = meter.ThoughtsTokens
	outcome.BytesStreamed = meter.BytesStreamed
	outcome.DurationMs = time.Since(startTime).Milliseconds()
	outcome.HasUsageMeta = meter.HasUsageMeta

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
}

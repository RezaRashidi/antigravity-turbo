package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
	"golang.org/x/sync/singleflight"
)

const (
	cloudCodeDailyBase = "https://daily-cloudcode-pa.googleapis.com"
	quotaCacheTTL      = 28 * time.Second
)

var (
	quotaFlight   singleflight.Group
	quotaMemMu    sync.Mutex
	quotaMemCache = map[string]time.Time{}
)

// RefreshGoogleQuota fetches CloudCode loadCodeAssist, fetchAvailableModels, and retrieveUserQuotaSummary
// matching v2.40.0 telemetry semantics and persists quotas + tier + health atomically.
func RefreshGoogleQuota(ctx context.Context, client *http.Client, rec *RawAccountRecord, force bool) error {
	if rec == nil || (rec.Provider != "" && rec.Provider != "google_oauth") {
		return nil
	}
	emKey := strings.ToLower(strings.TrimSpace(rec.Email))
	if !force {
		quotaMemMu.Lock()
		last := quotaMemCache[emKey]
		quotaMemMu.Unlock()
		if !last.IsZero() && time.Since(last) < quotaCacheTTL && rec.LicenseStatus == "ok" {
			return nil
		}
	}

	_, err, _ := quotaFlight.Do(emKey, func() (any, error) {
		if client == nil {
			client = googleAccountHTTPClientFromConfig(rec.Email, 8*time.Second)
		}
		tok, tErr := RefreshGoogleTokenSingleflight(ctx, client, rec, false)
		if tErr != nil || tok == "" {
			if tErr != nil && !isTransientRefreshTransportErr(tErr) {
				msg := tErr.Error()
				mutateAccountDoc(rec.Email, func(doc map[string]any) bool {
					doc["refresh_error"] = msg
					return true
				})
			}
			return nil, tErr
		}
		doOnce := func(path string, body []byte, accessTok string) (int, []byte, error) {
			req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, cloudCodeDailyBase+path, bytes.NewReader(body))
			if rErr != nil {
				return 0, nil, rErr
			}
			req.Header.Set("Authorization", "Bearer "+accessTok)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", AuthenticUserAgent())
			if NeedsConsumerAccountTrack(rec) {
				req.Header.Set("X-Aicode-Account-Track", "consumer")
			}
			resp, dErr := client.Do(req)
			if dErr != nil {
				return 0, nil, dErr
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			return resp.StatusCode, raw, nil
		}
		refreshed := false
		doCC := func(path string, body []byte) (int, []byte, error) {
			code, raw, dErr := doOnce(path, body, tok)
			if dErr == nil && code == http.StatusUnauthorized && !refreshed {
				refreshed = true
				if freshTok, fErr := RefreshGoogleTokenSingleflight(ctx, client, rec, true); fErr == nil && freshTok != "" && freshTok != tok {
					tok = freshTok
					return doOnce(path, body, tok)
				}
			}
			return code, raw, dErr
		}

		proj := strings.TrimSpace(rec.CloudAICompanionProj)
		var lcaInfo loadCodeAssistInfo
		var geoBlocked, requiresVerify, lcaOK bool
		var lcaRestriction HealthDecision
		if code, lcaRaw, lErr := doCC("/v1internal:loadCodeAssist", loadCodeAssistRequestBody()); lErr == nil {
			if code == http.StatusOK {
				lcaOK = true
				lcaInfo = parseLoadCodeAssistInfo(lcaRaw)
				if lcaInfo.Project != "" {
					proj = lcaInfo.Project
				}
				lcaRestriction, geoBlocked, requiresVerify = classifyIneligibleTiers(lcaInfo)
			} else if code >= 400 && !IsUpstreamProxyOrEdgeBlock(code, lcaRaw) {
				decLCA := ClassifyGoogleHTTPStatus(code, lcaRaw)
				switch decLCA.Reason {
				case "google_blocked":
					geoBlocked = true
				case "tos_violation", "verify_required", "auth_failed", "no_license":
					lcaRestriction = decLCA
				}
			}
		}
		// Short-circuit immediately when loadCodeAssist already reports TOS/verify restriction
		// so we never fire fetchAvailableModels, retrieveUserQuotaSummary, or synthetic probes at a restricted account.
		if !geoBlocked && (lcaRestriction.Reason == "tos_violation" || lcaRestriction.Reason == "verify_required") {
			MarkAccountUnhealthyDisk(rec.Email, lcaRestriction, "quota")
			quotaMemMu.Lock()
			quotaMemCache[emKey] = time.Now()
			quotaMemMu.Unlock()
			notifyQuotaUpdated(rec.Email)
			return nil, nil
		}

		if proj == "" {
			proj = "aicode-consumers"
		}
		projPayload, _ := json.Marshal(map[string]string{"project": proj})
		mCode, mRaw, mErr := doCC("/v1internal:fetchAvailableModels", projPayload)
		tierType := lcaInfo.TierType
		planName := lcaInfo.PlanName
		var modelNames, modelIDs []string
		var modelBuckets []QuotaBucket
		var mRestriction HealthDecision
		if mErr == nil && mCode == http.StatusOK {
			var mTier string
			mTier, modelNames, modelIDs, modelBuckets = classifyCloudCodeModels(mRaw)
			if tierType == "" {
				tierType = mTier
			}
			if planName == "" && mTier != "" {
				if mTier == "Paid Pro" {
					planName = "Google AI Pro"
				} else {
					planName = mTier
				}
			}
		} else if mErr == nil && (mCode == http.StatusUnauthorized || mCode == http.StatusForbidden || mCode == http.StatusPreconditionFailed) && !IsUpstreamProxyOrEdgeBlock(mCode, mRaw) {
			mDec := ClassifyGoogleHTTPStatus(mCode, mRaw)
			if mDec.Reason == "google_blocked" {
				geoBlocked = true
			} else if mDec.Reason == "tos_violation" || mDec.Reason == "verify_required" || mDec.Reason == "auth_failed" {
				mRestriction = mDec
			}
		}
		if tierType == "" && len(lcaInfo.IneligibleTiers) > 0 {
			for _, it := range lcaInfo.IneligibleTiers {
				if it.TierID == "" {
					continue
				}
				tid, pn, tt := mapTierIDToLabels(it.TierID, "", "")
				if tt != "" {
					tierType = tt
					if planName == "" {
						planName = pn
					}
					if lcaInfo.TierID == "" {
						lcaInfo.TierID = tid
					}
					break
				}
			}
		}
		if lcaInfo.TierID == "" && tierType == "Free" {
			for _, it := range lcaInfo.IneligibleTiers {
				if it.TierID != "" {
					lcaInfo.TierID = it.TierID
					break
				}
			}
		}

		qCode, qRaw, qErr := doCC("/v1internal:retrieveUserQuotaSummary", projPayload)

		var buckets []QuotaBucket
		var bankedResets any
		var modelAvailabilities map[string]any
		qOK := false
		status := ""
		var dec HealthDecision
		activeRestriction := lcaRestriction
		if activeRestriction.Reason == "" {
			activeRestriction = mRestriction
		}
		preserveRestriction := ""
		if activeRestriction.Reason == "" {
			activeRestriction, preserveRestriction = resolvePersistentRestrictionOnRefresh(rec.Email, proj, modelIDs, force, doCC)
		}
		if qErr == nil && qCode == http.StatusOK {
			qOK = true
			buckets = ParseQuotaSummaryBuckets(qRaw)
			bankedResets, modelAvailabilities = parseQuotaSummaryExtras(qRaw)
			if len(buckets) == 0 && len(modelBuckets) > 0 {
				buckets = modelBuckets
			}
			if activeRestriction.Reason != "" {
				status = activeRestriction.Reason
				dec = activeRestriction
				MarkAccountUnhealthyDisk(rec.Email, dec, "quota")
			} else if preserveRestriction != "" {
				status = preserveRestriction
			} else {
				clearAccountUnhealthySources(rec.Email)
				status = "ok"
			}
		} else if qErr == nil && qCode == http.StatusTooManyRequests {
			dec = ClassifyGoogleHTTPStatus(qCode, qRaw)
			resetTS := gjson.GetBytes(qRaw, "error.details.0.metadata.quotaResetTimeStamp").String()
			RecordAccountRateLimitDisk(rec.Email, "", dec.Message, resetTS, "quota_refresh", dec.Cooldown)
			if len(modelBuckets) > 0 {
				buckets = modelBuckets
				if HasRemainingQuota(Account{Quotas: buckets}) {
					status = "ok"
				} else {
					status = "exhausted"
				}
			} else {
				status = "rate_limited_429"
			}
		} else if qErr == nil && (qCode == http.StatusForbidden || qCode == http.StatusUnauthorized || qCode == http.StatusPreconditionFailed) && !IsUpstreamProxyOrEdgeBlock(qCode, qRaw) {
			qDec := ClassifyGoogleHTTPStatus(qCode, qRaw)
			if qDec.Reason == "google_blocked" {
				geoBlocked = true
			}
			if qDec.Reason == "tos_violation" || qDec.Reason == "verify_required" || qDec.Reason == "auth_failed" {
				dec = qDec
				status = dec.Reason
				MarkAccountUnhealthyDisk(rec.Email, dec, "quota")
			} else if requiresVerify && !lcaInfo.HasTier {
				status = "verify_required"
				MarkAccountUnhealthyDisk(rec.Email, activeRestriction, "quota")
			} else if len(modelIDs) > 0 && len(modelBuckets) > 0 && activeRestriction.Reason == "" && preserveRestriction == "" {
				buckets = modelBuckets
				clearAccountUnhealthySources(rec.Email)
				status = "ok"
			} else if geoBlocked && qDec.Reason == "google_blocked" && activeRestriction.Reason == "" && preserveRestriction == "" {
				clearAccountUnhealthySources(rec.Email)
				status = "ok"
			} else if preserveRestriction != "" {
				status = preserveRestriction
			} else {
				dec = qDec
				status = dec.Reason
				MarkAccountUnhealthyDisk(rec.Email, dec, "quota")
			}
		} else {
			if len(modelBuckets) > 0 {
				buckets = modelBuckets
			}
			if activeRestriction.Reason != "" {
				dec = activeRestriction
				status = dec.Reason
				MarkAccountUnhealthyDisk(rec.Email, dec, "quota")
			}
		}

		if len(buckets) > 0 && len(modelBuckets) > 0 {
			present := map[string]bool{}
			for _, b := range buckets {
				present[b.Family] = true
			}
			for _, mb := range modelBuckets {
				if !present[mb.Family] {
					buckets = append(buckets, mb)
					present[mb.Family] = true
				}
			}
		}
		if status == "ok" && len(buckets) > 0 && !HasRemainingQuota(Account{Quotas: buckets}) {
			status = "exhausted"
		}

		nowISO := time.Now().UTC().Format(time.RFC3339)
		mutateAccountDoc(rec.Email, func(doc map[string]any) bool {
			if len(buckets) > 0 {
				doc["quotas"] = buckets
				doc["quotas_updated_at"] = nowISO
			}
			if lcaInfo.TierID != "" {
				doc["tier_id"] = lcaInfo.TierID
			}
			if planName != "" {
				doc["plan"] = planName
			}
			if tierType != "" {
				doc["tier_type"] = tierType
				curTier, _ := doc["tier"].(string)
				if (status == "ok" || status == "exhausted") && (curTier == "" || isErrorTierLabel(curTier) || strings.EqualFold(curTier, "Paid Pro") || strings.EqualFold(curTier, "Free") || strings.EqualFold(curTier, "Ultra") || strings.EqualFold(curTier, "Ultra Lite") || strings.EqualFold(curTier, "Plus")) {
					doc["tier"] = tierType
				}
			}
			if len(modelNames) > 0 {
				doc["available_models"] = modelNames
				doc["available_model_ids"] = modelIDs
				doc["model_count"] = len(modelIDs)
			}
			if lcaInfo.Project != "" {
				doc["cloudaicompanion_project"] = lcaInfo.Project
			}
			// A geo block may also be reported by fetchAvailableModels/retrieveUserQuotaSummary
			// while loadCodeAssist still answers 200, so never clear the bypass unless every
			// probe (loadCodeAssist, models, quota) came back healthy.
			switch {
			case geoBlocked:
				applyGeoBypassInDoc(doc)
			case lcaOK && qOK && status == "ok":
				if bp, _ := doc["is_bypassed"].(bool); bp {
					doc["is_bypassed"] = false
				}
			}
			if lcaOK {
				doc["gcp_managed"] = lcaInfo.GCPManaged
				doc["is_workspace_user"] = lcaInfo.IsWorkspaceUser
				if lcaInfo.ProjectValidationError != "" {
					doc["project_validation_error"] = lcaInfo.ProjectValidationError
				} else {
					delete(doc, "project_validation_error")
				}
				if lcaInfo.AvailableCredits != nil {
					doc["available_credits"] = lcaInfo.AvailableCredits
				} else {
					delete(doc, "available_credits")
				}
			}
			if qOK {
				if bankedResets != nil {
					doc["banked_resets"] = bankedResets
				} else {
					delete(doc, "banked_resets")
				}
				if len(modelAvailabilities) > 0 {
					doc["model_availabilities"] = modelAvailabilities
				} else {
					delete(doc, "model_availabilities")
				}
			}
			if lcaInfo.PlanNotice != "" {
				doc["plan_notice"] = lcaInfo.PlanNotice
				doc["plan_notice_url"] = lcaInfo.PlanNoticeURL
			} else if lcaOK {
				delete(doc, "plan_notice")
				delete(doc, "plan_notice_url")
			}
			switch status {
			case "ok":
				clearHealthFieldsInDoc(doc)
				doc["license_status"] = "ok"
			case "exhausted":
				doc["license_status"] = "exhausted"
			}
			return true
		})

		quotaMemMu.Lock()
		quotaMemCache[emKey] = time.Now()
		quotaMemMu.Unlock()
		notifyQuotaUpdated(rec.Email)
		return nil, nil
	})
	return err
}

func isTransientRefreshTransportErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "eof") ||
		strings.Contains(low, "i/o timeout") ||
		strings.Contains(low, "tls handshake") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "connection refused") ||
		strings.Contains(low, "no such host") ||
		strings.Contains(low, "network is unreachable") ||
		strings.Contains(low, "proxyconnect")
}

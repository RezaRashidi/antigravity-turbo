package media

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"
)

// QuotaFailureInfo holds parsed fields from Google API 429 error.details.
type QuotaFailureInfo struct {
	RetryDelay     time.Duration
	QuotaID        string
	QuotaMetric    string
	QuotaLimit     string
	IsFreeTierHint bool
	IsPerModel     bool
}

func isBudgetExceeded(k KeyConfig, u KeyRuntimeUsage) bool {
	if k.DailyReqLimit > 0 && u.DailyReqs >= k.DailyReqLimit {
		return true
	}
	if k.ManualBudgetUSD > 0 && u.TotalEstUSD >= k.ManualBudgetUSD {
		return true
	}
	return false
}

// ParseGoogleErrorDetails extracts RetryInfo.retryDelay and QuotaFailure metadata from a Google error body.
func ParseGoogleErrorDetails(raw []byte) QuotaFailureInfo {
	var info QuotaFailureInfo
	if len(raw) == 0 {
		return info
	}
	var doc struct {
		Error struct {
			Message string `json:"message"`
			Details []struct {
				Type       string `json:"@type"`
				RetryDelay string `json:"retryDelay"`
				Violations []struct {
					QuotaID     string `json:"quotaId"`
					QuotaMetric string `json:"quotaMetric"`
					QuotaValue  string `json:"quotaValue"`
				} `json:"violations"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return info
	}
	lowMsg := strings.ToLower(doc.Error.Message)
	if strings.Contains(lowMsg, "free tier") || strings.Contains(lowMsg, "freetier") {
		info.IsFreeTierHint = true
	}
	for _, d := range doc.Error.Details {
		if d.RetryDelay != "" {
			if dur, err := time.ParseDuration(strings.TrimSpace(d.RetryDelay)); err == nil && dur > 0 {
				info.RetryDelay = dur
			}
		}
		for _, v := range d.Violations {
			if info.QuotaID == "" && v.QuotaID != "" {
				info.QuotaID = v.QuotaID
			}
			if info.QuotaMetric == "" && v.QuotaMetric != "" {
				info.QuotaMetric = v.QuotaMetric
			}
			if info.QuotaLimit == "" && v.QuotaValue != "" {
				info.QuotaLimit = v.QuotaValue
			}
			lowID := strings.ToLower(v.QuotaID + " " + v.QuotaMetric)
			if strings.Contains(lowID, "freetier") || strings.Contains(lowID, "free_tier") || strings.Contains(lowID, "free-tier") {
				info.IsFreeTierHint = true
			}
			if strings.Contains(lowID, "permodel") || strings.Contains(lowID, "per_model") {
				info.IsPerModel = true
			}
		}
	}
	return info
}

// SelectCandidates orders eligible healthy keys for provider according to LB strategy
// (sticky_session, round_robin, or least_used) while skipping excluded/cooled-down/over-budget keys.
func (s *Store) SelectCandidates(provider, sessionID string, exclude map[string]bool) ([]KeyConfig, string, error) {
	return s.SelectCandidatesForModel(provider, "", sessionID, exclude)
}

// SelectCandidatesForModel is like SelectCandidates but honors per-model cooldowns so a 429 on one
// model (e.g. Lyria) does NOT block healthy calls to another model (e.g. TTS) on the same key.
func (s *Store) SelectCandidatesForModel(provider, model, sessionID string, exclude map[string]bool) ([]KeyConfig, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	st := s.loadUsageLocked()
	now := s.nowFn()
	day := currentDayKey(now)
	normModel := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(model), "models/"))

	prov := normalizeProvider(provider)
	var healthy []KeyConfig
	for _, k := range cfg.Keys {
		if !k.Enabled || k.APIKey == "" {
			continue
		}
		if prov != "" && k.Provider != prov {
			continue
		}
		if exclude != nil && exclude[k.ID] {
			continue
		}
		u := st.ByKey[k.ID]
		if u.DayKey != day {
			u.DailyReqs = 0
			u.DailyEstUSD = 0
		}
		if u.CooldownUntil > now.Unix() {
			lowQ := strings.ToLower(u.LastQuotaID)
			if !(u.Status == "quota_exhausted" && (strings.Contains(lowQ, "permodel") || strings.Contains(lowQ, "per_model"))) {
				continue
			}
		}
		if normModel != "" && u.ModelQuotas != nil {
			if mq, ok := u.ModelQuotas[normModel]; ok && mq.CooldownUntil > now.Unix() {
				continue
			}
		}
		if u.Status == "invalid_key" {
			continue
		}
		if isBudgetExceeded(k, u) {
			continue
		}
		healthy = append(healthy, k)
	}
	if len(healthy) == 0 {
		return nil, cfg.LBStrategy, fmt.Errorf("no healthy enabled %s media key available", prov)
	}

	// Prune expired sticky pins opportunistically.
	dirty := false
	for sid, pin := range st.StickyPins {
		if pin.ExpiresAt <= now.Unix() {
			delete(st.StickyPins, sid)
			dirty = true
		}
	}

	var ordered []KeyConfig
	switch cfg.LBStrategy {
	case StrategyRoundRobin:
		start := st.NextRR % len(healthy)
		for i := 0; i < len(healthy); i++ {
			ordered = append(ordered, healthy[(start+i)%len(healthy)])
		}
		st.NextRR = (start + 1) % len(healthy)
		dirty = true
	case StrategyLeastUsed:
		ordered = append([]KeyConfig(nil), healthy...)
		sort.SliceStable(ordered, func(i, j int) bool {
			ui := st.ByKey[ordered[i].ID]
			uj := st.ByKey[ordered[j].ID]
			if ui.DayKey != day {
				ui.DailyReqs = 0
				ui.DailyEstUSD = 0
			}
			if uj.DayKey != day {
				uj.DailyReqs = 0
				uj.DailyEstUSD = 0
			}
			if ui.DailyReqs != uj.DailyReqs {
				return ui.DailyReqs < uj.DailyReqs
			}
			return ui.DailyEstUSD < uj.DailyEstUSD
		})
	default: // StrategyStickySession
		ttlSec := int64(cfg.StickyTTLMinutes) * 60
		sid := strings.TrimSpace(sessionID)
		pinnedID := ""
		if sid != "" {
			if pin, ok := st.StickyPins[sid]; ok && pin.ExpiresAt > now.Unix() {
				for _, k := range healthy {
					if k.ID == pin.KeyID {
						pinnedID = k.ID
						break
					}
				}
			}
		}
		if pinnedID == "" && sid != "" {
			h := fnv.New32a()
			_, _ = h.Write([]byte(sid))
			idx := int(h.Sum32()) % len(healthy)
			pinnedID = healthy[idx].ID
			st.StickyPins[sid] = StickyBinding{KeyID: pinnedID, ExpiresAt: now.Unix() + ttlSec}
			dirty = true
		} else if pinnedID != "" && sid != "" {
			st.StickyPins[sid] = StickyBinding{KeyID: pinnedID, ExpiresAt: now.Unix() + ttlSec}
			dirty = true
		}
		for _, k := range healthy {
			if k.ID == pinnedID {
				ordered = append(ordered, k)
			}
		}
		for _, k := range healthy {
			if k.ID != pinnedID {
				ordered = append(ordered, k)
			}
		}
	}

	if dirty {
		_ = s.saveUsageLocked(st)
	}
	return ordered, cfg.LBStrategy, nil
}

// ResetKeyHealth clears stale global cooldowns and last_error while preserving usage totals and detected tier.
func (s *Store) ResetKeyHealth(keyID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.loadUsageLocked()
	u, ok := st.ByKey[keyID]
	if !ok {
		return
	}
	u.Status = "healthy"
	u.CooldownUntil = 0
	u.LastError = ""
	st.ByKey[keyID] = u
	_ = s.saveUsageLocked(st)
}

// RecordSuccess updates usage counters, clears stale cooldowns for the model, and never hardcodes plan tiers.
func (s *Store) RecordSuccess(keyID, section, model, sessionID string, inTok, outTok int64, audioSec float64) float64 {
	return s.RecordSuccessWithEntry(keyID, section, ModelEntry{ID: model}, sessionID, inTok, outTok, audioSec)
}

// RecordSuccessWithEntry updates usage counters using dynamic per-model pricing overrides when present.
func (s *Store) RecordSuccessWithEntry(keyID, section string, entry ModelEntry, sessionID string, inTok, outTok int64, audioSec float64) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	st := s.loadUsageLocked()
	now := s.nowFn()
	day := currentDayKey(now)
	u := st.ByKey[keyID]
	if u.DayKey != day {
		u.DayKey = day
		u.DailyReqs = 0
		u.DailyTokens = 0
		u.DailyImages = 0
		u.DailyMusic = 0
		u.DailyAudioSec = 0
		u.DailyEstUSD = 0
	}
	est := EstimateCostUSDForModel(entry, section, entry.ID, inTok, outTok, audioSec)
	u.DailyReqs++
	u.TotalReqs++
	u.DailyTokens += inTok + outTok
	u.DailyEstUSD += est
	u.TotalEstUSD += est
	switch section {
	case SectionImage:
		u.DailyImages++
		u.TotalImages++
	case SectionMusic:
		u.DailyMusic++
		u.TotalMusic++
	case SectionTTS:
		u.DailyAudioSec += audioSec
		u.TotalAudioSec += audioSec
	}
	u.Status = "healthy"
	u.CooldownUntil = 0
	u.LastError = ""
	u.LastUsedAt = now.Unix()
	normModel := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(entry.ID), "models/"))
	if normModel != "" && u.ModelQuotas != nil {
		delete(u.ModelQuotas, normModel)
	}
	st.ByKey[keyID] = u
	if sid := strings.TrimSpace(sessionID); sid != "" && cfg.LBStrategy == StrategyStickySession {
		st.StickyPins[sid] = StickyBinding{KeyID: keyID, ExpiresAt: now.Unix() + int64(cfg.StickyTTLMinutes)*60}
	}
	_ = s.saveUsageLocked(st)
	return est
}

// RecordFailure records HTTP/transport failure metadata. Per-model 429 limits cool down only
// that (key, model) pair so unrelated enabled models keep working on the same healthy key.
func (s *Store) RecordFailure(keyID, section, model string, statusCode int, rawErr []byte, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.loadUsageLocked()
	now := s.nowFn()
	day := currentDayKey(now)
	u := st.ByKey[keyID]
	if u.DayKey != day {
		u.DayKey = day
		u.DailyReqs = 0
		u.DailyTokens = 0
		u.DailyImages = 0
		u.DailyMusic = 0
		u.DailyAudioSec = 0
		u.DailyEstUSD = 0
	}
	qInfo := ParseGoogleErrorDetails(rawErr)
	if qInfo.QuotaID != "" {
		u.LastQuotaID = qInfo.QuotaID
	}
	if qInfo.QuotaLimit != "" {
		u.LastQuotaLimit = qInfo.QuotaLimit
	}
	if qInfo.IsFreeTierHint {
		u.DetectedTier = "free"
	}
	msg := strings.TrimSpace(errMsg)
	if len(msg) > 260 {
		msg = msg[:260]
	}
	u.LastError = msg
	u.LastUsedAt = now.Unix()
	normModel := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(model), "models/"))

	switch {
	case statusCode == 401 || statusCode == 403:
		u.Status = "invalid_key"
		u.CooldownUntil = now.Unix() + 300
	case statusCode == 429:
		cd := qInfo.RetryDelay
		if cd <= 0 {
			cd = 60 * time.Second
		}
		if cd > 30*time.Minute {
			cd = 30 * time.Minute
		}
		until := now.Unix() + int64(cd.Seconds())
		if qInfo.IsPerModel && normModel != "" {
			if u.ModelQuotas == nil {
				u.ModelQuotas = map[string]ModelQuotaState{}
			}
			u.ModelQuotas[normModel] = ModelQuotaState{
				Status:        "quota_exhausted",
				CooldownUntil: until,
				LastQuotaID:   qInfo.QuotaID,
				LastLimit:     qInfo.QuotaLimit,
				LastError:     msg,
				ObservedAt:    now.Unix(),
			}
			// Keep global key healthy so other models (e.g. TTS when Lyria hits 429) remain usable!
			if u.Status == "" || u.Status == "quota_exhausted" {
				u.Status = "healthy"
				u.CooldownUntil = 0
			}
		} else {
			u.Status = "quota_exhausted"
			u.CooldownUntil = until
		}
	default:
		u.Status = "cooling_down"
		u.CooldownUntil = now.Unix() + 20
	}
	st.ByKey[keyID] = u
	_ = s.saveUsageLocked(st)
}

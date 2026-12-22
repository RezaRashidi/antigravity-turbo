package media

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

// Store manages thread-safe atomic persistence for media_voice.json and media_usage.json.
type Store struct {
	mu      sync.Mutex
	cfgPath string
	usePath string
	nowFn   func() time.Time
}

// NewStore creates a Store backed by configPath and usagePath (defaults under ~/.config/antigravity/).
func NewStore(cfgPath, usePath string) *Store {
	if cfgPath == "" {
		cfgPath = filepath.Join(paths.ConfigDir(), "media_voice.json")
	}
	if usePath == "" {
		usePath = filepath.Join(paths.ConfigDir(), "media_usage.json")
	}
	return &Store{
		cfgPath: cfgPath,
		usePath: usePath,
		nowFn:   time.Now,
	}
}

var (
	defaultStoreOnce sync.Once
	defaultStoreInst *Store
)

// DefaultStore returns the process-wide Store rooted at ~/.config/antigravity/.
func DefaultStore() *Store {
	defaultStoreOnce.Do(func() {
		defaultStoreInst = NewStore("", "")
	})
	return defaultStoreInst
}

// MaskAPIKey returns a safe preview such as "AIza...xy9Z" without exposing the raw secret.
func MaskAPIKey(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "****"
	}
	return s[:4] + "..." + s[len(s)-4:]
}

func newKeyID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "mk_" + hex.EncodeToString(b)
}

func normalizeConfig(cfg Config) Config {
	def := DefaultConfig()
	if cfg.Schema <= 0 {
		cfg.Schema = 1
	}
	switch cfg.LBStrategy {
	case StrategyStickySession, StrategyRoundRobin, StrategyLeastUsed:
	default:
		cfg.LBStrategy = StrategyStickySession
	}
	if cfg.StickyTTLMinutes <= 0 {
		cfg.StickyTTLMinutes = 60
	}
	if cfg.StickyTTLMinutes > 1440 {
		cfg.StickyTTLMinutes = 1440
	}
	if cfg.Keys == nil {
		cfg.Keys = []KeyConfig{}
	}
	for i := range cfg.Keys {
		k := &cfg.Keys[i]
		if strings.TrimSpace(k.ID) == "" {
			k.ID = newKeyID()
		}
		k.Provider = normalizeProvider(k.Provider)
		if k.BaseURL == "" {
			if k.Provider == "openai" {
				k.BaseURL = DefaultOpenAIBaseURL
			} else if k.Provider == "gemini" {
				k.BaseURL = DefaultGeminiBaseURL
			}
		}
		k.BaseURL = strings.TrimRight(strings.TrimSpace(k.BaseURL), "/")
		if k.Provider == "gemini" {
			k.BaseURL = ensureGeminiV1BetaURL(k.BaseURL)
		}
		switch k.TierHint {
		case "free", "paid", "auto":
		default:
			k.TierHint = "auto"
		}
	}
	if cfg.Sections == nil {
		cfg.Sections = def.Sections
	}
	for secID, defSec := range def.Sections {
		cur, ok := cfg.Sections[secID]
		if !ok {
			cfg.Sections[secID] = defSec
			continue
		}
		if len(cur.Models) == 0 {
			cur.Models = defSec.Models
		}
		if strings.TrimSpace(cur.DefaultModel) == "" {
			cur.DefaultModel = defSec.DefaultModel
		}
		if secID == SectionTTS && strings.TrimSpace(cur.DefaultVoice) == "" {
			cur.DefaultVoice = DefaultVoiceName
		}
		cfg.Sections[secID] = cur
	}
	return cfg
}

func normalizeProvider(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "openai", "openai_api_key":
		return "openai"
	case "custom", "custom_media":
		return "custom"
	default:
		return "gemini"
	}
}

func ensureGeminiV1BetaURL(base string) string {
	if base == "" {
		return DefaultGeminiBaseURL
	}
	low := strings.ToLower(base)
	if strings.HasSuffix(low, "/v1") {
		return base[:len(base)-3] + "/v1beta"
	}
	return base
}

func (s *Store) loadConfigLocked() Config {
	raw, err := os.ReadFile(s.cfgPath)
	if err != nil {
		return DefaultConfig()
	}
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil {
		return DefaultConfig()
	}
	return normalizeConfig(cfg)
}

func (s *Store) saveConfigLocked(cfg Config) error {
	cfg = normalizeConfig(cfg)
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal media config: %w", err)
	}
	return safefs.WriteFileAtomic(s.cfgPath, raw, 0o600)
}

func (s *Store) loadUsageLocked() UsageState {
	raw, err := os.ReadFile(s.usePath)
	if err != nil {
		return UsageState{Schema: 1, ByKey: map[string]KeyRuntimeUsage{}, StickyPins: map[string]StickyBinding{}}
	}
	var st UsageState
	if json.Unmarshal(raw, &st) != nil {
		return UsageState{Schema: 1, ByKey: map[string]KeyRuntimeUsage{}, StickyPins: map[string]StickyBinding{}}
	}
	if st.ByKey == nil {
		st.ByKey = map[string]KeyRuntimeUsage{}
	}
	if st.StickyPins == nil {
		st.StickyPins = map[string]StickyBinding{}
	}
	return st
}

func (s *Store) saveUsageLocked(st UsageState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal media usage: %w", err)
	}
	return safefs.WriteFileAtomic(s.usePath, raw, 0o600)
}

// LoadConfig returns a normalized snapshot of the current media config.
func (s *Store) LoadConfig() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadConfigLocked()
}

// UpdateConfig atomically updates non-key settings (LB strategy, sticky TTL, sections, models).
func (s *Store) UpdateConfig(lbStrategy string, stickyTTL int, sections map[string]SectionConfig) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	if lbStrategy != "" {
		cfg.LBStrategy = lbStrategy
	}
	if stickyTTL > 0 {
		cfg.StickyTTLMinutes = stickyTTL
	}
	if sections != nil {
		for secID, sc := range sections {
			if secID != SectionTTS && secID != SectionMusic && secID != SectionImage {
				continue
			}
			cfg.Sections[secID] = sc
		}
	}
	cfg = normalizeConfig(cfg)
	if err := s.saveConfigLocked(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// UpsertKey adds a new key (if ID empty) or updates an existing key without overwriting api_key when blank.
func (s *Store) UpsertKey(in KeyConfig) (SanitizedKeyView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	in.Provider = normalizeProvider(in.Provider)
	in.APIKey = strings.TrimSpace(in.APIKey)
	in.Label = strings.TrimSpace(in.Label)
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if in.Provider == "gemini" {
		in.BaseURL = ensureGeminiV1BetaURL(in.BaseURL)
	}

	idx := -1
	if in.ID != "" {
		for i := range cfg.Keys {
			if cfg.Keys[i].ID == in.ID {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		if in.APIKey == "" {
			return SanitizedKeyView{}, fmt.Errorf("api_key is required for a new key")
		}
		if in.ID == "" {
			in.ID = newKeyID()
		}
		if in.Label == "" {
			in.Label = fmt.Sprintf("%s Key %d", strings.Title(in.Provider), len(cfg.Keys)+1)
		}
		cfg.Keys = append(cfg.Keys, in)
		idx = len(cfg.Keys) - 1
	} else {
		cur := &cfg.Keys[idx]
		if in.Label != "" {
			cur.Label = in.Label
		}
		cur.Provider = in.Provider
		if in.APIKey != "" {
			cur.APIKey = in.APIKey
		}
		if in.BaseURL != "" {
			cur.BaseURL = in.BaseURL
		}
		cur.Enabled = in.Enabled
		if in.TierHint != "" {
			cur.TierHint = in.TierHint
		}
		cur.ManualBudgetUSD = in.ManualBudgetUSD
		cur.DailyReqLimit = in.DailyReqLimit
	}
	if err := s.saveConfigLocked(cfg); err != nil {
		return SanitizedKeyView{}, err
	}
	st := s.loadUsageLocked()
	return s.sanitizeKeyLocked(cfg.Keys[idx], st, s.nowFn()), nil
}

// DeleteKey removes a key by ID and cleans up its usage/sticky pins.
func (s *Store) DeleteKey(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	next := make([]KeyConfig, 0, len(cfg.Keys))
	removed := false
	for _, k := range cfg.Keys {
		if k.ID == id {
			removed = true
			continue
		}
		next = append(next, k)
	}
	if !removed {
		return false, nil
	}
	cfg.Keys = next
	if err := s.saveConfigLocked(cfg); err != nil {
		return false, err
	}
	st := s.loadUsageLocked()
	delete(st.ByKey, id)
	for sid, pin := range st.StickyPins {
		if pin.KeyID == id {
			delete(st.StickyPins, sid)
		}
	}
	_ = s.saveUsageLocked(st)
	return true, nil
}

// ListSanitizedKeys returns all keys with masked secrets, cooldown countdowns, and usage stats.
func (s *Store) ListSanitizedKeys() []SanitizedKeyView {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	st := s.loadUsageLocked()
	now := s.nowFn()
	out := make([]SanitizedKeyView, 0, len(cfg.Keys))
	for _, k := range cfg.Keys {
		out = append(out, s.sanitizeKeyLocked(k, st, now))
	}
	return out
}

func (s *Store) sanitizeKeyLocked(k KeyConfig, st UsageState, now time.Time) SanitizedKeyView {
	u := st.ByKey[k.ID]
	if u.DayKey != currentDayKey(now) {
		u.DayKey = currentDayKey(now)
		u.DailyReqs = 0
		u.DailyTokens = 0
		u.DailyImages = 0
		u.DailyMusic = 0
		u.DailyAudioSec = 0
		u.DailyEstUSD = 0
	}
	// Auto-migrate legacy records created before per-model cooldowns:
	// a PerModel 429 quota must never keep the entire key globally blocked.
	lowQuota := strings.ToLower(u.LastQuotaID)
	if u.Status == "quota_exhausted" && (strings.Contains(lowQuota, "permodel") || strings.Contains(lowQuota, "per_model")) {
		u.Status = "healthy"
		u.CooldownUntil = 0
		u.LastError = ""
	}
	var coolSec int64
	if u.CooldownUntil > now.Unix() {
		coolSec = u.CooldownUntil - now.Unix()
		if u.Status == "" || u.Status == "healthy" {
			u.Status = "cooling_down"
		}
	} else if u.Status == "cooling_down" {
		u.Status = "healthy"
	}
	if isBudgetExceeded(k, u) {
		u.Status = "budget_reached"
	}
	if u.Status == "" || (u.Status == "quota_exhausted" && u.CooldownUntil <= now.Unix()) {
		u.Status = "healthy"
	}
	// Prune expired per-model cooldowns from view.
	if len(u.ModelQuotas) > 0 {
		activeMQ := map[string]ModelQuotaState{}
		for mid, mq := range u.ModelQuotas {
			if mq.CooldownUntil > now.Unix() {
				activeMQ[mid] = mq
			}
		}
		u.ModelQuotas = activeMQ
	}
	effTier := "unknown"
	switch {
	case k.TierHint == "free" || k.TierHint == "paid":
		effTier = k.TierHint
	case u.DetectedTier != "":
		effTier = u.DetectedTier
	}
	return SanitizedKeyView{
		ID:              k.ID,
		Label:           k.Label,
		Provider:        k.Provider,
		KeyMasked:       MaskAPIKey(k.APIKey),
		BaseURL:         k.BaseURL,
		Enabled:         k.Enabled,
		TierHint:        k.TierHint,
		EffectiveTier:   effTier,
		ManualBudgetUSD: k.ManualBudgetUSD,
		DailyReqLimit:   k.DailyReqLimit,
		ImportedFrom:    k.ImportedFrom,
		CooldownSec:     coolSec,
		Usage:           u,
	}
}

// ImportKeys deduplicates and appends imported keys one time (no live link back to source patch).
func (s *Store) ImportKeys(items []KeyConfig) (added int, skipped int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	existing := map[string]bool{}
	for _, k := range cfg.Keys {
		existing[k.Provider+":"+strings.TrimSpace(k.APIKey)] = true
	}
	for _, it := range items {
		it.APIKey = strings.TrimSpace(it.APIKey)
		it.Provider = normalizeProvider(it.Provider)
		if it.APIKey == "" {
			skipped++
			continue
		}
		sig := it.Provider + ":" + it.APIKey
		if existing[sig] {
			skipped++
			continue
		}
		it.ID = newKeyID()
		it.Enabled = true
		if it.TierHint == "" {
			it.TierHint = "auto"
		}
		if it.ImportedFrom == "" {
			it.ImportedFrom = "gemini_key"
		}
		if it.Label == "" {
			it.Label = fmt.Sprintf("Imported %s Key %d", strings.Title(it.Provider), len(cfg.Keys)+1)
		}
		cfg.Keys = append(cfg.Keys, it)
		existing[sig] = true
		added++
	}
	if added > 0 {
		if err = s.saveConfigLocked(cfg); err != nil {
			return 0, skipped, err
		}
	}
	return added, skipped, nil
}

// MergeDiscoveredModels adds newly discovered models (with live metadata) into their sections without removing user toggles.
func (s *Store) MergeDiscoveredModels(provider string, modelIDs []string) (int, Config, error) {
	metas := make([]DiscoveredModelMeta, 0, len(modelIDs))
	for _, id := range modelIDs {
		metas = append(metas, DiscoveredModelMeta{ID: id})
	}
	return s.MergeDiscoveredModelMetas(provider, metas)
}

// MergeDiscoveredModelMetas merges live discovered models including DisplayName/Description notes.
func (s *Store) MergeDiscoveredModelMetas(provider string, items []DiscoveredModelMeta) (int, Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	prov := normalizeProvider(provider)
	added := 0
	updated := false
	for _, item := range items {
		id := strings.TrimPrefix(strings.TrimSpace(item.ID), "models/")
		secID := ClassifyDiscoveredModel(id)
		if secID == "" {
			continue
		}
		sec := cfg.Sections[secID]
		foundIdx := -1
		for i, m := range sec.Models {
			if strings.EqualFold(m.ID, id) {
				foundIdx = i
				break
			}
		}
		note := strings.TrimSpace(item.Description)
		if len(note) > 120 {
			note = note[:120]
		}
		lbl := strings.TrimSpace(item.DisplayName)
		if lbl == "" {
			lbl = id
		}
		if foundIdx < 0 {
			sec.Models = append(sec.Models, ModelEntry{
				ID:       id,
				Label:    lbl,
				Provider: prov,
				Enabled:  true,
				Legacy:   strings.Contains(strings.ToLower(id), "preview") || strings.Contains(strings.ToLower(id), "2.5"),
				Notes:    note,
			})
			cfg.Sections[secID] = sec
			added++
		} else if sec.Models[foundIdx].Label == sec.Models[foundIdx].ID && lbl != id {
			sec.Models[foundIdx].Label = lbl
			cfg.Sections[secID] = sec
			updated = true
		}
	}
	if added > 0 || updated {
		if err := s.saveConfigLocked(cfg); err != nil {
			return 0, Config{}, err
		}
	}
	return added, cfg, nil
}

// ResolveEnabledModel validates section & model toggles (fail-closed) and returns the selected ModelEntry.
func (s *Store) ResolveEnabledModel(section, requestedModel string) (SectionConfig, ModelEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	sec, ok := cfg.Sections[section]
	if !ok {
		return SectionConfig{}, ModelEntry{}, fmt.Errorf("unknown media section: %s", section)
	}
	if !sec.Enabled {
		return sec, ModelEntry{}, fmt.Errorf("section_disabled: %s is disabled in Media & Voice settings", section)
	}
	target := strings.TrimPrefix(strings.TrimSpace(requestedModel), "models/")
	if target == "" {
		target = strings.TrimSpace(sec.DefaultModel)
	}
	for _, m := range sec.Models {
		if strings.EqualFold(m.ID, target) {
			if !m.Enabled {
				return sec, ModelEntry{}, fmt.Errorf("model_disabled: %s is disabled in Media & Voice settings", m.ID)
			}
			return sec, m, nil
		}
	}
	// Fail-closed: only configured enabled models are callable.
	return sec, ModelEntry{}, fmt.Errorf("model_disabled: %s is not enabled in %s section", target, section)
}

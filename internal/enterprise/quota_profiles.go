package enterprise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// QuotaProfile defines a reusable quota template assigned to users (limits in raw tokens; UI edits in Millions).
type QuotaProfile struct {
	ID                   string                       `json:"id"`
	Name                 string                       `json:"name"`
	Description          string                       `json:"description"`
	IsDefault            bool                         `json:"is_default"`
	Limit5hTokens        int64                        `json:"limit_5h_tokens"`
	LimitWeeklyTokens    int64                        `json:"limit_weekly_tokens"`
	MaxConcurrentStreams int                          `json:"max_concurrent_streams"`
	MaxOutputTokensCap   int                          `json:"max_output_tokens_cap"`
	CountingMode         string                       `json:"counting_mode"` // "direct" or "weighted"
	FamilyPools          map[string]ProviderQuotaPool `json:"family_pools"`
	GroupRules           map[string]ModelGroupRule    `json:"group_rules"`
	AllowedModels        []string                     `json:"allowed_models"`
	ModelQuotas          map[string]ModelQuotaRule    `json:"model_quotas"`
	CreatedAt            time.Time                    `json:"created_at"`
	UpdatedAt            time.Time                    `json:"updated_at"`
}

// QuotaProfileInput carries validated parameters for creating or updating a QuotaProfile.
type QuotaProfileInput struct {
	Name                 string                       `json:"name"`
	Description          string                       `json:"description"`
	IsDefault            bool                         `json:"is_default"`
	Limit5hTokens        int64                        `json:"limit_5h_tokens"`
	LimitWeeklyTokens    int64                        `json:"limit_weekly_tokens"`
	MaxConcurrentStreams int                          `json:"max_concurrent_streams"`
	MaxOutputTokensCap   int                          `json:"max_output_tokens_cap"`
	CountingMode         string                       `json:"counting_mode"`
	FamilyPools          map[string]ProviderQuotaPool `json:"family_pools"`
	GroupRules           map[string]ModelGroupRule    `json:"group_rules"`
	AllowedModels        []string                     `json:"allowed_models"`
	ModelQuotas          map[string]ModelQuotaRule    `json:"model_quotas"`
}

func sanitizeQuotaProfileInput(in QuotaProfileInput) (QuotaProfileInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 80 {
		return in, fmt.Errorf("%w: profile name must be 1..80 characters", ErrInvalidInput)
	}
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Description) > 256 {
		in.Description = in.Description[:256]
	}
	if in.Limit5hTokens < 0 || in.LimitWeeklyTokens < 0 {
		return in, fmt.Errorf("%w: token limits cannot be negative", ErrInvalidInput)
	}
	if in.MaxConcurrentStreams <= 0 {
		in.MaxConcurrentStreams = 2
	}
	if in.MaxOutputTokensCap <= 0 {
		in.MaxOutputTokensCap = 16384
	}
	in.CountingMode = "cache90"
	in.FamilyPools = NormalizeFamilyPools(in.FamilyPools, in.Limit5hTokens, in.LimitWeeklyTokens)
	if gp, ok := in.FamilyPools["gemini"]; ok {
		in.Limit5hTokens = gp.Limit5hTokens
		in.LimitWeeklyTokens = gp.LimitWeeklyTokens
	}
	if in.GroupRules == nil {
		in.GroupRules = map[string]ModelGroupRule{}
	}
	for k, r := range in.GroupRules {
		if r.Multiplier <= 0 {
			r.Multiplier = 1.0
			in.GroupRules[k] = r
		}
	}
	cleanModels := make([]string, 0, len(in.AllowedModels))
	seen := map[string]bool{}
	for _, m := range in.AllowedModels {
		id := strings.TrimSpace(m)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		cleanModels = append(cleanModels, id)
	}
	in.AllowedModels = cleanModels
	if in.ModelQuotas == nil {
		in.ModelQuotas = map[string]ModelQuotaRule{}
	}
	for k, r := range in.ModelQuotas {
		if r.Limit5hTokens < 0 || r.LimitWeeklyTokens < 0 {
			return in, fmt.Errorf("%w: negative per-model limit for %s", ErrInvalidInput, k)
		}
	}
	return in, nil
}

func scanQuotaProfile(row interface{ Scan(dest ...any) error }) (*QuotaProfile, error) {
	var p QuotaProfile
	var isDef int
	var cm, fpJ, grJ, modsJ, mqJ, crS, upS string
	err := row.Scan(
		&p.ID, &p.Name, &p.Description, &isDef,
		&p.Limit5hTokens, &p.LimitWeeklyTokens, &p.MaxConcurrentStreams, &p.MaxOutputTokensCap,
		&cm, &fpJ, &grJ, &modsJ, &mqJ, &crS, &upS,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.IsDefault = isDef != 0
	if cm == "" || cm == "direct" || cm == "weighted" {
		cm = "cache90"
	}
	p.CountingMode = cm
	_ = json.Unmarshal([]byte(fpJ), &p.FamilyPools)
	_ = json.Unmarshal([]byte(grJ), &p.GroupRules)
	_ = json.Unmarshal([]byte(modsJ), &p.AllowedModels)
	_ = json.Unmarshal([]byte(mqJ), &p.ModelQuotas)
	p.FamilyPools = NormalizeFamilyPools(p.FamilyPools, p.Limit5hTokens, p.LimitWeeklyTokens)
	if p.GroupRules == nil {
		p.GroupRules = map[string]ModelGroupRule{}
	}
	if p.AllowedModels == nil {
		p.AllowedModels = []string{}
	}
	if p.ModelQuotas == nil {
		p.ModelQuotas = map[string]ModelQuotaRule{}
	}
	p.CreatedAt, _ = time.Parse(time.RFC3339, crS)
	p.UpdatedAt, _ = time.Parse(time.RFC3339, upS)
	return &p, nil
}

const quotaProfileSelectCols = `
	id, name, description, is_default, limit_5h_tokens, limit_weekly_tokens,
	max_concurrent_streams, max_output_tokens_cap, counting_mode, family_pools_json, group_rules_json,
	allowed_models_json, model_quotas_json, created_at, updated_at
`

// EnsureDefaultQuotaProfile seeds a Standard profile if none exists yet.
func (s *Store) EnsureDefaultQuotaProfile(ctx context.Context, base BaselinePolicy) error {
	var cnt int
	if err := s.readerDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM enterprise_quota_profiles`).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return nil
	}
	mods := base.DefaultAllowedModels
	if len(mods) == 0 {
		mods = []string{"*"}
	}
	_, err := s.CreateQuotaProfile(ctx, QuotaProfileInput{
		Name:                 "Standard",
		Description:          "Default team quota profile",
		IsDefault:            true,
		Limit5hTokens:        base.Global5hTokens,
		LimitWeeklyTokens:    base.GlobalWeeklyTokens,
		MaxConcurrentStreams: max(base.DefaultMaxConcurrent, 2),
		MaxOutputTokensCap:   max(base.MaxOutputTokensCap, 16384),
		AllowedModels:        mods,
		ModelQuotas:          base.DefaultModelQuotas,
	})
	return err
}

// ListQuotaProfiles lists all quota profiles with the default profile first.
func (s *Store) ListQuotaProfiles(ctx context.Context) ([]*QuotaProfile, error) {
	rows, err := s.readerDB.QueryContext(ctx, `SELECT `+quotaProfileSelectCols+` FROM enterprise_quota_profiles ORDER BY is_default DESC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*QuotaProfile, 0, 8)
	for rows.Next() {
		p, err := scanQuotaProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// InvalidateProfileCache drops the in-memory quota profile cache after any write.
func (s *Store) InvalidateProfileCache() {
	s.profileCache.Store(nil)
}

// GetQuotaProfileByID fetches one quota profile by ID from the atomic in-memory cache (0 SQLite reads on hot path).
func (s *Store) GetQuotaProfileByID(ctx context.Context, id string) (*QuotaProfile, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrNotFound
	}
	if mPtr := s.profileCache.Load(); mPtr != nil {
		if p, ok := (*mPtr)[id]; ok && p != nil {
			cp := *p
			return &cp, nil
		}
		return nil, ErrNotFound
	}
	list, err := s.ListQuotaProfiles(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[string]*QuotaProfile, len(list))
	for _, p := range list {
		if p != nil {
			m[p.ID] = p
		}
	}
	s.profileCache.Store(&m)
	if p, ok := m[id]; ok && p != nil {
		cp := *p
		return &cp, nil
	}
	return nil, ErrNotFound
}

// CreateQuotaProfile inserts a new named quota profile.
func (s *Store) CreateQuotaProfile(ctx context.Context, in QuotaProfileInput) (*QuotaProfile, error) {
	in, err := sanitizeQuotaProfileInput(in)
	if err != nil {
		return nil, err
	}
	idHex, err := GenerateRandomHex(8)
	if err != nil {
		return nil, err
	}
	id := "prf_" + idHex
	now := time.Now().UTC()
	fpB, _ := json.Marshal(in.FamilyPools)
	grB, _ := json.Marshal(in.GroupRules)
	modsB, _ := json.Marshal(in.AllowedModels)
	mqB, _ := json.Marshal(in.ModelQuotas)
	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if in.IsDefault {
		_, _ = tx.ExecContext(ctx, `UPDATE enterprise_quota_profiles SET is_default = 0`)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO enterprise_quota_profiles (
			id, name, description, is_default, limit_5h_tokens, limit_weekly_tokens,
			max_concurrent_streams, max_output_tokens_cap, counting_mode, family_pools_json, group_rules_json,
			allowed_models_json, model_quotas_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, in.Name, in.Description, boolToInt(in.IsDefault), in.Limit5hTokens, in.LimitWeeklyTokens,
		in.MaxConcurrentStreams, in.MaxOutputTokensCap, in.CountingMode, string(fpB), string(grB),
		string(modsB), string(mqB), now.Format(time.RFC3339), now.Format(time.RFC3339))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("%w: profile %q already exists", ErrConflict, in.Name)
		}
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.InvalidateProfileCache()
	return s.GetQuotaProfileByID(ctx, id)
}

// UpdateQuotaProfile updates an existing quota profile in place.
func (s *Store) UpdateQuotaProfile(ctx context.Context, id string, in QuotaProfileInput) (*QuotaProfile, error) {
	in, err := sanitizeQuotaProfileInput(in)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	fpB, _ := json.Marshal(in.FamilyPools)
	grB, _ := json.Marshal(in.GroupRules)
	modsB, _ := json.Marshal(in.AllowedModels)
	mqB, _ := json.Marshal(in.ModelQuotas)
	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if in.IsDefault {
		_, _ = tx.ExecContext(ctx, `UPDATE enterprise_quota_profiles SET is_default = 0 WHERE id != ?`, id)
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE enterprise_quota_profiles SET
			name = ?, description = ?, is_default = ?, limit_5h_tokens = ?, limit_weekly_tokens = ?,
			max_concurrent_streams = ?, max_output_tokens_cap = ?, counting_mode = ?, family_pools_json = ?,
			group_rules_json = ?, allowed_models_json = ?, model_quotas_json = ?, updated_at = ?
		WHERE id = ?
	`, in.Name, in.Description, boolToInt(in.IsDefault), in.Limit5hTokens, in.LimitWeeklyTokens,
		in.MaxConcurrentStreams, in.MaxOutputTokensCap, in.CountingMode, string(fpB), string(grB),
		string(modsB), string(mqB), now.Format(time.RFC3339), id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.InvalidateProfileCache()
	return s.GetQuotaProfileByID(ctx, id)
}

// DeleteQuotaProfile removes a quota profile and detaches users pointing to it.
func (s *Store) DeleteQuotaProfile(ctx context.Context, id string) error {
	var cnt int
	if err := s.readerDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM enterprise_quota_profiles`).Scan(&cnt); err == nil && cnt <= 1 {
		return fmt.Errorf("%w: cannot delete the last remaining quota profile", ErrInvalidInput)
	}
	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, _ = tx.ExecContext(ctx, `UPDATE enterprise_users SET quota_profile_id = '' WHERE quota_profile_id = ?`, id)
	res, err := tx.ExecContext(ctx, `DELETE FROM enterprise_quota_profiles WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.InvalidateProfileCache()
	return nil
}

// GetDefaultQuotaProfile fetches the default (is_default=1) quota profile from the atomic cache.
func (s *Store) GetDefaultQuotaProfile(ctx context.Context) (*QuotaProfile, error) {
	mPtr := s.profileCache.Load()
	if mPtr == nil {
		list, err := s.ListQuotaProfiles(ctx)
		if err != nil {
			return nil, err
		}
		m := make(map[string]*QuotaProfile, len(list))
		for _, p := range list {
			if p != nil {
				m[p.ID] = p
			}
		}
		s.profileCache.Store(&m)
		mPtr = &m
	}
	for _, p := range *mPtr {
		if p != nil && p.IsDefault {
			cp := *p
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

// EffectiveConfigForUser overlays the user's assigned QuotaProfile (or default profile when unassigned) onto cfg.Baseline.
func (h *Hub) EffectiveConfigForUser(ctx context.Context, cfg Config, user *User) Config {
	if user == nil {
		return cfg
	}
	var p *QuotaProfile
	var err error
	if pid := strings.TrimSpace(user.QuotaProfileID); pid != "" {
		p, err = h.store.GetQuotaProfileByID(ctx, pid)
	} else {
		p, err = h.store.GetDefaultQuotaProfile(ctx)
	}
	if err != nil || p == nil {
		return cfg
	}
	out := cfg
	out.Baseline.Global5hTokens = p.Limit5hTokens
	out.Baseline.GlobalWeeklyTokens = p.LimitWeeklyTokens
	out.Baseline.CountingMode = p.CountingMode
	out.Baseline.FamilyPools = NormalizeFamilyPools(p.FamilyPools, p.Limit5hTokens, p.LimitWeeklyTokens)
	out.Baseline.DefaultMaxConcurrent = p.MaxConcurrentStreams
	out.Baseline.MaxOutputTokensCap = p.MaxOutputTokensCap
	out.Baseline.ModelPolicyMode = "allowlist"
	out.Baseline.DefaultAllowedModels = slices.Clone(p.AllowedModels)
	mq := make(map[string]ModelQuotaRule, len(p.ModelQuotas))
	for k, v := range p.ModelQuotas {
		mq[k] = v
	}
	out.Baseline.DefaultModelQuotas = mq
	return out
}

func (h *Hub) syncDefaultProfileToBaseline(ctx context.Context, p *QuotaProfile) {
	if p == nil || !p.IsDefault {
		return
	}
	cfg := h.GetConfig()
	cfg.Baseline.Global5hTokens = p.Limit5hTokens
	cfg.Baseline.GlobalWeeklyTokens = p.LimitWeeklyTokens
	cfg.Baseline.CountingMode = p.CountingMode
	cfg.Baseline.FamilyPools = NormalizeFamilyPools(p.FamilyPools, p.Limit5hTokens, p.LimitWeeklyTokens)
	cfg.Baseline.DefaultMaxConcurrent = p.MaxConcurrentStreams
	cfg.Baseline.MaxOutputTokensCap = p.MaxOutputTokensCap
	cfg.Baseline.ModelPolicyMode = "allowlist"
	cfg.Baseline.DefaultAllowedModels = slices.Clone(p.AllowedModels)
	cfg.Baseline.DefaultModelQuotas = p.ModelQuotas
	_ = h.SaveConfig(ctx, cfg)
}

func (h *Hub) applyGroupRulesIfPresent(ctx context.Context, cfg Config, in *QuotaProfileInput) {
	if len(in.GroupRules) == 0 {
		return
	}
	var poolModels []UpstreamModelMeta
	if h.upstream != nil {
		poolModels, _ = h.modelCache.Get(ctx, h.upstream, cfg.UpstreamAccounts)
	}
	if len(poolModels) == 0 {
		for _, id := range DefaultBaselinePolicy().DefaultAllowedModels {
			poolModels = append(poolModels, UpstreamModelMeta{ID: id, DisplayName: id, Family: InferModelFamily(id)})
		}
	}
	groups := GroupUpstreamModels(poolModels)
	pools := NormalizeFamilyPools(in.FamilyPools, in.Limit5hTokens, in.LimitWeeklyTokens)
	allowed, mq := ExpandGroupRulesToModels(groups, pools, in.GroupRules, in.AllowedModels)
	in.AllowedModels = allowed
	in.ModelQuotas = mq
	in.FamilyPools = pools
}

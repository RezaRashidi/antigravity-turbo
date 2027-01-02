// Package enterprise implements the standalone, Internet-hardened Antigravity Enterprise Hub
// for sharing pooled upstream Google Ultra accounts across multiple users with strict token-based
// quotas, per-model ACLs, TOTP 2FA, and zero-buffering CloudCode SSE proxying.
package enterprise

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
)

// Sentinel errors returned by Enterprise Hub services.
var (
	ErrUnauthorized     = errors.New("unauthorized")
	ErrForbidden        = errors.New("forbidden")
	ErrModelNotAllowed  = errors.New("model_not_allowed")
	ErrQuotaExhausted   = errors.New("quota_exhausted")
	ErrTooManyStreams   = errors.New("too_many_concurrent_streams")
	ErrUserSuspended    = errors.New("user_suspended")
	ErrNotFound         = errors.New("not_found")
	ErrConflict         = errors.New("conflict")
	ErrInvalidInput     = errors.New("invalid_input")
	ErrTOTPRequired     = errors.New("totp_required")
	ErrStepUpRequired   = errors.New("step_up_reauth_required")
	ErrReserveBlocked   = errors.New("emergency_reserve_mode")
	ErrInvalidToken     = errors.New("invalid_token")
	ErrTokenLimitHit    = errors.New("max_active_tokens_reached")
	ErrDuplicateJSONKey = errors.New("duplicate_json_key")
	ErrInviteExpired    = errors.New("invite_expired")
	ErrInviteUsed       = errors.New("invite_already_used")
	ErrInviteRevoked    = errors.New("invite_revoked")
	ErrSubnetLimitHit   = errors.New("token_subnet_limit_exceeded")
)

const (
	// TokenPrefix identifies Enterprise Hub client bearer tokens.
	TokenPrefix = "agy_ent_"
	// InvitePrefix identifies single-use 24h Enterprise Hub invite codes.
	InvitePrefix = "agy_inv_"
	// DefaultInviteTTL is the fixed 24-hour expiration window for invite links.
	DefaultInviteTTL = 24 * time.Hour
	// TokenScopeClientAPI restricts bearer tokens strictly to CloudCode proxy and self-quota reads.
	TokenScopeClientAPI = "client_api"

	// DefaultBindIP defaults to loopback so TLS is terminated by Nginx/Caddy unless native TLS is configured.
	DefaultBindIP = "127.0.0.1"
	// DefaultPort is the default Enterprise Hub listener port.
	DefaultPort = 42000

	// Window5h is the rolling 5-hour quota window.
	Window5h = "5h"
	// WindowWeekly is the rolling 7-day quota window.
	WindowWeekly = "weekly"
)

var reValidUsername = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

// SecretBytes wraps sensitive byte slices so fmt/json serialization never leaks raw secrets.
type SecretBytes []byte

// String always returns a redacted placeholder for non-empty secrets.
func (s SecretBytes) String() string {
	if len(s) == 0 {
		return ""
	}
	return "[REDACTED]"
}

// GoString prevents %#v formatting from exposing raw secret bytes.
func (s SecretBytes) GoString() string { return s.String() }

// MarshalJSON redacts non-empty secrets during JSON serialization.
func (s SecretBytes) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

// Clear zeroes the underlying slice in place.
func (s SecretBytes) Clear() {
	clear(s)
}

// ValidateUsername checks that a username matches the strict ASCII allowlist.
func ValidateUsername(raw string) (string, error) {
	u := strings.ToLower(strings.TrimSpace(raw))
	if !reValidUsername.MatchString(u) {
		return "", fmt.Errorf("%w: username must be 3-32 lowercase chars [a-z0-9._-]", ErrInvalidInput)
	}
	return u, nil
}

// ModelQuotaRule defines token limits and weighting multiplier for a single model ID.
type ModelQuotaRule struct {
	Limit5hTokens     int64   `json:"limit_5h_tokens"`
	LimitWeeklyTokens int64   `json:"limit_weekly_tokens"`
	Multiplier        float64 `json:"multiplier,omitempty"`
}

// BaselinePolicy defines default token quotas, weights, and model ACLs for enterprise users.
type BaselinePolicy struct {
	Global5hTokens           int64                        `json:"global_5h_tokens"`
	GlobalWeeklyTokens       int64                        `json:"global_weekly_tokens"`
	CacheWeight              float64                      `json:"cache_weight"`
	OutputWeight             float64                      `json:"output_weight"`
	CountingMode             string                       `json:"counting_mode,omitempty"` // "direct" or "weighted"
	FamilyPools              map[string]ProviderQuotaPool `json:"family_pools,omitempty"`
	DefaultMaxConcurrent     int                          `json:"default_max_concurrent_streams"`
	MaxOutputTokensCap       int                          `json:"max_output_tokens_cap"`
	MaxInputTokensPerRequest int64                        `json:"max_input_tokens_per_request"`
	ModelPolicyMode          string                       `json:"model_policy_mode"` // "allowlist" or "denylist"
	DefaultAllowedModels     []string                     `json:"default_allowed_models"`
	DefaultModelQuotas       map[string]ModelQuotaRule    `json:"default_model_quotas"`
	DefaultTokenTTLDays      int                          `json:"default_token_ttl_days"`
	DefaultMaxActiveTokens   int                          `json:"default_max_active_tokens"`
	RequireUser2FA           bool                         `json:"require_user_2fa"`
}

// DefaultBaselinePolicy returns calibrated token-based defaults aligned with Antigravity quotas.
func DefaultBaselinePolicy() BaselinePolicy {
	return BaselinePolicy{
		Global5hTokens:           15_000_000,
		GlobalWeeklyTokens:       100_000_000,
		CacheWeight:              0.1,
		OutputWeight:             5.0,
		DefaultMaxConcurrent:     2,
		MaxOutputTokensCap:       65536,
		MaxInputTokensPerRequest: 1_500_000,
		ModelPolicyMode:          "allowlist",
		DefaultAllowedModels: []string{
			"gemini-4-hydrogen-high",
			"gemini-4-hydrogen-medium",
			"gemini-4-hydrogen-low",
			"gemini-helium-high",
			"gemini-helium-medium",
			"gemini-helium-low",
			"gemini-3.5-flash-lite",
			"gemini-3-flash",
		},
		DefaultModelQuotas:     map[string]ModelQuotaRule{},
		DefaultTokenTTLDays:    90,
		DefaultMaxActiveTokens: 5,
	}
}

// FamilyBoostPolicy configures surplus boost and emergency reserve for one model family.
type FamilyBoostPolicy struct {
	Mode               string  `json:"mode"`     // "off", "manual", "auto"
	Strategy           string  `json:"strategy"` // "demand_first", "proportional", "equal"
	ReservePct         float64 `json:"reserve_pct"`
	TriggerHours       float64 `json:"trigger_hours"`
	MinSurplusPct      float64 `json:"min_surplus_pct"`
	MaxBoostMultiplier float64 `json:"max_boost_multiplier"`
	MaxSharePct        float64 `json:"max_share_pct"`
	Lift5hCap          bool    `json:"lift_5h_cap"`
}

// BoostPolicy holds per-family boost and reserve configuration.
type BoostPolicy struct {
	Gemini FamilyBoostPolicy `json:"gemini"`
	Claude FamilyBoostPolicy `json:"claude"`
}

// DefaultBoostPolicy returns safe manual-mode defaults with 5% emergency reserve.
func DefaultBoostPolicy() BoostPolicy {
	def := FamilyBoostPolicy{
		Mode:               "manual",
		Strategy:           "demand_first",
		ReservePct:         5.0,
		TriggerHours:       24.0,
		MinSurplusPct:      10.0,
		MaxBoostMultiplier: 2.5,
		MaxSharePct:        35.0,
		Lift5hCap:          true,
	}
	return BoostPolicy{Gemini: def, Claude: def}
}

// Config holds server-level Enterprise Hub configuration persisted in enterprise_config.
type Config struct {
	Enabled               bool                  `json:"enabled"`
	OrgName               string                `json:"org_name"`
	BindIP                string                `json:"bind_ip"`
	Port                  int                   `json:"port"`
	AdminBindIP           string                `json:"admin_bind_ip,omitempty"`
	AdminPort             int                   `json:"admin_port,omitempty"`
	PublicURL             string                `json:"public_url"`
	TLSCertFile           string                `json:"tls_cert_file,omitempty"`
	TLSKeyFile            string                `json:"tls_key_file,omitempty"`
	AllowInsecureHTTPLAN  bool                  `json:"allow_insecure_http_lan,omitempty"`
	TrustedProxyCIDRs     []string              `json:"trusted_proxy_cidrs"`
	AdminAllowedCIDRs     []string              `json:"admin_allowed_cidrs"`
	AdminUsername         string                `json:"admin_username"`
	AdminPassHash         string                `json:"-"`
	AdminTOTPSecretEnc    string                `json:"-"`
	AdminTOTPEnabled      bool                  `json:"admin_totp_enabled"`
	AdminLastTOTPStep     int64                 `json:"-"`
	AdminRecoveryHashes   []string              `json:"-"`
	AdminMustSetup2FA     bool                  `json:"admin_must_setup_2fa"`
	UpstreamMode          string                `json:"upstream_mode"` // "pinned", "pool_failover", "pool_distribute"
	UpstreamAccounts      []string              `json:"upstream_accounts"`
	ProxyMode             string                `json:"proxy_mode,omitempty"` // "direct", "dns", "hosts", "socks5", "http"
	ProxyHost             string                `json:"proxy_host,omitempty"`
	ProxyPort             int                   `json:"proxy_port,omitempty"`
	ProxyUsername         string                `json:"proxy_username,omitempty"`
	ProxyHasPassword      bool                  `json:"proxy_has_password,omitempty"`
	DNSServers            []string              `json:"dns_servers,omitempty"`
	DNSBootstrap          string                `json:"dns_bootstrap,omitempty"`
	DNSPreferIPv4         *bool                 `json:"dns_prefer_ipv4,omitempty"`
	HostIP                string                `json:"host_ip,omitempty"`
	HostRules             []string              `json:"host_rules,omitempty"`
	ResilientNetwork      bool                  `json:"resilient_network,omitempty"`
	NetworkTuning         *egress.NetworkTuning `json:"network_tuning,omitempty"`
	LogLevel              string                `json:"log_level,omitempty"`
	GlobalMaxStreams      int                   `json:"global_max_concurrent_streams"`
	MaxStreamsPerUpstream int                   `json:"max_streams_per_upstream,omitempty"`
	UpstreamUserAgent     string                `json:"upstream_user_agent,omitempty"`
	LearnedClientUA       string                `json:"learned_client_ua,omitempty"`
	MaxRequestBodyMB      int                   `json:"max_request_body_mb"`
	MaxStreamDurationSec  int                   `json:"max_stream_duration_sec"`
	LedgerRetentionDays   int                   `json:"ledger_retention_days"`
	AdminSessionIdleHours int                   `json:"admin_session_idle_hours"`
	AdminSessionMaxDays   int                   `json:"admin_session_max_days"`
	WeeklyResetMode       string                `json:"weekly_reset_mode"` // "auto", "sync_upstream", "primary_anchor", "account_affinity", "rolling_7d"
	Sync5hWithUpstream    bool                  `json:"sync_5h_with_upstream"`
	MaxTokenSubnets       int                   `json:"max_token_subnets"` // 0 = alert only, >0 = reject when exceeded
	WebhookAlertURL       string                `json:"webhook_alert_url,omitempty"`
	Baseline              BaselinePolicy        `json:"baseline_policy"`
	Boost                 BoostPolicy           `json:"boost_policy"`
	UpdatedAt             time.Time             `json:"updated_at"`
}

// DefaultConfig returns secure Internet-ready defaults (loopback bind, trusted loopback proxy, 2FA required).
func DefaultConfig() Config {
	return Config{
		Enabled:               false,
		OrgName:               "Antigravity Enterprise",
		BindIP:                DefaultBindIP,
		Port:                  DefaultPort,
		TrustedProxyCIDRs:     []string{"127.0.0.1/32", "::1/128"},
		AdminAllowedCIDRs:     []string{},
		AdminUsername:         "admin",
		AdminMustSetup2FA:     true,
		UpstreamMode:          "pool_failover",
		UpstreamAccounts:      []string{},
		ProxyMode:             "direct",
		LogLevel:              "info",
		GlobalMaxStreams:      32,
		MaxStreamsPerUpstream: 16,
		MaxRequestBodyMB:      12,
		MaxStreamDurationSec:  900,
		LedgerRetentionDays:   90,
		AdminSessionIdleHours: 168,
		AdminSessionMaxDays:   30,
		WeeklyResetMode:       "auto",
		Sync5hWithUpstream:    true,
		MaxTokenSubnets:       0,
		Baseline:              DefaultBaselinePolicy(),
		Boost:                 DefaultBoostPolicy(),
	}
}

// UserQuotaOverride overrides Baseline token limits for an individual user (non-uniform allocation).
type UserQuotaOverride struct {
	Limit5hTokens     *int64 `json:"limit_5h_tokens,omitempty"`
	LimitWeeklyTokens *int64 `json:"limit_weekly_tokens,omitempty"`
}

// User represents an enterprise user stored in enterprise_users.
type User struct {
	ID                 string                    `json:"id"`
	Username           string                    `json:"username"`
	DisplayName        string                    `json:"display_name"`
	PasswordHash       string                    `json:"-"`
	TOTPSecretEnc      string                    `json:"-"`
	TOTPEnabled        bool                      `json:"totp_enabled"`
	LastTOTPStep       int64                     `json:"-"`
	MustChangePassword bool                      `json:"must_change_password"`
	Status             string                    `json:"status"` // "active", "suspended"
	UseBaseline        bool                      `json:"use_baseline"`
	QuotaProfileID     string                    `json:"quota_profile_id,omitempty"`
	AnchorUpstreamID   string                    `json:"anchor_upstream_id,omitempty"`
	Priority           float64                   `json:"priority"`
	CanUseReserve      bool                      `json:"can_use_reserve"`
	AllowedCIDRs       []string                  `json:"allowed_cidrs"`
	QuotaOverride      UserQuotaOverride         `json:"quota_override"`
	AllowedModels      []string                  `json:"allowed_models"`
	ModelQuotas        map[string]ModelQuotaRule `json:"model_quotas"`
	MaxConcurrent      int                       `json:"max_concurrent_streams"`
	MaxActiveTokens    int                       `json:"max_active_tokens"`
	Notes              string                    `json:"notes"`
	CreatedAt          time.Time                 `json:"created_at"`
	UpdatedAt          time.Time                 `json:"updated_at"`
}

// Token represents an issued enterprise API bearer token (plaintext is never stored).
type Token struct {
	ID           string     `json:"id"`
	UserID       string     `json:"user_id"`
	Username     string     `json:"username,omitempty"`
	Label        string     `json:"label"`
	TokenPrefix  string     `json:"token_prefix"`
	TokenHash    string     `json:"-"`
	Scope        string     `json:"scope"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
	LastIP       string     `json:"last_ip,omitempty"`
	LastSubnet24 string     `json:"last_subnet24,omitempty"`
	DeviceInfo   string     `json:"device_info,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// QuotaAdjustment records a temporary token bonus, surplus boost, reserve grant, or window reset.
type QuotaAdjustment struct {
	ID          string     `json:"id"`
	UserID      string     `json:"user_id"`
	Family      string     `json:"family"`   // "all", "gemini", "claude"
	Window      string     `json:"window"`   // "5h", "weekly"
	ModelID     string     `json:"model_id"` // "" for global
	DeltaTokens int64      `json:"delta_tokens"`
	Kind        string     `json:"kind"` // "bonus", "surplus_boost", "reserve_grant", "reset_marker"
	Reason      string     `json:"reason"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
}

// LedgerEntry records token, cache, latency, and upstream telemetry for one request (zero prompt text stored).
type LedgerEntry struct {
	ID                  int64     `json:"id"`
	UserID              string    `json:"user_id"`
	TokenID             string    `json:"token_id"`
	ModelID             string    `json:"model_id"`
	Family              string    `json:"family"`
	InputTokens         int64     `json:"input_tokens"`
	UncachedInputTokens int64     `json:"uncached_input_tokens"`
	CacheReadTokens     int64     `json:"cache_read_tokens"`
	CacheCreationTokens int64     `json:"cache_creation_tokens"`
	OutputTokens        int64     `json:"output_tokens"`
	ThoughtsTokens      int64     `json:"thoughts_tokens"`
	EffectiveTokens     int64     `json:"effective_tokens"`
	CacheHitPct         float64   `json:"cache_hit_pct"`
	CacheStatus         string    `json:"cache_status"`
	CacheSavingsUSD     float64   `json:"cache_savings_usd"`
	CostUSDDisplay      float64   `json:"cost_usd_display"`
	TTFTMs              int64     `json:"ttft_ms"`
	DurationMs          int64     `json:"duration_ms"`
	TokPerSec           float64   `json:"tok_per_sec"`
	DecodeTokPerSec     float64   `json:"decode_tok_per_sec,omitempty"`
	ConcurrentAtStart   int       `json:"concurrent_at_start,omitempty"`
	CascadeHash         string    `json:"cascade_hash,omitempty"`
	Aborted             bool      `json:"aborted"`
	ClientIP            string    `json:"client_ip,omitempty"`
	UpstreamAccountID   string    `json:"upstream_account_id,omitempty"`
	UpstreamAccount     string    `json:"upstream_account"`
	Upstream5hRemPct    float64   `json:"upstream_5h_rem_pct"`
	UpstreamWeekRemPct  float64   `json:"upstream_week_rem_pct"`
	StatusCode          int       `json:"status_code"`
	CreatedAt           time.Time `json:"created_at"`
}

// Invite represents a single-use 24-hour onboarding invite code (plaintext is never stored).
type Invite struct {
	ID             string     `json:"id"`
	UserID         string     `json:"user_id"`
	Username       string     `json:"username,omitempty"`
	CodePrefix     string     `json:"code_prefix"`
	CodeHash       string     `json:"-"`
	Label          string     `json:"label"`
	TokenTTLDays   int        `json:"token_ttl_days"`
	ExpiresAt      time.Time  `json:"expires_at"`
	ConsumedAt     *time.Time `json:"consumed_at,omitempty"`
	ConsumedIP     string     `json:"consumed_ip,omitempty"`
	ConsumedDevice string     `json:"consumed_device,omitempty"`
	IssuedTokenID  string     `json:"issued_token_id,omitempty"`
	RevokedAt      *time.Time `json:"revoked_at,omitempty"`
	CreatedBy      string     `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	Status         string     `json:"status"` // "pending", "used", "expired", "revoked"
}

// UpstreamQuotaSnapshot captures an upstream account's remaining quota paired with cumulative token counters.
type UpstreamQuotaSnapshot struct {
	ID              int64     `json:"id"`
	AccountID       string    `json:"account_id"`
	Email           string    `json:"email"`
	Family          string    `json:"family"`
	Window          string    `json:"window"`
	RemainingFrac   float64   `json:"remaining_frac"`
	ResetAt         string    `json:"reset_at"`
	SumInputTokens  int64     `json:"sum_input_tokens"`
	SumCachedTokens int64     `json:"sum_cached_tokens"`
	SumUncached     int64     `json:"sum_uncached_tokens"`
	SumOutputTokens int64     `json:"sum_output_tokens"`
	SumThoughts     int64     `json:"sum_thoughts_tokens"`
	SumEffective    int64     `json:"sum_effective_tokens"`
	RequestCount    int64     `json:"request_count"`
	ModelMixJSON    string    `json:"model_mix_json"`
	RecordedAt      time.Time `json:"recorded_at"`
}

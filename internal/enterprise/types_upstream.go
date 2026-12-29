package enterprise

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Session represents an HttpOnly authenticated web session for admin or user portal.
type Session struct {
	IDHash        string
	PrincipalType string // "admin" or "user"
	PrincipalID   string
	Username      string
	CSRFToken     string
	IP            string
	UserAgentHash string
	LastSeenAt    time.Time
	ExpiresAt     time.Time
	CreatedAt     time.Time
}

// AuditEntry is one hash-chained tamper-evident security audit record.
type AuditEntry struct {
	ID         int64     `json:"id"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	TargetUser string    `json:"target_user,omitempty"`
	DetailJSON string    `json:"detail_json"`
	IP         string    `json:"ip"`
	PrevHash   string    `json:"prev_hash"`
	EntryHash  string    `json:"entry_hash"`
	CreatedAt  time.Time `json:"created_at"`
}

// QuotaBucketView mirrors accounts.QuotaBucket for seamless Antigravity UI rendering.
type QuotaBucketView struct {
	Family          string  `json:"family"`
	Window          string  `json:"window"`
	Fraction        float64 `json:"fraction"`
	Percent         int     `json:"percent"`
	Label           string  `json:"label"`
	ResetTime       string  `json:"reset_time"`
	Description     string  `json:"description,omitempty"`
	UsedTokens      int64   `json:"used_tokens"`
	LimitTokens     int64   `json:"limit_tokens"`
	RemainingTokens int64   `json:"remaining_tokens"`
	BonusTokens     int64   `json:"bonus_tokens,omitempty"`
	Badge           string  `json:"badge,omitempty"`
}

// ModelQuotaView reports per-model token usage and remaining fraction for one user.
type ModelQuotaView struct {
	ModelID           string  `json:"model_id"`
	DisplayName       string  `json:"display_name,omitempty"`
	Family            string  `json:"family"`
	RemainingFraction float64 `json:"remaining_fraction"`
	RemainingPct      int     `json:"remaining_pct"`
	Used5hTokens      int64   `json:"used_5h_tokens"`
	Limit5hTokens     int64   `json:"limit_5h_tokens"`
	UsedWeeklyTokens  int64   `json:"used_weekly_tokens"`
	LimitWeeklyTokens int64   `json:"limit_weekly_tokens"`
	ResetTime         string  `json:"reset_time"`
}

// UserQuotaSnapshot is the full personal quota and model ACL state returned to clients and portals.
type UserQuotaSnapshot struct {
	UserID         string            `json:"user_id"`
	Username       string            `json:"username"`
	DisplayName    string            `json:"display_name"`
	OrgName        string            `json:"org_name"`
	Status         string            `json:"status"`
	BoostActive    bool              `json:"boost_active,omitempty"`
	BoostExpiresAt string            `json:"boost_expires_at,omitempty"`
	ReserveActive  bool              `json:"reserve_active,omitempty"`
	Quotas         []QuotaBucketView `json:"quotas"`
	ModelQuotas    []ModelQuotaView  `json:"model_quotas"`
	AllowedModels  []string          `json:"allowed_models"`
	UpdatedAt      string            `json:"updated_at"`
}

// UpstreamModelMeta describes one model available on the upstream Ultra pool.
type UpstreamModelMeta struct {
	ID          string         `json:"id"`
	DisplayName string         `json:"display_name"`
	Family      string         `json:"family"`
	RawEntry    map[string]any `json:"raw_entry,omitempty"`
}

// UpstreamQuotaState describes live remaining quota of the upstream pool for one family.
type UpstreamQuotaState struct {
	Family            string    `json:"family"`
	Remaining5hFrac   float64   `json:"remaining_5h_frac"`
	Reset5hAt         time.Time `json:"reset_5h_at"`
	RemainingWeekFrac float64   `json:"remaining_week_frac"`
	ResetWeekAt       time.Time `json:"reset_week_at"`
	HealthyAccounts   int       `json:"healthy_accounts"`
	TotalAccounts     int       `json:"total_accounts"`
}

// UpstreamForwardRequest holds sanitized parameters sent from Enterprise Hub to the upstream pool.
type UpstreamForwardRequest struct {
	Path               string
	RawQuery           string
	ModelID            string
	UserID             string
	ConvID             string
	Body               []byte
	MaxOutputTokensCap int
	IsGeneration       bool
	SkipCooldown       bool
	CacheAffinityKey   string
	PreferredAccounts  []string
	UpstreamMode       string
	Stream             bool
	Headers            http.Header
	OnAccountSelected  func(accountEmail string)
}

// UpstreamForwardResult carries the streaming upstream response back to the proxy handler.
type UpstreamForwardResult struct {
	StatusCode         int
	ContentType        string
	UpstreamAccountID  string
	UpstreamAccount    string
	Upstream5hRemPct   float64
	UpstreamWeekRemPct float64
	AttemptStart       time.Time
	Body               io.ReadCloser
}

// UpstreamProvider decouples Enterprise Hub from the gateway/accounts packages to avoid import cycles
// and enable deterministic unit/security testing with mock upstreams.
type UpstreamProvider interface {
	ForwardCloudCode(ctx context.Context, req UpstreamForwardRequest) (*UpstreamForwardResult, error)
	ListUpstreamModels(ctx context.Context, preferred []string) ([]UpstreamModelMeta, error)
	UpstreamQuotaStates(ctx context.Context, preferred []string) (map[string]UpstreamQuotaState, error)
	SelectProjectForUpstream(ctx context.Context, preferred []string) string
	EstimateDisplayCostUSD(modelID string, inTok, cacheReadTok, outTok, thoughtsTok int64) float64
}

// QuotaDeniedError carries structured 429 metadata matching native CloudCode RESOURCE_EXHAUSTED responses.
type QuotaDeniedError struct {
	Reason    string
	ModelID   string
	Window    string
	ResetAt   time.Time
	Used      int64
	Limit     int64
	Message   string
	StatusNum int
}

// Error implements the error interface.
func (e *QuotaDeniedError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("quota exhausted (%s %s: %d/%d)", e.Window, e.ModelID, e.Used, e.Limit)
}

// Unwrap lets callers match errors.Is(err, ErrQuotaExhausted) / ErrTooManyStreams.
func (e *QuotaDeniedError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.StatusNum == http.StatusTooManyRequests && e.Reason == "CONCURRENCY_LIMIT" {
		return ErrTooManyStreams
	}
	return ErrQuotaExhausted
}

// InferModelFamily maps a model ID to its quota family ("claude" or "gemini").
// Image/nano-banana models belong to the Gemini family so they cannot bypass the shared Gemini pool.
func InferModelFamily(modelID string) string {
	low := strings.ToLower(strings.TrimSpace(modelID))
	if strings.Contains(low, "claude") || strings.Contains(low, "gpt-") {
		return "claude"
	}
	return "gemini"
}

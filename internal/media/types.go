// Package media implements the standalone Media & Voice Studio store, multi-key load balancer,
// quota/tier tracker, and Gemini/OpenAI/custom media generation client (TTS, Music, Image).
package media

import (
	"time"
)

const (
	// DefaultGeminiBaseURL pins music/speech/image requests to v1beta (required by Lyria & TTS).
	DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	// DefaultOpenAIBaseURL is the default base URL for OpenAI media keys.
	DefaultOpenAIBaseURL = "https://api.openai.com/v1"

	// StrategyStickySession pins a session/conversation ID to a healthy key until cooldown/budget exhaustion.
	StrategyStickySession = "sticky_session"
	// StrategyRoundRobin rotates requests evenly across healthy enabled keys.
	StrategyRoundRobin = "round_robin"
	// StrategyLeastUsed picks the healthy enabled key with the lowest daily usage count/cost.
	StrategyLeastUsed = "least_used"

	// SectionTTS identifies the speech-generation section.
	SectionTTS = "tts"
	// SectionMusic identifies the music-generation section.
	SectionMusic = "music"
	// SectionImage identifies the image-generation section.
	SectionImage = "image"

	// DefaultVoiceName is the default prebuilt Gemini TTS voice.
	DefaultVoiceName = "Kore"
)

// ModelEntry represents one configurable media model inside a section.
type ModelEntry struct {
	ID           string  `json:"id"`
	Label        string  `json:"label,omitempty"`
	Provider     string  `json:"provider,omitempty"` // "gemini" | "openai" | "custom"
	Enabled      bool    `json:"enabled"`
	Legacy       bool    `json:"legacy,omitempty"`
	Notes        string  `json:"notes,omitempty"`
	AccessTier   string  `json:"access_tier,omitempty"` // "auto" | "free" | "paid" (observed or user-set)
	PricePerCall float64 `json:"price_per_call,omitempty"`
	InPer1M      float64 `json:"in_per_1m,omitempty"`
	OutPer1M     float64 `json:"out_per_1m,omitempty"`
	AudioSecRate float64 `json:"audio_sec_rate,omitempty"`
}

// SectionConfig configures one media modality (tts, music, or image).
type SectionConfig struct {
	Enabled      bool         `json:"enabled"`
	DefaultModel string       `json:"default_model"`
	DefaultVoice string       `json:"default_voice,omitempty"`
	Models       []ModelEntry `json:"models"`
}

// KeyConfig holds a single independent media API key owned by media_voice.json.
type KeyConfig struct {
	ID              string  `json:"id"`
	Label           string  `json:"label"`
	Provider        string  `json:"provider"` // "gemini" | "openai" | "custom"
	APIKey          string  `json:"api_key"`
	BaseURL         string  `json:"base_url,omitempty"`
	Enabled         bool    `json:"enabled"`
	TierHint        string  `json:"tier_hint,omitempty"` // "auto" | "free" | "paid"
	ManualBudgetUSD float64 `json:"manual_budget_usd,omitempty"`
	DailyReqLimit   int     `json:"daily_req_limit,omitempty"`
	ImportedFrom    string  `json:"imported_from,omitempty"`
}

// Config is persisted atomically at ~/.config/antigravity/media_voice.json (0600).
type Config struct {
	Schema           int                      `json:"schema"`
	LBStrategy       string                   `json:"lb_strategy"`
	StickyTTLMinutes int                      `json:"sticky_ttl_minutes"`
	Keys             []KeyConfig              `json:"keys"`
	Sections         map[string]SectionConfig `json:"sections"`
}

// ModelQuotaState tracks per-model cooldown and last observed quota metadata for one key.
type ModelQuotaState struct {
	Status        string `json:"status,omitempty"`
	CooldownUntil int64  `json:"cooldown_until,omitempty"`
	LastQuotaID   string `json:"last_quota_id,omitempty"`
	LastLimit     string `json:"last_limit,omitempty"`
	LastError     string `json:"last_error,omitempty"`
	ObservedAt    int64  `json:"observed_at,omitempty"`
}

// KeyRuntimeUsage tracks exact local consumption, health, and 429 quota details for one key.
type KeyRuntimeUsage struct {
	DayKey        string  `json:"day_key"`
	DailyReqs     int     `json:"daily_reqs"`
	DailyTokens   int64   `json:"daily_tokens"`
	DailyImages   int     `json:"daily_images"`
	DailyMusic    int     `json:"daily_music"`
	DailyAudioSec float64 `json:"daily_audio_sec"`
	DailyEstUSD   float64 `json:"daily_est_usd"`

	TotalReqs     int     `json:"total_reqs"`
	TotalEstUSD   float64 `json:"total_est_usd"`
	TotalImages   int     `json:"total_images"`
	TotalMusic    int     `json:"total_music"`
	TotalAudioSec float64 `json:"total_audio_sec"`

	DetectedTier   string                     `json:"detected_tier,omitempty"` // "free" | "paid" | "" (from real upstream signals only)
	Status         string                     `json:"status,omitempty"`        // "healthy" | "cooling_down" | "invalid_key" | "quota_exhausted" | "budget_reached"
	CooldownUntil  int64                      `json:"cooldown_until,omitempty"`
	LastError      string                     `json:"last_error,omitempty"`
	LastQuotaID    string                     `json:"last_quota_id,omitempty"`
	LastQuotaLimit string                     `json:"last_quota_limit,omitempty"`
	LastUsedAt     int64                      `json:"last_used_at,omitempty"`
	ModelQuotas    map[string]ModelQuotaState `json:"model_quotas,omitempty"`
}

// StickyBinding pins one session ID to a specific key ID until expiration.
type StickyBinding struct {
	KeyID     string `json:"key_id"`
	ExpiresAt int64  `json:"expires_at"`
}

// UsageState is persisted atomically at ~/.config/antigravity/media_usage.json (0600).
type UsageState struct {
	Schema     int                        `json:"schema"`
	NextRR     int                        `json:"next_rr"`
	ByKey      map[string]KeyRuntimeUsage `json:"by_key"`
	StickyPins map[string]StickyBinding   `json:"sticky_pins,omitempty"`
}

// SanitizedKeyView is safe to return over HTTP APIs (never contains raw api_key).
type SanitizedKeyView struct {
	ID              string          `json:"id"`
	Label           string          `json:"label"`
	Provider        string          `json:"provider"`
	KeyMasked       string          `json:"key_masked"`
	BaseURL         string          `json:"base_url,omitempty"`
	Enabled         bool            `json:"enabled"`
	TierHint        string          `json:"tier_hint"`
	EffectiveTier   string          `json:"effective_tier"` // "free" | "paid" | "unknown"
	ManualBudgetUSD float64         `json:"manual_budget_usd"`
	DailyReqLimit   int             `json:"daily_req_limit"`
	ImportedFrom    string          `json:"imported_from,omitempty"`
	CooldownSec     int64           `json:"cooldown_sec"`
	Usage           KeyRuntimeUsage `json:"usage"`
}

// GenerateRequest describes a media generation call for TTS, Music, or Image.
type GenerateRequest struct {
	Section     string `json:"section"`
	Model       string `json:"model,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	Text        string `json:"text,omitempty"`
	Voice       string `json:"voice,omitempty"`
	Style       string `json:"style,omitempty"`
	AspectRatio string `json:"aspect_ratio,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	OutputDir   string `json:"output_dir,omitempty"`
	Filename    string `json:"filename,omitempty"`
}

// GenerateResult returns metadata and encoded/saved media output.
type GenerateResult struct {
	Section     string  `json:"section"`
	Model       string  `json:"model"`
	Provider    string  `json:"provider"`
	KeyID       string  `json:"key_id"`
	KeyLabel    string  `json:"key_label"`
	Voice       string  `json:"voice,omitempty"`
	MimeType    string  `json:"mime_type"`
	DataB64     string  `json:"data_b64,omitempty"`
	SavedPath   string  `json:"saved_path,omitempty"`
	AudioSec    float64 `json:"audio_sec,omitempty"`
	EstUSD      float64 `json:"est_usd"`
	InputTokens int64   `json:"input_tokens,omitempty"`
	OutTokens   int64   `json:"output_tokens,omitempty"`
	Text        string  `json:"text,omitempty"`
}

// PrebuiltVoices lists standard Gemini prebuilt TTS voice names.
var PrebuiltVoices = []string{
	"Kore", "Puck", "Zephyr", "Aoede", "Charon", "Fenrir", "Leda", "Orus", "Sulafat", "Vindemiatrix",
}

// DefaultConfig returns the user-approved defaults:
// TTS enabled (gemini-3.8-flash-tts), Music enabled (lyria-3-clip-preview on v1beta), Image disabled.
func DefaultConfig() Config {
	return Config{
		Schema:           1,
		LBStrategy:       StrategyStickySession,
		StickyTTLMinutes: 60,
		Keys:             []KeyConfig{},
		Sections: map[string]SectionConfig{
			SectionTTS: {
				Enabled:      true,
				DefaultModel: "gemini-3.8-flash-tts",
				DefaultVoice: DefaultVoiceName,
				Models: []ModelEntry{
					{ID: "gemini-3.8-flash-tts", Label: "Gemini 3.8 Flash TTS", Provider: "gemini", Enabled: true, Notes: "Expressive TTS with vocal tags & multi-speaker"},
					{ID: "gemini-3.8-flash-lite-tts", Label: "Gemini 3.8 Flash-Lite TTS", Provider: "gemini", Enabled: true, Notes: "Faster, lighter TTS"},
					{ID: "gemini-3.1-flash-tts-preview", Label: "Gemini 3.1 Flash TTS Preview", Provider: "gemini", Enabled: true, Legacy: true, Notes: "Preview TTS"},
					{ID: "gemini-2.5-flash-preview-tts", Label: "Gemini 2.5 Flash Preview TTS", Provider: "gemini", Enabled: true, Legacy: true, Notes: "Legacy 2.5 preview TTS"},
					{ID: "gemini-2.5-pro-preview-tts", Label: "Gemini 2.5 Pro Preview TTS", Provider: "gemini", Enabled: false, Legacy: true, Notes: "Legacy 2.5 Pro preview TTS"},
				},
			},
			SectionMusic: {
				Enabled:      true,
				DefaultModel: "lyria-3-clip-preview",
				Models: []ModelEntry{
					{ID: "lyria-3-clip-preview", Label: "Lyria 3 Clip Preview", Provider: "gemini", Enabled: true, Notes: "Short stereo MP3 clip (v1beta)"},
					{ID: "lyria-3-pro-preview", Label: "Lyria 3 Pro Preview", Provider: "gemini", Enabled: true, Legacy: true, Notes: "Lyria 3 Pro preview (v1beta)"},
					{ID: "lyria-3.5", Label: "Lyria 3.5", Provider: "gemini", Enabled: true, Notes: "Full song generation (v1beta)"},
					{ID: "lyria-4", Label: "Lyria 4", Provider: "gemini", Enabled: true, Notes: "Studio multi-turn music & stem edits (v1beta)"},
				},
			},
			SectionImage: {
				Enabled:      false,
				DefaultModel: "gemini-nano-banana-3",
				Models: []ModelEntry{
					{ID: "gemini-nano-banana-3", Label: "Nano Banana 3", Provider: "gemini", Enabled: true, Notes: "Native image generation"},
					{ID: "gemini-3.1-flash-image", Label: "Gemini 3.1 Flash Image", Provider: "gemini", Enabled: true, Notes: "Flash image generation"},
					{ID: "gemini-3.1-flash-lite-image", Label: "Gemini 3.1 Flash-Lite Image", Provider: "gemini", Enabled: true, Notes: "Lighter image generation"},
					{ID: "gemini-3-pro-image", Label: "Gemini 3 Pro Image", Provider: "gemini", Enabled: false, Notes: "Pro image generation"},
					{ID: "gemini-2.5-flash-image", Label: "Gemini 2.5 Flash Image", Provider: "gemini", Enabled: false, Notes: "Legacy 2.5 image generation"},
				},
			},
		},
	}
}

func currentDayKey(now time.Time) string {
	return now.UTC().Format("2006-01-02")
}

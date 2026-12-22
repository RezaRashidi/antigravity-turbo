package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

const (
	maxMediaTextBytes   = 16 * 1024
	maxMediaRespBytes   = 40 << 20
	defaultMediaTimeout = 90 * time.Second
)

// Client executes TTS, Music, Image, key-test, and discovery requests using Store load balancing.
type Client struct {
	Store      *Store
	HTTPClient func() *http.Client
}

// NewClient constructs a Client bound to store and an optional HTTP client factory (for proxy/tests).
func NewClient(store *Store, httpFn func() *http.Client) *Client {
	if store == nil {
		store = DefaultStore()
	}
	return &Client{Store: store, HTTPClient: httpFn}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		if cli := c.HTTPClient(); cli != nil {
			return cli
		}
	}
	return &http.Client{Timeout: defaultMediaTimeout}
}

// Generate dispatches TTS, Music, or Image generation with load balancing and automatic failover.
func (c *Client) Generate(ctx context.Context, req GenerateRequest) (GenerateResult, error) {
	sec, modelEntry, err := c.Store.ResolveEnabledModel(req.Section, req.Model)
	if err != nil {
		return GenerateResult{}, err
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		text = strings.TrimSpace(req.Prompt)
	}
	if text == "" {
		return GenerateResult{}, fmt.Errorf("text or prompt is required")
	}
	if len(text) > maxMediaTextBytes {
		return GenerateResult{}, fmt.Errorf("input exceeds %d bytes", maxMediaTextBytes)
	}
	voice := strings.TrimSpace(req.Voice)
	if req.Section == SectionTTS && voice == "" {
		voice = sec.DefaultVoice
		if voice == "" {
			voice = DefaultVoiceName
		}
	}
	prov := normalizeProvider(modelEntry.Provider)
	cands, _, err := c.Store.SelectCandidatesForModel(prov, modelEntry.ID, req.SessionID, nil)
	if err != nil {
		return GenerateResult{}, err
	}
	var lastErr error
	for _, k := range cands {
		res, status, rawErr, callErr := c.callOne(ctx, k, req.Section, modelEntry.ID, text, voice, req.Style, req.AspectRatio)
		if callErr == nil {
			res.EstUSD = c.Store.RecordSuccessWithEntry(k.ID, req.Section, modelEntry, req.SessionID, res.InputTokens, res.OutTokens, res.AudioSec)
			res.KeyID = k.ID
			res.KeyLabel = k.Label
			res.Provider = k.Provider
			res.Model = modelEntry.ID
			res.Section = req.Section
			res.Voice = voice
			if req.OutputDir != "" {
				saved, sErr := saveMediaOutput(req.OutputDir, req.Filename, req.Section, res.MimeType, res.DataB64)
				if sErr != nil {
					return res, sErr
				}
				res.SavedPath = saved
			}
			return res, nil
		}
		c.Store.RecordFailure(k.ID, req.Section, modelEntry.ID, status, rawErr, callErr.Error())
		lastErr = callErr
		// Do not failover on client validation errors (400).
		if status == http.StatusBadRequest {
			break
		}
	}
	return GenerateResult{}, fmt.Errorf("media generation failed: %w", lastErr)
}

func (c *Client) callOne(ctx context.Context, k KeyConfig, section, model, text, voice, style, aspectRatio string) (GenerateResult, int, []byte, error) {
	if k.Provider == "openai" {
		return c.callOpenAIMedia(ctx, k, section, model, text, voice)
	}
	return c.callGeminiMedia(ctx, k, section, model, text, voice, style, aspectRatio)
}

func (c *Client) callGeminiMedia(ctx context.Context, k KeyConfig, section, model, text, voice, style, aspectRatio string) (GenerateResult, int, []byte, error) {
	base := ensureGeminiV1BetaURL(strings.TrimRight(k.BaseURL, "/"))
	u := fmt.Sprintf("%s/models/%s:generateContent", base, model)
	promptText := text
	if style != "" && section == SectionTTS {
		promptText = style + ": " + text
	}
	genCfg := map[string]any{}
	switch section {
	case SectionTTS:
		genCfg["responseModalities"] = []string{"AUDIO"}
		genCfg["speechConfig"] = map[string]any{
			"voiceConfig": map[string]any{
				"prebuiltVoiceConfig": map[string]any{"voiceName": voice},
			},
		}
	case SectionMusic:
		genCfg["responseModalities"] = []string{"AUDIO", "TEXT"}
	case SectionImage:
		genCfg["responseModalities"] = []string{"IMAGE", "TEXT"}
		if aspectRatio != "" {
			genCfg["imageConfig"] = map[string]any{"aspectRatio": aspectRatio}
		}
	}
	bodyBytes, err := json.Marshal(map[string]any{
		"contents":         []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": promptText}}}},
		"generationConfig": genCfg,
	})
	if err != nil {
		return GenerateResult{}, 0, nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, defaultMediaTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, u, bytes.NewReader(bodyBytes))
	if err != nil {
		return GenerateResult{}, 0, nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-goog-api-key", k.APIKey)

	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return GenerateResult{}, 0, nil, fmt.Errorf("upstream error: %s", redact.Text(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxMediaRespBytes))
	if resp.StatusCode >= 400 {
		return GenerateResult{}, resp.StatusCode, raw, fmt.Errorf("%s", redact.Text(formatUpstreamError(resp.StatusCode, raw)))
	}
	return parseGeminiMediaResponse(section, raw)
}

func parseGeminiMediaResponse(section string, raw []byte) (GenerateResult, int, []byte, error) {
	var doc struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text       string `json:"text"`
					InlineData *struct {
						MimeType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int64 `json:"promptTokenCount"`
			CandidatesTokenCount int64 `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return GenerateResult{}, 0, raw, fmt.Errorf("decode gemini response: %w", err)
	}
	res := GenerateResult{
		InputTokens: doc.UsageMetadata.PromptTokenCount,
		OutTokens:   doc.UsageMetadata.CandidatesTokenCount,
	}
	var textParts []string
	for _, cand := range doc.Candidates {
		for _, p := range cand.Content.Parts {
			if p.Text != "" {
				textParts = append(textParts, p.Text)
			}
			if p.InlineData != nil && p.InlineData.Data != "" && res.DataB64 == "" {
				mime := strings.TrimSpace(p.InlineData.MimeType)
				decoded, dErr := base64.StdEncoding.DecodeString(p.InlineData.Data)
				if dErr != nil {
					return GenerateResult{}, 0, raw, fmt.Errorf("decode inlineData: %w", dErr)
				}
				if strings.Contains(strings.ToLower(mime), "pcm") || strings.Contains(strings.ToLower(mime), "l16") {
					sr := ParsePCMSampleRate(mime)
					res.AudioSec = float64(len(decoded)) / float64(sr*2)
					wav := WrapPCM16ToWAV(decoded, sr, 1)
					res.DataB64 = base64.StdEncoding.EncodeToString(wav)
					res.MimeType = "audio/wav"
				} else {
					res.DataB64 = p.InlineData.Data
					res.MimeType = mime
					if section == SectionTTS && res.AudioSec == 0 && strings.Contains(strings.ToLower(mime), "wav") && len(decoded) > 44 {
						res.AudioSec = float64(len(decoded)-44) / float64(24000*2)
					}
				}
			}
		}
	}
	res.Text = strings.Join(textParts, "\n")
	if res.DataB64 == "" {
		return res, 0, raw, fmt.Errorf("model returned no media inlineData")
	}
	return res, http.StatusOK, nil, nil
}

func (c *Client) callOpenAIMedia(ctx context.Context, k KeyConfig, section, model, text, voice string) (GenerateResult, int, []byte, error) {
	base := strings.TrimRight(k.BaseURL, "/")
	if base == "" {
		base = DefaultOpenAIBaseURL
	}
	reqCtx, cancel := context.WithTimeout(ctx, defaultMediaTimeout)
	defer cancel()
	var urlStr string
	var bodyMap map[string]any
	switch section {
	case SectionTTS:
		urlStr = base + "/audio/speech"
		bodyMap = map[string]any{"model": model, "input": text, "voice": voice, "response_format": "wav"}
	case SectionImage:
		urlStr = base + "/images/generations"
		bodyMap = map[string]any{"model": model, "prompt": text, "response_format": "b64_json"}
	default:
		return GenerateResult{}, 400, nil, fmt.Errorf("openai provider does not support %s", section)
	}
	b, _ := json.Marshal(bodyMap)
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, urlStr, bytes.NewReader(b))
	if err != nil {
		return GenerateResult{}, 0, nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+k.APIKey)
	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return GenerateResult{}, 0, nil, fmt.Errorf("upstream error: %s", redact.Text(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxMediaRespBytes))
	if resp.StatusCode >= 400 {
		return GenerateResult{}, resp.StatusCode, raw, fmt.Errorf("%s", redact.Text(formatUpstreamError(resp.StatusCode, raw)))
	}
	if section == SectionTTS {
		return GenerateResult{MimeType: "audio/wav", DataB64: base64.StdEncoding.EncodeToString(raw)}, http.StatusOK, nil, nil
	}
	var imgResp struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &imgResp); err != nil || len(imgResp.Data) == 0 || imgResp.Data[0].B64JSON == "" {
		return GenerateResult{}, 0, raw, fmt.Errorf("invalid image response")
	}
	return GenerateResult{MimeType: "image/png", DataB64: imgResp.Data[0].B64JSON}, http.StatusOK, nil, nil
}

// TestKey checks a configured key via lightweight GET /models (0 token charge).
func (c *Client) TestKey(ctx context.Context, keyID string) (int, int, error) {
	cfg := c.Store.LoadConfig()
	var found *KeyConfig
	for i := range cfg.Keys {
		if cfg.Keys[i].ID == keyID {
			found = &cfg.Keys[i]
			break
		}
	}
	if found == nil {
		return 0, 0, fmt.Errorf("key not found: %s", keyID)
	}
	models, status, raw, err := c.fetchModelsList(ctx, *found)
	if err != nil {
		c.Store.RecordFailure(found.ID, "", "", status, raw, err.Error())
		return status, 0, err
	}
	c.Store.ResetKeyHealth(found.ID)
	return status, len(models), nil
}

// DiscoverModels queries live models from the first healthy enabled key (or specified keyID)
// and merges discovered TTS, Music, and Image models into their respective sections.
func (c *Client) DiscoverModels(ctx context.Context, keyID string) (int, Config, error) {
	cfg := c.Store.LoadConfig()
	var target *KeyConfig
	if keyID != "" {
		for i := range cfg.Keys {
			if cfg.Keys[i].ID == keyID {
				target = &cfg.Keys[i]
				break
			}
		}
	} else {
		cands, _, err := c.Store.SelectCandidates("gemini", "", nil)
		if err == nil && len(cands) > 0 {
			target = &cands[0]
		}
	}
	if target == nil {
		return 0, cfg, fmt.Errorf("no enabled media key available to discover models")
	}
	models, status, raw, err := c.fetchModelsListMeta(ctx, *target)
	if err != nil {
		c.Store.RecordFailure(target.ID, "", "", status, raw, err.Error())
		return 0, cfg, err
	}
	return c.Store.MergeDiscoveredModelMetas(target.Provider, models)
}

func (c *Client) fetchModelsList(ctx context.Context, k KeyConfig) ([]string, int, []byte, error) {
	metas, status, raw, err := c.fetchModelsListMeta(ctx, k)
	if err != nil {
		return nil, status, raw, err
	}
	out := make([]string, 0, len(metas))
	for _, m := range metas {
		out = append(out, m.ID)
	}
	return out, status, nil, nil
}

func (c *Client) fetchModelsListMeta(ctx context.Context, k KeyConfig) ([]DiscoveredModelMeta, int, []byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var u string
	if k.Provider == "openai" {
		u = strings.TrimRight(k.BaseURL, "/") + "/models"
	} else {
		u = ensureGeminiV1BetaURL(strings.TrimRight(k.BaseURL, "/")) + "/models?pageSize=200"
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, nil, err
	}
	if k.Provider == "openai" {
		req.Header.Set("Authorization", "Bearer "+k.APIKey)
	} else {
		req.Header.Set("x-goog-api-key", k.APIKey)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("models request failed: %s", redact.Text(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return nil, resp.StatusCode, raw, fmt.Errorf("%s", redact.Text(formatUpstreamError(resp.StatusCode, raw)))
	}
	var out []DiscoveredModelMeta
	if k.Provider == "openai" {
		var p struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, resp.StatusCode, raw, err
		}
		for _, m := range p.Data {
			out = append(out, DiscoveredModelMeta{ID: m.ID, DisplayName: m.ID})
		}
	} else {
		var p struct {
			Models []struct {
				Name        string   `json:"name"`
				DisplayName string   `json:"displayName"`
				Description string   `json:"description"`
				Methods     []string `json:"supportedGenerationMethods"`
			} `json:"models"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, resp.StatusCode, raw, err
		}
		for _, m := range p.Models {
			id := strings.TrimPrefix(m.Name, "models/")
			out = append(out, DiscoveredModelMeta{
				ID:          id,
				DisplayName: m.DisplayName,
				Description: m.Description,
				Methods:     m.Methods,
			})
		}
	}
	return out, resp.StatusCode, nil, nil
}

func saveMediaOutput(outputDir, filename, section, mimeType, b64 string) (string, error) {
	if strings.TrimSpace(b64) == "" {
		return "", fmt.Errorf("empty media payload")
	}
	cleanDir := filepath.Clean(strings.TrimSpace(outputDir))
	if !filepath.IsAbs(cleanDir) {
		return "", fmt.Errorf("output_dir must be an absolute path")
	}
	// Restrict writes strictly to allowlisted media/artifact directories (fail-closed).
	defaultDir := filepath.Join(paths.ConfigDir(), "media_outputs")
	home, _ := os.UserHomeDir()
	allowed := safefs.IsWithinDir(defaultDir, cleanDir) || (home != "" && safefs.IsWithinDir(filepath.Join(home, ".gemini", "antigravity", "brain"), cleanDir))
	if !allowed && os.Getenv("ANTIGRAVITY_TEST") == "1" {
		allowed = safefs.IsWithinDir(os.TempDir(), cleanDir)
	}
	if !allowed {
		return "", fmt.Errorf("output_dir must be under ~/.config/antigravity/media_outputs or ~/.gemini/antigravity/brain")
	}
	ext := extFromMime(section, mimeType)
	base := filepath.Base(strings.TrimSpace(filename))
	if base == "" || base == "." || base == "/" || strings.Contains(base, "..") {
		base = fmt.Sprintf("%s_%d%s", section, time.Now().UnixMilli(), ext)
	} else if filepath.Ext(base) == "" {
		base += ext
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", err
	}
	target := filepath.Join(cleanDir, base)
	if !safefs.IsWithinDir(cleanDir, target) {
		return "", fmt.Errorf("invalid output filename")
	}
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return "", err
	}
	if err := safefs.WriteFileAtomic(target, data, 0o644); err != nil {
		return "", err
	}
	return target, nil
}

func extFromMime(section, mime string) string {
	low := strings.ToLower(mime)
	switch {
	case strings.Contains(low, "mpeg") || strings.Contains(low, "mp3"):
		return ".mp3"
	case strings.Contains(low, "wav"):
		return ".wav"
	case strings.Contains(low, "png"):
		return ".png"
	case strings.Contains(low, "webp"):
		return ".webp"
	case strings.Contains(low, "jpeg") || strings.Contains(low, "jpg"):
		return ".jpg"
	case section == SectionImage:
		return ".png"
	case section == SectionMusic:
		return ".mp3"
	default:
		return ".wav"
	}
}

func formatUpstreamError(status int, raw []byte) string {
	q := ParseGoogleErrorDetails(raw)
	var doc struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := ""
	if json.Unmarshal(raw, &doc) == nil {
		msg = strings.Join(strings.Fields(doc.Error.Message), " ")
	}
	if msg == "" {
		msg = strings.Join(strings.Fields(string(raw)), " ")
	}
	if len(msg) > 200 {
		msg = msg[:200]
	}
	var tags []string
	if q.QuotaID != "" {
		tags = append(tags, q.QuotaID)
	}
	if q.QuotaLimit != "" {
		tags = append(tags, "limit="+q.QuotaLimit)
	}
	if q.RetryDelay > 0 {
		tags = append(tags, "retry="+q.RetryDelay.String())
	}
	if len(tags) > 0 {
		return fmt.Sprintf("HTTP %d (%s): %s", status, strings.Join(tags, ", "), msg)
	}
	return fmt.Sprintf("HTTP %d: %s", status, msg)
}

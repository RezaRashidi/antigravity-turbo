package accounts

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

func inferAccountProvider(provider, email string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p != "" {
		if p == "codex" {
			return "codex_oauth"
		}
		return p
	}
	low := strings.ToLower(strings.TrimSpace(email))
	switch {
	case strings.HasPrefix(low, "codex-"):
		return "codex_oauth"
	case strings.HasPrefix(low, "openai-key-"):
		return "openai_api_key"
	case strings.HasPrefix(low, "gemini-key-"):
		return "gemini_api_key"
	case strings.HasPrefix(low, "custom-"):
		return "custom_endpoint"
	case strings.HasPrefix(low, "enterprise-"):
		return "enterprise_hub"
	default:
		return "google_oauth"
	}
}

func rawDocToRecord(email string, doc map[string]any) *RawAccountRecord {
	str := func(k string) string { v, _ := doc[k].(string); return strings.TrimSpace(v) }
	boolVal := func(k string) bool { v, _ := doc[k].(bool); return v }
	prov := inferAccountProvider(str("provider"), email)
	rec := &RawAccountRecord{
		Email:                email,
		DisplayEmail:         str("display_email"),
		Provider:             prov,
		Label:                str("label"),
		BaseURL:              str("base_url"),
		APIFormat:            strings.ToLower(str("api_format")),
		ProviderPreset:       strings.ToLower(str("provider_preset")),
		ChatGPTAccountID:     str("chatgpt_account_id"),
		CloudAICompanionProj: str("cloudaicompanion_project"),
		AllowUnauth:          boolVal("allow_unauthorized"),
		PaidMetered:          boolVal("paid_metered"),
		IsPrimary:            boolVal("is_primary"),
		IsBypassed:           boolVal("is_bypassed"),
		LicenseStatus:        str("license_status"),
		ClientID:             str("client_id"),
		AuthMethod:           str("auth_method"),
		RawDoc:               doc,
	}
	if rec.BaseURL == "" {
		rec.BaseURL = str("api_url")
	}
	if rec.Provider == "" {
		rec.Provider = "google_oauth"
	}
	if k := str("api_key"); k != "" {
		rec.APIKey = redact.Secret(k)
	}
	if tokMap, ok := doc["token"].(map[string]any); ok {
		if a, _ := tokMap["access_token"].(string); a != "" {
			rec.AccessToken = redact.Secret(strings.TrimSpace(a))
		}
		if rf, _ := tokMap["refresh_token"].(string); rf != "" {
			rec.RefreshToken = redact.Secret(strings.TrimSpace(rf))
		}
		if idt, _ := tokMap["id_token"].(string); idt != "" {
			rec.IDToken = redact.Secret(strings.TrimSpace(idt))
		}
		if cid, _ := tokMap["client_id"].(string); cid != "" && rec.ClientID == "" {
			rec.ClientID = strings.TrimSpace(cid)
		}
		if expStr, _ := tokMap["expiry"].(string); expStr != "" {
			if t, err := time.Parse(time.RFC3339, expStr); err == nil {
				rec.Expiry = t
			}
		}
		if rec.Expiry.IsZero() {
			if sec := parseAnyExpiryTimestamp(tokMap["expires_at"]); sec > 0 {
				rec.Expiry = time.Unix(sec, 0)
			} else if sec := parseAnyExpiryTimestamp(tokMap["expiry_timestamp"]); sec > 0 {
				rec.Expiry = time.Unix(sec, 0)
			}
		}
	}
	if rec.AccessToken == "" {
		if a := str("access_token"); a != "" {
			rec.AccessToken = redact.Secret(a)
		}
	}
	if rec.RefreshToken == "" {
		if rf := str("refresh_token"); rf != "" {
			rec.RefreshToken = redact.Secret(rf)
		}
	}
	if rec.Expiry.IsZero() {
		if sec := parseAnyExpiryTimestamp(doc["expires_at"]); sec > 0 {
			rec.Expiry = time.Unix(sec, 0)
		} else if sec := parseAnyExpiryTimestamp(doc["expiry_timestamp"]); sec > 0 {
			rec.Expiry = time.Unix(sec, 0)
		}
	}
	if rec.Expiry.IsZero() && rec.AccessToken.Raw() != "" {
		if dec := decodeJWTPayload(rec.AccessToken.Raw()); len(dec) > 0 {
			var claims struct {
				Exp float64 `json:"exp"`
			}
			if json.Unmarshal(dec, &claims) == nil && claims.Exp > 0 {
				rec.Expiry = time.Unix(int64(claims.Exp), 0)
			}
		}
	}
	if rec.ChatGPTAccountID == "" && (rec.Provider == "codex_oauth" || rec.Provider == "codex") {
		if rec.IDToken.Raw() != "" {
			rec.ChatGPTAccountID = extractCodexAccountIDFromJWT(rec.IDToken.Raw())
		}
		if rec.ChatGPTAccountID == "" && rec.AccessToken.Raw() != "" {
			rec.ChatGPTAccountID = extractCodexAccountIDFromJWT(rec.AccessToken.Raw())
		}
	}
	if cw, ok := doc["context_window"].(float64); ok && cw > 0 {
		rec.ContextWindow = int(cw)
	}
	if mcw, ok := doc["model_context_windows"].(map[string]any); ok && len(mcw) > 0 {
		rec.ModelContextWindows = make(map[string]int, len(mcw))
		for mk, mv := range mcw {
			if vf, okF := mv.(float64); okF && vf > 0 {
				rec.ModelContextWindows[mk] = int(vf)
			}
		}
	}
	for _, mKey := range []string{"available_model_ids", "available_models"} {
		if arr, ok := doc[mKey].([]any); ok && len(arr) > 0 {
			for _, item := range arr {
				if s, _ := item.(string); strings.TrimSpace(s) != "" {
					rec.AvailableModels = append(rec.AvailableModels, strings.TrimSpace(s))
				}
			}
		}
	}
	if ch, ok := doc["custom_headers"].(map[string]any); ok && len(ch) > 0 {
		rec.CustomHeaders = make(map[string]string, len(ch))
		for k, v := range ch {
			if s, ok := v.(string); ok {
				rec.CustomHeaders[k] = s
			}
		}
	}
	// Strip secret keys from RawDoc map so %#v/logging can never expose raw tokens via RawDoc.
	delete(doc, "token")
	delete(doc, "access_token")
	delete(doc, "refresh_token")
	delete(doc, "id_token")
	delete(doc, "api_key")
	delete(doc, "custom_headers")
	return rec
}

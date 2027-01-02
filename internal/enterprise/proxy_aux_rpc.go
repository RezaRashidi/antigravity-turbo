package enterprise

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// isAllowedAuxiliaryCloudCodeRPC strictly allowlists read-only/helper CloudCode RPCs
// invoked by Antigravity subagents (research, web search, URL safety, Trawler cache, media).
func isAllowedAuxiliaryCloudCodeRPC(path string) bool {
	switch path {
	case "/enterprise/v1internal:searchSnippets",
		"/enterprise/v1internal:fetchFromTrawlerCache",
		"/enterprise/v1internal:checkUrlAntivirus",
		"/enterprise/v1internal:checkUrlDenylist",
		"/enterprise/v1internal:rewriteUri",
		"/enterprise/v1internal:lookupMedia",
		"/enterprise/v1internal:uploadMedia",
		"/enterprise/v1internal:listModelConfigs":
		return true
	default:
		return false
	}
}

func (h *Hub) serveAuxiliaryCloudCodeRPC(w http.ResponseWriter, r *http.Request, cfg Config, user *User, upPath string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	if h.upstream == nil {
		writeGoogleError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "UPSTREAM_UNAVAILABLE", "Enterprise upstream pool is not configured.", "", time.Time{})
		return
	}
	if ok, retry := h.countTokRL.Allow("aux:" + user.ID); !ok {
		writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "RATE_LIMITED", "Too many auxiliary subagent requests.", "", time.Now().UTC().Add(retry))
		return
	}
	select {
	case h.countSem <- struct{}{}:
		defer func() { <-h.countSem }()
	default:
		writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "SERVER_BUSY", "Auxiliary RPC capacity reached. Retry shortly.", "", time.Now().UTC().Add(5*time.Second))
		return
	}

	maxBytes := int64(2 << 20)
	if upPath == "/v1internal:uploadMedia" {
		maxMB := cfg.MaxRequestBodyMB
		if maxMB <= 0 {
			maxMB = 12
		}
		maxBytes = int64(maxMB) << 20
	}
	rawBody, err := readBoundedProxyBody(w, r, maxBytes)
	if err != nil {
		writeBodyReadError(w, err)
		return
	}
	if len(rawBody) > 0 {
		if err := ValidateStrictJSONZeroTree(rawBody); err != nil {
			code := "INVALID_JSON"
			if errors.Is(err, ErrDuplicateJSONKey) {
				code = "DUPLICATE_JSON_KEY"
			}
			writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", code, "Malformed request payload.", "", time.Time{})
			return
		}
	}

	upResp, upErr := h.upstream.ForwardCloudCode(r.Context(), UpstreamForwardRequest{
		Path:              upPath,
		RawQuery:          "",
		ModelID:           "",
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
			writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", denied.Reason, denied.Message, "", denied.ResetAt)
			return
		}
		writeGoogleError(w, http.StatusBadGateway, "UNAVAILABLE", "UPSTREAM_ERROR", "Upstream helper RPC temporarily unavailable.", "", time.Time{})
		return
	}
	defer upResp.Body.Close()

	if upResp.StatusCode >= 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(upResp.Body, 128<<10))
		if upResp.StatusCode == http.StatusTooManyRequests {
			writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "UPSTREAM_RATE_LIMITED", "Organization upstream pool is temporarily rate limited.", "", time.Now().UTC().Add(30*time.Second))
			return
		}
		if upResp.StatusCode == http.StatusBadRequest {
			writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "INVALID_REQUEST", "Auxiliary request rejected by upstream.", "", time.Time{})
			return
		}
		writeGoogleError(w, http.StatusBadGateway, "UNAVAILABLE", "UPSTREAM_UNAVAILABLE", "Upstream helper RPC returned an error.", "", time.Time{})
		return
	}

	if ct := strings.TrimSpace(upResp.ContentType); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	w.WriteHeader(upResp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(upResp.Body, 8<<20))
}

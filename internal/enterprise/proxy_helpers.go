package enterprise

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

var errBodyTooLarge = errors.New("payload_too_large")

func (h *Hub) authenticateBearer(w http.ResponseWriter, r *http.Request) (*User, *Token, string, bool) {
	cfg := h.GetConfig()
	clientIP := ExtractClientIP(r, cfg.TrustedProxyCIDRs)
	tokIPKey := "tok_ip:" + RateLimitIPKey(clientIP)
	if ok, rem := h.bearerRL.CheckAllowed(tokIPKey); !ok {
		h.activity.RecordDebounced(r.Context(), "bearer_rl:"+clientIP, activityAuthFailDebounce, UserActivityInput{
			EventType: "client_auth_failed", Status: "error", Reason: "rate_limited", IP: clientIP, UserAgent: r.UserAgent(),
		})
		writeGoogleError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "RATE_LIMITED", "Too many invalid token attempts.", "", time.Now().UTC().Add(rem))
		return nil, nil, clientIP, false
	}

	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(authHdr, "Bearer ") {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "missing_bearer_token"})
		return nil, nil, clientIP, false
	}
	rawTok := strings.TrimSpace(strings.TrimPrefix(authHdr, "Bearer "))
	user, tok, anomaly, err := h.tokens.Authenticate(r.Context(), rawTok, clientIP)
	if err != nil {
		pfx := safeTokenPrefix(rawTok)
		if errors.Is(err, ErrUserSuspended) {
			h.activity.RecordDebounced(r.Context(), "bearer_susp:"+clientIP+":"+pfx, activityAuthFailDebounce, UserActivityInput{
				EventType: "client_auth_failed", Status: "error", Reason: "account_suspended", IP: clientIP, TokenPrefix: pfx, UserAgent: r.UserAgent(),
			})
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "account_suspended"})
			return nil, nil, clientIP, false
		}
		h.bearerRL.RecordFailure(tokIPKey)
		h.activity.RecordDebounced(r.Context(), "bearer_inv:"+clientIP+":"+pfx, activityAuthFailDebounce, UserActivityInput{
			EventType: "client_auth_failed", Status: "error", Reason: "invalid_or_revoked_token", IP: clientIP, TokenPrefix: pfx, UserAgent: r.UserAgent(),
		})
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_or_revoked_token"})
		return nil, nil, clientIP, false
	}
	if len(user.AllowedCIDRs) > 0 && !IPInCIDRs(clientIP, user.AllowedCIDRs) {
		_ = h.audit.Append(r.Context(), user.Username, "ip_cidr_denied", user.Username, clientIP, map[string]any{"token_prefix": tok.TokenPrefix})
		h.activity.RecordDebounced(r.Context(), "bearer_cidr:"+user.ID+":"+clientIP, activityAuthFailDebounce, UserActivityInput{
			UserID: user.ID, Username: user.Username, EventType: "client_auth_failed", Status: "error", Reason: "ip_not_allowed", IP: clientIP, DeviceInfo: tok.DeviceInfo, TokenPrefix: tok.TokenPrefix, UserAgent: r.UserAgent(),
		})
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "ip_not_allowed"})
		return nil, nil, clientIP, false
	}
	if cfg.MaxTokenSubnets > 0 && h.tokens.ActiveSubnetCount(tok.TokenHash) > cfg.MaxTokenSubnets {
		_ = h.audit.Append(r.Context(), user.Username, "token_subnet_blocked", user.Username, clientIP, map[string]any{"token_prefix": tok.TokenPrefix, "limit": cfg.MaxTokenSubnets})
		h.activity.RecordDebounced(r.Context(), "bearer_sub:"+user.ID+":"+tok.ID, activityAuthFailDebounce, UserActivityInput{
			UserID: user.ID, Username: user.Username, EventType: "client_auth_failed", Status: "error", Reason: "subnet_limit_hit", IP: clientIP, DeviceInfo: tok.DeviceInfo, TokenPrefix: tok.TokenPrefix, UserAgent: r.UserAgent(), Detail: map[string]any{"limit": cfg.MaxTokenSubnets},
		})
		writeJSON(w, http.StatusForbidden, map[string]any{"error": ErrSubnetLimitHit.Error()})
		return nil, nil, clientIP, false
	}
	if anomaly {
		_ = h.audit.Append(r.Context(), user.Username, "token_multi_ip_anomaly", user.Username, clientIP, map[string]any{
			"token_id": tok.ID, "token_prefix": tok.TokenPrefix,
		})
		h.activity.RecordDebounced(r.Context(), "bearer_anom:"+tok.ID+":"+clientIP, activityAuthFailDebounce, UserActivityInput{
			UserID: user.ID, Username: user.Username, EventType: "token_multi_ip_anomaly", Status: "warn", Reason: "multi_ip_anomaly", IP: clientIP, DeviceInfo: tok.DeviceInfo, TokenPrefix: tok.TokenPrefix, UserAgent: r.UserAgent(),
		})
		h.audit.SendSecurityWebhook(cfg.WebhookAlertURL, "token_multi_ip_anomaly", fmt.Sprintf("user=%s prefix=%s ip=%s", user.Username, tok.TokenPrefix, clientIP))
	}
	h.activity.TrackClientConnection(r.Context(), user, tok, clientIP, r.UserAgent())
	h.batcher.EnqueueTokenTouch(tok.ID, clientIP, time.Now().UTC())
	return user, tok, clientIP, true
}

// readBoundedProxyBody enforces Slowloris read deadline ONLY during request body read, clearing it immediately
// afterward so long-lived HTTP/1.1 SSE streams are NEVER aborted at 30s by Go's backgroundRead.
func readBoundedProxyBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, error) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(60 * time.Second))
	defer func() { _ = rc.SetReadDeadline(time.Time{}) }()

	var reader io.Reader = http.MaxBytesReader(w, r.Body, maxBytes)
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid gzip body", ErrInvalidInput)
		}
		defer gz.Close()
		b, err := io.ReadAll(io.LimitReader(gz, maxBytes+1))
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				return nil, errBodyTooLarge
			}
			return nil, err
		}
		if int64(len(b)) > maxBytes {
			return nil, errBodyTooLarge
		}
		return b, nil
	}
	b, err := io.ReadAll(reader)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, errBodyTooLarge
		}
		return nil, err
	}
	return b, nil
}

func writeBodyReadError(w http.ResponseWriter, err error) {
	if errors.Is(err, errBodyTooLarge) {
		writeGoogleError(w, http.StatusRequestEntityTooLarge, "INVALID_ARGUMENT", "PAYLOAD_TOO_LARGE", "Request payload exceeds server limit.", "", time.Time{})
		return
	}
	if errors.Is(err, ErrInvalidInput) {
		writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "INVALID_ENCODING", "Malformed compressed request payload.", "", time.Time{})
		return
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		writeGoogleError(w, http.StatusRequestTimeout, "DEADLINE_EXCEEDED", "BODY_READ_TIMEOUT", "Request body upload timed out.", "", time.Time{})
		return
	}
	writeGoogleError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "BODY_READ_ERROR", "Failed to read request body.", "", time.Time{})
}

func (h *Hub) tryAcquireGlobalStream(limit int) bool {
	if limit <= 0 {
		limit = 32
	}
	for {
		cur := h.activeStreams.Load()
		if cur >= int64(limit) {
			return false
		}
		if h.activeStreams.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// estimatePromptTokens estimates input tokens while discounting base64 inlineData media blobs so screenshots/PDFs
// do not trip MaxInputTokensPerRequest or cause 10x abort overcharges.
func estimatePromptTokens(rawBody []byte) int64 {
	totalBytes := int64(len(rawBody))
	var base64Bytes int64
	if gjson.GetBytes(rawBody, "request.contents").Exists() {
		gjson.GetBytes(rawBody, "request.contents").ForEach(func(_, c gjson.Result) bool {
			c.Get("parts").ForEach(func(_, p gjson.Result) bool {
				if d := p.Get("inlineData.data"); d.Exists() {
					base64Bytes += int64(len(d.Raw))
				}
				if d := p.Get("inline_data.data"); d.Exists() {
					base64Bytes += int64(len(d.Raw))
				}
				return true
			})
			return true
		})
	}
	textBytes := totalBytes - base64Bytes
	if textBytes < 0 {
		textBytes = 0
	}
	est := (textBytes+3)/4 + (base64Bytes/1_000_000)*1500
	if base64Bytes > 0 && est < 1024 {
		est = 1024
	}
	return est
}

func extractConversationID(rawBody []byte, hdr http.Header) string {
	vals := gjson.GetManyBytes(rawBody, "cascadeId", "request.cascadeId", "metadata.cascadeId", "conversationId", "request.sessionId", "request.session_id")
	for _, v := range vals {
		if s := strings.TrimSpace(v.String()); s != "" {
			return s
		}
	}
	for _, k := range []string{"X-Cascade-Id", "X-Antigravity-Cascade-Id", "X-Aicode-Trajectory-Id"} {
		if s := strings.TrimSpace(hdr.Get(k)); s != "" {
			return s
		}
	}
	return ""
}

func shortCascadeHash(userID, convID string) string {
	if convID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(userID + ":" + convID))
	return hex.EncodeToString(sum[:8])
}

func writeGoogleError(w http.ResponseWriter, httpStatus int, statusText, reason, message, modelID string, resetAt time.Time) {
	meta := map[string]any{}
	if modelID != "" {
		meta["model"] = modelID
	}
	details := []map[string]any{
		{
			"@type":    "type.googleapis.com/google.rpc.ErrorInfo",
			"reason":   reason,
			"domain":   "enterprise.antigravity.local",
			"metadata": meta,
		},
	}
	if !resetAt.IsZero() {
		meta["quotaResetTimeStamp"] = resetAt.UTC().Format(time.RFC3339)
		if httpStatus == http.StatusTooManyRequests {
			delaySec := int(math.Ceil(time.Until(resetAt).Seconds()))
			if delaySec < 1 {
				delaySec = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(delaySec))
			details = append(details, map[string]any{
				"@type":      "type.googleapis.com/google.rpc.RetryInfo",
				"retryDelay": fmt.Sprintf("%ds", delaySec),
			})
		}
	}
	writeJSON(w, httpStatus, map[string]any{
		"error": map[string]any{
			"code":    httpStatus,
			"message": message,
			"status":  statusText,
			"details": details,
		},
	})
}

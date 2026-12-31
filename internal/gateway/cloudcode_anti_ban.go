package gateway

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

var (
	routerHMACMu  sync.Mutex
	routerHMACKey []byte
)

func loadRouterSessionHMACKey() []byte {
	routerHMACMu.Lock()
	defer routerHMACMu.Unlock()
	if len(routerHMACKey) == 32 {
		return routerHMACKey
	}
	cfgDir := paths.ConfigDir()
	keyPath := filepath.Join(cfgDir, "router_session_hmac.key")
	if raw, err := os.ReadFile(keyPath); err == nil {
		if dec, dErr := hex.DecodeString(strings.TrimSpace(string(raw))); dErr == nil && len(dec) == 32 {
			routerHMACKey = dec
			return routerHMACKey
		}
	}
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	if cfgDir != "" {
		_ = os.MkdirAll(cfgDir, 0o700)
		_ = safefs.WriteFileAtomic(keyPath, []byte(hex.EncodeToString(buf)+"\n"), 0o600)
	}
	routerHMACKey = buf
	return routerHMACKey
}

// hmacMultiAccountUUID derives a deterministic RFC 4122 UUIDv4 scoped to (accountKey, rawID)
// so non-native/failover accounts get stable per-account session/trajectory IDs without leaking
// Account A's raw IDs and without breaking Prompt Cache across turns after rebinding.
func hmacMultiAccountUUID(accountKey, rawID string) string {
	acct := strings.ToLower(strings.TrimSpace(accountKey))
	id := strings.TrimSpace(rawID)
	if id == "" {
		return ""
	}
	mac := hmac.New(sha256.New, loadRouterSessionHMACKey())
	_, _ = mac.Write([]byte("agy-multi-acct-id\x00" + acct + "\x00" + id))
	sum := mac.Sum(nil)
	var u [16]byte
	copy(u[:], sum[:16])
	u[6] = (u[6] & 0x0f) | 0x40
	u[8] = (u[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

func countGoogleOAuthAccounts(store *accounts.CachedStore) int {
	if store == nil {
		return 0
	}
	n := 0
	for _, rec := range store.Ordered {
		if rec != nil && (rec.Provider == "" || rec.Provider == "google_oauth") {
			n++
		}
	}
	return n
}

// shouldNamespaceMultiAccountIDs reports whether session/trajectory IDs should be deterministically
// HMAC-namespaced for cand. Returns false for single-account installs so native LS behavior is
// 100% untouched (even across OAuth token refreshes), and returns true consistently on every
// RPC (generation, countTokens, gRPC, etc.) for multi-account pools so raw IDs never leak cross-account.
func shouldNamespaceMultiAccountIDs(cand *accounts.RawAccountRecord, store *accounts.CachedStore) bool {
	if cand == nil {
		return false
	}
	if cand.Provider != "" && cand.Provider != "google_oauth" {
		return false
	}
	return countGoogleOAuthAccounts(store) > 1
}

// namespaceSwappedAccountHeaders deterministically namespaces LS session/trace headers per Google account
// and drops mismatched X-Goog-User-Project headers.
// thoughtSignature inside request contents is intentionally NEVER modified so Gemini 3/4 and Claude tool-calling
// never fail with HTTP 400 missing thought_signature.
func namespaceSwappedAccountHeaders(hdr http.Header, accountKey string) {
	if hdr == nil || strings.TrimSpace(accountKey) == "" {
		return
	}
	hdr.Del("X-Goog-User-Project")
	for _, k := range []string{
		"X-Aicode-Trajectory-Id",
		"X-Aicode-Conversation-Id",
		"X-Aicode-Request-Id",
		"X-Aicode-Prompt-Id",
		"X-Cloudaicompanion-Trace-Id",
	} {
		if v := strings.TrimSpace(hdr.Get(k)); v != "" {
			hdr.Set(k, hmacMultiAccountUUID(accountKey, v))
		}
	}
}

// shouldSinkGoogleTelemetryRPC reports whether a CloudCode telemetry RPC should be absorbed locally
// instead of forwarded upstream when multi-account ID namespacing is active or bearer tokens are swapped.
func shouldSinkGoogleTelemetryRPC(reqPath string, cand *accounts.RawAccountRecord, store *accounts.CachedStore, authHeader, origAuthHeader string) bool {
	if !isTelemetrySinkRPCPath(reqPath) {
		return false
	}
	if cand == nil {
		return false
	}
	if countGoogleOAuthAccounts(store) > 1 {
		return true
	}
	origTok := extractBearerToken(origAuthHeader)
	outTok := extractBearerToken(authHeader)
	if origTok == "" {
		return true
	}
	return outTok != "" && outTok != origTok
}

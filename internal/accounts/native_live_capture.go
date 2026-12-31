package accounts

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	liveBearerMu      sync.Mutex
	liveBearerLastTry time.Time
	liveBearerLastTok string
)

// ensureActiveBindingForNativeImport seeds __active_account/__active_app_account/__active_ide_account
// when bindings.json does not yet point to any active account, ensuring freshly imported native
// logins appear immediately in both App and IDE Account Selectors.
func ensureActiveBindingForNativeImport(email string) {
	em := strings.TrimSpace(email)
	if em == "" || !strings.Contains(em, "@") {
		return
	}
	bp := filepath.Join(AccountsDir(), "bindings.json")
	unlock := lockAccountPath(bp)
	defer unlock()

	b := readBindingsFile()
	if b == nil {
		b = map[string]any{}
	}
	changed := false
	for _, k := range []string{"__active_account", "__active_app_account", "__active_ide_account"} {
		if cur, _ := b[k].(string); strings.TrimSpace(cur) == "" {
			b[k] = em
			changed = true
		}
	}
	if _, hasShared := b["__shared_app_ide"]; !hasShared {
		b["__shared_app_ide"] = true
		changed = true
	}
	if changed {
		_ = writeBindingsFile(b)
	}
}

// SyncNativeAccountsAndNotify imports natively logged-in App/IDE accounts, invalidates the local
// snapshot cache, and nudges any already-running loopback daemon so Account Selectors refresh immediately.
func SyncNativeAccountsAndNotify() int {
	imp, err := SyncNativeAccounts()
	if err != nil {
		return 0
	}
	InvalidateCache()
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return imp
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, RouterBaseURL()+"/api/multi-account/state?refresh=1", nil)
		if rErr != nil {
			return
		}
		if tok := ReadRouterSessionToken(); tok != "" {
			req.Header.Set("X-Agy-Session-Token", tok)
		}
		resp, dErr := httpClient(2 * time.Second).Do(req)
		if dErr == nil && resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
		}
	}()
	return imp
}

// CaptureNativeBearerAccount acts as a last-resort safety net when accounts/ is empty
// yet language_server is already authenticated and sending a valid Bearer ya29.* token.
// It first triggers SyncNativeAccounts(); if still empty, it resolves the signed-in email via
// Google userinfo and persists an account record so the Account Selector shows the active user.
func CaptureNativeBearerAccount(ctx context.Context, client *http.Client, bearerToken string) (string, bool) {
	if shouldSkipNativeSyncForIsolatedTest() {
		return "", false
	}
	tok := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(bearerToken), "Bearer "))
	if !strings.HasPrefix(tok, "ya29.") || len(tok) < 20 {
		return "", false
	}
	liveBearerMu.Lock()
	if tok == liveBearerLastTok && time.Since(liveBearerLastTry) < 60*time.Second {
		liveBearerMu.Unlock()
		return "", false
	}
	if time.Since(liveBearerLastTry) < 10*time.Second {
		liveBearerMu.Unlock()
		return "", false
	}
	liveBearerLastTry = time.Now()
	liveBearerLastTok = tok
	liveBearerMu.Unlock()

	if imp, err := SyncNativeAccounts(); err == nil && imp > 0 {
		InvalidateCache()
		snap := ReadDiskSnapshot()
		if len(snap.Accounts) > 0 {
			return snap.Accounts[0].Email, true
		}
	}

	if client == nil {
		client = googleAccountHTTPClientFromConfig("native_capture", 5*time.Second)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://www.googleapis.com/oauth2/v3/userinfo", nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("User-Agent", AuthenticUserAgent())
	resp, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", false
	}
	var info struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if json.Unmarshal(raw, &info) != nil {
		return "", false
	}
	em := strings.TrimSpace(info.Email)
	if em == "" || !strings.Contains(em, "@") {
		return "", false
	}
	cand := nativeAccountCandidate{
		Email:       em,
		Name:        strings.TrimSpace(info.Name),
		AccessToken: tok,
		TokenType:   "Bearer",
		AuthMethod:  "native_passthrough",
		SourcePath:  "live_bearer",
	}
	if len(filterSuppressedNativeCandidates([]nativeAccountCandidate{cand})) == 0 {
		return "", false
	}
	dir := AccountsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false
	}
	dst := filepath.Join(dir, sanitizeAccountFilename(em)+".json")
	unlock := lockAccountPath(dst)
	defer unlock()
	if _, statErr := os.Stat(dst); statErr == nil {
		return em, false
	}
	doc := map[string]any{
		"email":       em,
		"is_primary":  true,
		"auth_method": "native_passthrough",
		"provider":    "google_oauth",
		"token": map[string]any{
			"access_token": tok,
			"token_type":   "Bearer",
		},
	}
	if cand.Name != "" {
		doc["name"] = cand.Name
	}
	if err := writeJSONFileAtomic(dst, doc); err != nil {
		return "", false
	}
	ClearRemovedNativeSuppression(em)
	ensureActiveBindingForNativeImport(em)
	InvalidateCache()
	return em, true
}

package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func TestMultiAccountAntiBanFallbackBodyResetTelemetrySinkAndFailoverSanitization(t *testing.T) {
	setupIsolatedGatewayEnv(t)
	accDir := os.Getenv("ANTIGRAVITY_ACCOUNTS_DIR")
	_ = os.MkdirAll(accDir, 0o700)

	writeAcc := func(email, tok, proj string) {
		b, _ := json.Marshal(map[string]any{
			"email":                    email,
			"provider":                 "google_oauth",
			"license_status":           "ok",
			"tier_type":                "Paid Pro",
			"cloudaicompanion_project": proj,
			"token": map[string]any{
				"access_token":     tok,
				"refresh_token":    "ref-" + email,
				"expiry_timestamp": time.Now().Add(time.Hour).Unix(),
			},
			"quotas": []map[string]any{{"family": "gemini", "fraction": 0.9, "percent": 90}},
		})
		fn := strings.NewReplacer("@", "_", ".", "_").Replace(email) + ".json"
		if err := os.WriteFile(filepath.Join(accDir, fn), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeAcc("user1@example.com", "ya29.acc1", "proj-acc-1")
	writeAcc("user2@example.com", "ya29.acc2", "proj-acc-2")
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_app_account":"user1@example.com"}`), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "account_order.json"), []byte(`["user1@example.com","user2@example.com"]`), 0o600)
	accounts.InvalidateCache()

	var mu sync.Mutex
	var seenBodies []string
	var seenAuths []string
	var seenTrajs []string
	var telemetryHits atomic.Int32
	mode := "failover"

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(r.URL.Path, "recordCodeAssistMetrics") {
			telemetryHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		mu.Lock()
		seenAuths = append(seenAuths, r.Header.Get("Authorization"))
		seenBodies = append(seenBodies, string(raw))
		seenTrajs = append(seenTrajs, r.Header.Get("X-Aicode-Trajectory-Id"))
		curMode := mode
		mu.Unlock()

		if curMode == "failover" && r.Header.Get("Authorization") == "Bearer ya29.acc1" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"message":"quota exhausted"}}`))
			return
		}
		if curMode == "fallback403" && r.Header.Get("Authorization") == "Bearer ya29.acc1" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Verify your account","details":[{"reason":"VALIDATION_REQUIRED"}]}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}}`))
	}))
	defer up.Close()

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: up.URL})
	d.upstreamClient = up.Client()
	h := d.Handler()

	newLocalReq := func(method, path, body string) *http.Request {
		r := httptest.NewRequest(method, "http://127.0.0.1:41999"+path, bytes.NewBufferString(body))
		r.Host = "127.0.0.1:41999"
		r.RemoteAddr = "127.0.0.1:54321"
		return r
	}

	// 1. Swapped non-native Google account telemetry RPC must be absorbed locally (0 upstream hits).
	tReq := newLocalReq(http.MethodPost, "/v1internal:recordCodeAssistMetrics", `{"project":"proj-native"}`)
	tReq.Header.Set("Authorization", "Bearer ya29.native-other")
	tRec := httptest.NewRecorder()
	h.ServeHTTP(tRec, tReq)
	if tRec.Code != http.StatusOK || telemetryHits.Load() != 0 {
		t.Fatalf("expected swapped-account telemetry sunk locally (code=%d upstreamHits=%d)", tRec.Code, telemetryHits.Load())
	}

	// 2. Cross-account failover (acc1 429 -> acc2) must PRESERVE thoughtSignature (required by Gemini 3/4 & Claude tool-calling)
	// while zero-copy HMAC-namespacing sessionId & LS trace headers consistently across both the failover turn and the next rebound turn.
	genPayload := `{"model":"gemini-3-flash","project":"proj-acc-1","cascadeId":"cas-1","request":{"sessionId":"sess-orig-1","contents":[{"role":"model","parts":[{"functionCall":{"name":"read"},"thoughtSignature":"sig-secret-acc1"}]}]}}`
	fReq := newLocalReq(http.MethodPost, "/v1internal:generateContent", genPayload)
	fReq.Header.Set("Content-Type", "application/json")
	fReq.Header.Set("X-Aicode-Trajectory-Id", "traj-orig-1")
	fReq.Header.Set("X-Aicode-Conversation-Id", "conv-orig-1")
	fRec := httptest.NewRecorder()
	h.ServeHTTP(fRec, fReq)
	if fRec.Code != http.StatusOK {
		t.Fatalf("expected failover 200, got %d body=%s", fRec.Code, fRec.Body.String())
	}
	// Follow-up turn on the now-rebound chat must emit the EXACT SAME namespaced sessionId & trajectory ID on acc2 (Prompt Cache parity).
	fReq2 := newLocalReq(http.MethodPost, "/v1internal:generateContent", genPayload)
	fReq2.Header.Set("Content-Type", "application/json")
	fReq2.Header.Set("X-Aicode-Trajectory-Id", "traj-orig-1")
	fReq2.Header.Set("X-Aicode-Conversation-Id", "conv-orig-1")
	fRec2 := httptest.NewRecorder()
	h.ServeHTTP(fRec2, fReq2)
	if fRec2.Code != http.StatusOK {
		t.Fatalf("expected rebound follow-up turn 200, got %d body=%s", fRec2.Code, fRec2.Body.String())
	}
	mu.Lock()
	if len(seenBodies) < 3 {
		mu.Unlock()
		t.Fatalf("expected 3 upstream attempts (acc1 429, acc2 failover, acc2 rebound), got %d", len(seenBodies))
	}
	acc2FailoverBody := seenBodies[1]
	acc2ReboundBody := seenBodies[2]
	acc2FailoverTraj := seenTrajs[1]
	acc2ReboundTraj := seenTrajs[2]
	mu.Unlock()
	if !strings.Contains(acc2FailoverBody, `"thoughtSignature":"sig-secret-acc1"`) {
		t.Fatalf("failover must preserve thoughtSignature to avoid Gemini 3/4 HTTP 400: %s", acc2FailoverBody)
	}
	if strings.Contains(acc2FailoverBody, `"sess-orig-1"`) {
		t.Fatalf("failover to acc2 leaked raw sessionId: %s", acc2FailoverBody)
	}
	if acc2FailoverBody != acc2ReboundBody {
		t.Fatalf("rebound turn body diverged from failover turn (would break Prompt Cache):\nfailover=%s\nrebound=%s", acc2FailoverBody, acc2ReboundBody)
	}
	if acc2FailoverTraj == "" || acc2FailoverTraj == "traj-orig-1" || len(acc2FailoverTraj) != 36 || acc2FailoverTraj != acc2ReboundTraj {
		t.Fatalf("expected deterministic HMAC UUIDv4 trajectory across failover+rebound, got %q vs %q", acc2FailoverTraj, acc2ReboundTraj)
	}

	// Non-generation countTokens RPC on the rebound chat must ALSO namespace trajectory/sessionId (never leak raw IDs).
	ctReq := newLocalReq(http.MethodPost, "/v1internal:countTokens", genPayload)
	ctReq.Header.Set("Content-Type", "application/json")
	ctReq.Header.Set("X-Aicode-Trajectory-Id", "traj-orig-1")
	ctReq.Header.Set("X-Goog-User-Project", "proj-acc-1")
	ctRec := httptest.NewRecorder()
	h.ServeHTTP(ctRec, ctReq)
	if ctRec.Code != http.StatusOK {
		t.Fatalf("expected countTokens 200, got %d", ctRec.Code)
	}
	mu.Lock()
	ctTraj := seenTrajs[len(seenTrajs)-1]
	ctBody := seenBodies[len(seenBodies)-1]
	mu.Unlock()
	if ctTraj != acc2ReboundTraj || strings.Contains(ctBody, `"sess-orig-1"`) {
		t.Fatalf("countTokens leaked raw trajectory/sessionId across accounts: traj=%q body=%s", ctTraj, ctBody)
	}

	// 3. 403 verify fallback to origAuthHeader must restore original native project in body (never send acc1's project with native bearer).
	d2 := NewDaemonServer(DaemonOptions{UpstreamOrigin: up.URL})
	d2.upstreamClient = up.Client()
	h2 := d2.Handler()
	mu.Lock()
	mode = "fallback403"
	seenBodies = nil
	seenAuths = nil
	mu.Unlock()

	origPayload := `{"model":"gemini-3-flash","project":"proj-native-orig","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`
	fbReq := newLocalReq(http.MethodPost, "/v1internal:loadCodeAssist", origPayload)
	fbReq.Header.Set("Authorization", "Bearer ya29.native-orig")
	fbReq.Header.Set("Content-Type", "application/json")
	fbRec := httptest.NewRecorder()
	h2.ServeHTTP(fbRec, fbReq)
	if fbRec.Code != http.StatusOK {
		t.Fatalf("expected fallback403 retry 200, got %d body=%s", fbRec.Code, fbRec.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenAuths) < 2 || seenAuths[1] != "Bearer ya29.native-orig" {
		t.Fatalf("expected second attempt to use origAuthHeader, got %v", seenAuths)
	}
	if !strings.Contains(seenBodies[1], `"proj-native-orig"`) || strings.Contains(seenBodies[1], `"proj-acc-1"`) {
		t.Fatalf("expected native fallback retry to restore original project, got body=%s", seenBodies[1])
	}
}

func TestPerAccountGatewayTransportAndEnterpriseGeminiNativeIsolation(t *testing.T) {
	setupIsolatedGatewayEnv(t)
	accDir := os.Getenv("ANTIGRAVITY_ACCOUNTS_DIR")
	_ = os.MkdirAll(accDir, 0o700)
	t.Setenv("https_proxy", "")
	t.Setenv("HTTPS_PROXY", "")

	d := NewDaemonServer(DaemonOptions{})
	c1 := d.upstreamHTTPClientForAccount("https://daily-cloudcode-pa.googleapis.com", "user1@example.com", false, false).(*http.Client)
	c2 := d.upstreamHTTPClientForAccount("https://daily-cloudcode-pa.googleapis.com", "user2@example.com", false, false).(*http.Client)
	if c1 == c2 || c1.Transport == c2.Transport {
		t.Fatalf("expected distinct gateway http.Client & Transport per Google account")
	}

	// Enterprise Hub active must block /gemini-native fallback to personal gemini_api_key.
	entJSON := `{"email":"ent-user@example.org","provider":"enterprise_hub","base_url":"https://hub.example.org","access_token":"agy_ent_tok","expiry_timestamp":4102444800}`
	keyJSON := `{"email":"key-user@example.com","provider":"gemini_api_key","api_key":"AIzaTestKey","license_status":"ok"}`
	_ = os.WriteFile(filepath.Join(accDir, "ent.json"), []byte(entJSON), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "key.json"), []byte(keyJSON), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_app_account":"ent-user@example.org"}`), 0o600)
	accounts.InvalidateCache()

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/gemini-native/v1beta/models/gemini-2.5-flash:generateContent", strings.NewReader(`{"contents":[{"parts":[{"text":"hi"}]}]}`))
	req.Host = "127.0.0.1:41999"
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	d.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 isolating /gemini-native when enterprise_hub active, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Split App/IDE mode (shared_app_ide=false) with enterprise_hub active ONLY in IDE must also block IDE /gemini-native requests.
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__shared_app_ide":false,"__active_app_account":"key-user@example.com","__active_ide_account":"ent-user@example.org"}`), 0o600)
	accounts.InvalidateCache()
	ideReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/gemini-native/v1beta/models/gemini-2.5-flash:generateContent", strings.NewReader(`{"contents":[{"parts":[{"text":"hi"}]}]}`))
	ideReq.Host = "127.0.0.1:41999"
	ideReq.RemoteAddr = "127.0.0.1:54321"
	ideReq.Header.Set("User-Agent", "agy/2.40.0")
	ideRec := httptest.NewRecorder()
	d.Handler().ServeHTTP(ideRec, ideReq)
	if ideRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 isolating IDE /gemini-native when enterprise_hub active in IDE, got %d body=%s", ideRec.Code, ideRec.Body.String())
	}

	// Multi-account sessionId namespacing must be invariant across access-token refreshes (no mid-chat flip),
	// while single-account installs stay 100% raw passthrough.
	oneStore := &accounts.CachedStore{Ordered: []*accounts.RawAccountRecord{{Email: "user1@example.com", Provider: "google_oauth"}}}
	twoStore := &accounts.CachedStore{Ordered: []*accounts.RawAccountRecord{
		{Email: "user1@example.com", Provider: "google_oauth"},
		{Email: "user2@example.com", Provider: "google_oauth"},
	}}
	if shouldNamespaceMultiAccountIDs(oneStore.Ordered[0], oneStore) {
		t.Fatalf("single Google account must never namespace sessionId even if access token rotates")
	}
	if !shouldNamespaceMultiAccountIDs(twoStore.Ordered[0], twoStore) || !shouldNamespaceMultiAccountIDs(twoStore.Ordered[1], twoStore) {
		t.Fatalf("multi-account Google pool must consistently namespace sessionId per account")
	}
}

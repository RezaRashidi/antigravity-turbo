package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func TestEnterpriseSubagentParentInheritanceAndIDETargetBind(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("REAL_HOME", tmpHome)
	cfgDir := filepath.Join(tmpHome, ".config", "antigravity")
	accDir := filepath.Join(cfgDir, "accounts")
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", accDir)

	var entHits atomic.Int32
	var googleHits atomic.Int32

	entSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/enterprise/v1internal:generateContent" {
			entHits.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"ent-subagent-ok"}]},"finishReason":"STOP"}]}}`))
	}))
	defer entSrv.Close()

	googleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		googleHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"google-leak"}]},"finishReason":"STOP"}]}}`))
	}))
	defer googleSrv.Close()

	entDoc := map[string]any{
		"email":            "enterprise-user1-1111",
		"provider":         "enterprise_hub",
		"base_url":         entSrv.URL,
		"allow_lan_http":   true,
		"access_token":     "agy_ent_secret_tok",
		"expiry_timestamp": 4102444800,
		"license_status":   "ok",
	}
	googleDoc := map[string]any{
		"email":            "personal@example.com",
		"provider":         "google_oauth",
		"access_token":     "fake-google-oauth-access-token",
		"expiry_timestamp": 4102444800,
		"license_status":   "ok",
	}
	entRaw, _ := json.Marshal(entDoc)
	googleRaw, _ := json.Marshal(googleDoc)
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-user1-1111.json"), entRaw, 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "personal@example.com.json"), googleRaw, 0o600)

	parentCID := "11111111-2222-3333-4444-555555555555"
	oldPersonalCID := "99999999-8888-7777-6666-555555555555"
	bindings := map[string]any{
		"__shared_app_ide":     false,
		"__active_account":     "personal@example.com",
		"__active_app_account": "personal@example.com",
		"__active_ide_account": "personal@example.com",
		parentCID:              map[string]any{"email": "enterprise-user1-1111", "model": "gemini-4-neon-high"},
		oldPersonalCID:         map[string]any{"email": "personal@example.com", "model": "gemini-4-neon-high"},
	}
	bindRaw, _ := json.Marshal(bindings)
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), bindRaw, 0o600)
	accounts.InvalidateCache()

	d := NewDaemonServer(DaemonOptions{
		Port:           41999,
		SessionToken:   "test-session-tok",
		UpstreamOrigin: googleSrv.URL,
	})
	h := d.Handler()

	// 1. Subagent with its own unbound cascadeId + [Message] sender=<parentCID> MUST inherit parent's enterprise_hub.
	sub1Body := `{"model":"gemini-4-neon-high","cascadeId":"aaaaaaaa-1111-2222-3333-444444444444","request":{"contents":[{"role":"user","parts":[{"text":"[Message] timestamp=2027-01-02T10:00:00Z sender=` + parentCID + ` content=check repo"}]}]}}`
	req1 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:generateContent", strings.NewReader(sub1Body))
	req1.Host = "127.0.0.1:41999"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), "ent-subagent-ok") {
		t.Fatalf("sender-linked subagent failed: code=%d body=%s", rec1.Code, rec1.Body.String())
	}
	if googleHits.Load() != 0 {
		t.Fatalf("sender-linked subagent leaked %d request(s) to personal Google upstream", googleHits.Load())
	}

	// 2. Subagent linked via on-disk .system_generated/subagents/<sub2>.json MUST inherit parent's enterprise_hub.
	sub2CID := "bbbbbbbb-1111-2222-3333-444444444444"
	subMetaDir := filepath.Join(tmpHome, ".gemini", "antigravity", "brain", parentCID, ".system_generated", "subagents")
	if err := os.MkdirAll(subMetaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(subMetaDir, sub2CID+".json"), []byte(`{"state":"RUNNING"}`), 0o600)
	subagentParentMu.Lock()
	clear(subagentParentCache)
	subagentParentMu.Unlock()

	sub2Body := `{"model":"gemini-4-neon-high","cascadeId":"` + sub2CID + `","request":{"contents":[{"role":"user","parts":[{"text":"run research task"}]}]}}`
	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:generateContent", strings.NewReader(sub2Body))
	req2.Host = "127.0.0.1:41999"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "ent-subagent-ok") {
		t.Fatalf("brain-linked subagent failed: code=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if googleHits.Load() != 0 {
		t.Fatalf("brain-linked subagent leaked %d request(s) to personal Google upstream", googleHits.Load())
	}

	// 3. IDE dropdown bind with target="ide" + rememberDefault=true MUST update __active_ide_account (not only app).
	bindPayload := `{"cascadeId":"ide-main-chat-1","email":"enterprise-user1-1111","model":"gemini-4-neon-high","rememberDefault":true,"target":"ide"}`
	reqBind := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/api/multi-account/bind", bytes.NewBufferString(bindPayload))
	reqBind.Host = "127.0.0.1:41999"
	reqBind.Header.Set("Content-Type", "application/json")
	reqBind.Header.Set("X-Agy-Session-Token", "test-session-tok")
	recBind := httptest.NewRecorder()
	h.ServeHTTP(recBind, reqBind)
	if recBind.Code != http.StatusOK {
		t.Fatalf("IDE bind failed: code=%d body=%s", recBind.Code, recBind.Body.String())
	}
	snap := accounts.GetCachedStore().Snapshot
	if snap.ActiveIde != "enterprise-user1-1111" {
		t.Fatalf("expected ActiveIde=enterprise-user1-1111 after IDE bind, got %q (ActiveApp=%q)", snap.ActiveIde, snap.ActiveApp)
	}
	if snap.ActiveApp != "personal@example.com" {
		t.Fatalf("expected ActiveApp preserved as personal@example.com in split mode, got %q", snap.ActiveApp)
	}

	// 4. Active IDE=enterprise_hub: incidental mention of oldPersonalCID in prompt text MUST NOT hijack out of enterprise_hub.
	sub3Body := `{"model":"gemini-4-neon-high","request":{"contents":[{"role":"user","parts":[{"text":"summary referencing old chat ` + oldPersonalCID + `"}]}]}}`
	req3 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:generateContent", strings.NewReader(sub3Body))
	req3.Host = "127.0.0.1:41999"
	req3.Header.Set("User-Agent", "antigravity-ide/2.43.1")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK || !strings.Contains(rec3.Body.String(), "ent-subagent-ok") {
		t.Fatalf("IDE enterprise subagent hijacked or failed: code=%d body=%s", rec3.Code, rec3.Body.String())
	}
	if googleHits.Load() != 0 {
		t.Fatalf("CRITICAL: heuristic body scan leaked %d request(s) to personal Google upstream", googleHits.Load())
	}
	if entHits.Load() != 3 {
		t.Fatalf("expected 3 enterprise hits, got %d", entHits.Load())
	}
}

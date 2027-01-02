package enterprise

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnterpriseAuxiliarySubagentRPCsAndWebSearchModelFallback(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	up := &mockUpstream{}
	hub, _ := setupTestHub(t, up)
	ctx := context.Background()

	if _, err := hub.Store().CreateUser(ctx, CreateUserInput{
		Username: "alice", DisplayName: "Alice", Password: "AlicePassword!2026", UseBaseline: true,
	}); err != nil {
		t.Fatal(err)
	}
	h := hub.Handler()

	// Issue real client token via auth login endpoint.
	loginBody := `{"username":"alice","password":"AlicePassword!2026","issue_token":true,"device_info":"Linux"}`
	reqLogin := httptest.NewRequest(http.MethodPost, "https://hub.example.org/enterprise/api/auth/login", strings.NewReader(loginBody))
	reqLogin.Header.Set("Content-Type", "application/json")
	reqLogin.Header.Set("Origin", "https://hub.example.org")
	reqLogin.RemoteAddr = "198.51.100.10:54321"
	recLogin := httptest.NewRecorder()
	h.ServeHTTP(recLogin, reqLogin)
	if recLogin.Code != http.StatusOK {
		t.Fatalf("client login failed: %d %s", recLogin.Code, recLogin.Body.String())
	}
	var loginRes struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(recLogin.Body.Bytes(), &loginRes); err != nil || loginRes.Token == "" {
		t.Fatalf("expected issued token, got err=%v body=%s", err, recLogin.Body.String())
	}
	rawTok := loginRes.Token

	// 1. All allowlisted auxiliary subagent RPCs forward cleanly via upstream pool.
	auxRPCs := []string{
		"/enterprise/v1internal:searchSnippets",
		"/enterprise/v1internal:fetchFromTrawlerCache",
		"/enterprise/v1internal:checkUrlAntivirus",
		"/enterprise/v1internal:checkUrlDenylist",
		"/enterprise/v1internal:rewriteUri",
		"/enterprise/v1internal:lookupMedia",
		"/enterprise/v1internal:uploadMedia",
		"/enterprise/v1internal:listModelConfigs",
	}
	for _, p := range auxRPCs {
		req := httptest.NewRequest(http.MethodPost, "https://hub.example.org"+p, strings.NewReader(`{"url":"https://example.org"}`))
		req.Header.Set("Authorization", "Bearer "+rawTok)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s expected 200, got %d body=%s", p, rec.Code, rec.Body.String())
		}
		wantUp := strings.TrimPrefix(p, "/enterprise")
		up.mu.Lock()
		gotPath := up.lastReq.Path
		up.mu.Unlock()
		if gotPath != wantUp {
			t.Fatalf("%s expected upstream path %q, got %q", p, wantUp, gotPath)
		}
	}

	// 2. Fail-closed checks: GET -> 405, invalid JSON -> 400, unauth -> 401, unknown RPC -> 404.
	reqGet := httptest.NewRequest(http.MethodGet, "https://hub.example.org/enterprise/v1internal:searchSnippets", nil)
	reqGet.Header.Set("Authorization", "Bearer "+rawTok)
	recGet := httptest.NewRecorder()
	h.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET auxiliary RPC, got %d", recGet.Code)
	}

	reqBad := httptest.NewRequest(http.MethodPost, "https://hub.example.org/enterprise/v1internal:checkUrlDenylist", bytes.NewBufferString(`{"url":`))
	reqBad.Header.Set("Authorization", "Bearer "+rawTok)
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on malformed JSON auxiliary RPC, got %d", recBad.Code)
	}

	reqUnauth := httptest.NewRequest(http.MethodPost, "https://hub.example.org/enterprise/v1internal:fetchFromTrawlerCache", strings.NewReader(`{}`))
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated auxiliary RPC, got %d", recUnauth.Code)
	}

	reqUnknown := httptest.NewRequest(http.MethodPost, "https://hub.example.org/enterprise/v1internal:nonExistentSubagentRpc", strings.NewReader(`{}`))
	reqUnknown.Header.Set("Authorization", "Bearer "+rawTok)
	recUnknown := httptest.NewRecorder()
	h.ServeHTTP(recUnknown, reqUnknown)
	if recUnknown.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on unknown RPC, got %d", recUnknown.Code)
	}

	// 3. filterAuthenticCatalogJSON keeps webSearchModelIds non-empty by falling back to firstAllowed.
	rawCatalog := []byte(`{
		"models": {
			"gemini-4-neon-high": {"displayName": "Gemini 4 Neon"},
			"gemini-3.5-flash-lite": {"displayName": "Flash Lite"}
		},
		"webSearchModelIds": ["gemini-3.5-flash-lite"],
		"commitMessageModelIds": ["gemini-3.5-flash-lite"]
	}`)
	filtered, ok := filterAuthenticCatalogJSON(rawCatalog, UserQuotaSnapshot{
		AllowedModels: []string{"gemini-4-neon-high"},
	})
	if !ok {
		t.Fatalf("filterAuthenticCatalogJSON returned ok=false")
	}
	var doc map[string]any
	if err := json.Unmarshal(filtered, &doc); err != nil {
		t.Fatal(err)
	}
	ws, _ := doc["webSearchModelIds"].([]any)
	if len(ws) != 1 || ws[0] != "gemini-4-neon-high" {
		t.Fatalf("expected webSearchModelIds fallback to [gemini-4-neon-high], got %#v", doc["webSearchModelIds"])
	}
}

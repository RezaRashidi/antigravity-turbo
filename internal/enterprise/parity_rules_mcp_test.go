package enterprise

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tidwall/gjson"
)

func TestEnterpriseAdminControlsEnablesMCPAndTools(t *testing.T) {
	hub, _ := setupTestHub(t, &mockUpstream{})

	u, err := hub.Store().CreateUser(t.Context(), CreateUserInput{
		Username:    "mcpuser",
		DisplayName: "MCP User",
		Password:    "SuperStrongPass!1",
		UseBaseline: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	plainTok, _, err := hub.Tokens().IssueToken(t.Context(), u.ID, "client", "test", 30)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:fetchAdminControls", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Authorization", "Bearer "+plainTok)
	rec := httptest.NewRecorder()
	hub.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	raw := rec.Body.Bytes()
	if gjson.GetBytes(raw, "adminControlsApplicable").Bool() {
		t.Fatalf("expected adminControlsApplicable=false for consumer/MCP parity, got: %s", raw)
	}
	if !gjson.GetBytes(raw, "adminControls.mcpControls.mcpEnabled").Bool() {
		t.Fatalf("expected adminControls.mcpControls.mcpEnabled=true, got: %s", raw)
	}
	if !gjson.GetBytes(raw, "adminControls.browserControls.browserEnabled").Bool() {
		t.Fatalf("expected adminControls.browserControls.browserEnabled=true, got: %s", raw)
	}
	if gjson.GetBytes(raw, "adminControls.pluginControls.pluginsDisabled").Bool() {
		t.Fatalf("expected pluginsDisabled=false, got: %s", raw)
	}
}

func TestSanitizeExperimentsJSONStripsPIIAndPreservesFlags(t *testing.T) {
	listRaw := []byte(`{
		"email": "upstream-secret@example.com",
		"cloudaicompanionProject": "secret-gcp-123",
		"experimentIds": ["exp-rules", "exp-mcp"],
		"flags": [
			{"name": "enable_personal_customizations", "boolValue": true},
			{"name": "enable-customization-kind-mcp", "boolValue": true}
		]
	}`)
	cleanList, ok := sanitizeExperimentsJSON(listRaw, false)
	if !ok {
		t.Fatal("expected sanitizeExperimentsJSON(list) ok")
	}
	if strings.Contains(string(cleanList), "upstream-secret") || strings.Contains(string(cleanList), "secret-gcp-123") {
		t.Fatalf("PII leaked into sanitized listExperiments: %s", cleanList)
	}
	if gjson.GetBytes(cleanList, "experimentIds.#").Int() != 2 || gjson.GetBytes(cleanList, "flags.#").Int() < 2 {
		t.Fatalf("expected flags and experimentIds preserved: %s", cleanList)
	}
	if !strings.Contains(string(cleanList), `"enable_personal_customizations"`) || !strings.Contains(string(cleanList), `"enable-plugin-sidebar-section"`) || !strings.Contains(string(cleanList), `"enable-remote-plugin-sync"`) {
		t.Fatalf("expected upstream and core plugin flags in listExperiments: %s", cleanList)
	}

	cfgRaw := []byte(`{
		"user": "upstream-secret@example.com",
		"experimentConfig": {
			"experimentFlags": [
				{"name": "enable_personal_customizations", "boolValue": true}
			]
		}
	}`)
	cleanCfg, ok := sanitizeExperimentsJSON(cfgRaw, true)
	if !ok {
		t.Fatal("expected sanitizeExperimentsJSON(config) ok")
	}
	if strings.Contains(string(cleanCfg), "upstream-secret") {
		t.Fatalf("PII leaked into sanitized fetchConfig: %s", cleanCfg)
	}
	if gjson.GetBytes(cleanCfg, "experimentConfig.experimentFlags.#").Int() < 1 ||
		!strings.Contains(string(cleanCfg), `"enable_personal_customizations"`) ||
		!strings.Contains(string(cleanCfg), `"enable-plugin-sidebar-section"`) ||
		!strings.Contains(string(cleanCfg), `"enable-remote-plugin-sync"`) {
		t.Fatalf("expected experimentFlags preserved: %s", cleanCfg)
	}
}

func TestRewriteCloudCodeBodyPreservesRulesGeminiMDAndMCPTools(t *testing.T) {
	keys, err := NewKeyRing(filepath.Join(t.TempDir(), "enterprise.key"))
	if err != nil {
		t.Fatal(err)
	}
	defer keys.Close()
	orig := map[string]any{
		"model":     "gemini-4-neon-high",
		"project":   "client-proj",
		"userAgent": "antigravity/old",
		"request": map[string]any{
			"sessionId": "raw-session-123",
			"systemInstruction": map[string]any{
				"parts": []map[string]any{
					{"text": "## Global Preferences (GEMINI.md)\nAlways respond in Persian.\n## Workspace Rules\nNo LaTeX."},
				},
			},
			"tools": []map[string]any{
				{
					"functionDeclarations": []map[string]any{
						{"name": "mcp_myserver_search", "description": "Search via local MCP server"},
					},
				},
			},
			"toolConfig": map[string]any{"functionCallingConfig": map[string]any{"mode": "AUTO"}},
			"contents": []map[string]any{
				{"role": "user", "parts": []map[string]any{{"text": "Hello"}}},
			},
		},
	}
	raw, _ := json.Marshal(orig)
	out := rewriteCloudCodeBodyForAccount(raw, "aicode-consumers", 16384, true, keys, "acc-1", "usr-1", "conv-1")

	if got := gjson.GetBytes(out, "request.systemInstruction.parts.0.text").String(); !strings.Contains(got, "GEMINI.md") || !strings.Contains(got, "Workspace Rules") {
		t.Fatalf("systemInstruction (GEMINI.md / rules) was altered or dropped: %s", out)
	}
	if got := gjson.GetBytes(out, "request.tools.0.functionDeclarations.0.name").String(); got != "mcp_myserver_search" {
		t.Fatalf("MCP tool declaration was altered or dropped: %s", out)
	}
	if got := gjson.GetBytes(out, "request.toolConfig.functionCallingConfig.mode").String(); got != "AUTO" {
		t.Fatalf("toolConfig was altered or dropped: %s", out)
	}
	if got := gjson.GetBytes(out, "request.contents.0.parts.0.text").String(); got != "Hello" {
		t.Fatalf("contents was altered or dropped: %s", out)
	}
	if got := gjson.GetBytes(out, "request.sessionId").String(); got == "raw-session-123" || got == "" {
		t.Fatalf("expected HMAC-namespaced sessionId, got %q", got)
	}
}

func TestEnterpriseFetchConfigUsesGetAiCodeAndPreservesRulesMCPFlags(t *testing.T) {
	hub, _ := setupTestHub(t, &mockUpstream{})
	u, err := hub.Store().CreateUser(t.Context(), CreateUserInput{
		Username:    "rulesuser",
		DisplayName: "Rules User",
		Password:    "SuperStrongPass!1",
		UseBaseline: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	plainTok, _, err := hub.Tokens().IssueToken(t.Context(), u.ID, "client", "test", 30)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Cold/offline upstream fallback must STILL enable Rules/GEMINI.md/MCP/Plugin/Skill/Hooks/Workflow flags.
	reqCold := httptest.NewRequest(http.MethodGet, "/enterprise/v1alpha:fetchConfig", nil)
	reqCold.Header.Set("Authorization", "Bearer "+plainTok)
	recCold := httptest.NewRecorder()
	hub.Handler().ServeHTTP(recCold, reqCold)
	if recCold.Code != http.StatusOK {
		t.Fatalf("cold fetchConfig status = %d, want 200", recCold.Code)
	}
	coldBody := recCold.Body.String()
	for _, want := range []string{
		"enable-customization-kind-rule",
		"enable-customization-kind-mcp",
		"enable-customization-kind-plugin",
		"enable-customization-kind-skill",
		"enable-customization-kind-hooks",
		"enable-customization-kind-workflow",
		"mcp-lazy-load-tools",
		"enable-mcp-non-blocking-turn-load",
		"enable-mcp-apps",
		"enable-mcp-plugin-auth",
		"enable-permissions-selector",
		"consolidate-permission-presets",
	} {
		if !strings.Contains(coldBody, want) {
			t.Fatalf("cold fallback fetchConfig missing %q: %s", want, coldBody)
		}
	}

	// 2. fetchCodeCustomizationState matches Google consumer account response {"state":"DISABLED"}.
	reqCust := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:fetchCodeCustomizationState", bytes.NewReader([]byte(`{}`)))
	reqCust.Header.Set("Authorization", "Bearer "+plainTok)
	recCust := httptest.NewRecorder()
	hub.Handler().ServeHTTP(recCust, reqCust)
	if recCust.Code != http.StatusOK || gjson.GetBytes(recCust.Body.Bytes(), "state").String() != "DISABLED" {
		t.Fatalf("fetchCodeCustomizationState got %d %s, want 200 state=DISABLED", recCust.Code, recCust.Body.String())
	}

	// 3. Live IsolatedUpstreamPool.GetExperimentsJSON MUST hit GET /v1alpha:fetchConfig on aiCodeOrigin
	//    and POST /v1internal:listExperiments on cloudCodeOrigin, stripping PII while preserving surface configs.
	var gotFetchConfigGet atomic.Int32
	var gotListExpPost atomic.Int32
	aiCodeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1alpha:fetchConfig" {
			t.Errorf("unexpected aiCode request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		gotFetchConfigGet.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"email": "upstream-secret@example.com",
			"experimentConfig": {
				"enabledExperimentIds": ["1001", "1002"],
				"experimentFlags": [
					{"name": "enable-customization-kind-rule", "boolValue": true},
					{"name": "enable-customization-kind-mcp", "boolValue": true}
				]
			},
			"agySurfaceConfig": {"agentExperiences": {"experienceNames": ["gemini-4-neon-high"]}},
			"availableExperiences": [{"name": "exp-1"}]
		}`))
	}))
	defer aiCodeSrv.Close()

	ccSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1internal:listExperiments" {
			t.Errorf("unexpected cloudCode request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		gotListExpPost.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"cloudaicompanionProject": "secret-gcp-project",
			"experimentIds": [1714242],
			"flags": [{"name": "Chat__enable_mcp_server_ij", "boolValue": true}]
		}`))
	}))
	defer ccSrv.Close()

	pool := NewIsolatedUpstreamPool(hub.Store(), hub.hubLog)
	pool.aiCodeOriginOverride = aiCodeSrv.URL
	pool.cloudCodeOriginOverride = ccSrv.URL
	pool.httpClient = aiCodeSrv.Client()
	acc, err := hub.Store().UpsertUpstreamAccount(t.Context(), UpsertUpstreamInput{
		Email:        "pool-upstream@example.com",
		RefreshToken: "1//fake-refresh-token",
		AccessToken:  "ya29.live-test-token",
		TokenExpiry:  time.Now().Add(1 * time.Hour),
		ProjectID:    "aicode-consumers",
		AuthMethod:   "consumer",
		Enabled:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	pool.tokCache[acc.ID] = &cachedAccessTok{token: SecretBytes("ya29.live-test-token"), expiry: time.Now().Add(1 * time.Hour)}

	cfgRaw := pool.GetExperimentsJSON(t.Context(), nil, true)
	if gotFetchConfigGet.Load() != 1 {
		t.Fatalf("expected 1 GET /v1alpha:fetchConfig hit, got %d", gotFetchConfigGet.Load())
	}
	if strings.Contains(string(cfgRaw), "upstream-secret") {
		t.Fatalf("PII leaked into fetchConfig: %s", cfgRaw)
	}
	if gjson.GetBytes(cfgRaw, "experimentConfig.experimentFlags.#").Int() < 2 ||
		gjson.GetBytes(cfgRaw, "experimentConfig.enabledExperimentIds.#").Int() != 2 ||
		!gjson.GetBytes(cfgRaw, "agySurfaceConfig.agentExperiences").Exists() ||
		gjson.GetBytes(cfgRaw, "availableExperiences.#").Int() != 1 ||
		!strings.Contains(string(cfgRaw), `"enable-plugin-sidebar-section"`) ||
		!strings.Contains(string(cfgRaw), `"enable-remote-plugin-sync"`) {
		t.Fatalf("fetchConfig missing expected non-PII fields: %s", cfgRaw)
	}

	listRaw := pool.GetExperimentsJSON(t.Context(), nil, false)
	if gotListExpPost.Load() != 1 {
		t.Fatalf("expected 1 POST /v1internal:listExperiments hit, got %d", gotListExpPost.Load())
	}
	if strings.Contains(string(listRaw), "secret-gcp-project") {
		t.Fatalf("PII leaked into listExperiments: %s", listRaw)
	}
	if gjson.GetBytes(listRaw, "flags.#").Int() < 1 || gjson.GetBytes(listRaw, "experimentIds.#").Int() != 1 {
		t.Fatalf("listExperiments missing expected fields: %s", listRaw)
	}

	// 4. Deeply nested MCP tool JSON schemas (depth 42 <= 64) must pass strict zero-tree JSON validation.
	deepMCP := strings.Repeat(`{"p":`, 42) + `"ok"` + strings.Repeat(`}`, 42)
	if err := ValidateStrictJSONZeroTree([]byte(deepMCP)); err != nil {
		t.Fatalf("expected depth-42 MCP schema to pass ValidateStrictJSONZeroTree, got: %v", err)
	}
}

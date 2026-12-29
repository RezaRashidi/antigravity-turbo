package enterprise

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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
	if gjson.GetBytes(cleanList, "flags.#").Int() != 2 || gjson.GetBytes(cleanList, "experimentIds.#").Int() != 2 {
		t.Fatalf("expected flags and experimentIds preserved: %s", cleanList)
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
	if gjson.GetBytes(cleanCfg, "experimentConfig.experimentFlags.#").Int() != 1 {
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

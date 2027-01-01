package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func TestCodexSubagentRoutingAndSchemaSanitization(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	cfgDir := filepath.Join(tmp, ".config", "antigravity")
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(cfgDir, "accounts"))
	accDir := accounts.AccountsDir()
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}

	var gotCodexReq map[string]any
	var googleHits int
	codexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotCodexReq = body
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"codex-subagent-ok\"}\n\n"))
		_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":10,\"output_tokens\":4}}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer codexSrv.Close()

	googleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		googleHits++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid model"}}`))
	}))
	defer googleSrv.Close()

	// Active default account is Google, while Codex is a secondary account.
	_ = os.WriteFile(filepath.Join(accDir, "user1@example.com.json"), []byte(`{
		"email":"user1@example.com",
		"provider":"google_oauth",
		"access_token":"tok-google-1",
		"license_status":"ok"
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "codex-user1.json"), []byte(`{
		"email":"codex-user1",
		"provider":"codex_oauth",
		"access_token":"tok-codex-1",
		"base_url":"`+codexSrv.URL+`",
		"available_models":["gpt-6.3-astra","gpt-6.2-sol"],
		"license_status":"ok"
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{
		"__active_default_account":"user1@example.com",
		"__active_app_account":"user1@example.com"
	}`), 0o600)
	accounts.InvalidateCache()
	defer accounts.InvalidateCache()

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: googleSrv.URL})
	// Simulate brand-new unbound child subagent cascadeId invoking Codex placeholder MODEL_PLACEHOLDER_M1452 (High)
	// with Antigravity thinkingLevel="THINKING_LEVEL_HIGH", property-less OBJECT tool schemas, and an orphan tool_result.
	longCallID := "call_" + strings.Repeat("x", 80)
	reqPayload := map[string]any{
		"model": "MODEL_PLACEHOLDER_M1452",
		"request": map[string]any{
			"cascadeId": "subagent-child-unbound-999",
			"systemInstruction": map[string]any{
				"parts": []any{map[string]any{"text": "You are a subagent."}},
			},
			"generationConfig": map[string]any{
				"thinkingConfig": map[string]any{
					"thinkingLevel": "THINKING_LEVEL_HIGH",
				},
			},
			"tools": []any{
				map[string]any{
					"functionDeclarations": []any{
						map[string]any{
							"name":        "list_plugin_accounts",
							"description": "List accounts",
							"parameters":  map[string]any{"type": "OBJECT"},
						},
						map[string]any{
							"name":        "call_mcp_tool",
							"description": "Call MCP",
							"parameters": map[string]any{
								"type": "OBJECT",
								"properties": map[string]any{
									"Arguments": map[string]any{"type": "OBJECT", "nullable": true},
									"Tags":      map[string]any{"type": "ARRAY"},
								},
								"required": []any{"Arguments", "NonExistentField"},
							},
						},
					},
				},
			},
			"contents": []any{
				map[string]any{
					"role": "user",
					"parts": []any{
						map[string]any{
							"functionResponse": map[string]any{
								"id":       "orphan_call_42",
								"name":     "read_file",
								"response": map[string]any{"content": "hello"},
							},
						},
					},
				},
				map[string]any{
					"role": "model",
					"parts": []any{
						map[string]any{
							"functionCall": map[string]any{
								"id":   longCallID,
								"name": "list_plugin_accounts",
								"args": map[string]any{},
							},
						},
					},
				},
				map[string]any{
					"role": "user",
					"parts": []any{
						map[string]any{
							"functionResponse": map[string]any{
								"id":       longCallID,
								"name":     "list_plugin_accounts",
								"response": map[string]any{"ok": true},
							},
						},
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(reqPayload)
	req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(raw))
	req.Host = "127.0.0.1:41999"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Antigravity-Subagent", "1")
	w := httptest.NewRecorder()
	d.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK routed to Codex, got %d: %s", w.Code, w.Body.String())
	}
	if googleHits != 0 {
		t.Fatalf("Codex placeholder M1452 must NEVER hit Google CloudCode, got %d Google hits", googleHits)
	}
	if gotCodexReq == nil {
		t.Fatalf("expected request forwarded to Codex upstream")
	}
	if gotCodexReq["model"] != "gpt-6.3-astra" {
		t.Fatalf("expected resolved Codex model gpt-6.3-astra, got %v", gotCodexReq["model"])
	}
	// Verify reasoning.effort was normalized ("high", NOT "thinking_level_high").
	reas, _ := gotCodexReq["reasoning"].(map[string]any)
	if reas["effort"] != "high" {
		t.Fatalf("expected normalized reasoning.effort=high, got %+v", reas)
	}
	// Verify strict OpenAI JSON Schema on all tools.
	tools, _ := gotCodexReq["tools"].([]any)
	if len(tools) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(tools))
	}
	t0, _ := tools[0].(map[string]any)
	p0, _ := t0["parameters"].(map[string]any)
	if _, ok := p0["properties"].(map[string]any); !ok {
		t.Fatalf("expected list_plugin_accounts parameters.properties map, got %+v", p0)
	}
	t1, _ := tools[1].(map[string]any)
	p1, _ := t1["parameters"].(map[string]any)
	props1, _ := p1["properties"].(map[string]any)
	argSchema, _ := props1["Arguments"].(map[string]any)
	if _, ok := argSchema["properties"].(map[string]any); !ok {
		t.Fatalf("expected nested Arguments object to have properties:{}, got %+v", argSchema)
	}
	if _, hasNull := argSchema["nullable"]; hasNull {
		t.Fatalf("expected nullable stripped from schema, got %+v", argSchema)
	}
	tagsSchema, _ := props1["Tags"].(map[string]any)
	if _, ok := tagsSchema["items"].(map[string]any); !ok {
		t.Fatalf("expected ARRAY schema to have items:{}, got %+v", tagsSchema)
	}
	reqFields, _ := p1["required"].([]any)
	if len(reqFields) != 1 || reqFields[0] != "Arguments" {
		t.Fatalf("expected invalid required key stripped, got %+v", reqFields)
	}
	// Verify orphan functionResponse converted to user message, and long call_id shortened <= 64 and paired!
	inputs, _ := gotCodexReq["input"].([]any)
	var fcID, fcoID string
	for _, item := range inputs {
		im, _ := item.(map[string]any)
		switch im["type"] {
		case "function_call":
			fcID, _ = im["call_id"].(string)
		case "function_call_output":
			fcoID, _ = im["call_id"].(string)
			if fcoID == "orphan_call_42" {
				t.Fatalf("orphan tool_result must not be emitted as function_call_output")
			}
		}
	}
	if fcID == "" || fcID != fcoID || len(fcID) > 64 {
		t.Fatalf("expected matched <=64-char call_id, got fc=%q fco=%q (len=%d)", fcID, fcoID, len(fcID))
	}
}

func TestCodex400EffortDowngradeAndEnterpriseIsolation(t *testing.T) {
	// 1. Enterprise isolation: resolveAccountForModelPlaceholder must NEVER reroute enterprise_hub.
	entRec := &accounts.RawAccountRecord{Email: "ent-user@example.org", Provider: "enterprise_hub"}
	codexRec := &accounts.RawAccountRecord{Email: "codex-user1", Provider: "codex_oauth"}
	cs := &accounts.CachedStore{Ordered: []*accounts.RawAccountRecord{entRec, codexRec}}
	if got := resolveAccountForModelPlaceholder(cs, "MODEL_PLACEHOLDER_M1452", entRec); got != entRec {
		t.Fatalf("enterprise_hub must never be rerouted to personal Codex account")
	}

	// 2. HTTP 400 xhigh effort downgrade retry on Codex Responses API.
	var seenEfforts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if reas, ok := body["reasoning"].(map[string]any); ok {
			if ef, _ := reas["effort"].(string); ef != "" {
				seenEfforts = append(seenEfforts, ef)
			}
		}
		if len(seenEfforts) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported value: 'xhigh' for reasoning.effort"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"downgraded-ok\"}\n\n"))
		_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	adapter := &OpenAIAdapter{Client: srv.Client(), Name: "codex"}
	var gotText string
	_, err := adapter.StreamGenerate(t.Context(), AccountRef{
		Email:       "codex-user1",
		Provider:    "codex",
		APIType:     "codex",
		BaseURL:     srv.URL,
		AccessToken: "tok",
	}, GenerateRequest{
		Model:           "gpt-5.4-mini",
		ReasoningEffort: "THINKING_LEVEL_XHIGH",
		Messages:        []Message{{Role: "user", Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, func(c StreamChunk) error {
		gotText += c.Text
		return nil
	})
	if err != nil {
		t.Fatalf("expected xhigh->high 400 retry to succeed, got %v", err)
	}
	if gotText != "downgraded-ok" || len(seenEfforts) != 2 || seenEfforts[0] != "xhigh" || seenEfforts[1] != "high" {
		t.Fatalf("expected efforts [xhigh high] and downgraded-ok, got efforts=%v text=%q", seenEfforts, gotText)
	}
}

package enterprise

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEnterprisePluginFlagsAndRemoteEndpoints(t *testing.T) {
	// 1. sanitizeExperimentsJSON forces plugin sidebar ON and remote plugin sync OFF.
	liveRaw := []byte(`{"experimentConfig":{"experimentFlags":[{"name":"enable-remote-plugin-sync","boolValue":true},{"name":"enable-plugin-sidebar-section","boolValue":false}]}}`)
	clean, ok := sanitizeExperimentsJSON(liveRaw, true)
	if !ok {
		t.Fatal("expected sanitizeExperimentsJSON(fetchConfig) ok")
	}
	var doc map[string]any
	if err := json.Unmarshal(clean, &doc); err != nil {
		t.Fatal(err)
	}
	flags := map[string]bool{}
	for _, it := range doc["experimentConfig"].(map[string]any)["experimentFlags"].([]any) {
		m := it.(map[string]any)
		if b, okB := m["boolValue"].(bool); okB {
			flags[m["name"].(string)] = b
		}
	}
	if !flags["enable-plugin-sidebar-section"] || flags["enable-remote-plugin-sync"] {
		t.Fatalf("unexpected plugin flags after sanitize: sidebar=%v remoteSync=%v", flags["enable-plugin-sidebar-section"], flags["enable-remote-plugin-sync"])
	}

	// 2. defaultEnterpriseListExperimentsPayload includes both flags with exact bool values.
	listDoc := defaultEnterpriseListExperimentsPayload()
	listFlags := map[string]bool{}
	for _, it := range listDoc["flags"].([]map[string]any) {
		if b, okB := it["boolValue"].(bool); okB {
			listFlags[it["name"].(string)] = b
		}
	}
	if !listFlags["enable-plugin-sidebar-section"] || listFlags["enable-remote-plugin-sync"] {
		t.Fatalf("unexpected default listExperiments flags: sidebar=%v remoteSync=%v", listFlags["enable-plugin-sidebar-section"], listFlags["enable-remote-plugin-sync"])
	}

	// 3. Remote plugin RPCs return 200 OK instead of 404 unsupported_rpc.
	hub, _ := setupTestHub(t, &mockUpstream{})
	cfg := hub.GetConfig()
	user := &User{ID: "u1", Username: "user1"}
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/enterprise/v1alpha/remote:listPlugins", `"plugins":[]`},
		{"/enterprise/v1alpha/remote:listPluginInstallations", `"installations":[]`},
		{"/enterprise/v1alpha/remote:listProjects", `"projects":[]`},
		{"/enterprise/v1alpha/remote:listConversations", `"conversations":[]`},
		{"/enterprise/v1alpha/remote:watchTopics", `{}`},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader([]byte(`{}`)))
		rec := httptest.NewRecorder()
		if !hub.tryServeSyntheticOrTelemetryRPC(rec, req, cfg, user) {
			t.Fatalf("expected synthetic handler to match %s", tc.path)
		}
		if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(tc.want)) {
			t.Fatalf("%s: got %d %s, want %s", tc.path, rec.Code, rec.Body.String(), tc.want)
		}
	}
}

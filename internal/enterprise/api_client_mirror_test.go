package enterprise

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
)

func createTestHubAndClientToken(t *testing.T, allowedModels []string) (*Hub, http.Handler, string) {
	t.Helper()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	h, err := NewHub(context.Background(), HubOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	t.Cleanup(func() { _ = h.Shutdown(context.Background()) })

	cfg := h.GetConfig()
	cfg.OrgName = "Example Corp"
	cfg.Baseline.DefaultAllowedModels = allowedModels
	if err := h.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	if _, err := h.store.CreateUser(context.Background(), CreateUserInput{
		Username:      "alice",
		DisplayName:   "Alice Example",
		Password:      "AlicePassword!2026",
		UseBaseline:   false,
		AllowedModels: allowedModels,
		MaxConcurrent: 4,
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	handler := h.Handler()
	loginReq := httptest.NewRequest(http.MethodPost, "https://hub.example.org/enterprise/api/auth/login", strings.NewReader(`{"username":"alice","password":"AlicePassword!2026","issue_token":true,"device_info":"Linux"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "https://hub.example.org")
	loginReq.RemoteAddr = "198.51.100.10:54321"
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("client login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var loginRes struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginRes); err != nil || !strings.HasPrefix(loginRes.Token, "agy_ent_") {
		t.Fatalf("expected agy_ent_ token, got err=%v body=%s", err, loginRec.Body.String())
	}
	return h, handler, loginRes.Token
}

func TestEnterpriseHub_V1MainAndParityRPCs(t *testing.T) {
	allowed := []string{"gemini-4-hydrogen-high", "claude-opus-5-5-high"}
	_, handler, tok := createTestHubAndClientToken(t, allowed)

	doRPC := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. /enterprise/v1main:fetchAvailableModels with cold catalog returns rich fallback filtered by AllowedModels.
	rec := doRPC(http.MethodPost, "/enterprise/v1main:fetchAvailableModels", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1main:fetchAvailableModels expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var cat struct {
		DefaultAgentModelID string                    `json:"defaultAgentModelId"`
		Models              map[string]map[string]any `json:"models"`
		AgentModelSorts     []map[string]any          `json:"agentModelSorts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cat); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if len(cat.Models) != 2 {
		t.Fatalf("expected 2 allowed models in cold fallback catalog, got %d: %v", len(cat.Models), cat.Models)
	}
	if cat.DefaultAgentModelID == "" || cat.Models[cat.DefaultAgentModelID] == nil {
		t.Fatalf("expected valid defaultAgentModelId, got %q", cat.DefaultAgentModelID)
	}
	if len(cat.AgentModelSorts) == 0 {
		t.Fatalf("expected non-empty agentModelSorts in cold fallback catalog")
	}
	for _, mid := range allowed {
		entry := cat.Models[mid]
		if entry == nil {
			t.Fatalf("missing allowed model %q in fallback catalog", mid)
		}
		if entry["label"] == nil || entry["maxTokens"] == nil || entry["supportsThinking"] == nil || entry["recommended"] != true || entry["quotaInfo"] == nil {
			t.Fatalf("model %q missing required rich metadata: %#v", mid, entry)
		}
	}

	// 2. /enterprise/v1main:retrieveUserQuotaSummary includes canonical bucketId, window, displayName, and top-level buckets.
	qRec := doRPC(http.MethodPost, "/enterprise/v1main:retrieveUserQuotaSummary", `{}`)
	if qRec.Code != http.StatusOK {
		t.Fatalf(":retrieveUserQuotaSummary expected 200, got %d body=%s", qRec.Code, qRec.Body.String())
	}
	var qDoc struct {
		Groups  []map[string]any `json:"groups"`
		Buckets []map[string]any `json:"buckets"`
	}
	if err := json.Unmarshal(qRec.Body.Bytes(), &qDoc); err != nil {
		t.Fatalf("decode quota summary: %v", err)
	}
	if len(qDoc.Groups) == 0 || len(qDoc.Buckets) == 0 {
		t.Fatalf("expected non-empty groups and top-level buckets, got groups=%d buckets=%d", len(qDoc.Groups), len(qDoc.Buckets))
	}
	b0 := qDoc.Buckets[0]
	for _, k := range []string{"bucketId", "window", "displayName", "remainingFraction", "windowDuration", "label"} {
		if _, ok := b0[k]; !ok {
			t.Fatalf("bucket missing key %q: %#v", k, b0)
		}
	}

	// 3. :fetchUserInfo includes non-PII workspace identity alongside userSettings.
	uRec := doRPC(http.MethodPost, "/enterprise/v1main:fetchUserInfo", `{}`)
	if uRec.Code != http.StatusOK {
		t.Fatalf(":fetchUserInfo expected 200, got %d body=%s", uRec.Code, uRec.Body.String())
	}
	var uDoc map[string]any
	if err := json.Unmarshal(uRec.Body.Bytes(), &uDoc); err != nil {
		t.Fatalf("decode fetchUserInfo: %v", err)
	}
	if uDoc["email"] != "alice@enterprise.antigravity.local" || uDoc["name"] != "Alice Example" || uDoc["verifiedEmail"] != true || uDoc["tier"] == "" || uDoc["userSettings"] == nil {
		t.Fatalf("unexpected fetchUserInfo payload: %#v", uDoc)
	}

	// 4. Cascade NUXes endpoints return 200 {"nuxes":[]} or {}.
	for _, p := range []string{
		"/enterprise/v1internal/cascadeNuxes",
		"/enterprise/v1internal:cascadeNuxes",
		"/enterprise/v1main:getCascadeNuxes",
	} {
		nRec := doRPC(http.MethodGet, p, "")
		if nRec.Code != http.StatusOK {
			t.Fatalf("%s expected 200, got %d body=%s", p, nRec.Code, nRec.Body.String())
		}
		var nd map[string]any
		if err := json.Unmarshal(nRec.Body.Bytes(), &nd); err != nil {
			t.Fatalf("%s invalid JSON: %v", p, err)
		}
		if _, ok := nd["nuxes"]; !ok {
			t.Fatalf("%s missing nuxes key: %s", p, nRec.Body.String())
		}
	}

	// 5. Dismiss & telemetry/billing sinks return 200 {}.
	for _, p := range []string{
		"/enterprise/v1internal:dismissCascadeNux",
		"/enterprise/v1main:dismissNux",
		"/enterprise/v1internal:logCodeAssist",
		"/enterprise/v1main:logCodeAssist",
		"/enterprise/v1internal:recordUserActivity",
		"/enterprise/v1internal:fetchUserQuota",
		"/enterprise/v1internal:listSubscriptions",
		"/enterprise/v1internal:fetchCredits",
		"/enterprise/v1main:loadCodeAssist",
		"/enterprise/v1main:fetchConfig",
	} {
		sRec := doRPC(http.MethodPost, p, `{}`)
		if sRec.Code != http.StatusOK {
			t.Fatalf("%s expected 200, got %d body=%s", p, sRec.Code, sRec.Body.String())
		}
	}
}

func TestEnterpriseHub_ClientUpdateMirror(t *testing.T) {
	h, handler, tok := createTestHubAndClientToken(t, []string{"gemini-4-hydrogen-high"})

	goodBin := []byte("ELF-mock-antigravity-turbo-linux-amd64-binary-payload")
	goodSumBytes := sha256.Sum256(goodBin)
	goodSHA := hex.EncodeToString(goodSumBytes[:])

	badBin := []byte("CORRUPTED-payload-mismatching-checksum")
	wantBadSHA := strings.Repeat("a", 64)

	var relHits, patchHits, binHits atomic.Int32
	var upstreamSrv *httptest.Server
	upstreamSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			relHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v4.9.1",
				"html_url": "https://github.com/RezaRashidi/antigravity-turbo/releases/tag/v4.9.1",
				"assets": []map[string]any{
					{"name": "antigravity-turbo-linux-amd64", "browser_download_url": upstreamSrv.URL + "/dl/antigravity-turbo-linux-amd64"},
					{"name": "antigravity-turbo-windows-amd64.exe", "browser_download_url": upstreamSrv.URL + "/dl/antigravity-turbo-windows-amd64.exe"},
					{"name": "SHA256SUMS.txt", "browser_download_url": upstreamSrv.URL + "/dl/SHA256SUMS.txt"},
				},
			})
		case "/dl/SHA256SUMS.txt":
			_, _ = w.Write([]byte(goodSHA + "  antigravity-turbo-linux-amd64\n" + wantBadSHA + "  antigravity-turbo-windows-amd64.exe\n"))
		case "/dl/antigravity-turbo-linux-amd64":
			binHits.Add(1)
			_, _ = w.Write(goodBin)
		case "/dl/antigravity-turbo-windows-amd64.exe":
			_, _ = w.Write(badBin)
		case "/patch_versions.json":
			patchHits.Add(1)
			_, _ = w.Write([]byte(`{"schema":2,"patches":{"selector":{"version":"4.1.57"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstreamSrv.Close()

	st := h.mirrorState()
	st.releaseAPIURL = upstreamSrv.URL + "/releases/latest"
	st.patchRegistryURL = upstreamSrv.URL + "/patch_versions.json"

	doReq := func(path, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. All mirror endpoints MUST reject unauthenticated requests (fail-closed 401).
	for _, p := range []string{
		"/enterprise/api/client/update/turbo?os=linux&arch=amd64",
		"/enterprise/api/client/update/patch-versions",
		"/enterprise/api/client/update/download?asset=antigravity-turbo-linux-amd64",
	} {
		rec := doReq(p, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s expected 401, got %d", p, rec.Code)
		}
	}

	// 2. Reject invalid os/arch and disallowed/traversal asset names (400).
	for _, bad := range []string{
		"/enterprise/api/client/update/turbo?os=solaris&arch=amd64",
		"/enterprise/api/client/update/turbo?os=linux&arch=mips",
		"/enterprise/api/client/update/download?asset=../enterprise.key",
		"/enterprise/api/client/update/download?asset=antigravity-turbo-linux-amd64.exe",
		"/enterprise/api/client/update/download?asset=evil.sh",
	} {
		rec := doReq(bad, tok)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid input %s expected 400, got %d body=%s", bad, rec.Code, rec.Body.String())
		}
	}

	// 3. Valid /turbo metadata call returns verified release JSON and caches (10-min TTL).
	t1 := doReq("/enterprise/api/client/update/turbo?os=linux&arch=amd64", tok)
	if t1.Code != http.StatusOK {
		t.Fatalf("/turbo expected 200, got %d body=%s", t1.Code, t1.Body.String())
	}
	var meta struct {
		OK              bool   `json:"ok"`
		LatestVersion   string `json:"latest_version"`
		AssetName       string `json:"asset_name"`
		SHA256          string `json:"sha256"`
		DownloadURL     string `json:"download_url"`
		ReleaseNotesURL string `json:"release_notes_url"`
	}
	if err := json.Unmarshal(t1.Body.Bytes(), &meta); err != nil {
		t.Fatalf("decode /turbo: %v", err)
	}
	if !meta.OK || meta.LatestVersion != "4.9.1" || meta.AssetName != "antigravity-turbo-linux-amd64" || meta.SHA256 != goodSHA ||
		meta.DownloadURL != "/enterprise/api/client/update/download?asset=antigravity-turbo-linux-amd64" || meta.ReleaseNotesURL == "" {
		t.Fatalf("unexpected /turbo response: %+v", meta)
	}
	_ = doReq("/enterprise/api/client/update/turbo?os=linux&arch=amd64", tok)
	if relHits.Load() != 1 {
		t.Fatalf("expected release metadata cached (1 upstream hit), got %d", relHits.Load())
	}

	// 4. Valid /patch-versions caches in memory and on disk.
	p1 := doReq("/enterprise/api/client/update/patch-versions", tok)
	if p1.Code != http.StatusOK || !strings.Contains(p1.Body.String(), `"4.1.57"`) {
		t.Fatalf("/patch-versions unexpected: %d %s", p1.Code, p1.Body.String())
	}
	_ = doReq("/enterprise/api/client/update/patch-versions", tok)
	if patchHits.Load() != 1 {
		t.Fatalf("expected patch-versions cached (1 upstream hit), got %d", patchHits.Load())
	}
	if _, err := os.Stat(filepath.Join(h.dataDir, "mirror", "patch_versions.json")); err != nil {
		t.Fatalf("expected disk mirror patch_versions.json: %v", err)
	}

	// 5. Verified /download checks SHA-256, sets headers, and serves from disk cache on 2nd request.
	d1 := doReq("/enterprise/api/client/update/download?asset=antigravity-turbo-linux-amd64", tok)
	if d1.Code != http.StatusOK {
		t.Fatalf("/download expected 200, got %d body=%s", d1.Code, d1.Body.String())
	}
	if d1.Header().Get("Content-Type") != "application/octet-stream" || d1.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected download headers: CT=%q XCTO=%q", d1.Header().Get("Content-Type"), d1.Header().Get("X-Content-Type-Options"))
	}
	if d1.Body.String() != string(goodBin) {
		t.Fatalf("downloaded payload mismatch: got %q", d1.Body.String())
	}
	d2 := doReq("/enterprise/api/client/update/download?asset=antigravity-turbo-linux-amd64", tok)
	if d2.Code != http.StatusOK || binHits.Load() != 1 {
		t.Fatalf("expected cached disk download (1 upstream hit), got code=%d hits=%d", d2.Code, binHits.Load())
	}

	// 6. Tampered binary failing SHA-256 MUST fail closed (502) and NEVER persist to disk cache.
	dBad := doReq("/enterprise/api/client/update/download?asset=antigravity-turbo-windows-amd64.exe", tok)
	if dBad.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on SHA-256 mismatch, got %d body=%s", dBad.Code, dBad.Body.String())
	}
	if _, err := os.Stat(filepath.Join(h.dataDir, "mirror", "antigravity-turbo-windows-amd64.exe")); !os.IsNotExist(err) {
		t.Fatalf("tampered asset must not be committed to mirror cache")
	}

	// 7. validateMirrorURL rejects non-GitHub hosts, HTTP, and IP literals.
	for _, u := range []string{
		"http://github.com/a/b",
		"https://evil.example.org/release",
		"https://203.0.113.10/bin",
	} {
		if err := validateMirrorURL(context.Background(), u, updater.Options{ProxyURL: "socks5h://127.0.0.1:1080"}); err == nil {
			t.Fatalf("expected validateMirrorURL to reject %q", u)
		}
	}
}

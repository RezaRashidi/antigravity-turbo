package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIDECrossSiteDesktopSchemesAndWebRejection(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	d := NewDaemonServer(DaemonOptions{SessionToken: "tok-ide-acl-test"})
	h := d.Handler()

	// 1. Electron IDE desktop schemes (vscode-file://, vscode-webview://) AND embedded IDE agy hub
	// loopback origins (http://localhost:<port>, marked cross-site vs 127.0.0.1 by Chromium)
	// MUST pass CORS preflight (204) and authenticated API calls (200), while rejecting missing tokens.
	for _, orig := range []string{"vscode-file://vscode-app", "vscode-webview://0123456789abcdef", "http://localhost:34663"} {
		optReq := httptest.NewRequest(http.MethodOptions, "/api/enterprise/client/login", nil)
		optReq.Host = "127.0.0.1:41999"
		optReq.Header.Set("Origin", orig)
		optReq.Header.Set("Sec-Fetch-Site", "cross-site")
		optRec := httptest.NewRecorder()
		h.ServeHTTP(optRec, optReq)
		if optRec.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS from %s with cross-site got %d, want 204 (body=%s)", orig, optRec.Code, optRec.Body.String())
		}
		if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != orig {
			t.Fatalf("ACAO = %q, want %q", got, orig)
		}

		stReq := httptest.NewRequest(http.MethodGet, "/api/multi-account/state", nil)
		stReq.Host = "127.0.0.1:41999"
		stReq.Header.Set("Origin", orig)
		stReq.Header.Set("Sec-Fetch-Site", "cross-site")
		stReq.Header.Set("X-Agy-Session-Token", "tok-ide-acl-test")
		stRec := httptest.NewRecorder()
		h.ServeHTTP(stRec, stReq)
		if stRec.Code != http.StatusOK {
			t.Fatalf("GET /api/multi-account/state from %s with valid token got %d, want 200", orig, stRec.Code)
		}

		// Missing token MUST still be rejected with 403.
		unauthReq := httptest.NewRequest(http.MethodGet, "/api/multi-account/state", nil)
		unauthReq.Host = "127.0.0.1:41999"
		unauthReq.Header.Set("Origin", orig)
		unauthReq.Header.Set("Sec-Fetch-Site", "cross-site")
		unauthRec := httptest.NewRecorder()
		h.ServeHTTP(unauthRec, unauthReq)
		if unauthRec.Code != http.StatusForbidden {
			t.Fatalf("unauthenticated GET from %s got %d, want 403", orig, unauthRec.Code)
		}
		var unauthBody map[string]any
		if err := json.Unmarshal(unauthRec.Body.Bytes(), &unauthBody); err != nil || unauthBody["reason"] != "missing_session_token" {
			t.Fatalf("expected reason=missing_session_token for %s, got %s", orig, unauthRec.Body.String())
		}

		// Wrong token MUST return reason=session_token_mismatch.
		badTokReq := httptest.NewRequest(http.MethodGet, "/api/multi-account/state", nil)
		badTokReq.Host = "127.0.0.1:41999"
		badTokReq.Header.Set("Origin", orig)
		badTokReq.Header.Set("Sec-Fetch-Site", "cross-site")
		badTokReq.Header.Set("X-Agy-Session-Token", "wrong-token-value")
		badTokRec := httptest.NewRecorder()
		h.ServeHTTP(badTokRec, badTokReq)
		var badTokBody map[string]any
		if badTokRec.Code != http.StatusForbidden || json.Unmarshal(badTokRec.Body.Bytes(), &badTokBody) != nil || badTokBody["reason"] != "session_token_mismatch" {
			t.Fatalf("expected 403 reason=session_token_mismatch for %s, got %d %s", orig, badTokRec.Code, badTokRec.Body.String())
		}
	}

	// 2. Web origins (https://evil.example), null origin, and missing origin with Sec-Fetch-Site: cross-site
	// MUST remain strictly blocked (403) even if a caller somehow possessed a token.
	for _, badOrig := range []string{"https://evil.example", "null", ""} {
		evilOpt := httptest.NewRequest(http.MethodOptions, "/api/enterprise/client/login", nil)
		evilOpt.Host = "127.0.0.1:41999"
		if badOrig != "" {
			evilOpt.Header.Set("Origin", badOrig)
		}
		evilOpt.Header.Set("Sec-Fetch-Site", "cross-site")
		evilOptRec := httptest.NewRecorder()
		h.ServeHTTP(evilOptRec, evilOpt)
		if evilOptRec.Code != http.StatusForbidden {
			t.Fatalf("OPTIONS from %q got %d, want 403", badOrig, evilOptRec.Code)
		}

		evilGet := httptest.NewRequest(http.MethodGet, "/api/multi-account/state", nil)
		evilGet.Host = "127.0.0.1:41999"
		if badOrig != "" {
			evilGet.Header.Set("Origin", badOrig)
		}
		evilGet.Header.Set("Sec-Fetch-Site", "cross-site")
		evilGet.Header.Set("X-Agy-Session-Token", "tok-ide-acl-test")
		evilGetRec := httptest.NewRecorder()
		h.ServeHTTP(evilGetRec, evilGet)
		if evilGetRec.Code != http.StatusForbidden {
			t.Fatalf("cross-site GET from %q got %d, want 403", badOrig, evilGetRec.Code)
		}
		var evilBody map[string]any
		if err := json.Unmarshal(evilGetRec.Body.Bytes(), &evilBody); err != nil || evilBody["reason"] != "blocked_cross_site" {
			t.Fatalf("expected reason=blocked_cross_site for %q, got %s", badOrig, evilGetRec.Body.String())
		}
	}
}

func TestTurboUIBridgeRelaySSE(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	d := NewDaemonServer(DaemonOptions{SessionToken: "tok-ui-bridge-test"})
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/turbo/ui-bridge/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("X-Agy-Session-Token", "tok-ui-bridge-test")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", sseResp.StatusCode)
	}

	received := make(chan uiBridgeEvent, 2)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "data:") {
				var ev uiBridgeEvent
				if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev) == nil {
					received <- ev
					return
				}
			}
		}
	}()

	// Wait briefly for SSE subscription registration, then publish open_tab.
	time.Sleep(40 * time.Millisecond)
	body := bytes.NewBufferString(`{"type":"open_tab","tab":"enterprise"}`)
	pubReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/turbo/ui-bridge", body)
	pubReq.Header.Set("Content-Type", "application/json")
	pubReq.Header.Set("X-Agy-Session-Token", "tok-ui-bridge-test")
	pubResp, err := http.DefaultClient.Do(pubReq)
	if err != nil {
		t.Fatal(err)
	}
	defer pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/turbo/ui-bridge status = %d, want 200", pubResp.StatusCode)
	}

	select {
	case ev := <-received:
		if ev.Type != "open_tab" || ev.Tab != "enterprise" {
			t.Fatalf("unexpected bridge event: %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for SSE bridge event")
	}
}

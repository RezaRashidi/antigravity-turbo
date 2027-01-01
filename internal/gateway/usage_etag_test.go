package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/usage"
)

func TestHandleUsageActive_ETagAnd304(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("HOME", t.TempDir())

	d := &DaemonServer{usageStore: usage.NewStore()}
	req1 := httptest.NewRequest(http.MethodGet, "/api/usage/active?cascadeId=test-cid-1", nil)
	rec1 := httptest.NewRecorder()
	d.handleUsageActive(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("first GET /api/usage/active expected 200, got %d", rec1.Code)
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected non-empty ETag header on /api/usage/active")
	}
	if rec1.Body.Len() == 0 {
		t.Fatalf("expected non-empty JSON body on 200 response")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/usage/active?cascadeId=test-cid-1", nil)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	d.handleUsageActive(rec2, req2)

	if rec2.Code != http.StatusNotModified {
		t.Fatalf("conditional GET /api/usage/active expected 304, got %d", rec2.Code)
	}
	if rec2.Body.Len() != 0 {
		t.Fatalf("expected empty body on 304 response, got %d bytes", rec2.Body.Len())
	}
}

func TestHotPollingEndpoints_ETag304(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("HOME", t.TempDir())

	d := NewDaemonServer(DaemonOptions{})
	tok := d.SessionToken()
	for _, path := range []string{"/api/multi-account/state", "/api/multi-account/proxy-status", "/api/multi-account/events?since=0", "/api/share/list?badge=1"} {
		r1 := doDaemonReq(t, d.Handler(), http.MethodGet, path, tok, nil, nil)
		if r1.Code != http.StatusOK {
			t.Fatalf("%s first GET expected 200, got %d", path, r1.Code)
		}
		etag := r1.Header().Get("ETag")
		if etag == "" {
			t.Fatalf("%s expected non-empty ETag", path)
		}
		r2 := doDaemonReq(t, d.Handler(), http.MethodGet, path, tok, nil, map[string]string{"If-None-Match": etag})
		if r2.Code != http.StatusNotModified || r2.Body.Len() != 0 {
			t.Fatalf("%s conditional GET expected 304 empty body, got code=%d len=%d", path, r2.Code, r2.Body.Len())
		}
	}
}

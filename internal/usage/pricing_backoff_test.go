package usage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
)

func TestLivePricingSyncFailure6HourBackoff(t *testing.T) {
	defer netprobe.EnableTestLoopback()()
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "cfg")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)

	var hits atomic.Int32
	var shouldFail atomic.Bool
	shouldFail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if shouldFail.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"google":{"models":{"gemini-2.5-pro":{"name":"Gemini 2.5 Pro","cost":{"input":1.25,"output":10.0,"cache_read":0.3125},"limit":{"context":1048576}}}}}`))
	}))
	defer srv.Close()

	// 1. First failure writes backoff marker.
	if err := syncLivePricingFromURL(context.Background(), srv.URL); err == nil {
		t.Fatal("expected initial 503 failure")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP hit, got %d", hits.Load())
	}
	backoffPath := filepath.Join(cfgDir, ".model_prices_live.backoff")
	if _, err := os.Stat(backoffPath); err != nil {
		t.Fatalf("expected failure backoff marker %s: %v", backoffPath, err)
	}

	// 2. Subsequent startup call within 6 hours makes ZERO HTTP requests.
	if err := syncLivePricingFromURL(context.Background(), srv.URL); err != nil {
		t.Fatalf("expected backoff skip to return nil, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 0 extra HTTP hits during 6h backoff, got total %d", hits.Load())
	}

	// 3. Backdate marker past 6 hours -> retries, succeeds, removes backoff file.
	old := time.Now().Add(-7 * time.Hour)
	if err := os.Chtimes(backoffPath, old, old); err != nil {
		t.Fatal(err)
	}
	shouldFail.Store(false)
	if err := syncLivePricingFromURL(context.Background(), srv.URL); err != nil {
		t.Fatalf("expected recovery sync after backoff expiry, got %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 total HTTP hits after recovery, got %d", hits.Load())
	}
	if _, err := os.Stat(backoffPath); !os.IsNotExist(err) {
		t.Fatalf("expected backoff marker removed after success")
	}
}

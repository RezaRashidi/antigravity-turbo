package gateway

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsUtilityBackgroundRequestExcludesMediaModels(t *testing.T) {
	cases := []struct {
		model string
		want  bool
	}{
		{"gemini-3.8-flash-lite-tts", false},
		{"gemini-3.1-flash-lite-image", false},
		{"gemini-3.1-flash-tts-preview", false},
		{"lyria-3-clip-preview", false},
		{"gemini-nano-banana-3", false},
		{"gemini-3.5-flash-lite", true},
		{"gemini-3.1-flash-lite", true},
		{"tab_flash_lite_preview", true},
	}
	for _, tc := range cases {
		got := isUtilityBackgroundRequest(nil, GenerateRequest{Model: tc.model})
		if got != tc.want {
			t.Fatalf("isUtilityBackgroundRequest(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}
}

func TestMediaAPIRoutesAuthImportAndFailClosed(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmpHome, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_TEST_BYOK_INSTALLED", "0")

	d := NewDaemonServer(DaemonOptions{})
	// Unauthorized request without session token must be rejected.
	rrNoAuth := doDaemonReq(t, d.Handler(), http.MethodGet, "/api/media/config", "wrong-tok", nil, nil)
	if rrNoAuth.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without auth token, got %d", rrNoAuth.Code)
	}

	// Authorized config check returns approved defaults (TTS ON, Music ON, Image OFF).
	rrCfg := doDaemonReq(t, d.Handler(), http.MethodGet, "/api/media/config", d.SessionToken(), nil, nil)
	if rrCfg.Code != http.StatusOK || !strings.Contains(rrCfg.Body.String(), `"sticky_session"`) {
		t.Fatalf("GET /api/media/config failed: code=%d body=%s", rrCfg.Code, rrCfg.Body.String())
	}

	// Import BYOK rejected when gemini_key patch is not installed.
	rrImpFail := doDaemonReq(t, d.Handler(), http.MethodPost, "/api/media/keys/import-byok", d.SessionToken(), map[string]any{}, nil)
	if rrImpFail.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 when gemini_key not installed, got %d: %s", rrImpFail.Code, rrImpFail.Body.String())
	}

	// Image generation returns 403 section_disabled by default.
	rrImg := doDaemonReq(t, d.Handler(), http.MethodPost, "/api/media/image/generate", d.SessionToken(), map[string]any{"prompt": "hi"}, nil)
	if rrImg.Code != http.StatusForbidden || !strings.Contains(rrImg.Body.String(), "section_disabled") {
		t.Fatalf("expected 403 section_disabled for image, got %d: %s", rrImg.Code, rrImg.Body.String())
	}

	// When gemini_key patch IS installed, one-time import copies keys without leaking raw secret.
	accDir := filepath.Join(tmpHome, ".config", "antigravity", "accounts")
	_ = os.MkdirAll(accDir, 0o700)
	const secret = "SYNTH_TEST_KEY_" + "9876543210ABCDEF"
	_ = os.WriteFile(filepath.Join(accDir, "gem-byok.json"), []byte(`{"provider":"gemini_api_key","label":"BYOK1","api_key":"`+secret+`"}`), 0o600)
	t.Setenv("ANTIGRAVITY_TEST_BYOK_INSTALLED", "1")
	rrStatus := doDaemonReq(t, d.Handler(), http.MethodGet, "/api/media/byok-status", d.SessionToken(), nil, nil)
	if rrStatus.Code != http.StatusOK || !strings.Contains(rrStatus.Body.String(), `"importable_count":1`) {
		t.Fatalf("unexpected byok-status: %d %s", rrStatus.Code, rrStatus.Body.String())
	}
	rrImpOK := doDaemonReq(t, d.Handler(), http.MethodPost, "/api/media/keys/import-byok", d.SessionToken(), map[string]any{}, nil)
	if rrImpOK.Code != http.StatusOK || strings.Contains(rrImpOK.Body.String(), secret) || !strings.Contains(rrImpOK.Body.String(), `"added":1`) {
		t.Fatalf("import-byok failed or leaked secret: %d %s", rrImpOK.Code, rrImpOK.Body.String())
	}
}

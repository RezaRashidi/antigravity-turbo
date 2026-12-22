package gateway

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/media"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/patchstatus"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

const maxMediaAPIBodyBytes = 512 * 1024

func (d *DaemonServer) mediaClient() *media.Client {
	return media.NewClient(media.DefaultStore(), func() *http.Client {
		if cli, ok := d.upstreamHTTPClientMode(media.DefaultGeminiBaseURL, false, false).(*http.Client); ok {
			return cli
		}
		return nil
	})
}

func (d *DaemonServer) registerMediaRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/media/config", d.handleMediaConfig)
	mux.HandleFunc("/api/media/keys", d.handleMediaKeys)
	mux.HandleFunc("/api/media/keys/test", d.handleMediaKeyTest)
	mux.HandleFunc("/api/media/byok-status", d.handleMediaByokStatus)
	mux.HandleFunc("/api/media/keys/import-byok", d.handleMediaImportByok)
	mux.HandleFunc("/api/media/discover", d.handleMediaDiscover)
	mux.HandleFunc("/api/media/tts/generate", d.handleMediaGenerate(media.SectionTTS))
	mux.HandleFunc("/api/media/music/generate", d.handleMediaGenerate(media.SectionMusic))
	mux.HandleFunc("/api/media/image/generate", d.handleMediaGenerate(media.SectionImage))
}

func writeMediaJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func decodeMediaBody(w http.ResponseWriter, r *http.Request, out any) bool {
	if r.Body == nil {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMediaAPIBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(out); err != nil {
		writeMediaJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON: " + err.Error()})
		return false
	}
	return true
}

func (d *DaemonServer) handleMediaConfig(w http.ResponseWriter, r *http.Request) {
	st := media.DefaultStore()
	switch r.Method {
	case http.MethodGet:
		cfg := st.LoadConfig()
		writeMediaJSON(w, http.StatusOK, map[string]any{
			"ok":                 true,
			"lb_strategy":        cfg.LBStrategy,
			"sticky_ttl_minutes": cfg.StickyTTLMinutes,
			"sections":           cfg.Sections,
			"voices":             media.PrebuiltVoices,
			"keys":               st.ListSanitizedKeys(),
			"billing_links": map[string]string{
				"rate_limits": "https://aistudio.google.com/rate-limit",
				"billing":     "https://aistudio.google.com/billing",
				"usage":       "https://aistudio.google.com/usage",
			},
		})
	case http.MethodPut, http.MethodPost:
		var in struct {
			LBStrategy       string                         `json:"lb_strategy"`
			StickyTTLMinutes int                            `json:"sticky_ttl_minutes"`
			Sections         map[string]media.SectionConfig `json:"sections"`
		}
		if !decodeMediaBody(w, r, &in) {
			return
		}
		cfg, err := st.UpdateConfig(in.LBStrategy, in.StickyTTLMinutes, in.Sections)
		if err != nil {
			writeMediaJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeMediaJSON(w, http.StatusOK, map[string]any{
			"ok":                 true,
			"lb_strategy":        cfg.LBStrategy,
			"sticky_ttl_minutes": cfg.StickyTTLMinutes,
			"sections":           cfg.Sections,
		})
	default:
		writeMediaJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "GET or PUT required"})
	}
}

func (d *DaemonServer) handleMediaKeys(w http.ResponseWriter, r *http.Request) {
	st := media.DefaultStore()
	switch r.Method {
	case http.MethodGet:
		writeMediaJSON(w, http.StatusOK, map[string]any{"ok": true, "keys": st.ListSanitizedKeys()})
	case http.MethodPost, http.MethodPut:
		var in media.KeyConfig
		if !decodeMediaBody(w, r, &in) {
			return
		}
		if r.Method == http.MethodPost && in.ID == "" {
			in.Enabled = true
		}
		view, err := st.UpsertKey(in)
		if err != nil {
			writeMediaJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeMediaJSON(w, http.StatusOK, map[string]any{"ok": true, "key": view, "keys": st.ListSanitizedKeys()})
	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			var in struct {
				ID string `json:"id"`
			}
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
			id = strings.TrimSpace(in.ID)
		}
		if id == "" {
			writeMediaJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "id is required"})
			return
		}
		removed, err := st.DeleteKey(id)
		if err != nil {
			writeMediaJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeMediaJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed, "keys": st.ListSanitizedKeys()})
	default:
		writeMediaJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
	}
}

func (d *DaemonServer) handleMediaKeyTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMediaJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return
	}
	var in struct {
		ID string `json:"id"`
	}
	if !decodeMediaBody(w, r, &in) {
		return
	}
	status, count, err := d.mediaClient().TestKey(r.Context(), strings.TrimSpace(in.ID))
	if err != nil {
		writeMediaJSON(w, http.StatusOK, map[string]any{
			"ok":     false,
			"status": status,
			"error":  err.Error(),
			"keys":   media.DefaultStore().ListSanitizedKeys(),
		})
		return
	}
	writeMediaJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"status":       status,
		"models_count": count,
		"keys":         media.DefaultStore().ListSanitizedKeys(),
	})
}

func isGeminiBYOKPatchInstalled() (bool, string) {
	if os.Getenv("ANTIGRAVITY_TEST_BYOK_INSTALLED") == "1" {
		return true, "test"
	}
	if os.Getenv("ANTIGRAVITY_TEST_BYOK_INSTALLED") == "0" {
		return false, ""
	}
	if info := paths.DetectApp(""); info.Installed && info.Dir != "" {
		for _, st := range patchstatus.InspectTarget("app", info.Dir) {
			if st.ID == "gemini_key" && st.Installed {
				return true, "app"
			}
		}
	}
	if info := paths.DetectIDE(""); info.Installed && info.Dir != "" {
		for _, st := range patchstatus.InspectTarget("ide", info.Dir) {
			if st.ID == "gemini_key" && st.Installed {
				return true, "ide"
			}
		}
	}
	return false, ""
}

func scanGeminiBYOKAccountsForImport() []media.KeyConfig {
	dir := filepath.Join(paths.ConfigDir(), "accounts")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []media.KeyConfig
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		name := ent.Name()
		if name == "bindings.json" || name == "account_order.json" || name == "router_policy.json" || name == "oauth_credentials.json" || name == "removed_native.json" {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(dir, name))
		if rErr != nil {
			continue
		}
		var doc struct {
			Provider string `json:"provider"`
			APIKey   string `json:"api_key"`
			Label    string `json:"label"`
			Email    string `json:"email"`
			BaseURL  string `json:"base_url"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		if !strings.EqualFold(doc.Provider, "gemini_api_key") || strings.TrimSpace(doc.APIKey) == "" {
			continue
		}
		lbl := strings.TrimSpace(doc.Label)
		if lbl == "" {
			lbl = strings.TrimSpace(doc.Email)
		}
		if lbl == "" {
			lbl = "Imported Gemini Key"
		}
		out = append(out, media.KeyConfig{
			Label:        lbl,
			Provider:     "gemini",
			APIKey:       strings.TrimSpace(doc.APIKey),
			BaseURL:      strings.TrimSpace(doc.BaseURL),
			Enabled:      true,
			TierHint:     "auto",
			ImportedFrom: "gemini_key",
		})
	}
	return out
}

func (d *DaemonServer) handleMediaByokStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMediaJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "GET required"})
		return
	}
	installed, target := isGeminiBYOKPatchInstalled()
	count := 0
	if installed {
		count = len(scanGeminiBYOKAccountsForImport())
	}
	writeMediaJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"gemini_key_installed": installed,
		"target":               target,
		"importable_count":     count,
	})
}

func (d *DaemonServer) handleMediaImportByok(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMediaJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return
	}
	installed, _ := isGeminiBYOKPatchInstalled()
	if !installed {
		writeMediaJSON(w, http.StatusPreconditionFailed, map[string]any{
			"ok":    false,
			"error": "gemini_key patch is not installed; add your API keys manually instead",
		})
		return
	}
	items := scanGeminiBYOKAccountsForImport()
	added, skipped, err := media.DefaultStore().ImportKeys(items)
	if err != nil {
		writeMediaJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeMediaJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"added":   added,
		"skipped": skipped,
		"keys":    media.DefaultStore().ListSanitizedKeys(),
	})
}

func (d *DaemonServer) handleMediaDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMediaJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return
	}
	var in struct {
		KeyID string `json:"key_id"`
	}
	_ = decodeMediaBody(w, r, &in)
	added, cfg, err := d.mediaClient().DiscoverModels(r.Context(), strings.TrimSpace(in.KeyID))
	if err != nil {
		writeMediaJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeMediaJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"added":    added,
		"sections": cfg.Sections,
	})
}

func (d *DaemonServer) handleMediaGenerate(section string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeMediaJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
			return
		}
		var req media.GenerateRequest
		if !decodeMediaBody(w, r, &req) {
			return
		}
		req.Section = section
		res, err := d.mediaClient().Generate(r.Context(), req)
		if err != nil {
			code := http.StatusBadGateway
			msg := err.Error()
			if strings.Contains(msg, "section_disabled:") || strings.Contains(msg, "model_disabled:") {
				code = http.StatusForbidden
			} else if strings.Contains(msg, "required") || strings.Contains(msg, "exceeds") || strings.Contains(msg, "invalid") {
				code = http.StatusBadRequest
			} else if strings.Contains(msg, "no healthy enabled") {
				code = http.StatusServiceUnavailable
			}
			writeMediaJSON(w, code, map[string]any{"ok": false, "error": msg})
			return
		}
		writeMediaJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
	}
}

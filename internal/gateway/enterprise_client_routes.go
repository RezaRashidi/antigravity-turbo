package gateway

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/tidwall/gjson"
)

func (d *DaemonServer) registerEnterpriseClientRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/enterprise/client/login", d.handleEnterpriseClientLogin)
	mux.HandleFunc("/api/enterprise/client/refresh", d.handleEnterpriseClientRefresh)
}

func (d *DaemonServer) handleEnterpriseClientLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return
	}
	var in accounts.EnterpriseLoginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON"})
		return
	}
	acc, err := accounts.EnterpriseClientLogin(r.Context(), in)
	if err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	accounts.InvalidateCache()
	em := ""
	if acc != nil {
		em = acc.Email
	}
	snap := d.accountsLoad()
	switchedToEnt := false
	if em != "" && len(snap.Accounts) == 1 {
		_ = accounts.SetActiveTarget(em, "both")
		accounts.InvalidateCache()
		switchedToEnt = true
	}
	entCount := 0
	for _, a := range snap.Accounts {
		if strings.EqualFold(strings.TrimSpace(a.Provider), "enterprise_hub") {
			entCount++
		}
	}
	bridgeActivated, _ := accounts.EnsureSmartOnboardingBridge()
	d.getUIBridge().publish(uiBridgeEvent{Type: "accounts_updated", Provider: "enterprise_hub", Email: em})
	_ = d.refreshLSModelsAsync()
	writeJSONDaemon(w, http.StatusOK, map[string]any{
		"ok":               true,
		"account":          acc,
		"bridge_activated": bridgeActivated || switchedToEnt || entCount == 1,
	})
}

func (d *DaemonServer) handleEnterpriseClientRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return
	}
	var in struct {
		Email string `json:"email"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in)
	store := accounts.GetCachedStore()
	if store == nil {
		writeJSONDaemon(w, http.StatusNotFound, map[string]any{"ok": false, "error": "account store unavailable"})
		return
	}
	rec := store.ByID[strings.ToLower(strings.TrimSpace(in.Email))]
	if rec == nil || rec.Provider != "enterprise_hub" {
		writeJSONDaemon(w, http.StatusNotFound, map[string]any{"ok": false, "error": "enterprise account not found"})
		return
	}
	if err := accounts.RefreshEnterpriseQuota(r.Context(), rec); err != nil {
		writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSONDaemon(w, http.StatusOK, map[string]any{"ok": true})
}

func compressEnterpriseBodyPooled(raw []byte) ([]byte, bool) {
	if len(raw) < entMinOutboundGzipBytes {
		return nil, false
	}
	var buf bytes.Buffer
	buf.Grow(len(raw) / 4)
	gw, ok := entGzipWriterPool.Get().(*gzip.Writer)
	if !ok || gw == nil {
		var err error
		gw, err = gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if err != nil {
			return nil, false
		}
	} else {
		gw.Reset(&buf)
	}
	_, wErr := gw.Write(raw)
	cErr := gw.Close()
	gw.Reset(io.Discard)
	entGzipWriterPool.Put(gw)
	if wErr != nil || cErr != nil {
		return nil, false
	}
	compressed := buf.Bytes()
	if len(compressed) >= len(raw) {
		return nil, false
	}
	return compressed, true
}

func enterpriseProxyTimeout(reqPath string, isSSE bool) time.Duration {
	if isSSE || isCloudCodeGenRPC(reqPath) {
		return 0 // Streaming & non-SSE generation rely on r.Context() + transport ResponseHeaderTimeout
	}
	if strings.Contains(reqPath, "fetchAvailableModels") {
		return 15 * time.Second
	}
	return 30 * time.Second
}

// extractEnterpriseUsageTail extracts both Gemini usageMetadata and Claude snake_case cache/token counts
// from a rolling SSE tail or JSON body so prompt-footer telemetry matches native Google accounts.
func extractEnterpriseUsageTail(tail []byte, promptTok, cacheTok, candTok, thinkTok *int) {
	if bytes.Contains(tail, sseTokenCount) {
		extractGoogleUsageTail(tail, promptTok, cacheTok, candTok, thinkTok)
	}
	if bytes.Contains(tail, []byte("cache_read_input_tokens")) || bytes.Contains(tail, []byte(`"input_tokens"`)) {
		for _, line := range bytes.Split(tail, []byte{'\n'}) {
			trimmed := bytes.TrimSpace(line)
			if bytes.HasPrefix(trimmed, []byte("data:")) {
				trimmed = bytes.TrimSpace(trimmed[5:])
			}
			if len(trimmed) < 2 || trimmed[0] != '{' {
				continue
			}
			root := gjson.ParseBytes(trimmed)
			u := root.Get("message.usage")
			if !u.Exists() {
				u = root.Get("usage")
			}
			if !u.Exists() || !u.IsObject() {
				continue
			}
			cRead := int(u.Get("cache_read_input_tokens").Int())
			cCreate := int(u.Get("cache_creation_input_tokens").Int())
			inU := int(u.Get("input_tokens").Int())
			outT := int(u.Get("output_tokens").Int())
			if cRead > *cacheTok {
				*cacheTok = cRead
			}
			if tot := inU + cRead + cCreate; tot > *promptTok {
				*promptTok = tot
			}
			if outT > *candTok {
				*candTok = outT
			}
		}
	}
}

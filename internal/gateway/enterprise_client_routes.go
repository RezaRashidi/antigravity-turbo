package gateway

import (
	"bytes"
	"compress/gzip"
	"context"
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
	var in struct {
		accounts.EnterpriseLoginRequest
		Activate *bool `json:"activate,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON"})
		return
	}
	acc, err := accounts.EnterpriseClientLogin(r.Context(), in.EnterpriseLoginRequest)
	if err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	accounts.InvalidateCache()
	em := ""
	if acc != nil {
		em = acc.Email
	}
	shouldActivate := in.Activate == nil || *in.Activate
	switchedToEnt := false
	if em != "" && shouldActivate {
		_ = accounts.SetActiveTarget(em, "both")
		accounts.InvalidateCache()
		switchedToEnt = true
	}
	snap := d.accountsLoad()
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

func (d *DaemonServer) refreshEnterpriseAccountsOnly(ctx context.Context, targetEmail string) bool {
	store := accounts.GetCachedStore()
	if store == nil {
		return false
	}
	refreshed := false
	for _, rec := range store.Ordered {
		if rec == nil || rec.Provider != "enterprise_hub" {
			continue
		}
		if targetEmail != "" && !strings.EqualFold(rec.Email, targetEmail) {
			continue
		}
		rCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		_ = accounts.RefreshEnterpriseQuota(rCtx, rec)
		cancel()
		refreshed = true
	}
	if refreshed {
		accounts.InvalidateCache()
	}
	return refreshed
}

func (d *DaemonServer) refreshAccountsForState(ctx context.Context, targetEmail string, force, emitNative bool) {
	if targetEmail == "" && d.isEnterpriseHubActiveForBridge() {
		// Zero-intl Enterprise Hub mode: refresh ONLY enterprise_hub accounts (<200ms)
		// and skip 20s+ Google/Codex/Keyring sweeps.
		d.refreshEnterpriseAccountsOnly(ctx, "")
		return
	}
	if targetEmail != "" {
		if store := accounts.GetCachedStore(); store != nil {
			if rec := store.ByID[strings.ToLower(strings.TrimSpace(targetEmail))]; rec != nil && rec.Provider == "enterprise_hub" {
				d.refreshEnterpriseAccountsOnly(ctx, targetEmail)
				return
			}
		}
	}
	imp, _ := accounts.SyncNativeAccounts()
	accounts.InvalidateCache()
	d.refreshNonGoogleAccounts(ctx, targetEmail)
	if targetEmail != "" {
		_, _ = accounts.RefreshAccount(targetEmail, force)
	} else {
		_, _ = accounts.RefreshAll(force)
	}
	accounts.InvalidateCache()
	if emitNative && imp > 0 {
		d.EmitUIEvent(UIEvent{Type: "accounts_updated", Reason: "native_sync"})
		d.getUIBridge().publish(uiBridgeEvent{Type: "accounts_updated", Provider: "google_oauth"})
	}
}

func (d *DaemonServer) refreshAccountsForExplicitRefresh(ctx context.Context, em string) accounts.Snapshot {
	if em == "" && d.isEnterpriseHubActiveForBridge() {
		d.refreshEnterpriseAccountsOnly(ctx, "")
		return d.accountsLoad()
	}
	if em != "" {
		if store := accounts.GetCachedStore(); store != nil {
			if rec := store.ByID[strings.ToLower(strings.TrimSpace(em))]; rec != nil && rec.Provider == "enterprise_hub" {
				d.refreshEnterpriseAccountsOnly(ctx, em)
				return d.accountsLoad()
			}
		}
	}
	d.refreshNonGoogleAccounts(ctx, em)
	var snap accounts.Snapshot
	if em != "" {
		snap, _ = accounts.RefreshAccount(em, true)
	} else {
		snap, _ = accounts.RefreshAll(true)
	}
	accounts.InvalidateCache()
	return snap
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

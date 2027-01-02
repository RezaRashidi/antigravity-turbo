package enterprise

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

const (
	secretKeyGoogleOAuthClientID     = "google_oauth_client_id"
	secretKeyGoogleOAuthClientSecret = "google_oauth_client_secret"
)

// OAuthCredStatus reports where Enterprise Hub resolves Google OAuth client credentials without exposing secrets.
type OAuthCredStatus struct {
	Configured     bool   `json:"configured"`
	Source         string `json:"source"`
	ClientIDPrefix string `json:"client_id_prefix,omitempty"`
	HasSecret      bool   `json:"has_secret"`
	DBConfigured   bool   `json:"db_configured"`
	DataDirPath    string `json:"data_dir_path,omitempty"`
}

// SetDataDir sets Enterprise Hub's isolated data directory so headless servers can also load <data-dir>/oauth_credentials.json.
func (p *IsolatedUpstreamPool) SetDataDir(dir string) {
	if p == nil {
		return
	}
	p.clientMu.Lock()
	p.dataDir = strings.TrimSpace(dir)
	p.clientMu.Unlock()
}

func (p *IsolatedUpstreamPool) getDataDir() string {
	if p == nil {
		return ""
	}
	p.clientMu.RLock()
	d := p.dataDir
	p.clientMu.RUnlock()
	return d
}

// ParseOAuthCredsJSON extracts client_id and client_secret from oauth_credentials.json or Google installed-app JSON.
func ParseOAuthCredsJSON(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("%w: empty OAuth credentials JSON", ErrInvalidInput)
	}
	var doc struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		Installed    *struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
		} `json:"installed"`
		Web *struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
		} `json:"web"`
	}
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return "", "", fmt.Errorf("%w: invalid OAuth credentials JSON", ErrInvalidInput)
	}
	cid, sec := strings.TrimSpace(doc.ClientID), strings.TrimSpace(doc.ClientSecret)
	if (cid == "" || sec == "") && doc.Installed != nil {
		cid, sec = strings.TrimSpace(doc.Installed.ClientID), strings.TrimSpace(doc.Installed.ClientSecret)
	}
	if (cid == "" || sec == "") && doc.Web != nil {
		cid, sec = strings.TrimSpace(doc.Web.ClientID), strings.TrimSpace(doc.Web.ClientSecret)
	}
	if cid == "" || sec == "" {
		return "", "", fmt.Errorf("%w: JSON must contain client_id and client_secret", ErrInvalidInput)
	}
	return cid, sec, nil
}

func maskOAuthClientID(cid string) string {
	cid = strings.TrimSpace(cid)
	if cid == "" {
		return ""
	}
	if len(cid) <= 22 {
		return cid
	}
	return cid[:22] + "..."
}

func (p *IsolatedUpstreamPool) loadDBOAuthCred(ctx context.Context) (accounts.GoogleOAuthCred, bool) {
	if p == nil || p.store == nil {
		return accounts.GoogleOAuthCred{}, false
	}
	cidRaw, err1 := p.store.GetSecret(ctx, secretKeyGoogleOAuthClientID)
	defer cidRaw.Clear()
	secRaw, err2 := p.store.GetSecret(ctx, secretKeyGoogleOAuthClientSecret)
	defer secRaw.Clear()
	if err1 != nil || err2 != nil {
		return accounts.GoogleOAuthCred{}, false
	}
	cid := strings.TrimSpace(string(cidRaw))
	sec := strings.TrimSpace(string(secRaw))
	if cid == "" || sec == "" {
		return accounts.GoogleOAuthCred{}, false
	}
	return accounts.GoogleOAuthCred{ClientID: cid, ClientSecret: sec}, true
}

func (p *IsolatedUpstreamPool) loadDataDirOAuthCred() (accounts.GoogleOAuthCred, bool) {
	dir := p.getDataDir()
	if dir == "" {
		return accounts.GoogleOAuthCred{}, false
	}
	raw, err := os.ReadFile(filepath.Join(dir, "oauth_credentials.json"))
	if err != nil {
		return accounts.GoogleOAuthCred{}, false
	}
	cid, sec, err := ParseOAuthCredsJSON(string(raw))
	if err != nil {
		return accounts.GoogleOAuthCred{}, false
	}
	return accounts.GoogleOAuthCred{ClientID: cid, ClientSecret: sec}, true
}

// discoverOAuthCreds resolves Google OAuth client credentials in priority order:
// 1) environment variables, 2) encrypted enterprise_secrets DB, 3) <data-dir>/oauth_credentials.json,
// 4) local Antigravity desktop installation discovery.
func (p *IsolatedUpstreamPool) discoverOAuthCreds(ctx context.Context, preferredClientID string) ([]accounts.GoogleOAuthCred, string) {
	var out []accounts.GoogleOAuthCred
	seen := map[string]bool{}
	primarySource := "none"
	add := func(cid, sec, src string) {
		cid, sec = strings.TrimSpace(cid), strings.TrimSpace(sec)
		if cid == "" || sec == "" {
			return
		}
		k := cid + "\x00" + sec
		if seen[k] {
			return
		}
		seen[k] = true
		if primarySource == "none" {
			primarySource = src
		}
		out = append(out, accounts.GoogleOAuthCred{ClientID: cid, ClientSecret: sec})
	}

	if envID, envSec := os.Getenv("ANTIGRAVITY_GOOGLE_CLIENT_ID"), os.Getenv("ANTIGRAVITY_GOOGLE_CLIENT_SECRET"); envID != "" && envSec != "" {
		add(envID, envSec, "env")
	}
	if dbCred, ok := p.loadDBOAuthCred(ctx); ok {
		add(dbCred.ClientID, dbCred.ClientSecret, "db")
	}
	if ddCred, ok := p.loadDataDirOAuthCred(); ok {
		add(ddCred.ClientID, ddCred.ClientSecret, "data_dir")
	}
	for _, c := range accounts.DiscoverAllGoogleOAuthCreds(preferredClientID) {
		add(c.ClientID, c.ClientSecret, "local_binary")
	}

	preferredClientID = strings.TrimSpace(preferredClientID)
	if preferredClientID != "" && len(out) > 1 {
		reordered := make([]accounts.GoogleOAuthCred, 0, len(out))
		for _, c := range out {
			if c.ClientID == preferredClientID {
				reordered = append(reordered, c)
			}
		}
		for _, c := range out {
			if c.ClientID != preferredClientID {
				reordered = append(reordered, c)
			}
		}
		out = reordered
	}
	return out, primarySource
}

// OAuthCredStatus inspects configured Google OAuth credentials without returning raw secret material.
func (p *IsolatedUpstreamPool) OAuthCredStatus(ctx context.Context) OAuthCredStatus {
	_, dbOK := p.loadDBOAuthCred(ctx)
	creds, src := p.discoverOAuthCreds(ctx, "")
	st := OAuthCredStatus{
		Configured:   len(creds) > 0,
		Source:       src,
		HasSecret:    len(creds) > 0,
		DBConfigured: dbOK,
	}
	if d := p.getDataDir(); d != "" {
		st.DataDirPath = filepath.Join(d, "oauth_credentials.json")
	}
	if len(creds) > 0 {
		chosen := creds[0]
		for _, c := range creds {
			if strings.HasPrefix(c.ClientID, "1071006060591-") {
				chosen = c
				break
			}
		}
		st.ClientIDPrefix = maskOAuthClientID(chosen.ClientID)
	}
	return st
}

// SaveOAuthCreds validates and persists Google OAuth client credentials encrypted in enterprise_secrets.
func (p *IsolatedUpstreamPool) SaveOAuthCreds(ctx context.Context, clientID, clientSecret string) error {
	if p == nil || p.store == nil {
		return fmt.Errorf("upstream store unavailable")
	}
	cid := strings.TrimSpace(clientID)
	sec := strings.TrimSpace(clientSecret)
	if cid == "" || sec == "" {
		return fmt.Errorf("%w: client_id and client_secret are required", ErrInvalidInput)
	}
	if !strings.Contains(cid, ".apps.googleusercontent.com") && !strings.Contains(cid, ".") {
		return fmt.Errorf("%w: invalid Google OAuth client_id format", ErrInvalidInput)
	}
	if len(sec) < 12 {
		return fmt.Errorf("%w: Google OAuth client_secret is too short", ErrInvalidInput)
	}
	if err := p.store.SetSecret(ctx, secretKeyGoogleOAuthClientID, cid); err != nil {
		return err
	}
	return p.store.SetSecret(ctx, secretKeyGoogleOAuthClientSecret, sec)
}

// ClearOAuthCreds removes stored Google OAuth client credentials from enterprise_secrets.
func (p *IsolatedUpstreamPool) ClearOAuthCreds(ctx context.Context) error {
	if p == nil || p.store == nil {
		return fmt.Errorf("upstream store unavailable")
	}
	if err := p.store.SetSecret(ctx, secretKeyGoogleOAuthClientID, ""); err != nil {
		return err
	}
	return p.store.SetSecret(ctx, secretKeyGoogleOAuthClientSecret, "")
}

// AutoSeedOAuthCreds persists verified OAuth client credentials into enterprise_secrets if not yet stored,
// so migrating enterprise.db + master.key to a headless Linux server works without desktop Antigravity.
func (p *IsolatedUpstreamPool) AutoSeedOAuthCreds(ctx context.Context, cred accounts.GoogleOAuthCred) {
	if p == nil || p.store == nil {
		return
	}
	cid := strings.TrimSpace(cred.ClientID)
	sec := strings.TrimSpace(cred.ClientSecret)
	if cid == "" || sec == "" {
		return
	}
	if _, already := p.loadDBOAuthCred(ctx); already {
		return
	}
	if err := p.SaveOAuthCreds(ctx, cid, sec); err == nil && p.hubLog != nil {
		p.hubLog.Info("oauth", "persisted verified Google OAuth client credentials encrypted in enterprise DB", map[string]any{
			"client_id_prefix": maskOAuthClientID(cid),
		})
	}
}

// UpstreamOAuthStatus inspects current Google OAuth client credential discovery status on Hub.
func (h *Hub) UpstreamOAuthStatus(ctx context.Context) OAuthCredStatus {
	if h == nil || h.isoPool == nil {
		return OAuthCredStatus{Source: "none"}
	}
	return h.isoPool.OAuthCredStatus(ctx)
}

// AutoSeedDiscoveredOAuthCreds captures any locally discovered consumer OAuth client credentials into enterprise_secrets.
func (h *Hub) AutoSeedDiscoveredOAuthCreds(ctx context.Context) {
	if h == nil || h.isoPool == nil {
		return
	}
	creds, _ := h.isoPool.discoverOAuthCreds(ctx, "")
	if len(creds) == 0 {
		return
	}
	chosen := creds[0]
	for _, c := range creds {
		if strings.HasPrefix(c.ClientID, "1071006060591-") {
			chosen = c
			break
		}
	}
	h.isoPool.AutoSeedOAuthCreds(ctx, chosen)
}

// ConfigureOAuthCredentials updates or clears encrypted Google OAuth client credentials (used by CLI & setup).
func (h *Hub) ConfigureOAuthCredentials(ctx context.Context, clientID, clientSecret, rawJSON string, clear bool) (OAuthCredStatus, error) {
	if h == nil || h.isoPool == nil {
		return OAuthCredStatus{}, fmt.Errorf("isolated upstream pool unavailable")
	}
	if clear {
		if err := h.isoPool.ClearOAuthCreds(ctx); err != nil {
			return OAuthCredStatus{}, err
		}
		return h.isoPool.OAuthCredStatus(ctx), nil
	}
	if strings.TrimSpace(rawJSON) != "" {
		cid, sec, err := ParseOAuthCredsJSON(rawJSON)
		if err != nil {
			return OAuthCredStatus{}, err
		}
		clientID, clientSecret = cid, sec
	}
	if err := h.isoPool.SaveOAuthCreds(ctx, clientID, clientSecret); err != nil {
		return OAuthCredStatus{}, err
	}
	return h.isoPool.OAuthCredStatus(ctx), nil
}

func (h *Hub) handleAdminUpstreamOAuthConfig(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if h.isoPool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "isolated pool unavailable"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"oauth_status": h.isoPool.OAuthCredStatus(r.Context()),
		})
	case http.MethodPut, http.MethodPost:
		var in struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
			RawJSON      string `json:"raw_json"`
			Clear        bool   `json:"clear"`
		}
		if err := DecodeStrictJSON(w, r, 32<<10, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		st, err := h.ConfigureOAuthCredentials(r.Context(), in.ClientID, in.ClientSecret, in.RawJSON, in.Clear)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": redact.Text(err.Error())})
			return
		}
		action := "upstream_oauth_config_save"
		if in.Clear {
			action = "upstream_oauth_config_clear"
		}
		_ = h.audit.Append(r.Context(), sess.Username, action, st.ClientIDPrefix, clientIP, map[string]any{
			"configured":    st.Configured,
			"source":        st.Source,
			"db_configured": st.DBConfigured,
		})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "oauth_status": st})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET or PUT required"})
	}
}

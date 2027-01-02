package enterprise

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/tidwall/gjson"
)

// StartGoogleOAuth creates a headless-friendly Google OAuth login URL for adding a server Ultra account.
func (p *IsolatedUpstreamPool) StartGoogleOAuth() (sessionID, authURL string, err error) {
	creds, _ := p.discoverOAuthCreds(context.Background(), "")
	if len(creds) == 0 {
		return "", "", fmt.Errorf("no Google OAuth client credentials configured; configure them in Upstream Pool -> Google OAuth Client Credentials, run `antigravity-turbo enterprise oauth-config --from-file ...`, or set ANTIGRAVITY_GOOGLE_CLIENT_ID/SECRET")
	}
	// Prefer the primary consumer OAuth client (1071006060591-) when discovered.
	cred := creds[0]
	for _, c := range creds {
		if strings.HasPrefix(c.ClientID, "1071006060591-") {
			cred = c
			break
		}
	}
	sameCID := make([]accounts.GoogleOAuthCred, 0, len(creds))
	for _, c := range creds {
		if c.ClientID == cred.ClientID {
			sameCID = append(sameCID, c)
		}
	}
	sid, err := GenerateRandomHex(12)
	if err != nil {
		return "", "", err
	}
	state, err := GenerateRandomHex(24)
	if err != nil {
		return "", "", err
	}
	q := url.Values{
		"client_id":     {cred.ClientID},
		"redirect_uri":  {enterpriseOAuthRedir},
		"response_type": {"code"},
		"access_type":   {"offline"},
		"prompt":        {"consent select_account"},
		"state":         {state},
		"scope": {"openid profile email https://www.googleapis.com/auth/cloud-platform " +
			"https://www.googleapis.com/auth/aicode " +
			"https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile " +
			"https://www.googleapis.com/auth/cclog https://www.googleapis.com/auth/experimentsandconfigs"},
	}
	p.oauthMu.Lock()
	now := time.Now()
	for k, v := range p.oauthFlows {
		if now.After(v.expiresAt) {
			delete(p.oauthFlows, k)
		}
	}
	p.oauthFlows[sid] = &pendingOAuthFlow{
		sessionID: sid,
		state:     state,
		creds:     sameCID,
		expiresAt: now.Add(15 * time.Minute),
	}
	p.oauthMu.Unlock()
	p.hubLog.Info("oauth", "started Google OAuth session for server account", map[string]any{"session_id": sid, "proxy": p.ProxySummary()})
	return sid, googleOAuthAuthURL + "?" + q.Encode(), nil
}

// CompleteGoogleOAuth exchanges a pasted callback URL (or raw authorization code) and saves the account encrypted.
func (p *IsolatedUpstreamPool) CompleteGoogleOAuth(ctx context.Context, sessionID, callbackInput, label string) (*UpstreamAccountView, error) {
	p.oauthMu.Lock()
	flow, ok := p.oauthFlows[sessionID]
	if ok && time.Now().After(flow.expiresAt) {
		delete(p.oauthFlows, sessionID)
		ok = false
	}
	p.oauthMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: OAuth session expired or not found", ErrInvalidInput)
	}

	raw := strings.TrimSpace(callbackInput)
	if !strings.Contains(raw, "://") && !strings.Contains(raw, "state=") {
		return nil, fmt.Errorf("%w: paste the full redirect callback URL including state parameter", ErrInvalidInput)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid redirect URL", ErrInvalidInput)
	}
	code := strings.TrimSpace(u.Query().Get("code"))
	gotState := strings.TrimSpace(u.Query().Get("state"))
	if gotState == "" || len(gotState) != len(flow.state) || subtle.ConstantTimeCompare([]byte(gotState), []byte(flow.state)) != 1 {
		return nil, fmt.Errorf("%w: OAuth state missing or mismatch", ErrForbidden)
	}
	if code == "" {
		return nil, fmt.Errorf("%w: authorization code missing in redirect URL", ErrInvalidInput)
	}

	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Error        string `json:"error"`
	}
	var winCID string
	var winCred accounts.GoogleOAuthCred
	for _, cand := range flow.creds {
		form := url.Values{
			"code":          {code},
			"client_id":     {cand.ClientID},
			"client_secret": {cand.ClientSecret},
			"redirect_uri":  {enterpriseOAuthRedir},
			"grant_type":    {"authorization_code"},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, googleOAuthTokenURL, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", p.EffectiveUserAgent())
		start := time.Now()
		resp, err := p.client().Do(req)
		if err != nil {
			p.hubLog.Error("oauth", "google token exchange transport error", map[string]any{"proxy": p.ProxySummary(), "latency_ms": time.Since(start).Milliseconds(), "error": err.Error()})
			return nil, fmt.Errorf("google token exchange (proxy=%s): %w", p.ProxySummary(), err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		_ = resp.Body.Close()
		tokResp = struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiresIn    int64  `json:"expires_in"`
			Error        string `json:"error"`
		}{}
		if json.Unmarshal(body, &tokResp) == nil && tokResp.AccessToken != "" {
			winCID = cand.ClientID
			winCred = cand
			break
		}
	}
	if tokResp.AccessToken == "" {
		p.hubLog.Error("oauth", "google OAuth token exchange rejected", map[string]any{"proxy": p.ProxySummary(), "oauth_error": tokResp.Error})
		return nil, fmt.Errorf("google OAuth token exchange failed (%s)", tokResp.Error)
	}
	p.AutoSeedOAuthCreds(ctx, winCred)

	// Fetch account email from Google UserInfo.
	uReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, googleOAuthUserInfoURL, nil)
	uReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	uReq.Header.Set("User-Agent", p.EffectiveUserAgent())
	uResp, err := p.client().Do(uReq)
	if err != nil {
		p.hubLog.Error("oauth", "google userinfo fetch failed", map[string]any{"proxy": p.ProxySummary(), "error": err.Error()})
		return nil, fmt.Errorf("fetch google userinfo: %w", err)
	}
	uBody, _ := io.ReadAll(io.LimitReader(uResp.Body, 256<<10))
	_ = uResp.Body.Close()
	email := strings.ToLower(strings.TrimSpace(gjson.GetBytes(uBody, "email").String()))
	if email == "" {
		return nil, fmt.Errorf("could not read email from Google userinfo")
	}

	p.oauthMu.Lock()
	delete(p.oauthFlows, sessionID)
	p.oauthMu.Unlock()

	exp := time.Now().UTC().Add(time.Duration(maxInt64(tokResp.ExpiresIn, 3000)) * time.Second)
	view, err := p.store.UpsertUpstreamAccount(ctx, UpsertUpstreamInput{
		Email:        email,
		Label:        label,
		ClientID:     winCID,
		AuthMethod:   "consumer",
		AccessToken:  tokResp.AccessToken,
		RefreshToken: tokResp.RefreshToken,
		TokenExpiry:  exp,
		Enabled:      true,
		Priority:     100,
	})
	if err != nil {
		return nil, err
	}
	p.InvalidateAccountCache(view.ID)
	_ = p.RefreshAccount(ctx, view.ID)
	p.hubLog.Info("oauth", "server Google account connected via OAuth", map[string]any{"email": email, "label": label, "proxy": p.ProxySummary()})
	return p.store.GetUpstreamAccountByEmail(ctx, email)
}

// ImportAccountJSON imports an exported Antigravity Google account JSON directly into the isolated server DB.
func (p *IsolatedUpstreamPool) ImportAccountJSON(ctx context.Context, rawJSON []byte, label string) (*UpstreamAccountView, error) {
	email := strings.ToLower(strings.TrimSpace(gjson.GetBytes(rawJSON, "email").String()))
	accTok := strings.TrimSpace(gjson.GetBytes(rawJSON, "token.access_token").String())
	if accTok == "" {
		accTok = strings.TrimSpace(gjson.GetBytes(rawJSON, "access_token").String())
	}
	refTok := strings.TrimSpace(gjson.GetBytes(rawJSON, "token.refresh_token").String())
	if refTok == "" {
		refTok = strings.TrimSpace(gjson.GetBytes(rawJSON, "refresh_token").String())
	}
	cid := strings.TrimSpace(gjson.GetBytes(rawJSON, "token.client_id").String())
	if cid == "" {
		cid = strings.TrimSpace(gjson.GetBytes(rawJSON, "client_id").String())
	}
	csec := strings.TrimSpace(gjson.GetBytes(rawJSON, "token.client_secret").String())
	if csec == "" {
		csec = strings.TrimSpace(gjson.GetBytes(rawJSON, "client_secret").String())
	}
	if cid != "" && csec != "" {
		p.AutoSeedOAuthCreds(ctx, accounts.GoogleOAuthCred{ClientID: cid, ClientSecret: csec})
	}
	proj := strings.TrimSpace(gjson.GetBytes(rawJSON, "cloudaicompanion_project").String())
	authMeth := strings.TrimSpace(gjson.GetBytes(rawJSON, "auth_method").String())
	if email == "" || (accTok == "" && refTok == "") {
		return nil, fmt.Errorf("%w: JSON must contain email and token.refresh_token/access_token", ErrInvalidInput)
	}
	var exp time.Time
	if s := strings.TrimSpace(gjson.GetBytes(rawJSON, "token.expiry").String()); s != "" {
		exp, _ = time.Parse(time.RFC3339, s)
	}
	view, err := p.store.UpsertUpstreamAccount(ctx, UpsertUpstreamInput{
		Email:        email,
		Label:        label,
		ProjectID:    proj,
		ClientID:     cid,
		AuthMethod:   authMeth,
		AccessToken:  accTok,
		RefreshToken: refTok,
		TokenExpiry:  exp,
		Enabled:      true,
		Priority:     100,
	})
	if err != nil {
		return nil, err
	}
	p.InvalidateAccountCache(view.ID)
	_ = p.RefreshAccount(ctx, view.ID)
	p.hubLog.Info("oauth", "server Google account imported via JSON", map[string]any{"email": email, "label": label, "proxy": p.ProxySummary()})
	return p.store.GetUpstreamAccountByEmail(ctx, email)
}

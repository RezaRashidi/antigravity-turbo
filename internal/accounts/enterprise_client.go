package accounts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

// EnterpriseModelQuota mirrors per-model token quotas returned by Antigravity Enterprise Hub.
type EnterpriseModelQuota struct {
	ModelID           string  `json:"model_id"`
	DisplayName       string  `json:"display_name,omitempty"`
	Family            string  `json:"family"`
	RemainingFraction float64 `json:"remaining_fraction"`
	RemainingPct      int     `json:"remaining_pct"`
	Used5hTokens      int64   `json:"used_5h_tokens"`
	Limit5hTokens     int64   `json:"limit_5h_tokens"`
	UsedWeeklyTokens  int64   `json:"used_weekly_tokens"`
	LimitWeeklyTokens int64   `json:"limit_weekly_tokens"`
	ResetTime         string  `json:"reset_time"`
}

// EnterpriseLoginRequest carries parameters for connecting an Antigravity client to Enterprise Hub.
type EnterpriseLoginRequest struct {
	ConnectLink  string `json:"connect_link,omitempty"`
	ServerURL    string `json:"server_url"`
	Username     string `json:"username,omitempty"`
	Password     string `json:"password,omitempty"`
	TOTPCode     string `json:"totp_code,omitempty"`
	Token        string `json:"token,omitempty"`
	TLSPinSHA256 string `json:"tls_pin_sha256,omitempty"`
	AllowLANHTTP bool   `json:"allow_lan_http,omitempty"`
	Label        string `json:"label,omitempty"`
}

// ParseEnterpriseConnectLink parses a one-click agy-ent://<host[:port]> link carrying either
// a 24h single-use invite=<agy_inv_...> code (checked first) or a legacy token=<agy_ent_...>.
func ParseEnterpriseConnectLink(raw string) (serverURL, token, org string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "", fmt.Errorf("empty connect link")
	}
	u, pErr := url.Parse(trimmed)
	if pErr != nil || !strings.EqualFold(u.Scheme, "agy-ent") {
		return "", "", "", fmt.Errorf("invalid connect link (must start with agy-ent://)")
	}
	host := strings.TrimSpace(u.Host)
	if host == "" {
		return "", "", "", fmt.Errorf("connect link missing server host")
	}
	q := u.Query()
	if inv := strings.TrimSpace(q.Get("invite")); inv != "" {
		if !strings.HasPrefix(inv, "agy_inv_") {
			return "", "", "", fmt.Errorf("connect link has invalid agy_inv_ invite code")
		}
		token = inv
	} else {
		token = strings.TrimSpace(q.Get("token"))
		if token == "" || !strings.HasPrefix(token, "agy_ent_") {
			return "", "", "", fmt.Errorf("connect link missing valid agy_inv_ invite or agy_ent_ token")
		}
	}
	scheme := strings.ToLower(strings.TrimSpace(q.Get("scheme")))
	if scheme == "" {
		scheme = "https"
	}
	if scheme != "http" && scheme != "https" {
		return "", "", "", fmt.Errorf("unsupported connect link scheme %q", scheme)
	}
	org = strings.TrimSpace(q.Get("org"))
	pathSuffix := strings.TrimRight(strings.TrimSpace(u.Path), "/")
	serverURL = fmt.Sprintf("%s://%s%s", scheme, host, pathSuffix)
	return serverURL, token, org, nil
}

// ValidateEnterpriseServerURL enforces HTTPS for public Internet hosts and blocks cloud metadata/SSRF.
// Plain HTTP is allowed only for loopback or RFC1918 LAN targets with allowLANHTTP=true.
// DNS-rebinding SSRF for public hostnames is enforced at TCP dial time via netprobe.NewSafeDialContext.
func ValidateEnterpriseServerURL(_ context.Context, rawURL string, allowLANHTTP bool) (string, bool, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" {
		return "", false, fmt.Errorf("invalid enterprise server URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false, fmt.Errorf("enterprise server URL must not contain credentials, query, or fragment")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", false, fmt.Errorf("unsupported URL scheme %q (expected https)", u.Scheme)
	}
	host := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
	ip := net.ParseIP(host)
	isLoopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	isLAN := isLoopback || (ip != nil && ip.IsPrivate())
	if ip != nil && (ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()) {
		return "", false, fmt.Errorf("link-local metadata host %q is blocked", host)
	}
	if !isLAN {
		if scheme != "https" {
			return "", false, fmt.Errorf("HTTPS is required for public enterprise servers")
		}
		if strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
			return "", false, fmt.Errorf("refusing local/internal hostname %q", host)
		}
		if ip != nil && netprobe.IsDisallowedRemoteIP(ip) {
			return "", false, fmt.Errorf("refusing disallowed IP %s", ip.String())
		}
		return trimmed, false, nil
	}
	if scheme == "http" && !(allowLANHTTP || isLoopback) {
		return "", false, fmt.Errorf("plain HTTP on LAN requires allow_lan_http=true")
	}
	return trimmed, true, nil
}

// BuildEnterpriseHTTPClient returns a lightweight HTTP client sharing a pooled, SSRF-hardened transport
// that blocks redirect Authorization leakage and enforces optional SHA-256 SPKI certificate pinning.
func BuildEnterpriseHTTPClient(tlsPinSHA256 string, isLAN bool, timeout time.Duration) *http.Client {
	// timeout == 0 MUST stay 0 so SSE streams are bounded by r.Context() instead of a 15s hard cutoff.
	if timeout < 0 {
		timeout = 15 * time.Second
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: enterpriseHTTPTransport(tlsPinSHA256, isLAN),
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			// Never leak Authorization: Bearer agy_ent_... across HTTP redirects.
			return http.ErrUseLastResponse
		},
	}
}

type enterpriseQuotaAPIResp struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error"`
	PublicURL string `json:"public_url"`
	Quota     struct {
		UserID         string                 `json:"user_id"`
		Username       string                 `json:"username"`
		DisplayName    string                 `json:"display_name"`
		OrgName        string                 `json:"org_name"`
		Status         string                 `json:"status"`
		BoostActive    bool                   `json:"boost_active"`
		BoostExpiresAt string                 `json:"boost_expires_at"`
		ReserveActive  bool                   `json:"reserve_active"`
		Quotas         []QuotaBucket          `json:"quotas"`
		ModelQuotas    []EnterpriseModelQuota `json:"model_quotas"`
		AllowedModels  []string               `json:"allowed_models"`
	} `json:"quota"`
}

// EnterpriseClientLogin authenticates with an Enterprise Hub (via password or direct token),
// fetches initial quotas & allowed models, and persists the isolated enterprise_hub account atomically.
func EnterpriseClientLogin(ctx context.Context, in EnterpriseLoginRequest) (*Account, error) {
	if strings.TrimSpace(in.ConnectLink) != "" {
		srvURL, tok, org, pErr := ParseEnterpriseConnectLink(in.ConnectLink)
		if pErr != nil {
			return nil, pErr
		}
		in.ServerURL = srvURL
		in.Token = tok
		if strings.TrimSpace(in.Label) == "" && org != "" {
			in.Label = org
		}
		if parsedSrv, uErr := url.Parse(srvURL); uErr == nil && strings.EqualFold(parsedSrv.Scheme, "http") {
			h := strings.ToLower(strings.Trim(parsedSrv.Hostname(), "[]"))
			if ip := net.ParseIP(h); h == "localhost" || (ip != nil && (ip.IsLoopback() || ip.IsPrivate())) {
				in.AllowLANHTTP = true
			}
		}
	}
	serverURL, isLAN, err := ValidateEnterpriseServerURL(ctx, in.ServerURL, in.AllowLANHTTP)
	if err != nil {
		return nil, err
	}
	client := BuildEnterpriseHTTPClient(in.TLSPinSHA256, isLAN, 15*time.Second)

	bearer := strings.TrimSpace(in.Token)
	var snap enterpriseQuotaAPIResp
	if bearer == "" {
		if strings.TrimSpace(in.Username) == "" || in.Password == "" {
			return nil, fmt.Errorf("username and password (or direct token) are required")
		}
		hostName, _ := os.Hostname()
		payload, _ := json.Marshal(map[string]any{
			"username":    strings.TrimSpace(in.Username),
			"password":    in.Password,
			"totp_code":   strings.TrimSpace(in.TOTPCode),
			"issue_token": true,
			"token_label": nonEmptyOr(in.Label, "antigravity-client"),
			"device_info": hostName,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL+"/enterprise/api/auth/login", bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("connect enterprise hub: %w", err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var loginRes struct {
			OK           bool            `json:"ok"`
			Error        string          `json:"error"`
			TOTPRequired bool            `json:"totp_required"`
			Token        string          `json:"token"`
			Username     string          `json:"username"`
			DisplayName  string          `json:"display_name"`
			OrgName      string          `json:"org_name"`
			Quota        json.RawMessage `json:"quota"`
		}
		_ = json.Unmarshal(raw, &loginRes)
		if resp.StatusCode != http.StatusOK || !loginRes.OK || loginRes.Token == "" {
			if loginRes.TOTPRequired {
				return nil, fmt.Errorf("2FA TOTP code required")
			}
			return nil, fmt.Errorf("enterprise login failed: %s", nonEmptyOr(loginRes.Error, fmt.Sprintf("HTTP %d", resp.StatusCode)))
		}
		bearer = loginRes.Token
		_ = json.Unmarshal(loginRes.Quota, &snap.Quota)
		if snap.Quota.Username == "" {
			snap.Quota.Username = loginRes.Username
		}
		if snap.Quota.OrgName == "" {
			snap.Quota.OrgName = loginRes.OrgName
		}
		if snap.Quota.DisplayName == "" {
			snap.Quota.DisplayName = loginRes.DisplayName
		}
	} else if strings.HasPrefix(bearer, "agy_inv_") {
		redeemedTok, redeemedSnap, rErr := redeemEnterpriseInvite(ctx, client, serverURL, bearer)
		if rErr != nil {
			return nil, rErr
		}
		bearer = redeemedTok
		snap = redeemedSnap
	} else {
		qResp, err := fetchEnterpriseQuotaAPI(ctx, client, serverURL, bearer)
		if err != nil {
			return nil, err
		}
		snap = *qResp
	}

	u, _ := url.Parse(serverURL)
	host := strings.ToLower(u.Host)
	sum := sha256.Sum256([]byte(host))
	hostHash := hex.EncodeToString(sum[:4])
	uname := strings.ToLower(strings.TrimSpace(snap.Quota.Username))
	if uname == "" {
		uname = "user"
	}
	accountID := fmt.Sprintf("enterprise-%s-%s", sanitizeAccountFilename(uname), hostHash)
	orgName := nonEmptyOr(snap.Quota.OrgName, host)
	dispName := nonEmptyOr(snap.Quota.DisplayName, uname)

	nowISO := time.Now().UTC().Format(time.RFC3339)
	doc := map[string]any{
		"email":               accountID,
		"display_email":       fmt.Sprintf("%s @ %s", dispName, orgName),
		"provider":            "enterprise_hub",
		"label":               nonEmptyOr(in.Label, orgName),
		"name":                dispName,
		"plan":                "Enterprise Hub",
		"tier":                "Enterprise",
		"tier_type":           "Enterprise",
		"base_url":            serverURL,
		"enterprise_url":      serverURL,
		"enterprise_user":     uname,
		"enterprise_org":      orgName,
		"tls_pin_sha256":      strings.TrimSpace(in.TLSPinSHA256),
		"allow_lan_http":      in.AllowLANHTTP,
		"license_status":      "ok",
		"quotas":              snap.Quota.Quotas,
		"model_quotas":        snap.Quota.ModelQuotas,
		"available_models":    snap.Quota.AllowedModels,
		"available_model_ids": snap.Quota.AllowedModels,
		"model_count":         len(snap.Quota.AllowedModels),
		"boost_active":        snap.Quota.BoostActive,
		"boost_expires_at":    snap.Quota.BoostExpiresAt,
		"reserve_active":      snap.Quota.ReserveActive,
		"quotas_updated_at":   nowISO,
		"updated_at":          nowISO,
		"token": map[string]any{
			"access_token": bearer,
			"token_type":   "Bearer",
		},
	}

	accDir := AccountsDir()
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		return nil, err
	}
	fp := filepath.Join(accDir, sanitizeAccountFilename(accountID)+".json")
	b, _ := json.MarshalIndent(doc, "", "  ")
	if err := safefs.WriteFileAtomic(fp, b, 0o600); err != nil {
		return nil, err
	}
	InvalidateCache()
	cs := GetCachedStore()
	if cs != nil {
		for _, a := range cs.Snapshot.Accounts {
			if strings.EqualFold(a.Email, accountID) {
				cp := a
				return &cp, nil
			}
		}
	}
	return &Account{Email: accountID, DisplayEmail: fmt.Sprintf("%s @ %s", dispName, orgName), Provider: "enterprise_hub", LicenseStatus: "ok"}, nil
}

func redeemEnterpriseInvite(ctx context.Context, client *http.Client, serverURL, inviteCode string) (string, enterpriseQuotaAPIResp, error) {
	hostName, _ := os.Hostname()
	deviceInfo := strings.TrimSpace(hostName)
	if deviceInfo == "" {
		deviceInfo = runtime.GOOS
	}
	payload, _ := json.Marshal(map[string]any{
		"invite_code": inviteCode,
		"device_info": deviceInfo,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL+"/enterprise/api/auth/invite/redeem", bytes.NewReader(payload))
	if err != nil {
		return "", enterpriseQuotaAPIResp{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", enterpriseQuotaAPIResp{}, fmt.Errorf("connect enterprise hub: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var res struct {
		OK          bool            `json:"ok"`
		Error       string          `json:"error"`
		Code        string          `json:"code"`
		Token       string          `json:"token"`
		Username    string          `json:"username"`
		DisplayName string          `json:"display_name"`
		OrgName     string          `json:"org_name"`
		Quota       json.RawMessage `json:"quota"`
	}
	_ = json.Unmarshal(raw, &res)
	if resp.StatusCode != http.StatusOK || !res.OK || res.Token == "" {
		errCode := strings.ToLower(strings.TrimSpace(nonEmptyOr(res.Code, res.Error)))
		errMsg := strings.ToLower(strings.TrimSpace(res.Error))
		switch {
		case errCode == "invite_expired" || errMsg == "invite_expired":
			return "", enterpriseQuotaAPIResp{}, fmt.Errorf("Invite link expired (24h limit). Please ask your administrator for a new invite link.")
		case errCode == "invite_already_used" || errMsg == "invite_already_used":
			return "", enterpriseQuotaAPIResp{}, fmt.Errorf("Invite link was already used on another device. Please ask your administrator for a new invite link.")
		case errCode == "invite_revoked" || errMsg == "invite_revoked":
			return "", enterpriseQuotaAPIResp{}, fmt.Errorf("Invite link was revoked by your administrator.")
		}
		if resp.StatusCode == http.StatusGone {
			return "", enterpriseQuotaAPIResp{}, fmt.Errorf("Invite link is no longer valid (%s). Please ask your administrator for a new invite link.", nonEmptyOr(res.Error, "HTTP 410"))
		}
		return "", enterpriseQuotaAPIResp{}, fmt.Errorf("enterprise invite redeem failed: %s", nonEmptyOr(res.Error, fmt.Sprintf("HTTP %d", resp.StatusCode)))
	}
	var snap enterpriseQuotaAPIResp
	_ = json.Unmarshal(res.Quota, &snap.Quota)
	if snap.Quota.Username == "" {
		snap.Quota.Username = res.Username
	}
	if snap.Quota.OrgName == "" {
		snap.Quota.OrgName = res.OrgName
	}
	if snap.Quota.DisplayName == "" {
		snap.Quota.DisplayName = res.DisplayName
	}
	return res.Token, snap, nil
}

func fetchEnterpriseQuotaAPI(ctx context.Context, client *http.Client, serverURL, bearer string) (*enterpriseQuotaAPIResp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serverURL+"/enterprise/api/me/quota", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out enterpriseQuotaAPIResp
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("HTTP 401: invalid or revoked enterprise token")
	}
	if resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("HTTP 403: %s", nonEmptyOr(out.Error, "enterprise account suspended or IP denied"))
	}
	if resp.StatusCode != http.StatusOK || !out.OK {
		return nil, fmt.Errorf("enterprise quota HTTP %d: %s", resp.StatusCode, out.Error)
	}
	return &out, nil
}

// RefreshEnterpriseQuota refreshes quotas, per-model token caps, and allowed models from Enterprise Hub.
func RefreshEnterpriseQuota(ctx context.Context, rec *RawAccountRecord) error {
	if rec == nil || rec.Provider != "enterprise_hub" {
		return nil
	}
	rawURL := strings.TrimSpace(rec.BaseURL)
	if rawURL == "" && rec.RawDoc != nil {
		rawURL, _ = rec.RawDoc["enterprise_url"].(string)
	}
	tok := rec.AccessToken.Raw()
	if rawURL == "" || tok == "" {
		return nil
	}
	allowLAN := false
	tlsPin := ""
	if rec.RawDoc != nil {
		allowLAN, _ = rec.RawDoc["allow_lan_http"].(bool)
		tlsPin, _ = rec.RawDoc["tls_pin_sha256"].(string)
	}
	serverURL, isLAN, err := ValidateEnterpriseServerURL(ctx, rawURL, allowLAN)
	if err != nil {
		return err
	}
	flightKey := "ent:" + strings.ToLower(strings.TrimSpace(rec.Email))
	_, err, _ = quotaFlight.Do(flightKey, func() (any, error) {
		client := BuildEnterpriseHTTPClient(tlsPin, isLAN, 10*time.Second)
		res, qErr := fetchEnterpriseQuotaAPI(ctx, client, serverURL, tok)
		if qErr != nil {
			low := strings.ToLower(qErr.Error())
			if strings.Contains(low, "401") {
				MarkAccountUnhealthyDisk(rec.Email, HealthDecision{Reason: "auth_failed", ReasonCode: "HTTP_401", ErrorBadge: "401", Message: qErr.Error(), Cooldown: 5 * time.Minute}, "enterprise_quota")
			} else if strings.Contains(low, "403") {
				MarkAccountUnhealthyDisk(rec.Email, HealthDecision{Reason: "no_license", ReasonCode: "SUSPENDED", ErrorBadge: "SUSPENDED", Message: qErr.Error(), Cooldown: 10 * time.Minute}, "enterprise_quota")
			}
			return nil, qErr
		}
		nowISO := time.Now().UTC().Format(time.RFC3339)
		mutateAccountDoc(rec.Email, func(doc map[string]any) bool {
			clearHealthFieldsInDoc(doc)
			doc["license_status"] = "ok"
			doc["quotas"] = res.Quota.Quotas
			doc["model_quotas"] = res.Quota.ModelQuotas
			doc["available_models"] = res.Quota.AllowedModels
			doc["available_model_ids"] = res.Quota.AllowedModels
			doc["model_count"] = len(res.Quota.AllowedModels)
			doc["boost_active"] = res.Quota.BoostActive
			doc["boost_expires_at"] = res.Quota.BoostExpiresAt
			doc["reserve_active"] = res.Quota.ReserveActive
			doc["quotas_updated_at"] = nowISO
			doc["updated_at"] = nowISO
			return true
		})
		notifyQuotaUpdated(rec.Email)
		return nil, nil
	})
	return err
}

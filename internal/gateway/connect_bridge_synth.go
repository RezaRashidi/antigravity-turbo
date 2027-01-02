package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func (d *DaemonServer) isEnterpriseHubActiveForBridge() bool {
	tgt := d.activeEnterpriseProxyTarget()
	if tgt.Scope == "enterprise_domain" || tgt.Scope == "enterprise_lan" {
		return true
	}
	store := d.accountsLoad()
	cached := accounts.GetCachedStore()
	if cached == nil {
		return false
	}
	for _, em := range []string{store.ActiveDefault, store.ActiveApp, store.ActiveIde} {
		k := strings.ToLower(strings.TrimSpace(em))
		if k == "" {
			continue
		}
		if rec := cached.ByID[k]; rec != nil && rec.Provider == "enterprise_hub" {
			return true
		}
	}
	return false
}

func (d *DaemonServer) shouldInterceptGoogleAuthBridge(host string, portNum int) bool {
	if portNum != 443 {
		return false
	}
	isAuthHost := strings.EqualFold(host, "www.googleapis.com") ||
		strings.EqualFold(host, "people.googleapis.com") ||
		strings.EqualFold(host, "oauth2.googleapis.com")
	if !isAuthHost {
		return false
	}
	return accounts.IsEnterpriseBridgeTokenActive() || d.isEnterpriseHubActiveForBridge()
}

func isOAuthRefreshTokenBody(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return false
	}
	if trimmed[0] == '{' {
		var doc struct {
			GrantType string `json:"grant_type"`
		}
		if json.Unmarshal(trimmed, &doc) == nil {
			return strings.EqualFold(strings.TrimSpace(doc.GrantType), "refresh_token")
		}
		return false
	}
	vals, err := url.ParseQuery(string(trimmed))
	if err != nil {
		return strings.Contains(string(trimmed), "grant_type=refresh_token")
	}
	return strings.EqualFold(strings.TrimSpace(vals.Get("grant_type")), "refresh_token")
}

func writeLocalBridgeJSON(conn net.Conn, statusLine string, payload []byte) {
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", statusLine, len(payload), payload)
}

// tryServeSyntheticGoogleAuth locally satisfies Google OAuth refresh, userinfo, tokeninfo,
// and People API probes when the onboarding bridge OR an Enterprise Hub account is active,
// eliminating all Google internet/VPN dependencies for Enterprise workspaces on Windows/macOS/Linux.
func (d *DaemonServer) tryServeSyntheticGoogleAuth(tConn net.Conn, req *http.Request, targetHost string, entActive bool) (bool, []byte) {
	isBridgeTok := isBridgeUserInfoRequest(req)

	if strings.EqualFold(targetHost, "oauth2.googleapis.com") {
		var bodyBuf []byte
		if req.Body != nil {
			bodyBuf, _ = io.ReadAll(io.LimitReader(req.Body, 64<<10))
		}
		if req.URL.Path == "/token" && (isBridgeTok || (entActive && isOAuthRefreshTokenBody(bodyBuf))) {
			payload, _ := json.Marshal(map[string]any{
				"access_token": accounts.EnterpriseBridgeAccessToken,
				"token_type":   "Bearer",
				"expires_in":   3600,
				"scope":        bridgeOAuthScopes,
			})
			writeLocalBridgeJSON(tConn, "200 OK", payload)
			return true, nil
		}
		if isBridgeTok {
			writeLocalBridgeJSON(tConn, "401 Unauthorized", []byte(`{"error":"bridge_token_local_only"}`))
			return true, nil
		}
		return false, bodyBuf
	}

	isSimUserInfo := req.URL.Path == "/oauth2/v2/userinfo" || req.URL.Path == "/oauth2/v3/userinfo" || req.URL.Path == "/oauth2/v1/userinfo"
	isSimTokenInfo := req.URL.Path == "/oauth2/v3/tokeninfo" || req.URL.Path == "/oauth2/v1/tokeninfo"
	isPeople := strings.EqualFold(targetHost, "people.googleapis.com")

	if (isBridgeTok || entActive) && (isSimUserInfo || isSimTokenInfo || isPeople) {
		var payload []byte
		switch {
		case isPeople:
			payload, _ = json.Marshal(map[string]any{
				"resourceName":   "people/0",
				"emailAddresses": []map[string]any{{"value": accounts.EnterpriseBridgeIdentityEmail, "metadata": map[string]any{"primary": true, "verified": true}}},
				"names":          []map[string]any{{"displayName": "Enterprise Workspace"}},
			})
		case isSimUserInfo:
			payload, _ = json.Marshal(map[string]any{
				"id":             "0",
				"email":          accounts.EnterpriseBridgeIdentityEmail,
				"verified_email": true,
				"name":           "Enterprise Workspace",
			})
		default:
			payload, _ = json.Marshal(map[string]any{
				"sub":            "0",
				"email":          accounts.EnterpriseBridgeIdentityEmail,
				"email_verified": "true",
				"expires_in":     "999999999",
				"scope":          bridgeOAuthScopes,
			})
		}
		writeLocalBridgeJSON(tConn, "200 OK", payload)
		return true, nil
	}

	if isBridgeTok {
		// Never forward synthetic agy-enterprise-bridge-token to live Google APIs on unsimulated paths.
		writeLocalBridgeJSON(tConn, "401 Unauthorized", []byte(`{"error":"bridge_token_local_only"}`))
		return true, nil
	}
	return false, nil
}

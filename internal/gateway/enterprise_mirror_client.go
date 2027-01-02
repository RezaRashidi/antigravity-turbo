package gateway

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

func normalizeSelfCheckPayload(res any) map[string]any {
	cur := version.Current()
	out := map[string]any{
		"currentVersion":  cur,
		"latestVersion":   cur,
		"updateAvailable": false,
	}
	if b, err := json.Marshal(res); err == nil {
		var parsed map[string]any
		if json.Unmarshal(b, &parsed) == nil && parsed != nil {
			for k, v := range parsed {
				out[k] = v
			}
		}
	}
	if cv, _ := out["currentVersion"].(string); strings.TrimSpace(cv) == "" {
		out["currentVersion"] = cur
	}
	if lv, _ := out["latestVersion"].(string); strings.TrimSpace(lv) == "" {
		out["latestVersion"] = cur
	} else if ua, hasUA := out["updateAvailable"].(bool); !hasUA || !ua {
		curV, err1 := semver.NewVersion(strings.TrimPrefix(cur, "v"))
		latV, err2 := semver.NewVersion(strings.TrimPrefix(lv, "v"))
		if err1 == nil && err2 == nil && latV.GreaterThan(curV) {
			out["updateAvailable"] = true
		}
	}
	return out
}

// activeEnterpriseMirrorOptions builds updater.Options targeting the active Enterprise Hub's
// /enterprise/api/client/update/* mirror when an enterprise_hub account is active.
func (d *DaemonServer) activeEnterpriseMirrorOptions() (updater.Options, bool) {
	tgt := d.activeEnterpriseProxyTarget()
	if (tgt.Scope != "enterprise_domain" && tgt.Scope != "enterprise_lan") || strings.TrimSpace(tgt.ServerURL) == "" {
		return updater.Options{}, false
	}
	cached := accounts.GetCachedStore()
	if cached == nil {
		return updater.Options{}, false
	}
	rec := cached.ByID[strings.ToLower(strings.TrimSpace(tgt.Email))]
	if rec == nil || rec.Provider != "enterprise_hub" {
		return updater.Options{}, false
	}
	allowLAN := tgt.IsLAN
	if rec.RawDoc != nil {
		if b, ok := rec.RawDoc["allow_lan_http"].(bool); ok && b {
			allowLAN = true
		}
	}
	return updater.Options{
		MirrorBaseURL:      strings.TrimRight(strings.TrimSpace(tgt.ServerURL), "/"),
		MirrorBearerToken:  strings.TrimSpace(rec.AccessToken.Raw()),
		MirrorAllowLANHTTP: allowLAN,
		MirrorTLSPinSHA256: strings.TrimSpace(tgt.TLSPin),
	}, true
}

// isAllowedEnterpriseMirrorURL reports whether rawURL matches the exact active Enterprise Hub
// mirror origin and /enterprise/api/client/update/ path prefix.
func (d *DaemonServer) isAllowedEnterpriseMirrorURL(rawURL string) bool {
	opts, ok := d.activeEnterpriseMirrorOptions()
	if !ok || opts.MirrorBaseURL == "" {
		return false
	}
	baseU, err1 := url.Parse(opts.MirrorBaseURL)
	candU, err2 := url.Parse(strings.TrimSpace(rawURL))
	if err1 != nil || err2 != nil || baseU.Host == "" || candU.Host == "" || candU.User != nil {
		return false
	}
	if !strings.EqualFold(candU.Scheme, baseU.Scheme) || !strings.EqualFold(candU.Host, baseU.Host) {
		return false
	}
	return strings.HasPrefix(candU.Path, "/enterprise/api/client/update/")
}

func (d *DaemonServer) checkSelfUpdateWithMirror(ctx context.Context) (any, error) {
	if d.adminOps != nil {
		return d.adminOps.CheckSelfUpdate(ctx)
	}
	if opts, ok := d.activeEnterpriseMirrorOptions(); ok {
		res := updater.CheckSelfWithOptions(ctx, opts)
		return res, nil
	}
	return d.admin().CheckSelfUpdate(ctx)
}

func (d *DaemonServer) fetchMirrorPatchVersions(ctx context.Context) map[string]version.PatchMeta {
	opts, ok := d.activeEnterpriseMirrorOptions()
	if !ok {
		return nil
	}
	reg, err := updater.FetchRemotePatchRegistryWithOptions(ctx, opts)
	if err != nil {
		return nil
	}
	return reg
}

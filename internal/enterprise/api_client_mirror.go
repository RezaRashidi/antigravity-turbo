package enterprise

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
	"golang.org/x/sync/singleflight"
)

const (
	clientMirrorCacheTTL      = 10 * time.Minute
	maxMirrorBinaryBytes      = 256 << 20
	defaultMirrorLatestRelURL = "https://api.github.com/repos/" + updater.RepoSlug + "/releases/latest"
)

var (
	mirrorAssetNameRe  = regexp.MustCompile(`^antigravity-turbo-((linux|darwin)-(amd64|arm64)|windows-(amd64|arm64)\.exe)$`)
	mirrorAllowedHosts = map[string]bool{
		"github.com": true, "api.github.com": true, "raw.githubusercontent.com": true,
		"objects.githubusercontent.com": true, "release-assets.githubusercontent.com": true,
		"github-releases.githubusercontent.com": true,
	}
	clientMirrorStates sync.Map // map[*Hub]*clientMirrorState
)

type mirrorReleaseCache struct {
	fetchedAt                time.Time
	version, releaseNotesURL string
	assets, sha256Map        map[string]string
}

type clientMirrorState struct {
	mu                              sync.Mutex
	sf                              singleflight.Group
	relCache                        *mirrorReleaseCache
	patchFetchedAt                  time.Time
	patchRaw                        []byte
	releaseAPIURL, patchRegistryURL string // optional test overrides
}

func (h *Hub) mirrorState() *clientMirrorState {
	if v, ok := clientMirrorStates.Load(h); ok {
		return v.(*clientMirrorState)
	}
	actual, _ := clientMirrorStates.LoadOrStore(h, &clientMirrorState{})
	return actual.(*clientMirrorState)
}

func writeMirrorErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": redact.Text(msg)})
}

func (h *Hub) authClientMirror(w http.ResponseWriter, r *http.Request, rlPrefix string) bool {
	if r.Method != http.MethodGet {
		writeMirrorErr(w, http.StatusMethodNotAllowed, "GET required")
		return false
	}
	user, _, _, ok := h.authenticateBearer(w, r)
	if !ok {
		return false
	}
	if allowed, retry := h.metaRL.Allow(rlPrefix + ":" + user.ID); !allowed {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
		writeMirrorErr(w, http.StatusTooManyRequests, "rate_limited")
		return false
	}
	return true
}

func (h *Hub) handleClientMirrorTurbo(w http.ResponseWriter, r *http.Request) {
	if !h.authClientMirror(w, r, "mirror") {
		return
	}
	osName, archName := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("os"))), strings.ToLower(strings.TrimSpace(r.URL.Query().Get("arch")))
	asset := fmt.Sprintf("antigravity-turbo-%s-%s", osName, archName)
	if osName == "windows" {
		asset += ".exe"
	}
	if !mirrorAssetNameRe.MatchString(asset) {
		writeMirrorErr(w, http.StatusBadRequest, "invalid os or arch")
		return
	}
	rel, err := h.getCachedMirrorRelease(r.Context())
	if err != nil {
		writeMirrorErr(w, http.StatusBadGateway, err.Error())
		return
	}
	sumHex := rel.sha256Map[asset]
	if rel.assets[asset] == "" || !isMirrorHexSHA256(sumHex) {
		writeMirrorErr(w, http.StatusNotFound, "asset_or_checksum_missing")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "latest_version": rel.version, "asset_name": asset, "sha256": sumHex,
		"download_url":      "/enterprise/api/client/update/download?asset=" + url.QueryEscape(asset),
		"release_notes_url": rel.releaseNotesURL,
	})
}

func (h *Hub) handleClientMirrorPatchVersions(w http.ResponseWriter, r *http.Request) {
	if !h.authClientMirror(w, r, "mirror") {
		return
	}
	raw, err := h.getCachedMirrorPatchVersions(r.Context())
	if err != nil {
		writeMirrorErr(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (h *Hub) handleClientMirrorDownload(w http.ResponseWriter, r *http.Request) {
	if !h.authClientMirror(w, r, "mirror_dl") {
		return
	}
	asset := strings.TrimSpace(r.URL.Query().Get("asset"))
	if !mirrorAssetNameRe.MatchString(asset) {
		writeMirrorErr(w, http.StatusBadRequest, "invalid_asset_name")
		return
	}
	rel, err := h.getCachedMirrorRelease(r.Context())
	if err != nil {
		writeMirrorErr(w, http.StatusBadGateway, err.Error())
		return
	}
	dlURL, wantSHA := rel.assets[asset], rel.sha256Map[asset]
	if dlURL == "" || !isMirrorHexSHA256(wantSHA) {
		writeMirrorErr(w, http.StatusNotFound, "asset_or_checksum_missing")
		return
	}
	cachePath, err := h.ensureVerifiedMirrorBinary(r.Context(), asset, dlURL, wantSHA)
	if err != nil {
		writeMirrorErr(w, http.StatusBadGateway, err.Error())
		return
	}
	f, err := os.Open(cachePath)
	if err != nil {
		writeMirrorErr(w, http.StatusInternalServerError, "mirror_cache_open_failed")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		writeMirrorErr(w, http.StatusInternalServerError, "mirror_cache_stat_failed")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, asset))
	w.Header().Set("X-Mirror-SHA256", wantSHA)
	http.ServeContent(w, r, asset, fi.ModTime(), f)
}

func (h *Hub) getCachedMirrorRelease(ctx context.Context) (*mirrorReleaseCache, error) {
	st := h.mirrorState()
	st.mu.Lock()
	c := st.relCache
	st.mu.Unlock()
	if c != nil && time.Since(c.fetchedAt) < clientMirrorCacheTTL {
		return c, nil
	}
	v, err, _ := st.sf.Do("release", func() (any, error) {
		relURL := defaultMirrorLatestRelURL
		if st.releaseAPIURL != "" {
			relURL = st.releaseAPIURL
		}
		opts := h.BuildUpdaterOptions(ctx)
		raw, err := doMirrorGET(ctx, relURL, opts, 25*time.Second, 4<<20, "application/vnd.github+json")
		if err != nil {
			return nil, fmt.Errorf("fetch latest release: %w", err)
		}
		var parsed struct {
			TagName string `json:"tag_name"`
			HTMLURL string `json:"html_url"`
			Assets  []struct {
				Name               string `json:"name"`
				BrowserDownloadURL string `json:"browser_download_url"`
			} `json:"assets"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("decode latest release: %w", err)
		}
		ver, assets, sumsURL := strings.TrimPrefix(strings.TrimSpace(parsed.TagName), "v"), make(map[string]string, len(parsed.Assets)), ""
		for _, a := range parsed.Assets {
			if a.Name != "" && a.BrowserDownloadURL != "" {
				assets[a.Name] = a.BrowserDownloadURL
				if a.Name == "SHA256SUMS.txt" || (a.Name == "checksums.txt" && sumsURL == "") {
					sumsURL = a.BrowserDownloadURL
				}
			}
		}
		if ver == "" || sumsURL == "" {
			return nil, fmt.Errorf("release metadata incomplete")
		}
		sumsRaw, err := doMirrorGET(ctx, sumsURL, opts, 20*time.Second, 256*1024, "")
		if err != nil {
			return nil, fmt.Errorf("fetch SHA256SUMS: %w", err)
		}
		shaMap := parseMirrorSHA256Sums(sumsRaw)
		if len(shaMap) == 0 {
			return nil, fmt.Errorf("release %s SHA256SUMS empty", ver)
		}
		cache := &mirrorReleaseCache{fetchedAt: time.Now(), version: ver, releaseNotesURL: strings.TrimSpace(parsed.HTMLURL), assets: assets, sha256Map: shaMap}
		st.mu.Lock()
		st.relCache = cache
		st.mu.Unlock()
		return cache, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*mirrorReleaseCache), nil
}

func (h *Hub) getCachedMirrorPatchVersions(ctx context.Context) ([]byte, error) {
	st := h.mirrorState()
	st.mu.Lock()
	if len(st.patchRaw) > 0 && time.Since(st.patchFetchedAt) < clientMirrorCacheTTL {
		out := append([]byte(nil), st.patchRaw...)
		st.mu.Unlock()
		return out, nil
	}
	st.mu.Unlock()
	v, err, _ := st.sf.Do("patch_versions", func() (any, error) {
		targetURL := updater.DefaultPatchRegistryURL
		if st.patchRegistryURL != "" {
			targetURL = st.patchRegistryURL
		}
		raw, err := doMirrorGET(ctx, targetURL, h.BuildUpdaterOptions(ctx), 20*time.Second, 2<<20, "application/json")
		if err != nil || !json.Valid(raw) {
			return nil, fmt.Errorf("fetch valid patch_versions.json: %w", err)
		}
		if dir := filepath.Join(h.dataDir, "mirror"); os.MkdirAll(dir, 0o700) == nil {
			_ = safefs.WriteFileAtomic(filepath.Join(dir, "patch_versions.json"), raw, 0o600)
		}
		st.mu.Lock()
		st.patchFetchedAt, st.patchRaw = time.Now(), append([]byte(nil), raw...)
		st.mu.Unlock()
		return raw, nil
	})
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), v.([]byte)...), nil
}

func (h *Hub) ensureVerifiedMirrorBinary(ctx context.Context, asset, dlURL, wantSHA string) (string, error) {
	dir := filepath.Join(h.dataDir, "mirror")
	cachePath := filepath.Join(dir, asset)
	if verifyMirrorFileSHA256(cachePath, wantSHA) == nil {
		return cachePath, nil
	}
	v, err, _ := h.mirrorState().sf.Do("dl:"+asset+":"+wantSHA, func() (any, error) {
		if verifyMirrorFileSHA256(cachePath, wantSHA) == nil {
			return cachePath, nil
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("create mirror dir: %w", err)
		}
		resp, cleanup, err := openMirrorGET(ctx, dlURL, h.BuildUpdaterOptions(ctx), 3*time.Minute, "")
		if err != nil {
			return "", fmt.Errorf("download mirror asset: %w", err)
		}
		defer cleanup()
		defer resp.Body.Close()
		tmp, err := os.CreateTemp(dir, ".mirror-dl-*")
		if err != nil {
			return "", fmt.Errorf("create temp mirror file: %w", err)
		}
		tmpPath, committed := tmp.Name(), false
		defer func() {
			if !committed {
				_ = os.Remove(tmpPath)
			}
		}()
		hasher := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(resp.Body, maxMirrorBinaryBytes+1))
		if closeErr := tmp.Close(); copyErr != nil || closeErr != nil || n > maxMirrorBinaryBytes {
			return "", fmt.Errorf("mirror download write failed (bytes=%d)", n)
		}
		if hex.EncodeToString(hasher.Sum(nil)) != wantSHA {
			return "", fmt.Errorf("sha256 mismatch for %s", asset)
		}
		_ = os.Chmod(tmpPath, 0o600)
		if err := os.Rename(tmpPath, cachePath); err != nil {
			return "", fmt.Errorf("commit mirror asset: %w", err)
		}
		committed = true
		return cachePath, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func openMirrorGET(ctx context.Context, rawURL string, opts updater.Options, timeout time.Duration, accept string) (*http.Response, func(), error) {
	if err := validateMirrorURL(ctx, rawURL, opts); err != nil {
		return nil, func() {}, err
	}
	tr := &http.Transport{}
	cleanup := func() { tr.CloseIdleConnections() }
	hasProxy := opts.ProxyURL != "" && !strings.EqualFold(opts.ProxyURL, "direct") && !strings.EqualFold(opts.ProxyURL, "none")
	switch {
	case !hasProxy && len(opts.DNSServers) > 0:
		if res, err := dnsresolve.NewResolver(dnsresolve.Config{Servers: opts.DNSServers, Bootstrap: opts.DNSBootstrap, PreferIPv4: opts.DNSPreferIPv4, Timeout: 4 * time.Second, DialTimeout: 15 * time.Second}); err == nil {
			tr.DialContext = res.DialContext
			cleanup = func() { tr.CloseIdleConnections(); _ = res.Close() }
		}
	case !hasProxy && (strings.TrimSpace(opts.HostIP) != "" || len(opts.HostRules) > 0):
		if rules, err := dnsresolve.ParseHostRuleLines(opts.HostRules, false); err == nil {
			if hres, hErr := dnsresolve.NewHostsResolver(dnsresolve.HostsConfig{DefaultIP: strings.TrimSpace(opts.HostIP), Rules: rules, DialTimeout: 15 * time.Second}); hErr == nil {
				tr.DialContext = hres.DialContext
			}
		}
	case hasProxy:
		if pu, err := url.Parse(strings.TrimSpace(opts.ProxyURL)); err == nil && pu.Host != "" {
			_ = netprobe.ConfigureTransportProxy(tr, func(*http.Request) (*url.URL, error) { return pu, nil }, netprobe.SafeDialOptions{Timeout: 15 * time.Second})
		}
	}
	cl := &http.Client{
		Timeout: timeout, Transport: tr,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			if err := validateMirrorURL(r.Context(), r.URL.String(), opts); err != nil {
				return err
			}
			if len(via) > 0 && !strings.EqualFold(r.URL.Host, via[0].URL.Host) {
				r.Header.Del("Authorization")
				r.Header.Del("Cookie")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		cleanup()
		return nil, func() {}, err
	}
	req.Header.Set("User-Agent", "antigravity-enterprise-hub/"+version.Current())
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := cl.Do(req)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp != nil {
			_ = resp.Body.Close()
		}
		cleanup()
		if err != nil {
			return nil, func() {}, err
		}
		return nil, func() {}, fmt.Errorf("upstream HTTP %d", resp.StatusCode)
	}
	return resp, cleanup, nil
}

func doMirrorGET(ctx context.Context, rawURL string, opts updater.Options, timeout time.Duration, maxBytes int64, accept string) ([]byte, error) {
	resp, cleanup, err := openMirrorGET(ctx, rawURL, opts, timeout, accept)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
}

func validateMirrorURL(ctx context.Context, rawURL string, opts updater.Options) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid mirror URL: %w", err)
	}
	scheme, host := strings.ToLower(strings.TrimSpace(u.Scheme)), strings.Trim(strings.ToLower(strings.TrimSpace(u.Hostname())), "[]")
	if flag.Lookup("test.v") != nil && host == "127.0.0.1" && (scheme == "http" || scheme == "https") {
		return nil
	}
	if scheme != "https" || !mirrorAllowedHosts[host] || net.ParseIP(host) != nil {
		return fmt.Errorf("disallowed mirror upstream host %q", host)
	}
	if (opts.ProxyURL != "" && !strings.EqualFold(opts.ProxyURL, "direct")) || len(opts.DNSServers) > 0 || strings.TrimSpace(opts.HostIP) != "" || len(opts.HostRules) > 0 {
		return nil
	}
	return netprobe.ValidatePublicHTTPSURL(ctx, rawURL)
}

func parseMirrorSHA256Sums(raw []byte) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			sum, name := strings.ToLower(f[0]), filepath.Base(strings.TrimPrefix(f[1], "*"))
			if isMirrorHexSHA256(sum) && name != "" {
				out[name] = sum
			}
		}
	}
	return out
}

func isMirrorHexSHA256(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 64 && s == strings.ToLower(s) && err == nil
}

func verifyMirrorFileSHA256(filePath, wantHex string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != wantHex {
		return fmt.Errorf("checksum mismatch")
	}
	return nil
}

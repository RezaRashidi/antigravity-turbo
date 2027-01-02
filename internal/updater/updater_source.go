package updater

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
	selfupdate "github.com/creativeprojects/go-selfupdate"
)

const maxUpdateBinaryBytes int64 = 256 << 20

var allowedUpdateHosts = map[string]bool{
	"github.com":                            true,
	"api.github.com":                        true,
	"raw.githubusercontent.com":             true,
	"objects.githubusercontent.com":         true,
	"release-assets.githubusercontent.com":  true,
	"github-releases.githubusercontent.com": true,
}

type updateProxyCtxKey struct{}
type updateCustomDNSCtxKey struct{}
type updateMirrorOriginCtxKey struct{}

type allowedMirrorOrigin struct {
	scheme string
	host   string
}

func rewriteSinkholeError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.Contains(msg, "10.10.34.34") || strings.Contains(msg, "10.10.34.35") || strings.Contains(msg, "10.10.34.36") {
		return fmt.Errorf("international internet unreachable (ISP sinkhole): %w", err)
	}
	return err
}

func normalizeMirrorBaseURL(raw string, allowLANHTTP bool) (baseURL, scheme, hostPort string, err error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", "", "", fmt.Errorf("empty mirror base URL")
	}
	u, pErr := url.Parse(trimmed)
	if pErr != nil || u.Hostname() == "" {
		return "", "", "", fmt.Errorf("invalid mirror base URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", fmt.Errorf("mirror base URL must not include credentials, query, or fragment")
	}
	sch := strings.ToLower(strings.TrimSpace(u.Scheme))
	h := strings.Trim(strings.ToLower(strings.TrimSpace(u.Hostname())), "[]")
	isTestLoopback := flag.Lookup("test.v") != nil && h == "127.0.0.1"
	if sch != "https" && !(sch == "http" && (allowLANHTTP || isTestLoopback)) {
		return "", "", "", fmt.Errorf("refusing non-HTTPS mirror URL scheme %q", u.Scheme)
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return "", "", "", fmt.Errorf("refusing link-local/unspecified mirror IP %s", ip.String())
		}
	}
	return trimmed, sch, u.Host, nil
}

func matchesAllowedMirrorOrigin(ctx context.Context, u *url.URL) bool {
	if ctx == nil || u == nil || u.User != nil {
		return false
	}
	m, ok := ctx.Value(updateMirrorOriginCtxKey{}).(allowedMirrorOrigin)
	if !ok || m.host == "" || m.scheme == "" {
		return false
	}
	if !strings.EqualFold(u.Scheme, m.scheme) || !strings.EqualFold(u.Host, m.host) {
		return false
	}
	return strings.HasPrefix(u.Path, "/enterprise/api/client/update/")
}

func hasExplicitProxyURL(proxyURL string) bool {
	p := strings.TrimSpace(proxyURL)
	if p == "" || strings.EqualFold(p, "direct") || strings.EqualFold(p, "none") || strings.EqualFold(p, "off") {
		return false
	}
	u, err := url.Parse(p)
	return err == nil && u != nil && strings.TrimSpace(u.Host) != ""
}

func withUpdateProxyContext(ctx context.Context, proxyURL string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if !hasExplicitProxyURL(proxyURL) {
		return ctx
	}
	return context.WithValue(ctx, updateProxyCtxKey{}, strings.TrimSpace(proxyURL))
}

func withUpdateTransportContext(ctx context.Context, opts Options) context.Context {
	ctx = withUpdateProxyContext(ctx, opts.ProxyURL)
	if len(opts.DNSServers) > 0 || strings.TrimSpace(opts.HostIP) != "" || len(opts.HostRules) > 0 {
		ctx = context.WithValue(ctx, updateCustomDNSCtxKey{}, true)
	}
	if strings.TrimSpace(opts.MirrorBaseURL) != "" {
		if _, sch, hostPort, err := normalizeMirrorBaseURL(opts.MirrorBaseURL, opts.MirrorAllowLANHTTP); err == nil {
			ctx = context.WithValue(ctx, updateMirrorOriginCtxKey{}, allowedMirrorOrigin{scheme: sch, host: hostPort})
		}
	}
	return ctx
}

func validateUpdateFetchURL(ctx context.Context, rawURL string) error {
	return validateUpdateFetchURLWithProxy(ctx, rawURL, "")
}

func validateUpdateFetchURLWithProxy(ctx context.Context, rawURL, proxyURL string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	effProxy := strings.TrimSpace(proxyURL)
	if effProxy == "" {
		if v, ok := ctx.Value(updateProxyCtxKey{}).(string); ok {
			effProxy = strings.TrimSpace(v)
		}
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.Trim(strings.ToLower(strings.TrimSpace(u.Hostname())), "[]")
	if host == "" {
		return fmt.Errorf("URL %q missing hostname", rawURL)
	}
	if matchesAllowedMirrorOrigin(ctx, u) {
		return nil
	}
	if flag.Lookup("test.v") != nil && host == "127.0.0.1" && (scheme == "http" || scheme == "https") {
		return nil
	}
	if scheme != "https" {
		return fmt.Errorf("refusing non-HTTPS URL scheme %q (expected https)", u.Scheme)
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("refusing local/internal hostname %q", host)
	}
	if net.ParseIP(host) != nil {
		return fmt.Errorf("refusing IP literal update host %q", host)
	}
	if !allowedUpdateHosts[host] {
		return fmt.Errorf("refusing non-GitHub update host %q", host)
	}
	// When an explicit proxy (e.g. socks5h://) or custom anti-sanction DNS is configured,
	// skip local OS DNS lookup so poisoned/offline local DNS never blocks allowlisted GitHub HTTPS URLs.
	if hasExplicitProxyURL(effProxy) {
		return nil
	}
	if customDNS, _ := ctx.Value(updateCustomDNSCtxKey{}).(bool); customDNS {
		return nil
	}
	return rewriteSinkholeError(netprobe.ValidatePublicHTTPSURL(ctx, rawURL))
}

func newDownloadRedirectChecker(proxyURL string) func(r *http.Request, via []*http.Request) error {
	return func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(r.URL.Scheme, "https") {
			return fmt.Errorf("refusing HTTPS to %s redirect downgrade", r.URL.Scheme)
		}
		if err := validateUpdateFetchURLWithProxy(r.Context(), r.URL.String(), proxyURL); err != nil {
			return err
		}
		host := strings.ToLower(r.URL.Hostname())
		if (host != "github.com" && host != "api.github.com") || (len(via) > 0 && !strings.EqualFold(r.URL.Host, via[0].URL.Host)) {
			for _, hdr := range []string{"Authorization", "Proxy-Authorization", "X-Agy-Session-Token", "Cookie", "x-api-key", "x-goog-api-key"} {
				r.Header.Del(hdr)
			}
		}
		return nil
	}
}

func resolveUpdateProxyFunc(proxyURL string) func(*http.Request) (*url.URL, error) {
	p := strings.TrimSpace(proxyURL)
	if p == "" {
		return netprobe.ResolveProxyFunc()
	}
	if strings.EqualFold(p, "direct") || strings.EqualFold(p, "none") || strings.EqualFold(p, "off") {
		return nil
	}
	parsed, err := url.Parse(p)
	if err != nil || parsed.Host == "" {
		return netprobe.ResolveProxyFunc()
	}
	return func(_ *http.Request) (*url.URL, error) { return parsed, nil }
}

func newSafeUpdateHTTPClient(timeout time.Duration) *http.Client {
	return newSafeUpdateHTTPClientWithProxy(timeout, "")
}

func newSafeUpdateHTTPClientWithProxy(timeout time.Duration, proxyURL string) *http.Client {
	cl, _ := newSafeUpdateHTTPClientWithOptions(timeout, Options{ProxyURL: proxyURL})
	return cl
}

func newSafeUpdateHTTPClientWithOptions(timeout time.Duration, opts Options) (*http.Client, func()) {
	tr := &http.Transport{}
	cleanup := func() {}
	if !hasExplicitProxyURL(opts.ProxyURL) && len(opts.DNSServers) > 0 {
		if res, err := dnsresolve.NewResolver(dnsresolve.Config{
			Servers:     opts.DNSServers,
			Bootstrap:   opts.DNSBootstrap,
			PreferIPv4:  opts.DNSPreferIPv4,
			Timeout:     4 * time.Second,
			DialTimeout: 15 * time.Second,
		}); err == nil {
			tr.Proxy = nil
			tr.DialContext = res.DialContext
			cleanup = func() {
				tr.CloseIdleConnections()
				_ = res.Close()
			}
		} else {
			_ = netprobe.ConfigureTransportProxy(tr, resolveUpdateProxyFunc(opts.ProxyURL), netprobe.SafeDialOptions{Timeout: 15 * time.Second})
		}
	} else if !hasExplicitProxyURL(opts.ProxyURL) && (strings.TrimSpace(opts.HostIP) != "" || len(opts.HostRules) > 0) {
		parsedRules, pErr := dnsresolve.ParseHostRuleLines(opts.HostRules, false)
		if pErr == nil {
			if hres, hErr := dnsresolve.NewHostsResolver(dnsresolve.HostsConfig{
				DefaultIP:   strings.TrimSpace(opts.HostIP),
				Rules:       parsedRules,
				DialTimeout: 15 * time.Second,
			}); hErr == nil {
				tr.Proxy = nil
				tr.DialContext = hres.DialContext
				cleanup = func() { tr.CloseIdleConnections() }
			} else {
				_ = netprobe.ConfigureTransportProxy(tr, resolveUpdateProxyFunc(opts.ProxyURL), netprobe.SafeDialOptions{Timeout: 15 * time.Second})
			}
		} else {
			_ = netprobe.ConfigureTransportProxy(tr, resolveUpdateProxyFunc(opts.ProxyURL), netprobe.SafeDialOptions{Timeout: 15 * time.Second})
		}
	} else {
		_ = netprobe.ConfigureTransportProxy(tr, resolveUpdateProxyFunc(opts.ProxyURL), netprobe.SafeDialOptions{Timeout: 15 * time.Second})
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: newDownloadRedirectChecker(opts.ProxyURL),
	}, cleanup
}

type ghAssetJSON struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	Size               int    `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func (a ghAssetJSON) GetID() int64                  { return a.ID }
func (a ghAssetJSON) GetName() string               { return a.Name }
func (a ghAssetJSON) GetSize() int                  { return a.Size }
func (a ghAssetJSON) GetBrowserDownloadURL() string { return a.BrowserDownloadURL }

type ghReleaseJSON struct {
	ID          int64         `json:"id"`
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	HTMLURL     string        `json:"html_url"`
	Body        string        `json:"body"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt time.Time     `json:"published_at"`
	Assets      []ghAssetJSON `json:"assets"`
}

func (r *ghReleaseJSON) GetID() int64              { return r.ID }
func (r *ghReleaseJSON) GetTagName() string        { return r.TagName }
func (r *ghReleaseJSON) GetDraft() bool            { return r.Draft }
func (r *ghReleaseJSON) GetPrerelease() bool       { return r.Prerelease }
func (r *ghReleaseJSON) GetPublishedAt() time.Time { return r.PublishedAt }
func (r *ghReleaseJSON) GetReleaseNotes() string   { return r.Body }
func (r *ghReleaseJSON) GetName() string           { return r.Name }
func (r *ghReleaseJSON) GetURL() string            { return r.HTMLURL }
func (r *ghReleaseJSON) GetAssets() []selfupdate.SourceAsset {
	out := make([]selfupdate.SourceAsset, len(r.Assets))
	for i := range r.Assets {
		out[i] = r.Assets[i]
	}
	return out
}

type safeGitHubSource struct {
	apiClient      *http.Client
	downloadClient *http.Client
	closeFn        func()
	apiBaseURL     string
	proxyURL       string
	opts           Options
}

func (s *safeGitHubSource) Close() {
	if s != nil && s.closeFn != nil {
		s.closeFn()
	}
}

func newSafeGitHubSource() *safeGitHubSource {
	return newSafeGitHubSourceWithProxy("")
}

func newSafeGitHubSourceWithProxy(proxyURL string) *safeGitHubSource {
	return newSafeGitHubSourceWithOptions(Options{ProxyURL: proxyURL})
}

func newSafeGitHubSourceWithOptions(opts Options) *safeGitHubSource {
	apiCl, closeAPI := newSafeUpdateHTTPClientWithOptions(20*time.Second, opts)
	dlCl, closeDL := newSafeUpdateHTTPClientWithOptions(3*time.Minute, opts)
	return &safeGitHubSource{
		apiClient:      apiCl,
		downloadClient: dlCl,
		closeFn: func() {
			closeAPI()
			closeDL()
		},
		apiBaseURL: "https://api.github.com",
		proxyURL:   strings.TrimSpace(opts.ProxyURL),
		opts:       opts,
	}
}

func (s *safeGitHubSource) ListReleases(ctx context.Context, repository selfupdate.Repository) ([]selfupdate.SourceRelease, error) {
	ctx = withUpdateTransportContext(ctx, s.opts)
	owner, repo, err := repository.GetSlug()
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(s.apiBaseURL, "/")
	apiURL := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=30", base, url.PathEscape(owner), url.PathEscape(repo))
	if err := validateUpdateFetchURLWithProxy(ctx, apiURL, s.proxyURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "antigravity-turbo/"+version.Current())
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		host := strings.ToLower(req.URL.Hostname())
		if host == "github.com" || host == "api.github.com" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := s.apiClient.Do(req)
	if err != nil {
		return nil, rewriteSinkholeError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub releases API HTTP %d", resp.StatusCode)
	}
	var rawRels []*ghReleaseJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rawRels); err != nil {
		return nil, fmt.Errorf("decode GitHub releases: %w", err)
	}
	out := make([]selfupdate.SourceRelease, len(rawRels))
	for i, r := range rawRels {
		out[i] = r
	}
	return out, nil
}

func (s *safeGitHubSource) DownloadReleaseAsset(ctx context.Context, rel *selfupdate.Release, assetID int64) (io.ReadCloser, error) {
	if rel == nil {
		return nil, selfupdate.ErrInvalidRelease
	}
	var dlURL string
	switch {
	case rel.AssetID == assetID:
		dlURL = rel.AssetURL
	case rel.ValidationAssetID == assetID:
		dlURL = rel.ValidationAssetURL
	default:
		for _, vc := range rel.ValidationChain {
			if vc.ValidationAssetID == assetID {
				dlURL = vc.ValidationAssetURL
				break
			}
		}
	}
	if dlURL == "" {
		return nil, fmt.Errorf("asset ID %d: %w", assetID, selfupdate.ErrAssetNotFound)
	}
	ctx = withUpdateTransportContext(ctx, s.opts)
	if err := validateUpdateFetchURLWithProxy(ctx, dlURL, s.proxyURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "antigravity-turbo/"+version.Current())
	req.Header.Set("Accept", "application/octet-stream")
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		host := strings.ToLower(req.URL.Hostname())
		if host == "github.com" || host == "api.github.com" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := s.downloadClient.Do(req)
	if err != nil {
		return nil, rewriteSinkholeError(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d downloading release asset", resp.StatusCode)
	}
	if resp.ContentLength > maxUpdateBinaryBytes {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("release asset size %d exceeds %d byte limit", resp.ContentLength, maxUpdateBinaryBytes)
	}
	return &boundedReadCloser{
		rc:    resp.Body,
		lr:    io.LimitReader(resp.Body, maxUpdateBinaryBytes+1),
		limit: maxUpdateBinaryBytes,
	}, nil
}

type boundedReadCloser struct {
	rc    io.ReadCloser
	lr    io.Reader
	total int64
	limit int64
}

func (b *boundedReadCloser) Read(p []byte) (int, error) {
	n, err := b.lr.Read(p)
	b.total += int64(n)
	if b.total > b.limit {
		return 0, fmt.Errorf("downloaded release asset exceeds %d byte limit", b.limit)
	}
	return n, err
}

func (b *boundedReadCloser) Close() error {
	return b.rc.Close()
}

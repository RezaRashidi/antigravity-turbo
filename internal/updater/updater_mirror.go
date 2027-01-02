package updater

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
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
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

type mirrorTurboMeta struct {
	OK              bool   `json:"ok"`
	LatestVersion   string `json:"latest_version"`
	AssetName       string `json:"asset_name"`
	SHA256          string `json:"sha256"`
	DownloadURL     string `json:"download_url"`
	ReleaseNotesURL string `json:"release_notes_url"`
	Error           string `json:"error,omitempty"`
}

func newMirrorHTTPClient(timeout time.Duration, opts Options) (*http.Client, error) {
	_, sch, hostPort, err := normalizeMirrorBaseURL(opts.MirrorBaseURL, opts.MirrorAllowLANHTTP)
	if err != nil {
		return nil, err
	}
	pin := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(opts.MirrorTLSPinSHA256, ":", "")))
	var tlsCfg *tls.Config
	if sch == "https" {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
		if pin != "" {
			tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
				if len(rawCerts) == 0 {
					return fmt.Errorf("missing peer TLS certificate")
				}
				sum := sha256.Sum256(rawCerts[0])
				if hex.EncodeToString(sum[:]) != pin {
					return fmt.Errorf("enterprise mirror TLS pin mismatch")
				}
				return nil
			}
		}
	}
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:           nil,
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			h, _, sErr := net.SplitHostPort(addr)
			if sErr == nil {
				if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
					if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
						return nil, fmt.Errorf("refusing disallowed mirror IP %s", ip.String())
					}
				}
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("stopped after 5 redirects")
			}
			if !strings.EqualFold(r.URL.Scheme, sch) || !strings.EqualFold(r.URL.Host, hostPort) ||
				!strings.HasPrefix(r.URL.Path, "/enterprise/api/client/update/") {
				r.Header.Del("Authorization")
				return fmt.Errorf("refusing redirect outside enterprise mirror origin %s", hostPort)
			}
			return nil
		},
	}, nil
}

func fetchMirrorBytes(ctx context.Context, opts Options, endpointPath string, maxBytes int64) ([]byte, error) {
	base, _, _, err := normalizeMirrorBaseURL(opts.MirrorBaseURL, opts.MirrorAllowLANHTTP)
	if err != nil {
		return nil, err
	}
	targetURL := base + endpointPath
	mCtx := withUpdateTransportContext(ctx, opts)
	if err := validateUpdateFetchURLWithProxy(mCtx, targetURL, ""); err != nil {
		return nil, err
	}
	cli, err := newMirrorHTTPClient(8*time.Second, opts)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(mCtx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "antigravity-turbo/"+version.Current())
	if tok := strings.TrimSpace(opts.MirrorBearerToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, rewriteSinkholeError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("enterprise mirror HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
}

func fetchMirrorPatchRegistry(ctx context.Context, opts Options) (map[string]version.PatchMeta, error) {
	raw, err := fetchMirrorBytes(ctx, opts, "/enterprise/api/client/update/patch-versions", 512*1024)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var parsed version.PatchRegistryFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	return parsed.Patches, nil
}

func checkSelfFromMirror(ctx context.Context, opts Options) SelfCheckResult {
	cur := version.Current()
	res := SelfCheckResult{CurrentVersion: cur, LatestVersion: cur, Source: "enterprise_mirror"}
	mCtx := withUpdateTransportContext(ctx, opts)
	var (
		meta      mirrorTurboMeta
		metaErr   error
		remoteReg map[string]version.PatchMeta
		wg        sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		ep := fmt.Sprintf("/enterprise/api/client/update/turbo?os=%s&arch=%s", url.QueryEscape(runtime.GOOS), url.QueryEscape(paths.HostArch()))
		raw, err := fetchMirrorBytes(mCtx, opts, ep, 256*1024)
		if err != nil {
			metaErr = err
			return
		}
		if jErr := json.Unmarshal(raw, &meta); jErr != nil {
			metaErr = fmt.Errorf("decode mirror update metadata: %w", jErr)
		}
	}()
	if !opts.SkipPatchCheck {
		wg.Add(1)
		go func() {
			defer wg.Done()
			remoteReg, _ = fetchMirrorPatchRegistry(mCtx, opts)
		}()
	}
	wg.Wait()

	if metaErr != nil {
		res.Error = metaErr.Error()
	} else if !meta.OK && strings.TrimSpace(meta.Error) != "" {
		res.Error = strings.TrimSpace(meta.Error)
	} else if lv := strings.TrimPrefix(strings.TrimSpace(meta.LatestVersion), "v"); lv != "" {
		res.LatestVersion = lv
		res.AssetName = strings.TrimSpace(meta.AssetName)
		res.SHA256 = strings.ToLower(strings.TrimSpace(meta.SHA256))
		res.ReleaseURL = strings.TrimSpace(meta.ReleaseNotesURL)
		if dl := strings.TrimSpace(meta.DownloadURL); dl != "" && validateUpdateFetchURLWithProxy(mCtx, dl, "") == nil {
			res.DownloadURL = dl
		}
		res.ReleaseAvailable = isVersionGreater(lv, cur)
	}
	if isVersionGreater(res.LatestVersion, cur) {
		res.UpdateAvailable = true
		res.Reason = fmt.Sprintf("Newer version v%s available via Enterprise Hub (current v%s)", res.LatestVersion, cur)
		return res
	}
	if !opts.SkipPatchCheck && len(remoteReg) > 0 {
		embeddedReg, _ := version.LoadPatchRegistry()
		for id, rm := range remoteReg {
			em, ok := embeddedReg[id]
			if !ok || isVersionGreater(rm.Version, em.Version) {
				res.UpdateAvailable = true
				res.Reason = fmt.Sprintf("Updated patches (%s v%s) available via Enterprise Hub", id, rm.Version)
				return res
			}
		}
	}
	return res
}

// DownloadMirrorBinary downloads an update binary from the active Enterprise Hub mirror,
// enforcing exact origin allowlisting, mandatory SHA-256 verification, and executable magic checks.
func DownloadMirrorBinary(ctx context.Context, opts Options, assetName, expectedSHA256, dstPath string) error {
	cleanAsset := strings.TrimSpace(assetName)
	if cleanAsset == "" || len(cleanAsset) > 160 || strings.ContainsAny(cleanAsset, `/\`) || strings.Contains(cleanAsset, "..") {
		return fmt.Errorf("invalid mirror asset name %q", assetName)
	}
	cleanSum := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if !isHexSHA256(cleanSum) {
		return fmt.Errorf("missing or invalid SHA-256 checksum for mirror asset %s", cleanAsset)
	}
	base, _, _, err := normalizeMirrorBaseURL(opts.MirrorBaseURL, opts.MirrorAllowLANHTTP)
	if err != nil {
		return err
	}
	dlURL := base + "/enterprise/api/client/update/download?asset=" + url.QueryEscape(cleanAsset)
	mCtx := withUpdateTransportContext(ctx, opts)
	if err := validateUpdateFetchURLWithProxy(mCtx, dlURL, ""); err != nil {
		return err
	}
	cli, err := newMirrorHTTPClient(3*time.Minute, opts)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(mCtx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "antigravity-turbo/"+version.Current())
	req.Header.Set("Accept", "application/octet-stream")
	if tok := strings.TrimSpace(opts.MirrorBearerToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return rewriteSinkholeError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d downloading mirror asset", resp.StatusCode)
	}
	if resp.ContentLength > maxUpdateBinaryBytes {
		return fmt.Errorf("mirror asset size %d exceeds %d byte limit", resp.ContentLength, maxUpdateBinaryBytes)
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(dstPath), ".mirror-upd-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	written, copyErr := io.Copy(tmpFile, io.LimitReader(resp.Body, maxUpdateBinaryBytes+1))
	closeErr := tmpFile.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written > maxUpdateBinaryBytes {
		return fmt.Errorf("downloaded mirror asset exceeds %d byte limit", maxUpdateBinaryBytes)
	}
	if err := verifyExecutableMagic(tmpPath); err != nil {
		return err
	}
	if err := verifyFileSHA256(tmpPath, cleanSum); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

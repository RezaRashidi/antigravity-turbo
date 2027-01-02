package gateway

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/errlog"
)

func isAiCodeGRPCPath(p string) bool {
	return strings.HasPrefix(p, "/google.gca.aicode.") || strings.HasPrefix(p, "/google.cloud.businessaicode.")
}

func hasAnyActiveEnterpriseTarget(store *accounts.CachedStore) bool {
	if store == nil {
		return false
	}
	for _, em := range []string{store.Snapshot.ActiveDefault, store.Snapshot.ActiveApp, store.Snapshot.ActiveIde} {
		k := strings.ToLower(strings.TrimSpace(em))
		if k == "" {
			continue
		}
		if rec := store.ByID[k]; rec != nil && rec.Provider == "enterprise_hub" {
			return true
		}
	}
	return false
}

func resolveActiveGoogleAccount(store *accounts.CachedStore, clientTarget string) *accounts.RawAccountRecord {
	if store == nil {
		return nil
	}
	cand, _ := store.ResolveAccountForCascade("", clientTarget)
	if cand != nil {
		if cand.Provider != "" && cand.Provider != "google_oauth" {
			return nil
		}
		return cand
	}
	if hasAnyActiveEnterpriseTarget(store) {
		return nil
	}
	for _, g := range store.Ordered {
		if g != nil && (g.Provider == "google_oauth" || g.Provider == "") && g.AccessToken.Raw() != "" {
			return g
		}
	}
	return nil
}

func inferGRPCClientTarget(r *http.Request) string {
	ua := strings.ToLower(r.Header.Get("User-Agent") + " " + r.Header.Get("X-Antigravity-Client"))
	if strings.Contains(ua, "ide") || strings.Contains(ua, "agy/") || strings.Contains(ua, "jetbrains") {
		return "ide"
	}
	return "app"
}

func isGRPCHopHeader(k string) bool {
	low := strings.ToLower(strings.TrimSpace(k))
	if strings.HasPrefix(low, "x-agy-") {
		return true
	}
	switch low {
	case "connection", "proxy-connection", "keep-alive", "transfer-encoding", "upgrade", "host", "te", "content-length", "trailer", "cookie":
		return true
	default:
		return false
	}
}

func (d *DaemonServer) handleAiCodeGRPC(w http.ResponseWriter, r *http.Request) {
	store := accounts.GetCachedStore()
	clientTarget := inferGRPCClientTarget(r)
	isBridgeTok := accounts.IsEnterpriseBridgeToken(extractBearerToken(r.Header.Get("Authorization")))
	if store != nil {
		// Strict Cross-Provider Isolation: when a non-Google provider is active
		// (enterprise_hub, codex_oauth, gemini_api_key, custom_endpoint, etc.),
		// NEVER fall back to personal Google tokens and NEVER dial aicode.googleapis.com.
		if cand, _ := store.ResolveAccountForCascade("", clientTarget); cand != nil && cand.Provider != "" && cand.Provider != "google_oauth" {
			writeGRPCUnimplemented(w, "aicode gRPC unavailable for provider "+cand.Provider)
			return
		}
		if hasAnyActiveEnterpriseTarget(store) && (isBridgeTok || resolveActiveGoogleAccount(store, clientTarget) == nil) {
			writeGRPCUnimplemented(w, "aicode gRPC unavailable while enterprise_hub is active")
			return
		}
	}
	if isBridgeTok && resolveActiveGoogleAccount(store, clientTarget) == nil {
		writeGRPCUnimplemented(w, "aicode gRPC skipped for local onboarding bridge")
		return
	}

	reqPath := r.URL.Path
	origin := d.getUpstreamOriginForPath(reqPath)
	targetURL := origin + reqPath
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	var bufferedBody []byte
	var bodyReader io.Reader
	if r.Body != nil {
		if r.ContentLength >= 0 && r.ContentLength <= 256*1024 {
			if raw, rErr := io.ReadAll(io.LimitReader(r.Body, 256*1024+1)); rErr == nil && len(raw) <= 256*1024 {
				bufferedBody = raw
				bodyReader = bytes.NewReader(bufferedBody)
			} else {
				bodyReader = r.Body
			}
		} else {
			bodyReader = r.Body
		}
	}
	buildGRPCReq := func(br io.Reader) (*http.Request, error) {
		req, rErr := http.NewRequestWithContext(r.Context(), r.Method, targetURL, br)
		if rErr != nil {
			return nil, rErr
		}
		for k, vals := range r.Header {
			if isGRPCHopHeader(k) {
				continue
			}
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		return req, nil
	}
	upReq, err := buildGRPCReq(bodyReader)
	if err != nil {
		writeGRPCUnavailable(w, err.Error())
		return
	}

	grpcAcctKey := ""
	var applyAuthHeaders func(req *http.Request)
	if cand := resolveActiveGoogleAccount(store, clientTarget); cand != nil {
		grpcAcctKey = cand.Email
		tok := cand.AccessToken.Raw()
		if tok == "" || (!cand.Expiry.IsZero() && time.Until(cand.Expiry) < 2*time.Minute) {
			if fresh, rErr := accounts.RefreshGoogleTokenSingleflight(r.Context(), d.googleRefreshHTTPClientFor(cand.Email), cand, false); rErr == nil && fresh != "" {
				tok = fresh
			}
		}
		nsIDs := shouldNamespaceMultiAccountIDs(cand, store)
		needConsumer := accounts.NeedsConsumerAccountTrack(cand)
		applyAuthHeaders = func(req *http.Request) {
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			if req.Header.Get("X-Aicode-Account-Track") == "" && needConsumer {
				req.Header.Set("X-Aicode-Account-Track", "consumer")
			}
			if nsIDs {
				namespaceSwappedAccountHeaders(req.Header, grpcAcctKey)
			}
			req.Header.Set("User-Agent", normalizeAntigravityUA(r.Header.Get("User-Agent")))
		}
		applyAuthHeaders(upReq)
	} else if accounts.IsEnterpriseBridgeToken(extractBearerToken(upReq.Header.Get("Authorization"))) {
		writeGRPCUnimplemented(w, "aicode gRPC skipped for local onboarding bridge")
		return
	} else {
		upReq.Header.Set("User-Agent", normalizeAntigravityUA(r.Header.Get("User-Agent")))
	}

	client := d.upstreamHTTPClientForAccount(targetURL, grpcAcctKey, false, false)
	resp, err := client.Do(upReq)
	if err != nil && bufferedBody != nil && isRetryableNetworkErr(r.Context(), err) {
		d.resetAllProxyState()
		resilientNet := isResilientNetworkEnabled()
		if waitNetworkRetry(r.Context(), networkRetryDelay(0, resilientNet)) {
			if retryReq, bErr := buildGRPCReq(bytes.NewReader(bufferedBody)); bErr == nil {
				if applyAuthHeaders != nil {
					applyAuthHeaders(retryReq)
				} else {
					retryReq.Header.Set("User-Agent", normalizeAntigravityUA(r.Header.Get("User-Agent")))
				}
				resp, err = d.upstreamHTTPClientForAccount(targetURL, grpcAcctKey, false, false).Do(retryReq)
			}
		}
	}
	if err != nil {
		_, _ = errlog.Log(errlog.Record{
			Source:   "go_daemon",
			Category: "proxy_grpc",
			Phase:    "upstream",
			Path:     reqPath,
			Error:    "aicode gRPC upstream failed: " + err.Error(),
		}, errlog.Options{})
		if hasAnyConfiguredProvider(store) {
			writeGRPCUnimplemented(w, "aicode upstream offline fallback to ccpa")
			return
		}
		writeGRPCUnavailable(w, "aicode upstream error: "+err.Error())
		return
	}
	defer func() { _ = resp.Body.Close() }()

	for k, vals := range resp.Header {
		if isGRPCHopHeader(k) {
			continue
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	flusher, canFlush := w.(http.Flusher)
	if canFlush {
		flusher.Flush()
	}

	buf := make([]byte, 32*1024)
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if rErr != nil {
			break
		}
	}

	for k, vals := range resp.Trailer {
		for _, v := range vals {
			w.Header().Add(http.TrailerPrefix+k, v)
		}
	}
}

func writeGRPCUnavailable(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/grpc")
	w.Header().Set("Grpc-Status", "14")
	w.Header().Set("Grpc-Message", msg)
	w.WriteHeader(http.StatusOK)
}

func writeGRPCUnimplemented(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/grpc")
	w.Header().Set("Grpc-Status", "12")
	w.Header().Set("Grpc-Message", msg)
	w.WriteHeader(http.StatusOK)
}

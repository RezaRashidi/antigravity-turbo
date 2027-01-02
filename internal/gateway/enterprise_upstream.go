package gateway

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/sharegw"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/usage"
)

const (
	entMinOutboundGzipBytes  = 8192
	entRefreshMapMaxEntries  = 128
	entRefreshStaleThreshold = 10 * time.Minute
)

var (
	entRefreshMu      sync.Mutex
	entRefreshWG      sync.WaitGroup
	entLastRefresh    = map[string]time.Time{}
	entGzipWriterPool = sync.Pool{
		New: func() any {
			w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			return w
		},
	}
)

func (d *DaemonServer) handleEnterpriseHubClientProxy(
	w http.ResponseWriter,
	r *http.Request,
	rec *accounts.RawAccountRecord,
	rawBody []byte,
	reqPath string,
	isSSE bool,
	meta GenerateRequest,
	wd *StreamWatchdog,
) {
	rawURL := strings.TrimSpace(rec.BaseURL)
	if rawURL == "" && rec.RawDoc != nil {
		rawURL, _ = rec.RawDoc["enterprise_url"].(string)
	}
	tok := rec.AccessToken.Raw()
	allowLAN := false
	tlsPin := ""
	if rec.RawDoc != nil {
		allowLAN, _ = rec.RawDoc["allow_lan_http"].(bool)
		tlsPin, _ = rec.RawDoc["tls_pin_sha256"].(string)
	}
	serverURL, isLAN, err := accounts.ValidateEnterpriseServerURL(r.Context(), rawURL, allowLAN)
	if err != nil || tok == "" {
		writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"error": "enterprise_hub_misconfigured"})
		return
	}

	// Map /v1internal:... -> /enterprise/v1internal:...
	cleanPath := strings.SplitN(reqPath, "?", 2)[0]
	targetURL := serverURL + "/enterprise" + cleanPath
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	timeout := enterpriseProxyTimeout(r.URL.Path, isSSE)
	client := accounts.BuildEnterpriseHTTPClient(tlsPin, isLAN, timeout)

	method := r.Method
	if method == "" {
		method = http.MethodPost
	}
	sendBody := rawBody
	gzipped := false
	origContentEnc := strings.TrimSpace(r.Header.Get("Content-Encoding"))
	if isCloudCodeGenRPC(reqPath) && origContentEnc == "" && len(rawBody) >= entMinOutboundGzipBytes {
		if gz, ok := compressEnterpriseBodyPooled(rawBody); ok {
			sendBody = gz
			gzipped = true
		}
	}
	buildUpReq := func() (*http.Request, error) {
		var bodyReader io.Reader
		if len(sendBody) > 0 || (method != http.MethodGet && method != http.MethodHead) {
			bodyReader = bytes.NewReader(sendBody)
		}
		req, rErr := http.NewRequestWithContext(r.Context(), method, targetURL, bodyReader)
		if rErr != nil {
			return nil, rErr
		}
		copySafeNativeLSHeaders(req.Header, r.Header)
		req.Header.Set("User-Agent", normalizeAntigravityUA(r.Header.Get("User-Agent")))
		req.Header.Set("Authorization", "Bearer "+tok)
		if bodyReader != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if gzipped {
			req.Header.Set("Content-Encoding", "gzip")
		} else if origContentEnc != "" {
			req.Header.Set("Content-Encoding", origContentEnc)
		} else {
			req.Header.Del("Content-Encoding")
		}
		if isSSE {
			req.Header.Set("Accept", "text/event-stream")
			// Prevent upstream proxies from gzip-buffering SSE chunks.
			req.Header.Set("Accept-Encoding", "identity")
		} else {
			req.Header.Set("Accept", "application/json")
		}
		cidVal := strings.TrimSpace(meta.CascadeID)
		if cidVal == "" {
			cidVal = strings.TrimSpace(r.Header.Get("X-Cascade-Id"))
		}
		if cidVal == "" {
			cidVal = strings.TrimSpace(r.Header.Get("X-Antigravity-Cascade-Id"))
		}
		if cidVal != "" {
			req.Header.Set("X-Cascade-Id", cidVal)
		}
		if tid := strings.TrimSpace(r.Header.Get("X-Aicode-Trajectory-Id")); tid != "" {
			req.Header.Set("X-Aicode-Trajectory-Id", tid)
		}
		return req, nil
	}
	upReq, err := buildUpReq()
	if err != nil {
		writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"error": "enterprise_request_build_failed"})
		return
	}
	cid := strings.TrimSpace(meta.CascadeID)
	if cid == "" {
		cid = strings.TrimSpace(r.Header.Get("X-Cascade-Id"))
	}
	if cid == "" {
		cid = strings.TrimSpace(r.Header.Get("X-Antigravity-Cascade-Id"))
	}

	isGen := isCloudCodeGenRPC(reqPath)
	start := time.Now()
	acctEmail := rec.Email
	if acctEmail == "" {
		acctEmail = "enterprise_hub"
	}
	var streamID string
	var promptTok, cacheTok, candTok, thinkTok int
	var abortReason string
	ended := false
	finishStream := func(reason string) {
		if !isGen || d.usageStore == nil || ended {
			return
		}
		ended = true
		if wd != nil && wd.Reason() != "" {
			reason = wd.Reason()
		}
		d.usageStore.EndStreamByID(streamID, cid, acctEmail, "enterprise_hub", meta.Model, promptTok, cacheTok, candTok, thinkTok, reason)
	}
	if isGen && d.usageStore != nil {
		streamID = d.usageStore.BeginStreamWithID(cid, acctEmail, "enterprise_hub", meta.Model)
		defer func() {
			if !ended {
				finishStream(abortReason)
			}
		}()
	}

	resilientNet := isResilientNetworkEnabled()
	maxTries := effectiveMaxNetworkRetries()
	var resp *http.Response
	for tryIdx := 0; tryIdx <= maxTries; tryIdx++ {
		if tryIdx > 0 {
			// Re-acquire a fresh pooled client after ResetProxyTransportPools() so stale/dead HTTP/2 sockets are not reused.
			if d.upstreamClient == nil {
				client = accounts.BuildEnterpriseHTTPClient(tlsPin, isLAN, timeout)
			}
			upReq, err = buildUpReq()
			if err != nil {
				break
			}
		}
		resp, err = client.Do(upReq)
		if err == nil {
			break
		}
		if isClientCanceled(r.Context(), err, wd) || tryIdx >= maxTries || !isRetryableNetworkErr(r.Context(), err) {
			break
		}
		accounts.ResetProxyTransportPools()
		if !waitNetworkRetry(r.Context(), networkRetryDelay(tryIdx, resilientNet)) {
			break
		}
	}
	if err != nil {
		abortReason = err.Error()
		if !isClientCanceled(r.Context(), err, wd) {
			d.noteEnterpriseUpstreamResult(rec, 0, err)
		} else {
			sharegw.MarkCascadeUserCanceled(cid)
		}
		finishStream(abortReason)
		if !isGen && writeOfflineControlFallback(w, reqPath, accounts.GetCachedStore(), rec, strings.Contains(reqPath, "fetchAvailableModels")) {
			return
		}
		writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"error": "enterprise hub unreachable"})
		return
	}
	defer resp.Body.Close()
	d.noteEnterpriseUpstreamResult(rec, resp.StatusCode, nil)
	if !isGen && resp.StatusCode >= 500 && writeOfflineControlFallback(w, reqPath, accounts.GetCachedStore(), rec, strings.Contains(reqPath, "fetchAvailableModels")) {
		return
	}

	if ra := resp.Header.Get("Retry-After"); ra != "" {
		w.Header().Set("Retry-After", ra)
	}
	if rid := resp.Header.Get("X-Request-Id"); rid != "" {
		w.Header().Set("X-Request-Id", rid)
	}

	if isExperimentConfigRPC(reqPath) && resp.StatusCode == http.StatusOK && !isSSE {
		dec, dErr := OpenDecodedBody(resp)
		if dErr != nil {
			writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"error": "enterprise response decode failed"})
			return
		}
		defer dec.Close()
		expRaw, rErr := io.ReadAll(io.LimitReader(dec, 4<<20))
		if rErr != nil {
			writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"error": "enterprise response read failed"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(injectExperimentsOverrides(expRaw, reqPath))
		return
	}

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	var totalBytes int64
	var writeErr, readErr error
	if isSSE && resp.StatusCode == http.StatusOK {
		w.Header().Set("Cache-Control", "no-cache, no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(resp.StatusCode)
		rc := http.NewResponseController(w)
		_ = rc.Flush()
		if dec, dErr := OpenDecodedBody(resp); dErr == nil {
			defer dec.Close()
			buf := sseBufPool.Get().([]byte)
			defer sseBufPool.Put(buf)
			var tail streamTail
			for {
				n, rErr := dec.Read(buf)
				if n > 0 {
					totalBytes += int64(n)
					chunk := buf[:n]
					prevTail := tail.window()
					tailSlice := tail.push(chunk)
					if isGen {
						extractEnterpriseUsageTail(tailSlice, &promptTok, &cacheTok, &candTok, &thinkTok)
						isThink := bytes.Contains(chunk, sseThoughtTrue) || markerStraddles(prevTail, chunk, sseThoughtTrue)
						hasFuncCall := bytes.Contains(chunk, sseFunctionCall) || markerStraddles(prevTail, chunk, sseFunctionCall)
						trimmedChunk := bytes.TrimSpace(chunk)
						isHeartbeat := len(trimmedChunk) == 0 || (bytes.HasPrefix(trimmedChunk, []byte(":")) && !bytes.Contains(trimmedChunk, []byte("data:")))
						if wd != nil && !isHeartbeat {
							if isThink && !hasFuncCall {
								if tTxt := extractThoughtTextFromChunk(chunk); tTxt != "" {
									wd.RecordThinking(tTxt)
								} else {
									wd.RecordActivity(false)
								}
							} else {
								wd.RecordActivity(true)
							}
						}
						if !isHeartbeat && d.usageStore != nil {
							if isThink {
								d.usageStore.UpdateStreamChunkByID(streamID, 0, int64(n), true)
							} else {
								d.usageStore.UpdateStreamChunkByID(streamID, int64(n), 0, false)
							}
						}
					}
					if _, wErr := w.Write(chunk); wErr != nil {
						writeErr = wErr
						break
					}
					_ = rc.Flush()
				}
				if rErr != nil {
					if rErr != io.EOF {
						readErr = rErr
					}
					break
				}
			}
		}
	} else {
		dec, dErr := OpenDecodedBody(resp)
		if dErr != nil {
			abortReason = dErr.Error()
			finishStream(abortReason)
			writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"error": "enterprise response decode failed"})
			return
		}
		defer dec.Close()
		if isGen && resp.StatusCode == http.StatusOK {
			rawResp, rErr := io.ReadAll(io.LimitReader(dec, 32<<20))
			if rErr != nil {
				readErr = rErr
			}
			totalBytes = int64(len(rawResp))
			if totalBytes > 0 {
				extractEnterpriseUsageTail(rawResp, &promptTok, &cacheTok, &candTok, &thinkTok)
				if d.usageStore != nil {
					d.usageStore.UpdateStreamChunkByID(streamID, totalBytes, 0, false)
				}
			}
			w.WriteHeader(resp.StatusCode)
			if totalBytes > 0 {
				_, writeErr = w.Write(rawResp)
			}
		} else {
			w.WriteHeader(resp.StatusCode)
			totalBytes, _ = io.Copy(w, io.LimitReader(dec, 32<<20))
		}
	}

	if isGen {
		wdReason := ""
		if wd != nil {
			wdReason = wd.Reason()
		}
		var served bool
		abortReason, served = streamOutcome(writeErr, readErr, wdReason)
		if resp.StatusCode >= 400 && abortReason == "" {
			abortReason = http.StatusText(resp.StatusCode)
		}
		finishStream(abortReason)
		if d.usageStore != nil && resp.StatusCode == http.StatusOK && totalBytes > 0 && served {
			d.usageStore.RecordTurn(usage.TurnRecord{
				CascadeID:  cid,
				Account:    acctEmail,
				Provider:   "enterprise_hub",
				Model:      meta.Model,
				PromptTok:  promptTok,
				CachedTok:  cacheTok,
				OutputTok:  candTok,
				ThoughtTok: thinkTok,
				DurationMs: time.Since(start).Milliseconds(),
			})
		}
	}

	// Background quota refresh on 429 (1s min cooldown) or debounced (5s) after generation turns.
	if resp.StatusCode == http.StatusTooManyRequests || isGen {
		triggerEnterpriseQuotaRefreshAsync(rec, resp.StatusCode == http.StatusTooManyRequests)
	}
}

func triggerEnterpriseQuotaRefreshAsync(rec *accounts.RawAccountRecord, immediate bool) {
	if rec == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(rec.Email))
	if key == "" {
		return
	}
	now := time.Now()
	minCooldown := 5 * time.Second
	if immediate {
		minCooldown = 1 * time.Second
	}

	entRefreshMu.Lock()
	if last, ok := entLastRefresh[key]; ok && now.Sub(last) < minCooldown {
		entRefreshMu.Unlock()
		return
	}
	if len(entLastRefresh) >= entRefreshMapMaxEntries {
		for k, ts := range entLastRefresh {
			if now.Sub(ts) > entRefreshStaleThreshold {
				delete(entLastRefresh, k)
			}
		}
		if len(entLastRefresh) >= entRefreshMapMaxEntries {
			clear(entLastRefresh)
		}
	}
	entLastRefresh[key] = now
	entRefreshMu.Unlock()

	cp := *rec
	entRefreshWG.Add(1)
	go func() {
		defer entRefreshWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = accounts.RefreshEnterpriseQuota(ctx, &cp)
	}()
}

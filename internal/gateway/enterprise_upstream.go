package gateway

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/sharegw"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/usage"
	"github.com/tidwall/gjson"
)

const (
	entMinOutboundGzipBytes  = 8192
	entRefreshMapMaxEntries  = 128
	entRefreshStaleThreshold = 10 * time.Minute
)

var (
	entRefreshMu      sync.Mutex
	entLastRefresh    = map[string]time.Time{}
	entGzipWriterPool = sync.Pool{
		New: func() any {
			w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			return w
		},
	}
)

func (d *DaemonServer) registerEnterpriseClientRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/enterprise/client/login", d.handleEnterpriseClientLogin)
	mux.HandleFunc("/api/enterprise/client/refresh", d.handleEnterpriseClientRefresh)
}

func (d *DaemonServer) handleEnterpriseClientLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return
	}
	var in accounts.EnterpriseLoginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON"})
		return
	}
	acc, err := accounts.EnterpriseClientLogin(r.Context(), in)
	if err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	accounts.InvalidateCache()
	_ = accounts.GetCachedStore()
	em := ""
	if acc != nil {
		em = acc.Email
	}
	d.getUIBridge().publish(uiBridgeEvent{Type: "accounts_updated", Provider: "enterprise_hub", Email: em})
	writeJSONDaemon(w, http.StatusOK, map[string]any{"ok": true, "account": acc})
}

func (d *DaemonServer) handleEnterpriseClientRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return
	}
	var in struct {
		Email string `json:"email"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in)
	store := accounts.GetCachedStore()
	if store == nil {
		writeJSONDaemon(w, http.StatusNotFound, map[string]any{"ok": false, "error": "account store unavailable"})
		return
	}
	rec := store.ByID[strings.ToLower(strings.TrimSpace(in.Email))]
	if rec == nil || rec.Provider != "enterprise_hub" {
		writeJSONDaemon(w, http.StatusNotFound, map[string]any{"ok": false, "error": "enterprise account not found"})
		return
	}
	if err := accounts.RefreshEnterpriseQuota(r.Context(), rec); err != nil {
		writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSONDaemon(w, http.StatusOK, map[string]any{"ok": true})
}

func compressEnterpriseBodyPooled(raw []byte) ([]byte, bool) {
	if len(raw) < entMinOutboundGzipBytes {
		return nil, false
	}
	var buf bytes.Buffer
	buf.Grow(len(raw) / 4)
	gw, ok := entGzipWriterPool.Get().(*gzip.Writer)
	if !ok || gw == nil {
		var err error
		gw, err = gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if err != nil {
			return nil, false
		}
	} else {
		gw.Reset(&buf)
	}
	_, wErr := gw.Write(raw)
	cErr := gw.Close()
	gw.Reset(io.Discard)
	entGzipWriterPool.Put(gw)
	if wErr != nil || cErr != nil {
		return nil, false
	}
	compressed := buf.Bytes()
	if len(compressed) >= len(raw) {
		return nil, false
	}
	return compressed, true
}

func enterpriseProxyTimeout(reqPath string, isSSE bool) time.Duration {
	if isSSE || isCloudCodeGenRPC(reqPath) {
		return 0 // Streaming & non-SSE generation rely on r.Context() + transport ResponseHeaderTimeout
	}
	if strings.Contains(reqPath, "fetchAvailableModels") {
		return 8 * time.Second
	}
	return 30 * time.Second
}

// extractEnterpriseUsageTail extracts both Gemini usageMetadata and Claude snake_case cache/token counts
// from a rolling SSE tail or JSON body so prompt-footer telemetry matches native Google accounts.
func extractEnterpriseUsageTail(tail []byte, promptTok, cacheTok, candTok, thinkTok *int) {
	if bytes.Contains(tail, sseTokenCount) {
		extractGoogleUsageTail(tail, promptTok, cacheTok, candTok, thinkTok)
	}
	if bytes.Contains(tail, []byte("cache_read_input_tokens")) || bytes.Contains(tail, []byte(`"input_tokens"`)) {
		for _, line := range bytes.Split(tail, []byte{'\n'}) {
			trimmed := bytes.TrimSpace(line)
			if bytes.HasPrefix(trimmed, []byte("data:")) {
				trimmed = bytes.TrimSpace(trimmed[5:])
			}
			if len(trimmed) < 2 || trimmed[0] != '{' {
				continue
			}
			root := gjson.ParseBytes(trimmed)
			u := root.Get("message.usage")
			if !u.Exists() {
				u = root.Get("usage")
			}
			if !u.Exists() || !u.IsObject() {
				continue
			}
			cRead := int(u.Get("cache_read_input_tokens").Int())
			cCreate := int(u.Get("cache_creation_input_tokens").Int())
			inU := int(u.Get("input_tokens").Int())
			outT := int(u.Get("output_tokens").Int())
			if cRead > *cacheTok {
				*cacheTok = cRead
			}
			if tot := inU + cRead + cCreate; tot > *promptTok {
				*promptTok = tot
			}
			if outT > *candTok {
				*candTok = outT
			}
		}
	}
}

// handleEnterpriseHubClientProxy forwards CloudCode RPCs from the local Antigravity client
// directly to the user's Enterprise Hub without ever failing over to personal accounts.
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
	var bodyReader io.Reader
	if len(sendBody) > 0 || (method != http.MethodGet && method != http.MethodHead) {
		bodyReader = bytes.NewReader(sendBody)
	}
	upReq, err := http.NewRequestWithContext(r.Context(), method, targetURL, bodyReader)
	if err != nil {
		writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"error": "enterprise_request_build_failed"})
		return
	}
	copySafeNativeLSHeaders(upReq.Header, r.Header)
	upReq.Header.Set("User-Agent", normalizeAntigravityUA(r.Header.Get("User-Agent")))
	upReq.Header.Set("Authorization", "Bearer "+tok)
	if bodyReader != nil {
		upReq.Header.Set("Content-Type", "application/json")
	}
	if gzipped {
		upReq.Header.Set("Content-Encoding", "gzip")
	} else if origContentEnc != "" {
		upReq.Header.Set("Content-Encoding", origContentEnc)
	} else {
		upReq.Header.Del("Content-Encoding")
	}
	if isSSE {
		upReq.Header.Set("Accept", "text/event-stream")
		// Prevent upstream proxies from gzip-buffering SSE chunks.
		upReq.Header.Set("Accept-Encoding", "identity")
	} else {
		upReq.Header.Set("Accept", "application/json")
	}
	cid := strings.TrimSpace(meta.CascadeID)
	if cid == "" {
		cid = strings.TrimSpace(r.Header.Get("X-Cascade-Id"))
	}
	if cid == "" {
		cid = strings.TrimSpace(r.Header.Get("X-Antigravity-Cascade-Id"))
	}
	if cid != "" {
		upReq.Header.Set("X-Cascade-Id", cid)
	}
	if tid := strings.TrimSpace(r.Header.Get("X-Aicode-Trajectory-Id")); tid != "" {
		upReq.Header.Set("X-Aicode-Trajectory-Id", tid)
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

	resp, err := client.Do(upReq)
	if err != nil {
		abortReason = err.Error()
		if !isClientCanceled(r.Context(), err, wd) {
			d.noteEnterpriseUpstreamResult(rec, 0, err)
		} else {
			sharegw.MarkCascadeUserCanceled(cid)
		}
		finishStream(abortReason)
		writeJSONDaemon(w, http.StatusBadGateway, map[string]any{"error": "enterprise hub unreachable"})
		return
	}
	defer resp.Body.Close()
	d.noteEnterpriseUpstreamResult(rec, resp.StatusCode, nil)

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
						if wd != nil {
							if isThink && !hasFuncCall {
								if tTxt := extractThoughtTextFromChunk(chunk); tTxt != "" {
									wd.RecordThinking(tTxt)
								} else {
									wd.RecordActivity(false)
								}
							} else {
								wd.RecordActivity(!isHeartbeat)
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = accounts.RefreshEnterpriseQuota(ctx, &cp)
	}()
}

package sharegw

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

func wsAdaptiveWriteDeadline(payloadLen int) time.Duration {
	d := 15 * time.Second
	if payloadLen > 256*1024 {
		extra := time.Duration(payloadLen/(64*1024)) * time.Second
		d += extra
		if d > 45*time.Second {
			d = 45 * time.Second
		}
	}
	return d
}

func configureClientWSCompression(conn *websocket.Conn, r *http.Request, isServer bool) {
	if conn == nil {
		return
	}
	// Level 5 gives near-level-6 JSON ratio (~69% reduction on multi-MB boot RPCs) without level-9 CPU/GC spikes.
	_ = conn.SetCompressionLevel(5)
	if isServer && r != nil && !isTestRuntime() {
		ext := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-WebSocket-Extensions")))
		log.Printf("[sharegw] ws-open extDeflate=%v mobile=%v", strings.Contains(ext, "permessage-deflate"), isMobileUserAgent(r.Header.Get("User-Agent")))
	}
}

func sanitizeWSForwardHeader(val string, maxLen int) string {
	val = strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(strings.TrimSpace(val))
	if maxLen > 0 && len(val) > maxLen {
		val = val[:maxLen]
	}
	return val
}

func buildUpstreamWSHeaders(r *http.Request, httpOrig string, ls LSAuthInfo) http.Header {
	hdr := http.Header{}
	hdr.Set("Origin", fmt.Sprintf("%s://127.0.0.1:%d", httpOrig, ls.Port))
	if ls.CSRFToken != "" {
		hdr.Set("x-codeium-csrf-token", ls.CSRFToken)
	}
	if r != nil {
		// language_server's /voice/ws handler parses Accept-Language via
		// parseAcceptLanguage -> withPredictedLanguageHint to pick reply language.
		if lang := sanitizeWSForwardHeader(r.Header.Get("Accept-Language"), 256); lang != "" {
			hdr.Set("Accept-Language", lang)
		}
		if ua := sanitizeWSForwardHeader(r.Header.Get("User-Agent"), 512); ua != "" {
			hdr.Set("User-Agent", ua)
		}
	}
	return hdr
}

func negotiatedSubprotocolHeader(r *http.Request, upConn *websocket.Conn) http.Header {
	if r == nil || upConn == nil {
		return nil
	}
	sp := upConn.Subprotocol()
	if sp == "" {
		return nil
	}
	for _, clientProto := range websocket.Subprotocols(r) {
		if clientProto == sp {
			return http.Header{"Sec-WebSocket-Protocol": []string{sp}}
		}
	}
	return nil
}

func (s *Server) serveWSPrimingProbe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.resolveLSAuth().Port <= 0 {
		http.Error(w, "Language Server is not running", http.StatusServiceUnavailable)
		return
	}
	// Instant 204 satisfies Antigravity WS redial priming (200..299) without proxying full HTML or minting tokens.
	w.WriteHeader(http.StatusNoContent)
}

func exchangeLSAuthBody(ctx context.Context, ls LSAuthInfo, body []byte) (int, string, []byte, error) {
	cCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var lastErr error
	for _, sc := range getLSSchemeOrder(ls.Port) {
		req, rErr := http.NewRequestWithContext(cCtx, http.MethodPost, fmt.Sprintf("%s://127.0.0.1:%d/auth", sc, ls.Port), bytes.NewReader(body))
		if rErr != nil {
			lastErr = rErr
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", fmt.Sprintf("%s://127.0.0.1:%d", sc, ls.Port))
		if ls.CSRFToken != "" {
			req.Header.Set("x-codeium-csrf-token", ls.CSRFToken)
		}
		resp, dErr := lsMintClient.Do(req)
		if dErr != nil {
			lastErr = dErr
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
		_ = resp.Body.Close()
		setLSSchemeCached(ls.Port, sc)
		return resp.StatusCode, resp.Header.Get("Content-Type"), raw, nil
	}
	return 0, "", nil, lastErr
}

// handleAuthenticatedLSAuth proxies POST /auth for verified Server Mode and full-scope sessions
// and transparently mints a fresh one-time bootstrapToken if a SW-cached token expired (401).
func (s *Server) handleAuthenticatedLSAuth(w http.ResponseWriter, r *http.Request, ls LSAuthInfo) {
	w.Header().Set("Cache-Control", "no-store")
	if ls.Port <= 0 {
		http.Error(w, `{"error":"Language Server is not running"}`, http.StatusServiceUnavailable)
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	_ = r.Body.Close()
	hasTok := false
	var reqDoc map[string]any
	if len(body) > 0 && json.Unmarshal(body, &reqDoc) == nil {
		if bt, _ := reqDoc["bootstrapToken"].(string); strings.TrimSpace(bt) != "" {
			hasTok = true
		}
	}
	var status int
	var ct string
	var raw []byte
	var err error
	if hasTok {
		status, ct, raw, err = exchangeLSAuthBody(r.Context(), ls, body)
		if err == nil && status == http.StatusOK {
			if ct == "" {
				ct = "application/json"
			}
			w.Header().Set("Content-Type", ct)
			w.WriteHeader(status)
			_, _ = w.Write(raw)
			return
		}
	}
	// Cached/consumed bootstrapToken failed (or wake recovery sent {}): mint fresh token for this verified session.
	if err != nil && !isTestRuntime() {
		if fresh := discoverLSAuthFallback(); fresh.Port > 0 && (fresh.Port != ls.Port || fresh.CSRFToken != ls.CSRFToken) {
			s.RegisterLS(fresh)
			ls = fresh
		}
	}
	freshTok := s.mintLSBootstrapToken(r.Context(), ls)
	if freshTok == "" && !isTestRuntime() {
		if fresh := discoverLSAuthFallback(); fresh.Port > 0 && (fresh.Port != ls.Port || fresh.CSRFToken != ls.CSRFToken) {
			s.RegisterLS(fresh)
			ls = fresh
			freshTok = s.mintLSBootstrapToken(r.Context(), ls)
		}
	}
	if freshTok != "" {
		freshBody, _ := json.Marshal(map[string]string{"bootstrapToken": freshTok})
		if st2, ct2, raw2, err2 := exchangeLSAuthBody(r.Context(), ls, freshBody); err2 == nil {
			if ct2 == "" {
				ct2 = "application/json"
			}
			w.Header().Set("Content-Type", ct2)
			w.WriteHeader(st2)
			_, _ = w.Write(raw2)
			return
		}
	}
	if err == nil && status > 0 {
		if ct == "" {
			ct = "text/plain; charset=utf-8"
		}
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(status)
		_, _ = w.Write(raw)
		return
	}
	http.Error(w, `{"error":"Language Server auth unavailable"}`, http.StatusBadGateway)
}

func (s *Server) dialLSWebSocketWithFallback(r *http.Request, ls LSAuthInfo) (*websocket.Conn, LSAuthInfo, error) {
	upPath, upQuery, _ := rewriteShareUpstreamPath(r, ls.CSRFToken)
	if upQuery != "" {
		upPath += "?" + upQuery
	}
	upConn, err := dialLSWebSocket(r, ls, upPath)
	if err == nil && upConn != nil {
		return upConn, ls, nil
	}
	if fresh := discoverLSAuthFallback(); fresh.Port > 0 && (fresh.Port != ls.Port || fresh.CSRFToken != ls.CSRFToken) {
		s.RegisterLS(fresh)
		ls = fresh
		upPath, upQuery, _ = rewriteShareUpstreamPath(r, ls.CSRFToken)
		if upQuery != "" {
			upPath += "?" + upQuery
		}
		upConn, err = dialLSWebSocket(r, ls, upPath)
	}
	return upConn, ls, err
}

func forwardWSCloseFromErr(err error, sendClose func(code int, text string)) {
	var ce *websocket.CloseError
	if !errors.As(err, &ce) {
		return
	}
	if ce.Code < 1000 || ce.Code == websocket.CloseNoStatusReceived ||
		ce.Code == websocket.CloseAbnormalClosure || ce.Code == websocket.CloseTLSHandshake {
		return
	}
	sendClose(ce.Code, ce.Text)
}

func (s *Server) serveGuestWebSocket(w http.ResponseWriter, r *http.Request, entry ShareEntry, allowFiles bool, sid string) {
	s.mu.RLock()
	cfg := s.cfg
	s.mu.RUnlock()
	if !IsSameOriginGatewayRequest(r, cfg) {
		http.Error(w, "forbidden ws origin", http.StatusForbidden)
		return
	}

	ls := s.resolveLSAuth()
	var upConn *websocket.Conn
	var respHdr http.Header
	if ls.Port > 0 {
		var dialErr error
		upConn, ls, dialErr = s.dialLSWebSocketWithFallback(r, ls)
		if dialErr != nil || upConn == nil {
			http.Error(w, "Language Server websocket unavailable", http.StatusBadGateway)
			return
		}
		respHdr = negotiatedSubprotocolHeader(r, upConn)
	}

	conn, err := s.upgrader.Upgrade(w, r, respHdr)
	if err != nil {
		if upConn != nil {
			_ = upConn.Close()
		}
		return
	}
	defer func() {
		s.unregisterLiveWS(conn)
		_ = conn.Close()
	}()
	ip := ResolveClientIP(r, cfg.TrustProxy)
	ua := summarizeUserAgent(r.Header.Get("User-Agent"))
	s.registerLiveWS(conn, &entry, sid, ip, ua, false)

	if upConn != nil {
		s.bridgeWebSocketWithUpstream(conn, upConn, r, ls, entry, allowFiles, false, "")
		return
	}

	conn.SetReadLimit(maxRPCBodyBytes)
	wf := NewWSFilter(250 * time.Millisecond)
	allowedCID := entry.CascadeID
	if allowedCID == "" {
		allowedCID = entry.ConversationID
	}
	for {
		mt, payload, rErr := conn.ReadMessage()
		if rErr != nil {
			return
		}
		if entry.Scope != "full" && mt != websocket.TextMessage {
			msg := websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "binary ws blocked")
			_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
			return
		}
		var ctrl struct {
			Type     string `json:"type"`
			StreamID string `json:"streamId"`
		}
		_ = json.Unmarshal(payload, &ctrl)
		if ctrl.Type == "cancel" && ctrl.StreamID != "" {
			wf.MarkCanceled(ctrl.StreamID)
		} else if ctrl.StreamID != "" {
			wf.Track(ctrl.StreamID)
		}
		if !InspectGuestFrame(payload, allowedCID, allowFiles) || hasBlockedGuestSlashCommand(payload) {
			msg := websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "blocked by share firewall")
			_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
			return
		}
		if wErr := conn.WriteMessage(mt, payload); wErr != nil {
			return
		}
	}
}

func (s *Server) allowWSUpgradeOrigin(r *http.Request) bool {
	if checkWSOrigin(r) {
		return true
	}
	if s == nil {
		return false
	}
	s.mu.RLock()
	cfg := s.cfg
	s.mu.RUnlock()
	return IsSameOriginGatewayRequest(r, cfg)
}

func (s *Server) serveServerWebSocket(w http.ResponseWriter, r *http.Request, sid string, cfg Config) {
	if !IsSameOriginGatewayRequest(r, cfg) {
		http.Error(w, "forbidden ws origin", http.StatusForbidden)
		return
	}
	if !s.canAcceptServerWS(sid, maxServerWSPerSession, maxServerWSConns) {
		http.Error(w, "too many active websocket connections", http.StatusTooManyRequests)
		return
	}
	ls := s.resolveLSAuth()
	if ls.Port <= 0 {
		http.Error(w, "Language Server is not running", http.StatusServiceUnavailable)
		return
	}
	upConn, ls, dialErr := s.dialLSWebSocketWithFallback(r, ls)
	if dialErr != nil || upConn == nil {
		http.Error(w, "Language Server websocket unavailable", http.StatusBadGateway)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, negotiatedSubprotocolHeader(r, upConn))
	if err != nil {
		_ = upConn.Close()
		return
	}
	defer func() {
		s.unregisterLiveWS(conn)
		_ = conn.Close()
	}()
	ip := ResolveClientIP(r, cfg.TrustProxy)
	ua := summarizeUserAgent(r.Header.Get("User-Agent"))
	s.registerLiveWS(conn, nil, sid, ip, ua, true)
	srvEntry := ShareEntry{Scope: "full", Interactive: true, AllowFiles: true, AllowFileWrite: true, AllowCommands: true, AllowShare: true}
	s.bridgeWebSocketWithUpstream(conn, upConn, r, ls, srvEntry, true, true, sid)
}

func (s *Server) bridgeGuestWebSocket(clientConn *websocket.Conn, r *http.Request, ls LSAuthInfo, entry ShareEntry, allowFiles bool) {
	upConn, ls, err := s.dialLSWebSocketWithFallback(r, ls)
	if err != nil || upConn == nil {
		_ = clientConn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "upstream unavailable"), time.Now().Add(time.Second))
		return
	}
	s.bridgeWebSocketWithUpstream(clientConn, upConn, r, ls, entry, allowFiles, false, "")
}

func (s *Server) bridgeServerWebSocket(clientConn *websocket.Conn, r *http.Request, ls LSAuthInfo, sid string) {
	upConn, ls, err := s.dialLSWebSocketWithFallback(r, ls)
	if err != nil || upConn == nil {
		_ = clientConn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "upstream unavailable"), time.Now().Add(time.Second))
		return
	}
	srvEntry := ShareEntry{Scope: "full", Interactive: true, AllowFiles: true, AllowFileWrite: true, AllowCommands: true, AllowShare: true}
	s.bridgeWebSocketWithUpstream(clientConn, upConn, r, ls, srvEntry, true, true, sid)
}

func dialLSWebSocket(r *http.Request, ls LSAuthInfo, upPath string) (*websocket.Conn, error) {
	var lastErr error
	subproto := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Protocol"))
	var subprotos []string
	if subproto != "" {
		cleanProto := strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(subproto)
		for _, p := range strings.Split(cleanProto, ",") {
			if tp := strings.TrimSpace(p); tp != "" {
				subprotos = append(subprotos, tp)
			}
		}
	}
	for _, sc := range getLSSchemeOrder(ls.Port) {
		wsScheme, httpOrig := "ws", "http"
		if sc == "https" {
			wsScheme, httpOrig = "wss", "https"
		}
		dialer := websocket.Dialer{
			TLSClientConfig:  &tls.Config{InsecureSkipVerify: true},
			HandshakeTimeout: 8 * time.Second,
			Subprotocols:     subprotos,
		}
		hdr := buildUpstreamWSHeaders(r, httpOrig, ls)
		u := fmt.Sprintf("%s://127.0.0.1:%d%s", wsScheme, ls.Port, upPath)
		upConn, _, err := dialer.DialContext(r.Context(), u, hdr)
		if err == nil {
			setLSSchemeCached(ls.Port, sc)
			return upConn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

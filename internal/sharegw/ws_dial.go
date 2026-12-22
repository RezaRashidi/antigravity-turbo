package sharegw

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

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

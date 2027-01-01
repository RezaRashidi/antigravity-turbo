package sharegw

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

const (
	maxBrowserStreamFrameBytes = 4 << 20
	maxBrowserCmdBytes         = 128 << 10
)

var wcvLoopbackClient = &http.Client{
	Timeout: 6 * time.Second,
	Transport: &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     60 * time.Second,
	},
}

// ParseRegisterWCV parses Electron main-process WebContentsView bridge registration JSON safely.
func ParseRegisterWCV(r io.Reader) (WCVBridgeInfo, error) {
	var body struct {
		Port        int    `json:"port"`
		Token       string `json:"token"`
		PID         int    `json:"pid"`
		HubWindowID string `json:"hubWindowId"`
	}
	if err := json.NewDecoder(io.LimitReader(r, 8<<10)).Decode(&body); err != nil {
		return WCVBridgeInfo{}, err
	}
	tok := strings.TrimSpace(body.Token)
	if body.Port < 1024 || body.Port > 65535 || len(tok) < 16 {
		return WCVBridgeInfo{}, fmt.Errorf("valid loopback port and bridge token required")
	}
	hubWin := strings.TrimSpace(body.HubWindowID)
	if len(hubWin) > 128 {
		hubWin = ""
	}
	return WCVBridgeInfo{Port: body.Port, Token: tok, PID: body.PID, HubWindowID: hubWin, UpdatedAt: time.Now().UnixMilli()}, nil
}

// RegisterWCV binds the live Electron main-process WebContentsView bridge for Server Mode streaming.
func (s *Server) RegisterWCV(info WCVBridgeInfo) {
	s.mu.Lock()
	if s.wcvBridge.Port != info.Port || s.wcvBridge.Token != info.Token || s.wcvBridge.PID != info.PID {
		s.wcvRegConvos = nil
	}
	if info.HubWindowID == "" && s.wcvBridge.Port == info.Port && s.wcvBridge.Token == info.Token && s.wcvBridge.HubWindowID != "" {
		info.HubWindowID = s.wcvBridge.HubWindowID
	}
	s.wcvBridge = info
	s.mu.Unlock()
}

func (s *Server) updateWCVHubWindowID(hubWinID string) {
	id := strings.TrimSpace(hubWinID)
	if id == "" || len(id) > 128 {
		return
	}
	s.mu.Lock()
	if s.wcvBridge.Port >= 1024 && s.wcvBridge.Token != "" && s.wcvBridge.HubWindowID != id {
		s.wcvBridge.HubWindowID = id
	}
	s.mu.Unlock()
}

func (s *Server) ensureWCVHubWindowID(ctx context.Context) (WCVBridgeInfo, bool) {
	info, ok := s.resolveWCVBridge()
	if !ok || info.HubWindowID != "" {
		return info, ok
	}
	tCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	code, raw, err := callWCVBridgeJSON(tCtx, info, http.MethodGet, "/wcv/tabs", nil)
	cancel()
	if err == nil && code == http.StatusOK {
		var doc struct {
			HubWindowID string `json:"hubWindowId"`
		}
		if json.Unmarshal(raw, &doc) == nil && strings.TrimSpace(doc.HubWindowID) != "" {
			s.updateWCVHubWindowID(doc.HubWindowID)
			info.HubWindowID = strings.TrimSpace(doc.HubWindowID)
		}
	}
	return info, true
}

func (s *Server) registerRemoteConvoOnWCV(info WCVBridgeInfo, cascadeID string) {
	cid := strings.TrimSpace(cascadeID)
	if cid == "" || len(cid) > 128 || info.Port < 1024 || info.Token == "" {
		return
	}
	now := time.Now().UnixMilli()
	s.mu.Lock()
	if s.wcvRegConvos == nil {
		s.wcvRegConvos = map[string]int64{}
	}
	if ts, ok := s.wcvRegConvos[cid]; ok && now-ts < 60_000 {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	code, raw, err := callWCVBridgeJSON(ctx, info, http.MethodPost, "/wcv/register-convo", map[string]any{"cascadeId": cid})
	cancel()
	if err != nil || code != http.StatusOK {
		return
	}
	var res struct {
		Registered  bool   `json:"registered"`
		HubWindowID string `json:"hubWindowId"`
	}
	if json.Unmarshal(raw, &res) == nil {
		if res.HubWindowID != "" {
			s.updateWCVHubWindowID(res.HubWindowID)
		}
		if res.Registered {
			s.mu.Lock()
			if s.wcvRegConvos == nil {
				s.wcvRegConvos = map[string]int64{}
			}
			s.wcvRegConvos[cid] = now
			s.mu.Unlock()
		}
	}
}

func (s *Server) resolveWCVBridge() (WCVBridgeInfo, bool) {
	s.mu.RLock()
	cur := s.wcvBridge
	s.mu.RUnlock()
	if cur.Port < 1024 || cur.Token == "" {
		return WCVBridgeInfo{}, false
	}
	if cur.PID > 0 && !isTestRuntime() && !paths.IsProcessAlive(cur.PID) {
		s.RegisterWCV(WCVBridgeInfo{})
		return WCVBridgeInfo{}, false
	}
	return cur, true
}

func isAllowedBrowserNavURL(raw string) bool {
	uStr := strings.TrimSpace(raw)
	if uStr == "" {
		return false
	}
	if strings.EqualFold(uStr, "about:blank") {
		return true
	}
	u, err := url.Parse(uStr)
	if err != nil {
		return false
	}
	sc := strings.ToLower(strings.TrimSpace(u.Scheme))
	return (sc == "http" || sc == "https") && strings.TrimSpace(u.Host) != ""
}

func callWCVBridgeJSON(ctx context.Context, info WCVBridgeInfo, method, path string, payload any) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d%s", info.Port, path), body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("X-Agy-Wcv-Token", info.Token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := wcvLoopbackClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, rErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return resp.StatusCode, data, rErr
}

type wcvFrameResp struct {
	JPEG         []byte
	Width        int
	Height       int
	URL          string
	Title        string
	Loading      bool
	CanGoBack    bool
	CanGoForward bool
}

func fetchWCVBridgeFrame(ctx context.Context, info WCVBridgeInfo, tabKey string, quality, width, height int) (wcvFrameResp, int, error) {
	q := url.Values{}
	q.Set("tabKey", tabKey)
	q.Set("q", strconv.Itoa(quality))
	if width > 0 && height > 0 {
		q.Set("w", strconv.Itoa(width))
		q.Set("h", strconv.Itoa(height))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/wcv/frame?%s", info.Port, q.Encode()), nil)
	if err != nil {
		return wcvFrameResp{}, 0, err
	}
	req.Header.Set("X-Agy-Wcv-Token", info.Token)
	resp, err := wcvLoopbackClient.Do(req)
	if err != nil {
		return wcvFrameResp{}, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return wcvFrameResp{}, resp.StatusCode, nil
	}
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxBrowserStreamFrameBytes))
	if rErr != nil {
		return wcvFrameResp{}, resp.StatusCode, rErr
	}
	wVal, _ := strconv.Atoi(resp.Header.Get("X-Wcv-Width"))
	hVal, _ := strconv.Atoi(resp.Header.Get("X-Wcv-Height"))
	decTitle, _ := url.QueryUnescape(resp.Header.Get("X-Wcv-Title"))
	decURL, _ := url.QueryUnescape(resp.Header.Get("X-Wcv-Url"))
	return wcvFrameResp{
		JPEG:         raw,
		Width:        wVal,
		Height:       hVal,
		URL:          decURL,
		Title:        decTitle,
		Loading:      resp.Header.Get("X-Wcv-Loading") == "1",
		CanGoBack:    resp.Header.Get("X-Wcv-Back") == "1",
		CanGoForward: resp.Header.Get("X-Wcv-Forward") == "1",
	}, resp.StatusCode, nil
}

// patchSendUserCascadePayload mutates a SendUserCascadeMessage JSON object in-place when
// a live Electron WCV bridge is active on the server so stale browser tabs never disable
// built-in Electron WebView browser or omit senderWindowId.
func (s *Server) patchSendUserCascadePayload(pl map[string]any) bool {
	if pl == nil {
		return false
	}
	info, ok := s.ensureWCVHubWindowID(context.Background())
	if !ok {
		return false
	}
	if cid, _ := pl["cascadeId"].(string); strings.TrimSpace(cid) != "" {
		s.registerRemoteConvoOnWCV(info, cid)
		if info.HubWindowID == "" {
			if fresh, fOk := s.resolveWCVBridge(); fOk {
				info = fresh
			}
		}
	}
	changed := false
	if info.HubWindowID != "" {
		if cur, _ := pl["senderWindowId"].(string); strings.TrimSpace(cur) != info.HubWindowID {
			pl["senderWindowId"] = info.HubWindowID
			changed = true
		}
	}
	if cc, ok := pl["cascadeConfig"].(map[string]any); ok && cc != nil {
		if pc, ok := cc["plannerConfig"].(map[string]any); ok && pc != nil {
			if tc, ok := pc["toolConfig"].(map[string]any); ok && tc != nil {
				if ab, ok := tc["antigravityBrowser"].(map[string]any); ok && ab != nil {
					if v, exists := ab["enableBrowserSubagentWebview"]; exists {
						if b, isBool := v.(bool); isBool && !b {
							delete(ab, "enableBrowserSubagentWebview")
							if len(ab) == 0 {
								delete(tc, "antigravityBrowser")
							}
							changed = true
						}
					}
				}
			}
		}
	}
	return changed
}

// patchServerBrowserWSFrame ensures Server Mode SendUserCascadeMessage WebSocket frames never
// accidentally disable built-in Electron WebView browser or omit senderWindowId when a live
// Electron WCV bridge is active (even if the client browser cached an older main.js bundle).
func (s *Server) patchServerBrowserWSFrame(payload []byte) []byte {
	if !bytes.Contains(payload, []byte("SendUserCascadeMessage")) {
		return payload
	}
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil || msg == nil {
		return payload
	}
	if strVal, _ := msg["type"].(string); strVal != "start" {
		return payload
	}
	proc, _ := msg["procedure"].(string)
	if !strings.HasSuffix(proc, "/SendUserCascadeMessage") {
		return payload
	}
	pl, ok := msg["payload"].(map[string]any)
	if !ok || !s.patchSendUserCascadePayload(pl) {
		return payload
	}
	patched, err := json.Marshal(msg)
	if err != nil {
		return payload
	}
	return patched
}

// patchServerBrowserHTTPBody applies the same built-in WebView browser guard to HTTP JSON
// SendUserCascadeMessage requests in Server Mode (Connect HTTP fallback when WebSocket is bypassed).
func (s *Server) patchServerBrowserHTTPBody(contentType string, body []byte) []byte {
	if !strings.Contains(strings.ToLower(contentType), "json") || len(body) == 0 {
		return body
	}
	var pl map[string]any
	if err := json.Unmarshal(body, &pl); err != nil || !s.patchSendUserCascadePayload(pl) {
		return body
	}
	patched, err := json.Marshal(pl)
	if err != nil {
		return body
	}
	return patched
}

// handleBrowserStatusAPI reports live Electron WebContentsView bridge status to authenticated Server Mode clients only.
func (s *Server) handleBrowserStatusAPI(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	electronCfg := s.cfg.ElectronBrowser
	s.mu.RUnlock()
	info, connected := s.resolveWCVBridge()
	var tabs any = []any{}
	var downloads any = []any{}
	if connected {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		code, raw, err := callWCVBridgeJSON(ctx, info, http.MethodGet, "/wcv/tabs", nil)
		cancel()
		if err == nil && code == http.StatusOK {
			var doc struct {
				HubWindowID string `json:"hubWindowId"`
				Tabs        any    `json:"tabs"`
				Downloads   any    `json:"downloads"`
			}
			if json.Unmarshal(raw, &doc) == nil {
				if strings.TrimSpace(doc.HubWindowID) != "" {
					s.updateWCVHubWindowID(doc.HubWindowID)
					info.HubWindowID = strings.TrimSpace(doc.HubWindowID)
				}
				if doc.Tabs != nil {
					tabs = doc.Tabs
				}
				if doc.Downloads != nil {
					downloads = doc.Downloads
				}
			}
		} else {
			connected = false
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":              true,
		"electronBrowser": electronCfg,
		"connected":       connected,
		"hubWindowId":     info.HubWindowID,
		"tabs":            tabs,
		"downloads":       downloads,
	})
}

// handleBrowserDownloadsAPI proxies authenticated Server Mode browser download actions
// (cancel and attachment download streaming) strictly to the loopback Electron WCV bridge.
func (s *Server) handleBrowserDownloadsAPI(w http.ResponseWriter, r *http.Request, normPath string) {
	info, ok := s.resolveWCVBridge()
	if !ok {
		http.Error(w, `{"error":"wcv_offline"}`, http.StatusServiceUnavailable)
		return
	}
	switch {
	case normPath == "/api/server/browser-downloads/cancel" && r.Method == http.MethodPost:
		var body struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
			http.Error(w, `{"error":"invalid_download_id"}`, http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		code, raw, err := callWCVBridgeJSON(ctx, info, http.MethodPost, "/wcv/downloads/cancel", map[string]any{"id": strings.TrimSpace(body.ID)})
		cancel()
		if err != nil {
			http.Error(w, `{"error":"wcv_error"}`, http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(raw)
	case normPath == "/api/server/browser-downloads/file" && r.Method == http.MethodGet:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" || len(id) > 80 {
			http.Error(w, `{"error":"invalid_download_id"}`, http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/wcv/downloads/file?id=%s", info.Port, url.QueryEscape(id)), nil)
		if err != nil {
			http.Error(w, `{"error":"bad_request"}`, http.StatusInternalServerError)
			return
		}
		req.Header.Set("X-Agy-Wcv-Token", info.Token)
		resp, err := (&http.Client{Transport: wcvLoopbackClient.Transport}).Do(req)
		if err != nil {
			http.Error(w, `{"error":"wcv_error"}`, http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			http.Error(w, `{"error":"download_not_found"}`, resp.StatusCode)
			return
		}
		ct := resp.Header.Get("Content-Type")
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
		if cd := resp.Header.Get("Content-Disposition"); cd != "" {
			w.Header().Set("Content-Disposition", cd)
		} else {
			w.Header().Set("Content-Disposition", `attachment; filename="download"`)
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 256<<20))
	default:
		http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
	}
}

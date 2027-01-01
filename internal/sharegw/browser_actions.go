package sharegw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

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

// handleBrowserScreenshotAPI captures a lossless full-resolution PNG directly from the active
// Electron WebContentsView tab for the Server Mode Screenshot button.
func (s *Server) handleBrowserScreenshotAPI(w http.ResponseWriter, r *http.Request) {
	info, ok := s.resolveWCVBridge()
	if !ok {
		http.Error(w, `{"error":"wcv_offline"}`, http.StatusServiceUnavailable)
		return
	}
	tabKey := strings.TrimSpace(r.URL.Query().Get("tabKey"))
	if tabKey == "" || len(tabKey) > 256 {
		http.Error(w, `{"error":"invalid_tab_key"}`, http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/wcv/frame?format=png&tabKey=%s", info.Port, url.QueryEscape(tabKey)), nil)
	if err != nil {
		http.Error(w, `{"error":"bad_request"}`, http.StatusInternalServerError)
		return
	}
	req.Header.Set("X-Agy-Wcv-Token", info.Token)
	resp, err := wcvLoopbackClient.Do(req)
	if err != nil {
		http.Error(w, `{"error":"wcv_error"}`, http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		w.WriteHeader(resp.StatusCode)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 12<<20))
}

// handleBrowserClearSiteDataAPI clears cookies and site storage for an explicit http/https origin
// on the active Server Mode Electron browser tab.
func (s *Server) handleBrowserClearSiteDataAPI(w http.ResponseWriter, r *http.Request) {
	info, ok := s.resolveWCVBridge()
	if !ok {
		http.Error(w, `{"error":"wcv_offline"}`, http.StatusServiceUnavailable)
		return
	}
	var body struct {
		TabKey string `json:"tabKey"`
		Origin string `json:"origin"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil || strings.TrimSpace(body.TabKey) == "" || !isAllowedBrowserNavURL(body.Origin) {
		http.Error(w, `{"error":"invalid_origin_or_tab"}`, http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	code, raw, err := callWCVBridgeJSON(ctx, info, http.MethodPost, "/wcv/clear-site-data", map[string]any{
		"tabKey": strings.TrimSpace(body.TabKey),
		"origin": strings.TrimSpace(body.Origin),
	})
	cancel()
	if err != nil {
		http.Error(w, `{"error":"wcv_error"}`, http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(raw)
}

// handleBrowserStopAgentAPI triggers user takeover by cleanly stopping the AI browser subagent
// for a conversation scope in the Electron Hub.
func (s *Server) handleBrowserStopAgentAPI(w http.ResponseWriter, r *http.Request) {
	info, ok := s.resolveWCVBridge()
	if !ok {
		http.Error(w, `{"error":"wcv_offline"}`, http.StatusServiceUnavailable)
		return
	}
	var body struct {
		ScopeID string `json:"scopeId"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body)
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	code, raw, err := callWCVBridgeJSON(ctx, info, http.MethodPost, "/wcv/stop-agent", map[string]any{"scopeId": strings.TrimSpace(body.ScopeID)})
	cancel()
	if err != nil {
		http.Error(w, `{"error":"wcv_error"}`, http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(raw)
}

func (s *Server) handleBrowserStreamCommand(cmd map[string]any, st *browserStreamState, writeJSONMsg func(any) error, pushTabs func(context.Context, bool)) {
	typ, _ := cmd["type"].(string)
	st.lastActMs.Store(time.Now().UnixMilli())
	info, ok := s.resolveWCVBridge()
	resolveTab := func() string {
		if k, _ := cmd["tabKey"].(string); strings.TrimSpace(k) != "" {
			return strings.TrimSpace(k)
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.activeTab
	}
	switch typ {
	case "pause":
		p, _ := cmd["paused"].(bool)
		st.mu.Lock()
		st.paused = p
		if !p {
			st.lastFrameSeq = 0
			st.lastFrameHash = 0
		}
		st.mu.Unlock()
	case "quality":
		qStr, _ := cmd["quality"].(string)
		nextQ := 68
		if qStr == "low" {
			nextQ = 45
		} else if qStr == "high" {
			nextQ = 85
		}
		st.mu.Lock()
		st.quality = nextQ
		st.lastFrameHash = 0
		st.lastFrameSeq = 0
		st.mu.Unlock()
	case "select":
		if k, _ := cmd["tabKey"].(string); strings.TrimSpace(k) != "" {
			st.mu.Lock()
			st.activeTab = strings.TrimSpace(k)
			st.lastFrameHash = 0
			st.lastFrameSeq = 0
			st.lastMetaSig = ""
			st.mu.Unlock()
		}
	case "resize":
		wNum, _ := cmd["width"].(float64)
		hNum, _ := cmd["height"].(float64)
		nw, nh := int(wNum), int(hNum)
		if nw >= 240 && nw <= 2560 && nh >= 240 && nh <= 1600 {
			st.mu.Lock()
			st.viewW, st.viewH = nw, nh
			tab := st.activeTab
			st.lastFrameHash = 0
			st.lastFrameSeq = 0
			st.mu.Unlock()
			if ok && tab != "" {
				cCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_, _, _ = callWCVBridgeJSON(cCtx, info, http.MethodPost, "/wcv/control", map[string]any{"tabKey": tab, "action": "resize", "width": nw, "height": nh})
				cancel()
			}
		}
	case "open":
		if !ok {
			_ = writeJSONMsg(map[string]any{"type": "error", "error": "Electron browser host is not running on the server"})
			return
		}
		rawURL, _ := cmd["url"].(string)
		if strings.TrimSpace(rawURL) == "" {
			rawURL = "https://www.google.com"
		}
		if !isAllowedBrowserNavURL(rawURL) {
			_ = writeJSONMsg(map[string]any{"type": "error", "error": "Only http:// and https:// URLs are allowed"})
			return
		}
		st.mu.Lock()
		nw, nh := st.viewW, st.viewH
		st.mu.Unlock()
		cCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		code, raw, err := callWCVBridgeJSON(cCtx, info, http.MethodPost, "/wcv/open", map[string]any{"url": rawURL, "width": nw, "height": nh})
		cancel()
		if err == nil && code == http.StatusOK {
			var res struct {
				TabKey string `json:"tabKey"`
			}
			if json.Unmarshal(raw, &res) == nil && res.TabKey != "" {
				st.mu.Lock()
				st.activeTab = res.TabKey
				st.lastFrameHash = 0
				st.lastFrameSeq = 0
				st.lastMetaSig = ""
				st.mu.Unlock()
			}
		}
		tCtx, tCancel := context.WithTimeout(context.Background(), 2*time.Second)
		pushTabs(tCtx, true)
		tCancel()
	case "close":
		if !ok {
			return
		}
		if k, _ := cmd["tabKey"].(string); strings.TrimSpace(k) != "" {
			cCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _, _ = callWCVBridgeJSON(cCtx, info, http.MethodPost, "/wcv/close", map[string]any{"tabKey": strings.TrimSpace(k)})
			cancel()
			tCtx, tCancel := context.WithTimeout(context.Background(), 2*time.Second)
			pushTabs(tCtx, true)
			tCancel()
		}
	case "navigate":
		if !ok {
			return
		}
		rawURL, _ := cmd["url"].(string)
		if !isAllowedBrowserNavURL(rawURL) {
			_ = writeJSONMsg(map[string]any{"type": "error", "error": "Only http:// and https:// URLs are allowed"})
			return
		}
		if tab := resolveTab(); tab != "" {
			cCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			_, _, _ = callWCVBridgeJSON(cCtx, info, http.MethodPost, "/wcv/navigate", map[string]any{"tabKey": tab, "url": rawURL})
			cancel()
		}
	case "control":
		if !ok {
			return
		}
		act, _ := cmd["action"].(string)
		if tab := resolveTab(); tab != "" && act != "" {
			cCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _, _ = callWCVBridgeJSON(cCtx, info, http.MethodPost, "/wcv/control", map[string]any{"tabKey": tab, "action": act})
			cancel()
		}
	case "input":
		if !ok {
			return
		}
		ev, _ := cmd["event"].(map[string]any)
		if tab := resolveTab(); tab != "" && ev != nil {
			cCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _, _ = callWCVBridgeJSON(cCtx, info, http.MethodPost, "/wcv/input", map[string]any{"tabKey": tab, "event": ev})
			cancel()
		}
	case "inspect":
		if !ok {
			return
		}
		if tab := resolveTab(); tab != "" {
			mode, _ := cmd["mode"].(string)
			if mode != "pick" {
				mode = "hover"
			}
			xNum, _ := cmd["x"].(float64)
			yNum, _ := cmd["y"].(float64)
			vwNum, _ := cmd["viewW"].(float64)
			vhNum, _ := cmd["viewH"].(float64)
			cCtx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
			code, raw, err := callWCVBridgeJSON(cCtx, info, http.MethodPost, "/wcv/inspect", map[string]any{
				"tabKey": tab, "mode": mode, "x": xNum, "y": yNum, "viewW": vwNum, "viewH": vhNum,
			})
			cancel()
			if err == nil && code == http.StatusOK {
				var res struct {
					Element    any    `json:"element"`
					PngDataUrl string `json:"pngDataUrl"`
				}
				if json.Unmarshal(raw, &res) == nil {
					_ = writeJSONMsg(map[string]any{
						"type":       "inspect_result",
						"mode":       mode,
						"element":    res.Element,
						"pngDataUrl": res.PngDataUrl,
					})
				}
			}
		}
	}
}

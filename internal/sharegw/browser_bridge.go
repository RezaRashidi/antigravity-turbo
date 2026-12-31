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
	s.wcvBridge = info
	s.mu.Unlock()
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

// handleBrowserStatusAPI reports live Electron WebContentsView bridge status to authenticated Server Mode clients only.
func (s *Server) handleBrowserStatusAPI(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	electronCfg := s.cfg.ElectronBrowser
	s.mu.RUnlock()
	info, connected := s.resolveWCVBridge()
	var tabs any = []any{}
	if connected {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		code, raw, err := callWCVBridgeJSON(ctx, info, http.MethodGet, "/wcv/tabs", nil)
		cancel()
		if err == nil && code == http.StatusOK {
			var doc struct {
				Tabs any `json:"tabs"`
			}
			if json.Unmarshal(raw, &doc) == nil && doc.Tabs != nil {
				tabs = doc.Tabs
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
	})
}

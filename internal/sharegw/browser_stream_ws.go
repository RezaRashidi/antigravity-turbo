package sharegw

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type browserStreamState struct {
	mu             sync.Mutex
	activeTab      string
	quality        int
	viewW          int
	viewH          int
	paused         bool
	lastFrameHash  uint64
	lastTabsSig    string
	lastMetaSig    string
	lastDLSig      string
	knownAgentTabs map[string]bool
	lastActMs      atomic.Int64
}

func (s *Server) serveServerBrowserStreamWS(w http.ResponseWriter, r *http.Request, sid string, cfg Config) {
	if !IsSameOriginGatewayRequest(r, cfg) {
		http.Error(w, "forbidden ws origin", http.StatusForbidden)
		return
	}
	if !s.canAcceptServerWS(sid, maxServerWSPerSession, maxServerWSConns) {
		http.Error(w, "too many active websocket connections", http.StatusTooManyRequests)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer func() {
		s.unregisterLiveWS(conn)
		_ = conn.Close()
	}()
	ip := ResolveClientIP(r, cfg.TrustProxy)
	ua := summarizeUserAgent(r.Header.Get("User-Agent"))
	uaHash := hashUserAgent(r.Header.Get("User-Agent"))
	s.registerLiveWS(conn, nil, sid, ip, ua, true)

	conn.SetReadLimit(maxBrowserCmdBytes)
	_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(wsPongWait))
	})

	done := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(done) }) }
	defer stop()

	var writeMu sync.Mutex
	writeJSONMsg := func(v any) error {
		raw, mErr := json.Marshal(v)
		if mErr != nil {
			return mErr
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
		return conn.WriteMessage(websocket.TextMessage, raw)
	}
	writeBinaryFrame := func(width, height int, jpeg []byte) error {
		buf := make([]byte, 8+len(jpeg))
		binary.BigEndian.PutUint32(buf[0:4], uint32(maxInt(0, width)))
		binary.BigEndian.PutUint32(buf[4:8], uint32(maxInt(0, height)))
		copy(buf[8:], jpeg)
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
		return conn.WriteMessage(websocket.BinaryMessage, buf)
	}

	st := &browserStreamState{quality: 68, viewW: 1280, viewH: 800}
	st.lastActMs.Store(time.Now().UnixMilli())

	pushTabs := func(ctx context.Context, force bool) {
		info, ok := s.resolveWCVBridge()
		if !ok {
			st.mu.Lock()
			send := force || st.lastTabsSig != "offline"
			st.lastTabsSig = "offline"
			st.mu.Unlock()
			if send {
				_ = writeJSONMsg(map[string]any{"type": "status", "connected": false, "tabs": []any{}})
			}
			return
		}
		code, raw, err := callWCVBridgeJSON(ctx, info, http.MethodGet, "/wcv/tabs", nil)
		if err != nil || code != http.StatusOK {
			st.mu.Lock()
			send := force || st.lastTabsSig != "offline"
			st.lastTabsSig = "offline"
			st.mu.Unlock()
			if send {
				_ = writeJSONMsg(map[string]any{"type": "status", "connected": false, "tabs": []any{}})
			}
			return
		}
		var doc struct {
			HubWindowID string           `json:"hubWindowId"`
			Tabs        []map[string]any `json:"tabs"`
			Downloads   []map[string]any `json:"downloads"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			return
		}
		if strings.TrimSpace(doc.HubWindowID) != "" {
			s.updateWCVHubWindowID(doc.HubWindowID)
		}
		st.mu.Lock()
		if st.knownAgentTabs == nil {
			st.knownAgentTabs = map[string]bool{}
		}
		curTab := st.activeTab
		foundCur := false
		newestAgentTab := ""
		activeKeys := make(map[string]bool, len(doc.Tabs))
		for _, t := range doc.Tabs {
			k, _ := t["tabKey"].(string)
			if k == "" {
				continue
			}
			activeKeys[k] = true
			if k == curTab {
				foundCur = true
			}
			if owned, _ := t["agentOwned"].(bool); owned {
				if !st.knownAgentTabs[k] {
					st.knownAgentTabs[k] = true
					newestAgentTab = k
				}
			}
		}
		for k := range st.knownAgentTabs {
			if !activeKeys[k] {
				delete(st.knownAgentTabs, k)
			}
		}
		if newestAgentTab != "" && newestAgentTab != curTab {
			curTab = newestAgentTab
			st.activeTab = curTab
			st.lastFrameHash = 0
			st.lastMetaSig = ""
		} else if !foundCur {
			if len(doc.Tabs) > 0 {
				curTab, _ = doc.Tabs[0]["tabKey"].(string)
			} else {
				curTab = ""
			}
			st.activeTab = curTab
			st.lastFrameHash = 0
		}
		sig := curTab + "|" + string(raw)
		changed := force || sig != st.lastTabsSig
		st.lastTabsSig = sig
		dlRaw, _ := json.Marshal(doc.Downloads)
		dlSig := string(dlRaw)
		dlChanged := force || dlSig != st.lastDLSig
		st.lastDLSig = dlSig
		st.mu.Unlock()
		if changed {
			_ = writeJSONMsg(map[string]any{"type": "tabs", "connected": true, "activeTab": curTab, "tabs": doc.Tabs})
		}
		if dlChanged && len(doc.Downloads) > 0 {
			_ = writeJSONMsg(map[string]any{"type": "downloads", "downloads": doc.Downloads})
		}
	}

	go func() {
		pingTick := time.NewTicker(wsPingPeriod)
		defer pingTick.Stop()
		tabsTick := time.NewTicker(750 * time.Millisecond)
		defer tabsTick.Stop()

		ctxInit, cancelInit := context.WithTimeout(context.Background(), 2*time.Second)
		pushTabs(ctxInit, true)
		cancelInit()

		for {
			st.mu.Lock()
			tab, q, wReq, hReq, isPaused := st.activeTab, st.quality, st.viewW, st.viewH, st.paused
			st.mu.Unlock()

			interval := 450 * time.Millisecond
			if !isPaused && tab != "" {
				if time.Since(time.UnixMilli(st.lastActMs.Load())) < 4*time.Second {
					interval = 85 * time.Millisecond
				} else {
					interval = 280 * time.Millisecond
				}
			}
			timer := time.NewTimer(interval)
			select {
			case <-done:
				timer.Stop()
				return
			case <-pingTick.C:
				timer.Stop()
				writeMu.Lock()
				pErr := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsWriteWait))
				writeMu.Unlock()
				if pErr != nil {
					stop()
					return
				}
			case <-tabsTick.C:
				timer.Stop()
				if !s.isServerSessionStillValid(sid, ip, uaHash) {
					stop()
					return
				}
				tCtx, tCancel := context.WithTimeout(context.Background(), 2*time.Second)
				pushTabs(tCtx, false)
				tCancel()
			case <-timer.C:
				if isPaused || tab == "" {
					continue
				}
				info, ok := s.resolveWCVBridge()
				if !ok {
					continue
				}
				fCtx, fCancel := context.WithTimeout(context.Background(), 2*time.Second)
				fr, code, fErr := fetchWCVBridgeFrame(fCtx, info, tab, q, wReq, hReq)
				fCancel()
				if fErr != nil || code != http.StatusOK || len(fr.JPEG) == 0 {
					continue
				}
				if fr.Loading {
					st.lastActMs.Store(time.Now().UnixMilli())
				}
				metaSig := fmt.Sprintf("%s|%s|%v|%v|%v", fr.URL, fr.Title, fr.Loading, fr.CanGoBack, fr.CanGoForward)
				st.mu.Lock()
				metaChanged := metaSig != st.lastMetaSig
				if metaChanged {
					st.lastMetaSig = metaSig
				}
				st.mu.Unlock()
				if metaChanged {
					_ = writeJSONMsg(map[string]any{
						"type": "meta", "tabKey": tab, "url": fr.URL, "title": fr.Title,
						"loading": fr.Loading, "canGoBack": fr.CanGoBack, "canGoForward": fr.CanGoForward,
					})
				}
				h64 := fnv.New64a()
				_, _ = h64.Write(fr.JPEG)
				sum := h64.Sum64()
				st.mu.Lock()
				same := sum == st.lastFrameHash
				if !same {
					st.lastFrameHash = sum
				}
				st.mu.Unlock()
				if !same {
					if wErr := writeBinaryFrame(fr.Width, fr.Height, fr.JPEG); wErr != nil {
						stop()
						return
					}
				}
			}
		}
	}()

	for {
		_, payload, rErr := conn.ReadMessage()
		if rErr != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
		if !s.isServerSessionStillValid(sid, ip, uaHash) {
			return
		}
		var cmd map[string]any
		if json.Unmarshal(payload, &cmd) != nil || cmd == nil {
			continue
		}
		s.handleBrowserStreamCommand(cmd, st, writeJSONMsg, pushTabs)
	}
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
		st.mu.Unlock()
	case "select":
		if k, _ := cmd["tabKey"].(string); strings.TrimSpace(k) != "" {
			st.mu.Lock()
			st.activeTab = strings.TrimSpace(k)
			st.lastFrameHash = 0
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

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
	streamedTab    string
	quality        int
	viewW          int
	viewH          int
	paused         bool
	lastFrameHash  uint64
	lastFrameSeq   int64
	lastTabsSig    string
	lastMetaSig    string
	lastDLSig      string
	knownAgentTabs map[string]bool
	lastActMs      atomic.Int64
}

func (s *Server) setWCVStreamState(tabKey string, active bool, quality int) {
	if tabKey == "" {
		return
	}
	info, ok := s.resolveWCVBridge()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	_, _, _ = callWCVBridgeJSON(ctx, info, http.MethodPost, "/wcv/stream-state", map[string]any{
		"tabKey": tabKey, "active": active, "quality": quality,
	})
	cancel()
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
	defer func() {
		st.mu.Lock()
		prev := st.streamedTab
		st.streamedTab = ""
		st.mu.Unlock()
		if prev != "" {
			s.setWCVStreamState(prev, false, 0)
		}
	}()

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
			tab, q, wReq, hReq, isPaused, sinceSeq, prevStreamed := st.activeTab, st.quality, st.viewW, st.viewH, st.paused, st.lastFrameSeq, st.streamedTab
			wantStream := ""
			if !isPaused && tab != "" {
				wantStream = tab
			}
			if wantStream != prevStreamed {
				st.streamedTab = wantStream
			}
			st.mu.Unlock()
			if wantStream != prevStreamed {
				if prevStreamed != "" {
					s.setWCVStreamState(prevStreamed, false, 0)
				}
				if wantStream != "" {
					s.setWCVStreamState(wantStream, true, q)
				}
			}

			interval := 450 * time.Millisecond
			if !isPaused && tab != "" {
				if time.Since(time.UnixMilli(st.lastActMs.Load())) < 4*time.Second {
					interval = 90 * time.Millisecond
				} else {
					interval = 260 * time.Millisecond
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
				fr, code, fErr := fetchWCVBridgeFrame(fCtx, info, tab, q, wReq, hReq, sinceSeq)
				fCancel()
				if fErr != nil {
					continue
				}
				if fr.URL != "" {
					if fr.Loading {
						st.lastActMs.Store(time.Now().UnixMilli())
					}
					metaSig := fmt.Sprintf("%s|%s|%v|%v|%v|%s", fr.URL, fr.Title, fr.Loading, fr.CanGoBack, fr.CanGoForward, fr.SecurityLevel)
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
							"securityLevel": fr.SecurityLevel,
						})
					}
				}
				if code != http.StatusOK || len(fr.JPEG) == 0 {
					continue
				}
				h64 := fnv.New64a()
				_, _ = h64.Write(fr.JPEG)
				sum := h64.Sum64()
				st.mu.Lock()
				if fr.Seq > st.lastFrameSeq {
					st.lastFrameSeq = fr.Seq
				}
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

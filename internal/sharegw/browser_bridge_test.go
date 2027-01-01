package sharegw

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestParseRegisterWCVAndAllowedBrowserNavURL(t *testing.T) {
	if _, err := ParseRegisterWCV(strings.NewReader(`{"port":80,"token":"0123456789abcdef0123456789abcdef"}`)); err == nil {
		t.Fatal("expected port < 1024 rejected")
	}
	if _, err := ParseRegisterWCV(strings.NewReader(`{"port":45000,"token":"too-short"}`)); err == nil {
		t.Fatal("expected short token rejected")
	}
	info, err := ParseRegisterWCV(strings.NewReader(`{"port":45111,"token":"0123456789abcdef0123456789abcdef","pid":12345}`))
	if err != nil || info.Port != 45111 || info.PID != 12345 {
		t.Fatalf("unexpected ParseRegisterWCV result: %+v err=%v", info, err)
	}

	for _, bad := range []string{"", "file:///etc/passwd", "chrome://settings", "javascript:alert(1)", "data:text/html,hi", "ftp://example.org/a", "http://"} {
		if isAllowedBrowserNavURL(bad) {
			t.Fatalf("expected %q blocked by isAllowedBrowserNavURL", bad)
		}
	}
	for _, good := range []string{"https://example.org/path", "http://127.0.0.1:8080/app", "about:blank"} {
		if !isAllowedBrowserNavURL(good) {
			t.Fatalf("expected %q allowed by isAllowedBrowserNavURL", good)
		}
	}
}

func TestServerBrowserEndpointsGuestIsolationAndWSSStream(t *testing.T) {
	isolateShareTestEnv(t)

	const bridgeToken = "abcdef0123456789abcdef0123456789"
	fakeJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xff, 0xd9}

	var mu sync.Mutex
	navURLs := make([]string, 0)
	inputEvents := make([]string, 0)
	regConvos := make([]string, 0)
	curURL := "https://example.org/initial"

	mockWCV := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Agy-Wcv-Token") != bridgeToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/wcv/tabs":
			mu.Lock()
			u := curURL
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":          true,
				"hubWindowId": "hub-win-auto-77",
				"tabs": []map[string]any{
					{"tabKey": "tab-1", "url": u, "title": "Example Page", "loading": false, "canGoBack": false, "canGoForward": false, "width": 800, "height": 600},
				},
			})
		case "/wcv/register-convo":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			regConvos = append(regConvos, body["cascadeId"])
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"registered":true,"hubWindowId":"hub-win-auto-77"}`)
		case "/wcv/inspect":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"element": map[string]any{
					"tag":      "button",
					"id":       "cta",
					"selector": "button#cta",
					"name":     "Continue",
					"box":      map[string]any{"x": 10, "y": 20, "w": 120, "h": 36},
					"norm":     map[string]any{"x": 0.1, "y": 0.2, "w": 0.15, "h": 0.06},
					"url":      "https://example.org/docs",
				},
				"pngDataUrl": "data:image/png;base64,iVBORw0KGgo=",
			})
		case "/wcv/downloads/cancel":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"cancelled":true}`)
		case "/wcv/downloads/file":
			if r.URL.Query().Get("id") != "dl-1" {
				http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Disposition", `attachment; filename="hello.txt"`)
			_, _ = io.WriteString(w, "downloaded-content")
		case "/wcv/clear-site-data":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true}`)
		case "/wcv/stop-agent":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"stopped":true}`)
		case "/wcv/frame":
			mu.Lock()
			u := curURL
			mu.Unlock()
			if r.URL.Query().Get("format") == "png" {
				w.Header().Set("Content-Type", "image/png")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("X-Wcv-Width", "800")
			w.Header().Set("X-Wcv-Height", "600")
			w.Header().Set("X-Wcv-Url", url.QueryEscape(u))
			w.Header().Set("X-Wcv-Title", url.QueryEscape("Example Page"))
			w.Header().Set("X-Wcv-Loading", "0")
			w.Header().Set("X-Wcv-Security", "secure")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fakeJPEG)
		case "/wcv/navigate":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			navURLs = append(navURLs, body["url"])
			curURL = body["url"]
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true}`)
		case "/wcv/input":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if ev, ok := body["event"].(map[string]any); ok {
				mu.Lock()
				inputEvents = append(inputEvents, strVal(ev["kind"]))
				mu.Unlock()
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer mockWCV.Close()

	mockU, _ := url.Parse(mockWCV.URL)
	mockPort, _ := strconv.Atoi(mockU.Port())

	srv := NewServer(DefaultConfig())
	srv.cfg.AllowShare = true
	en := true
	eb := true
	pw := "BrowserAdminPass!99"
	if _, _, err := srv.UpdateServerConfig(ServerUpdateInput{
		Enabled:         &en,
		ElectronBrowser: &eb,
		Password:        &pw,
	}); err != nil {
		t.Fatalf("UpdateServerConfig: %v", err)
	}
	srv.RegisterWCV(WCVBridgeInfo{Port: mockPort, Token: bridgeToken, PID: os.Getpid()})

	// 1. Fail-closed Guest isolation: Guests on chat or full share ports MUST NEVER access browser bridge routes.
	srv.PutShare(ShareEntry{Token: "guest-tok-chat", CascadeID: "11111111-2222-3333-4444-555555555555", Scope: "chat"})
	srv.PutShare(ShareEntry{Token: "guest-tok-full", Scope: "full"})
	for _, mode := range []string{"chat", "full"} {
		tok := "guest-tok-" + mode
		guestGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			srv.serveGatewayHTTP(w, r, mode)
		}))
		for _, ep := range []string{"/_suite/browser-status", "/_suite/browser-stream-ws", "/api/server/browser-status", "/api/server/browser-stream-ws", "/api/server/browser-downloads/file?id=dl-1", "/api/server/browser-screenshot?tabKey=tab-1", "/api/server/browser-clear-site-data", "/api/server/browser-stop-agent", "/_suite/browser_panel.js"} {
			req, _ := http.NewRequest(http.MethodGet, guestGW.URL+ep, nil)
			req.AddCookie(&http.Cookie{Name: "agy_share_token", Value: tok})
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				guestGW.Close()
				t.Fatalf("guest %s %s request failed: %v", mode, ep, err)
			}
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK || res.StatusCode == http.StatusSwitchingProtocols {
				guestGW.Close()
				t.Fatalf("SECURITY: guest %s share accessed Server-Mode-only %s (status %d)", mode, ep, res.StatusCode)
			}
		}
		guestGW.Close()
	}

	// 2. Server Mode authenticated admin accesses /_suite/browser-status, /_suite/browser_panel.js, and /_suite/browser-stream-ws.
	srvGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.serveGatewayHTTP(w, r, "server")
	}))
	defer srvGW.Close()

	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar}
	form := url.Values{"username": {"admin"}, "password": {pw}}.Encode()
	loginReq, _ := http.NewRequest(http.MethodPost, srvGW.URL+"/_auth/login", strings.NewReader(form))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginReq.Header.Set("User-Agent", "SrvBrowserTest/1.0")
	loginRes, err := cli.Do(loginReq)
	if err != nil {
		t.Fatalf("server login failed: %v", err)
	}
	_ = loginRes.Body.Close()

	stRes, err := cli.Get(srvGW.URL + "/api/server/browser-status")
	if err != nil {
		t.Fatalf("GET /api/server/browser-status: %v", err)
	}
	stBody, _ := io.ReadAll(stRes.Body)
	_ = stRes.Body.Close()
	if stRes.StatusCode != http.StatusOK || !strings.Contains(string(stBody), `"connected":true`) || !strings.Contains(string(stBody), `"electronBrowser":true`) || !strings.Contains(string(stBody), `"hubWindowId":"hub-win-auto-77"`) {
		t.Fatalf("unexpected browser-status (expected auto-healed hubWindowId): code=%d body=%s", stRes.StatusCode, string(stBody))
	}

	// Verify SendUserCascadeMessage auto-registers cascadeId on /wcv/register-convo and injects auto-healed hubWindowId.
	wsSend := `{"streamId":"s9","type":"start","procedure":"/exa.language_server_pb.LanguageServerService/SendUserCascadeMessage","payload":{"cascadeId":"convo-auto-88"}}`
	patchedSend := srv.patchServerBrowserWSFrame([]byte(wsSend))
	if !strings.Contains(string(patchedSend), `"senderWindowId":"hub-win-auto-77"`) {
		t.Fatalf("expected auto-healed senderWindowId in patched WS frame, got %s", string(patchedSend))
	}
	mu.Lock()
	gotReg := append([]string(nil), regConvos...)
	mu.Unlock()
	if len(gotReg) == 0 || gotReg[0] != "convo-auto-88" {
		t.Fatalf("expected /wcv/register-convo called with convo-auto-88, got %v", gotReg)
	}

	jsRes, err := cli.Get(srvGW.URL + "/_suite/browser_panel.js")
	if err != nil {
		t.Fatalf("GET /_suite/browser_panel.js: %v", err)
	}
	jsBody, _ := io.ReadAll(jsRes.Body)
	_ = jsRes.Body.Close()
	if jsRes.StatusCode != http.StatusOK || !strings.Contains(string(jsBody), "/api/server/browser-stream-ws") {
		t.Fatalf("unexpected browser_panel.js response: code=%d len=%d", jsRes.StatusCode, len(jsBody))
	}

	// Verify Server Mode Downloads proxy (file attachment + nosniff + cancel).
	dlRes, err := cli.Get(srvGW.URL + "/api/server/browser-downloads/file?id=dl-1")
	if err != nil {
		t.Fatalf("GET /api/server/browser-downloads/file: %v", err)
	}
	dlBody, _ := io.ReadAll(dlRes.Body)
	_ = dlRes.Body.Close()
	if dlRes.StatusCode != http.StatusOK || string(dlBody) != "downloaded-content" || !strings.Contains(dlRes.Header.Get("Content-Disposition"), "attachment") || dlRes.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected download response: code=%d body=%q hdr=%v", dlRes.StatusCode, string(dlBody), dlRes.Header)
	}

	// Verify Server Mode lossless PNG screenshot, clear-site-data (rejects file://), and stop-agent takeover endpoints.
	ssRes, err := cli.Get(srvGW.URL + "/api/server/browser-screenshot?tabKey=tab-1")
	if err != nil {
		t.Fatalf("GET /api/server/browser-screenshot: %v", err)
	}
	ssBody, _ := io.ReadAll(ssRes.Body)
	_ = ssRes.Body.Close()
	if ssRes.StatusCode != http.StatusOK || ssRes.Header.Get("Content-Type") != "image/png" || len(ssBody) < 4 || ssBody[0] != 0x89 {
		t.Fatalf("unexpected screenshot response: code=%d ct=%s len=%d", ssRes.StatusCode, ssRes.Header.Get("Content-Type"), len(ssBody))
	}
	badClearReq, _ := http.NewRequest(http.MethodPost, srvGW.URL+"/api/server/browser-clear-site-data", strings.NewReader(`{"tabKey":"tab-1","origin":"file:///etc/passwd"}`))
	badClearReq.Header.Set("Origin", srvGW.URL)
	badClearRes, _ := cli.Do(badClearReq)
	if badClearRes == nil || badClearRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed origin in clear-site-data, got %v", badClearRes)
	}
	_ = badClearRes.Body.Close()
	stopReq, _ := http.NewRequest(http.MethodPost, srvGW.URL+"/api/server/browser-stop-agent", strings.NewReader(`{"scopeId":"convo-1"}`))
	stopReq.Header.Set("Origin", srvGW.URL)
	stopRes, err := cli.Do(stopReq)
	if err != nil || stopRes.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/server/browser-stop-agent failed: err=%v res=%v", err, stopRes)
	}
	_ = stopRes.Body.Close()

	// Valid clear-site-data, downloads cancel, invalid download IDs, and 404 path.
	okClearReq, _ := http.NewRequest(http.MethodPost, srvGW.URL+"/api/server/browser-clear-site-data", strings.NewReader(`{"tabKey":"tab-1","origin":"https://example.org"}`))
	okClearReq.Header.Set("Origin", srvGW.URL)
	if res, err := cli.Do(okClearReq); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid clear-site-data: err=%v res=%v", err, res)
	} else {
		_ = res.Body.Close()
	}
	cancelDLReq, _ := http.NewRequest(http.MethodPost, srvGW.URL+"/api/server/browser-downloads/cancel", strings.NewReader(`{"id":"dl-1"}`))
	cancelDLReq.Header.Set("Origin", srvGW.URL)
	if res, err := cli.Do(cancelDLReq); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on browser-downloads/cancel: err=%v res=%v", err, res)
	} else {
		_ = res.Body.Close()
	}
	for _, badEP := range []string{"/api/server/browser-downloads/file", "/api/server/browser-downloads/file?id=missing", "/api/server/browser-downloads/unknown", "/api/server/browser-screenshot"} {
		if res, err := cli.Get(srvGW.URL + badEP); err != nil || res.StatusCode < 400 {
			t.Fatalf("expected 4xx for %s, got err=%v res=%v", badEP, err, res)
		} else {
			_ = res.Body.Close()
		}
	}
	badCancelReq, _ := http.NewRequest(http.MethodPost, srvGW.URL+"/api/server/browser-downloads/cancel", strings.NewReader(`{"id":""}`))
	badCancelReq.Header.Set("Origin", srvGW.URL)
	if res, err := cli.Do(badCancelReq); err != nil || res.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty download cancel id: err=%v res=%v", err, res)
	} else {
		_ = res.Body.Close()
	}

	// 3. End-to-end authenticated WSS stream on /api/server/browser-stream-ws: tabs + binary JPEG frame + command guard + mouse input.
	gwU, _ := url.Parse(srvGW.URL)
	var cookieHeader string
	for _, ck := range jar.Cookies(gwU) {
		cookieHeader = ck.Name + "=" + ck.Value
	}
	wsURL := "ws://" + gwU.Host + "/api/server/browser-stream-ws"
	hdr := http.Header{
		"Origin":     {srvGW.URL},
		"Cookie":     {cookieHeader},
		"User-Agent": {"SrvBrowserTest/1.0"},
	}
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("WS dial failed: %v", err)
	}
	defer wsConn.Close()

	_ = wsConn.SetReadDeadline(time.Now().Add(4 * time.Second))
	gotTabs := false
	gotFrame := false
	for i := 0; i < 8 && (!gotTabs || !gotFrame); i++ {
		mt, payload, rErr := wsConn.ReadMessage()
		if rErr != nil {
			t.Fatalf("WS read #%d failed: %v", i, rErr)
		}
		if mt == websocket.TextMessage {
			if strings.Contains(string(payload), `"type":"tabs"`) && strings.Contains(string(payload), `"tab-1"`) {
				gotTabs = true
			}
		} else if mt == websocket.BinaryMessage && len(payload) > 8 {
			wPx := binary.BigEndian.Uint32(payload[0:4])
			hPx := binary.BigEndian.Uint32(payload[4:8])
			if wPx == 800 && hPx == 600 && payload[8] == 0xff && payload[9] == 0xd8 {
				gotFrame = true
			}
		}
	}
	if !gotTabs || !gotFrame {
		t.Fatalf("expected both tabs JSON and binary JPEG frame, gotTabs=%v gotFrame=%v", gotTabs, gotFrame)
	}

	// Send blocked scheme (must reject) + valid URL + mouse input + element picker inspect + stream commands.
	_ = wsConn.WriteJSON(map[string]any{"type": "quality", "quality": "low"})
	_ = wsConn.WriteJSON(map[string]any{"type": "quality", "quality": "high"})
	_ = wsConn.WriteJSON(map[string]any{"type": "resize", "width": 1024, "height": 768})
	_ = wsConn.WriteJSON(map[string]any{"type": "select", "tabKey": "tab-1"})
	_ = wsConn.WriteJSON(map[string]any{"type": "control", "action": "reload"})
	_ = wsConn.WriteJSON(map[string]any{"type": "open", "url": "https://example.org/new"})
	_ = wsConn.WriteJSON(map[string]any{"type": "close", "tabKey": "tab-2"})
	_ = wsConn.WriteJSON(map[string]any{"type": "pause", "paused": true})
	_ = wsConn.WriteJSON(map[string]any{"type": "pause", "paused": false})
	_ = wsConn.WriteJSON(map[string]any{"type": "navigate", "url": "file:///etc/passwd"})
	_ = wsConn.WriteJSON(map[string]any{"type": "navigate", "url": "https://example.org/docs"})
	_ = wsConn.WriteJSON(map[string]any{"type": "input", "event": map[string]any{"kind": "mouseDown", "x": 50, "y": 60, "button": "left"}})
	_ = wsConn.WriteJSON(map[string]any{"type": "inspect", "mode": "pick", "x": 40, "y": 50, "viewW": 800, "viewH": 600})

	gotErrMsg := false
	gotInspectMsg := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (!gotErrMsg || !gotInspectMsg) {
		_ = wsConn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		mt, payload, rErr := wsConn.ReadMessage()
		if rErr != nil {
			break
		}
		if mt == websocket.TextMessage {
			if strings.Contains(string(payload), `"type":"error"`) {
				gotErrMsg = true
			}
			if strings.Contains(string(payload), `"type":"inspect_result"`) && strings.Contains(string(payload), `"button#cta"`) {
				gotInspectMsg = true
			}
		}
	}
	if !gotErrMsg {
		t.Fatal("expected error JSON message when navigating to disallowed file:// scheme")
	}
	if !gotInspectMsg {
		t.Fatal("expected inspect_result JSON message from /wcv/inspect")
	}

	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for _, u := range navURLs {
		if strings.HasPrefix(u, "file://") {
			t.Fatalf("SECURITY: file:// URL leaked to WCV bridge: %v", navURLs)
		}
	}
	if len(navURLs) == 0 || navURLs[len(navURLs)-1] != "https://example.org/docs" {
		t.Fatalf("expected https://example.org/docs forwarded to WCV bridge, got %v", navURLs)
	}
	if len(inputEvents) == 0 || inputEvents[0] != "mouseDown" {
		t.Fatalf("expected mouseDown input forwarded to WCV bridge, got %v", inputEvents)
	}
}

func TestPatchServerBrowserWSFrameAndHTTPBody(t *testing.T) {
	srv := NewServer(DefaultConfig())
	rawWS := `{"streamId":"s1","type":"start","procedure":"/exa.language_server_pb.LanguageServerService/SendUserCascadeMessage","payload":{"cascadeId":"c1","cascadeConfig":{"plannerConfig":{"toolConfig":{"antigravityBrowser":{"enableBrowserSubagentWebview":false}}}}}}`

	// When WCV bridge is offline, payload must remain untouched.
	if got := string(srv.patchServerBrowserWSFrame([]byte(rawWS))); got != rawWS {
		t.Fatalf("expected untouched frame when WCV bridge offline, got %s", got)
	}

	// Register live Electron WCV bridge with hubWindowId.
	srv.RegisterWCV(WCVBridgeInfo{Port: 45123, Token: "0123456789abcdef0123456789abcdef", PID: os.Getpid(), HubWindowID: "win-hub-42"})
	patchedWS := srv.patchServerBrowserWSFrame([]byte(rawWS))
	var out map[string]any
	if err := json.Unmarshal(patchedWS, &out); err != nil {
		t.Fatalf("invalid patched WS JSON: %v", err)
	}
	pl, _ := out["payload"].(map[string]any)
	if pl["senderWindowId"] != "win-hub-42" {
		t.Fatalf("expected senderWindowId=win-hub-42 injected, got %v", pl)
	}
	tc := pl["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)["toolConfig"].(map[string]any)
	if _, stillHas := tc["antigravityBrowser"]; stillHas {
		t.Fatalf("expected enableBrowserSubagentWebview=false stripped from toolConfig, got %v", tc)
	}

	// HTTP JSON Connect fallback receives the same rewrite.
	rawHTTP := `{"cascadeId":"c1","cascadeConfig":{"plannerConfig":{"toolConfig":{"antigravityBrowser":{"enableBrowserSubagentWebview":false}}}}}`
	patchedHTTP := srv.patchServerBrowserHTTPBody("application/json", []byte(rawHTTP))
	var httpOut map[string]any
	if err := json.Unmarshal(patchedHTTP, &httpOut); err != nil {
		t.Fatalf("invalid patched HTTP JSON: %v", err)
	}
	if httpOut["senderWindowId"] != "win-hub-42" {
		t.Fatalf("expected HTTP senderWindowId=win-hub-42, got %v", httpOut)
	}
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}

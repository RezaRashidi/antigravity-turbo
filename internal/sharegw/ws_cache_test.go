package sharegw

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestWSServerCacheCancelDropAndSHA256DeltaHit(t *testing.T) {
	c := newWSServerCache()

	// 1. InspectClientFrame strips _agyCacheHash before forwarding to language_server.
	rawStart := []byte(`{"streamId":"s1","type":"start","procedure":"/exa.language_server_pb.LanguageServerService/GetAllSkills","stream":false,"payload":{"includeShadowed":true},"_agyCacheHash":"miss"}`)
	cleanStart := c.InspectClientFrame(rawStart)
	if strings.Contains(string(cleanStart), "_agyCacheHash") {
		t.Fatalf("expected _agyCacheHash stripped from upstream start frame, got: %s", string(cleanStart))
	}

	// 2. Cold miss (>4KB payload) emits ~85B agy_cache_meta + exact untouched data frame.
	bigPayload := `{"skills":[{"name":"demo","body":"` + strings.Repeat("abcdefghij", 600) + `"}]}`
	rawData := []byte(`{"streamId":"s1","type":"data","payload":` + bigPayload + `}`)
	wantHash := hashWSCachePayload([]byte(bigPayload))

	meta, fwd, drop := c.TransformUpstreamFrame(rawData)
	if drop || meta == nil || string(fwd) != string(rawData) {
		t.Fatalf("cold miss unexpected result: drop=%v meta=%s fwdLen=%d", drop, string(meta), len(fwd))
	}
	var mDoc map[string]string
	if err := json.Unmarshal(meta, &mDoc); err != nil || mDoc["type"] != "agy_cache_meta" || mDoc["hash"] != wantHash || mDoc["streamId"] != "s1" {
		t.Fatalf("unexpected meta frame: %s (want hash=%s)", string(meta), wantHash)
	}

	// End frame cleans up wantHash.
	if mEnd, fEnd, dEnd := c.TransformUpstreamFrame([]byte(`{"streamId":"s1","type":"end","statusCode":200}`)); dEnd || mEnd != nil || len(fEnd) == 0 {
		t.Fatalf("end frame should pass through untouched")
	}

	// 3. Warm cache hit replaces multi-KB data frame with ~85B agy_cache_hit and nil fwdData.
	warmStart := []byte(`{"streamId":"s2","type":"start","procedure":"/exa.language_server_pb.LanguageServerService/GetAllSkills","stream":false,"payload":{},"_agyCacheHash":"` + wantHash + `"}`)
	_ = c.InspectClientFrame(warmStart)
	rawData2 := []byte(`{"streamId":"s2","type":"data","payload":` + bigPayload + `}`)
	hit, fwd2, drop2 := c.TransformUpstreamFrame(rawData2)
	if drop2 || fwd2 != nil || hit == nil {
		t.Fatalf("expected cache hit with nil fwdData, got drop=%v hit=%s fwdLen=%d", drop2, string(hit), len(fwd2))
	}
	var hDoc map[string]string
	if err := json.Unmarshal(hit, &hDoc); err != nil || hDoc["type"] != "agy_cache_hit" || hDoc["hash"] != wantHash || hDoc["streamId"] != "s2" {
		t.Fatalf("unexpected hit frame: %s", string(hit))
	}

	// 4. Live mutation (1 byte changed) MUST miss and deliver fresh meta + full untouched data.
	mutPayload := `{"skills":[{"name":"demo2","body":"` + strings.Repeat("abcdefghij", 600) + `"}]}`
	rawMut := []byte(`{"streamId":"s2","type":"data","payload":` + mutPayload + `}`)
	metaMut, fwdMut, dropMut := c.TransformUpstreamFrame(rawMut)
	if dropMut || metaMut == nil || string(fwdMut) != string(rawMut) {
		t.Fatalf("expected cache miss on mutated payload, got drop=%v meta=%s fwdLen=%d", dropMut, string(metaMut), len(fwdMut))
	}

	// 5. Post-cancel data frame is dropped completely.
	_ = c.InspectClientFrame([]byte(`{"streamId":"s3","type":"start","procedure":"/exa.language_server_pb.LanguageServerService/SubscribeToPlugins","stream":true,"payload":{},"_agyCacheHash":"miss"}`))
	_ = c.InspectClientFrame([]byte(`{"streamId":"s3","type":"cancel"}`))
	if mDrop, fDrop, isDrop := c.TransformUpstreamFrame([]byte(`{"streamId":"s3","type":"data","payload":` + bigPayload + `}`)); !isDrop || mDrop != nil || fDrop != nil {
		t.Fatalf("expected post-cancel data frame dropped, got drop=%v meta=%v fwd=%v", isDrop, mDrop, fDrop)
	}

	// 6. Canonical JSON SHA-256 hits even when protojson shuffles map key order & spacing (<256KB).
	pad := strings.Repeat("m", 4500)
	mendelA := `{"experimentConfig":{"zFlag":true,"aFlag":"` + pad + `","num":9007199254740993},"webrtcMeshReady":false}`
	mendelB := `{"webrtcMeshReady": false, "experimentConfig": {"aFlag": "` + pad + `", "num": 9007199254740993, "zFlag": true}}`
	mendelChanged := `{"webrtcMeshReady":false,"experimentConfig":{"aFlag":"` + pad + `","num":9007199254740994,"zFlag":true}}`
	hA := hashWSCachePayload([]byte(mendelA))
	hB := hashWSCachePayload([]byte(mendelB))
	hC := hashWSCachePayload([]byte(mendelChanged))
	if hA != hB {
		t.Fatalf("expected canonical SHA-256 match across shuffled keys/spaces: %s vs %s", hA, hB)
	}
	if hA == hC {
		t.Fatalf("expected 64-bit integer change to produce distinct hash: %s", hA)
	}
}

func TestWSServerCacheLiveBridgeEndToEnd(t *testing.T) {
	bigPayload := `{"skills":[{"id":"k1","content":"` + strings.Repeat("skill-payload-line-", 400) + `"}]}`
	var mu sync.Mutex
	var lsSawClientHint bool

	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mockLS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			w.WriteHeader(http.StatusOK)
			return
		}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			mt, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if mt != websocket.TextMessage {
				continue
			}
			if strings.Contains(string(msg), "_agyCacheHash") {
				mu.Lock()
				lsSawClientHint = true
				mu.Unlock()
			}
			var req struct {
				StreamID string `json:"streamId"`
				Type     string `json:"type"`
			}
			_ = json.Unmarshal(msg, &req)
			if req.Type == "start" {
				if req.StreamID == "c-drop" {
					// Give client cancel frame a brief moment to arrive before pushing data.
					time.Sleep(80 * time.Millisecond)
				}
				_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"streamId":"`+req.StreamID+`","type":"data","payload":`+bigPayload+`}`))
				_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"streamId":"`+req.StreamID+`","type":"end","statusCode":200}`))
			}
		}
	}))
	defer mockLS.Close()

	lsU, _ := url.Parse(mockLS.URL)
	lsPort, _ := strconv.Atoi(lsU.Port())
	srv := NewServer(Config{Enabled: true, Port: 43018})
	srv.RegisterLS(LSAuthInfo{Port: lsPort, CSRFToken: "csrf-live-test"})
	srv.mu.Lock()
	srv.srvSessions["sid-ws-cache"] = ServerSessionInfo{ID: "sid-ws-cache", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
	srv.mu.Unlock()

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.serveServerWebSocket(w, r, "sid-ws-cache", srv.cfg)
	}))
	defer gw.Close()

	wsURL := "ws" + strings.TrimPrefix(gw.URL, "http") + "/connect-websocket"
	hdr := http.Header{"Origin": []string{gw.URL}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial gw ws failed: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))

	// Cold miss: receives agy_cache_meta -> data -> end.
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"streamId":"c1","type":"start","procedure":"/exa.language_server_pb.LanguageServerService/GetAllSkills","stream":false,"payload":{},"_agyCacheHash":"miss"}`))
	_, f1, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read f1: %v", err)
	}
	_, f2, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read f2: %v", err)
	}
	_, f3, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read f3: %v", err)
	}
	var meta map[string]string
	_ = json.Unmarshal(f1, &meta)
	if meta["type"] != "agy_cache_meta" || meta["hash"] == "" || len(f2) < 5000 || !strings.Contains(string(f3), `"type":"end"`) {
		t.Fatalf("cold miss frames unexpected: f1=%s f2Len=%d f3=%s", string(f1), len(f2), string(f3))
	}

	// Warm hit: receives agy_cache_hit (~85B) -> end (NO multi-KB data frame!).
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"streamId":"c2","type":"start","procedure":"/exa.language_server_pb.LanguageServerService/GetAllSkills","stream":false,"payload":{},"_agyCacheHash":"`+meta["hash"]+`"}`))
	_, h1, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read h1: %v", err)
	}
	_, h2, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read h2: %v", err)
	}
	if !strings.Contains(string(h1), `"type":"agy_cache_hit"`) || len(h1) > 200 || !strings.Contains(string(h2), `"type":"end"`) {
		t.Fatalf("warm hit expected compact hit + end, got h1=%s h2=%s", string(h1), string(h2))
	}

	// Post-cancel drop: client cancels c-drop before mockLS pushes data; only end arrives, NO data.
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"streamId":"c-drop","type":"start","procedure":"/exa.language_server_pb.LanguageServerService/SubscribeToPlugins","stream":true,"payload":{},"_agyCacheHash":"miss"}`))
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"streamId":"c-drop","type":"cancel"}`))
	_, c1, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read c1: %v", err)
	}
	if strings.Contains(string(c1), `"type":"data"`) || len(c1) > 200 {
		t.Fatalf("expected post-cancel data dropped, got len=%d frame=%s", len(c1), string(c1[:min(len(c1), 120)]))
	}

	mu.Lock()
	saw := lsSawClientHint
	mu.Unlock()
	if saw {
		t.Fatalf("language_server must never receive stripped _agyCacheHash hint")
	}
}

func TestWSClientCacheRuntimeNodeVM(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	clientJS := buildWSClientCacheJS()
	harness := `
const vm = require('vm');
const assert = require('assert');

// Mock IndexedDB backing store shared across two simulated page boots.
const idbStore = new Map();
function makeFakeIDB() {
  return {
    open() {
      const req = {};
      const db = {
        objectStoreNames: { contains: () => true },
        createObjectStore() {},
        close() {},
        transaction() {
          return {
            objectStore() {
              return {
                getAll() {
                  const r = {};
                  setTimeout(() => { r.result = Array.from(idbStore.values()); if (r.onsuccess) r.onsuccess({ target: r }); }, 0);
                  return r;
                },
                put(row) { idbStore.set(row.key, row); },
                delete(k) { idbStore.delete(k); }
              };
            }
          };
        }
      };
      setTimeout(() => { req.result = db; if (req.onsuccess) req.onsuccess({ target: req }); }, 0);
      return req;
    },
    deleteDatabase() { idbStore.clear(); }
  };
}

const bigPayload = JSON.stringify({ plugins: [{ id: 'p1', readme: 'x'.repeat(5000) }] });
const skillsPayload = JSON.stringify({ skills: [{ id: 'sk1', content: 'y'.repeat(5000) }] });

function createEnv() {
  const sentToServer = [];
  const sockets = [];
  class FakeWS {
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this._listeners = {};
      sockets.push(this);
    }
    addEventListener(tp, fn) { (this._listeners[tp] = this._listeners[tp] || []).push(fn); }
    removeEventListener(tp, fn) { this._listeners[tp] = (this._listeners[tp] || []).filter(f => f !== fn); }
    send(data) { sentToServer.push(data); }
    _emit(tp, ev) { (this._listeners[tp] || []).slice().forEach(fn => fn.call(this, ev)); }
  }
  FakeWS.CONNECTING = 0; FakeWS.OPEN = 1; FakeWS.CLOSING = 2; FakeWS.CLOSED = 3;

  const ctx = {
    URL, Map, Set, Date, JSON, Promise, Object, Array, String, Number, Error, RegExp,
    setTimeout, clearTimeout,
    MessageEvent: function(tp, init) { this.type = tp; this.data = init.data; this.origin = init.origin || ''; },
    indexedDB: makeFakeIDB(),
    window: null
  };
  ctx.window = ctx;
  ctx.window.location = { href: 'https://anti.odirect.app/', host: 'anti.odirect.app' };
  ctx.window.WebSocket = FakeWS;
  vm.createContext(ctx);
  vm.runInContext(` + "`" + strings.ReplaceAll(strings.ReplaceAll(clientJS, "\\", "\\\\"), "`", "\\`") + "`" + `, ctx);
  return { ctx, sentToServer, sockets, FakeWS };
}

(async () => {
  // Boot 1: Cold boot — 4x SubscribeToPlugins with cancel+start churn + 2x GetAllSkills
  const b1 = createEnv();
  await new Promise(r => setTimeout(r, 20));
  const ws1 = new b1.ctx.WebSocket('wss://anti.odirect.app/connect-websocket');
  const received1 = [];
  ws1.addEventListener('message', ev => received1.push(JSON.parse(ev.data)));

  // Non-target WS must bypass wrapper untouched.
  const bws = new b1.ctx.WebSocket('wss://anti.odirect.app/api/server/browser-stream-ws');
  bws.send('{"hello":1}');
  assert.strictEqual(b1.sentToServer.length, 1);
  b1.sentToServer.length = 0;

  // Subscriber #1 starts SubscribeToPlugins
  ws1.send(JSON.stringify({ streamId: 'p1', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/SubscribeToPlugins', stream: true, payload: {} }));
  assert.strictEqual(b1.sentToServer.length, 1);
  const sentP1 = JSON.parse(b1.sentToServer[0]);
  assert.strictEqual(sentP1._agyCacheHash, 'miss');

  // Server replies agy_cache_meta + data
  b1.sockets[0]._emit('message', { data: JSON.stringify({ streamId: 'p1', type: 'agy_cache_meta', hash: 'h_plugins_v1' }) });
  b1.sockets[0]._emit('message', { data: '{"streamId":"p1","type":"data","payload":' + bigPayload + '}' });
  assert.strictEqual(received1.length, 1);
  assert.strictEqual(received1[0].streamId, 'p1');

  // React churn: subscriber #2 starts, #1 cancels, #3 starts — ZERO extra upstream starts or cancels!
  ws1.send(JSON.stringify({ streamId: 'p2', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/SubscribeToPlugins', stream: true, payload: {} }));
  ws1.send(JSON.stringify({ streamId: 'p1', type: 'cancel' }));
  ws1.send(JSON.stringify({ streamId: 'p3', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/SubscribeToPlugins', stream: true, payload: {} }));
  assert.strictEqual(b1.sentToServer.length, 1, 'React 3x churn must not send duplicate SubscribeToPlugins frames');
  await new Promise(r => setTimeout(r, 20));
  assert.ok(received1.some(m => m.streamId === 'p2' && m.type === 'data'), 'p2 should receive cached snapshot');
  assert.ok(received1.some(m => m.streamId === 'p3' && m.type === 'data'), 'p3 should receive cached snapshot');

  // Live update fans out to active p2 and p3 (NOT canceled p1)
  b1.sockets[0]._emit('message', { data: '{"streamId":"p1","type":"data","payload":{"plugins":[{"id":"live2"}]}}' });
  assert.ok(received1.some(m => m.streamId === 'p2' && m.payload && m.payload.plugins[0].id === 'live2'));
  assert.ok(received1.some(m => m.streamId === 'p3' && m.payload && m.payload.plugins[0].id === 'live2'));
  assert.ok(!received1.some(m => m.streamId === 'p1' && m.payload && m.payload.plugins[0].id === 'live2'));

  // Unary GetAllSkills: 2x calls -> 1 upstream call + cached in IDB
  ws1.send(JSON.stringify({ streamId: 'sk1', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/GetAllSkills', stream: false, payload: { includeShadowed: true } }));
  ws1.send(JSON.stringify({ streamId: 'sk2', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/GetAllSkills', stream: false, payload: { includeShadowed: true } }));
  assert.strictEqual(b1.sentToServer.length, 2, 'in-flight GetAllSkills must coalesce');
  b1.sockets[0]._emit('message', { data: JSON.stringify({ streamId: 'sk1', type: 'agy_cache_meta', hash: 'h_skills_v1' }) });
  b1.sockets[0]._emit('message', { data: '{"streamId":"sk1","type":"data","payload":' + skillsPayload + '}' });
  b1.sockets[0]._emit('message', { data: '{"streamId":"sk1","type":"end","statusCode":200}' });
  assert.ok(received1.some(m => m.streamId === 'sk2' && m.type === 'data'));
  assert.ok(received1.some(m => m.streamId === 'sk2' && m.type === 'end'));

  // 3rd GetAllSkills hits short-TTL unaryMemo (still 2 upstream sends)
  ws1.send(JSON.stringify({ streamId: 'sk3', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/GetAllSkills', stream: false, payload: { includeShadowed: true } }));
  assert.strictEqual(b1.sentToServer.length, 2);
  await new Promise(r => setTimeout(r, 30));
  assert.ok(received1.some(m => m.streamId === 'sk3' && m.type === 'data'));

  // Mutating RPC clears unaryMemo so 4th GetAllSkills goes upstream with cached hash
  ws1.send(JSON.stringify({ streamId: 'mut1', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/InstallPlugin', stream: false, payload: {} }));
  ws1.send(JSON.stringify({ streamId: 'sk4', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/GetAllSkills', stream: false, payload: { includeShadowed: true } }));
  assert.strictEqual(b1.sentToServer.length, 4);
  assert.strictEqual(JSON.parse(b1.sentToServer[3])._agyCacheHash, 'h_skills_v1');

  // Boot 2 (simulated reopen): loads IDB into RAM -> sends _agyCacheHash -> receives 85B agy_cache_hit -> delivers full 5KB payload!
  const b2 = createEnv();
  await new Promise(r => setTimeout(r, 30));
  const ws2 = new b2.ctx.WebSocket('wss://anti.odirect.app/connect-websocket');
  const received2 = [];
  ws2.onmessage = ev => received2.push(JSON.parse(ev.data));
  ws2.send(JSON.stringify({ streamId: 'reopen-sk', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/GetAllSkills', stream: false, payload: { includeShadowed: true } }));
  assert.strictEqual(JSON.parse(b2.sentToServer[0])._agyCacheHash, 'h_skills_v1');
  b2.sockets[0]._emit('message', { data: JSON.stringify({ streamId: 'reopen-sk', type: 'agy_cache_hit', hash: 'h_skills_v1' }) });
  b2.sockets[0]._emit('message', { data: JSON.stringify({ streamId: 'reopen-sk', type: 'end', statusCode: 200 }) });
  assert.strictEqual(received2.length, 2);
  assert.strictEqual(received2[0].streamId, 'reopen-sk');
  assert.strictEqual(received2[0].type, 'data');
  assert.strictEqual(received2[0].payload.skills[0].id, 'sk1');
  assert.strictEqual(received2[1].type, 'end');

  // Logout wipe clears IndexedDB store cleanly.
  b2.ctx.__AGY_CLEAR_RPC_CACHE__();
  assert.strictEqual(idbStore.size, 0);

  // Boot 3: Prewarmed WS already-OPEN handoff, staggered GetAllSkills [data, end] ordering,
  // instant flush on pointerdown, non-Home 0ms bypass, and SetMendelFlagOverrides selective invalidation.
  idbStore.set('GetAllSkills|{"includeShadowed":true}', { key: 'GetAllSkills|{"includeShadowed":true}', hash: 'h_skills_v1', rawFrame: '{"streamId":"old","type":"data","payload":' + skillsPayload + '}', ts: Date.now() });
  idbStore.set('GetAllRules|{}', { key: 'GetAllRules|{}', hash: 'h_rules_v1', rawFrame: '{"streamId":"old","type":"data","payload":{"rules":["' + 'r'.repeat(5000) + '"]}}', ts: Date.now() });

  function createPrewarmEnv(opts) {
    const sent = [], socks = [], winListeners = {};
    class PreFakeWS {
      constructor(url) {
        this.url = url;
        this.readyState = opts.startOpen ? 1 : 0;
        this._listeners = {};
        this.closed = false;
        socks.push(this);
      }
      addEventListener(tp, fn) { (this._listeners[tp] = this._listeners[tp] || []).push(fn); }
      removeEventListener(tp, fn) { this._listeners[tp] = (this._listeners[tp] || []).filter(f => f !== fn); }
      send(data) { sent.push(data); }
      close() { this.readyState = 3; this.closed = true; this._emit('close', { type: 'close' }); }
      _emit(tp, ev) { (this._listeners[tp] || []).slice().forEach(fn => fn.call(this, ev)); }
    }
    PreFakeWS.CONNECTING = 0; PreFakeWS.OPEN = 1; PreFakeWS.CLOSING = 2; PreFakeWS.CLOSED = 3;
    const ctx = {
      URL, Map, Set, Date, JSON, Promise, Object, Array, String, Number, Error, RegExp,
      setTimeout, clearTimeout,
      Event: function(tp) { this.type = tp; },
      MessageEvent: function(tp, init) { this.type = tp; this.data = init.data; this.origin = init.origin || ''; },
      indexedDB: makeFakeIDB(),
      performance: { now: () => opts.uptimeMs },
      localStorage: { getItem: (k) => k === 'agy_session_csrf_token' ? (opts.hasCsrf ? 'tok' : null) : null },
      document: { visibilityState: 'visible' },
      addEventListener: (tp, fn) => { (winListeners[tp] = winListeners[tp] || []).push(fn); },
      removeEventListener: (tp, fn) => { winListeners[tp] = (winListeners[tp] || []).filter(f => f !== fn); },
      window: null
    };
    ctx.window = ctx;
    ctx.window.location = { href: 'https://anti.odirect.app' + opts.pathname, host: 'anti.odirect.app', protocol: 'https:', pathname: opts.pathname };
    ctx.window.WebSocket = PreFakeWS;
    vm.createContext(ctx);
    vm.runInContext(` + "`" + strings.ReplaceAll(strings.ReplaceAll(clientJS, "\\", "\\\\"), "`", "\\`") + "`" + `, ctx);
    return { ctx, sent, socks, winListeners };
  }

  // 3A. Already-OPEN prewarmed WS starts virtual CONNECTING(0), fires both onopen & addEventListener('open') on macrotask
  const b3 = createPrewarmEnv({ startOpen: true, hasCsrf: true, pathname: '/', uptimeMs: 1200 });
  assert.strictEqual(b3.socks.length, 1, 'prewarm should open 1 WS immediately at init');
  await new Promise(r => setTimeout(r, 25)); // let IDB preload finish
  const ws3 = new b3.ctx.WebSocket('wss://anti.odirect.app/connect-websocket');
  assert.strictEqual(b3.socks.length, 1, 'claiming prewarmed WS must not open a 2nd socket');
  assert.strictEqual(ws3.readyState, 0, 'claimed already-OPEN WS must report CONNECTING(0) synchronously');
  let onopenFired = 0, addOpenFired = 0;
  ws3.onopen = () => { onopenFired++; assert.strictEqual(ws3.readyState, 1); };
  ws3.addEventListener('open', () => { addOpenFired++; });
  await new Promise(r => setTimeout(r, 15));
  assert.strictEqual(onopenFired, 1);
  assert.strictEqual(addOpenFired, 1);
  assert.strictEqual(ws3.readyState, 1);

  // 3B. Staggered GetAllSkills holds [data, end] strictly in order and flushes IMMEDIATELY on pointerdown!
  const rec3 = [];
  ws3.addEventListener('message', ev => rec3.push(JSON.parse(ev.data)));
  ws3.send(JSON.stringify({ streamId: 'st-sk', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/GetAllSkills', stream: false, payload: { includeShadowed: true } }));
  b3.socks[0]._emit('message', { data: JSON.stringify({ streamId: 'st-sk', type: 'agy_cache_hit', hash: 'h_skills_v1' }) });
  b3.socks[0]._emit('message', { data: JSON.stringify({ streamId: 'st-sk', type: 'end', statusCode: 200 }) });
  assert.strictEqual(rec3.length, 0, 'both data and end must stay staggered until delay or user input (never end before data)');
  // Trigger pointerdown -> immediate <1ms flush in exact [data, end] order!
  (b3.winListeners.pointerdown || []).slice().forEach(fn => fn());
  assert.strictEqual(rec3.length, 2, 'pointerdown must flush queued [data, end] immediately');
  assert.strictEqual(rec3[0].type, 'data');
  assert.strictEqual(rec3[1].type, 'end');

  // 3C. SetMendelFlagOverrides must NOT wipe GetAllSkills or GetAllRules memos!
  ws3.send(JSON.stringify({ streamId: 'r1', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/GetAllRules', stream: false, payload: {} }));
  b3.socks[0]._emit('message', { data: JSON.stringify({ streamId: 'r1', type: 'agy_cache_hit', hash: 'h_rules_v1' }) });
  b3.socks[0]._emit('message', { data: JSON.stringify({ streamId: 'r1', type: 'end', statusCode: 200 }) });
  const sentBeforeMendel = b3.sent.length;
  ws3.send(JSON.stringify({ streamId: 'mo1', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/SetMendelFlagOverrides', stream: false, payload: {} }));
  ws3.send(JSON.stringify({ streamId: 'r2', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/GetAllRules', stream: false, payload: {} }));
  assert.strictEqual(b3.sent.length, sentBeforeMendel + 1, 'GetAllRules memo must survive SetMendelFlagOverrides');

  // 3D. Non-Home route (/plugins) MUST NOT stagger GetAllSkills (0ms delivery) and no-CSRF skips prewarm!
  const b4 = createPrewarmEnv({ startOpen: true, hasCsrf: false, pathname: '/plugins', uptimeMs: 1200 });
  assert.strictEqual(b4.socks.length, 0, 'prewarm must skip when agy_session_csrf_token is absent');
  await new Promise(r => setTimeout(r, 25));
  const ws4 = new b4.ctx.WebSocket('wss://anti.odirect.app/connect-websocket');
  const rec4 = [];
  ws4.addEventListener('message', ev => rec4.push(JSON.parse(ev.data)));
  ws4.send(JSON.stringify({ streamId: 'pl-sk', type: 'start', procedure: '/exa.language_server_pb.LanguageServerService/GetAllSkills', stream: false, payload: { includeShadowed: true } }));
  b4.socks[0]._emit('message', { data: JSON.stringify({ streamId: 'pl-sk', type: 'agy_cache_hit', hash: 'h_skills_v1' }) });
  b4.socks[0]._emit('message', { data: JSON.stringify({ streamId: 'pl-sk', type: 'end', statusCode: 200 }) });
  assert.strictEqual(rec4.length, 2, '/plugins route must deliver immediately with 0ms stagger');
  assert.strictEqual(rec4[0].type, 'data');

  console.log('WS_CLIENT_CACHE_OK');
})().catch(err => { console.error(err); process.exit(1); });
`
	cmd := exec.Command(nodeBin, "-e", harness)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "WS_CLIENT_CACHE_OK") {
		t.Fatalf("WS client cache Node VM behavioral test failed: err=%v out=%s", err, string(out))
	}
}

func TestMakeServerBootNonBlockingAndBootSplash(t *testing.T) {
	in := `<!doctype html><html><head><link rel="stylesheet" href="https://fonts.googleapis.com/css2?family=Google+Sans:wght@400"></head><body><div id="root"></div><script src="/main.js?v=abc123-mjp9"></script></body></html>`
	out := makeServerBootNonBlocking(in)
	for _, want := range []string{
		`media="print" data-agy-async-css="1"`,
		`data-agy-main-loader="1"`,
		`requestAnimationFrame`,
		`/main.js?v=abc123-mjp9`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("makeServerBootNonBlocking missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, `<script src="/main.js?v=abc123-mjp9"></script>`) {
		t.Fatalf("synchronous main.js script tag should be replaced with non-blocking loader")
	}

	splash := buildBootSplashJS()
	for _, want := range []string{`hasMeaningfulUI`, `conversation-row-sidebar`, `contenteditable`, `textContent`} {
		if !strings.Contains(splash, want) {
			t.Fatalf("buildBootSplashJS missing %q", want)
		}
	}
}

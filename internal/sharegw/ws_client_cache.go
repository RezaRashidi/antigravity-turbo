package sharegw

// buildWSClientCacheJS returns the Server Mode /connect-websocket acceleration layer:
//   - One-shot parallel WebSocket prewarm while main.js compiles/executes (overlapping ~650ms TLS/WS handshake).
//   - Stream fanout (3s cancel grace) for SubscribeToPlugins & SubscribeToMcpServerStates.
//   - In-flight + short-TTL coalescing for duplicate boot unary RPCs + GetAllRules.
//   - Cross-reopen IndexedDB cache verified on every open via server SHA-256 (_agyCacheHash -> agy_cache_hit).
//   - Boot-only staggered delivery for multi-MB background catalogs (GetAllSkills, SubscribeToPlugins)
//     on Home/Chat routes, with strict [data, end] ordering and instant flush on first user input.
func buildWSClientCacheJS() string {
	return `
(function(){
  if (typeof window === 'undefined' || typeof window.WebSocket !== 'function' || window.__AGY_WS_CACHE_INSTALLED__) return;
  window.__AGY_WS_CACHE_INSTALLED__ = true;

  var IDB_NAME = 'agy_rpc_cache_v1', IDB_STORE = 'entries', IDB_MAX_ENTRIES = 16, IDB_MAX_BYTES = 12 * 1024 * 1024;
  var STREAM_GRACE_MS = 3000, PREWARM_TTL_MS = 6000, STAGGER_WINDOW_MS = 4500;
  var STREAM_PROCS = { SubscribeToPlugins: 1, SubscribeToMcpServerStates: 1 };
  var UNARY_PROCS = { GetAllSkills: 8000, ListRemotePlugins: 10000, GetSlashCommands: 8000, GetMendelFlags: 8000, GetCustomizationStates: 8000, GetAllRules: 8000, GetUserStatus: 2500 };
  var STAGGER_BOOT_MS = { GetAllSkills: 350, SubscribeToPlugins: 550 };
  var READONLY_PREFIXES = ['Get', 'List', 'Subscribe', 'JetboxSubscribe', 'Read', 'Watch', 'Has', 'Fetch', 'Search', 'RecordAnalytics', 'WarmUp', 'Ping'];

  var idbMem = new Map(), idbDb = null, unaryMemo = new Map();
  var OrigWS = window.WebSocket;
  var protoReadyStateDesc = null;
  try { protoReadyStateDesc = Object.getOwnPropertyDescriptor(OrigWS.prototype, 'readyState'); } catch(_) {}

  function openIDB(cb) {
    if (idbDb) { if (cb) cb(idbDb); return; }
    if (typeof indexedDB === 'undefined' || !indexedDB || !indexedDB.open) return;
    try {
      var req = indexedDB.open(IDB_NAME, 1);
      req.onupgradeneeded = function(ev) {
        try { var db = ev.target.result; if (!db.objectStoreNames.contains(IDB_STORE)) db.createObjectStore(IDB_STORE, { keyPath: 'key' }); } catch(_) {}
      };
      req.onsuccess = function(ev) { idbDb = ev.target.result; if (cb) cb(idbDb); };
    } catch(_) {}
  }

  openIDB(function(db) {
    try {
      var req = db.transaction(IDB_STORE, 'readonly').objectStore(IDB_STORE).getAll();
      req.onsuccess = function() {
        var rows = req.result || [];
        for (var i = 0; i < rows.length; i++) {
          var r = rows[i];
          if (r && r.key && r.hash && typeof r.rawFrame === 'string' && r.rawFrame.length >= 4096) {
            idbMem.set(r.key, { hash: r.hash, rawFrame: r.rawFrame, ts: r.ts || 0, size: r.rawFrame.length });
          }
        }
      };
    } catch(_) {}
  });
` + buildWSPrewarmHelperJS() + `
  function pruneMemAndIDB() {
    var total = 0;
    idbMem.forEach(function(v) { total += v.size || 0; });
    if (idbMem.size <= IDB_MAX_ENTRIES && total <= IDB_MAX_BYTES) return;
    var arr = [];
    idbMem.forEach(function(v, k) { arr.push({ k: k, ts: v.ts || 0, size: v.size || 0 }); });
    arr.sort(function(a, b) { return a.ts - b.ts; });
    while (arr.length > 0 && (idbMem.size > IDB_MAX_ENTRIES || total > IDB_MAX_BYTES)) {
      var drop = arr.shift();
      idbMem.delete(drop.k); total -= drop.size;
      if (idbDb) { try { idbDb.transaction(IDB_STORE, 'readwrite').objectStore(IDB_STORE).delete(drop.k); } catch(_) {} }
    }
  }
  function saveToCache(key, hash, rawFrame) {
    if (!key || !hash || typeof rawFrame !== 'string' || rawFrame.length < 4096 || rawFrame.length > 5 * 1024 * 1024) return;
    var now = Date.now();
    idbMem.set(key, { hash: hash, rawFrame: rawFrame, ts: now, size: rawFrame.length });
    setTimeout(function() {
      pruneMemAndIDB();
      openIDB(function(db) {
        try { db.transaction(IDB_STORE, 'readwrite').objectStore(IDB_STORE).put({ key: key, hash: hash, rawFrame: rawFrame, ts: now }); } catch(_) {}
      });
    }, 0);
  }

  window.__AGY_INVALIDATE_RPC_MEMO__ = function() { unaryMemo.clear(); };
  window.__AGY_CLEAR_RPC_CACHE__ = function() {
    unaryMemo.clear(); idbMem.clear(); closePrewarm();
    try {
      if (idbDb) { idbDb.close(); idbDb = null; }
      if (typeof indexedDB !== 'undefined' && indexedDB && indexedDB.deleteDatabase) indexedDB.deleteDatabase(IDB_NAME);
    } catch(_) {}
  };

  function procShortName(proc) { var s = String(proc || ''), i = s.lastIndexOf('/'); return i >= 0 ? s.slice(i + 1) : s; }
  function isReadOnlyProc(name) {
    for (var i = 0; i < READONLY_PREFIXES.length; i++) if (name.indexOf(READONLY_PREFIXES[i]) === 0) return true;
    return false;
  }
  function bootStaggerDelay(procName) {
    var d = STAGGER_BOOT_MS[procName] || 0;
    if (!d) return 0;
    var up = (typeof performance !== 'undefined' && performance.now) ? performance.now() : 99999;
    if (up >= STAGGER_WINDOW_MS) return 0;
    var p = (window.location && window.location.pathname) || '/';
    return (p === '/' || p.indexOf('/c/') === 0) ? d : 0;
  }
  function stableStringify(v) {
    if (v === null || typeof v !== 'object') return JSON.stringify(v);
    if (Array.isArray(v)) return '[' + v.map(stableStringify).join(',') + ']';
    var keys = Object.keys(v).sort(), parts = [];
    for (var i = 0; i < keys.length; i++) {
      var k = keys[i];
      if (v[k] !== undefined) parts.push(JSON.stringify(k) + ':' + stableStringify(v[k]));
    }
    return '{' + parts.join(',') + '}';
  }
  function makeCacheKey(procName, payload) { return procName + '|' + stableStringify(payload === undefined ? {} : payload); }

  var LEADING_SID_RE = /^\{"streamId":"[^"]*"/, ANY_SID_RE = /"streamId":"([^"]+)"/, ANY_TYPE_RE = /"type":"([^"]+)"/;
  function extractEnvelopeMeta(str) {
    var head = str.length > 220 ? str.slice(0, 220) : str;
    var sm = ANY_SID_RE.exec(head), tm = ANY_TYPE_RE.exec(head);
    if ((!sm || !tm) && str.length > 220) {
      var tail = str.slice(-220);
      if (!sm) sm = ANY_SID_RE.exec(tail);
      if (!tm) tm = ANY_TYPE_RE.exec(tail);
    }
    return { sid: sm ? sm[1] : '', type: tm ? tm[1] : '' };
  }
  function rewriteStreamId(rawFrame, newSid) {
    if (LEADING_SID_RE.test(rawFrame)) return rawFrame.replace(LEADING_SID_RE, '{"streamId":' + JSON.stringify(newSid));
    if (rawFrame.length > 220) {
      var cut = rawFrame.length - 220, tail = rawFrame.slice(cut);
      if (ANY_SID_RE.test(tail)) return rawFrame.slice(0, cut) + tail.replace(ANY_SID_RE, '"streamId":' + JSON.stringify(newSid));
    }
    try { var o = JSON.parse(rawFrame); o.streamId = newSid; return JSON.stringify(o); } catch(_) { return rawFrame; }
  }
  function normalizeWSURL(url) {
    try { return new URL(String(url), window.location.href).href; } catch(_) { return String(url || ''); }
  }
  function isTargetConnectWS(url) {
    try { var u = new URL(String(url), window.location.href); return u.host === window.location.host && u.pathname === '/connect-websocket'; }
    catch(_) { return String(url || '').indexOf('/connect-websocket') >= 0; }
  }

  function AgyWebSocket(url, protocols) {
    if (!isTargetConnectWS(url)) {
      return protocols !== undefined ? new OrigWS(url, protocols) : new OrigWS(url);
    }
    var claimed = claimOrCreateConnectWS(url, protocols);
    var raw = claimed.raw, wasAlreadyOpen = claimed.wasAlreadyOpen, preBuffered = claimed.preBuffered;

    var origSend = raw.send, origAdd = raw.addEventListener, origRem = raw.removeEventListener;
    var onMsgProp = null, msgListeners = [];
    var virtualConnecting = wasAlreadyOpen, fallbackState = raw.readyState, onOpenProp = null, openListeners = [];
    var streamGroups = new Map(), upstreamToStream = new Map(), localSubToStream = new Map();
    var inflightUnary = new Map(), upstreamToUnary = new Map(), localUnaryToGroup = new Map();
    var pendingHash = new Map(), staggered = new Map(), flushBound = false;

    function realReadyState() {
      if (protoReadyStateDesc && typeof protoReadyStateDesc.get === 'function') return protoReadyStateDesc.get.call(raw);
      return virtualConnecting ? fallbackState : raw.readyState;
    }
    if (wasAlreadyOpen) {
      try {
        Object.defineProperty(raw, 'readyState', {
          configurable: true,
          get: function() { return virtualConnecting ? OrigWS.CONNECTING : (protoReadyStateDesc && typeof protoReadyStateDesc.get === 'function' ? protoReadyStateDesc.get.call(raw) : fallbackState); }
        });
      } catch(_) { virtualConnecting = false; }
      try {
        Object.defineProperty(raw, 'onopen', {
          configurable: true,
          get: function() { return onOpenProp; },
          set: function(fn) { onOpenProp = typeof fn === 'function' ? fn : null; }
        });
      } catch(_) {}
    }

    function makeMsgEvent(dataStr) {
      try { return new MessageEvent('message', { data: dataStr, origin: raw.url || '' }); }
      catch(_) { return { type: 'message', data: dataStr, target: raw, currentTarget: raw }; }
    }
    function dispatchEventToApp(ev) {
      if (typeof onMsgProp === 'function') { try { onMsgProp.call(raw, ev); } catch(_) {} }
      var snap = msgListeners.slice();
      for (var i = 0; i < snap.length; i++) {
        var entry = snap[i];
        if (entry.once) { var idx = msgListeners.indexOf(entry); if (idx >= 0) msgListeners.splice(idx, 1); }
        try {
          if (typeof entry.fn === 'function') entry.fn.call(raw, ev);
          else if (entry.fn && typeof entry.fn.handleEvent === 'function') entry.fn.handleEvent(ev);
        } catch(_) {}
      }
    }
    function unbindUserFlush() {
      if (!flushBound || typeof window.removeEventListener !== 'function') return;
      flushBound = false;
      window.removeEventListener('pointerdown', flushAllStaggered, true);
      window.removeEventListener('keydown', flushAllStaggered, true);
    }
    function flushStagger(sid) {
      var st = staggered.get(sid);
      if (!st) return;
      staggered.delete(sid);
      if (st.timer) { clearTimeout(st.timer); st.timer = null; }
      if (staggered.size === 0) unbindUserFlush();
      if (realReadyState() === OrigWS.CLOSED) return;
      for (var i = 0; i < st.queue.length; i++) { try { st.queue[i](); } catch(_) {} }
    }
    function cancelStagger(sid) {
      var st = staggered.get(sid);
      if (!st) return;
      staggered.delete(sid);
      if (st.timer) { clearTimeout(st.timer); st.timer = null; }
      st.queue.length = 0;
      if (staggered.size === 0) unbindUserFlush();
    }
    function flushAllStaggered() {
      var keys = Array.from(staggered.keys());
      for (var i = 0; i < keys.length; i++) flushStagger(keys[i]);
    }
    function enqueueStagger(sid, delayMs, fn) {
      var st = staggered.get(sid);
      if (!st) {
        st = { queue: [fn], timer: setTimeout(function() { flushStagger(sid); }, delayMs) };
        staggered.set(sid, st);
        if (!flushBound && typeof window.addEventListener === 'function') {
          flushBound = true;
          window.addEventListener('pointerdown', flushAllStaggered, { capture: true, passive: true });
          window.addEventListener('keydown', flushAllStaggered, { capture: true, passive: true });
        }
      } else {
        st.queue.push(fn);
      }
    }

    function deliverStreamFrame(g, rawData, origEv, isTerminal) {
      var subs = Array.from(g.subs);
      for (var i = 0; i < subs.length; i++) {
        var lsid = subs[i];
        if (origEv && lsid === g.upstreamSid) dispatchEventToApp(origEv);
        else dispatchEventToApp(makeMsgEvent(rewriteStreamId(rawData, lsid)));
        if (isTerminal) localSubToStream.delete(lsid);
      }
      if (isTerminal) {
        if (g.graceTimer) { clearTimeout(g.graceTimer); g.graceTimer = null; }
        g.subs.clear(); streamGroups.delete(g.key); upstreamToStream.delete(g.upstreamSid);
      }
    }
    function deliverUnaryFrame(u, rawData, origEv, isTerminal) {
      var waiters = Array.from(u.waiters);
      for (var i = 0; i < waiters.length; i++) {
        var lsid = waiters[i];
        if (origEv && lsid === u.upstreamSid) dispatchEventToApp(origEv);
        else dispatchEventToApp(makeMsgEvent(rewriteStreamId(rawData, lsid)));
        if (isTerminal) localUnaryToGroup.delete(lsid);
      }
      if (isTerminal) { u.waiters.clear(); inflightUnary.delete(u.key); upstreamToUnary.delete(u.upstreamSid); }
    }

    function handleRawMessage(ev) {
      if (typeof ev.data !== 'string' || ev.data.charCodeAt(0) !== 123) { dispatchEventToApp(ev); return; }
      var meta = extractEnvelopeMeta(ev.data), sid = meta.sid, tp = meta.type;
      if (!sid || !tp) { dispatchEventToApp(ev); return; }
      if (tp === 'agy_cache_meta') {
        try { var mj = JSON.parse(ev.data); if (mj && mj.streamId && mj.hash) pendingHash.set(mj.streamId, String(mj.hash)); } catch(_) {}
        return;
      }
      if (tp === 'agy_cache_hit') {
        try {
          var hj = JSON.parse(ev.data), hSid = hj && hj.streamId ? String(hj.streamId) : sid, hVal = hj && hj.hash ? String(hj.hash) : '';
          var sg = upstreamToStream.get(hSid);
          if (sg) {
            var cRow = idbMem.get(sg.key);
            if (cRow && cRow.rawFrame && (!hVal || cRow.hash === hVal)) {
              sg.lastFrame = cRow.rawFrame;
              var sd = bootStaggerDelay(sg.proc);
              if (sd > 0) enqueueStagger(hSid, sd, function() { deliverStreamFrame(sg, cRow.rawFrame, null, false); });
              else deliverStreamFrame(sg, cRow.rawFrame, null, false);
            }
            return;
          }
          var ug = upstreamToUnary.get(hSid);
          if (ug) {
            var uRow = idbMem.get(ug.key);
            if (uRow && uRow.rawFrame && (!hVal || uRow.hash === hVal)) {
              ug.dataFrame = uRow.rawFrame;
              var ud = bootStaggerDelay(ug.proc);
              if (ud > 0) enqueueStagger(hSid, ud, function() { deliverUnaryFrame(ug, uRow.rawFrame, null, false); });
              else deliverUnaryFrame(ug, uRow.rawFrame, null, false);
            }
            return;
          }
        } catch(_) {}
        return;
      }
      if (tp === 'data') {
        var sg2 = upstreamToStream.get(sid);
        if (sg2) {
          sg2.lastFrame = ev.data;
          var ph = pendingHash.get(sid);
          if (ph) { pendingHash.delete(sid); saveToCache(sg2.key, ph, ev.data); }
          if (staggered.has(sid)) flushStagger(sid);
          deliverStreamFrame(sg2, ev.data, ev, false);
          return;
        }
        var ug2 = upstreamToUnary.get(sid);
        if (ug2) {
          ug2.dataFrame = ev.data;
          var ph2 = pendingHash.get(sid);
          if (ph2) { pendingHash.delete(sid); saveToCache(ug2.key, ph2, ev.data); }
          deliverUnaryFrame(ug2, ev.data, ev, false);
          return;
        }
      } else if (tp === 'end' || tp === 'error') {
        pendingHash.delete(sid);
        var sg3 = upstreamToStream.get(sid);
        if (sg3) {
          if (tp === 'error') cancelStagger(sid);
          else if (staggered.has(sid)) { enqueueStagger(sid, 0, function() { deliverStreamFrame(sg3, ev.data, ev, true); }); return; }
          deliverStreamFrame(sg3, ev.data, ev, true);
          return;
        }
        var ug3 = upstreamToUnary.get(sid);
        if (ug3) {
          if (tp === 'end' && ug3.dataFrame) unaryMemo.set(ug3.key, { at: Date.now(), dataFrame: ug3.dataFrame, endFrame: ev.data });
          if (tp === 'error') cancelStagger(sid);
          else if (staggered.has(sid)) { enqueueStagger(sid, 0, function() { deliverUnaryFrame(ug3, ev.data, ev, true); }); return; }
          deliverUnaryFrame(ug3, ev.data, ev, true);
          return;
        }
      }
      dispatchEventToApp(ev);
    }

    origAdd.call(raw, 'message', handleRawMessage);
    origAdd.call(raw, 'close', function() {
      fallbackState = OrigWS.CLOSED;
      streamGroups.forEach(function(g) { if (g.graceTimer) clearTimeout(g.graceTimer); });
      staggered.forEach(function(st) { if (st.timer) clearTimeout(st.timer); });
      staggered.clear(); unbindUserFlush();
      streamGroups.clear(); upstreamToStream.clear(); localSubToStream.clear();
      inflightUnary.clear(); upstreamToUnary.clear(); localUnaryToGroup.clear(); pendingHash.clear();
    });

    if (wasAlreadyOpen) {
      setTimeout(function() {
        virtualConnecting = false;
        if (!protoReadyStateDesc) { try { delete raw.readyState; raw.readyState = fallbackState; } catch(_) {} }
        if (realReadyState() === OrigWS.OPEN) {
          var openEv;
          try { openEv = new Event('open'); } catch(_) { openEv = { type: 'open', target: raw, currentTarget: raw }; }
          if (typeof onOpenProp === 'function') { try { onOpenProp.call(raw, openEv); } catch(_) {} }
          var snapO = openListeners.slice(); openListeners.length = 0;
          for (var i = 0; i < snapO.length; i++) {
            try {
              if (typeof snapO[i].fn === 'function') snapO[i].fn.call(raw, openEv);
              else if (snapO[i].fn && typeof snapO[i].fn.handleEvent === 'function') snapO[i].fn.handleEvent(openEv);
            } catch(_) {}
          }
          for (var j = 0; j < preBuffered.length; j++) handleRawMessage(preBuffered[j]);
          preBuffered.length = 0;
        }
      }, 0);
    } else if (preBuffered.length > 0) {
      origAdd.call(raw, 'open', function() {
        for (var j = 0; j < preBuffered.length; j++) handleRawMessage(preBuffered[j]);
        preBuffered.length = 0;
      }, { once: true });
    }

    raw.addEventListener = function(type, fn, opts) {
      if (type === 'message') {
        if (!fn) return;
        for (var i = 0; i < msgListeners.length; i++) if (msgListeners[i].fn === fn) return;
        msgListeners.push({ fn: fn, once: !!(opts && typeof opts === 'object' && opts.once) });
        return;
      }
      if (type === 'open' && virtualConnecting) {
        if (!fn) return;
        for (var j = 0; j < openListeners.length; j++) if (openListeners[j].fn === fn) return;
        openListeners.push({ fn: fn, once: !!(opts && typeof opts === 'object' && opts.once) });
        return;
      }
      return origAdd.call(raw, type, fn, opts);
    };
    raw.removeEventListener = function(type, fn, opts) {
      if (type === 'message') {
        for (var i = msgListeners.length - 1; i >= 0; i--) if (msgListeners[i].fn === fn) msgListeners.splice(i, 1);
        return;
      }
      if (type === 'open' && virtualConnecting) {
        for (var j = openListeners.length - 1; j >= 0; j--) if (openListeners[j].fn === fn) openListeners.splice(j, 1);
        return;
      }
      return origRem.call(raw, type, fn, opts);
    };
    try {
      Object.defineProperty(raw, 'onmessage', {
        configurable: true,
        get: function() { return onMsgProp; },
        set: function(fn) { onMsgProp = typeof fn === 'function' ? fn : null; }
      });
    } catch(_) {}

    raw.send = function(data) {
      if (typeof data === 'string' && data.charCodeAt(0) === 123) {
        try {
          var msg = JSON.parse(data), tp = msg && msg.type, sid = msg && typeof msg.streamId === 'string' ? msg.streamId : '';
          if (tp === 'cancel' && sid) {
            var sg = localSubToStream.get(sid);
            if (sg) {
              localSubToStream.delete(sid); sg.subs.delete(sid);
              if (sg.subs.size === 0 && !sg.graceTimer) {
                cancelStagger(sg.upstreamSid);
                sg.graceTimer = setTimeout(function() {
                  sg.graceTimer = null;
                  if (sg.subs.size > 0) return;
                  streamGroups.delete(sg.key); upstreamToStream.delete(sg.upstreamSid); pendingHash.delete(sg.upstreamSid);
                  if (realReadyState() === OrigWS.OPEN) { try { origSend.call(raw, JSON.stringify({ streamId: sg.upstreamSid, type: 'cancel' })); } catch(_) {} }
                }, STREAM_GRACE_MS);
              }
              return;
            }
            var ug = localUnaryToGroup.get(sid);
            if (ug) {
              localUnaryToGroup.delete(sid); ug.waiters.delete(sid);
              if (ug.waiters.size === 0) {
                cancelStagger(ug.upstreamSid);
                inflightUnary.delete(ug.key); upstreamToUnary.delete(ug.upstreamSid); pendingHash.delete(ug.upstreamSid);
                if (realReadyState() === OrigWS.OPEN) { try { origSend.call(raw, JSON.stringify({ streamId: ug.upstreamSid, type: 'cancel' })); } catch(_) {} }
              }
              return;
            }
          } else if (tp === 'start' && sid && msg.procedure) {
            var proc = procShortName(msg.procedure);
            if (!isReadOnlyProc(proc)) {
              if (proc === 'SetMendelFlagOverrides') {
                unaryMemo.forEach(function(_, mk) { if (mk.indexOf('GetMendelFlags|') === 0) unaryMemo.delete(mk); });
              } else {
                unaryMemo.clear();
              }
            }
            if (STREAM_PROCS[proc]) {
              var sk = makeCacheKey(proc, msg.payload), existing = streamGroups.get(sk);
              if (existing) {
                if (existing.graceTimer) { clearTimeout(existing.graceTimer); existing.graceTimer = null; }
                existing.subs.add(sid); localSubToStream.set(sid, existing);
                if (existing.lastFrame && !staggered.has(existing.upstreamSid)) {
                  var snapFrame = rewriteStreamId(existing.lastFrame, sid);
                  Promise.resolve().then(function() { if (realReadyState() !== OrigWS.CLOSED) dispatchEventToApp(makeMsgEvent(snapFrame)); });
                }
                return;
              }
              var ng = { key: sk, proc: proc, upstreamSid: sid, subs: new Set([sid]), lastFrame: '', graceTimer: null };
              streamGroups.set(sk, ng); upstreamToStream.set(sid, ng); localSubToStream.set(sid, ng);
              var cachedS = idbMem.get(sk);
              msg._agyCacheHash = (cachedS && cachedS.hash && cachedS.rawFrame) ? cachedS.hash : 'miss';
              return origSend.call(raw, JSON.stringify(msg));
            }
            if (UNARY_PROCS[proc]) {
              var uk = makeCacheKey(proc, msg.payload), memo = unaryMemo.get(uk);
              if (memo && (Date.now() - memo.at) < UNARY_PROCS[proc]) {
                var df = rewriteStreamId(memo.dataFrame, sid);
                var ef = memo.endFrame ? rewriteStreamId(memo.endFrame, sid) : JSON.stringify({ streamId: sid, type: 'end', statusCode: 200 });
                Promise.resolve().then(function() {
                  if (realReadyState() === OrigWS.CLOSED) return;
                  dispatchEventToApp(makeMsgEvent(df));
                  dispatchEventToApp(makeMsgEvent(ef));
                });
                return;
              }
              var inf = inflightUnary.get(uk);
              if (inf) { inf.waiters.add(sid); localUnaryToGroup.set(sid, inf); return; }
              var nu = { key: uk, proc: proc, upstreamSid: sid, waiters: new Set([sid]), dataFrame: '' };
              inflightUnary.set(uk, nu); upstreamToUnary.set(sid, nu); localUnaryToGroup.set(sid, nu);
              var cachedU = idbMem.get(uk);
              msg._agyCacheHash = (cachedU && cachedU.hash && cachedU.rawFrame) ? cachedU.hash : 'miss';
              return origSend.call(raw, JSON.stringify(msg));
            }
          }
        } catch(_) {}
      }
      return origSend.call(raw, data);
    };

    return raw;
  }

  AgyWebSocket.CONNECTING = OrigWS.CONNECTING;
  AgyWebSocket.OPEN = OrigWS.OPEN;
  AgyWebSocket.CLOSING = OrigWS.CLOSING;
  AgyWebSocket.CLOSED = OrigWS.CLOSED;
  AgyWebSocket.prototype = OrigWS.prototype;
  try { window.WebSocket = AgyWebSocket; } catch(_) {}
})();`
}

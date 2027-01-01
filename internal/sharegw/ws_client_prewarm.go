package sharegw

// buildWSPrewarmHelperJS returns the IIFE-internal helper snippet that starts a
// one-shot parallel /connect-websocket connection during Server Mode boot so the
// TCP/TLS/WS handshake overlaps with main.js CPU evaluation.
func buildWSPrewarmHelperJS() string {
	return `
  var prewarmWS = null, prewarmURL = '', prewarmState = 'idle', prewarmBuf = [], prewarmTimer = null, prewarmUsed = false;
  function closePrewarm() {
    if (prewarmTimer) { clearTimeout(prewarmTimer); prewarmTimer = null; }
    var ws = prewarmWS; prewarmWS = null; prewarmBuf.length = 0; prewarmState = 'done';
    if (ws && (ws.readyState === OrigWS.CONNECTING || ws.readyState === OrigWS.OPEN)) {
      try { ws.close(1000, 'prewarm unused'); } catch(_) {}
    }
  }
  (function startPrewarm() {
    try {
      if (prewarmUsed || (typeof document !== 'undefined' && document.visibilityState === 'hidden')) return;
      var p = (window.location && window.location.pathname) || '/';
      if (p === '/_auth/login' || p.indexOf('/_auth/') === 0) return;
      var hasCsrf = false;
      try { hasCsrf = typeof localStorage !== 'undefined' && !!localStorage.getItem('agy_session_csrf_token'); } catch(_) {}
      if (!hasCsrf) return;
      var proto = (window.location && window.location.protocol === 'https:') ? 'wss:' : 'ws:';
      prewarmURL = proto + '//' + window.location.host + '/connect-websocket';
      var ws = new OrigWS(prewarmURL);
      prewarmWS = ws; prewarmState = 'connecting';
      ws.addEventListener('open', function() { if (prewarmWS === ws) prewarmState = 'open'; });
      ws.addEventListener('message', function(ev) { if (prewarmWS === ws && prewarmBuf.length < 32) prewarmBuf.push(ev); });
      ws.addEventListener('error', function() { if (prewarmWS === ws) { prewarmWS = null; prewarmState = 'dead'; prewarmBuf.length = 0; } });
      ws.addEventListener('close', function() { if (prewarmWS === ws) { prewarmWS = null; prewarmState = 'dead'; prewarmBuf.length = 0; } });
      prewarmTimer = setTimeout(closePrewarm, PREWARM_TTL_MS);
      if (typeof window.addEventListener === 'function') {
        window.addEventListener('pagehide', closePrewarm, { once: true });
        window.addEventListener('beforeunload', closePrewarm, { once: true });
      }
    } catch(_) { prewarmWS = null; prewarmState = 'dead'; }
  })();
  function claimOrCreateConnectWS(url, protocols) {
    var normURL = normalizeWSURL(url);
    if (!prewarmUsed && prewarmWS && protocols === undefined && normURL === prewarmURL &&
        (prewarmState === 'connecting' || prewarmState === 'open') &&
        (prewarmWS.readyState === OrigWS.CONNECTING || prewarmWS.readyState === OrigWS.OPEN)) {
      var claimed = prewarmWS;
      var wasOpen = (claimed.readyState === OrigWS.OPEN);
      var buf = prewarmBuf.slice();
      prewarmWS = null; prewarmBuf.length = 0; prewarmState = 'claimed'; prewarmUsed = true;
      if (prewarmTimer) { clearTimeout(prewarmTimer); prewarmTimer = null; }
      return { raw: claimed, wasAlreadyOpen: wasOpen, preBuffered: buf };
    }
    if (!prewarmUsed && prewarmWS) { prewarmUsed = true; closePrewarm(); }
    return { raw: protocols !== undefined ? new OrigWS(url, protocols) : new OrigWS(url), wasAlreadyOpen: false, preBuffered: [] };
  }`
}

package sharegw

// buildInlineBootSkeletonHTML returns a zero-flash, theme-aware native app skeleton
// injected directly inside <body> so mobile First Paint happens at 0ms before main.js parses.
func buildInlineBootSkeletonHTML() string {
	ver := pwaIconVersion()
	return `<style id="agy-boot-splash-css">` +
		`#agy-boot-splash{position:fixed;inset:0;z-index:2147483000;display:flex;flex-direction:column;justify-content:space-between;background:#121317;color:#e4e4e7;padding:max(12px,env(safe-area-inset-top,12px)) 16px max(16px,env(safe-area-inset-bottom,16px));box-sizing:border-box;transition:opacity 150ms ease;pointer-events:none;font-family:system-ui,-apple-system,sans-serif}` +
		`@media (prefers-color-scheme:light){#agy-boot-splash:not([data-theme="dark"]){background:#ffffff;color:#18181b}}` +
		`#agy-boot-splash[data-theme="light"]{background:#ffffff;color:#18181b}` +
		`#agy-boot-splash .agy-sk-bar{display:flex;align-items:center;justify-content:space-between;height:36px}` +
		`#agy-boot-splash .agy-sk-pill{height:12px;border-radius:999px;background:currentColor;opacity:.09;animation:agySkPulse 1.35s ease-in-out infinite}` +
		`#agy-boot-splash .agy-sk-mid{display:flex;flex-direction:column;align-items:center;justify-content:center;gap:14px;flex:1}` +
		`#agy-boot-splash .agy-sk-logo{width:52px;height:52px;border-radius:13px;object-fit:contain}` +
		`#agy-boot-splash .agy-sk-lines{width:min(320px,82vw);display:flex;flex-direction:column;gap:9px}` +
		`#agy-boot-splash .agy-sk-comp{width:min(560px,100%);height:48px;margin:0 auto;border-radius:16px;background:currentColor;opacity:.07;animation:agySkPulse 1.35s ease-in-out infinite}` +
		`@keyframes agySkPulse{0%,100%{opacity:.06}50%{opacity:.14}}` +
		`@media (prefers-reduced-motion:reduce){#agy-boot-splash,#agy-boot-splash .agy-sk-pill,#agy-boot-splash .agy-sk-comp{animation:none!important;transition:none!important}}` +
		`</style>` +
		`<div id="agy-boot-splash" aria-hidden="true">` +
		`<div class="agy-sk-bar"><span class="agy-sk-pill" style="width:76px;height:26px;border-radius:8px"></span><span class="agy-sk-pill" style="width:28px;height:28px;border-radius:9px"></span></div>` +
		`<div class="agy-sk-mid"><img class="agy-sk-logo" src="/_suite/favicon.png?v=` + ver + `" alt="" width="52" height="52"/><div class="agy-sk-lines"><span class="agy-sk-pill" style="width:72%"></span><span class="agy-sk-pill" style="width:100%"></span><span class="agy-sk-pill" style="width:56%"></span></div></div>` +
		`<div class="agy-sk-comp"></div>` +
		`</div>`
}

// buildBootSplashJS coordinates fade-out of the inline boot skeleton once #root mounts cleanly.
func buildBootSplashJS() string {
	ver := pwaIconVersion()
	return `
(function(){
  if (typeof document === 'undefined' || typeof window === 'undefined') return;
  function syncTheme(ov) {
    try {
      var pref = localStorage.getItem('agy_turbo_theme') || localStorage.getItem('theme') || '';
      if (pref === 'light' || pref === 'dark') ov.setAttribute('data-theme', pref);
    } catch(_) {}
  }
  function attachSplash() {
    var root = document.getElementById('root');
    var ov = document.getElementById('agy-boot-splash');
    if (root && root.childElementCount > 0) {
      if (ov) { try { ov.remove(); } catch(_) {} }
      var st0 = document.getElementById('agy-boot-splash-css');
      if (st0) { try { st0.remove(); } catch(_) {} }
      return;
    }
    if (!ov && document.body) {
      ov = document.createElement('div');
      ov.id = 'agy-boot-splash';
      ov.style.cssText = 'position:fixed;inset:0;z-index:2147483000;display:flex;align-items:center;justify-content:center;background:#121317;transition:opacity 150ms ease;pointer-events:none;';
      var img = document.createElement('img');
      img.src = '/_suite/favicon.png?v=` + ver + `';
      img.alt = 'Antigravity';
      img.width = 52;
      img.height = 52;
      img.style.cssText = 'width:52px;height:52px;object-fit:contain;border-radius:13px;';
      ov.appendChild(img);
      document.body.appendChild(ov);
    }
    if (!ov) return;
    syncTheme(ov);
    var cleared = false;
    function done() {
      if (cleared) return;
      cleared = true;
      ov.style.opacity = '0';
      setTimeout(function(){
        try { ov.remove(); } catch(_) {}
        var st = document.getElementById('agy-boot-splash-css');
        if (st) { try { st.remove(); } catch(_) {} }
      }, 170);
    }
    if (root && typeof MutationObserver !== 'undefined') {
      var obs = new MutationObserver(function(){
        if (root.childElementCount > 0) { obs.disconnect(); done(); }
      });
      obs.observe(root, { childList: true });
    }
    setTimeout(done, 7000);
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', attachSplash, { once: true });
  else attachSplash();
})();`
}

func buildNotifClientHelpersJS() string {
	return `
  function b64uToUint8(b64u) {
    var pad = '='.repeat((4 - b64u.length % 4) % 4);
    var b64 = (b64u + pad).replace(/-/g, '+').replace(/_/g, '/');
    var raw = atob(b64);
    var out = new Uint8Array(raw.length);
    for (var i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
    return out;
  }
  function bufToB64u(buf) {
    var bytes = new Uint8Array(buf);
    var bin = '';
    for (var i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
    return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }
  function makeBellSvg(active) {
    var ns = 'http://www.w3.org/2000/svg';
    var svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('width', '14');
    svg.setAttribute('height', '14');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('fill', 'none');
    svg.setAttribute('stroke', 'currentColor');
    svg.setAttribute('stroke-width', '1.85');
    svg.setAttribute('stroke-linecap', 'round');
    svg.setAttribute('stroke-linejoin', 'round');
    svg.setAttribute('aria-hidden', 'true');
    var p1 = document.createElementNS(ns, 'path');
    p1.setAttribute('d', 'M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9');
    var p2 = document.createElementNS(ns, 'path');
    p2.setAttribute('d', 'M13.73 21a2 2 0 0 1-3.46 0');
    svg.appendChild(p1);
    svg.appendChild(p2);
    if (!active) {
      var slash = document.createElementNS(ns, 'line');
      slash.setAttribute('x1', '2');
      slash.setAttribute('y1', '2');
      slash.setAttribute('x2', '22');
      slash.setAttribute('y2', '22');
      svg.appendChild(slash);
    }
    return svg;
  }`
}

func buildNotifControllerJS() string {
	return `
  window.__agyNotifController = {
    getState: function() {
      var perm = ('Notification' in window) ? Notification.permission : 'unsupported';
      var devSilent = curEndpoint && srvSettings.hasDeviceSub ? Boolean(srvSettings.deviceSilent) : readLocalSilent();
      return { permission: perm, pushOn: perm === 'granted' && !srvSettings.deviceMuted, silent: devSilent, inAppSound: inAppSoundAllowed };
    },
    togglePush: function(next) {
      if (next && ('Notification' in window) && Notification.permission !== 'granted') {
        return Notification.requestPermission().then(function(p){ if (p === 'granted') return syncPushSubscription(); }).then(renderQuickUI);
      }
      if (!curEndpoint) {
        return syncPushSubscription().then(function(){ if (curEndpoint) return postSettings({ deviceMuted: !next }); renderQuickUI(); });
      }
      return postSettings({ deviceMuted: !next });
    },
    toggleSilent: function(next) {
      saveLocalSilent(next);
      srvSettings.deviceSilent = next;
      if (curEndpoint) return postSettings({ deviceSilent: next });
      renderQuickUI();
      return Promise.resolve();
    },
    toggleInAppSound: function(next) {
      inAppSoundAllowed = Boolean(next);
      try { localStorage.setItem(SOUND_LS_KEY, inAppSoundAllowed ? '1' : '0'); } catch (_) {}
      renderQuickUI();
    },
    requestAllow: function() {
      if (!('Notification' in window)) return Promise.resolve();
      return Notification.requestPermission().then(function(p){ if (p === 'granted') return syncPushSubscription(); }).then(renderQuickUI);
    },
    sendTest: function() {
      var prep = curEndpoint ? Promise.resolve() : syncPushSubscription();
      return prep.then(function(){
        if (!curEndpoint) return false;
        return fetch('/api/server/push/test', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ endpoint: curEndpoint })
        }).then(function(r){ return Boolean(r && r.ok); });
      }).catch(function(){ return false; });
    },
    refresh: function() {
      if (('Notification' in window) && Notification.permission === 'granted' && !curEndpoint) return syncPushSubscription();
      return loadSettings();
    }
  };`
}

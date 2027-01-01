package sharegw

// buildInlineBootSkeletonHTML returns a zero-flash, theme-aware native Antigravity skeleton
// injected directly inside <body> alongside a synchronous 0ms theme-color & surface sync script.
func buildInlineBootSkeletonHTML() string {
	return `<style id="agy-boot-splash-css">` +
		`#agy-boot-splash{position:fixed;inset:0;z-index:2147483000;display:flex;flex-direction:column;background:#ffffff;color:#18181b;transition:opacity 140ms ease;pointer-events:none;font-family:system-ui,-apple-system,sans-serif;box-sizing:border-box}` +
		`@media (prefers-color-scheme:dark){#agy-boot-splash:not([data-theme="light"]){background:#121317;color:#e4e4e7}}` +
		`#agy-boot-splash[data-theme="dark"]{background:#121317;color:#e4e4e7}` +
		`#agy-boot-splash[data-theme="light"]{background:#ffffff;color:#18181b}` +
		`#agy-boot-splash .agy-sk-top{display:flex;align-items:center;justify-content:space-between;height:52px;padding:env(safe-area-inset-top,0px) 16px 0;border-bottom:1px solid rgba(127,127,127,.12);flex-shrink:0}` +
		`#agy-boot-splash .agy-sk-icons{display:flex;align-items:center;gap:14px}` +
		`#agy-boot-splash .agy-sk-dot{width:20px;height:20px;border-radius:999px;background:linear-gradient(90deg,rgba(127,127,127,.07) 25%,rgba(127,127,127,.14) 50%,rgba(127,127,127,.07) 75%);background-size:200% 100%;animation:agySkShimmer 1.5s linear infinite}` +
		`#agy-boot-splash .agy-sk-list{flex:1;padding:18px 18px 12px;display:flex;flex-direction:column;gap:18px;overflow:hidden}` +
		`#agy-boot-splash .agy-sk-row{display:flex;align-items:center;justify-content:space-between;gap:14px}` +
		`#agy-boot-splash .agy-sk-bar{height:13px;border-radius:7px;background:linear-gradient(90deg,rgba(127,127,127,.06) 25%,rgba(127,127,127,.13) 50%,rgba(127,127,127,.06) 75%);background-size:200% 100%;animation:agySkShimmer 1.5s linear infinite}` +
		`#agy-boot-splash .agy-sk-foot{padding:8px 12px max(12px,env(safe-area-inset-bottom,12px));flex-shrink:0}` +
		`#agy-boot-splash .agy-sk-box{max-width:680px;height:78px;margin:0 auto;border-radius:20px;border:1px solid rgba(127,127,127,.18);background:rgba(127,127,127,.03);display:flex;flex-direction:column;justify-content:space-between;padding:14px 16px;box-sizing:border-box}` +
		`@keyframes agySkShimmer{0%{background-position:200% 0}100%{background-position:-200% 0}}` +
		`@media (prefers-reduced-motion:reduce){#agy-boot-splash,#agy-boot-splash .agy-sk-bar,#agy-boot-splash .agy-sk-dot{animation:none!important;transition:none!important}}` +
		`</style>` +
		`<div id="agy-boot-splash" aria-hidden="true">` +
		`<div class="agy-sk-top"><svg width="22" height="22" viewBox="0 0 24 24" fill="none" aria-hidden="true"><path d="M12 3.2c1.1 0 2 .6 2.5 1.7l5.3 13.6c.4 1-.4 2-1.4 1.8-2.4-.5-4.3-2.6-6.4-2.6s-4 2.1-6.4 2.6c-1 .2-1.8-.8-1.4-1.8L9.5 4.9C10 3.8 10.9 3.2 12 3.2z" fill="url(#agySkG)"/><defs><linearGradient id="agySkG" x1="4" y1="20" x2="20" y2="4" gradientUnits="userSpaceOnUse"><stop stop-color="#4285F4"/><stop offset="0.55" stop-color="#34A853"/><stop offset="1" stop-color="#FBBC05"/></linearGradient></defs></svg><div class="agy-sk-icons"><span class="agy-sk-dot"></span><span class="agy-sk-dot"></span></div></div>` +
		`<div class="agy-sk-list">` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:42%;height:11px;opacity:.7"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:62%"></span><span class="agy-sk-bar" style="width:26px;height:11px;opacity:.6"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:48%"></span><span class="agy-sk-bar" style="width:24px;height:11px;opacity:.6"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:74%"></span><span class="agy-sk-bar" style="width:28px;height:11px;opacity:.6"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:56%"></span><span class="agy-sk-bar" style="width:22px;height:11px;opacity:.6"></span></div>` +
		`</div>` +
		`<div class="agy-sk-foot"><div class="agy-sk-box"><span class="agy-sk-bar" style="width:52%;height:12px"></span><span class="agy-sk-bar" style="width:36%;height:11px;opacity:.7"></span></div></div>` +
		`</div>` +
		`<script>(function(){try{var ov=document.getElementById('agy-boot-splash');var t=localStorage.getItem('agy_pwa_theme')||localStorage.getItem('agy_turbo_theme')||'';var bg=localStorage.getItem('agy_pwa_bg')||'';if(!t&&window.matchMedia)t=window.matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light';if(ov&&(t==='light'||t==='dark'))ov.setAttribute('data-theme',t);if(ov&&bg&&/^#[0-9a-fA-F]{6}$/.test(bg))ov.style.background=bg;var col=(bg&&/^#[0-9a-fA-F]{6}$/.test(bg))?bg:(t==='dark'?'#121317':'#ffffff');var ms=document.querySelectorAll('meta[name="theme-color"]');if(ms.length){ms[0].removeAttribute('media');ms[0].setAttribute('content',col);for(var i=1;i<ms.length;i++)ms[i].remove();}}catch(_){}})();</script>`
}

// buildBootSplashJS coordinates fade-out of the inline boot skeleton once #root mounts cleanly.
func buildBootSplashJS() string {
	return `
(function(){
  if (typeof document === 'undefined' || typeof window === 'undefined') return;
  function attachSplash() {
    var root = document.getElementById('root');
    var ov = document.getElementById('agy-boot-splash');
    if (root && root.childElementCount > 0) {
      if (ov) { try { ov.remove(); } catch(_) {} }
      var st0 = document.getElementById('agy-boot-splash-css');
      if (st0) { try { st0.remove(); } catch(_) {} }
      return;
    }
    if (!ov) return;
    var cleared = false;
    function done() {
      if (cleared) return;
      cleared = true;
      ov.style.opacity = '0';
      setTimeout(function(){
        try { ov.remove(); } catch(_) {}
        var st = document.getElementById('agy-boot-splash-css');
        if (st) { try { st.remove(); } catch(_) {} }
      }, 160);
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

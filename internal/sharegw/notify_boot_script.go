package sharegw

// buildInlineBootSkeletonHTML returns a zero-flash, responsive (mobile 1-col / desktop 2-col)
// theme-aware native Antigravity skeleton injected inside <body>.
func buildInlineBootSkeletonHTML() string {
	return `<style id="agy-boot-splash-css">` +
		`#agy-boot-splash{position:fixed;inset:0;z-index:2147483000;display:flex;flex-direction:row;background:#ffffff;color:#18181b;transition:opacity 140ms ease;pointer-events:none;font-family:system-ui,-apple-system,sans-serif;box-sizing:border-box}` +
		`@media (prefers-color-scheme:dark){#agy-boot-splash:not([data-theme="light"]){background:#121317;color:#e4e4e7}}` +
		`#agy-boot-splash[data-theme="dark"]{background:#121317;color:#e4e4e7}` +
		`#agy-boot-splash[data-theme="light"]{background:#ffffff;color:#18181b}` +
		`#agy-boot-splash .agy-sk-side{display:none;width:260px;flex-shrink:0;border-right:1px solid rgba(127,127,127,.12);padding:14px 14px 16px;flex-direction:column;gap:14px;box-sizing:border-box;background:rgba(127,127,127,.025)}` +
		`#agy-boot-splash .agy-sk-main{flex:1;min-width:0;display:flex;flex-direction:column;height:100%;box-sizing:border-box}` +
		`#agy-boot-splash .agy-sk-top{display:flex;align-items:center;justify-content:space-between;height:52px;padding:env(safe-area-inset-top,0px) 16px 0;border-bottom:1px solid rgba(127,127,127,.12);flex-shrink:0}` +
		`#agy-boot-splash .agy-sk-icons{display:flex;align-items:center;gap:14px}` +
		`#agy-boot-splash .agy-sk-dot{width:20px;height:20px;border-radius:999px;background:linear-gradient(90deg,rgba(127,127,127,.07) 25%,rgba(127,127,127,.14) 50%,rgba(127,127,127,.07) 75%);background-size:200% 100%;animation:agySkShimmer 1.5s linear infinite}` +
		`#agy-boot-splash .agy-sk-list{flex:1;padding:18px 18px 12px;display:flex;flex-direction:column;gap:18px;overflow:hidden}` +
		`#agy-boot-splash .agy-sk-hero{display:none;flex:1;align-items:center;justify-content:center;flex-direction:column;gap:22px;padding:24px}` +
		`#agy-boot-splash .agy-sk-row{display:flex;align-items:center;justify-content:space-between;gap:14px}` +
		`#agy-boot-splash .agy-sk-bar{height:13px;border-radius:7px;background:linear-gradient(90deg,rgba(127,127,127,.06) 25%,rgba(127,127,127,.13) 50%,rgba(127,127,127,.06) 75%);background-size:200% 100%;animation:agySkShimmer 1.5s linear infinite}` +
		`#agy-boot-splash .agy-sk-foot{padding:8px 12px max(12px,env(safe-area-inset-bottom,12px));flex-shrink:0}` +
		`#agy-boot-splash .agy-sk-box{width:100%;max-width:680px;height:78px;margin:0 auto;border-radius:20px;border:1px solid rgba(127,127,127,.18);background:rgba(127,127,127,.03);display:flex;flex-direction:column;justify-content:space-between;padding:14px 16px;box-sizing:border-box}` +
		`@media (min-width:769px){#agy-boot-splash .agy-sk-side{display:flex}#agy-boot-splash .agy-sk-list,#agy-boot-splash .agy-sk-foot{display:none}#agy-boot-splash .agy-sk-hero{display:flex}#agy-boot-splash .agy-sk-top{border-bottom-color:transparent}}` +
		`@keyframes agySkShimmer{0%{background-position:200% 0}100%{background-position:-200% 0}}` +
		`@media (prefers-reduced-motion:reduce){#agy-boot-splash,#agy-boot-splash .agy-sk-bar,#agy-boot-splash .agy-sk-dot{animation:none!important;transition:none!important}}` +
		`</style>` +
		`<div id="agy-boot-splash" aria-hidden="true">` +
		`<div class="agy-sk-side">` +
		`<div class="agy-sk-row" style="height:28px;margin-bottom:4px"><span class="agy-sk-bar" style="width:26px;height:20px;border-radius:6px"></span><span class="agy-sk-dot"></span></div>` +
		`<span class="agy-sk-bar" style="width:54%;height:11px;opacity:.7"></span>` +
		`<span class="agy-sk-bar" style="width:46%;height:11px;opacity:.6"></span>` +
		`<div style="height:8px"></div>` +
		`<span class="agy-sk-bar" style="width:36%;height:10px;opacity:.5"></span>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:78%"></span><span class="agy-sk-bar" style="width:20px;height:10px;opacity:.5"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:62%"></span><span class="agy-sk-bar" style="width:20px;height:10px;opacity:.5"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:84%"></span><span class="agy-sk-bar" style="width:20px;height:10px;opacity:.5"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:70%"></span><span class="agy-sk-bar" style="width:20px;height:10px;opacity:.5"></span></div>` +
		`</div>` +
		`<div class="agy-sk-main">` +
		`<div class="agy-sk-top"><span class="agy-sk-bar" style="width:28px;height:20px;border-radius:6px"></span><div class="agy-sk-icons"><span class="agy-sk-dot"></span><span class="agy-sk-dot"></span></div></div>` +
		`<div class="agy-sk-list">` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:42%;height:11px;opacity:.7"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:62%"></span><span class="agy-sk-bar" style="width:26px;height:11px;opacity:.6"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:48%"></span><span class="agy-sk-bar" style="width:24px;height:11px;opacity:.6"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:74%"></span><span class="agy-sk-bar" style="width:28px;height:11px;opacity:.6"></span></div>` +
		`<div class="agy-sk-row"><span class="agy-sk-bar" style="width:56%"></span><span class="agy-sk-bar" style="width:22px;height:11px;opacity:.6"></span></div>` +
		`</div>` +
		`<div class="agy-sk-hero">` +
		`<span class="agy-sk-bar" style="width:240px;height:22px;border-radius:10px;opacity:.75"></span>` +
		`<div class="agy-sk-box" style="height:96px"><span class="agy-sk-bar" style="width:48%;height:13px"></span><div class="agy-sk-row"><span class="agy-sk-bar" style="width:140px;height:12px;opacity:.65"></span><span class="agy-sk-dot" style="width:28px;height:28px"></span></div></div>` +
		`</div>` +
		`<div class="agy-sk-foot"><div class="agy-sk-box"><span class="agy-sk-bar" style="width:52%;height:12px"></span><span class="agy-sk-bar" style="width:36%;height:11px;opacity:.7"></span></div></div>` +
		`</div>` +
		`</div>` +
		`<script>(function(){try{var ov=document.getElementById('agy-boot-splash');var t=localStorage.getItem('agy_pwa_theme')||localStorage.getItem('agy_turbo_theme')||'';var bg=localStorage.getItem('agy_pwa_bg')||'';if(!t&&window.matchMedia)t=window.matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light';if(ov&&(t==='light'||t==='dark'))ov.setAttribute('data-theme',t);if(ov&&bg&&/^#[0-9a-fA-F]{6}$/.test(bg))ov.style.background=bg;var col=(bg&&/^#[0-9a-fA-F]{6}$/.test(bg))?bg:(t==='dark'?'#121317':'#ffffff');var m=document.getElementById('agy-theme-color')||document.querySelector('meta[name="theme-color"]');if(m&&m.getAttribute('content')!==col)m.setAttribute('content',col);}catch(_){}})();</script>`
}

// buildBootSplashJS coordinates fade-out of the inline boot skeleton once #root mounts meaningful UI.
func buildBootSplashJS() string {
	return `
(function(){
  if (typeof document === 'undefined' || typeof window === 'undefined') return;
  function hasMeaningfulUI(root) {
    if (!root || root.childElementCount === 0) return false;
    try {
      if (root.querySelector('textarea, [contenteditable="true"], [data-testid="conversation-row-sidebar"], [data-testid="onboarding-switch-to-auth-code"], [data-testid="onboarding-copy-sign-in-link"], [data-testid="onboarding-auth-code-panel"]')) {
        return true;
      }
      var txt = (root.textContent || '').replace(/\s+/g, ' ').trim();
      return txt.length > 60;
    } catch(_) {
      return root.childElementCount > 0;
    }
  }
  function attachSplash() {
    var root = document.getElementById('root');
    var ov = document.getElementById('agy-boot-splash');
    if (hasMeaningfulUI(root)) {
      if (ov) { try { ov.remove(); } catch(_) {} }
      var st0 = document.getElementById('agy-boot-splash-css');
      if (st0) { try { st0.remove(); } catch(_) {} }
      return;
    }
    if (!ov) return;
    var cleared = false;
    var obs = null;
    var chkTid = null;
    var maxTid = null;
    function done() {
      if (cleared) return;
      cleared = true;
      if (obs) { try { obs.disconnect(); } catch(_) {} obs = null; }
      if (chkTid) { clearTimeout(chkTid); chkTid = null; }
      if (maxTid) { clearTimeout(maxTid); maxTid = null; }
      ov.style.opacity = '0';
      setTimeout(function(){
        try { ov.remove(); } catch(_) {}
        var st = document.getElementById('agy-boot-splash-css');
        if (st) { try { st.remove(); } catch(_) {} }
      }, 160);
    }
    function scheduleCheck() {
      if (cleared || chkTid) return;
      chkTid = setTimeout(function(){
        chkTid = null;
        if (hasMeaningfulUI(root)) done();
      }, 50);
    }
    if (root && typeof MutationObserver !== 'undefined') {
      obs = new MutationObserver(scheduleCheck);
      obs.observe(root, { childList: true, subtree: true });
    }
    maxTid = setTimeout(done, 5500);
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

func buildPushBootSyncJS() string {
	return `
  var pushResyncAttempted = false;
  function clearUnreadBadge() {
    try { if (navigator.clearAppBadge) navigator.clearAppBadge().catch(function(){}); } catch (_) {}
    try {
      if (navigator.serviceWorker && navigator.serviceWorker.controller) {
        navigator.serviceWorker.controller.postMessage({ type: 'agy-clear-badge' });
      }
    } catch (_) {}
  }
  function openConversationWithoutReload(cascadeId, targetPath) {
    suppressSoundUntil = Date.now() + 4500;
    clearUnreadBadge();
    try { window.dispatchEvent(new Event('online')); } catch (_) {}
    if (!targetPath || window.location.pathname === targetPath) return;
    function tryClickRow() {
      if (cascadeId) {
        var sels = [
          'a[href*="' + cascadeId + '"]',
          '[data-conversation-id="' + cascadeId + '"]',
          '[data-cascade-id="' + cascadeId + '"]'
        ];
        for (var i = 0; i < sels.length; i++) {
          var el = document.querySelector(sels[i]);
          if (el && typeof el.click === 'function') { el.click(); return true; }
        }
      }
      return false;
    }
    if (!tryClickRow()) {
      try {
        window.history.pushState(window.history.state, '', targetPath);
        window.dispatchEvent(new PopStateEvent('popstate', { state: window.history.state }));
      } catch (_) {}
      setTimeout(function() {
        if (tryClickRow()) return;
        var rootEl = document.getElementById('root');
        if (!rootEl || rootEl.childElementCount === 0 || (cascadeId && window.location.pathname.indexOf(cascadeId) === -1)) {
          window.location.assign(targetPath);
        }
      }, 750);
    }
  }
  function clearPushSyncCache() {
    try {
      localStorage.removeItem('agy_push_sub_ts');
      localStorage.removeItem('agy_push_sub_ep');
      localStorage.removeItem('agy_push_vapid_tag');
    } catch(_) {}
  }
  function handleSettingsPushDrift(d) {
    if (!d || !d.ok) return;
    try {
      var savedTag = localStorage.getItem('agy_push_vapid_tag') || '';
      if (d.vapidTag && !savedTag) localStorage.setItem('agy_push_vapid_tag', d.vapidTag);
      var vapidChanged = Boolean(d.vapidTag && savedTag && d.vapidTag !== savedTag);
      var subMissingOnServer = Boolean(curEndpoint && !d.hasDeviceSub);
      if ((subMissingOnServer || vapidChanged) && !pushResyncAttempted && !syncing && ('Notification' in window) && Notification.permission === 'granted') {
        pushResyncAttempted = true;
        clearPushSyncCache();
        void syncPushSubscription();
      }
    } catch(_) {}
  }
  function bootSyncPush() {
    var prevTs = 0, prevEp = '';
    try {
      prevTs = Number(localStorage.getItem('agy_push_sub_ts') || '0');
      prevEp = localStorage.getItem('agy_push_sub_ep') || '';
    } catch(_) {}
    if (!prevEp || Date.now() - prevTs >= 21600000) return syncPushSubscription();
    // 0-network local PushManager check ensures OS/FCM endpoint rotation is caught immediately.
    return ensureSW().then(function(){
      return navigator.serviceWorker.ready;
    }).then(function(reg){
      if (!reg || !reg.pushManager || typeof reg.pushManager.getSubscription !== 'function') return null;
      return reg.pushManager.getSubscription();
    }).then(function(existing){
      if (!existing || existing.endpoint !== prevEp) {
        clearPushSyncCache();
        return syncPushSubscription();
      }
      curEndpoint = prevEp;
      hasPushSub = true;
      return loadSettings();
    }).catch(function(){
      return syncPushSubscription();
    });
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

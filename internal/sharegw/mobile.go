package sharegw

const mobileViewportMetaTag = `<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover, interactive-widget=resizes-content" />`

func buildMobileShellJS() string {
	return `
(function(){
  if (typeof document === 'undefined' || typeof window === 'undefined') return;
  function clearShellCache() {
    try {
      if (navigator.serviceWorker && navigator.serviceWorker.controller) {
        navigator.serviceWorker.controller.postMessage({ type: 'agy-clear-shell-cache' });
      }
      if (typeof caches !== 'undefined' && caches.keys) {
        caches.keys().then(function(ks){
          ks.forEach(function(k){ if (k.indexOf('agy-shell-') === 0) caches.delete(k).catch(function(){}); });
        }).catch(function(){});
      }
      try {
        localStorage.removeItem('agy_push_sub_ts');
        localStorage.removeItem('agy_push_sub_ep');
        localStorage.removeItem('agy_push_vapid_tag');
      } catch(_) {}
      try {
        if (typeof window.__AGY_CLEAR_RPC_CACHE__ === 'function') window.__AGY_CLEAR_RPC_CACHE__();
      } catch(_) {}
    } catch(_) {}
  }
  function rgbToHex(r, g, b) {
    function h(n) { var s = Math.max(0, Math.min(255, n | 0)).toString(16); return s.length < 2 ? '0' + s : s; }
    return '#' + h(r) + h(g) + h(b);
  }
  var colorCanvasCtx = null;
  function parseCssColorRGB(bg) {
    if (!bg || bg === 'transparent' || bg === 'rgba(0, 0, 0, 0)') return null;
    var m = bg.match(/rgba?\(\s*(\d+)[,\s]+(\d+)[,\s]+(\d+)(?:[,\s/]+([\d.]+))?/i);
    if (m) {
      if (m[4] !== undefined && Number(m[4]) < 0.2) return null;
      return [Number(m[1]), Number(m[2]), Number(m[3])];
    }
    // Tailwind v4 outputs oklch(...)/lab(...)/color(srgb ...); resolve via 1x1 canvas.
    try {
      if (!colorCanvasCtx && typeof document.createElement === 'function') {
        var cv = document.createElement('canvas');
        cv.width = 1; cv.height = 1;
        colorCanvasCtx = cv.getContext('2d', { willReadFrequently: true });
      }
      if (colorCanvasCtx) {
        colorCanvasCtx.clearRect(0, 0, 1, 1);
        colorCanvasCtx.fillStyle = bg;
        colorCanvasCtx.fillRect(0, 0, 1, 1);
        var px = colorCanvasCtx.getImageData(0, 0, 1, 1).data;
        if (px && px[3] >= 50) return [px[0], px[1], px[2]];
      }
    } catch(_) {}
    return null;
  }
  function sampleOpaqueBg(el) {
    if (!el || typeof window.getComputedStyle !== 'function') return null;
    return parseCssColorRGB(window.getComputedStyle(el).backgroundColor || '');
  }
  function applyThemeColorMeta(hex) {
    var metas = document.querySelectorAll('meta[name="theme-color"]');
    if (metas.length === 1 && !metas[0].hasAttribute('media') && metas[0].getAttribute('content') === hex) {
      return;
    }
    // Remove and re-insert so Chrome Android standalone PWAs always dispatch DidChangeThemeColor.
    for (var i = 0; i < metas.length; i++) metas[i].remove();
    if (document.head) {
      var fresh = document.createElement('meta');
      fresh.name = 'theme-color';
      fresh.id = 'agy-theme-color';
      fresh.content = hex;
      document.head.appendChild(fresh);
    }
  }
  function syncPwaThemeColor() {
    try {
      var root = document.getElementById('root');
      // Never overwrite <meta name="theme-color"> with an unmounted dark body while the boot skeleton is visible.
      if (!root || root.childElementCount === 0) return;
      var themeApplied = !!(document.body && (document.body.style.backgroundColor || document.body.hasAttribute('data-agy-theme')));
      var topbar = document.querySelector('header, [data-testid="titlebar"], [data-testid="sidebar-split"] > :last-child');
      var rgb = sampleOpaqueBg(topbar) || sampleOpaqueBg(document.body) || sampleOpaqueBg(root.firstElementChild) || sampleOpaqueBg(document.documentElement);
      var dark = false;
      var hex = '#ffffff';
      if (rgb) {
        hex = rgbToHex(rgb[0], rgb[1], rgb[2]);
        // Before Antigravity applyTheme() runs, compiled_tailwind :root defaults --background to #101010.
        if (!themeApplied && hex === '#101010') return;
        dark = ((rgb[0] * 299 + rgb[1] * 587 + rgb[2] * 114) / 1000) < 128;
      } else {
        if (!themeApplied) return;
        var de = document.documentElement;
        var cs = (de && de.style && de.style.colorScheme) || '';
        if (cs === 'dark' || (de && (de.classList.contains('dark') || de.getAttribute('data-theme') === 'dark'))) dark = true;
        else if (cs === 'light' || (de && (de.classList.contains('light') || de.getAttribute('data-theme') === 'light'))) dark = false;
        else dark = !!(window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
        hex = dark ? '#121317' : '#ffffff';
      }
      applyThemeColorMeta(hex);
      try {
        localStorage.setItem('agy_pwa_theme', dark ? 'dark' : 'light');
        localStorage.setItem('agy_pwa_bg', hex);
      } catch(_) {}
    } catch(_) {}
  }
  function bindThemeSync() {
    syncPwaThemeColor();
    setTimeout(syncPwaThemeColor, 350);
    setTimeout(syncPwaThemeColor, 1200);
    setTimeout(syncPwaThemeColor, 3000);
    if (typeof MutationObserver !== 'undefined') {
      var thTid = null;
      var sched = function() {
        if (thTid) return;
        thTid = setTimeout(function(){ thTid = null; syncPwaThemeColor(); }, 120);
      };
      var mo = new MutationObserver(sched);
      if (document.documentElement) mo.observe(document.documentElement, { attributes: true, attributeFilter: ['class', 'style', 'data-theme'] });
      if (document.body) mo.observe(document.body, { attributes: true, attributeFilter: ['class', 'style', 'data-theme', 'data-agy-theme'] });
      var rootEl = document.getElementById('root');
      if (rootEl) {
        var rmo = new MutationObserver(function(){
          if (rootEl.childElementCount > 0) { rmo.disconnect(); sched(); }
        });
        rmo.observe(rootEl, { childList: true });
      }
    }
    try {
      if (window.matchMedia) {
        var mq = window.matchMedia('(prefers-color-scheme: dark)');
        if (mq.addEventListener) mq.addEventListener('change', syncPwaThemeColor);
      }
    } catch(_) {}
  }
  function hapticTick() {
    try { if (navigator.vibrate) navigator.vibrate(8); } catch(_) {}
  }
  function setSidebarOpen(open) {
    if (open) document.documentElement.setAttribute('data-agy-mobile-sidebar', 'open');
    else document.documentElement.removeAttribute('data-agy-mobile-sidebar');
  }
  function setupDrawer() {
    if (!document.body) return;
    var split = document.querySelector('[data-testid="sidebar-split"]');
    if (!split || split.children.length < 2) return;
    if (!document.getElementById('agy-mobile-sb-backdrop')) {
      var bd = document.createElement('div');
      bd.id = 'agy-mobile-sb-backdrop';
      bd.addEventListener('click', function(){ setSidebarOpen(false); });
      document.body.appendChild(bd);
    }
    if (!document.getElementById('agy-mobile-sidebar-btn')) {
      var btn = document.createElement('button');
      btn.id = 'agy-mobile-sidebar-btn';
      btn.type = 'button';
      btn.setAttribute('aria-label', 'Toggle navigation sidebar');
      btn.textContent = '\u2630 Chats';
      btn.addEventListener('click', function(ev){
        ev.stopPropagation();
        var isOpen = document.documentElement.getAttribute('data-agy-mobile-sidebar') === 'open';
        setSidebarOpen(!isOpen);
        hapticTick();
      });
      document.body.appendChild(btn);
    }
    var sb = split.firstElementChild;
    if (sb && !sb.__agyMobileClickBound) {
      sb.__agyMobileClickBound = true;
      sb.addEventListener('click', function(ev){
        var tgt = ev.target && ev.target.closest ? ev.target.closest('a, [data-testid="conversation-row-sidebar"], button[data-testid="new-conversation-button"]') : null;
        if (tgt && window.innerWidth <= 768) {
          setTimeout(function(){ setSidebarOpen(false); }, 110);
        }
      });
    }
  }
  // Native-style edge swipe: swipe right from left edge (<=28px, skipping horizontal scrollables) to open, swipe left to close.
  var swX = 0, swY = 0, swMode = '';
  document.addEventListener('touchstart', function(ev){
    if ((window.innerWidth || 1024) > 768 || !ev.touches || ev.touches.length !== 1) { swMode = ''; return; }
    var split = document.querySelector('[data-testid="sidebar-split"]');
    if (!split || split.children.length < 2) { swMode = ''; return; }
    var t = ev.touches[0];
    var isOpen = document.documentElement.getAttribute('data-agy-mobile-sidebar') === 'open';
    if (!isOpen && t.clientX <= 28) {
      if (ev.target && ev.target.closest && ev.target.closest('pre, code, table')) { swMode = ''; return; }
      swX = t.clientX; swY = t.clientY; swMode = 'open';
    } else if (isOpen) {
      swX = t.clientX; swY = t.clientY; swMode = 'close';
    } else {
      swMode = '';
    }
  }, { passive: true });
  document.addEventListener('touchend', function(ev){
    if (!swMode || !ev.changedTouches || !ev.changedTouches[0]) { swMode = ''; return; }
    var t = ev.changedTouches[0];
    var dx = t.clientX - swX;
    var dy = t.clientY - swY;
    var mode = swMode;
    swMode = '';
    if (Math.abs(dx) < 48 || Math.abs(dx) < Math.abs(dy) * 1.4) return;
    if (mode === 'open' && dx > 48) { setSidebarOpen(true); hapticTick(); }
    else if (mode === 'close' && dx < -48) { setSidebarOpen(false); hapticTick(); }
  }, { passive: true });

  function isPageDarkSurface() {
    try {
      var rgb = sampleOpaqueBg(document.body) || sampleOpaqueBg(document.documentElement);
      if (rgb) return ((rgb[0] * 299 + rgb[1] * 587 + rgb[2] * 114) / 1000) < 128;
      var de = document.documentElement;
      var cs = (de && de.style && de.style.colorScheme) || '';
      if (cs === 'dark' || (de && (de.classList.contains('dark') || de.getAttribute('data-theme') === 'dark'))) return true;
      if (cs === 'light' || (de && (de.classList.contains('light') || de.getAttribute('data-theme') === 'light'))) return false;
      var saved = localStorage.getItem('agy_pwa_theme') || '';
      if (saved === 'dark') return true;
      if (saved === 'light') return false;
      return !!(window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
    } catch(_) { return false; }
  }
  function applyPillThemeClass(el) {
    if (!el) return;
    var dark = isPageDarkSurface();
    el.classList.toggle('agy-pill-dark', dark);
    el.classList.toggle('agy-pill-light', !dark);
  }
  function isUserActivelyBusy() {
    try {
      var ae = document.activeElement;
      if (ae && (ae.tagName === 'TEXTAREA' || ae.tagName === 'INPUT' || ae.isContentEditable)) {
        var val = (ae.value !== undefined ? ae.value : ae.textContent) || '';
        if (val.trim().length > 0 || ae.isContentEditable) return true;
      }
      var inputs = document.querySelectorAll('textarea, [contenteditable="true"][role="textbox"]');
      for (var i = 0; i < inputs.length; i++) {
        var txt = (inputs[i].value !== undefined ? inputs[i].value : inputs[i].textContent) || '';
        if (txt.trim().length > 0) return true;
      }
      if (document.querySelector('button[aria-label*="Stop" i], button[aria-label*="Cancel" i], [data-testid*="stop-button"]')) return true;
    } catch(_) {}
    return false;
  }
  function showReconnPill(show) {
    var existing = document.getElementById('agy-mobile-reconn-pill');
    if (!show) { if (existing) existing.remove(); return; }
    if (existing) { applyPillThemeClass(existing); return; }
    if (!document.body) return;
    var pill = document.createElement('div');
    pill.id = 'agy-mobile-reconn-pill';
    pill.setAttribute('role', 'status');
    pill.textContent = 'Reconnecting...';
    applyPillThemeClass(pill);
    document.body.appendChild(pill);
  }
  function showShellUpdatePill(ver) {
    if (!document.body) return;
    var existing = document.getElementById('agy-shell-update-pill');
    if (existing) { applyPillThemeClass(existing); return; }
    var pill = document.createElement('div');
    pill.id = 'agy-shell-update-pill';
    pill.setAttribute('role', 'status');
    applyPillThemeClass(pill);
    var dot = document.createElement('span');
    dot.className = 'agy-shell-upd-dot';
    dot.setAttribute('aria-hidden', 'true');
    var lbl = document.createElement('span');
    lbl.className = 'agy-shell-upd-lbl';
    lbl.textContent = 'New version available';
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'agy-shell-upd-act';
    btn.textContent = 'Refresh';
    btn.addEventListener('click', function(){ window.location.reload(); });
    var dis = document.createElement('button');
    dis.type = 'button';
    dis.className = 'agy-shell-upd-dis';
    dis.textContent = '\u2715';
    dis.setAttribute('aria-label', 'Dismiss update notice');
    dis.addEventListener('click', function(){
      try { if (ver) sessionStorage.setItem('agy_shell_dismissed_ver', String(ver)); } catch(_) {}
      pill.remove();
    });
    pill.appendChild(dot);
    pill.appendChild(lbl);
    pill.appendChild(btn);
    pill.appendChild(dis);
    document.body.appendChild(pill);
  }
  function showReconnectBar(msg, authExpired) {
    showReconnPill(false);
    if (!document.body) return;
    var existing = document.getElementById('agy-mobile-reconnect-bar');
    if (!existing) {
      existing = document.createElement('div');
      existing.id = 'agy-mobile-reconnect-bar';
      document.body.appendChild(existing);
    }
    applyPillThemeClass(existing);
    existing.textContent = '';
    var span = document.createElement('span');
    span.textContent = msg;
    existing.appendChild(span);
    var act = document.createElement('button');
    act.type = 'button';
    act.className = 'agy-reconn-act';
    act.textContent = authExpired ? 'Sign In' : 'Reload';
    act.addEventListener('click', function(){
      if (authExpired) { clearShellCache(); window.location.assign('/_auth/login'); }
      else window.location.reload();
    });
    existing.appendChild(act);
    var dis = document.createElement('button');
    dis.type = 'button';
    dis.className = 'agy-reconn-dis';
    dis.textContent = '\u2715';
    dis.setAttribute('aria-label', 'Dismiss');
    dis.addEventListener('click', function(){ existing.remove(); });
    existing.appendChild(dis);
  }
  function ensureLsSessionToken() {
    var hasTok = false;
    try { hasTok = !!localStorage.getItem('agy_session_csrf_token'); } catch(_) {}
    if (hasTok) return Promise.resolve(true);
    return fetch('/auth', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: '{}'
    }).then(function(r){ return r.ok ? r.json() : null; }).then(function(j){
      if (j && j.sessionToken) {
        try { localStorage.setItem('agy_session_csrf_token', j.sessionToken); } catch(_) {}
        try {
          window.__APP_CONFIG__ = window.__APP_CONFIG__ || {};
          window.__APP_CONFIG__.csrfToken = j.sessionToken;
        } catch(_) {}
        var rootEl = document.getElementById('root');
        if (!rootEl || rootEl.childElementCount === 0) window.location.reload();
        return true;
      }
      return false;
    }).catch(function(){ return false; });
  }
  function silentWakeProbe(attempt) {
    showReconnPill(true);
    fetch('/api/multi-account/state', { credentials: 'same-origin', cache: 'no-store' }).then(function(r){
      if (r.status === 401 || r.status === 403) {
        clearShellCache();
        showReconnectBar('Session expired while screen was locked. Sign in to reconnect.', true);
        return;
      }
      return ensureLsSessionToken().then(function(){
        showReconnPill(false);
        var old = document.getElementById('agy-mobile-reconnect-bar');
        if (old) old.remove();
        try { window.dispatchEvent(new Event('online')); } catch(_) {}
        try { window.dispatchEvent(new Event('focus')); } catch(_) {}
      });
    }).catch(function(){
      if (attempt < 1) {
        setTimeout(function(){ if (!document.hidden) silentWakeProbe(attempt + 1); }, 3000);
        return;
      }
      showReconnectBar('Connection interrupted while asleep. Tap Reload to reconnect.', false);
    });
  }
  var hiddenAt = 0;
  document.addEventListener('visibilitychange', function(){
    if (document.hidden) {
      hiddenAt = Date.now();
      return;
    }
    if (hiddenAt && Date.now() - hiddenAt > 8000) {
      hiddenAt = 0;
      silentWakeProbe(0);
    }
  });
  if ('serviceWorker' in navigator && navigator.serviceWorker) {
    navigator.serviceWorker.addEventListener('message', function(ev){
      var d = ev && ev.data;
      if (!d || typeof d !== 'object') return;
      if (d.type === 'agy-auth-expired') {
        clearShellCache();
        window.location.assign(d.url || '/_auth/login');
      } else if (d.type === 'agy-shell-updated') {
        var curShellVer = String(window.__AGY_SHELL_VER__ || '');
        var curAssetVer = String(window.__AGY_ASSET_VER__ || '');
        var nextShellVer = String(d.shellVer || '');
        var nextAssetVer = String(d.assetVer || '');
        var nextVer = nextShellVer || nextAssetVer || String(d.version || '');
        // Ignore false update broadcasts when this tab is already running the advertised version.
        if (nextShellVer && curShellVer && nextShellVer === curShellVer) return;
        if (!nextShellVer && nextAssetVer && curAssetVer && nextAssetVer === curAssetVer) return;
        try {
          if (nextVer && sessionStorage.getItem('agy_shell_dismissed_ver') === nextVer) return;
        } catch(_) {}
        var rootEl = document.getElementById('root');
        var justBooted = (typeof performance !== 'undefined' && performance.now) ? performance.now() < 12000 : false;
        var shouldAutoReload = (!rootEl || rootEl.childElementCount === 0) ||
          (justBooted && !isUserActivelyBusy() && (Boolean(d.lsRestarted) || d.source === 'shell-revalidate'));
        if (shouldAutoReload) {
          var lastVer = '';
          var lastReload = 0;
          try {
            lastVer = sessionStorage.getItem('agy_shell_auto_reload_ver') || '';
            lastReload = Number(sessionStorage.getItem('agy_shell_auto_reload_at') || '0');
          } catch(_) {}
          if ((nextVer && nextVer !== lastVer) || Date.now() - lastReload > 10000) {
            try {
              if (nextVer) sessionStorage.setItem('agy_shell_auto_reload_ver', nextVer);
              sessionStorage.setItem('agy_shell_auto_reload_at', String(Date.now()));
              localStorage.removeItem('agy_last_ls_tag');
              localStorage.removeItem('agy_last_boot_tok');
            } catch(_) {}
            window.location.reload();
            return;
          }
        }
        showShellUpdatePill(nextVer);
      }
    });
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', function(){ setupDrawer(); bindThemeSync(); });
  } else {
    setupDrawer();
    bindThemeSync();
  }
  var tries = 0;
  var tid = setInterval(function(){
    tries++;
    setupDrawer();
    if ((document.getElementById('agy-mobile-sidebar-btn') && tries > 4) || tries > 30) clearInterval(tid);
  }, 1000);
})();`
}

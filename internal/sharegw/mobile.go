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
  // Native-style edge swipe: swipe right from left edge (<=24px) to open sidebar, swipe left to close.
  var swX = 0, swY = 0, swMode = '';
  document.addEventListener('touchstart', function(ev){
    if ((window.innerWidth || 1024) > 768 || !ev.touches || ev.touches.length !== 1) { swMode = ''; return; }
    var split = document.querySelector('[data-testid="sidebar-split"]');
    if (!split || split.children.length < 2) { swMode = ''; return; }
    var t = ev.touches[0];
    var isOpen = document.documentElement.getAttribute('data-agy-mobile-sidebar') === 'open';
    if (!isOpen && t.clientX <= 24) {
      swX = t.clientX; swY = t.clientY; swMode = 'open';
    } else if (isOpen && t.clientX <= Math.min((window.innerWidth || 400) * 0.88, 340)) {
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

  function showReconnPill(show) {
    var existing = document.getElementById('agy-mobile-reconn-pill');
    if (!show) { if (existing) existing.remove(); return; }
    if (existing || !document.body) return;
    var pill = document.createElement('div');
    pill.id = 'agy-mobile-reconn-pill';
    pill.setAttribute('role', 'status');
    pill.textContent = 'Reconnecting...';
    document.body.appendChild(pill);
  }
  function showShellUpdatePill() {
    if (!document.body || document.getElementById('agy-shell-update-pill')) return;
    var pill = document.createElement('div');
    pill.id = 'agy-shell-update-pill';
    pill.setAttribute('role', 'status');
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'agy-shell-upd-act';
    btn.textContent = 'Update ready \u00b7 Refresh';
    btn.addEventListener('click', function(){ window.location.reload(); });
    var dis = document.createElement('button');
    dis.type = 'button';
    dis.className = 'agy-shell-upd-dis';
    dis.textContent = '\u2715';
    dis.setAttribute('aria-label', 'Dismiss update notice');
    dis.addEventListener('click', function(){ pill.remove(); });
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
    existing.textContent = '';
    var span = document.createElement('span');
    span.textContent = msg;
    existing.appendChild(span);
    var act = document.createElement('button');
    act.type = 'button';
    act.textContent = authExpired ? 'Sign In' : 'Reload';
    act.style.cssText = 'min-height:36px;padding:6px 14px;border-radius:7px;border:0;background:#2563eb;color:#fff;font-size:12.5px;font-weight:600;cursor:pointer;';
    act.addEventListener('click', function(){
      if (authExpired) { clearShellCache(); window.location.assign('/_auth/login'); }
      else window.location.reload();
    });
    existing.appendChild(act);
    var dis = document.createElement('button');
    dis.type = 'button';
    dis.textContent = '\u2715';
    dis.setAttribute('aria-label', 'Dismiss');
    dis.style.cssText = 'min-width:34px;min-height:34px;border-radius:7px;border:1px solid rgba(148,163,184,0.35);background:transparent;color:#cbd5e1;font-size:13px;cursor:pointer;';
    dis.addEventListener('click', function(){ existing.remove(); });
    existing.appendChild(dis);
  }
  function silentWakeProbe(attempt) {
    showReconnPill(true);
    fetch('/api/multi-account/state', { credentials: 'same-origin', cache: 'no-store' }).then(function(r){
      if (r.status === 401 || r.status === 403) {
        clearShellCache();
        showReconnectBar('Session expired while screen was locked. Sign in to reconnect.', true);
        return;
      }
      showReconnPill(false);
      var old = document.getElementById('agy-mobile-reconnect-bar');
      if (old) old.remove();
      try { window.dispatchEvent(new Event('online')); } catch(_) {}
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
    if (hiddenAt && Date.now() - hiddenAt > 12000) {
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
        showShellUpdatePill();
      }
    });
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', setupDrawer);
  } else {
    setupDrawer();
  }
  var tries = 0;
  var tid = setInterval(function(){
    tries++;
    setupDrawer();
    if ((document.getElementById('agy-mobile-sidebar-btn') && tries > 4) || tries > 30) clearInterval(tid);
  }, 1000);
})();`
}

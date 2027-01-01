package sharegw

import "encoding/json"

// buildMobileHeaderHubJS injects a lightweight topbar ⚡ Turbo trigger, lazy-loads
// /_suite/auto_updater.js on demand (saving ~352 KB on mobile cold boot), and provides
// an Antigravity-native mobile bottom sheet combining Turbo, Share, Notifications, and Sign Out.
func buildMobileHeaderHubJS(autoUpdaterURL string) string {
	rawURL, _ := json.Marshal(autoUpdaterURL)
	return `
(function(){
  if (typeof window === 'undefined' || typeof document === 'undefined') return;
  if (window.__AGY_MOBILE_HUB_INIT__) return;
  window.__AGY_MOBILE_HUB_INIT__ = true;

  var AUTO_URL = ` + string(rawURL) + `;
  var turboLoadPromise = null;
  var pendingOpenTab = null;

  function ensureTurboLoaded() {
    if (typeof window.__antigravityOpenUpdaterModal === 'function') {
      return Promise.resolve(window.__antigravityOpenUpdaterModal);
    }
    if (turboLoadPromise) return turboLoadPromise;
    turboLoadPromise = new Promise(function(resolve) {
      var existing = document.querySelector('script[data-agy-lazy-turbo="1"]');
      if (existing) {
        existing.addEventListener('load', function(){ resolve(window.__antigravityOpenUpdaterModal || null); }, { once: true });
        existing.addEventListener('error', function(){ turboLoadPromise = null; resolve(null); }, { once: true });
        return;
      }
      var s = document.createElement('script');
      s.src = AUTO_URL;
      s.async = true;
      s.dataset.agyLazyTurbo = '1';
      s.onload = function() {
        var fn = window.__antigravityOpenUpdaterModal || null;
        if (pendingOpenTab) {
          var det = pendingOpenTab;
          pendingOpenTab = null;
          setTimeout(function(){
            try { window.dispatchEvent(new CustomEvent('antigravity:open-turbo-tab', { detail: det })); } catch (_) {}
          }, 0);
        }
        resolve(fn);
      };
      s.onerror = function() { turboLoadPromise = null; resolve(null); };
      (document.head || document.documentElement).appendChild(s);
    });
    return turboLoadPromise;
  }
  window.__agyEnsureTurboLoaded = ensureTurboLoaded;

  window.addEventListener('antigravity:open-turbo-tab', function(ev) {
    if (typeof window.__antigravityOpenUpdaterModal === 'function') return;
    pendingOpenTab = (ev && ev.detail) || {};
    void ensureTurboLoaded();
  });

  function scheduleDesktopPreload() {
    if ((window.innerWidth || 1024) <= 640) return;
    var go = function() {
      if ((window.innerWidth || 1024) <= 640) return;
      void ensureTurboLoaded();
    };
    if (typeof window.requestIdleCallback === 'function') {
      window.requestIdleCallback(go, { timeout: 4500 });
    } else {
      setTimeout(go, 3200);
    }
  }
  if (document.readyState === 'complete') scheduleDesktopPreload();
  else window.addEventListener('load', scheduleDesktopPreload, { once: true });

  var NS = 'http://www.w3.org/2000/svg';
  function mkSvg(w, paths) {
    var svg = document.createElementNS(NS, 'svg');
    svg.setAttribute('width', String(w)); svg.setAttribute('height', String(w));
    svg.setAttribute('viewBox', '0 0 24 24'); svg.setAttribute('fill', 'none');
    svg.setAttribute('stroke', 'currentColor'); svg.setAttribute('stroke-width', '1.85');
    svg.setAttribute('stroke-linecap', 'round'); svg.setAttribute('stroke-linejoin', 'round');
    svg.setAttribute('aria-hidden', 'true'); svg.style.flexShrink = '0';
    for (var i = 0; i < paths.length; i++) {
      var node = document.createElementNS(NS, paths[i][0]), attrs = paths[i][1];
      for (var k in attrs) if (Object.prototype.hasOwnProperty.call(attrs, k)) node.setAttribute(k, attrs[k]);
      svg.appendChild(node);
    }
    return svg;
  }
  function boltSvg(sz) { return mkSvg(sz || 14, [['polygon', { points: '13 2 3 14 12 14 11 22 21 10 12 10 13 2', fill: 'currentColor', stroke: 'none' }]]); }
  function shareSvg() { return mkSvg(16, [['circle',{cx:'18',cy:'5',r:'3'}],['circle',{cx:'6',cy:'12',r:'3'}],['circle',{cx:'18',cy:'19',r:'3'}],['line',{x1:'8.59',y1:'13.51',x2:'15.42',y2:'17.49'}],['line',{x1:'15.41',y1:'6.51',x2:'8.59',y2:'10.49'}]]); }
  function chevSvg() { return mkSvg(15, [['polyline', { points: '9 18 15 12 9 6' }]]); }
  function logoutSvg() { return mkSvg(16, [['path',{d:'M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4'}],['polyline',{points:'16 17 21 12 16 7'}],['line',{x1:'21',y1:'12',x2:'9',y2:'12'}]]); }
  function mkEl(tag, cls, txt, css) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (txt) e.textContent = txt;
    if (css) e.style.cssText = css;
    return e;
  }

  function isDark() {
    try {
      var m = (window.getComputedStyle(document.body).backgroundColor || '').match(/\d+/g);
      if (m && m.length >= 3) return ((Number(m[0])*299 + Number(m[1])*587 + Number(m[2])*114)/1000) < 128;
    } catch (_) {}
    return !!(window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
  }

  var sheetBackdrop = null, sheetEl = null, signoutArmed = false, signoutTimer = null;

  function closeHubSheet() {
    signoutArmed = false;
    if (signoutTimer) { clearTimeout(signoutTimer); signoutTimer = null; }
    if (sheetBackdrop) sheetBackdrop.classList.remove('open');
    if (sheetEl) sheetEl.classList.remove('open');
    var bd = sheetBackdrop, sh = sheetEl;
    sheetBackdrop = null; sheetEl = null;
    setTimeout(function() { try { if (bd) bd.remove(); } catch (_) {} try { if (sh) sh.remove(); } catch (_) {} }, 280);
  }

  function renderHubSheetContent(sh) {
    if (!sh) return;
    var dark = isDark();
    sh.classList.toggle('agy-hub-dark', dark);
    sh.classList.toggle('agy-hub-light', !dark);
    var pri = dark ? '#3B82F6' : '#1A73E8';
    var mut = dark ? '#a1a1aa' : '#52525b';
    var brd = dark ? 'rgba(255,255,255,0.10)' : 'rgba(10,10,12,0.09)';
    var sec = dark ? 'rgba(255,255,255,0.07)' : 'rgba(10,10,12,0.05)';
    var errClr = dark ? '#f87171' : '#dc2626';
    sh.textContent = '';

    var handleBar = mkEl('div', 'agy-hub-handle-bar');
    handleBar.appendChild(mkEl('span', 'agy-hub-handle-pill'));
    sh.appendChild(handleBar);

    var hdr = mkEl('div', 'agy-hub-header');
    var hdrLeft = mkEl('div', '', '', 'display:flex;align-items:center;gap:8px;min-width:0;');
    hdrLeft.appendChild(boltSvg(15));
    hdrLeft.appendChild(mkEl('span', '', 'Antigravity Turbo', 'font-weight:600;font-size:14px;letter-spacing:-0.01em;'));
    hdr.appendChild(hdrLeft);

    var shareBadgeEl = document.getElementById('suite-share-count-badge');
    var shareBadgeTxt = (shareBadgeEl && shareBadgeEl.textContent || '').trim() || 'Srv';
    hdr.appendChild(mkEl('span', '', shareBadgeTxt, 'font-size:11px;font-weight:600;padding:2px 8px;border-radius:9999px;background:' + sec + ';color:' + mut + ';white-space:nowrap;'));
    sh.appendChild(hdr);

    var dragStartY = 0, dragY = 0;
    function bindDrag(el) {
      el.addEventListener('touchstart', function(ev) {
        if (!ev.touches || !ev.touches[0]) return;
        dragStartY = ev.touches[0].clientY; dragY = 0; sh.style.transition = 'none';
      }, { passive: true });
      el.addEventListener('touchmove', function(ev) {
        if (!dragStartY || !ev.touches || !ev.touches[0]) return;
        dragY = Math.max(0, ev.touches[0].clientY - dragStartY);
        sh.style.transform = 'translateY(' + dragY + 'px)';
      }, { passive: true });
      el.addEventListener('touchend', function() {
        sh.style.transition = '';
        if (dragY > 64) closeHubSheet(); else sh.style.transform = '';
        dragStartY = 0; dragY = 0;
      }, { passive: true });
    }
    bindDrag(handleBar); bindDrag(hdr);

    var body = mkEl('div', 'agy-hub-body');
    function makeActionRow(iconNode, title, sub, badgeTxt, hasDot, onClick) {
      var btn = mkEl('button', 'agy-hub-row'); btn.type = 'button';
      var icWrap = mkEl('span', 'agy-hub-row-icon'); icWrap.appendChild(iconNode);
      var mid = mkEl('span', 'agy-hub-row-mid');
      var t = mkEl('span', 'agy-hub-row-title', title); mid.appendChild(t);
      if (sub) mid.appendChild(mkEl('span', 'agy-hub-row-sub', sub));
      var right = mkEl('span', 'agy-hub-row-right');
      if (hasDot) right.appendChild(mkEl('span', '', '', 'width:7px;height:7px;border-radius:50%;background:' + pri + ';'));
      if (badgeTxt) right.appendChild(mkEl('span', '', badgeTxt, 'font-size:11px;font-weight:500;padding:2px 7px;border-radius:9999px;background:' + sec + ';color:' + mut + ';'));
      right.appendChild(chevSvg());
      btn.appendChild(icWrap); btn.appendChild(mid); btn.appendChild(right);
      btn.addEventListener('click', function(ev) { ev.stopPropagation(); onClick(btn, t); });
      return btn;
    }

    var turboBtnDom = document.getElementById('suite-turbo-topbar-btn');
    var hasUpdateDot = !!(turboBtnDom && turboBtnDom.classList && turboBtnDom.classList.contains('has-update'));
    body.appendChild(makeActionRow(
      boltSvg(16), 'Turbo Control Center', 'Accounts, patches, proxy & updates', hasUpdateDot ? 'Update' : '', hasUpdateDot,
      function(_b, tNode) {
        if (typeof window.__antigravityOpenUpdaterModal === 'function') { closeHubSheet(); window.__antigravityOpenUpdaterModal(); return; }
        tNode.textContent = 'Loading Turbo...';
        ensureTurboLoaded().then(function(fn) { closeHubSheet(); if (typeof fn === 'function') fn(); });
      }
    ));

    body.appendChild(makeActionRow(
      shareSvg(), 'Share & Server Mode', 'Manage links, sessions & remote access', shareBadgeTxt, false,
      function() {
        closeHubSheet();
        if (window.__antigravityShareController && typeof window.__antigravityShareController.openShare === 'function') {
          window.__antigravityShareController.openShare(); return;
        }
        var sb = document.getElementById('suite-share-topbar-btn');
        if (sb && typeof sb.click === 'function') sb.click();
      }
    ));

    var nc = window.__agyNotifController;
    if (nc && typeof nc.getState === 'function') {
      var ns = nc.getState();
      var secDiv = mkEl('div', 'agy-hub-section', '', 'border-top:1px solid ' + brd + ';');
      var secHdr = mkEl('div', '', '', 'display:flex;align-items:center;justify-content:space-between;margin-bottom:4px;');
      secHdr.appendChild(mkEl('span', '', 'Notifications & Sound', 'font-size:12px;font-weight:600;color:' + mut + ';'));
      secHdr.appendChild(mkEl('span', '', ns.permission || 'default', 'font-size:10.5px;padding:1px 7px;border-radius:9999px;background:' + sec + ';color:' + mut + ';'));
      secDiv.appendChild(secHdr);

      function addSwitch(label, desc, checked, onToggle) {
        var row = mkEl('div', 'agy-hub-switch-row');
        var col = mkEl('div', '', '', 'min-width:0;flex:1;');
        col.appendChild(mkEl('div', '', label, 'font-size:13px;font-weight:500;'));
        col.appendChild(mkEl('div', '', desc, 'font-size:11px;color:' + mut + ';line-height:1.3;'));
        var sw = mkEl('button', '', '', 'width:40px;height:22px;border-radius:9999px;border:none;padding:2px;cursor:pointer;flex-shrink:0;display:inline-flex;align-items:center;transition:background 140ms ease;background:' + (checked ? pri : (dark ? 'rgba(255,255,255,0.22)' : 'rgba(10,10,12,0.18)')) + ';');
        sw.type = 'button'; sw.setAttribute('role', 'switch'); sw.setAttribute('aria-checked', checked ? 'true' : 'false');
        sw.appendChild(mkEl('span', '', '', 'width:18px;height:18px;border-radius:50%;background:#ffffff;box-shadow:0 1px 2px rgba(0,0,0,0.25);transition:transform 140ms ease;transform:' + (checked ? 'translateX(18px)' : 'translateX(0)') + ';'));
        sw.addEventListener('click', function(ev) { ev.stopPropagation(); onToggle(!checked); });
        row.appendChild(col); row.appendChild(sw); secDiv.appendChild(row);
      }

      addSwitch('Push Alerts (This Device)', 'Web Push alerts on this browser only', Boolean(ns.pushOn), function(next) { void nc.togglePush(next); });
      addSwitch('Silent Push (This Device)', 'Banner without sound on this device', Boolean(ns.silent), function(next) { void nc.toggleSilent(next); });
      addSwitch('In-App Sound (This Device)', 'Chime when active tab finishes', Boolean(ns.inAppSound), function(next) { nc.toggleInAppSound(next); });

      var pushActBtn = mkEl('button', 'agy-hub-primary-btn', '', 'background:' + pri + ';');
      pushActBtn.type = 'button';
      if (ns.permission !== 'granted') {
        pushActBtn.textContent = 'Allow Push Notifications';
        pushActBtn.addEventListener('click', function(ev) { ev.stopPropagation(); void nc.requestAllow(); });
      } else {
        pushActBtn.textContent = 'Test Push on This Device';
        pushActBtn.addEventListener('click', function(ev) {
          ev.stopPropagation(); pushActBtn.textContent = 'Sending...'; pushActBtn.disabled = true;
          nc.sendTest().then(function(ok) {
            pushActBtn.textContent = ok ? 'Sent' : 'Failed';
            setTimeout(function() { if (sheetEl) renderHubSheetContent(sheetEl); }, 1300);
          });
        });
      }
      secDiv.appendChild(pushActBtn);
      body.appendChild(secDiv);
    }

    var footDiv = mkEl('div', 'agy-hub-footer', '', 'border-top:1px solid ' + brd + ';');
    var signOutBtn = mkEl('button', 'agy-hub-signout-btn', '', 'color:' + errClr + ';');
    signOutBtn.type = 'button';
    signOutBtn.appendChild(logoutSvg());
    var soTxt = mkEl('span', '', signoutArmed ? 'Tap again to confirm sign out' : 'Sign Out of Server');
    signOutBtn.appendChild(soTxt);
    signOutBtn.addEventListener('click', function(ev) {
      ev.stopPropagation();
      if (!signoutArmed) {
        signoutArmed = true;
        soTxt.textContent = 'Tap again to confirm sign out';
        signOutBtn.style.background = dark ? 'rgba(248,113,113,0.14)' : 'rgba(220,38,38,0.09)';
        if (signoutTimer) clearTimeout(signoutTimer);
        signoutTimer = setTimeout(function() { signoutArmed = false; if (sheetEl) renderHubSheetContent(sheetEl); }, 4000);
        return;
      }
      soTxt.textContent = 'Signing out...'; signOutBtn.disabled = true;
      var purge = Promise.resolve();
      try {
        if (navigator.serviceWorker && navigator.serviceWorker.controller) {
          navigator.serviceWorker.controller.postMessage({ type: 'agy-clear-shell-cache' });
        }
        if (typeof caches !== 'undefined' && caches.keys) {
          purge = caches.keys().then(function(ks){
            return Promise.all(ks.filter(function(k){ return k.indexOf('agy-shell-') === 0; }).map(function(k){ return caches.delete(k); }));
          }).catch(function(){});
        }
      } catch (_) {}
      Promise.all([
        purge,
        fetch('/_auth/logout', { method: 'POST', credentials: 'same-origin' }).catch(function() {})
      ]).then(function() { window.location.assign('/_auth/login'); });
    });
    footDiv.appendChild(signOutBtn);
    body.appendChild(footDiv);
    sh.appendChild(body);
  }

  function openMobileHubSheet() {
    if (sheetEl) { closeHubSheet(); return; }
    signoutArmed = false;
    sheetBackdrop = document.createElement('div');
    sheetBackdrop.id = 'agy-mobile-hub-backdrop';
    sheetBackdrop.addEventListener('click', closeHubSheet);
    sheetEl = document.createElement('div');
    sheetEl.id = 'agy-mobile-hub-sheet';
    sheetEl.setAttribute('role', 'dialog');
    sheetEl.setAttribute('aria-label', 'Antigravity Turbo Menu');
    sheetEl.addEventListener('click', function(ev) { ev.stopPropagation(); });
    renderHubSheetContent(sheetEl);
    document.body.appendChild(sheetBackdrop);
    document.body.appendChild(sheetEl);
    if (window.__agyNotifController && typeof window.__agyNotifController.refresh === 'function') {
      void window.__agyNotifController.refresh();
    }
    requestAnimationFrame(function() {
      if (sheetBackdrop) sheetBackdrop.classList.add('open');
      if (sheetEl) sheetEl.classList.add('open');
    });
  }
  window.__agyOpenMobileHubSheet = openMobileHubSheet;

  window.addEventListener('agy:notif-state-changed', function() {
    if (sheetEl) renderHubSheetContent(sheetEl);
  });
  window.addEventListener('keydown', function(ev) {
    if (ev.key === 'Escape' && sheetEl) closeHubSheet();
  });
  window.addEventListener('resize', function() {
    if (sheetEl && (window.innerWidth || 1024) > 640) closeHubSheet();
  });

  function mountTurboShimButton() {
    if (!document.body) return false;
    var existing = document.getElementById('suite-turbo-topbar-btn');
    if (existing && existing.isConnected) return true;
    var moreBtn = document.querySelector('[data-testid="titlebar-more-actions"], [data-testid="install-editor"]');
    if (!moreBtn || !moreBtn.parentElement) return false;

    var wrap = document.getElementById('suite-turbo-topbar-wrapper');
    if (!wrap) {
      wrap = document.createElement('div');
      wrap.id = 'suite-turbo-topbar-wrapper';
      wrap.style.cssText = 'position:relative;display:inline-flex;align-items:center;app-region:no-drag;-webkit-app-region:no-drag;';
      var btn = document.createElement('button');
      btn.id = 'suite-turbo-topbar-btn';
      btn.type = 'button';
      btn.dataset.agyHubBound = '1';
      btn.title = 'Antigravity Turbo';
      btn.setAttribute('aria-label', 'Antigravity Turbo menu');
      btn.className = 'focus-visible:outline-hidden relative inline-flex cursor-pointer items-center justify-center gap-1 whitespace-nowrap rounded-md px-2 py-1 text-xs transition-colors hover:bg-muted/60';
      btn.style.cssText = 'app-region:no-drag;-webkit-app-region:no-drag;height:26px;';
      btn.appendChild(boltSvg(13));
      var lbl = document.createElement('span');
      lbl.id = 'suite-turbo-label';
      lbl.textContent = 'Turbo';
      btn.appendChild(lbl);
      var dot = document.createElement('span');
      dot.id = 'suite-turbo-dot';
      dot.className = 'suite-turbo-dot';
      btn.appendChild(dot);
      btn.addEventListener('click', function(ev) {
        ev.preventDefault();
        ev.stopPropagation();
        if ((window.innerWidth || 1024) <= 640) {
          openMobileHubSheet();
          return;
        }
        ensureTurboLoaded().then(function(fn) {
          if (typeof fn === 'function') fn();
        });
      });
      wrap.appendChild(btn);
    }
    moreBtn.parentElement.insertBefore(wrap, moreBtn);
    return true;
  }

  function bootShim() {
    mountTurboShimButton();
    if (typeof MutationObserver !== 'undefined' && document.body) {
      var tries = 0;
      var mo = new MutationObserver(function() {
        tries++;
        if (mountTurboShimButton() || tries > 80) {
          if (document.getElementById('suite-turbo-topbar-btn')) mo.disconnect();
        }
      });
      mo.observe(document.body, { childList: true, subtree: true });
    }
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', bootShim, { once: true });
  else bootShim();
})();`
}

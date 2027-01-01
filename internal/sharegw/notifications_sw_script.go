package sharegw

const serverServiceWorkerJS = `'use strict';

var MAIN_CACHE = 'agy-main-' + __MAIN_VER__;
var STATIC_CACHE = 'agy-static-' + __ASSET_VER__;
var SHELL_CACHE = 'agy-shell-' + __ASSET_VER__;
var SUITE_ASSET_VER = __SUITE_ASSET_VER__;
var SHELL_URL = '/__agy_app_shell__';
var unreadCount = 0;

function swB64uToUint8(b64u) {
  var pad = '='.repeat((4 - b64u.length % 4) % 4);
  var raw = atob((b64u + pad).replace(/-/g, '+').replace(/_/g, '/'));
  var out = new Uint8Array(raw.length);
  for (var i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}

function isMainCoreAsset(urlObj) {
  if (!urlObj || urlObj.origin !== self.location.origin) return false;
  var p = urlObj.pathname || '';
  var hasVer = urlObj.searchParams && urlObj.searchParams.has('v');
  if (p === '/_suite/Vazirmatn-Variable.woff2') return true;
  if (hasVer && (p === '/main.js' || p === '/prism_bundle.js' || p === '/compiled_tailwind.css' || p === '/jetbox.css' ||
      (p.indexOf('/i18n/') === 0 && p.slice(-5) === '.json'))) {
    return true;
  }
  return false;
}

function isImmutableStaticAsset(urlObj) {
  if (!urlObj || urlObj.origin !== self.location.origin) return false;
  var p = urlObj.pathname || '';
  var hasVer = urlObj.searchParams && urlObj.searchParams.has('v');
  if (p === '/sw.js' || p === '/_suite/manifest.webmanifest') return false;
  if (p.indexOf('/api/') === 0 || p.indexOf('/_auth/') === 0) return false;
  if (isMainCoreAsset(urlObj)) return true;
  if (p.indexOf('/symbols-icons/') === 0 || p.indexOf('/prism/components/') === 0 || p === '/favicon.ico') return true;
  if (p.indexOf('/_suite/') === 0 && (hasVer || p === '/_suite/badge-96.png')) {
    return true;
  }
  return false;
}

function isAppShellNavPath(urlObj) {
  if (!urlObj || urlObj.origin !== self.location.origin) return false;
  var p = urlObj.pathname || '/';
  if (p.indexOf('/_auth/') === 0 || p.indexOf('/api/') === 0 || p.indexOf('/s/') === 0 || p.indexOf('/_suite/') === 0) return false;
  if (p === '/sw.js' || p === '/connect-websocket' || p === '/health' || p === '/healthz') return false;
  if (/\.[a-zA-Z0-9]{2,6}$/.test(p)) return false;
  return p === '/' || p.indexOf('/c/') === 0 || p.indexOf('/chat/') === 0 || p.indexOf('/view/') === 0 ||
    p.indexOf('/forked/') === 0 || p === '/settings' || p === '/customizations' || p === '/sidecars' || p === '/feeds';
}

function clearShellCaches() {
  return caches.keys().then(function (keys) {
    return Promise.all(keys.map(function (k) {
      if (k.indexOf('agy-shell-') === 0) return caches.delete(k);
      return Promise.resolve();
    }));
  }).catch(function () {});
}

function notifyAllClients(msg) {
  return self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(function (list) {
    for (var i = 0; i < list.length; i++) {
      try { list[i].postMessage(msg); } catch (_) {}
    }
  }).catch(function () {});
}

function updateAppBadge(nextCount) {
  unreadCount = Math.max(0, Number(nextCount) || 0);
  try {
    if (self.navigator && typeof self.navigator.setAppBadge === 'function') {
      return unreadCount > 0
        ? self.navigator.setAppBadge(unreadCount).catch(function () {})
        : self.navigator.clearAppBadge().catch(function () {});
    }
  } catch (_) {}
  return Promise.resolve();
}

self.addEventListener('install', function (event) {
  event.waitUntil(self.skipWaiting());
});

self.addEventListener('activate', function (event) {
  var prunedShell = false;
  event.waitUntil(
    caches.keys().then(function (keys) {
      return Promise.all(keys.map(function (k) {
        if ((k.indexOf('agy-main-') === 0 && k !== MAIN_CACHE) ||
            (k.indexOf('agy-static-') === 0 && k !== STATIC_CACHE) ||
            (k.indexOf('agy-shell-') === 0 && k !== SHELL_CACHE)) {
          if (k.indexOf('agy-shell-') === 0) prunedShell = true;
          return caches.delete(k);
        }
        return Promise.resolve();
      }));
    }).catch(function () {}).then(function () {
      return self.clients.claim();
    }).then(function () {
      if (prunedShell) return notifyAllClients({ type: 'agy-shell-updated', version: SUITE_ASSET_VER, assetVer: SUITE_ASSET_VER, source: 'sw-activate' });
      return undefined;
    })
  );
});

self.addEventListener('fetch', function (event) {
  var req = event && event.request;
  if (!req) return;
  var urlObj = null;
  try { urlObj = new URL(req.url); } catch (_) { return; }
  if (urlObj.origin !== self.location.origin) return;

  // Fail-closed: any login or logout visit immediately purges cached authenticated App Shell HTML.
  if (urlObj.pathname === '/_auth/login' || urlObj.pathname === '/_auth/logout') {
    event.waitUntil(clearShellCaches());
    return;
  }
  if (req.method !== 'GET') return;

  // Instant App Shell (Stale-While-Revalidate) with fail-closed auth expiry detection.
  if (req.mode === 'navigate' && isAppShellNavPath(urlObj)) {
    event.respondWith(
      caches.open(SHELL_CACHE).then(function (cache) {
        return cache.match(SHELL_URL).then(function (cached) {
          var revalidate = function () {
            var navFetch = new Request(req.url, {
              method: 'GET',
              credentials: 'same-origin',
              redirect: 'follow',
              cache: 'no-store',
              headers: { 'Accept': 'text/html,application/xhtml+xml' }
            });
            return fetch(navFetch).then(function (res) {
              var authFailed = !res || res.status === 401 || res.status === 403 ||
                (res.redirected && /\/_auth\/login/.test(res.url || ''));
              if (authFailed) {
                return clearShellCaches().then(function () {
                  if (cached) return notifyAllClients({ type: 'agy-auth-expired', url: '/_auth/login' });
                  return undefined;
                }).then(function () { return res; });
              }
              var ct = (res.headers && res.headers.get('content-type') || '').toLowerCase();
              var nextVer = (res.headers && res.headers.get('x-agy-shell-ver') || '').trim();
              if (res.ok && res.status === 200 && !res.redirected && res.type === 'basic' && ct.indexOf('text/html') !== -1 && nextVer) {
                var prevVer = (cached && cached.headers && cached.headers.get('x-agy-shell-ver') || '').trim();
                try { cache.put(SHELL_URL, res.clone()).catch(function () {}); } catch (_) {}
                if (cached && prevVer && prevVer !== nextVer) {
                  var prevParts = prevVer.split('-');
                  var nextParts = nextVer.split('-');
                  var lsRestarted = prevParts.length >= 4 && nextParts.length >= 4 && prevParts[prevParts.length - 1] !== nextParts[nextParts.length - 1];
                  void notifyAllClients({ type: 'agy-shell-updated', version: nextVer, shellVer: nextVer, assetVer: SUITE_ASSET_VER, lsRestarted: lsRestarted, source: 'shell-revalidate' });
                }
              }
              return res;
            });
          };
          if (cached) {
            event.waitUntil(revalidate().catch(function () {}));
            return cached;
          }
          return revalidate();
        });
      }).catch(function () {
        return fetch(req);
      })
    );
    return;
  }

  if (!isImmutableStaticAsset(urlObj)) return;

  var openCache = isMainCoreAsset(urlObj) ? caches.open(MAIN_CACHE) : caches.open(STATIC_CACHE);
  event.respondWith(
    openCache.then(function (cache) {
      return cache.match(req).then(function (cached) {
        if (cached) return cached;
        return fetch(req, { credentials: 'same-origin' }).then(function (res) {
          if (res && res.ok && res.status === 200 && res.type === 'basic') {
            try { cache.put(req, res.clone()).catch(function () {}); } catch (_) {}
          }
          return res;
        });
      });
    }).catch(function () {
      return fetch(req);
    })
  );
});

self.addEventListener('message', function (event) {
  var d = event && event.data;
  if (!d || typeof d !== 'object') return;
  if (d.type === 'agy-clear-badge') {
    event.waitUntil(updateAppBadge(0));
  } else if (d.type === 'agy-clear-shell-cache') {
    event.waitUntil(clearShellCaches());
  }
});

self.addEventListener('push', function (event) {
  var data = { title: 'Antigravity', body: 'Agent needs attention or completed a task.', url: '/', tag: 'agy-server-update', silent: true, forceShow: false };
  if (event.data) {
    try {
      var parsed = event.data.json();
      if (parsed && typeof parsed === 'object') {
        if (typeof parsed.title === 'string' && parsed.title) data.title = parsed.title;
        if (typeof parsed.body === 'string' && parsed.body) data.body = parsed.body;
        if (typeof parsed.url === 'string' && parsed.url) data.url = parsed.url;
        if (typeof parsed.tag === 'string' && parsed.tag) data.tag = parsed.tag;
        if (typeof parsed.silent === 'boolean') data.silent = parsed.silent;
        if (typeof parsed.forceShow === 'boolean') data.forceShow = parsed.forceShow;
      }
    } catch (_) {
      try {
        var txt = event.data.text();
        if (txt) data.body = txt;
      } catch (__) {}
    }
  }
  event.waitUntil(
    self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(function (list) {
      var targetHref = self.location.origin + '/';
      try { targetHref = new URL(data.url, self.location.origin).href; } catch (_) {}
      var focusedHere = false;
      for (var i = 0; i < list.length; i++) {
        var cl = list[i];
        if (cl && cl.focused && cl.visibilityState === 'visible' && (cl.url === targetHref || data.url === '/')) {
          focusedHere = true;
          break;
        }
      }
      if (focusedHere && !data.forceShow) {
        return updateAppBadge(0);
      }
      return Promise.all([
        self.registration.showNotification(data.title, {
          body: data.body,
          tag: data.tag,
          icon: '/_suite/icon-192.png?v=' + __ICON_VER__,
          badge: '/_suite/badge-96.png',
          silent: Boolean(data.silent),
          renotify: !data.silent,
          data: { url: data.url }
        }),
        updateAppBadge(unreadCount + 1)
      ]);
    })
  );
});

self.addEventListener('notificationclick', function (event) {
  event.notification.close();
  var rawUrl = (event.notification && event.notification.data && event.notification.data.url) || '/';
  var targetPath = '/';
  var targetHref = self.location.origin + '/';
  var cascadeId = '';
  try {
    var u = new URL(rawUrl, self.location.origin);
    if (u.origin === self.location.origin) {
      targetPath = u.pathname + u.search + u.hash;
      targetHref = u.href;
      var m = /^\/c\/([^/?#]+)/.exec(u.pathname);
      if (m && m[1]) cascadeId = decodeURIComponent(m[1]);
    }
  } catch (_) {}

  // Run badge clear in parallel so Chrome Android user activation is preserved for focus()/openWindow().
  var openTask = self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(function (list) {
    var sameWin = null;
    var visWin = null;
    var anyWin = null;
    var targetPathname = '/';
    try { targetPathname = new URL(targetHref).pathname; } catch (_) {}
    for (var i = 0; i < list.length; i++) {
      var c = list[i];
      if (!c || typeof c.focus !== 'function') continue;
      if (c.frameType && c.frameType !== 'top-level') continue;
      var cu = null;
      try { cu = new URL(c.url); } catch (_) { continue; }
      if (cu.origin !== self.location.origin) continue;
      var cp = cu.pathname || '/';
      if (cp.indexOf('/_auth/') === 0 || cp.indexOf('/view/') === 0 || cp.indexOf('/s/') === 0) continue;
      if (cp === targetPathname) { sameWin = c; break; }
      if (!visWin && c.visibilityState === 'visible') visWin = c;
      if (!anyWin) anyWin = c;
    }
    var picked = sameWin || visWin || anyWin;
    var openFresh = function () {
      if (self.clients.openWindow) {
        return self.clients.openWindow(targetHref).catch(function () { return undefined; });
      }
      return Promise.resolve(undefined);
    };
    if (picked) {
      return picked.focus().then(function (focused) {
        var client = focused || picked;
        try {
          client.postMessage({ type: 'agy-open-conversation', cascadeId: cascadeId, url: targetPath });
        } catch (_) {}
        return client;
      }).catch(function () {
        // Android/MIUI frequently rejects focus() on frozen/discarded background tabs: fall back to openWindow().
        return openFresh();
      });
    }
    return openFresh();
  });
  event.waitUntil(Promise.all([updateAppBadge(0), openTask]));
});

self.addEventListener('pushsubscriptionchange', function (event) {
  event.waitUntil((function () {
    var getSub = event && event.newSubscription
      ? Promise.resolve(event.newSubscription)
      : fetch('/api/server/push/vapid-key', { credentials: 'same-origin', cache: 'no-store' })
          .then(function (r) { return r && r.ok ? r.json() : null; })
          .then(function (meta) {
            if (!meta || !meta.publicKey || !self.registration || !self.registration.pushManager) return null;
            return self.registration.pushManager.subscribe({
              userVisibleOnly: true,
              applicationServerKey: swB64uToUint8(meta.publicKey)
            });
          });
    return getSub.then(function (sub) {
      if (!sub || typeof sub.toJSON !== 'function') throw new Error('no-sub');
      var j = sub.toJSON();
      if (!j || !j.endpoint || !j.keys || !j.keys.p256dh || !j.keys.auth) throw new Error('invalid-sub');
      return fetch('/api/server/push/subscribe', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ endpoint: j.endpoint, keys: j.keys })
      }).then(function (r) {
        if (!r || !r.ok) throw new Error('sub-post-failed');
      });
    }).catch(function () {
      return notifyAllClients({ type: 'agy-push-resync' });
    });
  })());
});
`

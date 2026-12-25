package sharegw

const serverServiceWorkerJS = `'use strict';

var STATIC_CACHE = 'agy-static-' + __ASSET_VER__;
var unreadCount = 0;

function isImmutableStaticAsset(urlObj) {
  if (!urlObj || urlObj.origin !== self.location.origin) return false;
  var p = urlObj.pathname || '';
  var hasVer = urlObj.searchParams && urlObj.searchParams.has('v');
  if (p === '/sw.js' || p === '/_suite/manifest.webmanifest') return false;
  if (p.indexOf('/api/') === 0 || p.indexOf('/_auth/') === 0) return false;
  if (hasVer && (p === '/main.js' || p === '/prism_bundle.js' || p === '/compiled_tailwind.css' || p === '/jetbox.css')) {
    return true;
  }
  if (p.indexOf('/_suite/') === 0 && (hasVer || p === '/_suite/Vazirmatn-Variable.woff2' || p === '/_suite/badge-96.png')) {
    return true;
  }
  return false;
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
  event.waitUntil(
    caches.keys().then(function (keys) {
      return Promise.all(keys.map(function (k) {
        if (k.indexOf('agy-static-') === 0 && k !== STATIC_CACHE) {
          return caches.delete(k);
        }
        return Promise.resolve();
      }));
    }).catch(function () {}).then(function () {
      return self.clients.claim();
    })
  );
});

self.addEventListener('fetch', function (event) {
  var req = event && event.request;
  if (!req || req.method !== 'GET') return;
  var urlObj = null;
  try { urlObj = new URL(req.url); } catch (_) { return; }
  if (!isImmutableStaticAsset(urlObj)) return;

  event.respondWith(
    caches.open(STATIC_CACHE).then(function (cache) {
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
  if (event && event.data && event.data.type === 'agy-clear-badge') {
    event.waitUntil(updateAppBadge(0));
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

  event.waitUntil(
    updateAppBadge(0).then(function () {
      return self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    }).then(function (list) {
      var sameWin = null;
      var anyWin = null;
      for (var i = 0; i < list.length; i++) {
        var c = list[i];
        if (!c || typeof c.focus !== 'function') continue;
        if (!anyWin && c.url.indexOf(self.location.origin) === 0) anyWin = c;
        try {
          var cu = new URL(c.url);
          if (cu.origin === self.location.origin && cu.pathname === new URL(targetHref).pathname) {
            sameWin = c;
            break;
          }
        } catch (_) {}
      }
      var picked = sameWin || anyWin;
      if (picked) {
        return picked.focus().then(function (focused) {
          var client = focused || picked;
          try {
            client.postMessage({ type: 'agy-open-conversation', cascadeId: cascadeId, url: targetPath });
          } catch (_) {}
          return client;
        }).catch(function () {
          try { picked.postMessage({ type: 'agy-open-conversation', cascadeId: cascadeId, url: targetPath }); } catch (_) {}
          return picked;
        });
      }
      if (self.clients.openWindow) {
        return self.clients.openWindow(targetHref);
      }
      return undefined;
    })
  );
});
`

// Network-only service worker (spec §4.1, §7.7, S-14): it caches NOTHING —
// not even the app shell. Static files are cached by HTTP headers at their
// content-hashed URLs; /api/* responses are never cached. The fetch
// handler exists to satisfy PWA installability.
//
// Push (spec rev 5): the server sends a ready-to-show, already localised
// {title, body, tag, url}. Every push shows a notification — iOS revokes a
// subscription whose pushes stay silent — and the tag collapses a child's
// start/finish of one journal into a single tray entry.
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', e => e.waitUntil(clients.claim()));
// GET only: re-issuing a POST through fetch(e.request) makes WebKit drop a
// FormData body (photo uploads arrived empty). Not calling respondWith lets
// the browser send writes itself.
self.addEventListener('fetch', e => {
  if (e.request.method === 'GET') e.respondWith(fetch(e.request));
});

self.addEventListener('push', e => {
  let p = {};
  try {
    p = e.data ? e.data.json() : {};
  } catch {
    /* a malformed payload still shows the generic notification below */
  }
  e.waitUntil(self.registration.showNotification(p.title || 'Baby', {
    body: p.body || '',
    tag: p.tag || undefined,
    renotify: !!p.tag,
    icon: '/static/brand/icon-192.png',
    badge: '/static/brand/icon-192.png',
    data: { url: p.url || '/' },
  }));
});

self.addEventListener('notificationclick', e => {
  e.notification.close();
  const url = (e.notification.data && e.notification.data.url) || '/';
  e.waitUntil((async () => {
    const wins = await clients.matchAll({ type: 'window', includeUncontrolled: true });
    for (const w of wins) {
      if ('focus' in w) return w.focus();
    }
    return clients.openWindow(url);
  })());
});

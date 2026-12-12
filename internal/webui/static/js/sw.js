// Network-only service worker (spec §4.1, §7.7, S-14): it caches NOTHING —
// not even the app shell. Static files are cached by HTTP headers at their
// content-hashed URLs; /api/* responses are never cached. The fetch
// handler exists solely to satisfy PWA installability. No push code.
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', e => e.waitUntil(clients.claim()));
self.addEventListener('fetch', e => e.respondWith(fetch(e.request)));

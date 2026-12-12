// Service-worker registration. Served at /sw.js (root scope), network-only.
if ('serviceWorker' in navigator) {
  navigator.serviceWorker.register('/sw.js').catch(err => {
    console.warn('baby-terminal: SW registration failed:', err);
  });
}

// The service worker: keeps the app's own files so it opens when
// ram-connect can't be reached. Browsers only run it on HTTPS. It never
// touches /api/: the truck's data comes live from the server, and
// offline.js keeps its own small copy of home.
//
// Each version (a hash of the files, from /app-shell.json) has its own
// cache, and everything is answered from it, the page included, so the
// page and its scripts on screen always come from the same build. A new
// build is kept in the background and takes over the next time the app
// opens.
const cachePrefix = 'ram-connect-';
// What the caches were called before the rename; they're cleared too.
const oldCachePrefix = 'ram-remote-';
const version = new URL(self.location.href).searchParams.get('v') || 'unversioned';
const cacheName = cachePrefix + version;

self.addEventListener('install', (event) => {
  event.waitUntil(keepAppFiles());
});

self.addEventListener('activate', (event) => {
  event.waitUntil(forgetOldVersions().then(() => self.clients.claim()));
});

self.addEventListener('fetch', (event) => {
  const request = event.request;
  if (request.method !== 'GET') return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin || !isAppFile(url.pathname)) return;
  event.respondWith(answerFromKept(request, url));
});

async function keepAppFiles() {
  const answer = await fetch('/app-shell.json', { cache: 'no-store' });
  if (!answer.ok) throw new Error('the list of app files is unavailable');
  const shell = await answer.json();
  const cache = await caches.open(cacheName);
  await cache.addAll(shell.files.map((path) => new Request(path, { cache: 'reload' })));
}

async function forgetOldVersions() {
  const names = await caches.keys();
  await Promise.all(names
    .filter((name) => (name.startsWith(cachePrefix) || name.startsWith(oldCachePrefix)) && name !== cacheName)
    .map((name) => caches.delete(name)));
}

// The API, the file list and the worker itself always go to the network.
function isAppFile(path) {
  return !path.startsWith('/api/') && path !== '/app-shell.json' && path !== '/sw.js';
}

async function answerFromKept(request, url) {
  const cache = await caches.open(cacheName);
  const key = request.mode === 'navigate' ? '/' : url.pathname;
  const kept = await cache.match(key);
  return kept || fetch(request);
}

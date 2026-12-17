const CACHE_VERSION = '{asset_stamp}';
const CACHE_NAME = '{app_name}-cache-' + CACHE_VERSION;
const STRINGS_CACHE = '{app_name}-offline-strings';
const VARIANT_KEY = '/__offline/current-variant';
const validVariant = value => /^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$/.test(value);
const offlineKey = (variant, url) => new Request('/__offline/' + variant + url.pathname + url.search);

async function currentVariant(cache) {
  const stored = await cache.match(VARIANT_KEY);
  return stored ? stored.text() : '';
}

async function deleteOfflineCopies(cache, url) {
  const wanted = url.pathname + url.search;
  for (const key of await cache.keys()) {
    const path = new URL(key.url).pathname + new URL(key.url).search;
    if (!path.startsWith('/__offline/')) continue;
    const rest = path.slice('/__offline/'.length);
    const slash = rest.indexOf('/');
    if (slash > 0 && rest.slice(slash) === wanted) await cache.delete(key);
  }
}

const PRECACHE_ASSETS = [
  '/static/css/common.css?v={asset_stamp}',
  '/static/css/components.css?v={asset_stamp}',
  '/static/css/public.css?v={asset_stamp}',
  '/static/js/app.js?v={asset_stamp}',
  '/static/icons/icon-192.png',
  '/static/icons/icon-512.png'
];

// No skipWaiting() on install: an updated worker waits for the update prompt (SKIP_WAITING), a first install activates by itself
self.addEventListener('install', event => {
  event.waitUntil(
    caches.open(CACHE_NAME)
      .then(cache => cache.addAll(PRECACHE_ASSETS))
  );
});

self.addEventListener('activate', event => {
  event.waitUntil(
    caches.keys()
      .then(keys => Promise.all(
        keys
          .filter(key => key.startsWith('{app_name}-cache-') && key !== CACHE_NAME)
          .map(key => caches.delete(key))
      ))
      .then(() => self.clients.claim())
  );
});

// A navigation never waits on the network forever: it rejects after NAV_TIMEOUT_MS and the catch below serves the cached page or the offline page
const NAV_TIMEOUT_MS = 8000;
function withTimeout(promise, ms) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('timeout')), ms);
    promise.then(
      value => { clearTimeout(timer); resolve(value); },
      error => { clearTimeout(timer); reject(error); }
    );
  });
}

// Retry one failed navigation fetch within the original bounded wait.
async function fetchNavigation(request) {
  const deadline = Date.now() + NAV_TIMEOUT_MS;
  try {
    return await withTimeout(fetch(request), NAV_TIMEOUT_MS);
  } catch (error) {
    const remaining = deadline - Date.now();
    if (remaining <= 0) throw error;
    return withTimeout(fetch(request), remaining);
  }
}

self.addEventListener('message', event => {
  if (event.data && event.data.type === 'OFFLINE_VARIANT') {
    const variant = event.data.variant || '';
    if (validVariant(variant)) {
      event.waitUntil(caches.open(CACHE_NAME).then(cache => cache.put(VARIANT_KEY, new Response(variant))));
    } else if (!variant) {
      event.waitUntil(caches.open(CACHE_NAME).then(cache => cache.delete(VARIANT_KEY)));
    }
  }
  if (event.data && event.data.type === 'OFFLINE_STRINGS' && event.data.strings && typeof event.data.strings === 'object') {
    const strings = event.data.strings;
    const safeText = value => typeof value === 'string' && value.length <= 1024 ? value : '';
    const payload = {
      lang: /^[A-Za-z0-9-]{2,35}$/.test(strings.lang || '') ? strings.lang : 'en',
      dir: strings.dir === 'rtl' ? 'rtl' : 'ltr',
      title: safeText(strings.title),
      heading: safeText(strings.heading),
      message: safeText(strings.message),
      unavailable: safeText(strings.unavailable),
      unavailable_title: safeText(strings.unavailable_title),
      unavailable_heading: safeText(strings.unavailable_heading),
      unavailable_message: safeText(strings.unavailable_message),
      reload: safeText(strings.reload)
    };
    event.waitUntil(caches.open(STRINGS_CACHE).then(cache => cache.put('/offline-strings.json', new Response(JSON.stringify(payload), {
      headers: { 'Content-Type': 'application/json; charset=utf-8' }
    }))));
  }
  if (event.data && event.data.type === 'SKIP_WAITING') {
    self.skipWaiting();
  }
});

self.addEventListener('fetch', event => {
  const request = event.request;
  const url = new URL(request.url);

  if (request.method !== 'GET' || url.origin !== self.location.origin) return;
  if (url.pathname.startsWith('/api/')) return;

  if (request.mode === 'navigate') {
    event.respondWith(
      fetchNavigation(request)
        .then(async response => {
          const cache = await caches.open(CACHE_NAME);
          const variant = response.headers.get('X-Offline-Variant') || '';
          if (response.ok && !response.redirected && response.headers.get('X-Offline-Cache') === 'public' && validVariant(variant)) {
            try {
              await cache.put(offlineKey(variant, url), response.clone());
            } catch (error) {
              console.warn('Could not cache public page for offline use', error);
            }
          } else {
            try {
              await deleteOfflineCopies(cache, url);
            } catch (error) {
              console.warn('Could not remove a private page from the offline cache', error);
            }
          }
          return response;
        })
        .catch(async () => {
          try {
            const cache = await caches.open(CACHE_NAME);
            const variant = await currentVariant(cache);
            const cached = variant && await cache.match(offlineKey(variant, url));
            if (cached) return cached;
          } catch (error) {
            console.warn('Could not read the cached public page', error);
          }
          return offlineFallbackResponse(url);
        })
        .catch(() => offlineFallbackResponse(request))
    );
    return;
  }

  if (url.pathname.startsWith('/static/')) {
    if (url.pathname === '/static/css/runtime.css') {
      event.respondWith(
        fetch(request)
          .then(async response => {
            if (response.ok && !response.redirected) {
              const cache = await caches.open(CACHE_NAME);
              await cache.put(request, response.clone());
            }
            return response;
          })
          .catch(async () =>
            (await caches.match(request))
              || new Response('', { status: 504, statusText: 'Gateway Timeout' })
          )
      );
      return;
    }
    event.respondWith(
      caches.match(request)
        .then(cached => cached || fetch(request).then(response => {
          if (response.ok && !response.redirected) {
            const clone = response.clone();
            caches.open(CACHE_NAME).then(cache => cache.put(request, clone));
          }
          return response;
        }))
        .catch(() => new Response('', { status: 504, statusText: 'Gateway Timeout' }))
    );
    return;
  }

  event.respondWith(
    fetch(request)
      .catch(() => new Response('', { status: 504, statusText: 'Gateway Timeout' }))
  );
});

const DEFAULT_STRINGS = {
  lang: 'en', dir: 'ltr', title: 'Offline', heading: 'You are offline',
  message: 'This page could not be loaded and no cached copy is available. Check your connection and try again.',
  unavailable: 'The site did not respond. Check your connection and try again.',
  unavailable_title: 'Unavailable', unavailable_heading: 'This page could not be loaded',
  unavailable_message: 'The site did not respond. It may be restarting; this page tries again automatically.',
  reload: 'Reload page'
};

function escapeHtml(text) {
  return String(text).replace(/[&<>\"]/g, character => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[character]));
}

async function offlineFallbackResponse(request) {
  let strings = DEFAULT_STRINGS;
  try {
    const cache = await caches.open(STRINGS_CACHE);
    const stored = await cache.match('/offline-strings.json');
    if (stored) strings = Object.assign({}, DEFAULT_STRINGS, await stored.json());
  } catch (error) {
    console.warn('Could not read translated offline strings', error);
  }
  const offline = self.navigator.onLine === false;
  const title = offline ? strings.title : strings.unavailable_title;
  const heading = offline ? strings.heading : strings.unavailable_heading;
  const message = offline ? strings.message : strings.unavailable_message;
  return new Response(
    '<!doctype html><html lang="' + escapeHtml(strings.lang) + '" dir="' + escapeHtml(strings.dir) + '"><head><meta charset="utf-8">'
      + '<meta name="viewport" content="width=device-width,initial-scale=1">'
      + '<meta name="color-scheme" content="dark light"><meta http-equiv="refresh" content="10">'
      + '<title>' + escapeHtml(title) + '</title></head><body><main>'
      + '<h1>' + escapeHtml(heading) + '</h1><p>' + escapeHtml(message) + '</p>'
      + '<a href="' + escapeHtml(request ? request.url : self.location.origin + '/') + '">' + escapeHtml(strings.reload) + '</a>'
      + '</main></body></html>',
    { status: 503, statusText: 'Service Unavailable',
      headers: { 'Content-Type': 'text/html; charset=utf-8' } }
  );
}

self.addEventListener('push', event => {
  if (!event.data) return;
  const data = event.data.json();
  event.waitUntil(
    self.registration.showNotification(data.title || '{app_name}', {
      body: data.body || '',
      icon: '/static/icons/icon-192.png',
      badge: '/static/icons/icon-192.png',
      data: data.url || '/'
    })
  );
});

self.addEventListener('notificationclick', event => {
  event.notification.close();
  event.waitUntil(clients.openWindow(event.notification.data || '/'));
});

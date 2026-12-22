/* Lightweight Service Worker for leyesserver — caches app shell + favorite bundles only. */
const CORE_CACHE = "leyes-core-v1";
const FAV_CACHE = "leyes-favs-v1";
const CORE_PATHS = [
  "/static/css/styles.css",
  "/static/js/app.js",
  "/static/js/app-pwa.js",
  "/static/js/app-personalizer.js",
  "/manifest.json",
  "/favicon.ico",
];

self.addEventListener("install", (ev) => {
  self.skipWaiting();
  ev.waitUntil(
    caches.open(CORE_CACHE).then((c) => c.addAll(CORE_PATHS).catch(() => {}))
  );
});

self.addEventListener("activate", (ev) => {
  ev.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(
        keys
          .filter((k) => k !== CORE_CACHE && k !== FAV_CACHE)
          .map((k) => caches.delete(k))
      )
    ).then(() => self.clients.claim())
  );
});

self.addEventListener("fetch", (ev) => {
  const req = ev.request;
  if (req.method !== "GET") return;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (
    url.pathname.startsWith("/admin") ||
    url.pathname.startsWith("/api/v1/ai/") ||
    url.pathname.startsWith("/api/v1/user/") ||
    url.pathname.startsWith("/api/v1/pdf/") ||
    url.pathname === "/sw.js" ||
    url.pathname === "/health"
  ) {
    return;
  }

  // Network-first for HTML pages and API endpoints, fallback to cache or offline-bundle
  ev.respondWith(
    fetch(req)
      .then((resp) => {
        if (resp.ok && (url.pathname.startsWith("/static/") || url.pathname.startsWith("/l/"))) {
          const clone = resp.clone();
          caches.open(url.pathname.startsWith("/static/") ? CORE_CACHE : FAV_CACHE)
            .then((c) => c.put(req, clone))
            .catch(() => {});
        }
        return resp;
      })
      .catch(async () => {
        const hit = await caches.match(req);
        if (hit) return hit;
        const m = url.pathname.match(/^\/l\/(BOE-[A-Z]-\d{4}-\d+)/i);
        if (m) {
          const bundleResp = await caches.match(`/api/v1/normas/${m[1].toUpperCase()}/offline-bundle`);
          if (bundleResp) {
            const b = await bundleResp.json().catch(() => null);
            if (b && Array.isArray(b.articulos)) {
              const esc = (s) => String(s || "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
              const artsHtml = b.articulos.map((a) =>
                `<article style="margin:14px 0;padding:12px;border:1px solid #cbd5e1;border-radius:8px;"><h2>${esc(a.titulo)}</h2><pre style="white-space:pre-wrap;font-family:Georgia,serif;">${esc(a.md)}</pre></article>`
              ).join("");
              return new Response(`<!DOCTYPE html><html lang="es"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${esc(b.titulo)} (Offline)</title><link rel="stylesheet" href="/static/css/styles.css"></head><body style="max-width:900px;margin:0 auto;padding:16px;"><div style="padding:8px 12px;background:#dbeafe;border-radius:8px;margin-bottom:12px;">📴 Modo offline — lectura desde copia guardada de <strong>${esc(b.idBoe)}</strong>.</div><h1>${esc(b.titulo)}</h1>${artsHtml}</body></html>`, {
                headers: { "Content-Type": "text/html; charset=utf-8" },
              });
            }
          }
        }
        return new Response("Offline", { status: 503 });
      })
  );
});

self.addEventListener("message", (ev) => {
  const msg = ev.data || {};
  if (msg.type === "LEX_CACHE_FAVORITE" && msg.idBoe) {
    const bundleUrl = `/api/v1/normas/${encodeURIComponent(msg.idBoe)}/offline-bundle`;
    ev.waitUntil(
      caches.open(FAV_CACHE).then((c) => fetch(bundleUrl).then((r) => (r.ok ? c.put(bundleUrl, r) : null))).catch(() => {})
    );
  } else if (msg.type === "LEX_REMOVE_FAVORITE" && msg.idBoe) {
    const bundleUrl = `/api/v1/normas/${encodeURIComponent(msg.idBoe)}/offline-bundle`;
    ev.waitUntil(caches.open(FAV_CACHE).then((c) => c.delete(bundleUrl)).catch(() => {}));
  } else if (msg.type === "LEX_SYNC_FAVORITES" && Array.isArray(msg.favorites)) {
    ev.waitUntil(
      caches.open(FAV_CACHE).then((c) =>
        Promise.all(
          msg.favorites.map((id) => {
            const u = `/api/v1/normas/${encodeURIComponent(id)}/offline-bundle`;
            return fetch(u).then((r) => (r.ok ? c.put(u, r) : null)).catch(() => {});
          })
        )
      )
    );
  }
});

self.addEventListener("push", (ev) => {
  ev.waitUntil((async () => {
    let title = "Actualización legislativa (BOE)";
    let body = "Una ley que sigues ha sido actualizada.";
    let url = "/novedades";
    try {
      const resp = await fetch("/api/v1/novedades.json");
      if (resp.ok) {
        const data = await resp.json();
        const latest = (data.items || [])[0];
        if (latest) {
          title = `Actualización: ${latest.idBoe || "BOE"}`;
          body = latest.titulo || body;
          url = latest.idBoe ? `/l/${encodeURIComponent(latest.idBoe)}/title1` : url;
        }
      }
    } catch {}
    await self.registration.showNotification(title, {
      body,
      icon: "/static/icons/android/launchericon-192x192.png",
      badge: "/static/icons/android/launchericon-192x192.png",
      data: { url },
    });
  })());
});

self.addEventListener("notificationclick", (ev) => {
  ev.notification.close();
  const target = (ev.notification.data && ev.notification.data.url) || "/novedades";
  ev.waitUntil(
    self.clients.matchAll({ type: "window", includeUncontrolled: true }).then((clients) => {
      for (const c of clients) {
        if ("focus" in c) {
          c.navigate(target).catch(() => {});
          return c.focus();
        }
      }
      return self.clients.openWindow(target);
    })
  );
});

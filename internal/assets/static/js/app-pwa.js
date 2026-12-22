(() => {
  "use strict";

  const FAV_KEY = "lex_favorite_laws_v1";
  const INSTALL_DISMISS_KEY = "lex_install_toast_dismissed_v1";
  const INSTALL_DISMISS_MS = 7 * 24 * 3600 * 1000;

  function detectStandalone() {
    if (window.__BCLOUD_STORE_APP__ === true) return true;
    try {
      if (window.matchMedia && (window.matchMedia("(display-mode: standalone)").matches || window.matchMedia("(display-mode: window-controls-overlay)").matches)) {
        return true;
      }
    } catch {}
    if (window.navigator.standalone === true) return true;
    if (document.referrer && document.referrer.startsWith("android-app://")) return true;
    if (typeof window.Windows !== "undefined") return true;
    return false;
  }

  const isStandalone = detectStandalone();

  function readFavs() {
    try {
      const raw = JSON.parse(localStorage.getItem(FAV_KEY) || "{}");
      return raw && typeof raw === "object" ? raw : {};
    } catch {
      return {};
    }
  }
  function writeFavs(map) {
    localStorage.setItem(FAV_KEY, JSON.stringify(map));
    window.dispatchEvent(new CustomEvent("lex-favorites-changed", { detail: map }));
  }
  function isFavorite(idBoe) { return Boolean(readFavs()[idBoe]); }
  function getFavorites() { return Object.values(readFavs()); }

  async function toggleFavorite(meta) {
    const idBoe = meta && meta.idBoe;
    if (!idBoe) return false;
    const favs = readFavs();
    let added = false;
    if (favs[idBoe]) {
      delete favs[idBoe];
    } else {
      favs[idBoe] = { idBoe, titulo: meta.titulo || idBoe, fechaAct: meta.fechaActualizacionBoe || "" };
      added = true;
    }
    writeFavs(favs);
    if ("serviceWorker" in navigator) {
      const reg = await navigator.serviceWorker.ready.catch(() => null);
      if (reg && reg.active) {
        reg.active.postMessage({ type: added ? "LEX_CACHE_FAVORITE" : "LEX_REMOVE_FAVORITE", idBoe });
      }
    }
    return added;
  }

  async function syncNow() {
    if (!("serviceWorker" in navigator)) return;
    const reg = await navigator.serviceWorker.ready.catch(() => null);
    if (reg && reg.active) {
      reg.active.postMessage({ type: "LEX_SYNC_FAVORITES", favorites: getFavorites().map((f) => f.idBoe) });
    }
  }

  function hydrateFavoritesHome() {
    const sec = document.getElementById("favorite-laws-section");
    const grid = document.getElementById("favorite-laws-grid");
    if (!sec || !grid) return;
    const favs = getFavorites();
    if (!favs.length) { sec.hidden = true; return; }
    sec.hidden = false;
    grid.innerHTML = favs.map((f) => `
      <a href="/l/${encodeURIComponent(f.idBoe)}/title1" class="law-card">
        <div>
          <div class="norma-meta-tags">
            <span class="tag">${f.idBoe}</span>
            <span class="tag" style="background:var(--primary-soft);color:var(--primary);">★ Offline</span>
          </div>
          <h3>${String(f.titulo || f.idBoe).replace(/</g, "&lt;")}</h3>
        </div>
      </a>
    `).join("");
  }

  function mountPwaBadge() {
    if (!isStandalone) return;
    const dockBtn = document.getElementById("lex-pwa-badge");
    if (!dockBtn || dockBtn.dataset.pwaBound === "1") return;
    dockBtn.dataset.pwaBound = "1";
    dockBtn.hidden = false;

    const iconSvg = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M17.5 19H9a5 5 0 0 1-1.2-9.85A6 6 0 0 1 19.5 11a4 4 0 0 1-2 8z"/></svg>`;
    const update = () => {
      const online = navigator.onLine;
      const favCount = getFavorites().length;
      dockBtn.classList.toggle("is-offline", !online);
      dockBtn.innerHTML = `${iconSvg}<span class="lex-pwa-dot" aria-hidden="true"></span>${favCount > 0 ? `<span class="lex-bar-badge">${favCount}</span>` : ""}`;
      const label = `${online ? "Online" : "Sin conexión"} · ${favCount} fav. offline (pulsar para sincronizar)`;
      dockBtn.title = label;
      dockBtn.setAttribute("aria-label", label);
    };
    update();
    dockBtn.onclick = () => {
      dockBtn.classList.add("is-syncing");
      Promise.resolve(syncNow()).finally(() => {
        setTimeout(() => dockBtn.classList.remove("is-syncing"), 450);
      });
    };
    window.addEventListener("online", () => { update(); syncNow(); });
    window.addEventListener("offline", update);
    window.addEventListener("lex-favorites-changed", update);
  }

  function registerSW() {
    if (!("serviceWorker" in navigator)) return;
    const delay = isStandalone ? 250 : 1200;
    setTimeout(() => {
      navigator.serviceWorker.register("/sw.js", { scope: "/", updateViaCache: "none" })
        .then(() => {
          if (isStandalone && navigator.storage && navigator.storage.persist) {
            navigator.storage.persist().catch(() => {});
          }
        })
        .catch(() => {});
    }, delay);
  }

  // Auto-appearing & auto-dismissing floating toast for installing the App
  function setupInstallToast() {
    if (isStandalone) return;
    const toast = document.getElementById("install-app-toast");
    const btnOk = document.getElementById("btn-install-toast-ok");
    const btnClose = document.getElementById("btn-install-toast-close");
    if (!toast || !btnOk || !btnClose) return;

    const lastDismissed = Number(localStorage.getItem(INSTALL_DISMISS_KEY) || "0");
    if (lastDismissed && Date.now() - lastDismissed < INSTALL_DISMISS_MS) return;

    let deferredPrompt = null;
    let hideTimer = null;
    const ua = navigator.userAgent || "";
    const isIOS = /iPad|iPhone|iPod/.test(ua);

    const dismiss = (remember = false) => {
      if (hideTimer) clearTimeout(hideTimer);
      toast.classList.remove("show");
      if (remember) localStorage.setItem(INSTALL_DISMISS_KEY, String(Date.now()));
      setTimeout(() => { toast.hidden = true; }, 380);
    };

    const showToast = () => {
      if (!toast.hidden) return;
      toast.hidden = false;
      requestAnimationFrame(() => toast.classList.add("show"));
      // Auto-dismiss after 9 seconds so it never clutters the screen
      hideTimer = setTimeout(() => dismiss(false), 9000);
    };

    btnClose.onclick = () => dismiss(true);
    btnOk.onclick = async () => {
      if (deferredPrompt) {
        deferredPrompt.prompt();
        await deferredPrompt.userChoice.catch(() => {});
        deferredPrompt = null;
        dismiss(true);
        return;
      }
      if (isIOS) {
        alert("Para instalar en iOS: pulsa el botón Compartir en Safari y selecciona 'Añadir a pantalla de inicio'.");
      } else {
        alert("Para instalar la App: abre el menú del navegador y elige 'Instalar Código Jurídico'.");
      }
      dismiss(true);
    };

    window.addEventListener("beforeinstallprompt", (ev) => {
      ev.preventDefault();
      deferredPrompt = ev;
      setTimeout(showToast, 2200);
    });

    if (isIOS) {
      setTimeout(showToast, 3200);
    }
  }

  // Per-law Web Push notification button
  function urlBase64ToUint8Array(base64String) {
    const padding = "=".repeat((4 - (base64String.length % 4)) % 4);
    const base64 = (base64String + padding).replace(/-/g, "+").replace(/_/g, "/");
    const rawData = window.atob(base64);
    return Uint8Array.from([...rawData].map((ch) => ch.charCodeAt(0)));
  }

  async function ensurePushSubscription(reg) {
    let sub = await reg.pushManager.getSubscription().catch(() => null);
    if (!sub) {
      const keyResp = await fetch("/api/v1/push/vapid-key");
      if (!keyResp.ok) throw new Error("No se pudo obtener la clave VAPID");
      const { publicKey } = await keyResp.json();
      sub = await reg.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: urlBase64ToUint8Array(publicKey),
      });
    }
    return sub;
  }

  async function subscribeEndpointToLaws(sub, lawIds) {
    const subJSON = sub.toJSON();
    const p256dh = (subJSON.keys && subJSON.keys.p256dh) || "";
    const auth = (subJSON.keys && subJSON.keys.auth) || "";
    let okCount = 0;
    for (const rawId of lawIds) {
      const idBoe = String(rawId || "").toUpperCase();
      if (!idBoe) continue;
      const resp = await fetch("/api/v1/push/subscribe", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ endpoint: sub.endpoint, p256dh, auth, idBoe }),
      }).catch(() => null);
      if (resp && resp.ok) okCount++;
    }
    return okCount;
  }

  async function enablePushForLaws(lawIds) {
    if (!("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window)) {
      return { ok: false, reason: "unsupported" };
    }
    const perm = Notification.permission === "granted"
      ? "granted"
      : await Notification.requestPermission();
    if (perm !== "granted") {
      return { ok: false, reason: "denied" };
    }
    const reg = await navigator.serviceWorker.ready.catch(() => null);
    if (!reg) return { ok: false, reason: "no-sw" };
    const sub = await ensurePushSubscription(reg);
    const count = await subscribeEndpointToLaws(sub, lawIds || []);
    return { ok: true, count };
  }

  async function syncExistingPushForLaws(lawIds) {
    if (!Array.isArray(lawIds) || !lawIds.length) return 0;
    if (!("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window)) return 0;
    if (Notification.permission !== "granted") return 0;
    const reg = await navigator.serviceWorker.ready.catch(() => null);
    if (!reg) return 0;
    const sub = await ensurePushSubscription(reg).catch(() => null);
    if (!sub) return 0;
    return subscribeEndpointToLaws(sub, lawIds);
  }

  async function initPushLawButton() {
    const btn = document.getElementById("btn-push-law");
    if (!btn || !("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window)) {
      return;
    }
    const idBoe = (btn.dataset.idBoe || "").toUpperCase();
    if (!idBoe) return;
    btn.hidden = false;

    const setUI = (following) => {
      btn.classList.toggle("active", following);
      btn.textContent = following ? "🔔 Siguiendo" : "🔔 Seguir";
      btn.setAttribute("aria-pressed", following ? "true" : "false");
    };

    const isAccountFollowing = () => Boolean(
      window.LEX_WORKSPACE && typeof window.LEX_WORKSPACE.isFollowing === "function" && window.LEX_WORKSPACE.isFollowing(idBoe)
    );

    if (isAccountFollowing()) {
      setUI(true);
    }

    const reg = await navigator.serviceWorker.ready.catch(() => null);
    if (!reg) return;

    let sub = await reg.pushManager.getSubscription().catch(() => null);
    if (sub) {
      const resp = await fetch(`/api/v1/push/status?endpoint=${encodeURIComponent(sub.endpoint)}&idBoe=${encodeURIComponent(idBoe)}`).catch(() => null);
      if (resp && resp.ok) {
        const data = await resp.json().catch(() => ({}));
        setUI(Boolean(data.following) || isAccountFollowing());
      } else if (isAccountFollowing()) {
        setUI(true);
      }
    } else if (isAccountFollowing()) {
      setUI(true);
    }

    btn.onclick = async () => {
      try {
        const currentlyFollowing = btn.classList.contains("active") || isAccountFollowing();
        sub = await reg.pushManager.getSubscription().catch(() => null);

        if (currentlyFollowing) {
          if (sub) {
            await fetch("/api/v1/push/unsubscribe", {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ endpoint: sub.endpoint, idBoe }),
            }).catch(() => {});
          }
          setUI(false);
          return;
        }

        const perm = await Notification.requestPermission();
        if (perm !== "granted") {
          if (!isAccountFollowing()) {
            alert("Activa las notificaciones en tu navegador para seguir los cambios de esta ley.");
          }
          return;
        }
        sub = await ensurePushSubscription(reg);
        const count = await subscribeEndpointToLaws(sub, [idBoe]);
        if (count > 0) setUI(true);
      } catch (err) {
        if (!isAccountFollowing()) {
          alert("No se pudo activar la notificación para esta ley.");
        }
      }
    };
  }

  function reinitPWA() {
    mountPwaBadge();
    hydrateFavoritesHome();
    initPushLawButton();
  }

  window.LEX_PWA = {
    isStandalone,
    isFavorite,
    getFavorites,
    toggleFavorite,
    syncNow,
    enablePushForLaws,
    syncExistingPushForLaws,
    reinit: reinitPWA,
  };

  document.addEventListener("DOMContentLoaded", () => {
    registerSW();
    mountPwaBadge();
    setupInstallToast();
    hydrateFavoritesHome();
    initPushLawButton();
    window.addEventListener("lex-favorites-changed", hydrateFavoritesHome);
  });
})();

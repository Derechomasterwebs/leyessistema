(() => {
  "use strict";

  const FAV_KEY = "lex_favorite_laws_v1";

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

  function isFavorite(idBoe) {
    return Boolean(readFavs()[idBoe]);
  }
  function getFavorites() {
    return Object.values(readFavs());
  }

  async function toggleFavorite(meta) {
    const idBoe = meta && meta.idBoe;
    if (!idBoe) return false;
    const favs = readFavs();
    let added = false;
    if (favs[idBoe]) {
      delete favs[idBoe];
    } else {
      favs[idBoe] = {
        idBoe,
        titulo: meta.titulo || idBoe,
        fechaAct: meta.fechaActualizacionBoe || "",
      };
      added = true;
    }
    writeFavs(favs);

    if ("serviceWorker" in navigator) {
      const reg = await navigator.serviceWorker.ready.catch(() => null);
      if (reg && reg.active) {
        reg.active.postMessage({
          type: added ? "LEX_CACHE_FAVORITE" : "LEX_REMOVE_FAVORITE",
          idBoe,
        });
      }
    }
    return added;
  }

  async function syncNow() {
    if (!("serviceWorker" in navigator)) return;
    const reg = await navigator.serviceWorker.ready.catch(() => null);
    if (reg && reg.active) {
      reg.active.postMessage({
        type: "LEX_SYNC_FAVORITES",
        favorites: getFavorites().map((f) => f.idBoe),
      });
    }
  }

  function mountPwaBadge() {
    if (!isStandalone || document.getElementById("lex-pwa-badge")) return;
    const badge = document.createElement("button");
    badge.id = "lex-pwa-badge";
    badge.type = "button";
    Object.assign(badge.style, {
      position: "fixed",
      bottom: "12px",
      right: "12px",
      zIndex: "9985",
      fontSize: "0.72rem",
      padding: "5px 10px",
      borderRadius: "999px",
      border: "1px solid var(--border, #cbd5e1)",
      background: "var(--surface, #fff)",
      color: "var(--text-muted, #475569)",
      cursor: "pointer",
      boxShadow: "0 2px 8px rgba(0,0,0,0.12)",
    });
    const update = () => {
      const count = getFavorites().length;
      const online = navigator.onLine ? "Online" : "Offline";
      badge.textContent = `${navigator.onLine ? "●" : "○"} ${online} · ${count} fav.`;
    };
    update();
    badge.onclick = () => syncNow();
    window.addEventListener("online", () => { update(); syncNow(); });
    window.addEventListener("offline", update);
    window.addEventListener("lex-favorites-changed", update);
    document.body.appendChild(badge);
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

  function hydrateFavoritesHome() {
    const sec = document.getElementById("favorite-laws-section");
    const grid = document.getElementById("favorite-laws-grid");
    if (!sec || !grid) return;
    const favs = getFavorites();
    if (!favs.length) {
      sec.hidden = true;
      return;
    }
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

  function setupInstallButton() {
    if (isStandalone) return;
    const btn = document.getElementById("btn-install-app");
    let deferredPrompt = null;
    const ua = navigator.userAgent || "";
    const isIOS = /iPad|iPhone|iPod/.test(ua);
    const isWin = /Windows/.test(ua);

    if (btn && (isIOS || isWin)) {
      btn.hidden = false;
      btn.onclick = async () => {
        if (deferredPrompt) {
          deferredPrompt.prompt();
          await deferredPrompt.userChoice.catch(() => {});
          deferredPrompt = null;
          btn.hidden = true;
          return;
        }
        if (isIOS) {
          alert("Para instalar en iOS: pulsa el botón Compartir en Safari y selecciona 'Añadir a pantalla de inicio'.");
        } else {
          alert("Para instalar en Windows: abre el menú del navegador (Edge/Chrome) y elige 'Instalar Código Jurídico'.");
        }
      };
    }

    window.addEventListener("beforeinstallprompt", (ev) => {
      ev.preventDefault();
      deferredPrompt = ev;
      if (btn) btn.hidden = false;
    });
  }

  window.LEX_PWA = { isStandalone, isFavorite, getFavorites, toggleFavorite, syncNow };

  document.addEventListener("DOMContentLoaded", () => {
    registerSW();
    mountPwaBadge();
    setupInstallButton();
    hydrateFavoritesHome();
    window.addEventListener("lex-favorites-changed", hydrateFavoritesHome);
  });
})();

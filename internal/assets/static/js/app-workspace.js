/* ==========================================================================
   LEX Workspace: Slim vertical right rail (Edge / Samsung Internet style)
   on desktop, compact bottom bar on mobile, user-controlled internal tabs
   (+ button or right-click menu on internal links), internal bookmarks
   (separate from offline favorites), universal Telegram login/sync,
   active sessions manager, PIN-protected delete-all, integrated AI button,
   server PDF queue toast with % & Telegram send, and Telegram law follows.
   ========================================================================== */
(() => {
  "use strict";

  if (window.location.pathname.startsWith("/admin")) return;

  const TABS_KEY = "lex_workspace_tabs_v1";
  const BM_KEY = "lex_internal_bookmarks_v1";
  const RAIL_KEY = "lex_rail_collapsed_v1";
  const MAX_TABS = 24;
  const MAX_BMS = 200;

  const state = {
    tabs: [],
    activeTabId: "",
    bookmarks: [],
    follows: new Set(),
    me: { botConfigured: false, botUsername: "", botUrl: "", status: "guest", user: null },
    pdfJobs: new Map(),
    openPopover: null, // "tabs" | "bookmarks" | "account" | null
    syncTimer: null,
    railCollapsed: localStorage.getItem(RAIL_KEY) === "1",
  };

  function esc(s) {
    return String(s || "").replace(/[&<>"']/g, (c) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
    }[c]));
  }

  function safeRelUrl(u) {
    const s = String(u || "").trim();
    if (!s || !s.startsWith("/") || s.startsWith("//")) return "/";
    return s;
  }

  function isInternalLinkHref(rawHref) {
    if (!rawHref) return false;
    let u;
    try {
      u = new URL(rawHref, window.location.origin);
    } catch {
      return false;
    }
    if (u.origin !== window.location.origin) return false;
    const p = u.pathname;
    if (p.startsWith("/admin") || p.startsWith("/api/") || p.startsWith("/static/")) return false;
    if (/\/pdf$/i.test(p)) return false;
    return p === "/" || p.startsWith("/l/") || p === "/buscar" || p === "/novedades" ||
      p === "/tablon" || p.startsWith("/jurisprudencia/") || p.startsWith("/sentencias/");
  }

  function genId() {
    if (window.crypto && crypto.randomUUID) return crypto.randomUUID().slice(0, 12);
    return Math.random().toString(36).slice(2, 10) + Date.now().toString(36).slice(-4);
  }

  const SVG = {
    collapse: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="m13 17 5-5-5-5M6 17l5-5-5-5"/></svg>`,
    expand:   `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="m11 17-5-5 5-5M18 17l-5-5 5-5"/></svg>`,
    ai:       `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3l1.9 5.3L19 10.2l-5.1 1.9L12 17.4l-1.9-5.3L5 10.2l5.1-1.9L12 3z"/><path d="M19 3v3M20.5 4.5h-3"/></svg>`,
    layers:   `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="4" width="12" height="12" rx="2"/><path d="M8 20h10a2 2 0 0 0 2-2V8"/></svg>`,
    plus:     `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>`,
    bookmark: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M6 4h12a1 1 0 0 1 1 1v16l-7-4-7 4V5a1 1 0 0 1 1-1z"/></svg>`,
    download: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3v12m0 0-4-4m4 4 4-4M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2"/></svg>`,
    user:     `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="8" r="4"/><path d="M4 20c0-3.8 3.6-6 8-6s8 2.2 8 6"/></svg>`,
    home:     `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M3 10.5 12 3l9 7.5V20a1 1 0 0 1-1 1h-5.5v-6h-5v6H4a1 1 0 0 1-1-1z"/></svg>`,
    search:   `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg>`,
    news:     `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M4 5h16v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V5z"/><path d="M8 9h8M8 13h8M8 17h4"/></svg>`,
    shield:   `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3 4 6v6c0 5 3.4 8.5 8 9 4.6-.5 8-4 8-9V6l-8-3z"/></svg>`,
  };

  function tabCanonicalKey(t) {
    const idBoe = String(t.idBoe || "").toUpperCase();
    if (idBoe && /^BOE-[A-Z]-\d{4}-\d+$/.test(idBoe)) return "law:" + idBoe;
    const raw = safeRelUrl(t.url || "/");
    const mLaw = raw.match(/^\/l\/(BOE-[A-Z]-\d{4}-\d+)/i);
    if (mLaw) return "law:" + mLaw[1].toUpperCase();
    const path = raw.split("?")[0].split("#")[0].replace(/\/+$/, "") || "/";
    return "path:" + path;
  }

  function dedupeTabs(list, preferredActiveId) {
    const out = [];
    const seenIds = new Set();
    const seenKeys = new Map();
    for (const raw of list) {
      if (!raw || !raw.url) continue;
      const t = { ...raw, url: safeRelUrl(raw.url) };
      const key = tabCanonicalKey(t);
      if (seenKeys.has(key)) {
        const idx = seenKeys.get(key);
        if (t.id === preferredActiveId || (!out[idx].active && t.active)) {
          out[idx] = { ...out[idx], ...t };
        }
        continue;
      }
      if (!t.id || seenIds.has(t.id)) {
        t.id = genId();
      }
      seenIds.add(t.id);
      seenKeys.set(key, out.length);
      out.push(t);
    }
    return out.slice(0, MAX_TABS);
  }

  function tabAbbrev(t) {
    const u = String(t.url || "");
    const tit = String(t.title || "").trim();
    if (u === "/" || tit === "Inicio") return "INICIO";
    if (u.startsWith("/buscar")) return "BUSCAR";
    if (u.startsWith("/novedades")) return "NOV";
    if (u.startsWith("/tablon")) return "TAB";
    if (u.startsWith("/privacidad")) return "PRIV";
    if (u.startsWith("/sentencias/")) return "ST";
    if (u.startsWith("/jurisprudencia/")) return "TS";
    const lower = tit.toLowerCase();
    if (lower.includes("constitución española")) return "CE";
    if (lower.includes("código civil")) return "CC";
    if (lower.includes("código penal")) return "CP";
    if (lower.includes("enjuiciamiento civil")) return "LEC";
    if (lower.includes("enjuiciamiento criminal")) return "LECr";
    if (lower.includes("estatuto de los trabajadores")) return "ET";
    if (lower.includes("procedimiento administrativo")) return "LPAC";
    if (lower.includes("régimen jurídico del sector público")) return "LRJ";
    if (lower.includes("general tributaria")) return "LGT";
    if (lower.includes("contratos del sector público")) return "LCSP";
    if (lower.includes("jurisdicción social")) return "LRJS";
    if (lower.includes("jurisdicción contencioso")) return "LJCA";
    if (lower.includes("protección de datos")) return "LOPD";
    if (lower.includes("poder judicial")) return "LOPJ";
    if (lower.includes("arrendamientos urbanos")) return "LAU";
    if (lower.includes("propiedad horizontal")) return "LPH";
    if (lower.includes("hipotecaria")) return "LH";
    if (lower.includes("concursal")) return "TRLC";
    if (lower.includes("sociedades de capital")) return "LSC";
    const mNum = tit.match(/\b(\d{1,3})\/\d{4}\b/);
    if (mNum) return "L" + mNum[1];
    const clean = tit.replace(/[^A-Za-zÁÉÍÓÚÑáéíóúñ0-9\s]/g, "").trim();
    const words = clean.split(/\s+/).filter((w) => w.length > 2);
    if (words.length >= 2) return (words[0][0] + words[1][0]).toUpperCase();
    if (words.length === 1) return words[0].slice(0, 3).toUpperCase();
    if (t.idBoe) return t.idBoe.slice(-3);
    return "§";
  }

  function tabChipContent(t) {
    const ab = tabAbbrev(t);
    if (ab === "INICIO") return SVG.home;
    if (ab === "BUSCAR") return SVG.search;
    if (ab === "NOV" || ab === "TAB") return SVG.news;
    if (ab === "PRIV") return SVG.shield;
    return `<span>${esc(ab)}</span>`;
  }

  function currentPageMeta() {
    const url = safeRelUrl(window.location.pathname + window.location.search + window.location.hash);
    const marker = document.getElementById("norma-meta-marker");
    const mLaw = window.location.pathname.match(/^\/l\/(BOE-[A-Z]-\d{4}-\d+)(?:\/([a-z0-9-]+))?/i);
    const params = new URLSearchParams(window.location.search);
    const hashParams = new URLSearchParams(window.location.hash.replace(/^#/, ""));
    let title = (document.title || "Inicio").split("|")[0].split("—")[0].trim();
    if (marker && marker.dataset.titulo) {
      title = marker.dataset.titulo.trim().slice(0, 140);
    }
    if (window.location.pathname === "/") title = "Inicio";
    else if (window.location.pathname === "/buscar") title = "Buscar: " + (params.get("q") || "").slice(0, 32);
    else if (window.location.pathname === "/novedades") title = "Novedades";
    else if (window.location.pathname === "/tablon") title = "Tablón";
    return {
      url,
      title: title || "Ley",
      idBoe: mLaw ? mLaw[1].toUpperCase() : (marker?.dataset.idBoe || ""),
      bloque: mLaw ? (mLaw[2] || "title1") : "",
      artSlug: hashParams.get("art") || "",
      fecha: params.get("fecha") || document.getElementById("case-date-input")?.value || "",
    };
  }

  function loadLocal() {
    try {
      const t = JSON.parse(localStorage.getItem(TABS_KEY) || "null");
      if (t && Array.isArray(t.tabs)) {
        state.activeTabId = t.activeTabId || "";
        state.tabs = dedupeTabs(t.tabs, state.activeTabId);
        if (!state.tabs.some((x) => x.id === state.activeTabId) && state.tabs.length) {
          state.activeTabId = state.tabs[0].id;
        }
      }
    } catch {}
    try {
      const b = JSON.parse(localStorage.getItem(BM_KEY) || "null");
      if (Array.isArray(b)) state.bookmarks = b.slice(0, MAX_BMS);
    } catch {}
  }

  function saveLocalTabs() {
    try {
      localStorage.setItem(TABS_KEY, JSON.stringify({
        tabs: state.tabs.slice(0, MAX_TABS),
        activeTabId: state.activeTabId,
      }));
    } catch {}
    scheduleServerTabSync();
  }

  function saveLocalBookmarks() {
    try {
      localStorage.setItem(BM_KEY, JSON.stringify(state.bookmarks.slice(0, MAX_BMS)));
    } catch {}
  }

  function isLoggedIn() {
    return !!(state.me && state.me.user && state.me.status !== "guest");
  }

  let lastTabsHash = "";
  function scheduleServerTabSync() {
    if (!isLoggedIn()) return;
    clearTimeout(state.syncTimer);
    state.syncTimer = setTimeout(() => {
      const payloadTabs = state.tabs.map((t) => ({
        id: t.id,
        url: safeRelUrl(t.url),
        title: t.title || "",
        idBoe: t.idBoe || "",
        bloque: t.bloque || "",
        artSlug: t.artSlug || "",
        fecha: t.fecha || "",
        scrollY: Math.round(t.scrollY || 0),
        active: t.id === state.activeTabId,
      }));
      const h = JSON.stringify(payloadTabs.map((t) => [t.id, t.url, t.title, t.fecha, t.active, Math.floor(t.scrollY / 200)]));
      if (h === lastTabsHash) return;
      lastTabsHash = h;
      fetch("/api/v1/user/tabs", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin",
        body: JSON.stringify({ tabs: payloadTabs }),
      }).catch(() => {});
    }, 900);
  }

  async function pullAndMergeServerData() {
    if (!isLoggedIn()) return;
    try {
      const [tr, br, fr] = await Promise.all([
        fetch("/api/v1/user/tabs", { credentials: "same-origin" }),
        fetch("/api/v1/user/bookmarks", { credentials: "same-origin" }),
        fetch("/api/v1/user/follows", { credentials: "same-origin" }),
      ]);
      if (tr.ok) {
        const td = await tr.json();
        const serverTabs = Array.isArray(td.tabs) ? td.tabs : [];
        if (serverTabs.length > 0) {
          // Deduplicate strictly by canonical key (law ID or pathname) so duplicates never pile up.
          state.tabs = dedupeTabs([...state.tabs, ...serverTabs], state.activeTabId);
          if (!state.tabs.some((x) => x.id === state.activeTabId) && state.tabs.length) {
            state.activeTabId = state.tabs[0].id;
          }
          renderTabs();
        }
        scheduleServerTabSync();
      }
      if (br.ok) {
        const bd = await br.json();
        const serverBms = Array.isArray(bd.bookmarks) ? bd.bookmarks : [];
        const localOnly = state.bookmarks.filter((lb) => !serverBms.some((sb) => sb.url === lb.url && sb.title === lb.title));
        for (const lb of localOnly) {
          fetch("/api/v1/user/bookmarks", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            credentials: "same-origin",
            body: JSON.stringify(lb),
          }).catch(() => {});
        }
        state.bookmarks = [...serverBms, ...localOnly].slice(0, MAX_BMS);
        saveLocalBookmarks();
        if (state.openPopover === "bookmarks") renderBookmarksPopover();
      }
      if (fr.ok) {
        const fd = await fr.json();
        state.follows = new Set((fd.follows || []).map((f) => String(f.idBoe || "").toUpperCase()).filter(Boolean));
        syncFollowButtonUI();
        const followIds = [...state.follows];
        if (followIds.length > 0 && window.LEX_PWA) {
          const syncKey = "lex_push_synced_" + followIds.slice().sort().join(",");
          if ("Notification" in window && Notification.permission === "granted" && sessionStorage.getItem(syncKey) !== "1") {
            if (typeof window.LEX_PWA.syncExistingPushForLaws === "function") {
              window.LEX_PWA.syncExistingPushForLaws(followIds).then((n) => {
                if (n > 0) sessionStorage.setItem(syncKey, "1");
              }).catch(() => {});
            }
          } else if ("Notification" in window && "PushManager" in window && Notification.permission === "default" && sessionStorage.getItem("lex_push_prompted_v1") !== "1") {
            sessionStorage.setItem("lex_push_prompted_v1", "1");
            const n = followIds.length;
            showSubtleToast(
              `🔔 Sigues <strong>${n} ${n === 1 ? "ley" : "leyes"}</strong> en tu cuenta. ¿Activar también avisos Push en este dispositivo?`,
              {
                label: "Activar avisos",
                onClick: async () => {
                  if (typeof window.LEX_PWA.enablePushForLaws !== "function") return;
                  const res = await window.LEX_PWA.enablePushForLaws(followIds);
                  if (res && res.ok) {
                    sessionStorage.setItem(syncKey, "1");
                    showSubtleToast(`✅ Avisos Push activados en este dispositivo (${res.count || n} ${n === 1 ? "ley" : "leyes"}).`);
                  }
                },
              },
            );
          }
        }
      }
    } catch {}
  }

  async function fetchAuthState() {
    try {
      const r = await fetch("/api/v1/ai/me", { credentials: "same-origin" });
      if (r.ok) {
        state.me = await r.json();
        renderAccountBtn();
        syncFollowButtonUI();
        if (isLoggedIn()) {
          await pullAndMergeServerData();
        }
        if (state.openPopover === "account") renderAccountPopover();
      }
    } catch {}
  }

  // Always update the CURRENT active tab on normal page navigation (or focus existing tab for same law).
  function ensureCurrentTab() {
    const meta = currentPageMeta();
    const key = tabCanonicalKey(meta);
    const sameTab = state.tabs.find((t) => tabCanonicalKey(t) === key);
    if (sameTab) {
      state.activeTabId = sameTab.id;
      Object.assign(sameTab, meta);
      saveLocalTabs();
      return;
    }
    const existing = state.tabs.find((t) => t.id === state.activeTabId);
    if (existing) {
      Object.assign(existing, meta);
      saveLocalTabs();
      return;
    }
    if (state.tabs.length > 0) {
      state.activeTabId = state.tabs[0].id;
      Object.assign(state.tabs[0], meta);
      saveLocalTabs();
      return;
    }
    const newTab = { id: genId(), scrollY: 0, ...meta };
    state.tabs.push(newTab);
    state.activeTabId = newTab.id;
    saveLocalTabs();
  }

  /* ---------- Build Vertical Right Rail DOM ---------- */
  const bar = document.createElement("aside");
  bar.id = "lex-tabs-bar";
  bar.setAttribute("aria-label", "Barra lateral de pestañas, marcadores, cuenta e IA");
  bar.innerHTML = `
    <div class="lex-rail-top">
      <button type="button" class="lex-bar-btn lex-collapse-btn" id="lex-btn-collapse-rail" title="Ocultar barra lateral">${SVG.collapse}</button>
      <button type="button" class="lex-bar-btn lex-ai-dock-btn" id="lex-btn-ai-dock" title="Leia — Asistente jurídico">${SVG.ai}<span class="lex-btn-text"> Leia</span></button>
      <button type="button" class="lex-bar-btn" id="lex-btn-tabs-pop" title="Pestañas abiertas">${SVG.layers}<span class="lex-bar-badge" id="lex-tabs-count">1</span></button>
    </div>
    <div class="lex-bar-divider"></div>
    <div class="lex-tabs-scroll" id="lex-tabs-scroll"></div>
    <button type="button" class="lex-bar-btn" id="lex-btn-new-tab" title="Abrir nueva pestaña">${SVG.plus}</button>
    <div class="lex-bar-divider"></div>
    <div class="lex-rail-bottom">
      <button type="button" class="lex-bar-btn" id="lex-btn-bookmarks" title="Marcadores internos">${SVG.bookmark}<span class="lex-btn-text"> Marcadores</span></button>
      <button type="button" class="lex-bar-btn" id="lex-btn-pdf-dock" title="Descargas PDF en cola" hidden>${SVG.download}<span class="lex-bar-badge" id="lex-pdf-count">0</span></button>
      <button type="button" class="lex-bar-btn lex-pwa-btn" id="lex-pwa-badge" title="Estado offline y favoritas" hidden></button>
      <button type="button" class="lex-bar-btn" id="lex-btn-account" title="Cuenta Telegram">${SVG.user}<span class="lex-btn-text"> Cuenta</span></button>
    </div>
  `;

  const expandBtn = document.createElement("button");
  expandBtn.id = "lex-rail-expand-btn";
  expandBtn.type = "button";
  expandBtn.title = "Mostrar barra lateral";
  expandBtn.setAttribute("aria-label", "Mostrar barra lateral");
  expandBtn.innerHTML = SVG.expand;

  const popover = document.createElement("div");
  popover.id = "lex-workspace-popover";
  popover.className = "lex-popover";
  popover.hidden = true;

  const ctxMenu = document.createElement("div");
  ctxMenu.id = "lex-link-ctx-menu";
  ctxMenu.hidden = true;

  const pdfStack = document.createElement("div");
  pdfStack.id = "lex-pdf-toast-stack";

  const subtleToast = document.createElement("div");
  subtleToast.id = "lex-subtle-toast";
  subtleToast.hidden = true;

  const navProgress = document.createElement("div");
  navProgress.id = "lex-nav-progress";
  navProgress.setAttribute("aria-hidden", "true");

  function applyRailCollapsed() {
    document.documentElement.classList.toggle("lex-pre-rail-collapsed", state.railCollapsed);
    document.body.classList.toggle("lex-rail-collapsed", state.railCollapsed);
  }

  function mount() {
    document.body.appendChild(navProgress);
    document.body.appendChild(bar);
    document.body.appendChild(expandBtn);
    document.body.appendChild(popover);
    document.body.appendChild(ctxMenu);
    document.body.appendChild(pdfStack);
    document.body.appendChild(subtleToast);
    document.body.classList.add("has-lex-bar");
    applyRailCollapsed();
    requestAnimationFrame(() => document.body.classList.add("lex-rail-ready"));
    if (window.LEX_PWA && typeof window.LEX_PWA.reinit === "function") {
      try { window.LEX_PWA.reinit(); } catch {}
    }

    const header = document.getElementById("topbar");
    if (header) {
      const syncTopbarH = () => {
        const h = Math.round(header.getBoundingClientRect().height || 58);
        document.documentElement.style.setProperty("--lex-topbar-real-h", h + "px");
      };
      syncTopbarH();
      if (window.ResizeObserver) {
        new ResizeObserver(syncTopbarH).observe(header);
      } else {
        window.addEventListener("resize", syncTopbarH, { passive: true });
      }
    }

    document.getElementById("lex-btn-collapse-rail").onclick = () => {
      state.railCollapsed = true;
      localStorage.setItem(RAIL_KEY, "1");
      closePopover();
      applyRailCollapsed();
    };
    expandBtn.onclick = () => {
      state.railCollapsed = false;
      localStorage.setItem(RAIL_KEY, "0");
      applyRailCollapsed();
    };

    document.getElementById("lex-btn-new-tab").onclick = () => openInNewTab("/", "Inicio");
    document.getElementById("lex-btn-tabs-pop").onclick = () => togglePopover("tabs");
    document.getElementById("lex-btn-bookmarks").onclick = () => togglePopover("bookmarks");
    document.getElementById("lex-btn-account").onclick = () => togglePopover("account");
    document.getElementById("lex-btn-pdf-dock").onclick = () => renderPDFStack();
    document.getElementById("lex-btn-ai-dock").onclick = () => {
      closePopover();
      if (window.LEX_AI && typeof window.LEX_AI.toggle === "function") {
        window.LEX_AI.toggle();
      }
    };

    // Hide popovers / context menu when clicking outside.
    // Use composedPath() so innerHTML re-renders inside the popover never detach e.target
    // and mistakenly trigger an outside-click close.
    document.addEventListener("click", (e) => {
      const path = typeof e.composedPath === "function" ? e.composedPath() : [];
      const inPopover = path.includes(popover) || popover.contains(e.target);
      const inBar = path.includes(bar) || bar.contains(e.target);
      if (!popover.hidden && !inPopover && !inBar) {
        closePopover();
      }
      const inCtx = path.includes(ctxMenu) || ctxMenu.contains(e.target);
      if (!ctxMenu.hidden && !inCtx) {
        hideCtxMenu();
      }
    });

    // Soft-navigate normal left-clicks on internal links to avoid full-page flashes.
    document.addEventListener("click", (e) => {
      if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      const a = e.target.closest("a[href]");
      if (!a) return;
      if (a.target && a.target !== "_self") return;
      if (a.hasAttribute("download") || a.dataset.noSpa !== undefined) return;
      if (a.hasAttribute("data-bm-go")) return;
      const rawHref = a.getAttribute("href") || "";
      if (!rawHref || rawHref.startsWith("#")) return;
      if (!isInternalLinkHref(rawHref)) return;
      let abs;
      try { abs = new URL(rawHref, window.location.origin); } catch { return; }
      const sameDoc = abs.pathname === window.location.pathname && abs.search === window.location.search;
      if (sameDoc && abs.hash) return; // let browser handle in-page hash jumps
      e.preventDefault();
      if (!popover.hidden) closePopover();
      const relUrl = safeRelUrl(abs.pathname + abs.search + abs.hash);
      navigateInPlace(relUrl, { push: true });
    });

    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape") {
        hideCtxMenu();
        closePopover();
      }
    });

    // Right-click custom context menu on internal links (desktop)
    document.addEventListener("contextmenu", (e) => {
      if (e.shiftKey) return; // Shift+RightClick keeps native browser menu
      const a = e.target.closest("a[href]");
      if (!a) return;
      const href = a.getAttribute("href") || "";
      if (!isInternalLinkHref(href)) return;
      e.preventDefault();
      const abs = new URL(href, window.location.origin);
      const relUrl = safeRelUrl(abs.pathname + abs.search + abs.hash);
      const label = (a.innerText || a.title || relUrl).trim().slice(0, 60);
      showLinkCtxMenu(e.clientX, e.clientY, relUrl, label);
    });

    // Intercept PDF downloads on norma pages to use bounded server queue with % + Telegram option
    document.addEventListener("click", (e) => {
      const a = e.target.closest('a[href*="/pdf"]');
      if (!a || e.ctrlKey || e.metaKey || e.shiftKey) return;
      const href = a.getAttribute("href") || "";
      const m = href.match(/^\/l\/(BOE-[A-Z]-\d{4}-\d+)\/pdf(?:\?(.*))?$/i);
      if (!m) return;
      e.preventDefault();
      const idBoe = m[1].toUpperCase();
      const q = new URLSearchParams(m[2] || "");
      const fecha = q.get("fecha") || "";
      startPDFJob(idBoe, fecha, false);
    });

    // Explicit open-in-tab helper buttons
    document.addEventListener("click", (e) => {
      const btnNew = e.target.closest("[data-open-tab]");
      if (btnNew) {
        e.preventDefault();
        openInNewTab(btnNew.dataset.openTab, btnNew.dataset.tabTitle || "Ley");
      }
    });

    // Listen to #btn-push-law clicks to sync Telegram follows & show polite toast for guests
    document.addEventListener("click", (e) => {
      const btn = e.target.closest("#btn-push-law");
      if (!btn) return;
      const idBoe = (btn.dataset.idBoe || "").toUpperCase();
      const titulo = btn.dataset.titulo || idBoe;
      if (!idBoe) return;
      if (!isLoggedIn()) {
        showSubtleToast(
          `💡 Inicia sesión gratis con Telegram para recibir también avisos de <strong>${esc(idBoe)}</strong> en tu móvil.`,
          { label: "Conectar Telegram", onClick: () => togglePopover("account") },
        );
        return;
      }
      const already = state.follows.has(idBoe);
      toggleTelegramFollow(idBoe, titulo, !already);
    });

    loadLocal();
    ensureCurrentTab();
    renderTabs();
    renderAccountBtn();
    fetchAuthState();
    syncFollowButtonUI();

    window.addEventListener("popstate", () => {
      navigateInPlace(window.location.pathname + window.location.search + window.location.hash, { push: false });
    });

    // Lightweight anti-drift safeguards: refresh synced state when returning to the tab (45s cooldown)
    // and drop in-memory HTML cache when coming back online.
    let lastVisSyncMs = 0;
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState !== "visible" || !isLoggedIn()) return;
      const now = Date.now();
      if (now - lastVisSyncMs < 45000) return;
      lastVisSyncMs = now;
      pullAndMergeServerData();
    });
    window.addEventListener("online", () => {
      navCache.clear();
      if (isLoggedIn()) pullAndMergeServerData();
    });
  }

  /* ---------- Right-click Context Menu for Internal Links ---------- */
  function hideCtxMenu() {
    ctxMenu.hidden = true;
    ctxMenu.innerHTML = "";
  }

  function showLinkCtxMenu(x, y, relUrl, label) {
    ctxMenu.innerHTML = `
      <button type="button" class="lex-ctx-item" data-ctx="here">📄 Abrir en esta pestaña</button>
      <button type="button" class="lex-ctx-item" data-ctx="newtab">🗂 Abrir en nueva pestaña interna</button>
      <button type="button" class="lex-ctx-item" data-ctx="browser">↗ Abrir en pestaña del navegador</button>
      <div class="lex-ctx-sep"></div>
      <button type="button" class="lex-ctx-item" data-ctx="bookmark">★ Guardar en marcadores internos</button>
      <button type="button" class="lex-ctx-item" data-ctx="copy">🔗 Copiar enlace</button>
    `;
    ctxMenu.hidden = false;
    const rectW = 235;
    const rectH = 195;
    const left = Math.min(x, window.innerWidth - rectW - 10);
    const top = Math.min(y, window.innerHeight - rectH - 10);
    ctxMenu.style.left = Math.max(8, left) + "px";
    ctxMenu.style.top = Math.max(8, top) + "px";

    ctxMenu.querySelectorAll("[data-ctx]").forEach((btn) => {
      btn.onclick = () => {
        const act = btn.dataset.ctx;
        hideCtxMenu();
        if (act === "here") {
          navigateInPlace(relUrl, { push: true });
        } else if (act === "newtab") {
          openInNewTab(relUrl, label || "Ley");
        } else if (act === "browser") {
          window.open(relUrl, "_blank", "noopener,noreferrer");
        } else if (act === "bookmark") {
          const mLaw = relUrl.match(/^\/l\/(BOE-[A-Z]-\d{4}-\d+)/i);
          const bm = {
            id: genId(),
            url: relUrl,
            title: label || relUrl,
            idBoe: mLaw ? mLaw[1].toUpperCase() : "",
            bloque: "",
            artSlug: "",
            fecha: "",
            note: "",
            folder: "",
            createdAt: new Date().toISOString(),
          };
          state.bookmarks.unshift(bm);
          state.bookmarks = state.bookmarks.slice(0, MAX_BMS);
          saveLocalBookmarks();
          if (isLoggedIn()) {
            fetch("/api/v1/user/bookmarks", {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              credentials: "same-origin",
              body: JSON.stringify(bm),
            }).catch(() => {});
          }
          showSubtleToast(`★ Guardado en marcadores internos: <strong>${esc(bm.title)}</strong>`);
        } else if (act === "copy") {
          const full = window.location.origin + relUrl;
          navigator.clipboard?.writeText(full).catch(() => {});
          showSubtleToast("🔗 Enlace copiado al portapapeles.");
        }
      };
    });
  }

  /* ---------- Tabs rendering & hybrid SSR navigation ---------- */
  let lastTabsSignature = "";
  function renderTabs() {
    const sc = document.getElementById("lex-tabs-scroll");
    const cnt = document.getElementById("lex-tabs-count");
    if (cnt) cnt.textContent = String(state.tabs.length);
    if (!sc) return;

    const sig = state.tabs.map((t) => `${t.id}:${tabAbbrev(t)}:${t.title || t.url}`).join("|");
    if (sig === lastTabsSignature && sc.children.length === state.tabs.length) {
      sc.querySelectorAll(".lex-tab-chip").forEach((el) => {
        el.classList.toggle("active", el.dataset.tabId === state.activeTabId);
      });
      if (state.openPopover === "tabs") renderTabsPopover();
      return;
    }
    lastTabsSignature = sig;

    sc.innerHTML = state.tabs.map((t) => {
      const active = t.id === state.activeTabId;
      return `
        <div class="lex-tab-chip ${active ? "active" : ""}" data-tab-id="${esc(t.id)}" title="${esc(t.title || t.url)}">
          ${tabChipContent(t)}
          ${state.tabs.length > 1 ? `<button type="button" class="lex-tab-close" data-close-id="${esc(t.id)}" aria-label="Cerrar pestaña">×</button>` : ""}
        </div>`;
    }).join("");

    sc.querySelectorAll(".lex-tab-chip").forEach((el) => {
      el.onclick = (e) => {
        if (e.target.closest(".lex-tab-close")) return;
        switchToTab(el.dataset.tabId);
      };
    });
    sc.querySelectorAll(".lex-tab-close").forEach((btn) => {
      btn.onclick = (e) => {
        e.stopPropagation();
        closeTab(btn.dataset.closeId);
      };
    });
    if (state.openPopover === "tabs") renderTabsPopover();
  }

  function saveCurrentScroll() {
    const cur = state.tabs.find((t) => t.id === state.activeTabId);
    if (cur) cur.scrollY = window.scrollY || 0;
  }

  async function openInNewTab(url, title) {
    saveCurrentScroll();
    const cleanUrl = safeRelUrl(url);
    const tab = { id: genId(), url: cleanUrl, title: title || "Cargando…", scrollY: 0 };
    state.tabs.push(tab);
    if (state.tabs.length > MAX_TABS) state.tabs.shift();
    state.activeTabId = tab.id;
    renderTabs();
    await navigateInPlace(cleanUrl, { push: true, targetTab: tab });
    saveLocalTabs();
  }

  async function switchToTab(tabId) {
    if (tabId === state.activeTabId) return;
    const target = state.tabs.find((t) => t.id === tabId);
    if (!target) return;
    saveCurrentScroll();
    state.activeTabId = target.id;
    renderTabs();
    await navigateInPlace(target.url, { push: true, targetTab: target, restoreScroll: target.scrollY || 0 });
    saveLocalTabs();
  }

  function closeTab(tabId) {
    const idx = state.tabs.findIndex((t) => t.id === tabId);
    if (idx === -1 || state.tabs.length <= 1) return;
    state.tabs.splice(idx, 1);
    if (state.activeTabId === tabId) {
      const next = state.tabs[Math.min(idx, state.tabs.length - 1)];
      state.activeTabId = next.id;
      navigateInPlace(next.url, { push: true, targetTab: next, restoreScroll: next.scrollY || 0 });
    }
    renderTabs();
    saveLocalTabs();
  }

  const navCache = new Map(); // cacheKey -> { html, ts }
  const NAV_CACHE_MAX = 24;
  const NAV_CACHE_TTL_MS = 90 * 1000;
  let navAbort = null;
  let navProgressTimer = null;

  function startNavProgress() {
    clearTimeout(navProgressTimer);
    navProgressTimer = setTimeout(() => {
      navProgress.classList.remove("done");
      navProgress.classList.add("loading");
    }, 120);
  }

  function finishNavProgress() {
    clearTimeout(navProgressTimer);
    if (navProgress.classList.contains("loading")) {
      navProgress.classList.remove("loading");
      navProgress.classList.add("done");
      setTimeout(() => navProgress.classList.remove("done"), 220);
    }
  }

  function getCachedHtml(key) {
    const hit = navCache.get(key);
    if (!hit) return null;
    if (Date.now() - hit.ts > NAV_CACHE_TTL_MS) {
      navCache.delete(key);
      return null;
    }
    navCache.delete(key);
    navCache.set(key, hit); // refresh LRU order
    return hit.html;
  }

  function setCachedHtml(key, html) {
    navCache.delete(key);
    navCache.set(key, { html, ts: Date.now() });
    if (navCache.size > NAV_CACHE_MAX) {
      const oldest = navCache.keys().next().value;
      navCache.delete(oldest);
    }
  }

  function lawBoeFromPath(pathname) {
    const m = String(pathname || "").match(/^\/l\/(BOE-[A-Z]-\d{4}-\d+)/i);
    return m ? m[1].toUpperCase() : "";
  }

  function syncTopbarFromDoc(doc, cleanUrl) {
    const nextSearch = doc.getElementById("global-search");
    const curSearch = document.getElementById("global-search");
    if (nextSearch && curSearch && document.activeElement !== curSearch) {
      curSearch.value = nextSearch.value || "";
    }
    const nextDate = doc.getElementById("case-date-input");
    const curDate = document.getElementById("case-date-input");
    if (nextDate && curDate) {
      curDate.value = nextDate.value || "";
      const btnClear = document.getElementById("btn-clear-date");
      if (btnClear) btnClear.hidden = !curDate.value;
    }
    const nextAmb = doc.getElementById("ambito-select");
    const curAmb = document.getElementById("ambito-select");
    if (nextAmb && curAmb) {
      curAmb.value = nextAmb.value || "all";
      const ccaaWrap = document.getElementById("ccaa-wrap");
      if (ccaaWrap) ccaaWrap.hidden = curAmb.value !== "autonomico";
    }
    const nextCcaa = doc.getElementById("ccaa-select");
    const curCcaa = document.getElementById("ccaa-select");
    if (nextCcaa && curCcaa) curCcaa.value = nextCcaa.value || "";

    const path = cleanUrl.split("?")[0].split("#")[0];
    document.querySelectorAll("#topbar a.nav-pill").forEach((a) => {
      const href = (a.getAttribute("href") || "").split("?")[0].split("#")[0];
      a.classList.toggle("active", href !== "" && href === path);
    });
  }

  function syncSidebarActiveLinks(cleanUrl) {
    const path = cleanUrl.split("?")[0].split("#")[0];
    document.querySelectorAll("#sidebar a.toc-link").forEach((a) => {
      const href = (a.getAttribute("href") || "").split("?")[0].split("#")[0];
      a.classList.toggle("active", href === path);
    });
  }

  function triggerReaderEnterAnimation(el) {
    if (!el) return;
    el.classList.remove("lex-reader-enter");
    void el.offsetWidth; // restart animation cleanly
    el.classList.add("lex-reader-enter");
  }

  async function navigateInPlace(url, opts = {}) {
    const cleanUrl = safeRelUrl(url);
    const cacheKey = cleanUrl.split("#")[0];
    const prevBoe = lawBoeFromPath(window.location.pathname);

    if (navAbort) navAbort.abort();
    const ctrl = new AbortController();
    navAbort = ctrl;

    let html = opts.noCache ? null : getCachedHtml(cacheKey);
    try {
      if (!html) {
        startNavProgress();
        const resp = await fetch(cleanUrl, { credentials: "same-origin", signal: ctrl.signal });
        if (!resp.ok) {
          finishNavProgress();
          window.location.href = cleanUrl;
          return;
        }
        html = await resp.text();
        setCachedHtml(cacheKey, html);
      }
      if (ctrl.signal.aborted) return;

      const doc = new DOMParser().parseFromString(html, "text/html");
      const newReader = doc.getElementById("reader");
      const newSidebar = doc.getElementById("sidebar");
      const curReader = document.getElementById("reader");
      const curSidebar = document.getElementById("sidebar");
      if (!newReader || !curReader) {
        finishNavProgress();
        window.location.href = cleanUrl;
        return;
      }

      document.title = doc.title || document.title;
      curReader.innerHTML = newReader.innerHTML;

      const nextPath = cleanUrl.split("?")[0].split("#")[0];
      const nextBoe = lawBoeFromPath(nextPath);
      const sameLawSidebar = prevBoe && nextBoe && prevBoe === nextBoe && curSidebar && curSidebar.children.length > 0;
      if (sameLawSidebar) {
        syncSidebarActiveLinks(cleanUrl);
      } else if (newSidebar && curSidebar) {
        curSidebar.innerHTML = newSidebar.innerHTML;
        curSidebar.scrollTop = 0;
      }

      const curBanner = document.getElementById("time-machine-banner");
      const newBanner = doc.getElementById("time-machine-banner");
      if (curBanner && !newBanner) curBanner.remove();
      else if (!curBanner && newBanner) {
        const topbar = document.getElementById("topbar");
        if (topbar) topbar.insertAdjacentElement("afterend", newBanner);
      } else if (curBanner && newBanner) {
        curBanner.innerHTML = newBanner.innerHTML;
      }

      // Close transient panels on navigation
      const drawer = document.getElementById("drawer");
      if (drawer && !drawer.hidden) drawer.hidden = true;
      const dd = document.getElementById("global-search-dropdown");
      if (dd && !dd.hidden) dd.hidden = true;
      if (window.innerWidth <= 768 && curSidebar) curSidebar.classList.add("collapsed");

      if (opts.push !== false) {
        window.history.pushState({ lexTab: true }, "", cleanUrl);
      }
      syncTopbarFromDoc(doc, cleanUrl);

      const meta = currentPageMeta();
      const tab = opts.targetTab || state.tabs.find((t) => t.id === state.activeTabId);
      if (tab) {
        Object.assign(tab, meta);
      }
      renderTabs();
      saveLocalTabs();

      // Scroll immediately before reinit/focus so there is no frame painted at y=0
      if (typeof opts.restoreScroll === "number") {
        window.scrollTo({ top: opts.restoreScroll, left: 0, behavior: "instant" });
      } else if (!cleanUrl.includes("#")) {
        window.scrollTo({ top: 0, left: 0, behavior: "instant" });
      }

      if (typeof window.LEX_APP_REINIT === "function") {
        try { window.LEX_APP_REINIT({ softNav: true }); } catch {}
      }
      if (window.LEX_AI && typeof window.LEX_AI.onNavigate === "function") {
        try { window.LEX_AI.onNavigate(); } catch {}
      }
      if (window.LEX_STUDY && typeof window.LEX_STUDY.reinit === "function") {
        try { window.LEX_STUDY.reinit(); } catch {}
      }
      if (window.LEX_PWA && typeof window.LEX_PWA.reinit === "function") {
        try { window.LEX_PWA.reinit(); } catch {}
      }
      if (window.LEX_PERSONALIZER && typeof window.LEX_PERSONALIZER.reinit === "function") {
        try { window.LEX_PERSONALIZER.reinit(); } catch {}
      }
      bindPrivacyDeleteBox();
      syncFollowButtonUI();
      triggerReaderEnterAnimation(curReader);
      finishNavProgress();
    } catch (err) {
      if (err && err.name === "AbortError") return;
      finishNavProgress();
      window.location.href = cleanUrl;
    } finally {
      if (navAbort === ctrl) navAbort = null;
    }
  }

  /* ---------- Popovers: Tabs, Bookmarks & Account ---------- */
  function closePopover() {
    state.openPopover = null;
    popover.hidden = true;
    popover.classList.remove("lex-popover-bottom");
  }

  function togglePopover(kind) {
    if (state.openPopover === kind && !popover.hidden) {
      closePopover();
      return;
    }
    state.openPopover = kind;
    popover.hidden = false;
    popover.classList.toggle("lex-popover-bottom", kind === "bookmarks" || kind === "account");
    if (kind === "tabs") renderTabsPopover();
    else if (kind === "bookmarks") renderBookmarksPopover();
    else if (kind === "account") renderAccountPopover();
  }

  function renderTabsPopover() {
    const listHtml = state.tabs.map((t) => {
      const active = t.id === state.activeTabId;
      return `
        <div class="lex-bm-item ${active ? "active" : ""}" style="cursor:pointer;" data-pop-tab="${esc(t.id)}">
          <div style="display:flex;justify-content:space-between;align-items:center;gap:8px;">
            <span class="lex-bm-title" style="flex:1;">${esc(tabAbbrev(t))} · ${esc(t.title || t.url)}</span>
            ${state.tabs.length > 1 ? `<button type="button" class="lex-tab-close" data-pop-close-tab="${esc(t.id)}" aria-label="Cerrar">×</button>` : ""}
          </div>
          <div style="font-size:0.7rem;color:var(--text-muted);overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">${esc(t.url)}</div>
        </div>`;
    }).join("");

    popover.innerHTML = `
      <div class="lex-popover-head">
        <span>📑 Pestañas abiertas (${state.tabs.length})</span>
        <button type="button" class="icon-btn" id="lex-pop-close" aria-label="Cerrar">✕</button>
      </div>
      <div class="lex-popover-body">
        <button type="button" class="nav-pill active" id="lex-pop-new-tab" style="width:100%;justify-content:center;">+ Nueva pestaña</button>
        ${listHtml}
      </div>`;

    popover.querySelector("#lex-pop-close").onclick = closePopover;
    popover.querySelector("#lex-pop-new-tab").onclick = () => {
      closePopover();
      openInNewTab("/", "Inicio");
    };
    popover.querySelectorAll("[data-pop-tab]").forEach((el) => {
      el.onclick = (e) => {
        if (e.target.closest("[data-pop-close-tab]")) return;
        closePopover();
        switchToTab(el.dataset.popTab);
      };
    });
    popover.querySelectorAll("[data-pop-close-tab]").forEach((btn) => {
      btn.onclick = (e) => {
        e.stopPropagation();
        closeTab(btn.dataset.popCloseTab);
      };
    });
  }

  let activeBmFolder = "__ALL__";
  let movingBmId = "";

  function renderBookmarksPopover() {
    const meta = currentPageMeta();
    const existingShell = popover.querySelector("#lex-bm-add-form");
    if (!existingShell) {
      popover.innerHTML = `
        <div class="lex-popover-head">
          <span>★ Marcadores internos</span>
          <button type="button" class="icon-btn" id="lex-pop-close" aria-label="Cerrar">✕</button>
        </div>
        <div class="lex-popover-body" id="lex-bm-body">
          <form class="lex-bm-form" id="lex-bm-add-form">
            <div style="font-size:0.74rem;color:var(--text-muted);" id="lex-bm-current-meta"></div>
            <input type="text" id="lex-bm-folder" list="lex-bm-folder-list" placeholder="Carpeta opcional (ej. Civil, Oposición)" maxlength="60">
            <datalist id="lex-bm-folder-list"></datalist>
            <input type="text" id="lex-bm-note" placeholder="Nota o etiqueta opcional (ej. plazo recurso)" maxlength="200">
            <button type="submit" class="nav-pill active" style="width:100%;justify-content:center;">+ Añadir marcador</button>
          </form>
          <div id="lex-bm-folders-slot"></div>
          <div style="font-size:0.7rem;color:var(--text-muted);" id="lex-bm-sync-hint"></div>
          <div id="lex-bm-list-slot" class="lex-bm-list"></div>
        </div>`;

      popover.querySelector("#lex-pop-close").onclick = closePopover;
      popover.querySelector("#lex-bm-add-form").onsubmit = async (e) => {
        e.preventDefault();
        const curMeta = currentPageMeta();
        const noteInput = popover.querySelector("#lex-bm-note");
        const folderInput = popover.querySelector("#lex-bm-folder");
        const note = (noteInput?.value || "").trim();
        const folder = (folderInput?.value || "").trim().slice(0, 60);
        const bm = { id: genId(), ...curMeta, note, folder, createdAt: new Date().toISOString() };
        state.bookmarks.unshift(bm);
        state.bookmarks = state.bookmarks.slice(0, MAX_BMS);
        saveLocalBookmarks();
        if (isLoggedIn()) {
          fetch("/api/v1/user/bookmarks", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            credentials: "same-origin",
            body: JSON.stringify(bm),
          }).catch(() => {});
        }
        if (noteInput) noteInput.value = "";
        updateBookmarksContent(true);
      };
    }

    const curMetaEl = popover.querySelector("#lex-bm-current-meta");
    if (curMetaEl) curMetaEl.innerHTML = `Guardar vista actual: <strong>${esc(meta.title)}</strong>`;
    const folderInput = popover.querySelector("#lex-bm-folder");
    if (folderInput && document.activeElement !== folderInput && !folderInput.value) {
      folderInput.value = activeBmFolder !== "__ALL__" && activeBmFolder !== "__NONE__" ? activeBmFolder : "";
    }
    const syncHint = popover.querySelector("#lex-bm-sync-hint");
    if (syncHint) {
      syncHint.textContent = isLoggedIn()
        ? "☁️ Sincronizado con tu cuenta Telegram"
        : "💾 Guardado local (inicia sesión en Cuenta para sincronizar)";
    }
    updateBookmarksContent(false);
  }

  function updateBookmarksContent(syncFolderInput) {
    const folders = [...new Set(state.bookmarks.map((b) => String(b.folder || "").trim()).filter(Boolean))].sort();
    const hasUnfoldered = state.bookmarks.some((b) => !String(b.folder || "").trim());
    if (activeBmFolder !== "__ALL__" && activeBmFolder !== "__NONE__" && !folders.includes(activeBmFolder)) {
      activeBmFolder = "__ALL__";
    }
    if (syncFolderInput) {
      const folderInput = popover.querySelector("#lex-bm-folder");
      if (folderInput && document.activeElement !== folderInput) {
        folderInput.value = activeBmFolder !== "__ALL__" && activeBmFolder !== "__NONE__" ? activeBmFolder : "";
      }
    }

    const datalist = popover.querySelector("#lex-bm-folder-list");
    if (datalist) {
      datalist.innerHTML = folders.map((f) => `<option value="${esc(f)}"></option>`).join("");
    }

    const filtered = state.bookmarks.filter((b) => {
      const f = String(b.folder || "").trim();
      if (activeBmFolder === "__ALL__") return true;
      if (activeBmFolder === "__NONE__") return f === "";
      return f === activeBmFolder;
    });

    const foldersSlot = popover.querySelector("#lex-bm-folders-slot");
    if (foldersSlot) {
      foldersSlot.innerHTML = (folders.length || hasUnfoldered) && state.bookmarks.length
        ? `<div class="lex-bm-folders">
            <button type="button" class="lex-folder-pill ${activeBmFolder === "__ALL__" ? "active" : ""}" data-bm-filter="__ALL__">Todas (${state.bookmarks.length})</button>
            ${hasUnfoldered ? `<button type="button" class="lex-folder-pill ${activeBmFolder === "__NONE__" ? "active" : ""}" data-bm-filter="__NONE__">Sin carpeta</button>` : ""}
            ${folders.map((f) => {
              const count = state.bookmarks.filter((b) => String(b.folder || "").trim() === f).length;
              return `<button type="button" class="lex-folder-pill ${activeBmFolder === f ? "active" : ""}" data-bm-filter="${esc(f)}">📁 ${esc(f)} (${count})</button>`;
            }).join("")}
          </div>`
        : "";
      foldersSlot.querySelectorAll("[data-bm-filter]").forEach((p) => {
        p.onclick = (e) => {
          e.stopPropagation();
          activeBmFolder = p.dataset.bmFilter;
          movingBmId = "";
          updateBookmarksContent(true);
        };
      });
    }

    const listSlot = popover.querySelector("#lex-bm-list-slot");
    if (!listSlot) return;
    listSlot.innerHTML = filtered.length
      ? filtered.map((b) => {
        const isMoving = movingBmId === b.id;
        return `
          <div class="lex-bm-item">
            <a href="${esc(safeRelUrl(b.url))}" class="lex-bm-title" data-bm-go="${esc(safeRelUrl(b.url))}">${esc(b.title || b.idBoe || b.url)}</a>
            ${b.note ? `<div style="font-size:0.74rem;color:var(--text-muted);">${esc(b.note)}</div>` : ""}
            ${isMoving ? `
              <form class="lex-bm-move-form" data-bm-move-form="${esc(b.id)}">
                <input type="text" list="lex-bm-folder-list" class="lex-bm-move-input" placeholder="Carpeta (vacío = Sin carpeta)" maxlength="60" value="${esc(b.folder || "")}">
                <div class="lex-bm-actions">
                  <button type="submit" class="art-btn has-data">Guardar</button>
                  <button type="button" class="art-btn" data-bm-move-cancel="1">Cancelar</button>
                </div>
              </form>` : `
              <div class="lex-bm-meta">
                <span>${b.folder ? `📁 ${esc(b.folder)} · ` : ""}${esc(b.idBoe || "Página")}${b.fecha ? " · " + esc(b.fecha) : ""}</span>
                <span class="lex-bm-actions">
                  <button type="button" class="art-btn" data-bm-move="${esc(b.id)}" title="Mover a otra carpeta">📁</button>
                  <button type="button" class="art-btn" data-bm-newtab="${esc(safeRelUrl(b.url))}" data-bm-title="${esc(b.title)}" title="Abrir en nueva pestaña">↗</button>
                  <button type="button" class="art-btn" data-bm-del="${esc(b.id)}" title="Eliminar marcador">🗑</button>
                </span>
              </div>`}
          </div>`;
      }).join("")
      : `<div style="font-size:0.8rem;color:var(--text-muted);text-align:center;padding:12px;">No hay marcadores en esta vista.</div>`;

    listSlot.querySelectorAll("[data-bm-move]").forEach((btn) => {
      btn.onclick = (e) => {
        e.stopPropagation();
        movingBmId = btn.dataset.bmMove;
        updateBookmarksContent(false);
        const inp = listSlot.querySelector(".lex-bm-move-input");
        if (inp) { inp.focus(); inp.select(); }
      };
    });
    listSlot.querySelectorAll("[data-bm-move-cancel]").forEach((btn) => {
      btn.onclick = (e) => {
        e.stopPropagation();
        movingBmId = "";
        updateBookmarksContent(false);
      };
    });
    listSlot.querySelectorAll("[data-bm-move-form]").forEach((form) => {
      form.onsubmit = (e) => {
        e.preventDefault();
        e.stopPropagation();
        const bm = state.bookmarks.find((x) => x.id === form.dataset.bmMoveForm);
        if (!bm) return;
        const inp = form.querySelector(".lex-bm-move-input");
        bm.folder = (inp?.value || "").trim().slice(0, 60);
        movingBmId = "";
        saveLocalBookmarks();
        if (isLoggedIn()) {
          fetch("/api/v1/user/bookmarks", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            credentials: "same-origin",
            body: JSON.stringify(bm),
          }).catch(() => {});
        }
        updateBookmarksContent(false);
      };
    });
    listSlot.querySelectorAll("[data-bm-go]").forEach((a) => {
      a.onclick = (e) => {
        e.preventDefault();
        closePopover();
        navigateInPlace(a.dataset.bmGo, { push: true });
      };
    });
    listSlot.querySelectorAll("[data-bm-newtab]").forEach((btn) => {
      btn.onclick = (e) => {
        e.stopPropagation();
        closePopover();
        openInNewTab(btn.dataset.bmNewtab, btn.dataset.bmTitle || "Ley");
      };
    });
    listSlot.querySelectorAll("[data-bm-del]").forEach((btn) => {
      btn.onclick = (e) => {
        e.stopPropagation();
        const id = btn.dataset.bmDel;
        state.bookmarks = state.bookmarks.filter((x) => x.id !== id);
        if (movingBmId === id) movingBmId = "";
        saveLocalBookmarks();
        if (isLoggedIn()) {
          fetch(`/api/v1/user/bookmarks/${encodeURIComponent(id)}`, {
            method: "DELETE",
            credentials: "same-origin",
          }).catch(() => {});
        }
        updateBookmarksContent(false);
      };
    });
  }

  function renderAccountBtn() {
    const btn = document.getElementById("lex-btn-account");
    if (!btn) return;
    if (isLoggedIn()) {
      const name = state.me.user.firstName || state.me.user.username || "Cuenta";
      const init = name.slice(0, 1).toUpperCase();
      btn.innerHTML = `<span class="lex-account-avatar">${esc(init)}</span><span class="lex-online-dot"></span>`;
      btn.title = `Conectado como ${name} (Telegram)`;
    } else {
      btn.innerHTML = SVG.user;
      btn.title = "Iniciar sesión con Telegram (sincronizar pestañas, marcadores, avisos y PDF)";
    }
  }

  function renderAccountPopover() {
    const botUrl = state.me.botUrl || (state.me.botUsername ? `https://t.me/${state.me.botUsername}?start=avisos` : "");
    if (isLoggedIn()) {
      const u = state.me.user;
      const aiLabel = state.me.status === "approved"
        ? "✅ Chat IA (APIs del servidor) aprobado"
        : state.me.status === "pending"
          ? "⏳ Chat IA (APIs del servidor) pendiente de aprobación"
          : "ℹ️ Estado Chat IA: " + esc(state.me.status);
      popover.innerHTML = `
        <div class="lex-popover-head">
          <span>👤 Tu cuenta Telegram</span>
          <button type="button" class="icon-btn" id="lex-pop-close" aria-label="Cerrar">✕</button>
        </div>
        <div class="lex-popover-body">
          <div style="font-size:0.88rem;font-weight:700;">${esc((u.firstName || "") + " " + (u.lastName || ""))}</div>
          ${u.username ? `<div style="font-size:0.76rem;color:var(--text-muted);">@${esc(u.username)}</div>` : ""}
          <div style="font-size:0.78rem;padding:8px 10px;border-radius:8px;background:var(--bg,#f8fafc);border:1px solid var(--border,#e2e8f0);">
            ☁️ <strong>Pestañas y marcadores</strong> sincronizados.<br>
            🔔 <strong>Avisos de leyes seguidas:</strong> ${state.follows.size} activas.<br>
            ${aiLabel}
          </div>
          ${botUrl ? `<a href="${esc(botUrl)}" target="_blank" rel="noopener noreferrer" class="nav-pill active" style="justify-content:center;text-align:center;">📲 Activar bot en Telegram (pulsar Iniciar)</a>
          <div style="font-size:0.71rem;color:var(--text-muted);">Pulsa <strong>Iniciar</strong> en Telegram una vez para permitir que el bot te envíe PDFs y avisos de reformas.</div>` : ""}
          <details id="lex-sessions-details" style="border:1px solid var(--border,#e2e8f0);border-radius:8px;padding:7px 9px;background:var(--bg,#f8fafc);">
            <summary style="cursor:pointer;font-size:0.78rem;font-weight:700;">🔒 Dispositivos y sesiones activas</summary>
            <div id="lex-sessions-list" style="margin-top:8px;display:flex;flex-direction:column;gap:6px;font-size:0.74rem;color:var(--text-muted);">Cargando…</div>
            <button type="button" class="art-btn" id="lex-btn-revoke-others" style="width:100%;margin-top:8px;">Cerrar otras sesiones</button>
          </details>
          <a href="/privacidad#derechos" class="art-btn" style="text-align:center;">Privacidad / Borrar mis datos</a>
          <button type="button" class="art-btn" id="lex-btn-logout" style="width:100%;">Cerrar sesión en este dispositivo</button>
        </div>`;
      popover.querySelector("#lex-pop-close").onclick = closePopover;
      const loadSessions = async () => {
        const listEl = popover.querySelector("#lex-sessions-list");
        if (!listEl) return;
        try {
          const r = await fetch("/api/v1/user/sessions", { credentials: "same-origin" });
          if (!r.ok) { listEl.textContent = "No se pudieron cargar las sesiones."; return; }
          const d = await r.json();
          const sessions = d.sessions || [];
          if (!sessions.length) { listEl.textContent = "Sin sesiones registradas."; return; }
          listEl.innerHTML = sessions.map((s) => {
            const seen = (s.lastSeenAt || s.createdAt || "").slice(0, 16).replace("T", " ");
            return `<div style="display:flex;justify-content:space-between;align-items:center;gap:6px;padding:5px 6px;border-radius:6px;background:var(--surface,#fff);border:1px solid var(--border,#e2e8f0);">
              <div>
                <div style="color:var(--text,#0f172a);font-weight:600;">${esc(s.deviceLabel)}${s.isCurrent ? ` <span class="tag vigente" style="font-size:0.65rem;">Actual</span>` : ""}</div>
                <div>${esc(s.ip || "IP oculta")} · ${esc(seen)}</div>
              </div>
              ${!s.isCurrent ? `<button type="button" class="lex-tab-close" data-revoke-sid="${esc(s.id)}" title="Cerrar esta sesión">×</button>` : ""}
            </div>`;
          }).join("");
          listEl.querySelectorAll("[data-revoke-sid]").forEach((btn) => {
            btn.onclick = async () => {
              await fetch(`/api/v1/user/sessions/${encodeURIComponent(btn.dataset.revokeSid)}`, {
                method: "DELETE",
                credentials: "same-origin",
              }).catch(() => {});
              loadSessions();
            };
          });
        } catch {
          listEl.textContent = "Error cargando sesiones.";
        }
      };
      const det = popover.querySelector("#lex-sessions-details");
      if (det) det.ontoggle = () => { if (det.open) loadSessions(); };
      popover.querySelector("#lex-btn-revoke-others").onclick = async () => {
        const r = await fetch("/api/v1/user/sessions/revoke-others", {
          method: "POST",
          credentials: "same-origin",
        });
        if (r.ok) {
          const d = await r.json().catch(() => ({}));
          showSubtleToast(`🔒 Se cerraron ${d.revoked || 0} otras sesiones.`);
          loadSessions();
        }
      };
      popover.querySelector("#lex-btn-logout").onclick = async () => {
        await fetch("/api/v1/ai/auth/logout", { method: "POST", credentials: "same-origin" }).catch(() => {});
        state.me = { ...state.me, status: "guest", user: null };
        state.follows.clear();
        lastTabsHash = "";
        renderAccountBtn();
        renderAccountPopover();
        if (window.LEX_AI && window.LEX_AI.refreshAuth) window.LEX_AI.refreshAuth();
      };
      return;
    }

    popover.innerHTML = `
      <div class="lex-popover-head">
        <span>👤 Cuenta universal (Telegram)</span>
        <button type="button" class="icon-btn" id="lex-pop-close" aria-label="Cerrar">✕</button>
      </div>
      <div class="lex-popover-body">
        <p style="font-size:0.8rem;margin:0;line-height:1.45;">
          Inicia sesión gratis y de forma segura con Telegram para:
          <br>• ☁️ Sincronizar tus <strong>pestañas</strong> y <strong>marcadores internos</strong>
          <br>• 📄 Recibir <strong>PDFs pesados</strong> en tu Telegram aunque cierres la pestaña
          <br>• 🔔 Recibir avisos por <strong>Telegram</strong> cuando cambie una ley que sigas
        </p>
        <div style="font-size:0.72rem;color:var(--text-muted);padding:6px 8px;border-radius:8px;background:var(--bg,#f8fafc);border:1px solid var(--border,#e2e8f0);">
          El uso de nuestra IA con nuestras APIs seguirá requiriendo aprobación del administrador.
        </div>
        <div id="lex-tg-widget-host" style="display:flex;justify-content:center;padding:8px 0;"></div>
        ${!state.me.botConfigured ? `<div style="font-size:0.76rem;color:var(--danger);">Bot de Telegram no configurado en /admin.</div>` : ""}
        ${botUrl ? `<a href="${esc(botUrl)}" target="_blank" rel="noopener noreferrer" class="art-btn" style="text-align:center;">1. Pulsar Iniciar en el bot ↗</a>` : ""}
      </div>`;
    popover.querySelector("#lex-pop-close").onclick = closePopover;

    if (state.me.botConfigured && state.me.botUsername) {
      window.__lexWorkspaceTelegramAuth = async (user) => {
        try {
          const r = await fetch("/api/v1/ai/auth/telegram", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            credentials: "same-origin",
            body: JSON.stringify(user),
          });
          if (!r.ok) {
            const d = await r.json().catch(() => ({}));
            showSubtleToast("No se pudo iniciar sesión: " + esc(d.error || r.statusText));
            return;
          }
          await fetchAuthState();
          if (window.LEX_AI && window.LEX_AI.refreshAuth) window.LEX_AI.refreshAuth();
          showSubtleToast("✅ Sesión iniciada. Recuerda pulsar Iniciar en el bot para recibir PDFs y avisos.");
        } catch {}
      };
      const host = popover.querySelector("#lex-tg-widget-host");
      const s = document.createElement("script");
      s.async = true;
      s.src = "https://telegram.org/js/telegram-widget.js?22";
      s.setAttribute("data-telegram-login", state.me.botUsername);
      s.setAttribute("data-size", "large");
      s.setAttribute("data-onauth", "__lexWorkspaceTelegramAuth(user)");
      s.setAttribute("data-request-access", "write");
      host.appendChild(s);
    }
  }

  /* ---------- Telegram Follows ---------- */
  async function toggleTelegramFollow(idBoe, titulo, follow) {
    try {
      const url = follow ? "/api/v1/user/follows" : `/api/v1/user/follows/${encodeURIComponent(idBoe)}`;
      const r = await fetch(url, {
        method: follow ? "POST" : "DELETE",
        headers: follow ? { "Content-Type": "application/json" } : {},
        credentials: "same-origin",
        body: follow ? JSON.stringify({ idBoe, titulo }) : undefined,
      });
      if (r.ok) {
        if (follow) {
          state.follows.add(idBoe);
          const data = await r.json().catch(() => ({}));
          showSubtleToast(
            `🔔 También te avisaremos por Telegram si cambia <strong>${esc(idBoe)}</strong>.`,
            data.botUrl ? { label: "Activar bot", href: data.botUrl } : null,
          );
        } else {
          state.follows.delete(idBoe);
        }
        syncFollowButtonUI();
      }
    } catch {}
  }

  function syncFollowButtonUI() {
    const btn = document.getElementById("btn-push-law");
    if (!btn) return;
    if (state.me && state.me.botConfigured) {
      btn.hidden = false;
    }
    const idBoe = (btn.dataset.idBoe || "").toUpperCase();
    if (isLoggedIn()) {
      const following = state.follows.has(idBoe);
      btn.classList.toggle("active", following);
      btn.textContent = following ? "🔔 Siguiendo" : "🔔 Seguir";
      btn.setAttribute("aria-pressed", following ? "true" : "false");
      btn.title = following
        ? "Siguiendo en tu cuenta (Telegram y Push)"
        : "Seguir cambios de esta ley";
    }
  }

  /* ---------- Server PDF Queue UI ---------- */
  async function startPDFJob(idBoe, fecha, sendTelegram) {
    try {
      const resp = await fetch("/api/v1/pdf/jobs", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin",
        body: JSON.stringify({ idBoe, fecha, sendTelegram: !!sendTelegram }),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) {
        if (data.fallback) {
          window.open(data.fallback + (fecha ? "?fecha=" + encodeURIComponent(fecha) : ""), "_blank");
          return;
        }
        showSubtleToast("PDF: " + esc(data.error || "error en servidor"));
        return;
      }
      state.pdfJobs.set(data.id, data);
      renderPDFStack();
      if (data.status === "ready") {
        triggerDownload(`/api/v1/pdf/jobs/${encodeURIComponent(data.id)}/download`);
      } else {
        pollPDFJob(data.id);
      }
    } catch {
      window.location.href = `/l/${encodeURIComponent(idBoe)}/pdf` + (fecha ? `?fecha=${encodeURIComponent(fecha)}` : "");
    }
  }

  function pollPDFJob(jobId) {
    const tick = async () => {
      try {
        const r = await fetch(`/api/v1/pdf/jobs/${encodeURIComponent(jobId)}`, { credentials: "same-origin" });
        if (!r.ok) return;
        const job = await r.json();
        const prev = state.pdfJobs.get(jobId);
        state.pdfJobs.set(jobId, job);
        renderPDFStack();
        if (job.status === "ready") {
          if (!prev || prev.status !== "ready") {
            triggerDownload(`/api/v1/pdf/jobs/${encodeURIComponent(job.id)}/download`);
          }
          if (job.telegramQueued && !job.telegramSent && !job.telegramError) {
            setTimeout(tick, 1800);
          }
          return;
        }
        if (job.status === "error") return;
        setTimeout(tick, 1200);
      } catch {}
    };
    setTimeout(tick, 900);
  }

  function triggerDownload(url) {
    const a = document.createElement("a");
    a.href = url;
    a.style.display = "none";
    document.body.appendChild(a);
    a.click();
    setTimeout(() => a.remove(), 1200);
  }

  function renderPDFStack() {
    const dockBtn = document.getElementById("lex-btn-pdf-dock");
    const dockCnt = document.getElementById("lex-pdf-count");
    if (dockBtn && dockCnt) {
      dockBtn.hidden = state.pdfJobs.size === 0;
      dockCnt.textContent = String(state.pdfJobs.size);
    }
    if (!state.pdfJobs.size) {
      pdfStack.innerHTML = "";
      return;
    }
    pdfStack.innerHTML = [...state.pdfJobs.values()].map((j) => {
      const pct = Math.max(0, Math.min(100, j.progress || 0));
      let tgBtn = "";
      if (j.telegramSent) {
        tgBtn = `<span style="font-size:0.74rem;color:var(--success,#16a34a);">✅ Enviado a Telegram</span>`;
      } else if (j.telegramError) {
        tgBtn = `<span style="font-size:0.72rem;color:var(--danger);">${esc(j.telegramError)}</span>`;
      } else if (j.telegramQueued) {
        tgBtn = `<span style="font-size:0.74rem;color:var(--primary);">📩 Se enviará a tu Telegram al terminar</span>`;
      } else if (isLoggedIn()) {
        tgBtn = `<button type="button" class="art-btn" data-pdf-tg="${esc(j.id)}">📩 Enviar a Telegram</button>`;
      } else {
        tgBtn = `<button type="button" class="art-btn" data-pdf-login="1">📲 Enviar a Telegram (login)</button>`;
      }
      const dlBtn = j.status === "ready"
        ? `<a class="nav-pill active" href="/api/v1/pdf/jobs/${encodeURIComponent(j.id)}/download">Descargar</a>`
        : "";
      return `
        <div class="lex-pdf-toast">
          <div class="lex-pdf-toast-head">
            <span>📄 ${esc(j.idBoe)}</span>
            <span style="display:flex;align-items:center;gap:6px;">
              <span>${pct}%</span>
              <button type="button" class="lex-tab-close" data-pdf-dismiss="${esc(j.id)}" aria-label="Cerrar">×</button>
            </span>
          </div>
          <div style="font-size:0.74rem;color:var(--text-muted);">${esc(j.phase || j.status)}${j.error ? " — " + esc(j.error) : ""}</div>
          <div class="lex-pdf-progress-track"><div class="lex-pdf-progress-fill" style="width:${pct}%"></div></div>
          <div class="lex-pdf-toast-actions">${dlBtn}${tgBtn}</div>
        </div>`;
    }).join("");

    pdfStack.querySelectorAll("[data-pdf-dismiss]").forEach((btn) => {
      btn.onclick = () => {
        state.pdfJobs.delete(btn.dataset.pdfDismiss);
        renderPDFStack();
      };
    });
    pdfStack.querySelectorAll("[data-pdf-tg]").forEach((btn) => {
      btn.onclick = async () => {
        const id = btn.dataset.pdfTg;
        const r = await fetch(`/api/v1/pdf/jobs/${encodeURIComponent(id)}/send-telegram`, {
          method: "POST",
          credentials: "same-origin",
        });
        const d = await r.json().catch(() => ({}));
        if (r.ok && d.job) {
          state.pdfJobs.set(id, d.job);
          renderPDFStack();
          pollPDFJob(id);
        } else {
          showSubtleToast("Telegram: " + esc(d.error || "no disponible"));
        }
      };
    });
    pdfStack.querySelectorAll("[data-pdf-login]").forEach((btn) => {
      btn.onclick = () => togglePopover("account");
    });
  }

  let toastTimer = null;
  function showSubtleToast(htmlMsg, action) {
    clearTimeout(toastTimer);
    subtleToast.hidden = false;
    let actHtml = "";
    if (action && action.href) {
      actHtml = `<a class="nav-pill active" href="${esc(action.href)}" target="_blank" rel="noopener noreferrer">${esc(action.label)}</a>`;
    } else if (action && action.label) {
      actHtml = `<button type="button" class="nav-pill active" id="lex-toast-act">${esc(action.label)}</button>`;
    }
    subtleToast.innerHTML = `<span style="flex:1;">${htmlMsg}</span>${actHtml}<button type="button" class="lex-tab-close" id="lex-toast-x" aria-label="Cerrar">×</button>`;
    subtleToast.querySelector("#lex-toast-x").onclick = () => { subtleToast.hidden = true; };
    const actBtn = subtleToast.querySelector("#lex-toast-act");
    if (actBtn && action && typeof action.onClick === "function") {
      actBtn.onclick = () => {
        subtleToast.hidden = true;
        action.onClick();
      };
    }
    toastTimer = setTimeout(() => { subtleToast.hidden = true; }, 7500);
  }

  function wipeLocalBrowserData() {
    const keys = [
      TABS_KEY, BM_KEY, "lex_notes_v1", "lex_highlights_v1", "lex_favorite_laws_v1",
      "lex_search_history_v1", "lex_user_profile_v2", "lex_ai_chats_v1", "lex_ai_byok_v1",
    ];
    keys.forEach((k) => { try { localStorage.removeItem(k); } catch {} });
    try { sessionStorage.clear(); } catch {}
  }

  function bindPrivacyDeleteBox() {
    const box = document.getElementById("lex-privacy-delete-box");
    if (!box) return;
    const statusEl = document.getElementById("lex-del-status");
    const step1 = document.getElementById("lex-del-step1");
    const step2 = document.getElementById("lex-del-step2");
    const pinInput = document.getElementById("lex-del-pin-input");
    const btnReq = document.getElementById("lex-btn-req-delete-pin");
    const btnLocal = document.getElementById("lex-btn-wipe-local-only");
    const btnConfirm = document.getElementById("lex-btn-confirm-delete-all");
    const btnCancel = document.getElementById("lex-btn-cancel-delete");

    if (btnLocal) {
      btnLocal.onclick = () => {
        if (!confirm("¿Borrar todos los datos locales guardados en este navegador (pestañas, marcadores, favoritas, chats y perfil)?")) return;
        wipeLocalBrowserData();
        statusEl.innerHTML = "✅ Datos locales de este navegador eliminados.";
      };
    }
    if (btnReq) {
      btnReq.onclick = async () => {
        if (!isLoggedIn()) {
          statusEl.innerHTML = "ℹ️ No hay sesión de Telegram iniciada en este navegador. Puedes usar «Solo borrar datos locales».";
          return;
        }
        statusEl.textContent = "Enviando PIN de seguridad a tu Telegram…";
        const r = await fetch("/api/v1/user/delete-pin", { method: "POST", credentials: "same-origin" });
        const d = await r.json().catch(() => ({}));
        if (!r.ok) {
          statusEl.textContent = "❌ " + (d.error || "No se pudo enviar el PIN.");
          return;
        }
        if (d.pinRequired === false) {
          if (!confirm("El bot de Telegram no está configurado. ¿Confirmas borrar todos tus datos en el servidor y este navegador?")) return;
          const dr = await fetch("/api/v1/user/delete-all", { method: "POST", headers: { "Content-Type": "application/json" }, credentials: "same-origin", body: "{}" });
          if (dr.ok) {
            wipeLocalBrowserData();
            statusEl.innerHTML = "✅ Todos tus datos han sido eliminados definitivamente.";
          }
          return;
        }
        statusEl.innerHTML = "📲 Te hemos enviado un <strong>PIN de 6 dígitos</strong> a tu Telegram (caduca en 5 minutos). Introdúcelo aquí para confirmar:";
        step1.hidden = true;
        step2.hidden = false;
        if (pinInput) pinInput.focus();
      };
    }
    if (btnCancel) {
      btnCancel.onclick = () => {
        step2.hidden = true;
        step1.hidden = false;
        if (pinInput) pinInput.value = "";
        statusEl.textContent = "Borrado cancelado.";
      };
    }
    if (btnConfirm) {
      btnConfirm.onclick = async () => {
        const pin = (pinInput?.value || "").trim();
        if (!/^\d{6}$/.test(pin)) {
          statusEl.textContent = "Introduce los 6 dígitos del PIN recibido en Telegram.";
          return;
        }
        statusEl.textContent = "Verificando PIN y borrando datos…";
        const r = await fetch("/api/v1/user/delete-all", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          credentials: "same-origin",
          body: JSON.stringify({ pin }),
        });
        const d = await r.json().catch(() => ({}));
        if (!r.ok) {
          statusEl.textContent = "❌ " + (d.error || "No se pudo completar el borrado.");
          return;
        }
        wipeLocalBrowserData();
        step2.hidden = true;
        statusEl.innerHTML = "✅ Cuenta, pestañas, marcadores, seguimientos, sesiones y datos locales eliminados definitivamente.";
        state.me = { ...state.me, status: "guest", user: null };
        state.follows.clear();
        state.bookmarks = [];
        lastTabsHash = "";
        renderAccountBtn();
      };
    }
  }

  function maybeShowTutorialHint() {
    if (document.body.dataset.tutorialEnabled !== "1") return;
    if (localStorage.getItem("lex_tour_seen_v1") === "1") return;
    if (window.location.pathname === "/privacidad") return;
    setTimeout(() => {
      if (localStorage.getItem("lex_tour_seen_v1") === "1") return;
      showSubtleToast(
        "👋 ¿Primera vez por aquí? Te enseñamos en 20 s la barra derecha, pestañas, marcadores, PDFs y la IA.",
        {
          label: "Ver guía",
          onClick: () => {
            if (window.LEX_PERSONALIZER && typeof window.LEX_PERSONALIZER.startTour === "function") {
              window.LEX_PERSONALIZER.startTour();
            }
          },
        },
      );
      localStorage.setItem("lex_tour_seen_v1", "1");
      clearTimeout(toastTimer);
      toastTimer = setTimeout(() => { subtleToast.hidden = true; }, 12000);
    }, 1800);
  }

  window.LEX_WORKSPACE = {
    openTab: openInNewTab,
    navigate: navigateInPlace,
    openAccount: () => togglePopover("account"),
    openBookmarks: () => togglePopover("bookmarks"),
    isFollowing: (idBoe) => isLoggedIn() && state.follows.has(String(idBoe || "").toUpperCase()),
    startPDF: startPDFJob,
  };

  document.addEventListener("DOMContentLoaded", () => {
    mount();
    bindPrivacyDeleteBox();
    maybeShowTutorialHint();
  });
})();

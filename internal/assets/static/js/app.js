(() => {
  "use strict";

  const SEARCH_HISTORY_KEY = "lex_search_history_v1";
  const MAX_HISTORY = 15;

  function getTheme() {
    return localStorage.getItem("lex_theme") || "";
  }
  function setTheme(theme) {
    document.documentElement.dataset.theme = theme;
    localStorage.setItem("lex_theme", theme);
  }

  function getSearchHistory() {
    try {
      const raw = JSON.parse(localStorage.getItem(SEARCH_HISTORY_KEY) || "[]");
      return Array.isArray(raw) ? raw : [];
    } catch {
      return [];
    }
  }
  let searchHistorySyncAttempted = false;

  function saveSearchHistory(term) {
    const clean = (term || "").trim();
    if (clean.length < 3) return;
    const prev = getSearchHistory().filter((x) => x.toLowerCase() !== clean.toLowerCase());
    prev.unshift(clean);
    localStorage.setItem(SEARCH_HISTORY_KEY, JSON.stringify(prev.slice(0, MAX_HISTORY)));
    // Sync to account if signed in (silently ignored when 401/offline).
    fetch("/api/v1/user/search-history", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "same-origin",
      body: JSON.stringify({ query: clean }),
    }).catch(() => {});
  }

  function renderRecentSearchesSlot() {
    const recentSlot = document.getElementById("recent-searches-slot");
    if (!recentSlot) return;
    const hist = getSearchHistory();
    if (hist.length === 0) return;
    recentSlot.innerHTML = `<span style="font-size:0.78rem;color:var(--text-muted);">Búsquedas recientes:</span> ` +
      hist.slice(0, 6).map((t) => `<a href="/buscar?q=${encodeURIComponent(t)}" class="btn btn-sm" style="padding:2px 8px;font-size:0.78rem;">${escapeHtml(t)}</a>`).join(" ");
  }

  function hydrateSearchHistoryFromAccount() {
    if (searchHistorySyncAttempted) return;
    searchHistorySyncAttempted = true;
    fetch("/api/v1/user/search-history", { credentials: "same-origin" })
      .then((res) => (res.ok ? res.json() : null))
      .then((data) => {
        if (!data || !Array.isArray(data.items) || data.items.length === 0) return;
        const remoteTerms = data.items.map((it) => (it && typeof it.query === "string" ? it.query.trim() : "")).filter((q) => q.length >= 3);
        if (remoteTerms.length === 0) return;
        const merged = [];
        const seen = new Set();
        for (const q of [...remoteTerms, ...getSearchHistory()]) {
          const k = q.toLowerCase();
          if (!seen.has(k)) {
            seen.add(k);
            merged.push(q);
          }
          if (merged.length >= MAX_HISTORY) break;
        }
        localStorage.setItem(SEARCH_HISTORY_KEY, JSON.stringify(merged));
        renderRecentSearchesSlot();
      })
      .catch(() => {});
  }

  hydrateSearchHistoryFromAccount();

  function getCaseDate() {
    const input = document.getElementById("case-date-input");
    if (input && input.value) return input.value;
    return sessionStorage.getItem("lex_case_date") || "";
  }

  function escapeHtml(s) {
    return String(s || "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function softNavigate(urlStr, opts) {
    try {
      const u = new URL(urlStr, window.location.origin);
      if (u.origin === window.location.origin && window.LEX_WORKSPACE && typeof window.LEX_WORKSPACE.navigate === "function") {
        window.LEX_WORKSPACE.navigate(u.pathname + u.search + u.hash, { push: true, ...(opts || {}) });
        return;
      }
    } catch {}
    window.location.href = urlStr;
  }

  function updateURLDateParam(dateVal) {
    const url = new URL(window.location.href);
    if (dateVal) {
      url.searchParams.set("fecha", dateVal);
      sessionStorage.setItem("lex_case_date", dateVal);
    } else {
      url.searchParams.delete("fecha");
      sessionStorage.removeItem("lex_case_date");
    }
    softNavigate(url.toString(), { noCache: true });
  }

  function focusHashArticle(instant) {
    const hash = window.location.hash.replace(/^#/, "");
    if (!hash) return;
    const params = new URLSearchParams(hash);
    const art = params.get("art");
    if (!art) return;
    const slug = art.startsWith("art-") ? art.toLowerCase() : "art-" + art.toLowerCase().replace(/\s+/g, "-");
    document.querySelectorAll(".articulo-card.focused").forEach((el) => el.classList.remove("focused"));
    const el = document.getElementById(slug);
    if (el) {
      el.classList.add("focused");
      el.scrollIntoView({ behavior: instant ? "instant" : "smooth", block: "start" });
    }
  }

  async function openConcordanciasDrawer(idBoe, artSlug) {
    const drawer = document.getElementById("drawer");
    if (!drawer) return;
    drawer.hidden = false;
    drawer.innerHTML = `<div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px;"><strong>Relaciones (${escapeHtml(artSlug)})</strong><button id="btn-close-drawer" class="icon-btn" aria-label="Cerrar">✕</button></div><p style="font-size:0.84rem;color:var(--text-muted);">Cargando desde servidor...</p>`;
    const bindClose = () => {
      const btn = document.getElementById("btn-close-drawer");
      if (btn) btn.onclick = () => { drawer.hidden = true; };
    };
    bindClose();

    try {
      const resp = await fetch(`/api/v1/normas/${encodeURIComponent(idBoe)}/articulos/${encodeURIComponent(artSlug)}/concordancias`);
      if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
      const data = await resp.json();
      const citas = data.citasArticulo || [];
      const entrantes = data.citadoPorArticulos || [];
      const salientes = data.citasSalientes || [];
      const citadaPor = data.citadaPor || [];

      const renderArtLink = (item, isIncoming) => {
        const num = String(item.articulo || "").replace(/^art-/, "");
        const bloque = (isIncoming ? item.bloqueOrigen : item.bloqueDestino) || "title1";
        const sameLaw = item.idBoe === idBoe;
        const href = sameLaw
          ? `/l/${encodeURIComponent(item.idBoe)}/${encodeURIComponent(bloque)}#art=${encodeURIComponent(num)}`
          : `/l/${encodeURIComponent(item.idBoe)}/${encodeURIComponent(bloque)}#art=${encodeURIComponent(num)}`;
        const badge = sameLaw ? `<span class="tag">Misma ley</span>` : `<span class="tag">${escapeHtml(item.idBoe)}</span>`;
        const tit = isIncoming ? (item.tituloArticulo || item.texto || item.articulo) : (item.texto || item.tituloArticulo || item.articulo);
        const lawTit = isIncoming ? (item.tituloOrigen || item.idBoe) : (item.tituloDestino || item.idBoe);
        return `<a href="${href}" class="toc-link">${badge} <strong>${escapeHtml(tit)}</strong><br><span style="font-size:0.76rem;color:var(--text-muted);">${escapeHtml(lawTit)}</span></a>`;
      };

      drawer.innerHTML = `
        <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px;">
          <strong>Relaciones (${escapeHtml(artSlug)})</strong>
          <button id="btn-close-drawer" class="icon-btn" aria-label="Cerrar relaciones">✕</button>
        </div>
        <div class="sidebar-section-title">↗ Señala a otros artículos (${citas.length})</div>
        ${citas.length ? citas.map((c) => renderArtLink(c, false)).join("") : `<p style="font-size:0.84rem;color:var(--text-muted);">No señala directamente a otros artículos.</p>`}
        <div class="sidebar-section-title" style="margin-top:20px;">↙ Artículos que señalan a este (${entrantes.length})</div>
        ${entrantes.length ? entrantes.map((c) => renderArtLink(c, true)).join("") : `<p style="font-size:0.84rem;color:var(--text-muted);">Ningún otro artículo indexado señala directamente a este precepto.</p>`}
        <div class="sidebar-section-title" style="margin-top:20px;">Leyes que modifican o citan esta norma (${citadaPor.length})</div>
        ${citadaPor.length ? citadaPor.map((ref) => `<a href="/l/${encodeURIComponent(ref.idBoe)}/title1" class="toc-link"><span class="tag">${escapeHtml(ref.relacion)}</span> ${escapeHtml(ref.idBoe)}<br><span style="font-size:0.76rem;color:var(--text-muted);">${escapeHtml(ref.titulo || "")}</span></a>`).join("")
        : `<p style="font-size:0.84rem;color:var(--text-muted);">Sin referencias posteriores registradas aún.</p>`}
        ${salientes.length ? `
          <div class="sidebar-section-title" style="margin-top:20px;">Normas modificadas o citadas por esta ley (${salientes.length})</div>
          ${salientes.map((ref) => `<a href="/l/${encodeURIComponent(ref.idBoe)}/title1" class="toc-link"><span class="tag">${escapeHtml(ref.relacion)}</span> ${escapeHtml(ref.idBoe)}<br><span style="font-size:0.76rem;color:var(--text-muted);">${escapeHtml(ref.titulo || "")}</span></a>`).join("")}
        ` : ""}
      `;
      bindClose();
    } catch {
      drawer.innerHTML = `<div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px;"><strong>Relaciones</strong><button id="btn-close-drawer" class="icon-btn">✕</button></div><p style="font-size:0.84rem;color:var(--danger);">No se pudieron cargar las relaciones.</p>`;
      bindClose();
    }
  }

  function initGlobalUI() {
    const savedTheme = getTheme();
    if (savedTheme) document.documentElement.dataset.theme = savedTheme;

    const btnTheme = document.getElementById("btn-theme");
    if (btnTheme) {
      btnTheme.onclick = () => setTheme(document.documentElement.dataset.theme === "dark" ? "light" : "dark");
    }

    const sidebar = document.getElementById("sidebar");
    const btnSidebar = document.getElementById("btn-toggle-sidebar");
    if (btnSidebar && sidebar) {
      if (window.innerWidth <= 768) sidebar.classList.add("collapsed");
      btnSidebar.onclick = () => sidebar.classList.toggle("collapsed");
    }

    // Backdrop for mobile/tablet overlays
    const backdrop = document.getElementById("ui-backdrop");
    const drawer = document.getElementById("drawer");
    if (backdrop && sidebar && drawer) {
      let lastIsMobile = window.innerWidth <= 768;
      const syncBackdrop = () => {
        const isMobile = window.innerWidth <= 768;
        const isTablet = window.innerWidth <= 1024;
        if (isMobile && !lastIsMobile) {
          sidebar.classList.add("collapsed");
        }
        lastIsMobile = isMobile;
        const sideOpen = isMobile && !sidebar.classList.contains("collapsed");
        const drawerOpen = isTablet && !drawer.hidden;
        backdrop.classList.toggle("active", sideOpen || drawerOpen);
      };
      backdrop.onclick = () => {
        if (window.innerWidth <= 768) sidebar.classList.add("collapsed");
        drawer.hidden = true;
        syncBackdrop();
      };
      new MutationObserver(syncBackdrop).observe(sidebar, { attributes: true, attributeFilter: ["class"] });
      new MutationObserver(syncBackdrop).observe(drawer, { attributes: true, attributeFilter: ["hidden"] });
      window.addEventListener("resize", syncBackdrop, { passive: true });
      document.addEventListener("keydown", (ev) => {
        if (ev.key === "Escape" && window.innerWidth <= 768 && !sidebar.classList.contains("collapsed")) {
          sidebar.classList.add("collapsed");
          syncBackdrop();
        }
      });
    }

    // Time machine date selector (debounce + validate year so typing digits never reloads prematurely)
    const dateInput = document.getElementById("case-date-input");
    const btnClearDate = document.getElementById("btn-clear-date");
    if (dateInput) {
      const currentURL = new URL(window.location.href);
      const urlFecha = currentURL.searchParams.get("fecha");
      if (urlFecha) {
        sessionStorage.setItem("lex_case_date", urlFecha);
        dateInput.value = urlFecha;
      } else {
        const savedFecha = sessionStorage.getItem("lex_case_date") || "";
        if (savedFecha && !dateInput.value) {
          dateInput.value = savedFecha;
          if (btnClearDate) btnClearDate.hidden = false;
        }
      }
      let dateTimer = null;
      let lastApplied = urlFecha || "";
      const isValidCaseDate = (val) => {
        if (!val) return true;
        if (!/^\d{4}-\d{2}-\d{2}$/.test(val)) return false;
        const yr = parseInt(val.slice(0, 4), 10);
        return yr >= 1800 && yr <= 2100;
      };
      const applyDateIfReady = (immediate) => {
        clearTimeout(dateTimer);
        const val = (dateInput.value || "").trim();
        if (val === lastApplied || !isValidCaseDate(val)) return;
        const run = () => {
          lastApplied = val;
          updateURLDateParam(val);
        };
        if (immediate) run();
        else dateTimer = setTimeout(run, 700);
      };
      dateInput.addEventListener("change", () => applyDateIfReady(false));
      dateInput.addEventListener("blur", () => applyDateIfReady(true));
      dateInput.addEventListener("keydown", (ev) => {
        if (ev.key === "Enter") {
          ev.preventDefault();
          applyDateIfReady(true);
        }
      });
    }
    if (btnClearDate) {
      btnClearDate.onclick = () => updateURLDateParam("");
    }

    // Scope (ámbito de aplicación) & CCAA selectors persisted across pages/laws
    const ambitoSelect = document.getElementById("ambito-select");
    const ccaaWrap = document.getElementById("ccaa-wrap");
    const ccaaSelect = document.getElementById("ccaa-select");
    if (ambitoSelect) {
      const curParams = new URL(window.location.href).searchParams;
      if (curParams.has("ambito")) {
        const uAmb = (curParams.get("ambito") || "all").toLowerCase();
        if (uAmb === "all") {
          sessionStorage.removeItem("lex_ambito");
          sessionStorage.removeItem("lex_ccaa");
        } else {
          sessionStorage.setItem("lex_ambito", uAmb);
          if (uAmb === "autonomico") {
            const uCCAA = (curParams.get("ccaa") || "").toLowerCase();
            if (uCCAA) sessionStorage.setItem("lex_ccaa", uCCAA);
            else sessionStorage.removeItem("lex_ccaa");
          } else {
            sessionStorage.removeItem("lex_ccaa");
          }
        }
      } else {
        const savedAmb = sessionStorage.getItem("lex_ambito") || "all";
        const savedCCAA = sessionStorage.getItem("lex_ccaa") || "";
        if (savedAmb && savedAmb !== "all") {
          ambitoSelect.value = savedAmb;
          if (ccaaWrap) ccaaWrap.hidden = savedAmb !== "autonomico";
          if (ccaaSelect && savedAmb === "autonomico") {
            ccaaSelect.value = savedCCAA;
          }
        }
      }

      ambitoSelect.addEventListener("change", () => {
        const val = ambitoSelect.value || "all";
        const url = new URL(window.location.href);
        if (val === "all") {
          url.searchParams.delete("ambito");
          url.searchParams.delete("ccaa");
          sessionStorage.removeItem("lex_ambito");
          sessionStorage.removeItem("lex_ccaa");
        } else {
          url.searchParams.set("ambito", val);
          sessionStorage.setItem("lex_ambito", val);
          if (val !== "autonomico") {
            url.searchParams.delete("ccaa");
            sessionStorage.removeItem("lex_ccaa");
          } else {
            const curCCAA = (ccaaSelect ? ccaaSelect.value : sessionStorage.getItem("lex_ccaa")) || "";
            if (curCCAA) url.searchParams.set("ccaa", curCCAA);
          }
        }
        if (ccaaWrap) ccaaWrap.hidden = val !== "autonomico";
        // If user is reading a single law, jump to home/search filtered by that scope
        if (url.pathname.startsWith("/l/")) {
          url.pathname = "/";
        }
        softNavigate(url.toString(), { noCache: true });
      });
    }
    if (ccaaSelect) {
      ccaaSelect.addEventListener("change", () => {
        const val = (ccaaSelect.value || "").trim();
        const url = new URL(window.location.href);
        url.searchParams.set("ambito", "autonomico");
        sessionStorage.setItem("lex_ambito", "autonomico");
        if (val) {
          url.searchParams.set("ccaa", val);
          sessionStorage.setItem("lex_ccaa", val);
        } else {
          url.searchParams.delete("ccaa");
          sessionStorage.removeItem("lex_ccaa");
        }
        if (url.pathname.startsWith("/l/")) {
          url.pathname = "/";
        }
        softNavigate(url.toString(), { noCache: true });
      });
    }

    // Save search query, preserve active filters, and power live autocomplete ("Google de leyes")
    const globalSearchForm = document.getElementById("global-search-form");
    const globalSearchInput = document.getElementById("global-search");
    const getScopeParams = () => {
      const p = new URLSearchParams();
      const curParams = new URL(window.location.href).searchParams;
      const amb = ambitoSelect ? ambitoSelect.value : (curParams.get("ambito") || sessionStorage.getItem("lex_ambito") || "");
      const ccaa = ccaaSelect ? ccaaSelect.value : (curParams.get("ccaa") || sessionStorage.getItem("lex_ccaa") || "");
      const fecha = getCaseDate();
      if (amb && amb !== "all") p.set("ambito", amb);
      if (amb === "autonomico" && ccaa) p.set("ccaa", ccaa);
      if (fecha) p.set("fecha", fecha);
      return p;
    };
    if (globalSearchForm && globalSearchInput) {
      globalSearchForm.style.position = "relative";
      globalSearchForm.addEventListener("submit", (ev) => {
        saveSearchHistory(globalSearchInput.value);
        globalSearchForm.querySelectorAll("input.lex-hidden-filter").forEach((el) => el.remove());
        const q = (globalSearchInput.value || "").trim();
        const params = new URLSearchParams();
        if (q) params.set("q", q);
        getScopeParams().forEach((val, key) => params.set(key, val));
        if (window.LEX_WORKSPACE && typeof window.LEX_WORKSPACE.navigate === "function") {
          ev.preventDefault();
          closeDD();
          softNavigate("/buscar" + (params.toString() ? "?" + params.toString() : ""), { noCache: true });
          return;
        }
        getScopeParams().forEach((val, key) => {
          const h = document.createElement("input");
          h.type = "hidden";
          h.name = key;
          h.value = val;
          h.className = "lex-hidden-filter";
          globalSearchForm.appendChild(h);
        });
      });

      const dropdown = document.createElement("div");
      dropdown.id = "global-search-dropdown";
      dropdown.className = "search-dropdown";
      dropdown.hidden = true;
      dropdown.setAttribute("role", "listbox");
      globalSearchForm.appendChild(dropdown);

      let ddTimer = null;
      let ddAbort = null;
      let activeIdx = -1;
      const getItems = () => Array.from(dropdown.querySelectorAll("a.search-dd-item"));
      const closeDD = () => { dropdown.hidden = true; activeIdx = -1; };
      const setActive = (idx) => {
        const items = getItems();
        if (!items.length) return;
        activeIdx = ((idx % items.length) + items.length) % items.length;
        items.forEach((el, i) => el.classList.toggle("active", i === activeIdx));
      };

      const renderDD = (q, data) => {
        const scope = getScopeParams();
        const qsSuffix = scope.toString() ? `&${scope.toString()}` : "";
        const fechaSuffix = scope.get("fecha") ? `?fecha=${encodeURIComponent(scope.get("fecha"))}` : "";
        const parts = [];
        if (data.directHit) {
          const d = data.directHit;
          const href = `/l/${encodeURIComponent(d.idBoe)}/${encodeURIComponent(d.bloqueSlug)}${fechaSuffix}#art=${encodeURIComponent(d.numArt)}`;
          parts.push(`<div class="search-dd-section">⚡ Salto directo</div>`);
          parts.push(`<a role="option" class="search-dd-item search-dd-direct" href="${href}"><strong>${escapeHtml(d.artTitulo)}</strong><span>${escapeHtml(d.normaTitulo)} · ${escapeHtml(d.idBoe)}</span></a>`);
        }
        const normas = (data.normas || []).slice(0, 4);
        if (normas.length) {
          parts.push(`<div class="search-dd-section">Normas</div>`);
          normas.forEach((n) => {
            parts.push(`<a role="option" class="search-dd-item" href="/l/${encodeURIComponent(n.idBoe)}/title1${fechaSuffix}"><strong>${escapeHtml(n.titulo)}</strong><span>${escapeHtml(n.idBoe)}${n.ambito ? " · " + escapeHtml(n.ambito) : ""}</span></a>`);
          });
        }
        const arts = (data.articulos || []).slice(0, 4);
        if (arts.length) {
          parts.push(`<div class="search-dd-section">Artículos</div>`);
          arts.forEach((a) => {
            const href = `/l/${encodeURIComponent(a.idBoe)}/${encodeURIComponent(a.bloqueSlug)}?q=${encodeURIComponent(q)}${scope.get("fecha") ? "&fecha=" + encodeURIComponent(scope.get("fecha")) : ""}#art=${encodeURIComponent(a.numArt)}`;
            parts.push(`<a role="option" class="search-dd-item" href="${href}"><strong>${escapeHtml(a.artTitulo)} <em style="font-weight:400;color:var(--text-muted);">— ${escapeHtml(a.normaTitulo)}</em></strong><span>${a.snippetHtml || ""}</span></a>`);
          });
        }
        if (!parts.length) {
          parts.push(`<div class="search-dd-empty">Sin coincidencias rápidas. Pulsa Enter para búsqueda completa.</div>`);
        } else {
          parts.push(`<a role="option" class="search-dd-item search-dd-all" href="/buscar?q=${encodeURIComponent(q)}${qsSuffix}">Ver todos los resultados para «${escapeHtml(q)}» →</a>`);
        }
        dropdown.innerHTML = parts.join("");
        dropdown.hidden = false;
        activeIdx = -1;
      };

      globalSearchInput.addEventListener("input", () => {
        clearTimeout(ddTimer);
        const q = globalSearchInput.value.trim();
        if (q.length < 2) { closeDD(); return; }
        ddTimer = setTimeout(async () => {
          if (ddAbort) ddAbort.abort();
          ddAbort = new AbortController();
          try {
            const p = getScopeParams();
            p.set("q", q);
            p.set("limit", "6");
            const resp = await fetch(`/api/v1/buscar?${p.toString()}`, { signal: ddAbort.signal });
            if (!resp.ok) return;
            const data = await resp.json();
            if (globalSearchInput.value.trim() === q) renderDD(q, data);
          } catch {}
        }, 160);
      });

      globalSearchInput.addEventListener("keydown", (ev) => {
        if (dropdown.hidden) return;
        if (ev.key === "ArrowDown") { ev.preventDefault(); setActive(activeIdx + 1); }
        else if (ev.key === "ArrowUp") { ev.preventDefault(); setActive(activeIdx - 1); }
        else if (ev.key === "Enter" && activeIdx >= 0) {
          const items = getItems();
          if (items[activeIdx]) { ev.preventDefault(); closeDD(); softNavigate(items[activeIdx].href); }
        }
      });

      document.addEventListener("click", (ev) => {
        if (!globalSearchForm.contains(ev.target)) closeDD();
      });
    }

    // Render recent searches chips if slot exists
    const recentSlot = document.getElementById("recent-searches-slot");
    if (recentSlot) {
      const hist = getSearchHistory();
      if (hist.length) {
        recentSlot.innerHTML = `<span style="font-size:0.78rem;color:var(--text-muted);">Búsquedas recientes:</span> ` +
          hist.map((h) => `<a href="/buscar?q=${encodeURIComponent(h)}" class="art-btn">${escapeHtml(h)}</a>`).join(" ");
      }
    }

    // Keyboard shortcuts: "/" focuses search, "Esc" closes drawer/dropdown or blurs
    document.addEventListener("keydown", (ev) => {
      const tag = (document.activeElement && document.activeElement.tagName) || "";
      if (ev.key === "/" && tag !== "INPUT" && tag !== "TEXTAREA") {
        ev.preventDefault();
        if (globalSearchInput) globalSearchInput.focus();
      } else if (ev.key === "Escape") {
        const dd = document.getElementById("global-search-dropdown");
        if (dd && !dd.hidden) {
          dd.hidden = true;
        } else if (drawer && !drawer.hidden) {
          drawer.hidden = true;
        } else if (globalSearchInput && document.activeElement === globalSearchInput) {
          globalSearchInput.blur();
        }
      }
    });

    // Scroll to top floating button
    const btnTop = document.getElementById("btn-scroll-top");
    if (btnTop) {
      const update = () => { btnTop.classList.toggle("visible", window.scrollY > 380); };
      window.addEventListener("scroll", update, { passive: true });
      btnTop.onclick = () => window.scrollTo({ top: 0, behavior: "smooth" });
      update();
    }

    // Delegated article actions (Citar, Enlace, Concordancias, ECLI)
    document.addEventListener("click", (ev) => {
      const btnCopy = ev.target.closest(".btn-copy-cita");
      if (btnCopy) {
        const card = btnCopy.closest(".articulo-card");
        if (!card) return;
        const bodyEl = card.querySelector(".articulo-body");
        const tituloArt = card.dataset.titulo || "";
        const normaTitulo = btnCopy.dataset.normaTitulo || "";
        const idBoe = btnCopy.dataset.idBoe || "";
        const fecha = getCaseDate();
        const notaFecha = fecha ? ` [Redacción vigente a ${fecha}]` : "";
        const txt = `${tituloArt} — ${normaTitulo} (${idBoe})${notaFecha}:\n\n«${bodyEl ? bodyEl.innerText.trim() : ""}»`;
        navigator.clipboard.writeText(txt).catch(() => {});
        if (window.LEX_PERSONALIZER && idBoe) {
          window.LEX_PERSONALIZER.recordInteraction(idBoe, { titulo: normaTitulo }, 2.0, "");
        }
        btnCopy.textContent = "Copiado ✓";
        setTimeout(() => { btnCopy.textContent = "Citar"; }, 1600);
        return;
      }

      const btnLink = ev.target.closest(".btn-copy-link");
      if (btnLink) {
        const idBoe = btnLink.dataset.idBoe || "";
        const bloque = btnLink.dataset.bloque || "title1";
        const artSlug = btnLink.dataset.art || "";
        const num = artSlug.replace(/^art-/, "");
        const url = `${window.location.origin}/l/${idBoe}/${bloque}#art=${num}`;
        navigator.clipboard.writeText(url).catch(() => {});
        btnLink.textContent = "URL copiada ✓";
        setTimeout(() => { btnLink.textContent = "Enlace"; }, 1600);
        return;
      }

      const btnConc = ev.target.closest(".btn-concordancias");
      if (btnConc) {
        openConcordanciasDrawer(btnConc.dataset.idBoe, btnConc.dataset.art);
        return;
      }

      const btnEcli = ev.target.closest(".btn-copy-ecli");
      if (btnEcli) {
        const ecli = btnEcli.dataset.ecli || "";
        navigator.clipboard.writeText(ecli).catch(() => {});
        btnEcli.textContent = "ECLI copiado ✓";
        setTimeout(() => { btnEcli.textContent = ecli; }, 1600);
      }
    });

  }

  function initPageDOM(opts) {
    // Render recent searches chips if slot exists
    const recentSlot = document.getElementById("recent-searches-slot");
    if (recentSlot) {
      const hist = getSearchHistory();
      if (hist.length) {
        recentSlot.innerHTML = `<span style="font-size:0.78rem;color:var(--text-muted);">Búsquedas recientes:</span> ` +
          hist.map((h) => `<a href="/buscar?q=${encodeURIComponent(h)}" class="art-btn">${escapeHtml(h)}</a>`).join(" ");
      }
    }

    const filterInput = document.getElementById("in-law-filter");
    const chkDerogados = document.getElementById("chk-hide-derogados");
    const applyFilter = () => {
      const q = (filterInput ? filterInput.value : "").trim().toLowerCase();
      const hideDer = chkDerogados ? chkDerogados.checked : false;
      document.querySelectorAll("#articles-container .articulo-card").forEach((card) => {
        const isDer = card.classList.contains("derogado");
        const txt = (card.textContent || "").toLowerCase();
        const visible = (!hideDer || !isDer) && (!q || txt.includes(q));
        card.style.display = visible ? "" : "none";
      });
    };
    if (filterInput) filterInput.addEventListener("input", applyFilter);
    if (chkDerogados) chkDerogados.addEventListener("change", applyFilter);

    // Server-backed in-law FTS5 search in sidebar
    const sideInput = document.getElementById("sidebar-law-search-input");
    const sideResults = document.getElementById("sidebar-law-search-results");
    if (sideInput && sideResults) {
      const idBoe = sideInput.dataset.idBoe;
      let timer;
      sideInput.addEventListener("input", () => {
        clearTimeout(timer);
        const q = sideInput.value.trim();
        if (!q) { sideResults.innerHTML = ""; return; }
        timer = setTimeout(async () => {
          try {
            const fecha = encodeURIComponent(getCaseDate());
            const resp = await fetch(`/l/${encodeURIComponent(idBoe)}/buscar?q=${encodeURIComponent(q)}&fecha=${fecha}`);
            if (resp.ok) sideResults.innerHTML = await resp.text();
          } catch {}
        }, 200);
      });
    }

    // Record visit for local personalizer if on a norm page
    const normaMeta = document.getElementById("norma-meta-marker");
    if (normaMeta && window.LEX_PERSONALIZER) {
      window.LEX_PERSONALIZER.recordInteraction(
        normaMeta.dataset.idBoe,
        { titulo: normaMeta.dataset.titulo, ambito: normaMeta.dataset.ambito, rango: normaMeta.dataset.rango },
        1.0,
        normaMeta.dataset.bloque || ""
      );
    }

    // Infinite scroll batch loader for /completa
    const sentinel = document.getElementById("scroll-sentinel");
    if (sentinel && sentinel.dataset.nextUrl) {
      let loading = false;
      const obs = new IntersectionObserver(async (entries) => {
        if (loading || !entries[0].isIntersecting) return;
        const nextUrl = sentinel.dataset.nextUrl;
        if (!nextUrl) { obs.disconnect(); return; }
        loading = true;
        try {
          const resp = await fetch(nextUrl);
          if (!resp.ok) throw new Error();
          const html = await resp.text();
          const tmp = document.createElement("div");
          tmp.innerHTML = html;
          const container = document.getElementById("articles-container");
          const newSentinel = tmp.querySelector("#next-batch-marker");
          if (newSentinel) {
            sentinel.dataset.nextUrl = newSentinel.dataset.nextUrl || "";
            newSentinel.remove();
          } else {
            sentinel.dataset.nextUrl = "";
          }
          while (tmp.firstChild) container.appendChild(tmp.firstChild);
          if (!sentinel.dataset.nextUrl) {
            sentinel.remove();
            obs.disconnect();
          }
        } catch {
          obs.disconnect();
        } finally {
          loading = false;
        }
      }, { rootMargin: "450px" });
      obs.observe(sentinel);
    }

    // Toggle favorite button (PWA/Store mode)
    const btnFav = document.getElementById("btn-toggle-fav");
    if (btnFav && window.LEX_PWA) {
      const idBoe = btnFav.dataset.idBoe;
      const syncBtn = () => {
        const isFav = window.LEX_PWA.isFavorite(idBoe);
        btnFav.textContent = isFav ? "★ Guardada offline" : "☆ Guardar offline";
        btnFav.classList.toggle("active", isFav);
      };
      syncBtn();
      btnFav.onclick = async () => {
        await window.LEX_PWA.toggleFavorite({
          idBoe,
          titulo: btnFav.dataset.titulo || idBoe,
          fechaActualizacionBoe: btnFav.dataset.fechaAct || "",
        });
        syncBtn();
      };
    }

    // Inline Crónicas TS full review loader (bind once globally)
    if (!window.__lexToggleBound) {
      window.__lexToggleBound = true;
      document.addEventListener("toggle", async (ev) => {
        const det = ev.target;
        if (!det || !det.classList || !det.classList.contains("jurisprudencia-full") || !det.open) return;
        if (det.dataset.loaded === "1") return;
        const jid = det.dataset.jurisId;
        const bodyEl = det.querySelector(".jurisprudencia-full-body");
        if (!jid || !bodyEl) return;
        try {
          const resp = await fetch(`/api/v1/jurisprudencia/${encodeURIComponent(jid)}/html`);
          if (!resp.ok) throw new Error();
          bodyEl.innerHTML = await resp.text();
          det.dataset.loaded = "1";
        } catch {
          bodyEl.textContent = "No se pudo cargar la reseña completa.";
        }
      }, true);
    }

    // Highlight ?q=... terms inside opened article bodies (accent-insensitive)
    const urlQ = (new URL(window.location.href).searchParams.get("q") || "").trim();
    if (urlQ.length >= 2) {
      const map = { a: "[aáàäâ]", e: "[eéèëê]", i: "[iíìïî]", o: "[oóòöô]", u: "[uúùüû]", n: "[nñ]" };
      const terms = urlQ.split(/\s+/).filter((t) => t.length >= 2).map((t) =>
        t.normalize("NFD").replace(/[\u0300-\u036f]/g, "").toLowerCase()
          .split("").map((ch) => map[ch] || ch.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("")
      );
      if (terms.length) {
        const rx = new RegExp(`(${terms.join("|")})(?![^<]*>)`, "gi");
        document.querySelectorAll("#articles-container .articulo-body").forEach((body) => {
          body.innerHTML = body.innerHTML.replace(rx, "<mark>$1</mark>");
        });
      }
    }

    focusHashArticle(Boolean(opts && opts.softNav));
    if (!window.__lexHashBound) {
      window.__lexHashBound = true;
      window.addEventListener("hashchange", () => focusHashArticle(false));
    }
  }

  window.LEX_APP_REINIT = initPageDOM;
  document.addEventListener("DOMContentLoaded", () => {
    initGlobalUI();
    initPageDOM();
  });
})();

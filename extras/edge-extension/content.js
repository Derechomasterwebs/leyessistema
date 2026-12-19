// Script inyectado bajo demanda en la pestaña activa o en la ventana dedicada
// del modo autopiloto del CENDOJ.
// Selectores verificados contra el DOM real de https://www.poderjudicial.es/search/indexAN.jsp
// (inspirado en ComputingVictor/MCP-CENDOJ):
//   - Modal Aviso Legal: button.close, button[data-dismiss="modal"]
//   - Fecha desde/hasta: input#frmBusquedajurisprudencia_FECHARESOLUCIONDESDE / HASTA (DD/MM/YYYY)
//   - Jurisdicción: button#frmBusquedajurisprudencia_JURISDICCIONmultiselec
//   - Botón Buscar: button#srcjur_search
//   - Resultados: div#jurisprudenciaresults_searchresults div.searchresult
//   - Enlace contenedora: a[id^="ref-"] (data-roj, data-fechares)
//   - Metadatos: div.metadatos (ECLI, Ponente, Nº Resolución, Nº Recurso, Municipio)
//   - Paginación: goToPage('jurisprudencia', target) o input[name="gotopage"] + Enter
//
// Nunca resuelve ni evita CAPTCHAs: si detecta una verificación visible,
// devuelve { blocked: true } para que el autopiloto se pause y espere a que tú
// la resuelvas manualmente y pulses «Seguir».

(() => {
  const rxECLI = /\b(ECLI:ES:[A-Z0-9]+:\d{4}:[A-Z0-9]+)\b/i;
  const rxROJ = /\bROJ:\s*([A-Z0-9 ]+\/\d{4})/i;

  const FROM_SELECTORS = [
    "input#frmBusquedajurisprudencia_FECHARESOLUCIONDESDE",
    "input[name*='FECHADESDE']",
    "#FECHADESDE",
    "input[id*='fechaDesde']",
  ];
  const TO_SELECTORS = [
    "input#frmBusquedajurisprudencia_FECHARESOLUCIONHASTA",
    "input[name*='FECHAHASTA']",
    "#FECHAHASTA",
    "input[id*='fechaHasta']",
  ];

  function queryFirst(selectors) {
    for (const sel of selectors) {
      const el = document.querySelector(sel);
      if (el) return el;
    }
    return null;
  }

  function isVisible(el) {
    if (!el) return false;
    const style = window.getComputedStyle(el);
    return style.display !== "none" && style.visibility !== "hidden" && el.offsetParent !== null;
  }

  function detectVisibleCheck() {
    const selectors = [
      "iframe[src*='recaptcha']",
      "iframe[src*='hcaptcha']",
      "iframe[src*='turnstile']",
      ".g-recaptcha",
      ".h-captcha",
      ".cf-turnstile",
      "img[src*='captcha' i]",
    ];
    for (const sel of selectors) {
      const el = document.querySelector(sel);
      if (el && el.offsetParent !== null) {
        return `Verificación visible detectada (${sel}). Resuélvela manualmente en la ventana del autopiloto y pulsa «Seguir».`;
      }
    }
    const visibleText = ((document.body && document.body.innerText) || "").toLowerCase();
    for (const marker of [
      "too many requests",
      "acceso denegado",
      "demasiadas peticiones",
      "verify you are human",
      "checking your browser",
      "introduzca el código de verificación",
    ]) {
      if (visibleText.includes(marker)) {
        return `Aviso/bloqueo visible detectado (${marker}). Revísalo en la ventana del autopiloto y pulsa «Seguir».`;
      }
    }
    return null;
  }

  function acceptLegalNotice() {
    // 1. Modal real de Aviso Legal en CENDOJ
    const closeBtn = document.querySelector('button.close, button[data-dismiss="modal"]');
    if (closeBtn && isVisible(closeBtn)) {
      closeBtn.click();
      return { clicked: true, via: "modal-close" };
    }
    // 2. Fallback por texto
    const candidates = Array.from(
      document.querySelectorAll("button, input[type='button'], input[type='submit'], a")
    );
    for (const el of candidates) {
      if (!isVisible(el)) continue;
      const txt = (el.innerText || el.value || "").trim().toLowerCase();
      if (txt === "aceptar" || txt.includes("aceptar condiciones") || el.id === "btnAceptar") {
        el.click();
        return { clicked: true, via: "text" };
      }
    }
    return { clicked: false };
  }

  function isoToSpanish(iso) {
    const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec((iso || "").trim());
    if (!m) return iso;
    return `${m[3]}/${m[2]}/${m[1]}`;
  }

  async function typeSequentially(el, value) {
    el.focus();
    el.value = "";
    el.dispatchEvent(new Event("input", { bubbles: true }));
    for (const ch of String(value)) {
      el.dispatchEvent(new KeyboardEvent("keydown", { key: ch, bubbles: true }));
      el.dispatchEvent(new KeyboardEvent("keypress", { key: ch, bubbles: true }));
      el.value += ch;
      el.dispatchEvent(new Event("input", { bubbles: true }));
      el.dispatchEvent(new KeyboardEvent("keyup", { key: ch, bubbles: true }));
      await new Promise((r) => setTimeout(r, 35));
    }
    el.dispatchEvent(new Event("change", { bubbles: true }));
    el.blur();
  }

  async function fillDateInputs(isoDate) {
    const es = isoToSpanish(isoDate);
    const fromEl = queryFirst(FROM_SELECTORS);
    const toEl = queryFirst(TO_SELECTORS);
    if (!fromEl || !toEl) {
      return { ok: false, error: "No se encontraron los campos de fecha de CENDOJ en esta pestaña." };
    }
    await typeSequentially(fromEl, es);
    await typeSequentially(toEl, es);
    return { ok: true, fechaEs: es };
  }

  async function selectJurisdictions(rawList) {
    const list = (rawList || "")
      .split(",")
      .map((x) => x.trim())
      .filter(Boolean);
    if (list.length === 0) return { ok: true, selected: 0 };

    const groupBtn = document.querySelector(
      "button#frmBusquedajurisprudencia_JURISDICCIONmultiselec"
    );
    const group = groupBtn ? groupBtn.closest("div.btn-group") : null;
    if (!group) return { ok: false, selected: 0 };
    const toggle = group.querySelector("button.multiselect");
    if (!toggle) return { ok: false, selected: 0 };

    toggle.click();
    await new Promise((r) => setTimeout(r, 400));

    let selected = 0;
    const lis = Array.from(group.querySelectorAll("ul.multiselect-container li"));
    for (const jur of list) {
      const target = lis.find((li) =>
        (li.innerText || "").toLowerCase().includes(jur.toLowerCase())
      );
      if (!target) continue;
      const cb = target.querySelector('input[type="checkbox"]');
      const lbl = target.querySelector("label");
      if (cb && !cb.checked && lbl) {
        lbl.click();
        selected++;
      }
    }
    toggle.click();
    await new Promise((r) => setTimeout(r, 300));
    return { ok: true, selected };
  }

  function submitSearch() {
    const realBtn = document.querySelector("button#srcjur_search");
    if (realBtn && isVisible(realBtn)) {
      realBtn.click();
      return { ok: true, via: "srcjur_search" };
    }
    const candidates = Array.from(
      document.querySelectorAll("button, input[type='submit'], input[type='button']")
    );
    for (const el of candidates) {
      if (!isVisible(el)) continue;
      const txt = (el.innerText || el.value || "").trim().toLowerCase();
      if (txt === "buscar" || el.id === "btnBuscar") {
        el.click();
        return { ok: true, via: "text" };
      }
    }
    return { ok: false, error: "No se encontró el botón Buscar (button#srcjur_search) en CENDOJ." };
  }

  function hasSearchForm() {
    return Boolean(queryFirst(FROM_SELECTORS) && queryFirst(TO_SELECTORS));
  }

  function getResultsState() {
    const blocked = detectVisibleCheck();
    if (blocked) return { state: "blocked", error: blocked };

    const loading = document.querySelector("div.loading-results");
    if (loading && isVisible(loading)) return { state: "loading" };

    const refs = document.querySelectorAll(
      'div#jurisprudenciaresults_searchresults a[id^="ref-"]'
    );
    if (refs.length > 0) return { state: "ready", count: refs.length };

    const bodyText = ((document.body && document.body.innerText) || "").toLowerCase();
    if (
      bodyText.includes("no se han encontrado resultados") ||
      bodyText.includes("sin resultados")
    ) {
      return { state: "empty", count: 0 };
    }
    return { state: "waiting", count: 0 };
  }

  function getCurrentPageNumber() {
    const input = document.querySelector('input[name="gotopage"]');
    if (!input) return 1;
    const n = parseInt(input.value, 10);
    return Number.isFinite(n) && n >= 1 ? n : 1;
  }

  function extractTotalResults() {
    const bodyText = (document.body && document.body.innerText) || "";
    const m = /(\d[\d.]*)\s+resultados/i.exec(bodyText);
    if (m) {
      const n = parseInt(m[1].replace(/\./g, ""), 10);
      if (Number.isFinite(n)) return n;
    }
    return document.querySelectorAll(
      'div#jurisprudenciaresults_searchresults a[id^="ref-"]'
    ).length;
  }

  function absCendojUrl(href) {
    if (!href) return "";
    if (/^https?:\/\//i.test(href)) return href;
    if (href.startsWith("/")) return `https://www.poderjudicial.es${href}`;
    return `https://www.poderjudicial.es/search/${href}`;
  }

  function safeFilename(ecli, roj, docId, idx) {
    const base = ecli || (roj ? roj.replace(/\s+/g, "_") : docId || `cendoj_${idx + 1}`);
    return `${base.replace(/[^\w.-]+/g, "_")}.pdf`;
  }

  function scanPdfLinks() {
    const blocked = detectVisibleCheck();
    if (blocked) {
      return { ok: false, blocked: true, error: blocked };
    }

    // 1. Parser real de tarjetas de CENDOJ (div.searchresult + a[id^="ref-"])
    const cards = Array.from(
      document.querySelectorAll("div#jurisprudenciaresults_searchresults div.searchresult")
    );
    if (cards.length > 0) {
      const items = [];
      const seen = new Set();
      cards.forEach((card, i) => {
        const titleEl = card.querySelector('a[id^="ref-"]');
        if (!titleEl) return;
        const href = absCendojUrl(titleEl.getAttribute("href") || titleEl.href || "");
        if (!href || seen.has(href)) return;
        seen.add(href);

        const rawId = titleEl.getAttribute("id") || "";
        const docId = rawId.replace(/^ref-/, "") || `doc_${i + 1}`;
        const titleText = (titleEl.innerText || "").trim();
        const roj = (titleEl.getAttribute("data-roj") || "").trim().toUpperCase();
        const fechaRaw = (titleEl.getAttribute("data-fechares") || "").trim();
        const fecha =
          fechaRaw.length === 8 && /^\d{8}$/.test(fechaRaw)
            ? `${fechaRaw.slice(0, 4)}-${fechaRaw.slice(4, 6)}-${fechaRaw.slice(6, 8)}`
            : "";

        const metaEl = card.querySelector("div.metadatos");
        const metaText = metaEl ? metaEl.innerText || "" : card.innerText || "";
        const ecliM = /ECLI:\s*([^\s\n\r]+)/i.exec(metaText) || rxECLI.exec(metaText);
        const ecli = ecliM ? ecliM[1].trim().toUpperCase() : "";
        const ponM = /Ponente:\s*([^\n\r]+?)(?=\s{2,}|$)/i.exec(metaText);
        const ponente = ponM ? ponM[1].trim() : "";

        let organo = titleText;
        if (titleText.includes(" - ROJ:")) {
          const left = titleText.split(" - ROJ:")[0];
          organo = left.includes(", a ") ? left.split(", a ")[0].trim() : left.trim();
        }

        const hiddenSum = card.querySelector("div.hddnsummary");
        const sumEl = hiddenSum || card.querySelector("div.summary");
        let resumen = sumEl ? (sumEl.innerText || "").trim() : "";
        resumen = resumen
          .replace(/^Resumen Automático:\s*/i, "")
          .replace(/\s*\(.*?\)\s*Ver más.*$/i, "")
          .replace(/\s*Ver más.*$/i, "")
          .trim();

        const itemKey = ecli || roj || href;
        card.dataset.leyesserverKey = itemKey;
        items.push({
          key: itemKey,
          url: href,
          ecli,
          roj,
          organo,
          ponente,
          fecha,
          titulo: titleText,
          resumen,
          filename: safeFilename(ecli, roj, docId, i),
        });
      });

      return {
        ok: true,
        mode: "cendoj_cards",
        total: extractTotalResults(),
        page: getCurrentPageNumber(),
        items,
      };
    }

    // 2. Fallback si estamos en una página directa o vista distinta con enlaces PDF
    const directPdfLinks = Array.from(
      document.querySelectorAll(
        "object[data*='accessToPDF'], a[href*='accessToPDF'], a[href*='.pdf' i], a[title*='PDF' i], a[aria-label*='PDF' i]"
      )
    );
    const seen = new Set();
    const items = [];
    directPdfLinks.forEach((el, i) => {
      const rawHref =
        el.tagName.toLowerCase() === "object"
          ? el.getAttribute("data")
          : el.getAttribute("href") || el.href;
      const href = absCendojUrl(rawHref || "");
      if (!href || seen.has(href) || href.startsWith("javascript:") || href.endsWith("#")) return;
      seen.add(href);
      const container = el.closest("tr, li, article, .resultado, .item, div") || el.parentElement;
      const text = (container ? container.innerText : el.innerText) || "";
      const ecliM = rxECLI.exec(text);
      const rojM = rxROJ.exec(text);
      const ecli = ecliM ? ecliM[1].toUpperCase() : "";
      const roj = rojM ? rojM[1].trim().toUpperCase() : "";
      items.push({
        key: ecli || roj || href,
        url: href,
        ecli,
        roj,
        filename: safeFilename(ecli, roj, "", i),
      });
    });

    return { ok: true, mode: "generic", total: items.length, page: 1, items };
  }

  function triggerGotopageInput(targetPage) {
    const blocked = detectVisibleCheck();
    if (blocked) {
      return { ok: false, blocked: true, error: blocked };
    }
    const gotoInput = document.querySelector('input[name="gotopage"]');
    if (gotoInput) {
      gotoInput.value = String(targetPage);
      gotoInput.dispatchEvent(new Event("input", { bubbles: true }));
      gotoInput.dispatchEvent(new Event("change", { bubbles: true }));
      gotoInput.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", keyCode: 13, bubbles: true }));
      gotoInput.dispatchEvent(new KeyboardEvent("keyup", { key: "Enter", keyCode: 13, bubbles: true }));
      return { ok: true, moved: true, via: "gotopage" };
    }
    const direct = document.querySelector("a[rel='next'], li.next a");
    if (direct && isVisible(direct)) {
      if (direct.disabled || direct.getAttribute("aria-disabled") === "true") {
        return { ok: true, moved: false };
      }
      direct.click();
      return { ok: true, moved: true, via: "next-link" };
    }
    return { ok: true, moved: false };
  }

  function ensureHud() {
    let hud = document.getElementById("leyesserver-hud");
    if (hud) return hud;
    hud = document.createElement("div");
    hud.id = "leyesserver-hud";
    hud.style.cssText = [
      "position:fixed",
      "top:12px",
      "right:12px",
      "z-index:2147483647",
      "width:310px",
      "max-width:calc(100vw - 24px)",
      "background:rgba(15,23,42,0.94)",
      "color:#f8fafc",
      "border:1px solid rgba(96,165,250,0.45)",
      "border-radius:10px",
      "padding:10px 12px",
      "font-family:system-ui,-apple-system,sans-serif",
      "font-size:12px",
      "line-height:1.4",
      "box-shadow:0 10px 25px rgba(0,0,0,0.35)",
      "pointer-events:none",
    ].join(";");
    hud.innerHTML = [
      '<div style="display:flex;justify-content:space-between;align-items:center;gap:6px;margin-bottom:4px;">',
      '  <strong id="ls-hud-title" style="font-size:12.5px;">leyesserver CENDOJ</strong>',
      '  <span id="ls-hud-pct" style="font-size:11px;color:#93c5fd;font-weight:700;"></span>',
      '</div>',
      '<div id="ls-hud-detail" style="color:#e2e8f0;margin-bottom:6px;"></div>',
      '<div style="height:6px;background:rgba(148,163,184,0.28);border-radius:999px;overflow:hidden;margin-bottom:6px;">',
      '  <div id="ls-hud-bar" style="height:100%;width:0%;background:#3b82f6;transition:width .25s ease;"></div>',
      '</div>',
      '<div id="ls-hud-rem" style="font-size:11px;color:#cbd5e1;"></div>',
      '<div id="ls-hud-confirm" style="font-size:11px;color:#86efac;margin-top:4px;word-break:break-word;"></div>',
    ].join("");
    document.body.appendChild(hud);
    return hud;
  }

  function updateHud(info = {}) {
    if (!document.body) return;
    const hud = ensureHud();
    const titleEl = hud.querySelector("#ls-hud-title");
    const pctEl = hud.querySelector("#ls-hud-pct");
    const detailEl = hud.querySelector("#ls-hud-detail");
    const barEl = hud.querySelector("#ls-hud-bar");
    const remEl = hud.querySelector("#ls-hud-rem");
    const confirmEl = hud.querySelector("#ls-hud-confirm");

    if (info.title) titleEl.textContent = info.title;
    if (info.detail !== undefined) detailEl.textContent = info.detail;
    if (info.remainingText !== undefined) remEl.textContent = info.remainingText;
    if (info.confirmedText !== undefined) confirmEl.textContent = info.confirmedText;

    const done = Number(info.done);
    const total = Number(info.total);
    if (Number.isFinite(done) && Number.isFinite(total) && total > 0) {
      const pct = Math.max(0, Math.min(100, Math.round((done / total) * 100)));
      pctEl.textContent = `${pct}%`;
      barEl.style.width = `${pct}%`;
    } else {
      pctEl.textContent = "";
    }

    const tone = info.tone || "info";
    if (tone === "warn") {
      hud.style.borderColor = "rgba(245,158,11,0.85)";
      barEl.style.background = "#f59e0b";
    } else if (tone === "ok") {
      hud.style.borderColor = "rgba(34,197,94,0.8)";
      barEl.style.background = "#22c55e";
    } else if (tone === "error") {
      hud.style.borderColor = "rgba(239,68,68,0.85)";
      barEl.style.background = "#ef4444";
    } else {
      hud.style.borderColor = "rgba(96,165,250,0.45)";
      barEl.style.background = "#3b82f6";
    }
  }

  function markCard(key, status, label) {
    if (!key) return { ok: false };
    const cards = Array.from(document.querySelectorAll("div.searchresult"));
    const card = cards.find((c) => c.dataset.leyesserverKey === key);
    if (!card) return { ok: false };

    const palette = {
      checking: { border: "#3b82f6", bg: "rgba(59,130,246,0.08)", pill: "#1d4ed8", fg: "#fff" },
      skipped: { border: "#94a3b8", bg: "rgba(148,163,184,0.10)", pill: "#64748b", fg: "#fff" },
      downloading: { border: "#f59e0b", bg: "rgba(245,158,11,0.10)", pill: "#d97706", fg: "#fff" },
      uploading: { border: "#2563eb", bg: "rgba(37,99,235,0.12)", pill: "#2563eb", fg: "#fff" },
      ok: { border: "#16a34a", bg: "rgba(22,163,74,0.10)", pill: "#15803d", fg: "#fff" },
      error: { border: "#dc2626", bg: "rgba(220,38,38,0.10)", pill: "#b91c1c", fg: "#fff" },
    };
    const st = palette[status] || palette.checking;
    card.style.outline = `2px solid ${st.border}`;
    card.style.outlineOffset = "2px";
    card.style.backgroundColor = st.bg;
    card.style.borderRadius = "6px";

    let badge = card.querySelector(".leyesserver-card-badge");
    if (!badge) {
      badge = document.createElement("div");
      badge.className = "leyesserver-card-badge";
      badge.style.cssText = [
        "display:inline-block",
        "margin-bottom:6px",
        "padding:2px 8px",
        "border-radius:999px",
        "font-family:system-ui,-apple-system,sans-serif",
        "font-size:11px",
        "font-weight:700",
      ].join(";");
      card.prepend(badge);
    }
    badge.style.background = st.pill;
    badge.style.color = st.fg;
    badge.textContent = label || status;

    if (status === "downloading" || status === "uploading") {
      try {
        card.scrollIntoView({ behavior: "smooth", block: "center" });
      } catch {
        // ignore
      }
    }
    return { ok: true };
  }

  window.__leyesserverCendoj = {
    detectVisibleCheck,
    acceptLegalNotice,
    hasSearchForm,
    fillDateInputs,
    selectJurisdictions,
    submitSearch,
    getResultsState,
    getCurrentPageNumber,
    extractTotalResults,
    scanPdfLinks,
    triggerGotopageInput,
    updateHud,
    markCard,
  };
})();

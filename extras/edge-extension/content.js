// Script inyectado bajo demanda en la pestaña activa o en la ventana dedicada
// del modo autopiloto del CENDOJ.
// Nunca resuelve ni evita CAPTCHAs: si detecta una verificación visible,
// devuelve { blocked: true } para que el autopiloto se pause y espere a que tú
// la resuelvas manualmente y pulses "Seguir".

(() => {
  const rxECLI = /\b(ECLI:ES:[A-Z0-9]+:\d{4}:[A-Z0-9]+)\b/i;
  const rxROJ = /\bROJ:\s*([A-Z0-9 ]+\/\d{4})/i;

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

  function isVisible(el) {
    if (!el) return false;
    const style = window.getComputedStyle(el);
    return style.display !== "none" && style.visibility !== "hidden" && el.offsetParent !== null;
  }

  function acceptLegalNotice() {
    const candidates = Array.from(
      document.querySelectorAll("button, input[type='button'], input[type='submit'], a")
    );
    for (const el of candidates) {
      if (!isVisible(el)) continue;
      const txt = (el.innerText || el.value || "").trim().toLowerCase();
      if (txt === "aceptar" || txt.includes("aceptar condiciones") || el.id === "btnAceptar") {
        el.click();
        return { clicked: true };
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
      await new Promise((r) => setTimeout(r, 45));
    }
    el.dispatchEvent(new Event("change", { bubbles: true }));
    el.blur();
  }

  async function fillDateInputs(isoDate) {
    const es = isoToSpanish(isoDate);
    const fromSel = "input[name*='FECHADESDE'], #FECHADESDE, input[id*='fechaDesde']";
    const toSel = "input[name*='FECHAHASTA'], #FECHAHASTA, input[id*='fechaHasta']";
    const fromEl = document.querySelector(fromSel);
    const toEl = document.querySelector(toSel);
    if (!fromEl || !toEl) {
      return { ok: false, error: "No se encontraron los campos de fecha en esta pestaña." };
    }
    await typeSequentially(fromEl, es);
    await typeSequentially(toEl, es);
    return { ok: true, fechaEs: es };
  }

  function submitSearch() {
    const candidates = Array.from(
      document.querySelectorAll("button, input[type='submit'], input[type='button']")
    );
    for (const el of candidates) {
      if (!isVisible(el)) continue;
      const txt = (el.innerText || el.value || "").trim().toLowerCase();
      if (txt === "buscar" || el.id === "btnBuscar") {
        el.click();
        return { ok: true };
      }
    }
    return { ok: false, error: "No se encontró el botón Buscar en CENDOJ." };
  }

  function hasSearchForm() {
    const fromSel = "input[name*='FECHADESDE'], #FECHADESDE, input[id*='fechaDesde']";
    const toSel = "input[name*='FECHAHASTA'], #FECHAHASTA, input[id*='fechaHasta']";
    return Boolean(document.querySelector(fromSel) && document.querySelector(toSel));
  }

  function scanPdfLinks() {
    const blocked = detectVisibleCheck();
    if (blocked) {
      return { ok: false, blocked: true, error: blocked };
    }
    const directPdfLinks = Array.from(
      document.querySelectorAll(
        "a[href*='.pdf' i], a[title*='PDF' i], a[aria-label*='PDF' i], a[href*='descarg' i], a[href*='download' i]"
      )
    );
    const links =
      directPdfLinks.length > 0
        ? directPdfLinks
        : Array.from(document.querySelectorAll("a[href*='sentencia' i]"));
    const seen = new Set();
    const items = [];
    for (const a of links) {
      const href = a.href || "";
      if (!href || seen.has(href)) continue;
      if (href.startsWith("javascript:") || href.endsWith("#")) continue;
      seen.add(href);
      const container = a.closest("tr, li, article, .resultado, .item, div") || a.parentElement;
      const text = (container ? container.innerText : a.innerText) || "";
      const ecliMatch = rxECLI.exec(text);
      const rojMatch = rxROJ.exec(text);
      const key = href;
      const base = ecliMatch
        ? ecliMatch[1]
        : rojMatch
          ? rojMatch[1].replace(/\s+/g, "_")
          : `cendoj_${items.length + 1}`;
      items.push({
        key,
        url: href,
        ecli: ecliMatch ? ecliMatch[1].toUpperCase() : "",
        roj: rojMatch ? rojMatch[1].trim().toUpperCase() : "",
        filename: `${base.replace(/[^\w.-]+/g, "_")}.pdf`,
      });
    }
    return { ok: true, items };
  }

  function goNextPage() {
    const blocked = detectVisibleCheck();
    if (blocked) {
      return { ok: false, blocked: true, error: blocked };
    }
    const direct = document.querySelector("a[rel='next'], li.next a");
    if (direct && isVisible(direct)) {
      if (direct.disabled || direct.getAttribute("aria-disabled") === "true") {
        return { ok: true, moved: false };
      }
      direct.click();
      return { ok: true, moved: true };
    }
    const candidates = Array.from(document.querySelectorAll("a, button"));
    for (const el of candidates) {
      if (!isVisible(el)) continue;
      const txt = (el.innerText || "").trim().toLowerCase();
      if (txt === "siguiente") {
        if (el.disabled || el.getAttribute("aria-disabled") === "true") {
          return { ok: true, moved: false };
        }
        el.click();
        return { ok: true, moved: true };
      }
    }
    return { ok: true, moved: false };
  }

  window.__leyesserverCendoj = {
    detectVisibleCheck,
    acceptLegalNotice,
    hasSearchForm,
    fillDateInputs,
    submitSearch,
    scanPdfLinks,
    goNextPage,
  };
})();

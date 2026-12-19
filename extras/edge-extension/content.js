// Script inyectado bajo demanda en la pestaña activa del CENDOJ.
// Nunca resuelve ni evita CAPTCHAs: si detecta una verificación visible,
// lo informa para que tú la resuelvas manualmente en tu navegador.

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
        return `Verificación visible detectada (${sel}). Resuélvela manualmente en Edge antes de continuar.`;
      }
    }
    return null;
  }

  function isoToSpanish(iso) {
    const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec((iso || "").trim());
    if (!m) return iso;
    return `${m[3]}/${m[2]}/${m[1]}`;
  }

  function fillDateInputs(isoDate) {
    const es = isoToSpanish(isoDate);
    const fromSel = "input[name*='FECHADESDE'], #FECHADESDE, input[id*='fechaDesde']";
    const toSel = "input[name*='FECHAHASTA'], #FECHAHASTA, input[id*='fechaHasta']";
    const fromEl = document.querySelector(fromSel);
    const toEl = document.querySelector(toSel);
    if (!fromEl || !toEl) {
      return { ok: false, error: "No se encontraron los campos de fecha en esta pestaña." };
    }
    for (const el of [fromEl, toEl]) {
      el.focus();
      el.value = es;
      el.dispatchEvent(new Event("input", { bubbles: true }));
      el.dispatchEvent(new Event("change", { bubbles: true }));
    }
    return { ok: true, fechaEs: es };
  }

  function scanPdfLinks() {
    const blocked = detectVisibleCheck();
    if (blocked) {
      return { ok: false, blocked: true, error: blocked };
    }
    const links = Array.from(
      document.querySelectorAll("a[href*='.pdf'], a[href*='sentencia'], a[title*='PDF' i]")
    );
    const seen = new Set();
    const items = [];
    for (const a of links) {
      const href = a.href || "";
      if (!href || seen.has(href)) continue;
      seen.add(href);
      const container = a.closest("tr, li, article, .resultado, .item, div") || a.parentElement;
      const text = (container ? container.innerText : a.innerText) || "";
      const ecliMatch = rxECLI.exec(text);
      const rojMatch = rxROJ.exec(text);
      const key = href;
      const base = (ecliMatch ? ecliMatch[1] : (rojMatch ? rojMatch[1].replace(/\s+/g, "_") : `cendoj_${items.length + 1}`));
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

  window.__leyesserverCendoj = { fillDateInputs, scanPdfLinks };
})();

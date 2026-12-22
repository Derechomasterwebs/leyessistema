(() => {
  "use strict";

  const PROFILE_KEY = "lex_user_profile_v2";
  const TOUR_KEY = "lex_tour_seen_v1";
  const HALF_LIFE_DAYS = 21;

  const RAMAS_KEYWORDS = {
    penal: ["penal", "delito", "enjuiciamiento criminal", "penitenciari"],
    civil: ["civil", "arrendamiento", "propiedad horizontal", "hipotecari", "familia"],
    mercantil: ["mercantil", "comercio", "sociedades", "concursal", "competencia", "seguro"],
    laboral: ["trabajo", "trabajador", "laboral", "seguridad social", "empleo", "sindical"],
    administrativo: ["administrativ", "sector publico", "contratos", "expropiacion", "subvencion"],
    tributario: ["tributari", "fiscal", "impuesto", "irpf", "iva", "sociedades", "hacienda"],
    constitucional: ["constitucion", "electoral", "tribunal constitucional", "derechos fundamentales"],
    procesal: ["enjuiciamiento", "jurisdiccion", "poder judicial", "tasas judiciales"],
    datos: ["proteccion de datos", "digital", "telecomunicaciones", "ciberseguridad"],
    consumo: ["consumidor", "usuario", "publicidad", "viajes combinados"],
    urbanismo: ["suelo", "urbanis", "vivienda", "edificacion", "costas"],
    ambiental: ["ambiental", "residuos", "clima", "agua", "montes", "biodiversidad"],
  };

  function loadProfile() {
    try {
      const raw = JSON.parse(localStorage.getItem(PROFILE_KEY) || "null");
      if (raw && raw.version === 2) return raw;
    } catch {}
    return { version: 2, updatedAt: Date.now(), laws: {}, relatedLaws: {}, topics: {}, ambitos: {} };
  }

  let profileSyncTimer = null;
  let profileHydratedFromServer = false;

  function pushProfileToServer(p) {
    if (profileSyncTimer) clearTimeout(profileSyncTimer);
    profileSyncTimer = setTimeout(() => {
      fetch("/api/v1/user/profile", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin",
        body: JSON.stringify(p),
      }).catch(() => {});
    }, 2000);
  }

  function hydrateProfileFromServer() {
    if (profileHydratedFromServer) return;
    profileHydratedFromServer = true;
    fetch("/api/v1/user/profile", { credentials: "same-origin" })
      .then((r) => (r.ok ? r.json() : null))
      .then((data) => {
        if (!data || !data.profile || typeof data.profile !== "object") return;
        const remote = data.profile;
        const local = loadProfile();
        if ((remote.updatedAt || 0) >= (local.updatedAt || 0)) {
          localStorage.setItem(PROFILE_KEY, JSON.stringify(remote));
          hydratePersonalizedHome();
        } else if (Object.keys(local.laws || {}).length > 0) {
          pushProfileToServer(local);
        }
      })
      .catch(() => {});
  }

  function saveProfile(p, skipSync = false) {
    p.updatedAt = Date.now();
    localStorage.setItem(PROFILE_KEY, JSON.stringify(p));
    if (!skipSync) pushProfileToServer(p);
  }

  hydrateProfileFromServer();

  function decayFactor(lastTs) {
    const days = Math.max(0, (Date.now() - (lastTs || Date.now())) / 86400000);
    return Math.pow(0.5, days / HALF_LIFE_DAYS);
  }

  function detectRamas(titulo) {
    const t = String(titulo || "").normalize("NFD").replace(/[\u0300-\u036f]/g, "").toLowerCase();
    const hits = [];
    for (const [rama, kws] of Object.entries(RAMAS_KEYWORDS)) {
      if (kws.some((kw) => t.includes(kw))) hits.push(rama);
    }
    return hits;
  }

  function recordInteraction(idBoe, meta, weight = 1.0) {
    if (!idBoe) return;
    const p = loadProfile();
    const prev = p.laws[idBoe] || { score: 0, lastTs: Date.now(), hits: 0 };
    const decayed = prev.score * decayFactor(prev.lastTs);
    p.laws[idBoe] = {
      score: Math.min(200, decayed + weight),
      lastTs: Date.now(),
      hits: (prev.hits || 0) + 1,
    };
    const entries = Object.entries(p.laws);
    if (entries.length > 120) {
      entries.sort((a, b) => b[1].score - a[1].score);
      p.laws = Object.fromEntries(entries.slice(0, 120));
    }
    if (meta && meta.ambito) {
      const amb = String(meta.ambito).toLowerCase();
      p.ambitos[amb] = (p.ambitos[amb] || 0) + weight * 0.5;
    }
    if (meta && meta.titulo) {
      for (const rama of detectRamas(meta.titulo)) {
        p.topics[rama] = (p.topics[rama] || 0) + weight * 0.4;
      }
    }
    saveProfile(p);

    // Server-backed related laws expansion (replaces client search shards)
    fetch(`/api/v1/normas/${encodeURIComponent(idBoe)}/relacionadas`)
      .then((r) => (r.ok ? r.json() : null))
      .then((data) => {
        if (!data || !Array.isArray(data.relacionadas) || !data.relacionadas.length) return;
        const prof = loadProfile();
        prof.relatedLaws = prof.relatedLaws || {};
        data.relacionadas.slice(0, 6).forEach((rel, idx) => {
          const id = rel.idBoe;
          if (!id || id === idBoe) return;
          const prevR = prof.relatedLaws[id] || { score: 0, lastTs: Date.now() };
          const d = prevR.score * decayFactor(prevR.lastTs);
          prof.relatedLaws[id] = { score: Math.min(80, d + Math.max(0.2, 0.8 - idx * 0.1)), lastTs: Date.now() };
        });
        saveProfile(prof);
      })
      .catch(() => {});
  }

  async function hydratePersonalizedHome() {
    const grid = document.getElementById("destacadas-grid");
    const heading = document.getElementById("destacadas-heading");
    if (!grid || !heading) return;

    const p = loadProfile();
    const combined = new Map();
    for (const [id, v] of Object.entries(p.laws || {})) {
      const sc = (v.score || 0) * decayFactor(v.lastTs) * 3.0;
      if (sc > 0.3) combined.set(id, (combined.get(id) || 0) + sc);
    }
    for (const [id, v] of Object.entries(p.relatedLaws || {})) {
      const sc = Math.min(7.5, (v.score || 0) * decayFactor(v.lastTs) * 2.2);
      if (sc > 0.3) combined.set(id, (combined.get(id) || 0) + sc);
    }
    if (combined.size < 2) return;

    const topIds = [...combined.entries()].sort((a, b) => b[1] - a[1]).slice(0, 8).map((x) => x[0]);
    try {
      const fecha = encodeURIComponent(sessionStorage.getItem("lex_case_date") || "");
      const resp = await fetch(`/api/v1/normas/cards?ids=${encodeURIComponent(topIds.join(","))}&fecha=${fecha}`);
      if (!resp.ok) return;
      const data = await resp.json();
      const cards = data.cards || [];
      if (cards.length < 2) return;

      heading.textContent = "★ Relevantes para tu práctica y estudio";
      grid.innerHTML = cards.map((n) => `
        <a href="/l/${encodeURIComponent(n.IDBOE)}/title1" class="law-card">
          <div>
            <div class="norma-meta-tags">
              <span class="tag">${n.IDBOE}</span>
              ${n.Ambito ? `<span class="tag">${n.Ambito}</span>` : ""}
              ${n.Rango ? `<span class="tag">${n.Rango}</span>` : ""}
              <span class="tag ${n.EstadoClase}">${n.EstadoTexto}</span>
            </div>
            <h3>${n.Titulo}</h3>
          </div>
          <div style="font-size:0.8rem;color:var(--text-muted);">${n.TotalArticulos} arts. · Pub: ${n.FechaPubHuman} · Act: ${n.FechaActHuman}</div>
        </a>
      `).join("");
    } catch {}
  }

  function exportProfile() {
    const payload = {
      app: "bcloud-legislacion",
      exportedAt: new Date().toISOString(),
      profile: loadProfile(),
      theme: localStorage.getItem("lex_theme") || "",
      favorites: JSON.parse(localStorage.getItem("lex_favorite_laws_v1") || "{}"),
      searchHistory: JSON.parse(localStorage.getItem("lex_search_history_v1") || "[]"),
    };
    const blob = new Blob([JSON.stringify(payload, null, 2)], { type: "application/json" });
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = `perfil-juridico-${new Date().toISOString().slice(0, 10)}.json`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1500);
  }

  function importProfile(file) {
    const reader = new FileReader();
    reader.onload = () => {
      try {
        const data = JSON.parse(String(reader.result || ""));
        if (!data || data.app !== "bcloud-legislacion") {
          alert("El archivo no es una copia válida del perfil jurídico.");
          return;
        }
        if (data.profile) {
          localStorage.setItem(PROFILE_KEY, JSON.stringify(data.profile));
          fetch("/api/v1/user/profile", {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            credentials: "same-origin",
            body: JSON.stringify(data.profile),
          }).catch(() => {}).finally(() => window.location.reload());
          if (data.theme) localStorage.setItem("lex_theme", data.theme);
          if (data.favorites) localStorage.setItem("lex_favorite_laws_v1", JSON.stringify(data.favorites));
          if (Array.isArray(data.searchHistory)) {
            localStorage.setItem("lex_search_history_v1", JSON.stringify(data.searchHistory.slice(0, 15)));
          }
          return;
        }
        if (data.theme) localStorage.setItem("lex_theme", data.theme);
        if (data.favorites) localStorage.setItem("lex_favorite_laws_v1", JSON.stringify(data.favorites));
        if (Array.isArray(data.searchHistory)) {
          localStorage.setItem("lex_search_history_v1", JSON.stringify(data.searchHistory.slice(0, 15)));
        }
        window.location.reload();
      } catch {
        alert("No se pudo leer el archivo JSON.");
      }
    };
    reader.readAsText(file);
  }

  function startTour() {
    const existing = document.getElementById("lex-tour-modal");
    if (existing) existing.remove();
    const isApp = Boolean(window.LEX_PWA && window.LEX_PWA.isStandalone);
    const steps = [
      { title: "Buscador instantáneo", body: "Escribe siglas (cc, lpac, lgt), número/año (39/2015) o términos con o sin tildes. Pulsa '/' para enfocarlo." },
      { title: "Pestañas, marcadores y Leia a la derecha", body: "Trabaja con varias leyes a la vez desde la barra de pestañas, guarda marcadores internos (sin afectar tus favoritas offline) y abre a Leia, tu asistente jurídica, integrada en esa misma barra." },
      { title: "PDF editorial en cola y Telegram", body: "Al descargar un PDF verás su progreso (%) en tiempo real. Con cuenta Telegram puedes cerrarla y recibir el PDF o avisos de reformas directamente en tu chat." },
      { title: "Máquina del Tiempo y privacidad", body: "Elige una fecha del caso arriba para ver la redacción histórica vigente. " + (isApp ? "Puedes guardar leyes offline para leer sin conexión." : "Puedes sincronizar tus pestañas con Telegram o borrar todos tus datos con confirmación PIN desde Privacidad.") },
    ];
    let idx = 0;

    const modal = document.createElement("div");
    modal.id = "lex-tour-modal";
    Object.assign(modal.style, {
      position: "fixed", bottom: "20px", right: "20px", zIndex: "10000",
      maxWidth: "360px", padding: "16px 18px", borderRadius: "12px",
      background: "var(--surface, #fff)", color: "var(--text, #0f172a)",
      border: "1px solid var(--border, #cbd5e1)", boxShadow: "0 12px 30px rgba(0,0,0,0.22)",
    });

    const render = () => {
      const s = steps[idx];
      modal.innerHTML = `
        <div style="font-size:0.74rem;color:var(--text-muted);margin-bottom:4px;">Paso ${idx + 1} de ${steps.length}</div>
        <div style="font-weight:700;font-size:0.98rem;margin-bottom:6px;">${s.title}</div>
        <p style="font-size:0.86rem;margin:0 0 12px;line-height:1.45;">${s.body}</p>
        <div style="display:flex;justify-content:space-between;gap:8px;">
          <button type="button" id="tour-close" class="art-btn">Cerrar</button>
          <div style="display:flex;gap:6px;">
            ${idx > 0 ? `<button type="button" id="tour-prev" class="art-btn">← Anterior</button>` : ""}
            <button type="button" id="tour-next" class="nav-pill active">${idx < steps.length - 1 ? "Siguiente →" : "Finalizar"}</button>
          </div>
        </div>
      `;
      modal.querySelector("#tour-close").onclick = () => { localStorage.setItem(TOUR_KEY, "1"); modal.remove(); };
      const prev = modal.querySelector("#tour-prev");
      if (prev) prev.onclick = () => { idx--; render(); };
      modal.querySelector("#tour-next").onclick = () => {
        if (idx < steps.length - 1) { idx++; render(); }
        else { localStorage.setItem(TOUR_KEY, "1"); modal.remove(); }
      };
    };
    document.body.appendChild(modal);
    render();
  }

  function mountFooterControls() {
    const btnExp = document.getElementById("btn-export-profile");
    const btnImp = document.getElementById("btn-import-profile");
    const fileImp = document.getElementById("input-import-profile");
    const btnTour = document.getElementById("btn-mini-tour");
    if (btnExp) btnExp.onclick = exportProfile;
    if (btnImp && fileImp) {
      btnImp.onclick = () => fileImp.click();
      fileImp.onchange = () => {
        if (fileImp.files && fileImp.files[0]) importProfile(fileImp.files[0]);
      };
    }
    if (btnTour) btnTour.onclick = startTour;
    hydratePersonalizedHome();
  }

  window.LEX_PERSONALIZER = { recordInteraction, exportProfile, startTour, reinit: mountFooterControls };
  document.addEventListener("DOMContentLoaded", mountFooterControls);
})();

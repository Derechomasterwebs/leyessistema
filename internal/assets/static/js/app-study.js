/* ==========================================================================
   LEX Study Tools:
   1. Optional word-level diff comparator inside articles with history.
   2. 4-color text highlighting inside .articulo-body (safe TreeWalker).
   3. Private per-article notes (localStorage + Telegram sync).
   ========================================================================== */
(() => {
  "use strict";

  if (window.location.pathname.startsWith("/admin")) return;

  const NOTES_KEY = "lex_notes_v1";
  const HLS_KEY = "lex_highlights_v1";
  const MAX_DIFF_WORDS = 900;

  let notesMap = {};      // "IDBOE|artSlug" -> { idBoe, artSlug, body, updatedAt }
  let highlights = [];    // [{ id, idBoe, artSlug, quote, color, createdAt }]
  let loggedIn = false;
  let currentBoe = "";

  function esc(s) {
    return String(s || "").replace(/[&<>"']/g, (c) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
    }[c]));
  }

  function genId() {
    if (window.crypto && crypto.randomUUID) return crypto.randomUUID().slice(0, 12);
    return Math.random().toString(36).slice(2, 10) + Date.now().toString(36).slice(-4);
  }

  function loadLocal() {
    try {
      const n = JSON.parse(localStorage.getItem(NOTES_KEY) || "{}");
      if (n && typeof n === "object") notesMap = n;
    } catch {}
    try {
      const h = JSON.parse(localStorage.getItem(HLS_KEY) || "[]");
      if (Array.isArray(h)) highlights = h;
    } catch {}
  }

  function saveLocalNotes() {
    try { localStorage.setItem(NOTES_KEY, JSON.stringify(notesMap)); } catch {}
  }

  function saveLocalHLs() {
    try { localStorage.setItem(HLS_KEY, JSON.stringify(highlights.slice(0, 1000))); } catch {}
  }

  function detectBoe() {
    const marker = document.getElementById("norma-meta-marker");
    if (marker && marker.dataset.idBoe) return marker.dataset.idBoe.toUpperCase();
    const m = window.location.pathname.match(/^\/l\/(BOE-[A-Z]-\d{4}-\d+)/i);
    return m ? m[1].toUpperCase() : "";
  }

  async function syncFromServer() {
    if (!currentBoe) return;
    try {
      const me = await fetch("/api/v1/ai/me", { credentials: "same-origin" });
      if (!me.ok) return;
      const md = await me.json();
      loggedIn = !!(md && md.user && md.status !== "guest");
      if (!loggedIn) return;

      const r = await fetch(`/api/v1/user/annotations?idBoe=${encodeURIComponent(currentBoe)}`, {
        credentials: "same-origin",
      });
      if (!r.ok) return;
      const data = await r.json();
      if (Array.isArray(data.notes)) {
        for (const n of data.notes) {
          notesMap[`${n.idBoe}|${n.artSlug}`] = n;
        }
        saveLocalNotes();
      }
      if (Array.isArray(data.highlights)) {
        const others = highlights.filter((h) => h.idBoe !== currentBoe);
        const serverIds = new Set(data.highlights.map((h) => h.id));
        const localOnly = highlights.filter((h) => h.idBoe === currentBoe && !serverIds.has(h.id));
        highlights = [...others, ...data.highlights, ...localOnly];
        saveLocalHLs();
        for (const lh of localOnly) {
          fetch("/api/v1/user/annotations/highlights", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            credentials: "same-origin",
            body: JSON.stringify(lh),
          }).catch(() => {});
        }
      }
      refreshNoteBadges();
      applyAllHighlights();
    } catch {}
  }

  /* ---------- 1. Word-level Diff Comparator ---------- */
  function tokenizeWords(text) {
    return String(text || "").trim().split(/\s+/).filter(Boolean).slice(0, MAX_DIFF_WORDS);
  }

  function diffWords(oldText, newText) {
    const a = tokenizeWords(oldText);
    const b = tokenizeWords(newText);
    const m = a.length;
    const n = b.length;
    // Fast trim of common prefix/suffix
    let start = 0;
    while (start < m && start < n && a[start] === b[start]) start++;
    let endA = m - 1;
    let endB = n - 1;
    while (endA >= start && endB >= start && a[endA] === b[endB]) {
      endA--;
      endB--;
    }
    const midA = a.slice(start, endA + 1);
    const midB = b.slice(start, endB + 1);
    const ma = midA.length;
    const mb = midB.length;

    const ops = []; // { type: 'eq' | 'ins' | 'del', words: [] }
    const pushOp = (type, word) => {
      const last = ops[ops.length - 1];
      if (last && last.type === type) last.words.push(word);
      else ops.push({ type, words: [word] });
    };

    for (let i = 0; i < start; i++) pushOp("eq", a[i]);

    if (ma * mb > 180000) {
      for (let i = 0; i < ma; i++) pushOp("del", midA[i]);
      for (let j = 0; j < mb; j++) pushOp("ins", midB[j]);
    } else {
      const dp = Array.from({ length: ma + 1 }, () => new Uint16Array(mb + 1));
      for (let i = ma - 1; i >= 0; i--) {
        for (let j = mb - 1; j >= 0; j--) {
          if (midA[i] === midB[j]) dp[i][j] = dp[i + 1][j + 1] + 1;
          else dp[i][j] = dp[i + 1][j] >= dp[i][j + 1] ? dp[i + 1][j] : dp[i][j + 1];
        }
      }
      let i = 0;
      let j = 0;
      while (i < ma && j < mb) {
        if (midA[i] === midB[j]) {
          pushOp("eq", midA[i]);
          i++;
          j++;
        } else if (dp[i + 1][j] >= dp[i][j + 1]) {
          pushOp("del", midA[i]);
          i++;
        } else {
          pushOp("ins", midB[j]);
          j++;
        }
      }
      while (i < ma) { pushOp("del", midA[i]); i++; }
      while (j < mb) { pushOp("ins", midB[j]); j++; }
    }

    for (let k = endA + 1; k < m; k++) pushOp("eq", a[k]);

    return ops.map((op) => {
      const txt = esc(op.words.join(" "));
      if (op.type === "ins") return `<ins class="lex-diff-ins">${txt}</ins>`;
      if (op.type === "del") return `<del class="lex-diff-del">${txt}</del>`;
      return txt;
    }).join(" ");
  }

  function parseHistoryVersions(detEl) {
    const content = detEl.querySelector(".historial-content");
    if (!content) return [];
    const versions = [];
    let cur = null;
    for (const child of content.children) {
      if (child.tagName === "H4") {
        if (cur) versions.push(cur);
        cur = { label: (child.textContent || "Versión anterior").trim(), text: "" };
      } else if (child.tagName === "HR") {
        if (cur) { versions.push(cur); cur = null; }
      } else if (cur) {
        cur.text += " " + (child.textContent || "").trim();
      }
    }
    if (cur) versions.push(cur);
    return versions.filter((v) => v.text.trim().length > 0);
  }

  function toggleDiff(btn) {
    const det = btn.closest(".historial-details");
    const card = btn.closest(".articulo-card");
    if (!det || !card) return;
    const existing = det.querySelector(".lex-diff-box");
    if (existing) {
      existing.remove();
      btn.textContent = "⇄ Comparar cambios";
      return;
    }
    const versions = parseHistoryVersions(det);
    if (!versions.length) return;
    const curBody = card.querySelector(".articulo-body");
    const curText = curBody ? (curBody.innerText || curBody.textContent || "").trim() : "";

    const box = document.createElement("div");
    box.className = "lex-diff-box";
    const opts = versions.map((v, i) => `<option value="${i}">${esc(v.label.slice(0, 70))}</option>`).join("");
    box.innerHTML = `
      <div class="lex-diff-toolbar">
        <span>Comparar redacción actual con: <select class="lex-diff-sel">${opts}</select></span>
        <span style="display:flex;gap:8px;align-items:center;">
          <span class="lex-diff-ins">+ añadido</span>
          <span class="lex-diff-del">− quitado</span>
        </span>
      </div>
      <div class="lex-diff-output"></div>
    `;
    const sel = box.querySelector(".lex-diff-sel");
    const out = box.querySelector(".lex-diff-output");
    const render = () => {
      const v = versions[Number(sel.value) || 0];
      out.innerHTML = diffWords(v.text, curText);
    };
    sel.onchange = render;
    render();
    det.insertBefore(box, det.querySelector(".historial-content"));
    btn.textContent = "✕ Ocultar comparador";
  }

  /* ---------- 2. Private Per-Article Notes ---------- */
  function refreshNoteBadges() {
    document.querySelectorAll(".btn-art-note").forEach((btn) => {
      const key = `${(btn.dataset.idBoe || "").toUpperCase()}|${btn.dataset.art || ""}`;
      const has = !!(notesMap[key] && notesMap[key].body && notesMap[key].body.trim());
      btn.classList.toggle("has-note", has);
      btn.textContent = has ? "✎ Nota ●" : "✎ Nota";
    });
  }

  function toggleNoteBox(btn) {
    const card = btn.closest(".articulo-card");
    if (!card) return;
    const existing = card.querySelector(".lex-note-box");
    if (existing) {
      existing.remove();
      return;
    }
    const idBoe = (btn.dataset.idBoe || "").toUpperCase();
    const artSlug = btn.dataset.art || "";
    const key = `${idBoe}|${artSlug}`;
    const prev = (notesMap[key] && notesMap[key].body) || "";

    const box = document.createElement("div");
    box.className = "lex-note-box";
    box.innerHTML = `
      <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:6px;font-size:0.78rem;font-weight:700;">
        <span>✎ Nota privada (${loggedIn ? "sincronizada" : "local"})</span>
        <button type="button" class="lex-tab-close lex-note-close" aria-label="Cerrar">×</button>
      </div>
      <textarea maxlength="4000" placeholder="Escribe aquí tus apuntes, jurisprudencia propia o recordatorios para este artículo...">${esc(prev)}</textarea>
      <div style="display:flex;justify-content:space-between;align-items:center;gap:8px;margin-top:7px;">
        <span class="lex-note-status" style="font-size:0.72rem;color:var(--text-muted);"></span>
        <span style="display:flex;gap:6px;">
          <button type="button" class="art-btn lex-note-del">Borrar</button>
          <button type="button" class="nav-pill active lex-note-save">Guardar nota</button>
        </span>
      </div>
    `;
    const head = card.querySelector(".articulo-head");
    if (head) head.insertAdjacentElement("afterend", box);
    else card.prepend(box);

    const ta = box.querySelector("textarea");
    const st = box.querySelector(".lex-note-status");
    box.querySelector(".lex-note-close").onclick = () => box.remove();

    const saveVal = async (val) => {
      const clean = String(val || "").trim();
      if (clean) {
        notesMap[key] = { idBoe, artSlug, body: clean, updatedAt: new Date().toISOString() };
      } else {
        delete notesMap[key];
      }
      saveLocalNotes();
      refreshNoteBadges();
      if (loggedIn) {
        try {
          const r = await fetch("/api/v1/user/annotations/note", {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            credentials: "same-origin",
            body: JSON.stringify({ idBoe, artSlug, body: clean }),
          });
          st.textContent = r.ok ? "Guardada y sincronizada ✓" : "Guardada en local";
        } catch {
          st.textContent = "Guardada en local";
        }
      } else {
        st.textContent = "Guardada en este navegador ✓";
      }
    };

    box.querySelector(".lex-note-save").onclick = () => saveVal(ta.value);
    box.querySelector(".lex-note-del").onclick = () => {
      ta.value = "";
      saveVal("");
      box.remove();
    };
    ta.focus();
  }

  /* ---------- 3. Safe Text Highlighting (4 colors) ---------- */
  const hlBar = document.createElement("div");
  hlBar.id = "lex-hl-toolbar";
  hlBar.hidden = true;
  hlBar.innerHTML = `
    <button type="button" class="lex-hl-swatch" data-hl-color="yellow" title="Subrayar amarillo" style="background:#facc15;"></button>
    <button type="button" class="lex-hl-swatch" data-hl-color="green" title="Subrayar verde" style="background:#4ade80;"></button>
    <button type="button" class="lex-hl-swatch" data-hl-color="blue" title="Subrayar azul" style="background:#60a5fa;"></button>
    <button type="button" class="lex-hl-swatch" data-hl-color="pink" title="Subrayar rosa" style="background:#f472b6;"></button>
  `;
  let pendingSelection = null;

  function applyHighlightToBody(bodyEl, hl) {
    const q = String(hl.quote || "").trim();
    if (q.length < 3) return;
    if (bodyEl.querySelector(`mark.lex-hl[data-hl-id="${hl.id}"]`)) return;
    const walker = document.createTreeWalker(bodyEl, NodeFilter.SHOW_TEXT, {
      acceptNode(node) {
        if (!node.parentElement) return NodeFilter.FILTER_REJECT;
        if (node.parentElement.closest("mark.lex-hl, script, style")) return NodeFilter.FILTER_REJECT;
        return node.nodeValue.includes(q) ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_SKIP;
      },
    });
    const node = walker.nextNode();
    if (!node) return;
    const idx = node.nodeValue.indexOf(q);
    if (idx === -1) return;
    const range = document.createRange();
    range.setStart(node, idx);
    range.setEnd(node, idx + q.length);
    const mark = document.createElement("mark");
    mark.className = `lex-hl lex-hl-${hl.color || "yellow"}`;
    mark.dataset.hlId = hl.id;
    mark.title = "Clic para quitar subrayado";
    try {
      range.surroundContents(mark);
    } catch {}
  }

  function applyAllHighlights() {
    if (!currentBoe) return;
    const forBoe = highlights.filter((h) => h.idBoe === currentBoe);
    if (!forBoe.length) return;
    for (const h of forBoe) {
      const card = document.getElementById(h.artSlug);
      if (!card) continue;
      const bodyEl = card.querySelector(".articulo-body");
      if (bodyEl) applyHighlightToBody(bodyEl, h);
    }
  }

  function removeHighlight(id) {
    highlights = highlights.filter((h) => h.id !== id);
    saveLocalHLs();
    document.querySelectorAll(`mark.lex-hl[data-hl-id="${id}"]`).forEach((m) => {
      const parent = m.parentNode;
      if (!parent) return;
      while (m.firstChild) parent.insertBefore(m.firstChild, m);
      parent.removeChild(m);
      parent.normalize();
    });
    if (loggedIn) {
      fetch(`/api/v1/user/annotations/highlights/${encodeURIComponent(id)}`, {
        method: "DELETE",
        credentials: "same-origin",
      }).catch(() => {});
    }
  }

  function bindGlobalOnce() {
    if (window.__lexStudyBound) return;
    window.__lexStudyBound = true;
    document.body.appendChild(hlBar);

    document.addEventListener("click", (e) => {
      const diffBtn = e.target.closest(".btn-diff-historial");
      if (diffBtn) { toggleDiff(diffBtn); return; }
      const noteBtn = e.target.closest(".btn-art-note");
      if (noteBtn) { toggleNoteBox(noteBtn); return; }
      const hlMark = e.target.closest("mark.lex-hl[data-hl-id]");
      if (hlMark && !window.getSelection().toString().trim()) {
        if (confirm("¿Quitar este subrayado?")) removeHighlight(hlMark.dataset.hlId);
        return;
      }
      if (!hlBar.hidden && !hlBar.contains(e.target)) {
        hlBar.hidden = true;
      }
    });

    document.addEventListener("mouseup", () => {
      setTimeout(() => {
        const sel = window.getSelection();
        const txt = (sel ? sel.toString() : "").trim();
        if (txt.length < 3 || txt.length > 500 || !sel.rangeCount) {
          hlBar.hidden = true;
          pendingSelection = null;
          return;
        }
        const range = sel.getRangeAt(0);
        const container = range.commonAncestorContainer.nodeType === 1
          ? range.commonAncestorContainer
          : range.commonAncestorContainer.parentElement;
        const bodyEl = container ? container.closest(".articulo-body") : null;
        const card = bodyEl ? bodyEl.closest(".articulo-card") : null;
        if (!bodyEl || !card || !card.id || !currentBoe) {
          hlBar.hidden = true;
          pendingSelection = null;
          return;
        }
        pendingSelection = { idBoe: currentBoe, artSlug: card.id, quote: txt, bodyEl };
        const rect = range.getBoundingClientRect();
        hlBar.style.left = Math.max(10, Math.min(window.innerWidth - 150, rect.left + rect.width / 2 - 58)) + "px";
        hlBar.style.top = Math.max(10, rect.top - 42) + "px";
        hlBar.hidden = false;
      }, 15);
    });

    hlBar.querySelectorAll("[data-hl-color]").forEach((btn) => {
      btn.onclick = () => {
        if (!pendingSelection) return;
        const hl = {
          id: genId(),
          idBoe: pendingSelection.idBoe,
          artSlug: pendingSelection.artSlug,
          quote: pendingSelection.quote,
          color: btn.dataset.hlColor,
          createdAt: new Date().toISOString(),
        };
        highlights.push(hl);
        saveLocalHLs();
        applyHighlightToBody(pendingSelection.bodyEl, hl);
        if (loggedIn) {
          fetch("/api/v1/user/annotations/highlights", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            credentials: "same-origin",
            body: JSON.stringify(hl),
          }).catch(() => {});
        }
        window.getSelection()?.removeAllRanges();
        hlBar.hidden = true;
        pendingSelection = null;
      };
    });
  }

  function initForCurrentPage() {
    loadLocal();
    currentBoe = detectBoe();
    bindGlobalOnce();
    refreshNoteBadges();
    applyAllHighlights();
    if (currentBoe) syncFromServer();
  }

  window.LEX_STUDY = { reinit: initForCurrentPage };
  document.addEventListener("DOMContentLoaded", initForCurrentPage);
})();

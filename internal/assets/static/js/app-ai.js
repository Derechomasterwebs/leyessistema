(() => {
  "use strict";

  // Skip on /admin pages to keep admin interface clean.
  if (window.location.pathname.startsWith("/admin")) return;

  const CHATS_KEY = "lex_ai_chats_v1";
  const MODE_KEY = "lex_ai_mode_v1";
  const BYOK_KEY = "lex_ai_byok_v1";
  const BYOK_SESSION_KEY = "lex_ai_byok_key_sess";
  const THIRTY_DAYS_MS = 30 * 24 * 60 * 60 * 1000;

  const PRESETS = {
    groq: { label: "Groq (Gratis)", baseUrl: "https://api.groq.com/openai/v1", model: "openai/gpt-oss-120b" },
    gemini: { label: "Google Gemini", baseUrl: "https://generativelanguage.googleapis.com/v1beta/openai", model: "gemini-2.5-flash" },
    openrouter: { label: "OpenRouter", baseUrl: "https://openrouter.ai/api/v1", model: "google/gemini-2.0-flash-exp:free" },
    openai: { label: "OpenAI", baseUrl: "https://api.openai.com/v1", model: "gpt-4o-mini" },
    deepseek: { label: "DeepSeek", baseUrl: "https://api.deepseek.com/v1", model: "deepseek-chat" },
    mistral: { label: "Mistral", baseUrl: "https://api.mistral.ai/v1", model: "mistral-small-latest" },
    ollama: { label: "Ollama (Local)", baseUrl: "http://localhost:11434/v1", model: "qwen2.5:7b" },
    custom: { label: "Otro (OpenAI API)", baseUrl: "", model: "" },
  };

  const DOCK_KEY = "lex_ai_docked_v1";

  let state = {
    open: false,
    expanded: false,
    docked: localStorage.getItem(DOCK_KEY) === "1",
    historyOpen: false,
    settingsOpen: false,
    editingIdx: -1,
    hasUserScrolled: false,
    sourceMode: localStorage.getItem(MODE_KEY) || "portal", // portal | byok
    aiMode: "fast", // fast | deep | redactor
    me: { botConfigured: false, botUsername: "", aiConfigured: false, status: "guest", user: null },
    chats: loadChats(),
    activeChatId: null,
    contextEnabled: true,
    pageContext: null,
    attachments: [],
    generating: false,
    abortCtrl: null,
    byokConfig: loadByokConfig(),
    byokUnlockedKey: sessionStorage.getItem(BYOK_SESSION_KEY) || "",
    markedReady: true,
    pdfReady: false,
  };

  const IDLE_NEW_CHAT_MS = 30 * 60 * 1000;

  function selectInitialChat() {
    if (state.chats.length === 0) {
      state.activeChatId = null;
      return;
    }
    const latest = state.chats[0];
    const lastTs = Number(latest.updatedAt || latest.createdAt || 0);
    const hasMessages = Array.isArray(latest.messages) && latest.messages.length > 0;
    if (hasMessages && lastTs > 0 && Date.now() - lastTs > IDLE_NEW_CHAT_MS) {
      const empty = state.chats.find((c) => !Array.isArray(c.messages) || c.messages.length === 0);
      state.activeChatId = empty ? empty.id : null;
      return;
    }
    state.activeChatId = latest.id;
  }

  selectInitialChat();

  /* ---------- Utilities ---------- */
  function esc(str) {
    return String(str || "").replace(/[&<>"']/g, (m) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
    }[m]));
  }

  function loadChats() {
    try {
      const raw = JSON.parse(localStorage.getItem(CHATS_KEY) || "[]");
      if (!Array.isArray(raw)) return [];
      const now = Date.now();
      const kept = raw.filter((c) => c && c.id && (!c.expiresAt || c.expiresAt > now));
      if (kept.length !== raw.length) {
        localStorage.setItem(CHATS_KEY, JSON.stringify(kept));
      }
      return kept;
    } catch {
      return [];
    }
  }

  function saveChats() {
    try {
      localStorage.setItem(CHATS_KEY, JSON.stringify(state.chats));
    } catch {
      // Storage quota safeguard: drop oldest chat if full.
      if (state.chats.length > 1) {
        state.chats.pop();
        try { localStorage.setItem(CHATS_KEY, JSON.stringify(state.chats)); } catch {}
      }
    }
  }

  let serverTimeOffsetMs = 0;
  function serverNow() {
    return Date.now() + serverTimeOffsetMs;
  }

  function daysLeft(chat) {
    const now = serverNow();
    const exp = chat.expiresAt || (now + THIRTY_DAYS_MS);
    return Math.max(0, Math.ceil((exp - now) / (24 * 60 * 60 * 1000)));
  }

  function getActiveChat(create = false) {
    let c = state.chats.find((x) => x.id === state.activeChatId);
    if (!c && create) {
      c = {
        id: "chat_" + Date.now(),
        title: "Nueva consulta",
        createdAt: Date.now(),
        updatedAt: Date.now(),
        expiresAt: Date.now() + THIRTY_DAYS_MS,
        summary: "",
        summarizedCount: 0,
        messages: [],
      };
      state.chats.unshift(c);
      state.activeChatId = c.id;
      saveChats();
    }
    return c;
  }

  function loadByokConfig() {
    try {
      const raw = JSON.parse(localStorage.getItem(BYOK_KEY) || "null");
      if (raw && raw.provider) return raw;
    } catch {}
    return {
      provider: "groq",
      baseUrl: PRESETS.groq.baseUrl,
      model: PRESETS.groq.model,
      encryptedKey: null, // { salt, iv, data } base64 AES-GCM
      storageMode: "encrypted", // encrypted | session
    };
  }

  function saveByokConfig() {
    localStorage.setItem(BYOK_KEY, JSON.stringify(state.byokConfig));
  }

  /* ---------- Web Crypto AES-GCM for BYOK API Key ---------- */
  function bufToB64(buf) {
    return btoa(String.fromCharCode(...new Uint8Array(buf)));
  }
  function b64ToBuf(b64) {
    const bin = atob(b64);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }
  async function deriveAesKey(passphrase, saltBytes) {
    const enc = new TextEncoder();
    const mat = await crypto.subtle.importKey("raw", enc.encode(passphrase), "PBKDF2", false, ["deriveKey"]);
    return crypto.subtle.deriveKey(
      { name: "PBKDF2", salt: saltBytes, iterations: 100000, hash: "SHA-256" },
      mat,
      { name: "AES-GCM", length: 256 },
      false,
      ["encrypt", "decrypt"]
    );
  }
  async function encryptSecret(plain, passphrase) {
    const salt = crypto.getRandomValues(new Uint8Array(16));
    const iv = crypto.getRandomValues(new Uint8Array(12));
    const key = await deriveAesKey(passphrase, salt);
    const cipher = await crypto.subtle.encrypt({ name: "AES-GCM", iv }, key, new TextEncoder().encode(plain));
    return { salt: bufToB64(salt), iv: bufToB64(iv), data: bufToB64(cipher) };
  }
  async function decryptSecret(encObj, passphrase) {
    const key = await deriveAesKey(passphrase, b64ToBuf(encObj.salt));
    const plain = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv: b64ToBuf(encObj.iv) },
      key,
      b64ToBuf(encObj.data)
    );
    return new TextDecoder().decode(plain);
  }

  /* ---------- Lazy External Libraries ---------- */
  function loadScriptOnce(src) {
    return new Promise((resolve, reject) => {
      if (document.querySelector(`script[src="${src}"]`)) return resolve();
      const s = document.createElement("script");
      s.src = src;
      s.async = true;
      s.onload = resolve;
      s.onerror = () => reject(new Error("No se pudo cargar " + src));
      document.head.appendChild(s);
    });
  }
  async function ensureMarked() {
    return true;
  }
  async function ensurePdfJs() {
    if (window.pdfjsLib) return window.pdfjsLib;
    await loadScriptOnce("https://cdn.jsdelivr.net/npm/pdfjs-dist@3.11.174/build/pdf.min.js");
    if (window.pdfjsLib) {
      window.pdfjsLib.GlobalWorkerOptions.workerSrc =
        "https://cdn.jsdelivr.net/npm/pdfjs-dist@3.11.174/build/pdf.worker.min.js";
      return window.pdfjsLib;
    }
    throw new Error("PDF.js no disponible");
  }

  const SAFE_TAGS = new Set([
    "P", "BR", "STRONG", "B", "EM", "I", "U", "S", "DEL", "CODE", "PRE",
    "BLOCKQUOTE", "UL", "OL", "LI", "H1", "H2", "H3", "H4", "H5", "H6",
    "TABLE", "THEAD", "TBODY", "TR", "TH", "TD", "HR", "A", "SPAN",
  ]);

  function safeHref(raw) {
    const u = String(raw || "").trim();
    if (u.startsWith("/") && !u.startsWith("//")) return u;
    if (/^https?:\/\//i.test(u)) return u;
    return "";
  }

  function sanitizeHtml(dirtyHtml) {
    const doc = new DOMParser().parseFromString(String(dirtyHtml || ""), "text/html");
    const walk = (node) => {
      const children = Array.from(node.childNodes);
      for (const child of children) {
        if (child.nodeType === Node.TEXT_NODE) continue;
        if (child.nodeType !== Node.ELEMENT_NODE) {
          node.removeChild(child);
          continue;
        }
        if (!SAFE_TAGS.has(child.tagName)) {
          if (/^(SCRIPT|STYLE|IFRAME|OBJECT|EMBED|SVG|MATH|FORM|INPUT|BUTTON|TEXTAREA|LINK|META)$/i.test(child.tagName)) {
            node.removeChild(child);
          } else {
            walk(child);
            while (child.firstChild) node.insertBefore(child.firstChild, child);
            node.removeChild(child);
          }
          continue;
        }
        const attrs = Array.from(child.attributes);
        for (const attr of attrs) {
          if (child.tagName === "A" && attr.name.toLowerCase() === "href") {
            const clean = safeHref(attr.value);
            if (clean) {
              child.setAttribute("href", clean);
              if (/^https?:\/\//i.test(clean)) {
                child.setAttribute("target", "_blank");
                child.setAttribute("rel", "noopener noreferrer");
              }
            } else {
              child.removeAttribute("href");
            }
          } else {
            child.removeAttribute(attr.name);
          }
        }
        walk(child);
      }
    };
    walk(doc.body);
    return doc.body.innerHTML;
  }

  function renderInlineMd(rawEscaped) {
    let s = rawEscaped;
    // Inline code protected by tokens
    const codeTokens = [];
    s = s.replace(/`([^`\n]+)`/g, (_, code) => {
      codeTokens.push(`<code>${code}</code>`);
      return `\u0000C${codeTokens.length - 1}\u0000`;
    });
    // Links [label](url)
    s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_, label, url) => {
      const clean = safeHref(url.replace(/&amp;/g, "&"));
      if (!clean) return label;
      const extra = /^https?:\/\//i.test(clean) ? ` target="_blank" rel="noopener noreferrer"` : "";
      return `<a href="${esc(clean)}"${extra}>${label}</a>`;
    });
    // Bold, italic, strikethrough
    s = s.replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>");
    s = s.replace(/__([^_\n]+)__/g, "<strong>$1</strong>");
    s = s.replace(/(^|[^\*])\*([^*\n]+)\*(?!\*)/g, "$1<em>$2</em>");
    s = s.replace(/~~([^~\n]+)~~/g, "<del>$1</del>");
    // Restore inline code
    s = s.replace(/\u0000C(\d+)\u0000/g, (_, i) => codeTokens[Number(i)] || "");
    return s;
  }

  function renderMarkdown(md) {
    const src = String(md || "").replace(/\r\n/g, "\n").replace(/\r/g, "\n");
    if (!src.trim()) return "";

    // Extract fenced code blocks first so their contents stay untouched.
    const fences = [];
    const withFences = src.replace(/```[^\n]*\n([\s\S]*?)```/g, (_, code) => {
      fences.push(`<pre><code>${esc(code.replace(/\n$/, ""))}</code></pre>`);
      return `\n\u0000F${fences.length - 1}\u0000\n`;
    });

    const lines = withFences.split("\n");
    const out = [];
    let i = 0;

    const isTableSep = (ln) => /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?\s*$/.test(ln);
    const parseRow = (ln) => ln.trim().replace(/^\|/, "").replace(/\|$/, "").split("|").map((c) => renderInlineMd(esc(c.trim())));

    while (i < lines.length) {
      const line = lines[i];
      const trimmed = line.trim();

      if (!trimmed) { i++; continue; }

      const fMatch = trimmed.match(/^\u0000F(\d+)\u0000$/);
      if (fMatch) {
        out.push(fences[Number(fMatch[1])] || "");
        i++;
        continue;
      }

      if (/^(?:---|\*\*\*|___)$/.test(trimmed)) {
        out.push("<hr>");
        i++;
        continue;
      }

      const hMatch = trimmed.match(/^(#{1,6})\s+(.*)$/);
      if (hMatch) {
        const lvl = hMatch[1].length;
        out.push(`<h${lvl}>${renderInlineMd(esc(hMatch[2]))}</h${lvl}>`);
        i++;
        continue;
      }

      // Tables
      if (trimmed.includes("|") && i + 1 < lines.length && isTableSep(lines[i + 1])) {
        const head = parseRow(line);
        let html = `<table><thead><tr>${head.map((c) => `<th>${c}</th>`).join("")}</tr></thead><tbody>`;
        i += 2;
        while (i < lines.length && lines[i].trim() && lines[i].includes("|")) {
          const cols = parseRow(lines[i]);
          html += `<tr>${cols.map((c) => `<td>${c}</td>`).join("")}</tr>`;
          i++;
        }
        html += "</tbody></table>";
        out.push(html);
        continue;
      }

      // Blockquote
      if (trimmed.startsWith(">")) {
        const qLines = [];
        while (i < lines.length && lines[i].trim().startsWith(">")) {
          qLines.push(renderInlineMd(esc(lines[i].trim().replace(/^>\s?/, ""))));
          i++;
        }
        out.push(`<blockquote><p>${qLines.join("<br>")}</p></blockquote>`);
        continue;
      }

      // Unordered list
      if (/^[-*+]\s+/.test(trimmed)) {
        const items = [];
        while (i < lines.length && /^[-*+]\s+/.test(lines[i].trim())) {
          items.push(`<li>${renderInlineMd(esc(lines[i].trim().replace(/^[-*+]\s+/, "")))}</li>`);
          i++;
        }
        out.push(`<ul>${items.join("")}</ul>`);
        continue;
      }

      // Ordered list
      if (/^\d+[.)]\s+/.test(trimmed)) {
        const items = [];
        while (i < lines.length && /^\d+[.)]\s+/.test(lines[i].trim())) {
          items.push(`<li>${renderInlineMd(esc(lines[i].trim().replace(/^\d+[.)]\s+/, "")))}</li>`);
          i++;
        }
        out.push(`<ol>${items.join("")}</ol>`);
        continue;
      }

      // Paragraph
      const pLines = [];
      while (i < lines.length && lines[i].trim()) {
        const t = lines[i].trim();
        if (/^(#{1,6}\s+|[-*+]\s+|\d+[.)]\s+|>|---|\*\*\*|\u0000F\d+\u0000)/.test(t)) break;
        if (t.includes("|") && i + 1 < lines.length && isTableSep(lines[i + 1])) break;
        pLines.push(renderInlineMd(esc(t)));
        i++;
      }
      if (pLines.length) out.push(`<p>${pLines.join("<br>")}</p>`);
    }

    return sanitizeHtml(out.join(""));
  }

  /* ---------- Page Context Detection (DB-first, no noisy UI scraping) ---------- */
  function findVisibleArticle() {
    const focused = document.querySelector("#articles-container .articulo-card.focused");
    if (focused && focused.id) return focused;
    const cards = document.querySelectorAll("#articles-container .articulo-card[id]");
    if (!cards.length) return null;
    const vh = window.innerHeight || document.documentElement.clientHeight || 800;
    const targetY = Math.min(200, vh * 0.25);
    let best = null;
    let bestDist = Infinity;
    for (let i = 0; i < cards.length; i++) {
      const r = cards[i].getBoundingClientRect();
      if (r.bottom < 40 || r.top > vh) continue;
      const dist = Math.abs(r.top - targetY);
      if (dist < bestDist) {
        bestDist = dist;
        best = cards[i];
      }
    }
    return best || cards[0] || null;
  }

  function detectPageContext() {
    const path = window.location.pathname;
    const params = new URLSearchParams(window.location.search);
    const hashParams = new URLSearchParams(window.location.hash.replace(/^#/, ""));
    const dateInput = document.getElementById("case-date-input");
    const ambitoSel = document.getElementById("ambito-select");
    const selText = ((window.getSelection && window.getSelection().toString()) || "").trim().slice(0, 1800);

    const ctx = {
      pageType: "home",
      idBoe: "",
      bloque: "",
      artSlug: "",
      fecha: (dateInput && dateInput.value) || params.get("fecha") || "",
      ambito: (ambitoSel && ambitoSel.value) || params.get("ambito") || "",
      query: params.get("q") || "",
      sentenciaId: "",
      jurisId: "",
      selectedText: selText,
      visibleText: "",
      url: path + window.location.search + window.location.hash,
    };

    const mLaw = path.match(/^\/l\/(BOE-[A-Z]-\d{4}-\d+)(?:\/([a-z0-9-]+))?/i);
    const mSent = path.match(/^\/sentencias\/([^/]+)/i);
    const mJuris = path.match(/^\/jurisprudencia\/([^/]+)/i);
    if (mLaw) {
      ctx.pageType = "norma";
      ctx.idBoe = mLaw[1].toUpperCase();
      ctx.bloque = mLaw[2] || "title1";
      // Fix stale #art=... priority: honor hash on initial load, honor visible article after scrolling.
      const hashArt = hashParams.get("art");
      const vis = findVisibleArticle();
      if (state.hasUserScrolled && vis && vis.id) {
        ctx.artSlug = vis.id;
      } else if (hashArt) {
        ctx.artSlug = hashArt;
      } else if (vis && vis.id) {
        ctx.artSlug = vis.id;
      }
      // Deliberately omit visibleText on /l/ pages so backend loads authoritative DB text with zero UI chrome.
    } else if (path === "/buscar") {
      ctx.pageType = "search";
    } else if (path === "/novedades") {
      ctx.pageType = "novedades";
    } else if (path === "/tablon") {
      ctx.pageType = "tablon";
    } else if (mSent) {
      ctx.pageType = "sentencia";
      ctx.sentenciaId = decodeURIComponent(mSent[1]);
    } else if (mJuris) {
      ctx.pageType = "jurisprudencia";
      ctx.jurisId = decodeURIComponent(mJuris[1]);
    }
    return ctx;
  }

  function contextLabel(ctx) {
    if (!ctx) return "";
    if (ctx.selectedText) return `Texto seleccionado (${ctx.selectedText.slice(0, 28)}…)`;
    if (ctx.pageType === "norma") {
      let s = ctx.idBoe;
      if (ctx.artSlug) s += ` · ${ctx.artSlug.replace(/^art-/, "Art. ")}`;
      if (ctx.fecha) s += ` · ${ctx.fecha}`;
      return s;
    }
    if (ctx.pageType === "search" && ctx.query) return `Búsqueda: ${ctx.query.slice(0, 28)}`;
    if (ctx.pageType === "novedades") return "Novedades BOE";
    if (ctx.pageType === "tablon") return "Tablón de cambios";
    if (ctx.pageType === "sentencia") return `Sentencia ${ctx.sentenciaId}`;
    if (ctx.pageType === "jurisprudencia") return `Jurisprudencia TS`;
    return "";
  }

  /* ---------- Build DOM ---------- */
  const fab = document.createElement("button");
  fab.id = "btn-ai-fab";
  fab.type = "button";
  fab.setAttribute("aria-label", "Abrir Leia, tu asistente jurídica");
  fab.innerHTML = `<span>✨</span><span>Leia</span>`;

  const AI_SVG = {
    scale: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3v18M5 7h14M5 7l-2.5 6h5L5 7zm14 0l-2.5 6h5L19 7zM8 21h8"/></svg>`,
    plus: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M12 5v14M5 12h14"/></svg>`,
    history: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5M12 7v5l3 2"/></svg>`,
    settings: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.01a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51h.01a1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.01a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>`,
    expand: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7"/></svg>`,
    close: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round"><path d="M18 6 6 18M6 6l12 12"/></svg>`,
    dock: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2"/><path d="M14 4v16"/></svg>`,
    clip: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48"/></svg>`,
  };

  const panel = document.createElement("aside");
  panel.id = "ai-panel";
  panel.setAttribute("aria-label", "Leia — Asistente jurídico");
  panel.innerHTML = `
    <div class="ai-header">
      <div class="ai-title"><span class="ai-title-icon">${AI_SVG.scale}</span><span>Leia</span><span class="ai-badge" id="ai-status-badge">IA</span></div>
      <button type="button" class="ai-icon-btn" id="ai-btn-new-chat-top" title="Nueva conversación" aria-label="Nueva conversación">${AI_SVG.plus}</button>
      <button type="button" class="ai-icon-btn" id="ai-btn-history" title="Historial (30 días, prorrogables en los últimos 10)" aria-label="Historial">${AI_SVG.history}</button>
      <button type="button" class="ai-icon-btn" id="ai-btn-settings" title="Configuración API / Privacidad" aria-label="Configuración">${AI_SVG.settings}</button>
      <button type="button" class="ai-icon-btn ai-dock-btn" id="ai-btn-dock" title="Acoplar panel lateral en escritorio" aria-label="Acoplar">${AI_SVG.dock}</button>
      <button type="button" class="ai-icon-btn" id="ai-btn-expand" title="Ampliar o reducir" aria-label="Ampliar">${AI_SVG.expand}</button>
      <button type="button" class="ai-icon-btn" id="ai-btn-close" title="Cerrar (Esc)" aria-label="Cerrar">${AI_SVG.close}</button>
    </div>
    <div class="ai-subbar">
      <div class="ai-mode-tabs">
        <button type="button" class="ai-mode-tab" data-src="portal">Portal (TG)</button>
        <button type="button" class="ai-mode-tab" data-src="byok">Mi API</button>
      </div>
      <select id="ai-profile-select" title="Perfil de respuesta">
        <option value="fast">Rápido · Directo</option>
        <option value="deep">Profundo · Análisis</option>
        <option value="redactor">Redactor · Escritos</option>
      </select>
      <span class="ai-quota" id="ai-quota-label"></span>
    </div>
    <div class="ai-body">
      <div class="ai-history" id="ai-history">
        <button type="button" class="ai-icon-btn active ai-new-chat-btn" id="ai-btn-new-chat">+ Nueva consulta</button>
        <input type="search" id="ai-history-search" placeholder="Filtrar historial..." class="ai-history-search">
        <div class="ai-history-list" id="ai-history-list"></div>
      </div>
      <div class="ai-main" id="ai-main">
        <div class="ai-drop-overlay" id="ai-drop-overlay">Suelta aquí imágenes, PDFs o texto</div>
        <div class="ai-messages" id="ai-messages"></div>
        <button type="button" class="ai-scroll-bottom" id="ai-scroll-bottom" title="Ir al final" hidden>↓ Ir al final</button>
        <div class="ai-toast" id="ai-toast" role="status" aria-live="polite" hidden></div>
        <div class="ai-input-wrap">
          <div id="ai-ctx-row"></div>
          <div class="ai-att-bar" id="ai-att-bar" style="display:none;"></div>
          <div class="ai-input-row">
            <input type="file" id="ai-file-input" multiple accept="image/*,.pdf,.txt,.md,.csv,.json,.xml,.html,.log" hidden>
            <button type="button" class="ai-attach-btn" id="ai-btn-attach" title="Adjuntar PDF, imagen o texto" aria-label="Adjuntar archivo">${AI_SVG.clip}</button>
            <textarea id="ai-input" rows="1" placeholder="Pregunta o cita un art. (ej. 138 cp)…"></textarea>
            <button type="button" class="ai-send-btn" id="ai-btn-send">Enviar</button>
          </div>
          <div class="ai-foot-note">
            <span id="ai-sync-note">Historial local: 30 días prorrogables</span>
            <span>Verifica siempre en el BOE · Ctrl+J</span>
          </div>
        </div>
        <div class="ai-settings-overlay" id="ai-settings"></div>
      </div>
    </div>
  `;

  document.body.appendChild(fab);
  document.body.appendChild(panel);

  const $ = (id) => document.getElementById(id);

  let toastTimer = null;
  function showToast(msg, isError = false) {
    const el = $("ai-toast");
    if (!el) return;
    el.textContent = msg;
    el.classList.toggle("error", isError);
    el.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { el.hidden = true; }, 2600);
  }

  function applyDockedState() {
    const wide = window.innerWidth >= 1280;
    const active = state.open && state.docked && !state.expanded && wide;
    document.body.classList.toggle("ai-docked", active);
    panel.classList.toggle("docked", active);
    const btn = $("ai-btn-dock");
    if (btn) btn.classList.toggle("active", state.docked);
  }

  function isCloudSynced() {
    return !!(state.me && state.me.user && state.me.status !== "guest");
  }

  function updateSyncFootNote() {
    const el = $("ai-sync-note");
    if (!el) return;
    el.textContent = isCloudSynced()
      ? "Nube: 30 días (prorrogable últimos 10 d)"
      : "Historial local: 30 días prorrogables";
  }

  let pendingPollTimer = null;
  let pendingPollAttempts = 0;
  let lastChatsEtag = "";
  let lastAiVisSyncMs = 0;
  const MAX_PENDING_POLLS = 30;

  function schedulePendingPoll() {
    clearTimeout(pendingPollTimer);
    if (!isCloudSynced() || !state.chats.some((c) => c.pending)) {
      pendingPollAttempts = 0;
      return;
    }
    if (pendingPollAttempts >= MAX_PENDING_POLLS) return;
    const delay = pendingPollAttempts < 4 ? 2500 : pendingPollAttempts < 10 ? 4000 : 6000;
    pendingPollAttempts++;
    pendingPollTimer = setTimeout(async () => {
      if (document.visibilityState === "hidden") {
        schedulePendingPoll();
        return;
      }
      await syncChatsFromServer(true);
    }, delay);
  }

  async function pushChatToServer(chat) {
    if (!isCloudSynced() || !chat || !chat.id || chat.pending) return;
    try {
      const r = await fetch(`/api/v1/user/ai-chats/${encodeURIComponent(chat.id)}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin",
        body: JSON.stringify({
          title: chat.title || "Consulta",
          summary: chat.summary || "",
          summarizedCount: chat.summarizedCount || 0,
          messages: Array.isArray(chat.messages) ? chat.messages : [],
          createdAt: chat.createdAt || Date.now(),
          updatedAt: chat.updatedAt || Date.now(),
          expiresAt: chat.expiresAt || (Date.now() + THIRTY_DAYS_MS),
        }),
      });
      if (r.status === 409) {
        // Server has a newer revision or active generation; pull authoritative state.
        lastChatsEtag = "";
        await syncChatsFromServer(true);
        return;
      }
      if (r.ok) {
        lastChatsEtag = "";
        const d = await r.json().catch(() => ({}));
        if (d.expiresAt) {
          chat.expiresAt = d.expiresAt;
          saveChats();
        }
      }
    } catch {}
  }

  async function deleteChatFromServer(id) {
    if (!isCloudSynced() || !id) return;
    lastChatsEtag = "";
    fetch(`/api/v1/user/ai-chats/${encodeURIComponent(id)}`, {
      method: "DELETE",
      credentials: "same-origin",
    }).catch(() => {});
  }

  async function syncChatsFromServer(isPoll = false) {
    if (!isCloudSynced()) return;
    try {
      const headers = {};
      if (lastChatsEtag) headers["If-None-Match"] = lastChatsEtag;
      const r = await fetch("/api/v1/user/ai-chats", { credentials: "same-origin", headers });
      if (r.status === 304) {
        schedulePendingPoll();
        return;
      }
      if (!r.ok) return;
      const etag = r.headers.get("ETag");
      if (etag) lastChatsEtag = etag;
      const d = await r.json();
      if (typeof d.serverTimeMs === "number" && d.serverTimeMs > 0) {
        serverTimeOffsetMs = d.serverTimeMs - Date.now();
      }
      const serverChats = Array.isArray(d.chats) ? d.chats : [];
      const byId = new Map();
      for (const sc of serverChats) {
        byId.set(sc.id, sc);
      }
      if (!isPoll) {
        // Upload any local-only chats that haven't expired yet.
        const now = serverNow();
        for (const lc of state.chats) {
          if (!lc || !lc.id || (lc.expiresAt && lc.expiresAt <= now)) continue;
          const sc = byId.get(lc.id);
          if (!sc) {
            if (Array.isArray(lc.messages) && lc.messages.length > 0) {
              byId.set(lc.id, lc);
              pushChatToServer(lc);
            }
          } else if (!sc.pending && (lc.updatedAt || 0) > (sc.updatedAt || 0) && (lc.messages?.length || 0) >= (sc.messages?.length || 0)) {
            byId.set(lc.id, lc);
            pushChatToServer(lc);
          }
        }
      }
      const merged = [...byId.values()].sort((a, b) => (b.updatedAt || 0) - (a.updatedAt || 0));
      state.chats = merged;
      if (state.activeChatId && !merged.some((c) => c.id === state.activeChatId)) {
        state.activeChatId = merged[0]?.id || null;
      }
      saveChats();
      renderHistory();
      if (!state.generating) renderMessages();
      schedulePendingPoll();
    } catch {}
  }

  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible" || !state.open || !isCloudSynced()) return;
    const now = Date.now();
    if (now - lastAiVisSyncMs < 20000) return;
    lastAiVisSyncMs = now;
    syncChatsFromServer(true);
  });

  /* ---------- API Helpers ---------- */
  async function fetchMe() {
    try {
      const r = await fetch("/api/v1/ai/me", { credentials: "same-origin" });
      if (r.ok) state.me = await r.json();
    } catch {}
    updateSyncFootNote();
    renderSubbar();
    renderMessages();
    if (isCloudSynced()) {
      await syncChatsFromServer(false);
    }
  }

  function renderSubbar() {
    panel.querySelectorAll(".ai-mode-tab").forEach((b) => {
      b.classList.toggle("active", b.dataset.src === state.sourceMode);
    });
    const badge = $("ai-status-badge");
    const quota = $("ai-quota-label");
    if (state.sourceMode === "portal") {
      if (state.me.status === "approved" && state.me.user) {
        badge.textContent = state.me.user.username ? "@" + state.me.user.username : "Autorizado";
        quota.textContent = `${state.me.user.usedToday}/${state.me.user.dailyLimit} hoy`;
      } else if (state.me.status === "pending") {
        badge.textContent = "Pendiente";
        quota.textContent = "";
      } else {
        badge.textContent = "Telegram";
        quota.textContent = "";
      }
    } else {
      badge.textContent = "Mi clave";
      quota.textContent = state.byokConfig.model || "sin modelo";
    }
  }

  function renderContextChip() {
    const row = $("ai-ctx-row");
    const lbl = state.contextEnabled ? contextLabel(state.pageContext) : "";
    if (!lbl) {
      row.innerHTML = "";
      return;
    }
    row.innerHTML = `<div class="ai-ctx-chip"><span>📍 ${esc(lbl)}</span><button type="button" class="ai-mini-btn" id="ai-ctx-clear" title="Preguntar sin contexto de pantalla">✕</button></div>`;
    $("ai-ctx-clear").onclick = () => {
      state.contextEnabled = false;
      renderContextChip();
    };
  }

  function renderHistory() {
    const q = ($("ai-history-search").value || "").toLowerCase().trim();
    const list = $("ai-history-list");
    const items = state.chats.filter((c) => !q || (c.title || "").toLowerCase().includes(q));
    if (!items.length) {
      list.innerHTML = `<div style="font-size:0.74rem;color:var(--text-muted);padding:6px;">Sin conversaciones guardadas.</div>`;
      return;
    }
    list.innerHTML = items.map((c) => {
      const left = daysLeft(c);
      const canExtend = left <= 10;
      const extBtn = canExtend
        ? `<button type="button" class="ai-mini-btn" data-ext="${esc(c.id)}" title="Prorrogar 30 días más">+30d</button>`
        : `<button type="button" class="ai-mini-btn" disabled title="Prorrogable cuando falten 10 días o menos" style="opacity:0.42;cursor:not-allowed;">+30d</button>`;
      return `
        <div class="ai-history-item ${c.id === state.activeChatId ? "active" : ""}" data-cid="${esc(c.id)}">
          <div class="ai-history-item-top">
            <span class="ai-history-item-title" title="${esc(c.title)}">${esc(c.title)}</span>
            <button type="button" class="ai-mini-btn danger" data-del="${esc(c.id)}" title="Eliminar">✕</button>
          </div>
          <div class="ai-history-item-meta">
            <span>${c.pending ? "Generando…" : `${left}d`}</span>
            <span style="display:flex;gap:3px;">
              ${extBtn}
              <button type="button" class="ai-mini-btn" data-exp="${esc(c.id)}" title="Exportar Markdown">↓</button>
            </span>
          </div>
        </div>
      `;
    }).join("");

    list.querySelectorAll(".ai-history-item").forEach((el) => {
      el.addEventListener("click", (e) => {
        if (e.target.closest("button")) return;
        state.activeChatId = el.dataset.cid;
        state.historyOpen = false;
        $("ai-history").classList.remove("open");
        renderHistory();
        renderMessages();
      });
    });
    list.querySelectorAll("[data-del]").forEach((btn) => {
      btn.addEventListener("click", (e) => {
        e.stopPropagation();
        const id = btn.dataset.del;
        state.chats = state.chats.filter((c) => c.id !== id);
        if (state.activeChatId === id) state.activeChatId = state.chats[0]?.id || null;
        saveChats();
        deleteChatFromServer(id);
        renderHistory();
        renderMessages();
      });
    });
    list.querySelectorAll("[data-ext]").forEach((btn) => {
      btn.addEventListener("click", async (e) => {
        e.stopPropagation();
        const c = state.chats.find((x) => x.id === btn.dataset.ext);
        if (!c || daysLeft(c) > 10) return;
        if (isCloudSynced()) {
          try {
            const r = await fetch(`/api/v1/user/ai-chats/${encodeURIComponent(c.id)}/extend`, {
              method: "POST",
              credentials: "same-origin",
            });
            const d = await r.json().catch(() => ({}));
            if (r.ok && d.expiresAt) {
              c.expiresAt = d.expiresAt;
              saveChats();
              renderHistory();
              return;
            }
          } catch {}
        }
        c.expiresAt = Math.max(Date.now(), c.expiresAt || Date.now()) + THIRTY_DAYS_MS;
        saveChats();
        renderHistory();
      });
    });
    list.querySelectorAll("[data-exp]").forEach((btn) => {
      btn.addEventListener("click", (e) => {
        e.stopPropagation();
        const c = state.chats.find((x) => x.id === btn.dataset.exp);
        if (!c) return;
        const md = c.messages.map((m) => `### ${m.role === "user" ? "Usuario" : "Leia"}\n\n${m.content}`).join("\n\n---\n\n");
        const blob = new Blob([`# ${c.title}\n\n${md}\n`], { type: "text/markdown;charset=utf-8" });
        const a = document.createElement("a");
        a.href = URL.createObjectURL(blob);
        a.download = `${(c.title || "consulta").replace(/[^a-z0-9_-]+/gi, "_")}.md`;
        a.click();
        URL.revokeObjectURL(a.href);
      });
    });
  }

  function renderTelegramLoginCard(container) {
    const bot = state.me.botUsername;
    const status = state.me.status;
    if (status === "pending") {
      container.innerHTML = `
        <div class="ai-auth-box">
          <strong>⏳ Solicitud pendiente de aprobación</strong>
          <p style="margin:0;color:var(--text-muted);">Tu perfil de Telegram ya se ha enviado a los aprobadores. Te avisaremos por Telegram cuando te aprueben.</p>
          <div style="display:flex;gap:6px;flex-wrap:wrap;">
            <button type="button" class="ai-icon-btn" id="ai-btn-refresh-me">↻ Comprobar estado</button>
            <button type="button" class="ai-icon-btn" id="ai-btn-tg-logout">Cerrar sesión</button>
            <button type="button" class="ai-icon-btn" id="ai-btn-tg-delete" style="color:var(--danger);">🗑️ Borrar mis datos</button>
          </div>
          <p style="margin:0;font-size:0.75rem;color:var(--text-muted);">¿Tienes tu propia clave? Cambia a la pestaña <strong>Mi API</strong> arriba sin esperar.</p>
        </div>`;
      $("ai-btn-refresh-me").onclick = fetchMe;
      $("ai-btn-tg-logout").onclick = logoutTelegram;
      $("ai-btn-tg-delete").onclick = deleteTelegramData;
      return;
    }
    if (status === "rejected" || status === "revoked") {
      container.innerHTML = `
        <div class="ai-auth-box">
          <strong>🚫 Acceso ${status === "revoked" ? "desautorizado" : "rechazado"}</strong>
          <p style="margin:0;color:var(--text-muted);">Puedes usar tu propia API Key en la pestaña <strong>Mi API</strong> (cifrada en local, sin registro).</p>
          <div style="display:flex;gap:6px;flex-wrap:wrap;">
            <button type="button" class="ai-icon-btn" id="ai-btn-tg-logout">Cerrar sesión</button>
            <button type="button" class="ai-icon-btn" id="ai-btn-tg-delete" style="color:var(--danger);">🗑️ Borrar mis datos</button>
          </div>
        </div>`;
      $("ai-btn-tg-logout").onclick = logoutTelegram;
      $("ai-btn-tg-delete").onclick = deleteTelegramData;
      return;
    }
    if (!state.me.botConfigured || !bot) {
      container.innerHTML = `
        <div class="ai-auth-box">
          <strong>🔑 Portal IA pendiente de configurar</strong>
          <p style="margin:0;color:var(--text-muted);">Configura el bot de Telegram y las claves Groq/Gemini en <code>/admin</code>, o usa ahora mismo tu propia clave en la pestaña <strong>Mi API</strong>.</p>
        </div>`;
      return;
    }
    container.innerHTML = `
      <div class="ai-auth-box">
        <strong>Acceso con invitación (Telegram)</strong>
        <p style="margin:0;color:var(--text-muted);">Para usar las cuotas compartidas del portal, identifícate con Telegram. Los aprobadores verán tu nombre, @usuario, ID y nota opcional.</p>
        <input type="text" id="ai-tg-note" placeholder="Nota opcional (ej. soy compañero de despacho / curso...)" style="padding:7px 9px;border:1px solid var(--border);border-radius:7px;background:var(--surface);color:var(--text);font-size:0.8rem;">
        <div id="ai-tg-widget-mount"></div>
        <p style="margin:0;font-size:0.74rem;color:var(--text-muted);">Sin registro: pulsa <strong>Mi API</strong> arriba para usar tu propia clave cifrada en local.</p>
      </div>`;

    window.__lexOnTelegramAuth = async (user) => {
      const noteEl = $("ai-tg-note");
      const payload = { ...user, request_note: noteEl ? noteEl.value.trim() : "" };
      try {
        const resp = await fetch("/api/v1/ai/auth/telegram", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          credentials: "same-origin",
          body: JSON.stringify(payload),
        });
        const data = await resp.json();
        if (!resp.ok) throw new Error(data.error || "Error de autenticación");
        await fetchMe();
      } catch (err) {
        alert("No se pudo validar Telegram: " + err.message);
      }
    };
    const mount = $("ai-tg-widget-mount");
    const s = document.createElement("script");
    s.async = true;
    s.src = "https://telegram.org/js/telegram-widget.js?22";
    s.setAttribute("data-telegram-login", bot);
    s.setAttribute("data-size", "medium");
    s.setAttribute("data-radius", "8");
    s.setAttribute("data-onauth", "__lexOnTelegramAuth(user)");
    s.setAttribute("data-request-access", "write");
    mount.appendChild(s);
  }

  async function logoutTelegram() {
    await fetch("/api/v1/ai/auth/logout", { method: "POST", credentials: "same-origin" }).catch(() => {});
    await fetchMe();
  }

  async function deleteTelegramData() {
    window.location.href = "/privacidad#derechos";
    return false;
  }

  function renderMessages() {
    const box = $("ai-messages");
    if (state.sourceMode === "portal" && state.me.status !== "approved") {
      renderTelegramLoginCard(box);
      return;
    }

    const chat = getActiveChat(false);
    if (!chat || !chat.messages.length) {
      const lbl = contextLabel(state.pageContext);
      const chips = lbl
        ? [
            `Resume y explica lo que estoy viendo (${lbl})`,
            `¿Qué plazos, excepciones o concordancias clave tiene?`,
            `¿Ha tenido reformas recientes o jurisprudencia aplicable?`,
          ]
        : [
            `¿Qué regula el artículo 138 del Código Penal?`,
            `¿Cuáles son las novedades legislativas recientes?`,
            `Busca jurisprudencia o sentencias sobre prescripción hipotecaria`,
          ];
      box.innerHTML = `
        <div class="ai-welcome">
          <h3>¿Qué consultamos hoy?</h3>
          <p>Conectado directamente a la base de datos consolidada del BOE, concordancias, Crónicas TS y sentencias.</p>
          <div class="ai-chips">
            ${chips.map((t) => `<button type="button" class="ai-chip" data-chip="${esc(t)}">${esc(t)}</button>`).join("")}
          </div>
        </div>`;
      box.querySelectorAll("[data-chip]").forEach((b) => {
        b.onclick = () => {
          $("ai-input").value = b.dataset.chip;
          $("ai-input").focus();
        };
      });
      return;
    }

    box.innerHTML = "";
    chat.messages.forEach((m, idx) => {
      const el = document.createElement("div");
      el.className = `ai-msg ${m.role}`;
      const bubble = document.createElement("div");
      bubble.className = "ai-msg-bubble";

      if (m.role === "user") {
        if (state.editingIdx === idx) {
          bubble.classList.add("editing");
          bubble.innerHTML = `
            <textarea class="ai-inline-edit" id="ai-inline-edit-ta" rows="3">${esc(m.content)}</textarea>
            <div class="ai-inline-edit-actions">
              <button type="button" class="ai-mini-btn" id="ai-edit-cancel">Cancelar</button>
              <button type="button" class="ai-mini-btn primary" id="ai-edit-save">Guardar y enviar</button>
            </div>`;
          const ta = bubble.querySelector("#ai-inline-edit-ta");
          bubble.querySelector("#ai-edit-cancel").onclick = () => {
            state.editingIdx = -1;
            renderMessages();
          };
          bubble.querySelector("#ai-edit-save").onclick = () => {
            const next = (ta.value || "").trim();
            if (!next) return;
            state.editingIdx = -1;
            chat.messages = chat.messages.slice(0, idx);
            chat.summary = "";
            chat.summarizedCount = 0;
            saveChats();
            sendMessage(next, []);
          };
        } else {
          let html = "";
          if (m.attachments && m.attachments.length) {
            html += `<div style="font-size:0.74rem;opacity:0.9;margin-bottom:4px;">${m.attachments.map((a) => `📎 ${esc(a.name)}`).join(" · ")}</div>`;
          }
          html += esc(m.content).replace(/\n/g, "<br>");
          bubble.innerHTML = html;
        }
      } else {
        let traceHtml = "";
        const stepCount = Array.isArray(m.traces) ? m.traces.length : 0;
        const vCount = typeof m.verifiedCitations === "number" ? m.verifiedCitations : 0;
        const uCount = typeof m.unverifiedCitations === "number" ? m.unverifiedCitations : 0;
        if (stepCount > 0 || vCount > 0 || uCount > 0) {
          const parts = [];
          if (vCount > 0) parts.push(`${vCount} ${vCount === 1 ? "cita verificada" : "citas verificadas"}`);
          if (uCount > 0) parts.push(`${uCount} sin verificar`);
          if (Array.isArray(m.sources) && m.sources.length > 0) {
            const laws = new Set(m.sources.map((s) => (s.url || "").split("/")[2]).filter(Boolean));
            if (laws.size > 0) parts.push(`${laws.size} ${laws.size === 1 ? "norma" : "normas"}`);
          }
          if (stepCount > 0) parts.push(`${stepCount} ${stepCount === 1 ? "paso" : "pasos"}`);
          const icon = uCount > 0 ? "⚠" : "✓";
          const items = (m.traces || []).map((t) => `<li>${esc(t)}</li>`).join("");
          traceHtml = `<details class="ai-traces-details"><summary>${icon} ${esc(parts.join(" · "))}</summary>${items ? `<ul>${items}</ul>` : ""}</details>`;
        }
        let srcHtml = "";
        if (m.sources && m.sources.length) {
          srcHtml = `<div class="ai-sources">${m.sources
            .map((s) => {
              const href = safeHref(s.url);
              if (!href) return "";
              return `<a class="ai-source-pill" href="${esc(href)}" title="${esc(s.label)}">${esc(s.label)}</a>`;
            })
            .join("")}</div>`;
        }
        let followHtml = "";
        if (idx === chat.messages.length - 1 && !chat.pending && Array.isArray(m.followUps) && m.followUps.length) {
          followHtml = `<div class="ai-followups">${m.followUps
            .map((q) => `<button type="button" class="ai-followup-chip" data-fq="${esc(q)}">${esc(q)}</button>`)
            .join("")}</div>`;
        }
        bubble.innerHTML = `${traceHtml}<div class="ai-md">${renderMarkdown(m.content)}</div>${srcHtml}${followHtml}`;
        bubble.querySelectorAll("[data-fq]").forEach((btn) => {
          btn.onclick = () => {
            if (state.generating) return;
            sendMessage(btn.dataset.fq, []);
          };
        });
      }

      const actions = document.createElement("div");
      actions.className = "ai-msg-actions";
      if (m.role === "user") {
        actions.innerHTML = `
          <button type="button" class="ai-mini-btn" data-act="edit">Editar</button>
          <button type="button" class="ai-mini-btn" data-act="rewind">Volver aquí</button>
          <button type="button" class="ai-mini-btn" data-act="copy">Copiar</button>`;
        actions.querySelector('[data-act="edit"]').onclick = () => {
          if (state.generating) return;
          state.editingIdx = idx;
          renderMessages();
        };
        actions.querySelector('[data-act="rewind"]').onclick = () => {
          if (state.generating) return;
          state.editingIdx = -1;
          chat.messages = chat.messages.slice(0, idx);
          chat.summary = "";
          chat.summarizedCount = 0;
          saveChats();
          $("ai-input").value = m.content;
          renderMessages();
        };
        actions.querySelector('[data-act="copy"]').onclick = () => {
          navigator.clipboard?.writeText(m.content).then(() => showToast("Copiado al portapapeles"));
        };
      } else {
        actions.innerHTML = `
          <button type="button" class="ai-mini-btn" data-act="copy-txt">Copiar</button>
          <button type="button" class="ai-mini-btn" data-act="copy-md">Markdown</button>
          <button type="button" class="ai-mini-btn" data-act="regen">Regenerar</button>`;
        actions.querySelector('[data-act="copy-txt"]').onclick = () => {
          const txt = bubble.querySelector(".ai-md")?.innerText || m.content;
          navigator.clipboard?.writeText(txt).then(() => showToast("Respuesta copiada"));
        };
        actions.querySelector('[data-act="copy-md"]').onclick = () => {
          navigator.clipboard?.writeText(m.content).then(() => showToast("Markdown copiado"));
        };
        actions.querySelector('[data-act="regen"]').onclick = () => {
          if (state.generating) return;
          let uIdx = idx - 1;
          while (uIdx >= 0 && chat.messages[uIdx].role !== "user") uIdx--;
          if (uIdx < 0) return;
          const promptTxt = chat.messages[uIdx].content;
          chat.messages = chat.messages.slice(0, uIdx);
          chat.summary = "";
          chat.summarizedCount = 0;
          saveChats();
          sendMessage(promptTxt, []);
        };
      }

      el.appendChild(bubble);
      el.appendChild(actions);
      box.appendChild(el);
    });
    if (chat.pending) {
      const pend = document.createElement("div");
      pend.className = "ai-msg assistant";
      pend.innerHTML = `<div class="ai-msg-bubble"><em>El servidor sigue redactando tu respuesta… aparecerá aquí en cuanto termine.</em></div>`;
      box.appendChild(pend);
    } else if (chat.pendingError) {
      const errEl = document.createElement("div");
      errEl.className = "ai-msg assistant";
      errEl.innerHTML = `<div class="ai-msg-bubble" style="color:var(--danger);"><strong>Error:</strong> ${esc(chat.pendingError)}</div>`;
      box.appendChild(errEl);
    }
    box.scrollTop = box.scrollHeight;
  }

  /* ---------- Settings Overlay (BYOK + Telegram Account) ---------- */
  function renderSettings() {
    const ov = $("ai-settings");
    const cfg = state.byokConfig;
    ov.innerHTML = `
      <div style="display:flex;justify-content:space-between;align-items:center;">
        <strong>⚙️ Ajustes de Leia</strong>
        <button type="button" class="ai-icon-btn" id="ai-set-close">✕</button>
      </div>
      ${state.me.user ? `
      <div class="ai-auth-box">
        <div><strong>Sesión Telegram:</strong> ${esc(state.me.user.firstName)} ${state.me.user.username ? `(@${esc(state.me.user.username)})` : ""} · Estado: <code>${esc(state.me.status)}</code></div>
        <div style="display:flex;gap:6px;flex-wrap:wrap;">
          <button type="button" class="ai-icon-btn" id="ai-set-tg-logout">Cerrar sesión Telegram</button>
          <button type="button" class="ai-icon-btn" id="ai-set-tg-delete" style="color:var(--danger);">🗑️ Borrar mis datos</button>
        </div>
      </div>` : ""}
      <div class="ai-auth-box">
        <strong>🔑 Tu propia clave de IA</strong>
        <p style="margin:0;color:var(--text-muted);font-size:0.76rem;">Tu clave <strong>nunca se envía a nuestros servidores</strong>. Se guarda cifrada en este navegador (contraseña opcional) o solo durante esta sesión.</p>
        <label>Proveedor
          <select id="ai-byok-provider">
            ${Object.entries(PRESETS).map(([k, v]) => `<option value="${k}" ${cfg.provider === k ? "selected" : ""}>${esc(v.label)}</option>`).join("")}
          </select>
        </label>
        <label>Endpoint Base URL (OpenAI-compatible)
          <input type="text" id="ai-byok-url" value="${esc(cfg.baseUrl || "")}" placeholder="https://api.groq.com/openai/v1">
        </label>
        <label>Modelo
          <div style="display:flex;gap:5px;">
            <input type="text" id="ai-byok-model" value="${esc(cfg.model || "")}" style="flex:1;" placeholder="openai/gpt-oss-120b">
            <button type="button" class="ai-icon-btn" id="ai-byok-fetch">🔎 Listar</button>
          </div>
          <datalist id="ai-byok-models-list"></datalist>
        </label>
        <label>Tu API Key (vacío = mantener)
          <input type="password" id="ai-byok-key" placeholder="${cfg.encryptedKey ? "Clave cifrada guardada" : "Pega tu clave (gsk_..., AIzaSy..., sk-...)"}" autocomplete="off">
        </label>
        <label>Contraseña local para cifrar/desbloquear
          <input type="password" id="ai-byok-pass" placeholder="Opcional si eliges 'solo esta sesión'" autocomplete="off">
        </label>
        <div style="display:flex;gap:6px;flex-wrap:wrap;">
          <button type="button" class="ai-icon-btn active" id="ai-byok-save">💾 Guardar y cifrar</button>
          ${cfg.encryptedKey ? `<button type="button" class="ai-icon-btn" id="ai-byok-unlock">🔓 Desbloquear</button>` : ""}
          <button type="button" class="ai-icon-btn" id="ai-byok-wipe" style="color:var(--danger);">🗑️ Borrar clave y chats</button>
        </div>
        <div id="ai-byok-msg" style="font-size:0.75rem;color:var(--text-muted);"></div>
      </div>
    `;
    $("ai-byok-model").setAttribute("list", "ai-byok-models-list");
    $("ai-set-close").onclick = () => {
      state.settingsOpen = false;
      ov.classList.remove("open");
    };
    if ($("ai-set-tg-logout")) $("ai-set-tg-logout").onclick = async () => { await logoutTelegram(); renderSettings(); };
    if ($("ai-set-tg-delete")) $("ai-set-tg-delete").onclick = async () => { if (await deleteTelegramData()) renderSettings(); };

    $("ai-byok-provider").onchange = (e) => {
      const p = PRESETS[e.target.value];
      if (p) {
        $("ai-byok-url").value = p.baseUrl;
        $("ai-byok-model").value = p.model;
      }
    };
    $("ai-byok-fetch").onclick = async () => {
      const base = $("ai-byok-url").value.trim().replace(/\/+$/, "").replace(/\/chat\/completions$/i, "");
      const key = $("ai-byok-key").value.trim() || state.byokUnlockedKey;
      if (!base) return;
      try {
        const headers = key ? { Authorization: "Bearer " + key } : {};
        const r = await fetch(base + "/models", { headers });
        const d = await r.json();
        const ids = (d.data || d.models || []).map((x) => x.id || x.name || x).filter(Boolean).sort();
        $("ai-byok-models-list").innerHTML = ids.map((id) => `<option value="${esc(id)}"></option>`).join("");
        $("ai-byok-msg").textContent = `✅ ${ids.length} modelos encontrados.`;
      } catch (err) {
        $("ai-byok-msg").textContent = "Error listando modelos: " + err.message;
      }
    };
    $("ai-byok-save").onclick = async () => {
      const key = $("ai-byok-key").value.trim();
      const pass = $("ai-byok-pass").value;
      const rawUrl = $("ai-byok-url").value.trim();
      if (rawUrl && !/^https:\/\//i.test(rawUrl) && !/^http:\/\/(localhost|127\.0\.0\.1)(:\d+)?(\/|$)/i.test(rawUrl)) {
        $("ai-byok-msg").textContent = "⚠️ Por seguridad, usa HTTPS (o http://localhost para modelos locales).";
        return;
      }
      state.byokConfig.provider = $("ai-byok-provider").value;
      state.byokConfig.baseUrl = rawUrl;
      state.byokConfig.model = $("ai-byok-model").value.trim();

      if (key) {
        state.byokUnlockedKey = key;
        sessionStorage.setItem(BYOK_SESSION_KEY, key);
        if (pass) {
          state.byokConfig.encryptedKey = await encryptSecret(key, pass);
          state.byokConfig.storageMode = "encrypted";
          $("ai-byok-msg").textContent = "✅ Clave cifrada con AES-GCM en tu navegador.";
        } else {
          state.byokConfig.storageMode = "session";
          $("ai-byok-msg").textContent = "✅ Guardada solo para esta sesión (se borra al cerrar la pestaña).";
        }
      } else {
        $("ai-byok-msg").textContent = "✅ Configuración actualizada.";
      }
      saveByokConfig();
      renderSubbar();
    };
    if ($("ai-byok-unlock")) {
      $("ai-byok-unlock").onclick = async () => {
        const pass = $("ai-byok-pass").value;
        try {
          const plain = await decryptSecret(state.byokConfig.encryptedKey, pass);
          state.byokUnlockedKey = plain;
          sessionStorage.setItem(BYOK_SESSION_KEY, plain);
          $("ai-byok-msg").textContent = "🔓 Clave desbloqueada para esta sesión.";
        } catch {
          $("ai-byok-msg").textContent = "❌ Contraseña incorrecta.";
        }
      };
    }
    $("ai-byok-wipe").onclick = () => {
      if (!confirm("¿Borrar tu clave BYOK y todo el historial de chats local?")) return;
      localStorage.removeItem(BYOK_KEY);
      localStorage.removeItem(CHATS_KEY);
      sessionStorage.removeItem(BYOK_SESSION_KEY);
      state.byokUnlockedKey = "";
      state.byokConfig = loadByokConfig();
      state.chats = [];
      state.activeChatId = null;
      renderHistory();
      renderMessages();
      renderSettings();
    };
  }

  /* ---------- Attachments (PDF / Images / Text) ---------- */
  function renderAttBar() {
    const bar = $("ai-att-bar");
    if (!state.attachments.length) {
      bar.style.display = "none";
      bar.innerHTML = "";
      return;
    }
    bar.style.display = "flex";
    bar.innerHTML = state.attachments.map((a) => `
      <span class="ai-att-chip">${a.kind === "image" ? "🖼️" : a.kind === "pdf" ? "📄" : "📝"} ${esc(a.name)}
        <button type="button" class="ai-mini-btn" data-att-del="${esc(a.id)}">✕</button>
      </span>`).join("");
    bar.querySelectorAll("[data-att-del]").forEach((b) => {
      b.onclick = () => {
        state.attachments = state.attachments.filter((x) => x.id !== b.dataset.attDel);
        renderAttBar();
      };
    });
  }

  function compactClientText(name, kind, raw) {
    let s = String(raw || "").replace(/\r\n/g, "\n").replace(/\r/g, "\n");
    const lower = String(name || "").toLowerCase();
    if (lower.endsWith(".json")) {
      try { s = JSON.stringify(JSON.parse(s)); } catch {}
    } else if (lower.endsWith(".html") || lower.endsWith(".htm") || lower.endsWith(".xml")) {
      s = s.replace(/<script[\s\S]*?<\/script>/gi, " ")
           .replace(/<style[\s\S]*?<\/style>/gi, " ")
           .replace(/<[^>]+>/g, "\n");
    }
    const lines = s.split("\n");
    const freq = Object.create(null);
    if (kind === "pdf") {
      for (const ln of lines) {
        const t = ln.replace(/[ \t]+/g, " ").trim();
        if (t.length >= 8 && t.length <= 120) {
          const k = t.toLowerCase();
          freq[k] = (freq[k] || 0) + 1;
        }
      }
    }
    const kept = [];
    for (const ln of lines) {
      let t = ln.replace(/[ \t]+/g, " ").trim();
      if (!t) { kept.push(""); continue; }
      if (/^(?:p[aá]g(?:ina)?\.?\s*\d+(?:\s*(?:de|\/)\s*\d+)?|[-–—]?\s*\d+\s*[-–—]?)$/i.test(t)) continue;
      if (kind === "pdf" && !t.startsWith("[Pág.") && t.length >= 8 && t.length <= 120 && freq[t.toLowerCase()] >= 3) continue;
      if (lower.endsWith(".csv")) t = t.replace(/[,;\t ]+$/, "");
      kept.push(t);
    }
    return kept.join("\n").replace(/\n{3,}/g, "\n\n").trim().slice(0, 26000);
  }

  function compressImageFile(file) {
    return new Promise((resolve, reject) => {
      const fr = new FileReader();
      fr.onerror = reject;
      fr.onload = () => {
        const rawUrl = String(fr.result || "");
        // Keep tiny images untouched.
        if (file.size <= 220 * 1024 || /^image\/gif/i.test(file.type)) {
          resolve(rawUrl);
          return;
        }
        const img = new Image();
        img.onerror = () => resolve(rawUrl);
        img.onload = () => {
          const maxDim = 1400;
          let w = img.naturalWidth || img.width;
          let h = img.naturalHeight || img.height;
          if (!w || !h) { resolve(rawUrl); return; }
          if (w > maxDim || h > maxDim) {
            const scale = maxDim / Math.max(w, h);
            w = Math.round(w * scale);
            h = Math.round(h * scale);
          }
          const canvas = document.createElement("canvas");
          canvas.width = w;
          canvas.height = h;
          const ctx = canvas.getContext("2d");
          if (!ctx) { resolve(rawUrl); return; }
          ctx.fillStyle = "#ffffff";
          ctx.fillRect(0, 0, w, h);
          ctx.drawImage(img, 0, 0, w, h);
          const compressed = canvas.toDataURL("image/jpeg", 0.82);
          resolve(compressed.length < rawUrl.length ? compressed : rawUrl);
        };
        img.src = rawUrl;
      };
      fr.readAsDataURL(file);
    });
  }

  async function addFiles(fileList) {
    for (const file of Array.from(fileList || [])) {
      if (state.attachments.length >= 5) break;
      const id = "a_" + Date.now() + "_" + Math.random().toString(36).slice(2, 6);
      const isImg = /^image\//i.test(file.type) || /\.(png|jpe?g|webp|gif)$/i.test(file.name);
      const isPdf = file.type === "application/pdf" || /\.pdf$/i.test(file.name);
      try {
        if (isImg) {
          const dataUrl = await compressImageFile(file);
          state.attachments.push({ id, name: file.name, kind: "image", dataUrl });
        } else if (isPdf) {
          const pdfjs = await ensurePdfJs();
          const buf = await file.arrayBuffer();
          const pdf = await pdfjs.getDocument({ data: buf }).promise;
          const chunks = [];
          const maxP = Math.min(pdf.numPages, 40);
          for (let p = 1; p <= maxP; p++) {
            const page = await pdf.getPage(p);
            const c = await page.getTextContent();
            chunks.push(`[Pág. ${p}] ` + c.items.map((it) => it.str).join(" "));
          }
          const text = compactClientText(file.name, "pdf", chunks.join("\n\n"));
          state.attachments.push({ id, name: file.name, kind: "pdf", pages: pdf.numPages, text });
        } else {
          const rawTxt = await file.text();
          const text = compactClientText(file.name, "text", rawTxt);
          state.attachments.push({ id, name: file.name, kind: "text", text });
        }
      } catch (err) {
        showToast(`No se pudo adjuntar "${file.name}": ${err.message}`, true);
      }
    }
    renderAttBar();
  }

  /* ---------- Send Message (Portal SSE OR BYOK) ---------- */
  function setGenerating(active) {
    state.generating = active;
    const btn = $("ai-btn-send");
    btn.textContent = active ? "Detener" : "Enviar";
    btn.classList.toggle("stop", active);
  }

  async function sendByok(text, history, prevSummary, ctxObj, attachments, signal) {
    const key = state.byokUnlockedKey;
    const base = (state.byokConfig.baseUrl || "").replace(/\/+$/, "");
    const model = state.byokConfig.model || "";
    if (!base || !model) throw new Error("Configura URL y modelo en Ajustes.");
    if (state.byokConfig.provider !== "ollama" && !key) {
      throw new Error(state.byokConfig.encryptedKey ? "Desbloquea tu clave en Ajustes." : "Introduce tu API Key en Ajustes.");
    }

    const endpoint = /\/chat\/completions$/i.test(base) ? base : `${base}/chat/completions`;
    const headers = { "Content-Type": "application/json" };
    if (key) headers.Authorization = "Bearer " + key;

    const traces = [];
    const sources = [];
    let activeSummary = (prevSummary || "").trim();
    let activeHistory = history;
    let summarized = false;
    let keptRecent = history.length;

    if (history.length > 6) {
      const splitIdx = history.length - 4;
      const older = history.slice(0, splitIdx);
      const recent = history.slice(splitIdx);
      try {
        const sumInput = (activeSummary ? `RESUMEN PREVIO:\n${activeSummary}\n\n` : "") +
          "MENSAJES A RESUMIR:\n" + older.map((m) => `${m.role === "user" ? "U" : "A"}: ${String(m.content || "").slice(0, 1000)}`).join("\n");
        const sRes = await fetch(endpoint, {
          method: "POST",
          headers,
          body: JSON.stringify({
            model,
            temperature: 0.1,
            messages: [
              { role: "system", content: "Resume de forma concisa esta conversación jurídica en español conservando hechos, dudas, leyes/artículos citados y conclusiones. Máximo 180 palabras." },
              { role: "user", content: sumInput },
            ],
          }),
          signal,
        });
        if (sRes.ok) {
          const sData = await sRes.json();
          const sTxt = (sData.choices?.[0]?.message?.content || "").trim();
          if (sTxt) {
            activeSummary = sTxt.slice(0, 2000);
            activeHistory = recent;
            summarized = true;
            keptRecent = recent.length;
            traces.push(`Memoria optimizada (${older.length} mensajes resumidos)`);
          }
        }
      } catch {}
    }

    let ctxText = "";
    try {
      const pr = await fetch("/api/v1/ai/preload", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ context: ctxObj || null, question: text, limit: 4 }),
        signal,
      });
      if (pr.ok) {
        const pb = await pr.json();
        if (pb.contextText) {
          ctxText += pb.contextText + "\n\n";
          traces.push(pb.summary ? `Contexto verificado: ${pb.summary}` : "Artículos relevantes precargados desde SQLite");
        }
        if (Array.isArray(pb.sources)) sources.push(...pb.sources);
      }
    } catch {}

    const attTxt = attachments.filter((a) => a.text).map((a) => `<adjunto nombre="${a.name}">\n${a.text.slice(0, 11000)}\n</adjunto>`).join("\n\n");
    const imgs = attachments.filter((a) => a.kind === "image" && a.dataUrl).map((a) => ({ type: "image_url", image_url: { url: a.dataUrl } }));

    const sys = "Eres Leia, la asistente jurídica de esta web de legislación consolidada del BOE (Derecho español). Fundamenta tus respuestas en los textos recuperados, señala artículos DEROGADOS o sin snapshot histórico, y cita con enlaces relativos (/l/BOE-A-.../bloque#art=num). No inventes artículos ni jurisprudencia.";
    const sumTxt = activeSummary ? `MEMORIA RESUMIDA:\n${activeSummary}\n\n` : "";
    const userStr = `${sumTxt}${ctxText}${attTxt ? attTxt + "\n\n" : ""}CONSULTA:\n${text}`;
    const messages = [
      { role: "system", content: sys },
      ...activeHistory.map((m) => ({ role: m.role, content: String(m.content || "").slice(0, 2000) })),
      { role: "user", content: imgs.length ? [{ type: "text", text: userStr }, ...imgs] : userStr },
    ];

    const res = await fetch(endpoint, {
      method: "POST",
      headers,
      body: JSON.stringify({ model, messages, temperature: 0.1 }),
      signal,
    });
    if (!res.ok) throw new Error(`Proveedor HTTP ${res.status}: ${(await res.text()).slice(0, 180)}`);
    const data = await res.json();
    return {
      reply: data.choices?.[0]?.message?.content || "Sin respuesta.",
      traces,
      sources,
      summary: activeSummary,
      summarized,
      keptRecent,
      followUps: ["Comprobar concordancias y reformas anteriores", "Buscar jurisprudencia aplicable"],
    };
  }

  async function sendPortalStream(payload, signal, onStatus, onDelta) {
    const res = await fetch("/api/v1/ai/chat/stream", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "same-origin",
      body: JSON.stringify(payload),
      signal,
    });
    const ct = (res.headers.get("Content-Type") || "").toLowerCase();
    if (!res.ok || !ct.includes("text/event-stream") || !res.body) {
      let msg = `HTTP ${res.status}`;
      try {
        const d = await res.json();
        if (d.error) msg = d.error;
      } catch {}
      throw new Error(msg);
    }

    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    let finalData = null;

    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      const parts = buffer.split("\n\n");
      buffer = parts.pop() || "";
      for (const block of parts) {
        const line = block.trim();
        if (!line.startsWith("data:")) continue;
        const raw = line.slice(5).trim();
        if (!raw) continue;
        let ev;
        try { ev = JSON.parse(raw); } catch { continue; }
        if (ev.type === "status" && ev.text) onStatus(ev.text);
        else if (ev.type === "delta" && ev.text) onDelta(ev.text);
        else if (ev.type === "error") throw new Error(ev.text || "Error en streaming");
        else if (ev.type === "done") finalData = ev;
      }
    }
    if (!finalData) throw new Error("La respuesta se interrumpió antes de completarse.");
    return finalData;
  }

  async function sendMessage(text, atts) {
    if (state.sourceMode === "portal" && state.me.status !== "approved") {
      renderMessages();
      return;
    }
    const chat = getActiveChat(true);
    const isFirstTurn = chat.messages.length === 0;
    if (isFirstTurn) {
      chat.title = (text || atts[0]?.name || "Consulta").slice(0, 48);
    }
    const summarizedCount = chat.summarizedCount || 0;
    const prevSummary = chat.summary || "";
    const historySnapshot = chat.messages.slice(summarizedCount).map((m) => ({ role: m.role, content: m.content }));
    chat.messages.push({ role: "user", content: text, attachments: atts.map((a) => ({ name: a.name, kind: a.kind })) });
    chat.updatedAt = Date.now();
    chat.expiresAt = Math.max(chat.expiresAt || 0, Date.now() + THIRTY_DAYS_MS);
    saveChats();
    renderHistory();
    renderMessages();

    const box = $("ai-messages");
    const pendingEl = document.createElement("div");
    pendingEl.className = "ai-msg assistant";
    pendingEl.innerHTML = `<div class="ai-msg-bubble"><div class="ai-stream-status" id="ai-stream-status">Consultando base de datos consolidada…</div><div class="ai-md" id="ai-stream-md"></div></div>`;
    box.appendChild(pendingEl);
    box.scrollTop = box.scrollHeight;

    state.abortCtrl = new AbortController();
    setGenerating(true);
    if (state.contextEnabled) {
      state.pageContext = detectPageContext();
      renderContextChip();
    }
    const ctxObj = state.contextEnabled ? state.pageContext : null;

    let streamAcc = "";
    let renderPending = false;
    const scheduleStreamRender = () => {
      if (renderPending) return;
      renderPending = true;
      requestAnimationFrame(() => {
        renderPending = false;
        const mdEl = pendingEl.querySelector("#ai-stream-md");
        if (mdEl) mdEl.innerHTML = renderMarkdown(streamAcc);
        if (box.scrollHeight - box.scrollTop - box.clientHeight < 140) {
          box.scrollTop = box.scrollHeight;
        }
      });
    };

    try {
      await ensureMarked();
      let result;
      if (state.sourceMode === "portal") {
        const payload = {
          chatId: chat.id,
          chatTitle: chat.title || "Consulta",
          summarizedCount,
          message: text,
          history: historySnapshot,
          summary: prevSummary,
          context: ctxObj,
          attachments: atts,
          mode: state.aiMode,
        };
        result = await sendPortalStream(
          payload,
          state.abortCtrl.signal,
          (statusTxt) => {
            const stEl = pendingEl.querySelector("#ai-stream-status");
            if (stEl) stEl.textContent = statusTxt;
          },
          (chunk) => {
            streamAcc += chunk;
            const stEl = pendingEl.querySelector("#ai-stream-status");
            if (stEl) stEl.textContent = "Redactando respuesta…";
            scheduleStreamRender();
          }
        );
        if (result.quota && state.me.user) {
          state.me.user.usedToday = result.quota.used;
          state.me.user.dailyLimit = result.quota.limit;
          renderSubbar();
        }
      } else {
        result = await sendByok(text, historySnapshot, prevSummary, ctxObj, atts, state.abortCtrl.signal);
      }

      if (isFirstTurn && result.suggestedTitle) {
        chat.title = result.suggestedTitle;
      }
      if (result.summarized && result.summary) {
        chat.summary = result.summary;
        const kept = typeof result.keptRecent === "number" ? result.keptRecent : 4;
        chat.summarizedCount = summarizedCount + Math.max(0, historySnapshot.length - kept);
      }

      chat.pending = false;
      chat.pendingError = "";
      chat.messages.push({
        role: "assistant",
        content: result.reply,
        traces: result.traces || [],
        sources: result.sources || [],
        verifiedCitations: result.verifiedCitations || 0,
        unverifiedCitations: result.unverifiedCitations || 0,
        followUps: result.followUps || [],
      });
      chat.updatedAt = Date.now();
      saveChats();
      renderHistory();
      if (state.sourceMode !== "portal" && isCloudSynced()) {
        pushChatToServer(chat);
      }
      renderMessages();
    } catch (err) {
      if (err && err.name === "AbortError") {
        pendingEl.innerHTML = `<div class="ai-msg-bubble"><em>Generación detenida.</em></div>`;
      } else {
        pendingEl.innerHTML = `<div class="ai-msg-bubble" style="color:var(--danger);"><strong>Error:</strong> ${esc(err.message)}</div>`;
      }
    } finally {
      state.abortCtrl = null;
      setGenerating(false);
    }
  }

  /* ---------- Events ---------- */
  function openPanel() {
    state.pageContext = detectPageContext();
    state.contextEnabled = true;
    const inp = $("ai-input");
    const hasDraft = Boolean((inp && inp.value.trim()) || state.attachments.length > 0);
    if (!state.generating && state.editingIdx < 0 && !hasDraft) {
      const cur = state.chats.find((c) => c.id === state.activeChatId);
      const lastTs = cur ? Number(cur.updatedAt || cur.createdAt || 0) : 0;
      const hasMessages = Boolean(cur && Array.isArray(cur.messages) && cur.messages.length > 0);
      if (hasMessages && lastTs > 0 && Date.now() - lastTs > IDLE_NEW_CHAT_MS) {
        const empty = state.chats.find((c) => !Array.isArray(c.messages) || c.messages.length === 0);
        state.activeChatId = empty ? empty.id : null;
        renderMessages();
      }
    }
    state.open = true;
    panel.classList.add("open");
    applyDockedState();
    renderContextChip();
    renderHistory();
    fetchMe();
  }

  function closePanel() {
    state.open = false;
    panel.classList.remove("open");
    applyDockedState();
  }

  fab.onclick = () => (state.open ? closePanel() : openPanel());
  $("ai-btn-close").onclick = closePanel;
  $("ai-btn-dock").onclick = () => {
    state.docked = !state.docked;
    if (state.docked) {
      state.expanded = false;
      panel.classList.remove("expanded");
    }
    localStorage.setItem(DOCK_KEY, state.docked ? "1" : "0");
    applyDockedState();
  };
  $("ai-btn-expand").onclick = () => {
    state.expanded = !state.expanded;
    panel.classList.toggle("expanded", state.expanded);
    applyDockedState();
  };
  $("ai-btn-history").onclick = () => { state.historyOpen = !state.historyOpen; $("ai-history").classList.toggle("open", state.historyOpen); renderHistory(); };
  $("ai-btn-settings").onclick = () => {
    state.settingsOpen = !state.settingsOpen;
    $("ai-settings").classList.toggle("open", state.settingsOpen);
    if (state.settingsOpen) renderSettings();
  };
  function startNewChat() {
    state.activeChatId = null;
    state.editingIdx = -1;
    getActiveChat(true);
    state.historyOpen = false;
    $("ai-history").classList.remove("open");
    renderHistory();
    renderMessages();
    const inp = $("ai-input");
    if (inp) inp.focus();
  }
  $("ai-btn-new-chat").onclick = startNewChat;
  const newChatTopBtn = $("ai-btn-new-chat-top");
  if (newChatTopBtn) newChatTopBtn.onclick = startNewChat;
  $("ai-history-search").oninput = renderHistory;
  $("ai-profile-select").onchange = (e) => { state.aiMode = e.target.value; };
  panel.querySelectorAll(".ai-mode-tab").forEach((b) => {
    b.onclick = () => {
      state.sourceMode = b.dataset.src;
      localStorage.setItem(MODE_KEY, state.sourceMode);
      renderSubbar();
      renderMessages();
    };
  });

  $("ai-btn-attach").onclick = () => $("ai-file-input").click();
  $("ai-file-input").onchange = (e) => { addFiles(e.target.files); e.target.value = ""; };

  const aiMessagesEl = $("ai-messages");
  const scrollBottomBtn = $("ai-scroll-bottom");
  if (aiMessagesEl && scrollBottomBtn) {
    aiMessagesEl.addEventListener("scroll", () => {
      const dist = aiMessagesEl.scrollHeight - aiMessagesEl.scrollTop - aiMessagesEl.clientHeight;
      scrollBottomBtn.hidden = dist < 160;
    }, { passive: true });
    scrollBottomBtn.onclick = () => {
      aiMessagesEl.scrollTo({ top: aiMessagesEl.scrollHeight, behavior: "smooth" });
    };
  }

  const aiMain = $("ai-main");
  const dropOv = $("ai-drop-overlay");
  aiMain.addEventListener("dragover", (e) => { e.preventDefault(); dropOv.classList.add("active"); });
  aiMain.addEventListener("dragleave", (e) => { if (!aiMain.contains(e.relatedTarget)) dropOv.classList.remove("active"); });
  aiMain.addEventListener("drop", (e) => { e.preventDefault(); dropOv.classList.remove("active"); addFiles(e.dataTransfer?.files); });

  const inputEl = $("ai-input");
  const syncInputHeight = () => {
    inputEl.style.height = "auto";
    const h = Math.min(inputEl.scrollHeight, 120);
    inputEl.style.height = (inputEl.value ? h : 38) + "px";
    inputEl.style.overflowY = inputEl.scrollHeight > 120 ? "auto" : "hidden";
  };
  inputEl.addEventListener("input", syncInputHeight);
  syncInputHeight();
  inputEl.addEventListener("paste", (e) => {
    const imgs = Array.from(e.clipboardData?.items || [])
      .filter((it) => it.kind === "file" && /^image\//i.test(it.type))
      .map((it) => it.getAsFile()).filter(Boolean);
    if (imgs.length) { e.preventDefault(); addFiles(imgs); }
  });
  inputEl.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      $("ai-btn-send").click();
    }
  });

  $("ai-btn-send").onclick = () => {
    if (state.generating) {
      state.abortCtrl?.abort();
      return;
    }
    const txt = inputEl.value.trim();
    const atts = [...state.attachments];
    if (!txt && !atts.length) return;
    inputEl.value = "";
    syncInputHeight();
    state.attachments = [];
    renderAttBar();
    sendMessage(txt || "Analiza los archivos adjuntos.", atts);
  };

  function togglePanel() {
    if (state.open) {
      closePanel();
    } else {
      openPanel();
    }
  }

  function refreshContext() {
    state.hasUserScrolled = false;
    state.contextEnabled = true;
    state.pageContext = detectPageContext();
    renderContextChip();
  }

  let scrollCtxTimer = null;
  window.addEventListener("scroll", () => {
    state.hasUserScrolled = true;
    if (!state.open || !state.contextEnabled) return;
    clearTimeout(scrollCtxTimer);
    scrollCtxTimer = setTimeout(() => {
      const next = detectPageContext();
      if (next.artSlug !== (state.pageContext && state.pageContext.artSlug)) {
        state.pageContext = next;
        renderContextChip();
      }
    }, 220);
  }, { passive: true });
  window.addEventListener("hashchange", () => {
    state.hasUserScrolled = false;
    if (state.open && state.contextEnabled) refreshContext();
  });
  window.addEventListener("resize", () => {
    if (state.open) applyDockedState();
  });
  document.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "j") {
      e.preventDefault();
      togglePanel();
      if (state.open) setTimeout(() => inputEl.focus(), 120);
      return;
    }
    if (e.key === "Escape" && state.open) {
      if (state.settingsOpen) {
        state.settingsOpen = false;
        $("ai-settings").classList.remove("open");
      } else if (state.historyOpen) {
        state.historyOpen = false;
        $("ai-history").classList.remove("open");
      } else {
        closePanel();
      }
    }
  });

  window.LEX_AI = {
    open: openPanel,
    toggle: togglePanel,
    close: closePanel,
    onNavigate: refreshContext,
    refreshAuth: fetchMe,
    isOpen: () => state.open,
  };

  renderSubbar();
})();

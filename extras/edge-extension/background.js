// Service worker de la extensión Edge para leyesserver.
// Gestiona la vinculación por sesión, la subida sin CORS de PDFs y el modo
// «Autopiloto» en una ÚNICA ventana dedicada de Edge (nunca toca tus otras
// ventanas ni pestañas). Si aparece una verificación/CAPTCHA visible, NO cierra
// ni cancela la sesión: se pausa, enfoca la ventana dedicada y espera a que
// pulses «Seguir».

const CENDOJ_SEARCH_URL = "https://www.poderjudicial.es/search/indexAN.jsp";
const ALARM_NAME = "leyesserver_autopilot_tick";
const BATCH_SIZE = 100;

let apBusy = false;
let apStopRequested = false;
let swHeartbeatTimer = null;

function startKeepAliveHeartbeat() {
  setKeepAwake(true);
  if (swHeartbeatTimer) return;
  // Mantiene vivo el service worker de Edge MV3 y reafirma chrome.power cada 15s
  // para evitar que se duerma a mitad de una descarga y que Windows suspenda el PC.
  swHeartbeatTimer = setInterval(() => {
    setKeepAwake(true);
    try {
      chrome.runtime.getPlatformInfo(() => {});
    } catch {
      // ignore
    }
    chrome.storage.local.set({ autopilotLastHeartbeat: Date.now() }).catch(() => {});
  }, 15000);
}

function stopKeepAliveHeartbeat() {
  if (swHeartbeatTimer) {
    clearInterval(swHeartbeatTimer);
    swHeartbeatTimer = null;
  }
  setKeepAwake(false);
}

async function fetchWithTimeout(url, options = {}, timeoutMs = 25000) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    return await fetch(url, { ...options, signal: controller.signal });
  } catch (err) {
    if (err && err.name === "AbortError") {
      throw new Error(`Tiempo de espera agotado (${Math.round(timeoutMs / 1000)}s)`);
    }
    throw err;
  } finally {
    clearTimeout(timer);
  }
}

async function getSession() {
  return await chrome.storage.local.get([
    "serverUrl",
    "token",
    "expiresAt",
    "nextDate",
    "delayMinSec",
    "delayMaxSec",
    "autopilotEnabled",
    "autopilotState",
    "autopilotMessage",
    "autopilotLastHeartbeat",
    "autopilotWindowId",
    "autopilotTabId",
    "autopilotFecha",
    "autopilotPage",
    "autopilotUploaded",
    "autopilotBatchTarget",
    "autopilotUnlimited",
    "autopilotSkipped",
    "autopilotErrors",
    "autopilotFound",
    "autopilotRemaining",
  ]);
}

async function setAutopilot(patch) {
  await chrome.storage.local.set(patch);
}

function normalizeUrl(raw) {
  const cleaned = (raw || "").trim().replace(/\/+$/, "");
  if (!cleaned) return "";
  let parsed;
  try {
    parsed = new URL(cleaned);
  } catch {
    throw new Error("URL del servidor no válida.");
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("La URL del servidor debe empezar por https:// o http://.");
  }
  return cleaned;
}

function isAllowedHttpUrl(raw) {
  try {
    const parsed = new URL(raw);
    return parsed.protocol === "http:" || parsed.protocol === "https:";
  } catch {
    return false;
  }
}

function setKeepAwake(active) {
  if (!chrome.power) return;
  if (active) {
    // Nivel "system": evita la suspensión mientras trabaja sin forzar la pantalla.
    chrome.power.requestKeepAwake("system");
  } else {
    chrome.power.releaseKeepAwake();
  }
}

function authHeaders(token, extra = {}) {
  return {
    ...extra,
    Authorization: `Bearer ${token}`,
  };
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

function sleepRandom(minSec, maxSec) {
  const low = Math.max(1, Number(minSec) || 4);
  const high = Math.max(low, Number(maxSec) || 8);
  return sleep((low + Math.random() * (high - low)) * 1000);
}

if (chrome.runtime.onSuspend) {
  chrome.runtime.onSuspend.addListener(() => stopKeepAliveHeartbeat());
}

// Si cierras manualmente la ventana dedicada, el autopiloto se detiene limpio.
chrome.windows.onRemoved.addListener(async (winId) => {
  const s = await getSession();
  if (s.autopilotWindowId && s.autopilotWindowId === winId) {
    apStopRequested = true;
    stopKeepAliveHeartbeat();
    await setAutopilot({
      autopilotWindowId: null,
      autopilotTabId: null,
      autopilotState: s.autopilotEnabled ? "idle" : "off",
      autopilotMessage: "Ventana dedicada cerrada por ti.",
    });
  }
});

chrome.alarms.onAlarm.addListener(async (alarm) => {
  if (alarm.name !== ALARM_NAME) return;
  const s = await getSession();
  if (!s.autopilotEnabled || !s.token || !s.serverUrl) return;
  if (s.autopilotState === "paused_captcha" || s.autopilotState === "paused_limit") return;
  if (apBusy) {
    // Si el service worker se reinició mientras estaba en "working", reanudar tras >90s sin latido.
    const stale = Date.now() - (Number(s.autopilotLastHeartbeat) || 0) > 90000;
    if (!stale) return;
    apBusy = false;
  }
  runAutopilotCycle(s.autopilotState === "working").catch(() => {});
});

async function apiNextTask(serverUrl, token) {
  const res = await fetchWithTimeout(
    `${serverUrl}/api/v1/internal/cendoj/next?client=edge`,
    { headers: authHeaders(token) },
    15000
  );
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

async function apiCheckExisting(serverUrl, token, items) {
  const res = await fetchWithTimeout(
    `${serverUrl}/api/v1/internal/cendoj/check`,
    {
      method: "POST",
      headers: authHeaders(token, { "Content-Type": "application/json" }),
      body: JSON.stringify({ items: items || [] }),
    },
    15000
  );
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

async function isRealPdfBlob(blob) {
  if (!blob || blob.size < 500) return false;
  const buf = new Uint8Array(await blob.slice(0, 5).arrayBuffer());
  return (
    buf[0] === 0x25 && // %
    buf[1] === 0x50 && // P
    buf[2] === 0x44 && // D
    buf[3] === 0x46 && // F
    buf[4] === 0x2d    // -
  );
}

function findPdfLinkInHtml(htmlText, baseUrl) {
  const patterns = [
    /<object[^>]+data\s*=\s*["']([^"']*accessToPDF[^"']*)["']/i,
    /<embed[^>]+src\s*=\s*["']([^"']*accessToPDF[^"']*)["']/i,
    /<a[^>]+href\s*=\s*["']([^"']*accessToPDF[^"']*)["']/i,
    /<iframe[^>]+src\s*=\s*["']([^"']*accessToPDF[^"']*)["']/i,
    /href\s*=\s*["']([^"']*(?:\.pdf|download[^"']*|descarg[^"']*)[^"']*)["']/i,
  ];
  for (const re of patterns) {
    const m = re.exec(htmlText);
    if (!m || !m[1]) continue;
    const raw = m[1].replace(/&amp;/g, "&").trim();
    try {
      const resolved = new URL(raw, baseUrl).href;
      if (isAllowedHttpUrl(resolved) && resolved !== baseUrl) {
        return resolved;
      }
    } catch {
      continue;
    }
  }
  return null;
}

async function fetchRealPdfBlob(pdfUrl, allowFollowHtml = true) {
  const pdfRes = await fetchWithTimeout(pdfUrl, { credentials: "include" }, 25000);
  if (!pdfRes.ok) {
    throw new Error(`Descarga CENDOJ HTTP ${pdfRes.status}`);
  }
  const ctype = (pdfRes.headers.get("content-type") || "").toLowerCase();
  const blob = await pdfRes.blob();
  if (await isRealPdfBlob(blob)) {
    return blob;
  }
  if (allowFollowHtml && (ctype.includes("text/html") || !ctype)) {
    const htmlText = await blob.text();
    const nested = findPdfLinkInHtml(htmlText, pdfRes.url || pdfUrl);
    if (nested) {
      return await fetchRealPdfBlob(nested, false);
    }
  }
  throw new Error(
    `El enlace no devolvió un PDF real (${ctype || "tipo desconocido"}) — no se encontró accessToPDF dentro.`
  );
}

function base64ToUint8Array(b64) {
  const binary = atob(b64);
  const len = binary.length;
  const bytes = new Uint8Array(len);
  for (let i = 0; i < len; i++) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

// Ejecuta fetch() DENTRO del contexto de la pestaña de poderjudicial.es para que
// Edge envíe Referer, Sec-Fetch-Site: same-origin y las cookies reales de la sesión
// (evita el HTTP 403 que CENDOJ devuelve a las peticiones originadas desde chrome-extension://).
async function fetchPdfBytesInPageContext(searchTabId, targetUrl) {
  if (!searchTabId || !isAllowedHttpUrl(targetUrl)) return null;
  const [{ result }] = await chrome.scripting.executeScript({
    target: { tabId: searchTabId },
    func: async (url) => {
      const findAccessUrl = (html, base) => {
        const patterns = [
          /<object[^>]+data\s*=\s*["']([^"']*accessToPDF[^"']*)["']/i,
          /<embed[^>]+src\s*=\s*["']([^"']*accessToPDF[^"']*)["']/i,
          /<a[^>]+href\s*=\s*["']([^"']*accessToPDF[^"']*)["']/i,
          /<iframe[^>]+src\s*=\s*["']([^"']*accessToPDF[^"']*)["']/i,
          /href\s*=\s*["']([^"']*(?:\.pdf|download[^"']*|descarg[^"']*)[^"']*)["']/i,
        ];
        for (const re of patterns) {
          const m = re.exec(html);
          if (m && m[1]) {
            const raw = m[1].replace(/&amp;/g, "&").trim();
            try {
              const resolved = new URL(raw, base).href;
              if (resolved !== base && /^https?:\/\//i.test(resolved)) return resolved;
            } catch {}
          }
        }
        return null;
      };

      const fetchOne = async (u, followHtml) => {
        const controller = new AbortController();
        const timer = setTimeout(() => controller.abort(), 25000);
        try {
          const res = await fetch(u, {
            credentials: "same-origin",
            headers: { Accept: "application/pdf,text/html,*/*" },
            signal: controller.signal,
          });
          if (!res.ok) {
            return { ok: false, error: `HTTP ${res.status}`, status: res.status };
          }
          const buf = new Uint8Array(await res.arrayBuffer());
          const isPdf =
            buf.length >= 500 &&
            buf[0] === 0x25 &&
            buf[1] === 0x50 &&
            buf[2] === 0x44 &&
            buf[3] === 0x46 &&
            buf[4] === 0x2d;
          if (isPdf) {
            let binary = "";
            const chunkSize = 0x8000;
            for (let i = 0; i < buf.length; i += chunkSize) {
              binary += String.fromCharCode.apply(null, buf.subarray(i, i + chunkSize));
            }
            return { ok: true, b64: btoa(binary), size: buf.length };
          }
          const ctype = (res.headers.get("content-type") || "").toLowerCase();
          if (followHtml && (ctype.includes("text/html") || !ctype)) {
            const html = new TextDecoder("utf-8").decode(buf);
            const nested = findAccessUrl(html, res.url || u);
            if (nested) {
              return await fetchOne(nested, false);
            }
          }
          return { ok: false, error: `No es PDF (${ctype || "desconocido"})` };
        } catch (err) {
          return { ok: false, error: err?.name === "AbortError" ? "Timeout 25s" : String(err) };
        } finally {
          clearTimeout(timer);
        }
      };

      return await fetchOne(url, true);
    },
    args: [targetUrl],
  });

  if (result && result.ok && result.b64) {
    return new Blob([base64ToUint8Array(result.b64)], { type: "application/pdf" });
  }
  if (result && result.error) {
    throw new Error(`Descarga CENDOJ (same-origin): ${result.error}`);
  }
  return null;
}

// Abre cada documento en una pestaña temporal dentro de la MISMA ventana dedicada
// de Edge (más natural, usa la sesión real del navegador y evita bloqueos JS),
// resuelve la URL real de accessToPDF, descarga los bytes vía same-origin y cierra la pestaña.
async function fetchPdfBlobViaDedicatedTab(windowId, searchTabId, containerUrl) {
  if (!isAllowedHttpUrl(containerUrl)) {
    throw new Error("Enlace no válido (solo se permiten URLs http/https).");
  }
  // 1. Intento directo same-origin desde la pestaña de resultados (sin 403 ni archivos en disco)
  try {
    const directBlob = await fetchPdfBytesInPageContext(searchTabId, containerUrl);
    if (directBlob) return directBlob;
  } catch {
    // Si falló, abrimos la pestaña temporal del documento para obtener sesión/URL real.
  }

  // 2. Abrir en pestaña temporal dentro de la misma ventana dedicada
  let docTab = null;
  try {
    docTab = await chrome.tabs.create({
      windowId,
      url: containerUrl,
      active: false,
    });
    await waitForTabComplete(docTab.id, 25000);
    await sleep(600);

    let realUrl = containerUrl;
    try {
      const [{ result }] = await chrome.scripting.executeScript({
        target: { tabId: docTab.id },
        func: () => {
          const el = document.querySelector(
            'object[data*="accessToPDF"], embed[src*="accessToPDF"], a[href*="accessToPDF"], iframe[src*="accessToPDF"]'
          );
          if (!el) return null;
          const raw = el.getAttribute("data") || el.getAttribute("src") || el.getAttribute("href");
          return raw ? new URL(raw, location.href).href : null;
        },
      });
      if (result && isAllowedHttpUrl(result)) {
        realUrl = result;
      }
    } catch {
      // Si la pestaña ya renderizó el PDF nativo, usamos realUrl desde la pestaña de resultados.
    }

    const blobFromPage = await fetchPdfBytesInPageContext(searchTabId, realUrl);
    if (blobFromPage) return blobFromPage;
    return await fetchRealPdfBlob(realUrl, true);
  } finally {
    if (docTab && docTab.id) {
      try {
        await chrome.tabs.remove(docTab.id);
      } catch {
        // ignore
      }
    }
  }
}

async function apiUploadPdfBlob(serverUrl, token, blob, filename) {
  const safeName = (filename || "sentencia.pdf").replace(/[^\w.-]+/g, "_");
  const fd = new FormData();
  fd.append("pdf", blob, safeName.endsWith(".pdf") ? safeName : `${safeName}.pdf`);

  const upRes = await fetchWithTimeout(
    `${serverUrl}/api/v1/internal/cendoj/ingest`,
    {
      method: "POST",
      headers: authHeaders(token),
      body: fd,
    },
    60000
  );
  const upData = await upRes.json().catch(() => ({}));
  if (!upRes.ok) {
    throw new Error(upData.error || `Subida HTTP ${upRes.status}`);
  }
  return upData;
}

async function apiUploadPdfUrl(serverUrl, token, pdfUrl, filename) {
  if (!isAllowedHttpUrl(pdfUrl)) {
    throw new Error("Enlace no válido (solo se permiten URLs http/https).");
  }
  const blob = await fetchRealPdfBlob(pdfUrl, true);
  return await apiUploadPdfBlob(serverUrl, token, blob, filename);
}

async function apiReportProgress(serverUrl, token, payload) {
  await fetchWithTimeout(
    `${serverUrl}/api/v1/internal/cendoj/progress`,
    {
      method: "POST",
      headers: authHeaders(token, { "Content-Type": "application/json" }),
      body: JSON.stringify(payload || {}),
    },
    15000
  ).catch(() => {});
}

async function ensureDedicatedWindow(existingWinId, existingTabId) {
  if (existingWinId && existingTabId) {
    try {
      const tab = await chrome.tabs.get(existingTabId);
      if (tab && tab.windowId === existingWinId) {
        return { windowId: existingWinId, tabId: existingTabId, created: false };
      }
    } catch {
      // La ventana o pestaña dedicada ya no existe; crearemos una nueva.
    }
  }
  const win = await chrome.windows.create({
    url: CENDOJ_SEARCH_URL,
    focused: false,
    type: "normal",
    width: 1120,
    height: 820,
  });
  const tabId = win.tabs && win.tabs[0] ? win.tabs[0].id : null;
  if (!tabId) throw new Error("No se pudo abrir la ventana dedicada de Edge.");
  await setAutopilot({ autopilotWindowId: win.id, autopilotTabId: tabId });
  await waitForTabComplete(tabId, 30000);
  return { windowId: win.id, tabId, created: true };
}

async function waitForTabComplete(tabId, timeoutMs = 30000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const tab = await chrome.tabs.get(tabId);
      if (tab.status === "complete") {
        await sleep(800);
        return;
      }
    } catch {
      return;
    }
    await sleep(400);
  }
}

async function injectContent(tabId) {
  await chrome.scripting.executeScript({
    target: { tabId },
    files: ["content.js"],
  });
}

async function execInTab(tabId, fn, args = []) {
  await injectContent(tabId);
  const [{ result }] = await chrome.scripting.executeScript({
    target: { tabId },
    func: fn,
    args,
  });
  return result;
}

async function pauseForCaptcha(windowId, reason) {
  // NO cerramos la ventana ni cancelamos la tarea: enfocamos la ventana
  // dedicada para que tú resuelvas la verificación y pulses «Seguir».
  stopKeepAliveHeartbeat();
  await setAutopilot({
    autopilotState: "paused_captcha",
    autopilotMessage: reason,
  });
  if (windowId) {
    try {
      await chrome.windows.update(windowId, { focused: true });
    } catch {
      // Ignorar si la ventana fue cerrada.
    }
  }
}

async function waitForResultsReady(tabId, timeoutMs = 45000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const st = await execInTab(tabId, () => window.__leyesserverCendoj.getResultsState());
      if (st && (st.state === "blocked" || st.state === "ready" || st.state === "empty")) {
        return st;
      }
    } catch {
      // Puede estar recargando la pestaña; reintentar.
    }
    await sleep(700);
  }
  return { state: "timeout" };
}

async function advanceCendojPage(tabId, targetPage) {
  // CENDOJ pagina mediante la función JS goToPage('jurisprudencia', target)
  // (verificado en ComputingVictor/MCP-CENDOJ). Ejecutamos en world:"MAIN" solo
  // para invocar el paginador nativo de la propia página dentro de la ventana dedicada.
  let jumped = false;
  try {
    const [{ result }] = await chrome.scripting.executeScript({
      target: { tabId },
      world: "MAIN",
      func: (target) => {
        if (typeof window.goToPage === "function") {
          window.goToPage("jurisprudencia", target);
          return true;
        }
        return false;
      },
      args: [targetPage],
    });
    jumped = Boolean(result);
  } catch {
    jumped = false;
  }
  if (!jumped) {
    const fb = await execInTab(tabId, (t) => window.__leyesserverCendoj.triggerGotopageInput(t), [targetPage]);
    if (fb && fb.blocked) return { blocked: true, error: fb.error };
    if (!fb || !fb.moved) return { moved: false };
  }
  await sleep(1000);
  const st = await waitForResultsReady(tabId, 30000);
  if (st.state === "blocked") return { blocked: true, error: st.error };
  const currentPage = await execInTab(tabId, () => window.__leyesserverCendoj.getCurrentPageNumber());
  if (currentPage !== targetPage) {
    return { moved: false };
  }
  return { moved: true };
}

async function runAutopilotCycle(isResume = false) {
  if (apBusy) return;
  apBusy = true;
  apStopRequested = false;

  try {
    const s = await getSession();
    if (!s.autopilotEnabled || !s.token || !s.serverUrl) {
      await setAutopilot({ autopilotState: "off", autopilotMessage: "Autopiloto desactivado." });
      return;
    }

    let fecha = s.autopilotFecha || "";
    let pageNum = Number(s.autopilotPage) || 1;
    let uploaded = Number(s.autopilotUploaded) || 0;
    let batchTarget = Number(s.autopilotBatchTarget) || BATCH_SIZE;
    let skipped = Number(s.autopilotSkipped) || 0;
    let errors = Number(s.autopilotErrors) || 0;
    let found = Number(s.autopilotFound) || 0;
    let delayMin = Number(s.delayMinSec) || 4;
    let delayMax = Number(s.delayMaxSec) || 8;
    let jurisdicciones = "";

    if (!isResume || !fecha) {
      await setAutopilot({ autopilotState: "checking", autopilotMessage: "Consultando cola CENDOJ en el servidor…" });
      const task = await apiNextTask(s.serverUrl, s.token);
      if (!task || !task.active) {
        await setAutopilot({
          autopilotState: "idle",
          autopilotMessage: `En espera (${(task && task.reason) || "sin tareas"}).`,
        });
        return;
      }
      fecha = task.fecha;
      pageNum = Math.max(1, Number(task.ultimaPagina) || 1);
      uploaded = 0;
      batchTarget = s.autopilotUnlimited ? 999999 : BATCH_SIZE;
      skipped = 0;
      errors = 0;
      found = 0;
      delayMin = Number(task.delayMinSec) || 4;
      delayMax = Number(task.delayMaxSec) || 8;
      jurisdicciones = task.jurisdicciones || "";
      await setAutopilot({
        nextDate: fecha,
        delayMinSec: delayMin,
        delayMaxSec: delayMax,
        autopilotFecha: fecha,
        autopilotPage: pageNum,
        autopilotUploaded: uploaded,
        autopilotBatchTarget: batchTarget,
        autopilotSkipped: skipped,
        autopilotErrors: errors,
        autopilotFound: found,
      });
    }

    startKeepAliveHeartbeat();

    const { windowId, tabId } = await ensureDedicatedWindow(s.autopilotWindowId, s.autopilotTabId);
    if (apStopRequested) return;

    await setAutopilot({ autopilotState: "working", autopilotMessage: `Abriendo CENDOJ para ${fecha}…` });
    await execInTab(tabId, () => window.__leyesserverCendoj.acceptLegalNotice());
    await sleep(600);

    const checkNow = await execInTab(tabId, () => window.__leyesserverCendoj.detectVisibleCheck());
    if (checkNow) {
      await pauseForCaptcha(windowId, checkNow);
      return;
    }

    const onForm = await execInTab(tabId, () => window.__leyesserverCendoj.hasSearchForm());
    const initialScan = await execInTab(tabId, () => window.__leyesserverCendoj.scanPdfLinks());
    const hasResultsAlready = Boolean(initialScan && initialScan.ok && (initialScan.items || []).length > 0);

    if (onForm && (!isResume || !hasResultsAlready)) {
      await setAutopilot({ autopilotMessage: `Buscando ${fecha} en la ventana dedicada…` });
      const fill = await execInTab(tabId, (d) => window.__leyesserverCendoj.fillDateInputs(d), [fecha]);
      if (!fill || !fill.ok) {
        await pauseForCaptcha(windowId, (fill && fill.error) || "No se encontraron campos de fecha.");
        return;
      }
      if (jurisdicciones) {
        await execInTab(tabId, (j) => window.__leyesserverCendoj.selectJurisdictions(j), [jurisdicciones]);
      }
      const sub = await execInTab(tabId, () => window.__leyesserverCendoj.submitSearch());
      if (!sub || !sub.ok) {
        await pauseForCaptcha(windowId, (sub && sub.error) || "No se encontró el botón Buscar.");
        return;
      }
      const waitRes = await waitForResultsReady(tabId, 45000);
      if (waitRes.state === "blocked") {
        await pauseForCaptcha(windowId, waitRes.error);
        return;
      }
      if (waitRes.state === "empty") {
        await apiReportProgress(s.serverUrl, s.token, {
          fecha,
          estado: "sin_resultados",
          totalEncontradas: 0,
          totalDescargadas: 0,
          ultimaPagina: 0,
        });
        await setAutopilot({
          autopilotState: "idle",
          autopilotFecha: "",
          autopilotMessage: `${fecha}: sin resultados.`,
        });
        try {
          await chrome.windows.remove(windowId);
        } catch {
          // ignore
        }
        return;
      }
      // Si retomamos en una página > 1, saltamos directo con goToPage()
      if (pageNum > 1) {
        await setAutopilot({ autopilotMessage: `${fecha}: saltando a página ${pageNum}…` });
        await advanceCendojPage(tabId, pageNum);
      }
    }

    // Bucle de páginas de resultados dentro de la ventana dedicada.
    while (!apStopRequested && uploaded < batchTarget) {
      const scan = await execInTab(tabId, () => window.__leyesserverCendoj.scanPdfLinks());
      if (scan && scan.blocked) {
        await pauseForCaptcha(windowId, scan.error);
        return;
      }
      const items = (scan && scan.items) || [];
      if (items.length === 0 && pageNum === 1) {
        await apiReportProgress(s.serverUrl, s.token, {
          fecha,
          estado: "sin_resultados",
          totalEncontradas: 0,
          totalDescargadas: 0,
          ultimaPagina: 0,
        });
        await setAutopilot({
          autopilotState: "idle",
          autopilotFecha: "",
          autopilotMessage: `${fecha}: sin resultados.`,
        });
        try {
          await chrome.windows.remove(windowId);
        } catch {
          // ignore
        }
        return;
      }

      const hudSafe = (info) =>
        execInTab(tabId, (data) => window.__leyesserverCendoj.updateHud(data), [info]).catch(() => {});
      const markSafe = (key, status, label) =>
        execInTab(tabId, (k, st, lbl) => window.__leyesserverCendoj.markCard(k, st, lbl), [key, status, label]).catch(() => {});

      found = Math.max(found, Number(scan.total) || items.length);
      const totalPages = Math.max(pageNum, Math.ceil(found / Math.max(1, items.length)));
      await hudSafe({
        title: `leyesserver · ${fecha}`,
        detail: `Consultando al servidor qué omitir en pág. ${pageNum}/${totalPages}…`,
        done: 0,
        total: items.length,
        remainingText: `Total del día: ~${found} · Tanda: ${uploaded}/${batchTarget}`,
        tone: "info",
      });
      for (const it of items) {
        await markSafe(it.key, "checking", "🔎 Consultando servidor…");
      }

      const check = await apiCheckExisting(
        s.serverUrl,
        s.token,
        items.map((it) => ({ key: it.key, ecli: it.ecli, roj: it.roj }))
      );
      const skipSet = new Set(check.skip || []);
      skipped += skipSet.size;
      for (const it of items) {
        if (skipSet.has(it.key)) {
          await markSafe(it.key, "skipped", "⏭ Ya en el servidor");
        }
      }
      const pending = items.filter((it) => !skipSet.has(it.key));
      let lastConfirmText = "";
      let activeUploads = [];

      const launchUpload = (item, blob, idx) => {
        const labelShort = item.ecli || item.roj || item.filename;
        const p = (async () => {
          try {
            await markSafe(item.key, "uploading", "⬆ Subiendo en segundo plano…");
            const serverRes = await apiUploadPdfBlob(s.serverUrl, s.token, blob, item.filename);
            uploaded++;
            const vin = Number(serverRes && serverRes.vinculos) || 0;
            const hora = (serverRes && serverRes.confirmedAt) || "";
            const idOk = (serverRes && (serverRes.ecli || serverRes.id)) || labelShort;
            lastConfirmText = `✓ Confirmada ${hora}: ${idOk} (${vin} vínculos)`;
            await markSafe(item.key, "ok", `✓ Guardada en server (${vin} vínculos)`);
            await hudSafe({
              title: `leyesserver · ${fecha} (pág. ${pageNum}/${totalPages})`,
              detail: `Última confirmada: ${idOk}`,
              done: idx + 1,
              total: pending.length,
              remainingText: `Faltan ${Math.max(0, pending.length - (idx + 1))} en pág. · ${Math.max(0, batchTarget - uploaded)} en tanda · ${skipSet.size} omitidas`,
              confirmedText: lastConfirmText,
              tone: "ok",
            });
            await setAutopilot({
              autopilotUploaded: uploaded,
              autopilotMessage: lastConfirmText,
            });
          } catch (err) {
            errors++;
            const errMsg = err?.message || String(err);
            await markSafe(item.key, "error", `✗ ${errMsg.slice(0, 70)}`);
            lastConfirmText = `✗ Error en ${labelShort}: ${errMsg.slice(0, 80)}`;
            await hudSafe({
              title: `leyesserver · ${fecha} (pág. ${pageNum}/${totalPages})`,
              detail: `Error en: ${labelShort}`,
              done: idx + 1,
              total: pending.length,
              remainingText: `Faltan ${Math.max(0, pending.length - (idx + 1))} en pág. · ${errors} error(es)`,
              confirmedText: lastConfirmText,
              tone: "error",
            });
            await setAutopilot({
              autopilotErrors: errors,
              autopilotMessage: lastConfirmText,
            });
          }
        })();
        activeUploads.push(p);
      };

      for (let i = 0; i < pending.length; i++) {
        if (apStopRequested || uploaded >= batchTarget) break;
        const it = pending[i];
        const remOnPage = pending.length - i;
        const remInBatch = Math.max(0, batchTarget - uploaded);
        const labelShort = it.ecli || it.roj || it.filename;

        await markSafe(it.key, "downloading", "🗂 Abriendo pestaña y bajando PDF…");
        await hudSafe({
          title: `leyesserver · ${fecha} (pág. ${pageNum}/${totalPages})`,
          detail: `Abriendo pestaña: ${labelShort}`,
          done: i,
          total: pending.length,
          remainingText: `Faltan ${remOnPage} en esta pág. · ${remInBatch} en tanda · ${skipSet.size} omitidas`,
          confirmedText: lastConfirmText,
          tone: "info",
        });
        await setAutopilot({
          autopilotState: "working",
          autopilotUploaded: uploaded,
          autopilotSkipped: skipped,
          autopilotErrors: errors,
          autopilotFound: found,
          autopilotPage: pageNum,
          autopilotLastHeartbeat: Date.now(),
          autopilotMessage: `${fecha} pág. ${pageNum}/${totalPages}: ${i + 1}/${pending.length} (abriendo pestaña · ${remOnPage} rest.)…`,
        });

        try {
          const blob = await fetchPdfBlobViaDedicatedTab(windowId, tabId, it.url);
          // Disparamos la subida al servidor en paralelo mientras pasamos a la siguiente pestaña
          launchUpload(it, blob, i);
        } catch (err) {
          errors++;
          const errMsg = err?.message || String(err);
          await markSafe(it.key, "error", `✗ ${errMsg.slice(0, 70)}`);
          lastConfirmText = `✗ Error en ${labelShort}: ${errMsg.slice(0, 80)}`;
          await hudSafe({
            title: `leyesserver · ${fecha} (pág. ${pageNum}/${totalPages})`,
            detail: `Error abriendo: ${labelShort}`,
            done: i + 1,
            total: pending.length,
            remainingText: `Faltan ${Math.max(0, pending.length - (i + 1))} en pág. · ${errors} error(es)`,
            confirmedText: lastConfirmText,
            tone: "error",
          });
          await setAutopilot({
            autopilotErrors: errors,
            autopilotMessage: lastConfirmText,
          });
        }

        // Evita acumular más de 2 subidas simultáneas
        if (activeUploads.length >= 2) {
          await Promise.allSettled(activeUploads.splice(0, 1));
        }

        if (i < pending.length - 1 && !apStopRequested && uploaded < batchTarget) {
          await sleepRandom(delayMin, delayMax);
        }
      }

      // Esperar a que terminen las subidas en vuelo de esta página antes de pasar de página
      if (activeUploads.length > 0) {
        await Promise.allSettled(activeUploads);
      }

      await apiReportProgress(s.serverUrl, s.token, {
        fecha,
        estado: "en_curso",
        totalEncontradas: found,
        totalDescargadas: uploaded,
        ultimaPagina: pageNum,
      });

      if (!s.autopilotUnlimited && uploaded >= batchTarget) {
        stopKeepAliveHeartbeat();
        await setAutopilot({
          autopilotState: "paused_limit",
          autopilotUploaded: uploaded,
          autopilotSkipped: skipped,
          autopilotErrors: errors,
          autopilotMessage: `Lote completado (${uploaded} subidas, ${skipped} omitidas en ${fecha}). ¿Sigo (+${BATCH_SIZE}), sin límite o paro?`,
        });
        return;
      }

      const nextPage = pageNum + 1;
      await setAutopilot({ autopilotMessage: `${fecha}: cargando página ${nextPage}…` });
      const adv = await advanceCendojPage(tabId, nextPage);
      if (adv.blocked) {
        await pauseForCaptcha(windowId, adv.error);
        return;
      }
      if (!adv.moved) {
        break;
      }
      pageNum = nextPage;
      await setAutopilot({ autopilotPage: pageNum });
    }

    if (apStopRequested) {
      await setAutopilot({
        autopilotState: "idle",
        autopilotMessage: `Detenido por ti (${uploaded} subidas, ${skipped} omitidas).`,
      });
      return;
    }

    // Si hubo errores en este día, NO lo damos por completado para que el servidor
    // lo recupere más tarde en lugar de descartarlo.
    const finalEstado = errors > 0 ? "error" : "completado";
    await apiReportProgress(s.serverUrl, s.token, {
      fecha,
      estado: finalEstado,
      totalEncontradas: found,
      totalDescargadas: uploaded,
      ultimaPagina: pageNum,
      error: errors > 0 ? `${errors} error(es) durante la subida; día conservado para reintento` : "",
    });
    await setAutopilot({
      autopilotState: "idle",
      autopilotFecha: "",
      autopilotUploaded: uploaded,
      autopilotSkipped: skipped,
      autopilotErrors: errors,
      autopilotMessage:
        errors > 0
          ? `${fecha}: ${uploaded} subidas, ${skipped} omitidas, ${errors} errores (se reintentará).`
          : `${fecha} completado: ${uploaded} subidas, ${skipped} omitidas.`,
    });
    try {
      await chrome.windows.remove(windowId);
    } catch {
      // ignore
    }
  } catch (err) {
    await setAutopilot({
      autopilotState: "paused_captcha",
      autopilotMessage: `Pausado por error: ${err?.message || String(err)}. Puedes revisar la ventana y pulsar «Seguir».`,
    });
  } finally {
    apBusy = false;
    const after = await getSession();
    if (after.autopilotState !== "working") {
      stopKeepAliveHeartbeat();
    }
  }
}

let manualBusy = false;
let manualStopRequested = false;
let manualResumeResolver = null;

function isCaptchaLikeError(msg) {
  const m = String(msg || "").toLowerCase();
  return (
    m.includes("http 403") ||
    m.includes("http 429") ||
    m.includes("captcha") ||
    m.includes("verificación") ||
    m.includes("verificacion") ||
    m.includes("acceso denegado") ||
    m.includes("demasiadas peticiones") ||
    m.includes("no es pdf") ||
    m.includes("no se encontró accesstopdf")
  );
}

async function pauseManualForCaptcha(tabId, windowId, hudSafe, reason) {
  // NO cierra la pestaña ni pierde el progreso: la deja abierta y enfocada
  // para que resuelvas el CAPTCHA y pulses «Seguir».
  stopKeepAliveHeartbeat();
  await chrome.storage.local.set({
    manualState: "paused_captcha",
    manualMessage: reason,
  });
  await hudSafe({
    title: "leyesserver · Pausado (verificación)",
    detail: reason,
    remainingText: "Resuelve la verificación en esta pestaña y pulsa «Seguir» en el icono de la extensión.",
    tone: "warn",
  });
  try {
    await chrome.windows.update(windowId, { focused: true });
    await chrome.tabs.update(tabId, { active: true });
  } catch {
    // ignore
  }
  await new Promise((resolve) => {
    manualResumeResolver = resolve;
  });
  manualResumeResolver = null;
  if (!manualStopRequested) {
    startKeepAliveHeartbeat();
    await chrome.storage.local.set({
      manualState: "working",
      manualMessage: "Reanudando descarga manual…",
    });
  }
}

// Modo manual instantáneo: usa los mismos selectores, HUD flotante, marcadores
// de tarjeta, deduplicación (/check), descarga same-origin y confirmación del
// servidor que el autopiloto, pero SIN tiempos de espera entre sentencias y
// sin tocar ni interferir con el autopiloto.
async function runManualPageUpload(tabId, windowId) {
  if (manualBusy) return;
  manualBusy = true;
  manualStopRequested = false;
  manualResumeResolver = null;

  const hudSafe = (info) =>
    execInTab(tabId, (data) => window.__leyesserverCendoj.updateHud(data), [info]).catch(() => {});
  const markSafe = (key, status, label) =>
    execInTab(tabId, (k, st, lbl) => window.__leyesserverCendoj.markCard(k, st, lbl), [key, status, label]).catch(() => {});

  try {
    const s = await getSession();
    if (!s.serverUrl || !s.token) return;

    await chrome.storage.local.set({ manualState: "working", manualMessage: "Descargando esta página…" });
    startKeepAliveHeartbeat();

    let scan = await execInTab(tabId, () => window.__leyesserverCendoj.scanPdfLinks());
    if (scan && scan.blocked) {
      await pauseManualForCaptcha(tabId, windowId, hudSafe, scan.error);
      if (manualStopRequested) return;
      scan = await execInTab(tabId, () => window.__leyesserverCendoj.scanPdfLinks());
    }
    if (!scan || !scan.ok) {
      await hudSafe({
        title: "leyesserver · Modo manual",
        detail: (scan && scan.error) || "No se detectaron resultados en esta pestaña.",
        tone: "warn",
      });
      return;
    }

    const items = scan.items || [];
    if (items.length === 0) {
      await hudSafe({
        title: "leyesserver · Modo manual",
        detail: "No hay enlaces PDF en esta página.",
        tone: "warn",
      });
      return;
    }

    await hudSafe({
      title: "leyesserver · Modo manual (sin esperas)",
      detail: `Consultando al servidor qué omitir (${items.length} enlaces)…`,
      done: 0,
      total: items.length,
      remainingText: "Sin pausas aleatorias · PC despierto",
      tone: "info",
    });
    for (const it of items) {
      await markSafe(it.key, "checking", "🔎 Consultando servidor…");
    }

    const check = await apiCheckExisting(
      s.serverUrl,
      s.token,
      items.map((it) => ({ key: it.key, ecli: it.ecli, roj: it.roj }))
    );
    const skipSet = new Set(check.skip || []);
    for (const it of items) {
      if (skipSet.has(it.key)) {
        await markSafe(it.key, "skipped", "⏭ Ya en el servidor");
      }
    }
    const pending = items.filter((it) => !skipSet.has(it.key));
    if (pending.length === 0) {
      await hudSafe({
        title: "leyesserver · Modo manual",
        detail: `Todas ya estaban en el servidor (${skipSet.size} omitidas).`,
        done: items.length,
        total: items.length,
        remainingText: "0 pendientes en esta página",
        tone: "ok",
      });
      return;
    }

    let okCount = 0;
    let errCount = 0;
    let lastConfirmText = "";
    let activeUploads = [];

    const launchUpload = (item, blob, idx) => {
      const labelShort = item.ecli || item.roj || item.filename;
      const p = (async () => {
        try {
          await markSafe(item.key, "uploading", "⬆ Subiendo y confirmando…");
          const serverRes = await apiUploadPdfBlob(s.serverUrl, s.token, blob, item.filename);
          okCount++;
          const vin = Number(serverRes && serverRes.vinculos) || 0;
          const hora = (serverRes && serverRes.confirmedAt) || "";
          const idOk = (serverRes && (serverRes.ecli || serverRes.id)) || labelShort;
          lastConfirmText = `✓ Confirmada ${hora}: ${idOk} (${vin} vínculos)`;
          await markSafe(item.key, "ok", `✓ Guardada en server (${vin} vínculos)`);
          await hudSafe({
            title: "leyesserver · Modo manual (sin esperas)",
            detail: `Última confirmada: ${idOk}`,
            done: idx + 1,
            total: pending.length,
            remainingText: `Hechas ${okCount} · Faltan ${Math.max(0, pending.length - (idx + 1))} · Omitidas ${skipSet.size}`,
            confirmedText: lastConfirmText,
            tone: "ok",
          });
        } catch (err) {
          errCount++;
          const errMsg = err?.message || String(err);
          await markSafe(item.key, "error", `✗ ${errMsg.slice(0, 70)}`);
          lastConfirmText = `✗ Error en ${labelShort}: ${errMsg.slice(0, 80)}`;
          await hudSafe({
            title: "leyesserver · Modo manual (sin esperas)",
            detail: `Error en: ${labelShort}`,
            done: idx + 1,
            total: pending.length,
            remainingText: `Hechas ${okCount} · Errores ${errCount} · Omitidas ${skipSet.size}`,
            confirmedText: lastConfirmText,
            tone: "error",
          });
        }
      })();
      activeUploads.push(p);
    };

    let consecutiveErrors = 0;

    for (let i = 0; i < pending.length; i++) {
      if (manualStopRequested) break;

      const checkNow = await execInTab(tabId, () => window.__leyesserverCendoj.detectVisibleCheck()).catch(() => null);
      if (checkNow) {
        await pauseManualForCaptcha(tabId, windowId, hudSafe, checkNow);
        if (manualStopRequested) break;
      }

      const it = pending[i];
      const labelShort = it.ecli || it.roj || it.filename;
      await markSafe(it.key, "downloading", "⬇ Bajando PDF…");
      await hudSafe({
        title: "leyesserver · Modo manual (rápido)",
        detail: `Descargando: ${labelShort}`,
        done: i,
        total: pending.length,
        remainingText: `Faltan ${pending.length - i} en pág. · Omitidas ${skipSet.size}`,
        confirmedText: lastConfirmText,
        tone: "info",
      });

      try {
        const blob = await fetchPdfBlobViaDedicatedTab(windowId, tabId, it.url);
        consecutiveErrors = 0;
        launchUpload(it, blob, i);
        // Esperamos a que termine antes de pedir la siguiente para no disparar ráfagas.
        await Promise.allSettled(activeUploads.splice(0, activeUploads.length));
      } catch (err) {
        const errMsg = err?.message || String(err);
        consecutiveErrors++;
        if (isCaptchaLikeError(errMsg) || consecutiveErrors >= 2) {
          consecutiveErrors = 0;
          await markSafe(it.key, "downloading", "⏸ Pausado (revisar pestaña)");
          await pauseManualForCaptcha(
            tabId,
            windowId,
            hudSafe,
            `Pausado en ${labelShort} (${errMsg.slice(0, 80)}). Revisa si hay verificación y pulsa «Seguir».`
          );
          if (manualStopRequested) break;
          i--; // Reintentar esta misma sentencia al pulsar «Seguir»
          continue;
        }
        errCount++;
        await markSafe(it.key, "error", `✗ ${errMsg.slice(0, 70)}`);
        lastConfirmText = `✗ Error en ${labelShort}: ${errMsg.slice(0, 80)}`;
      }

      // Pausa corta y algo aleatoria (1.5–3.0 s): más rápido que el autopiloto (4–8 s),
      // pero mucho más respetuoso con CENDOJ para evitar ráfagas y cortes.
      if (i < pending.length - 1 && !manualStopRequested) {
        await sleepRandom(1.5, 3.0);
      }
    }

    if (activeUploads.length > 0) {
      await Promise.allSettled(activeUploads);
    }

    await hudSafe({
      title: manualStopRequested ? "leyesserver · Manual detenido" : "leyesserver · Página completada",
      detail: `${okCount} subidas · ${skipSet.size} omitidas · ${errCount} errores`,
      done: pending.length,
      total: pending.length,
      remainingText: manualStopRequested ? "Detenido por ti." : "Todas las sentencias de esta página procesadas.",
      confirmedText: lastConfirmText,
      tone: errCount > 0 ? "warn" : "ok",
    });
  } finally {
    manualBusy = false;
    manualResumeResolver = null;
    await chrome.storage.local.set({ manualState: "idle", manualMessage: "" }).catch(() => {});
    if (!apBusy) {
      stopKeepAliveHeartbeat();
    }
  }
}

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  (async () => {
    try {
      if (msg.type === "KEEP_AWAKE") {
        setKeepAwake(Boolean(msg.active));
        sendResponse({ ok: true, active: Boolean(msg.active) });
        return;
      }

      if (msg.type === "MANUAL_START") {
        const s = await getSession();
        if (!s.serverUrl || !s.token) {
          throw new Error("Primero vincula la extensión con /admin.");
        }
        if (!msg.tabId || !msg.windowId) {
          throw new Error("No se encontró la pestaña activa.");
        }
        runManualPageUpload(msg.tabId, msg.windowId).catch(() => {});
        sendResponse({ ok: true });
        return;
      }

      if (msg.type === "MANUAL_RESUME") {
        if (manualResumeResolver) {
          manualResumeResolver();
        }
        sendResponse({ ok: true });
        return;
      }

      if (msg.type === "MANUAL_STOP") {
        manualStopRequested = true;
        if (manualResumeResolver) {
          manualResumeResolver();
        }
        sendResponse({ ok: true });
        return;
      }

      if (msg.type === "AUTOPILOT_START") {
        const s = await getSession();
        if (!s.serverUrl || !s.token) {
          throw new Error("Primero vincula la extensión con /admin.");
        }
        await setAutopilot({
          autopilotEnabled: true,
          autopilotState: "checking",
          autopilotBatchTarget: BATCH_SIZE,
          autopilotMessage: "Iniciando autopiloto en ventana dedicada…",
        });
        chrome.alarms.create(ALARM_NAME, { periodInMinutes: 5 });
        runAutopilotCycle(false).catch(() => {});
        sendResponse({ ok: true });
        return;
      }

      if (msg.type === "AUTOPILOT_SET_UNLIMITED") {
        await setAutopilot({ autopilotUnlimited: Boolean(msg.unlimited) });
        sendResponse({ ok: true, unlimited: Boolean(msg.unlimited) });
        return;
      }

      if (msg.type === "AUTOPILOT_RESUME") {
        const s = await getSession();
        const patch = {
          autopilotEnabled: true,
          autopilotState: "working",
          autopilotMessage: "Reanudando en la ventana dedicada…",
        };
        if (msg.unlimited) {
          patch.autopilotUnlimited = true;
          patch.autopilotBatchTarget = 999999;
          patch.autopilotMessage = "Continuando sin límite de 100 (modo continuo)…";
        } else if (s.autopilotState === "paused_limit") {
          patch.autopilotBatchTarget = (Number(s.autopilotBatchTarget) || BATCH_SIZE) + BATCH_SIZE;
          patch.autopilotMessage = `Continuando hasta ${patch.autopilotBatchTarget} sentencias…`;
        }
        await setAutopilot(patch);
        chrome.alarms.create(ALARM_NAME, { periodInMinutes: 5 });
        runAutopilotCycle(true).catch(() => {});
        sendResponse({ ok: true });
        return;
      }

      if (msg.type === "AUTOPILOT_STOP") {
        apStopRequested = true;
        chrome.alarms.clear(ALARM_NAME);
        stopKeepAliveHeartbeat();
        await setAutopilot({
          autopilotEnabled: false,
          autopilotState: "off",
          autopilotMessage: "Autopiloto detenido.",
        });
        sendResponse({ ok: true });
        return;
      }

      if (msg.type === "PAIR") {
        const serverUrl = normalizeUrl(msg.serverUrl);
        if (!serverUrl) throw new Error("Introduce la URL de tu servidor.");
        const res = await fetch(`${serverUrl}/api/v1/internal/cendoj/pair/exchange`, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ code: msg.code || "" }),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok || !data.token) {
          throw new Error(data.error || `HTTP ${res.status}`);
        }
        await chrome.storage.local.set({
          serverUrl,
          token: data.token,
          expiresAt: data.expiresAt,
        });
        sendResponse({ ok: true, serverUrl, expiresAt: data.expiresAt });
        return;
      }

      if (msg.type === "UNPAIR") {
        apStopRequested = true;
        chrome.alarms.clear(ALARM_NAME);
        stopKeepAliveHeartbeat();
        const { serverUrl, token } = await getSession();
        if (serverUrl && token) {
          await fetch(`${serverUrl}/api/v1/internal/cendoj/pair/revoke`, {
            method: "POST",
            headers: authHeaders(token),
          }).catch(() => {});
        }
        await chrome.storage.local.remove([
          "token",
          "expiresAt",
          "nextDate",
          "autopilotEnabled",
          "autopilotState",
          "autopilotMessage",
          "autopilotFecha",
          "autopilotWindowId",
          "autopilotTabId",
        ]);
        sendResponse({ ok: true });
        return;
      }

      if (msg.type === "NEXT_TASK") {
        const { serverUrl, token } = await getSession();
        const task = await apiNextTask(serverUrl, token);
        if (task.active && task.fecha) {
          await chrome.storage.local.set({
            nextDate: task.fecha,
            delayMinSec: task.delayMinSec || 4,
            delayMaxSec: task.delayMaxSec || 8,
          });
        }
        sendResponse({ ok: true, task });
        return;
      }

      if (msg.type === "CHECK_EXISTING") {
        const { serverUrl, token } = await getSession();
        const data = await apiCheckExisting(serverUrl, token, msg.items || []);
        sendResponse({ ok: true, skip: data.skip || [], existingCount: data.existingCount || 0 });
        return;
      }

      if (msg.type === "UPLOAD_PDF_URL") {
        const { serverUrl, token } = await getSession();
        const result = await apiUploadPdfUrl(serverUrl, token, msg.pdfUrl, msg.filename);
        sendResponse({ ok: true, result });
        return;
      }

      if (msg.type === "REPORT_PROGRESS") {
        const { serverUrl, token } = await getSession();
        await apiReportProgress(serverUrl, token, msg.payload || {});
        sendResponse({ ok: true });
        return;
      }

      sendResponse({ ok: false, error: "Acción desconocida" });
    } catch (err) {
      sendResponse({ ok: false, error: err?.message || String(err) });
    }
  })();
  return true;
});

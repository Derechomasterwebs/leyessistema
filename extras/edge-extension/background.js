// Service worker de la extensión Edge para leyesserver.
// Se encarga de todas las peticiones hacia tu servidor (sin bloqueos CORS)
// y de descargar cada PDF en memoria del navegador para subirlo directo
// a /api/v1/internal/cendoj/ingest sin llenar tu carpeta de Descargas.

async function getSession() {
  return await chrome.storage.local.get(["serverUrl", "token", "expiresAt", "nextDate", "delayMinSec", "delayMaxSec"]);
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
    // Nivel "system": evita que el PC se suspenda durante la subida activa
    // sin forzar la pantalla encendida.
    chrome.power.requestKeepAwake("system");
  } else {
    chrome.power.releaseKeepAwake();
  }
}

if (chrome.runtime.onSuspend) {
  chrome.runtime.onSuspend.addListener(() => setKeepAwake(false));
}

function authHeaders(token, extra = {}) {
  return {
    ...extra,
    Authorization: `Bearer ${token}`,
  };
}

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  (async () => {
    try {
      if (msg.type === "KEEP_AWAKE") {
        setKeepAwake(Boolean(msg.active));
        sendResponse({ ok: true, active: Boolean(msg.active) });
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
        setKeepAwake(false);
        const { serverUrl, token } = await getSession();
        if (serverUrl && token) {
          await fetch(`${serverUrl}/api/v1/internal/cendoj/pair/revoke`, {
            method: "POST",
            headers: authHeaders(token),
          }).catch(() => {});
        }
        await chrome.storage.local.remove(["token", "expiresAt", "nextDate"]);
        sendResponse({ ok: true });
        return;
      }

      if (msg.type === "NEXT_TASK") {
        const { serverUrl, token } = await getSession();
        const res = await fetch(`${serverUrl}/api/v1/internal/cendoj/next`, {
          headers: authHeaders(token),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
        if (data.active && data.fecha) {
          await chrome.storage.local.set({
            nextDate: data.fecha,
            delayMinSec: data.delayMinSec || 4,
            delayMaxSec: data.delayMaxSec || 8,
          });
        }
        sendResponse({ ok: true, task: data });
        return;
      }

      if (msg.type === "CHECK_EXISTING") {
        const { serverUrl, token } = await getSession();
        const res = await fetch(`${serverUrl}/api/v1/internal/cendoj/check`, {
          method: "POST",
          headers: authHeaders(token, { "Content-Type": "application/json" }),
          body: JSON.stringify({ items: msg.items || [] }),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
        sendResponse({ ok: true, skip: data.skip || [], existingCount: data.existingCount || 0 });
        return;
      }

      if (msg.type === "UPLOAD_PDF_URL") {
        if (!isAllowedHttpUrl(msg.pdfUrl)) {
          throw new Error("Enlace no válido (solo se permiten URLs http/https).");
        }
        const { serverUrl, token } = await getSession();
        const pdfRes = await fetch(msg.pdfUrl, { credentials: "include" });
        if (!pdfRes.ok) {
          throw new Error(`Descarga CENDOJ HTTP ${pdfRes.status}`);
        }
        const blob = await pdfRes.blob();
        if (blob.size < 500) {
          throw new Error("Respuesta demasiado pequeña (¿no es un PDF o pide verificación?).");
        }
        const filename = (msg.filename || "sentencia.pdf").replace(/[^\w.-]+/g, "_");
        const fd = new FormData();
        fd.append("pdf", blob, filename.endsWith(".pdf") ? filename : `${filename}.pdf`);

        const upRes = await fetch(`${serverUrl}/api/v1/internal/cendoj/ingest`, {
          method: "POST",
          headers: authHeaders(token),
          body: fd,
        });
        const upData = await upRes.json().catch(() => ({}));
        if (!upRes.ok) {
          throw new Error(upData.error || `Subida HTTP ${upRes.status}`);
        }
        sendResponse({ ok: true, result: upData });
        return;
      }

      if (msg.type === "REPORT_PROGRESS") {
        const { serverUrl, token } = await getSession();
        await fetch(`${serverUrl}/api/v1/internal/cendoj/progress`, {
          method: "POST",
          headers: authHeaders(token, { "Content-Type": "application/json" }),
          body: JSON.stringify(msg.payload || {}),
        }).catch(() => {});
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

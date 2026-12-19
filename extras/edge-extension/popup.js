const $ = (id) => document.getElementById(id);
let stopRequested = false;

function setLog(text) {
  $("log").textContent = text || "";
}

function sendBg(msg) {
  return new Promise((resolve) => chrome.runtime.sendMessage(msg, resolve));
}

function sleepRandom(minSec, maxSec) {
  const low = Math.max(1, Number(minSec) || 4);
  const high = Math.max(low, Number(maxSec) || 8);
  const ms = (low + Math.random() * (high - low)) * 1000;
  return new Promise((r) => setTimeout(r, ms));
}

async function getActiveTab() {
  const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  return tab;
}

async function ensureContentScript(tabId) {
  await chrome.scripting.executeScript({
    target: { tabId },
    files: ["content.js"],
  });
}

function renderAutopilot(s) {
  const state = s.autopilotState || (s.autopilotEnabled ? "idle" : "off");
  const msg = s.autopilotMessage || "Abre una ventana aparte de Edge y solo controla esa ventana.";
  $("ap-msg").textContent = msg;

  const badge = $("ap-badge");
  const btnStart = $("btn-ap-start");
  const btnResume = $("btn-ap-resume");
  const btnUnlimitedResume = $("btn-ap-unlimited-resume");
  const btnStop = $("btn-ap-stop");
  $("ap-unlimited").checked = Boolean(s.autopilotUnlimited);

  btnStart.classList.add("hidden");
  btnResume.classList.add("hidden");
  btnUnlimitedResume.classList.add("hidden");
  btnStop.classList.add("hidden");

  if (state === "paused_captcha") {
    badge.textContent = "Pausado";
    badge.className = "badge warn";
    btnResume.textContent = "▶ Seguir (verificación resuelta)";
    btnResume.classList.remove("hidden");
    btnStop.classList.remove("hidden");
  } else if (state === "paused_limit") {
    badge.textContent = "¿Sigo?";
    badge.className = "badge warn";
    btnResume.textContent = "▶ Seguir (+100 más)";
    btnResume.classList.remove("hidden");
    btnUnlimitedResume.classList.remove("hidden");
    btnStop.classList.remove("hidden");
  } else if (state === "working" || state === "checking") {
    badge.textContent = state === "working" ? "Trabajando" : "Consultando";
    badge.className = "badge on";
    btnStop.classList.remove("hidden");
  } else if (s.autopilotEnabled) {
    badge.textContent = "En espera";
    badge.className = "badge on";
    btnStart.classList.remove("hidden");
    btnStop.classList.remove("hidden");
  } else {
    badge.textContent = "Inactivo";
    badge.className = "badge off";
    btnStart.classList.remove("hidden");
  }
}

async function refreshUI() {
  const s = await chrome.storage.local.get([
    "serverUrl",
    "token",
    "expiresAt",
    "nextDate",
    "autopilotEnabled",
    "autopilotState",
    "autopilotMessage",
    "autopilotUnlimited",
  ]);
  if (s.serverUrl) $("server-url").value = s.serverUrl;
  const linked = Boolean(s.serverUrl && s.token);
  $("pair-section").classList.toggle("hidden", linked);
  $("work-section").classList.toggle("hidden", !linked);
  $("status-badge").textContent = linked ? "Vinculado" : "Sin vincular";
  $("status-badge").className = `badge ${linked ? "on" : "off"}`;
  if (linked) {
    $("linked-url").textContent = s.serverUrl;
    $("linked-exp").textContent = s.expiresAt ? new Date(s.expiresAt).toLocaleString("es-ES") : "12h";
    $("next-date").textContent = s.nextDate || "—";
    renderAutopilot(s);
  }
}

chrome.storage.onChanged.addListener(() => {
  refreshUI().catch(() => {});
});

$("ap-unlimited").addEventListener("change", async (ev) => {
  const unlimited = Boolean(ev.target.checked);
  await sendBg({ type: "AUTOPILOT_SET_UNLIMITED", unlimited });
  setLog(unlimited ? "Modo sin límite activado (seguirá hasta que pares)." : "Límite por tandas de 100 activado.");
});

$("btn-pair").addEventListener("click", async () => {
  const serverUrl = $("server-url").value.trim();
  const code = $("pair-code").value.trim();
  setLog("Vinculando con el servidor…");
  const res = await sendBg({ type: "PAIR", serverUrl, code });
  if (!res || !res.ok) {
    setLog(`Error: ${(res && res.error) || "no se pudo vincular"}`);
    return;
  }
  $("pair-code").value = "";
  setLog("Sesión vinculada correctamente.");
  await refreshUI();
});

$("btn-unpair").addEventListener("click", async () => {
  stopRequested = true;
  await sendBg({ type: "UNPAIR" });
  setLog("Sesión desvinculada y revocada en el servidor.");
  await refreshUI();
});

$("btn-ap-start").addEventListener("click", async () => {
  const res = await sendBg({ type: "AUTOPILOT_START" });
  if (!res || !res.ok) {
    setLog(`Error: ${(res && res.error) || "no se pudo iniciar el autopiloto"}`);
    return;
  }
  setLog("Autopiloto iniciado en su propia ventana de Edge.");
  await refreshUI();
});

$("btn-ap-resume").addEventListener("click", async () => {
  const res = await sendBg({ type: "AUTOPILOT_RESUME" });
  if (!res || !res.ok) {
    setLog(`Error: ${(res && res.error) || "no se pudo reanudar"}`);
    return;
  }
  setLog("Reanudando autopiloto en la ventana dedicada…");
  await refreshUI();
});

$("btn-ap-unlimited-resume").addEventListener("click", async () => {
  const res = await sendBg({ type: "AUTOPILOT_RESUME", unlimited: true });
  if (!res || !res.ok) {
    setLog(`Error: ${(res && res.error) || "no se pudo continuar"}`);
    return;
  }
  setLog("Continuando sin límite de 100…");
  await refreshUI();
});

$("btn-ap-stop").addEventListener("click", async () => {
  await sendBg({ type: "AUTOPILOT_STOP" });
  setLog("Autopiloto detenido.");
  await refreshUI();
});

$("btn-next").addEventListener("click", async () => {
  setLog("Consultando cola CENDOJ…");
  const res = await sendBg({ type: "NEXT_TASK" });
  if (!res || !res.ok) {
    setLog(`Error: ${(res && res.error) || "no se pudo consultar"}`);
    return;
  }
  const t = res.task || {};
  if (!t.active) {
    setLog(`Sin tarea activa ahora (${t.reason || "idle"}).`);
    return;
  }
  $("next-date").textContent = t.fecha;
  setLog(`Siguiente día prioritario: ${t.fecha} (cuota restante hoy: ${t.remainingToday}).`);
});

$("btn-fill").addEventListener("click", async () => {
  const s = await chrome.storage.local.get(["nextDate"]);
  if (!s.nextDate) {
    setLog("Primero pulsa «Pedir siguiente día».");
    return;
  }
  const tab = await getActiveTab();
  await ensureContentScript(tab.id);
  const [{ result }] = await chrome.scripting.executeScript({
    target: { tabId: tab.id },
    func: (d) => window.__leyesserverCendoj.fillDateInputs(d),
    args: [s.nextDate],
  });
  if (!result || !result.ok) {
    setLog((result && result.error) || "No se pudo rellenar la fecha.");
    return;
  }
  setLog(`Fecha rellenada (${result.fechaEs}). Pulsa Buscar tú en CENDOJ.`);
});

$("btn-stop").addEventListener("click", () => {
  stopRequested = true;
  setLog("Deteniendo tras el elemento actual…");
});

$("btn-scan-upload").addEventListener("click", async () => {
  stopRequested = false;
  const tab = await getActiveTab();
  await ensureContentScript(tab.id);
  const [{ result: scan }] = await chrome.scripting.executeScript({
    target: { tabId: tab.id },
    func: () => window.__leyesserverCendoj.scanPdfLinks(),
  });
  if (!scan || !scan.ok) {
    setLog((scan && scan.error) || "No se pudieron leer los enlaces.");
    return;
  }
  const items = scan.items || [];
  if (items.length === 0) {
    setLog("No se detectaron enlaces PDF en esta pestaña.");
    return;
  }

  $("progress").classList.remove("hidden");
  $("btn-stop").classList.remove("hidden");
  $("btn-scan-upload").classList.add("hidden");
  $("progress-text").textContent = `Consultando al servidor qué omitir (${items.length} enlaces)…`;

  await sendBg({ type: "KEEP_AWAKE", active: true });
  let okCount = 0;
  let errCount = 0;
  let skipCount = 0;

  try {
    const check = await sendBg({
      type: "CHECK_EXISTING",
      items: items.map((it) => ({ key: it.key, ecli: it.ecli, roj: it.roj })),
    });
    const skipSet = new Set(check && check.ok ? check.skip : []);
    skipCount = skipSet.size;
    const pending = items.filter((it) => !skipSet.has(it.key));

    const sess = await chrome.storage.local.get(["nextDate", "delayMinSec", "delayMaxSec"]);

    for (let i = 0; i < pending.length; i++) {
      if (stopRequested) break;
      const it = pending[i];
      $("progress-text").textContent = `Enviando ${i + 1}/${pending.length} (omitidas: ${skipCount} · PC despierto)…`;
      const up = await sendBg({ type: "UPLOAD_PDF_URL", pdfUrl: it.url, filename: it.filename });
      if (up && up.ok) {
        okCount++;
      } else {
        errCount++;
        setLog(`Aviso en ${it.filename}: ${(up && up.error) || "error"}`);
      }
      if (i < pending.length - 1 && !stopRequested) {
        await sleepRandom(sess.delayMinSec, sess.delayMaxSec);
      }
    }

    if (sess.nextDate && okCount > 0) {
      await sendBg({
        type: "REPORT_PROGRESS",
        payload: {
          fecha: sess.nextDate,
          estado: "en_curso",
          totalEncontradas: items.length,
          totalDescargadas: okCount,
          ultimaPagina: 1,
        },
      });
    }
  } finally {
    await sendBg({ type: "KEEP_AWAKE", active: false });
    $("btn-stop").classList.add("hidden");
    $("btn-scan-upload").classList.remove("hidden");
  }

  $("progress-text").textContent = `Hecho: ${okCount} subidas, ${skipCount} omitidas (ya existían), ${errCount} errores.`;
  setLog(stopRequested ? "Proceso detenido por ti." : "Página procesada. Los PDFs se borran en el servidor tras indexar.");
});

refreshUI();

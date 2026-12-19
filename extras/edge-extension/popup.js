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

function renderManual(s) {
  const mState = s.manualState || "idle";
  const btnScan = $("btn-scan-upload");
  const btnResume = $("btn-manual-resume");
  const btnStop = $("btn-stop");
  const prog = $("progress");
  const progText = $("progress-text");

  if (mState === "paused_captcha") {
    btnScan.classList.add("hidden");
    btnResume.classList.remove("hidden");
    btnStop.classList.remove("hidden");
    prog.classList.remove("hidden");
    progText.textContent = s.manualMessage || "Pausado por CAPTCHA. Resuélvelo en la pestaña y pulsa «Seguir».";
  } else if (mState === "working") {
    btnScan.classList.add("hidden");
    btnResume.classList.add("hidden");
    btnStop.classList.remove("hidden");
    prog.classList.remove("hidden");
  } else {
    btnScan.classList.remove("hidden");
    btnResume.classList.add("hidden");
    btnStop.classList.add("hidden");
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
    "manualState",
    "manualMessage",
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
    renderManual(s);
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

$("btn-manual-resume").addEventListener("click", async () => {
  await sendBg({ type: "MANUAL_RESUME" });
  setLog("Reanudando modo manual en esta pestaña…");
});

$("btn-stop").addEventListener("click", async () => {
  await sendBg({ type: "MANUAL_STOP" });
  $("btn-stop").classList.add("hidden");
  $("btn-scan-upload").classList.remove("hidden");
  setLog("Deteniendo modo manual…");
});

$("btn-scan-upload").addEventListener("click", async () => {
  const tab = await getActiveTab();
  if (!tab || !tab.id) {
    setLog("No se encontró la pestaña activa.");
    return;
  }
  const res = await sendBg({ type: "MANUAL_START", tabId: tab.id, windowId: tab.windowId });
  if (!res || !res.ok) {
    setLog(`Error: ${(res && res.error) || "no se pudo iniciar el modo manual"}`);
    return;
  }
  $("progress").classList.remove("hidden");
  $("btn-stop").classList.remove("hidden");
  $("btn-scan-upload").classList.add("hidden");
  $("progress-text").textContent = "Descargando esta página sin esperas (sigue el progreso en los marcadores de la web)…";
  setLog("Puedes cerrar este popup; el HUD y los marcadores siguen actualizándose en la pestaña.");
});

refreshUI();

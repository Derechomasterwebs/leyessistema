(function () {
  "use strict";

  var form = document.getElementById("plazos-form");
  if (!form) return;

  var ordenInput = document.getElementById("plazos-orden");
  var fechaInput = document.getElementById("plazos-fecha");
  var nInput = document.getElementById("plazos-n");
  var unidadSelect = document.getElementById("plazos-unidad");
  var ccaaSelect = document.getElementById("plazos-ccaa");
  var excWrap = document.getElementById("plazos-exc-wrap");
  var excInput = document.getElementById("plazos-exc");
  var excLabel = document.getElementById("plazos-exc-label");
  var procWrap = document.getElementById("plazos-proc-wrap");
  var procInput = document.getElementById("plazos-proc");
  var localesInput = document.getElementById("plazos-locales");
  var localPicker = document.getElementById("plazos-local-picker");
  var localTags = document.getElementById("plazos-local-tags");
  var btnAddLocal = document.getElementById("plazos-add-local");
  var btnHoy = document.getElementById("plazos-btn-hoy");
  var btnCopySummary = document.getElementById("plazos-copy-summary");
  var btnCopyLink = document.getElementById("plazos-copy-link");
  var feedback = document.getElementById("plazos-feedback");
  var errBox = document.getElementById("plazos-error");
  var resSection = document.getElementById("plazos-result");
  var resVenc = document.getElementById("res-vencimiento");
  var resBase = document.getElementById("res-meta-base");
  var resGraciaCard = document.getElementById("res-gracia-card");
  var resGracia = document.getElementById("res-gracia");
  var resContados = document.getElementById("res-contados");
  var resExcluidos = document.getElementById("res-excluidos");
  var resTotales = document.getElementById("res-totales");
  var resFuentes = document.getElementById("res-fuentes");
  var resAvisos = document.getElementById("res-avisos");
  var resBody = document.getElementById("res-dias-body");

  var lastResult = null;
  var currentFilter = "all";
  var localDates = (localesInput.value || "")
    .split(",")
    .map(function (s) { return s.trim(); })
    .filter(Boolean);

  var excTexts = {
    civil: "Actuación urgente (art. 131 LEC): agosto y Navidad hábiles",
    social: "Modalidad urgente / art. 43.4 LRJS (despido, vacaciones, DF…): agosto y Navidad hábiles",
    contencioso: "Protección de derechos fundamentales (art. 128.2 LJCA): agosto hábil",
    penal: "Fase de instrucción (art. 184.1 LOPJ / 201 LECrim): todos los días hábiles",
    administrativo: ""
  };

  function syncOrderUI() {
    var orden = ordenInput.value || "civil";
    var btns = form.querySelectorAll(".plazos-order-btn");
    btns.forEach(function (b) {
      b.classList.toggle("active", b.dataset.orden === orden);
    });
    if (orden === "administrativo") {
      excWrap.hidden = true;
      excInput.checked = false;
      procWrap.hidden = true;
      procInput.checked = false;
    } else {
      excWrap.hidden = false;
      excLabel.textContent = excTexts[orden] || excTexts.civil;
      procWrap.hidden = false;
    }
  }

  function renderLocalTags() {
    localesInput.value = localDates.join(",");
    localTags.innerHTML = "";
    localDates.forEach(function (d, idx) {
      var span = document.createElement("span");
      span.className = "plazos-local-tag";
      var txt = document.createElement("span");
      txt.textContent = d;
      var rm = document.createElement("button");
      rm.type = "button";
      rm.textContent = "✕";
      rm.title = "Quitar " + d;
      rm.addEventListener("click", function () {
        localDates.splice(idx, 1);
        renderLocalTags();
        runCalc();
      });
      span.appendChild(txt);
      span.appendChild(rm);
      localTags.appendChild(span);
    });
  }

  function buildParams() {
    var p = new URLSearchParams();
    p.set("orden", ordenInput.value || "civil");
    p.set("fecha", fechaInput.value || "");
    p.set("n", nInput.value || "15");
    p.set("unidad", unidadSelect.value || "dias_habiles");
    if (ccaaSelect.value) p.set("ccaa", ccaaSelect.value);
    if (excInput.checked && ordenInput.value !== "administrativo") p.set("exc", "1");
    if (procInput.checked && ordenInput.value !== "administrativo") p.set("proc", "1");
    if (localDates.length) p.set("locales", localDates.join(","));
    return p;
  }

  function renderTrace() {
    if (!lastResult || !Array.isArray(lastResult.dias)) return;
    resBody.innerHTML = "";
    lastResult.dias.forEach(function (d) {
      if (currentFilter === "inhabil" && d.estado !== "inhabil") return;
      if (currentFilter === "cuenta" && d.estado !== "cuenta" && d.estado !== "vencimiento" && d.estado !== "gracia") return;

      var tr = document.createElement("tr");
      tr.className = "plazos-row-" + d.estado;

      var tdFecha = document.createElement("td");
      tdFecha.textContent = d.fechaHuman || d.fecha;

      var tdEstado = document.createElement("td");
      var badge = document.createElement("span");
      badge.className = "tag";
      if (d.estado === "vencimiento") badge.classList.add("vigente");
      else if (d.estado === "inhabil") badge.classList.add("vacatio");
      badge.textContent = d.etiqueta;
      tdEstado.appendChild(badge);

      var tdMotivo = document.createElement("td");
      tdMotivo.textContent = d.motivo || "";
      if (d.fuenteBoeId) {
        var sp = document.createElement("span");
        sp.style.marginLeft = "6px";
        var a = document.createElement("a");
        a.href = "https://www.boe.es/diario_boe/txt.php?id=" + encodeURIComponent(d.fuenteBoeId);
        a.target = "_blank";
        a.rel = "noopener noreferrer";
        a.textContent = "[" + d.fuenteBoeId + "]";
        a.style.color = "var(--primary)";
        sp.appendChild(a);
        tdMotivo.appendChild(sp);
      }

      tr.appendChild(tdFecha);
      tr.appendChild(tdEstado);
      tr.appendChild(tdMotivo);
      resBody.appendChild(tr);
    });
  }

  function showResult(data) {
    lastResult = data;
    errBox.hidden = true;
    resSection.hidden = false;
    btnCopySummary.hidden = false;
    btnCopyLink.hidden = false;

    resVenc.textContent = data.fechaVencimientoHuman;
    resBase.textContent = data.baseLegal || "";
    if (data.tieneDiaGracia) {
      resGraciaCard.hidden = false;
      resGracia.textContent = data.fechaGraciaHuman;
    } else {
      resGraciaCard.hidden = true;
    }
    resContados.textContent = String(data.diasContados);
    resExcluidos.textContent = String(data.diasExcluidos);
    resTotales.textContent = String(data.diasTotalesCalendario);

    resFuentes.innerHTML = "";
    if (data.fuentes && data.fuentes.length) {
      resFuentes.appendChild(document.createTextNode("Fuentes BOE: "));
      data.fuentes.forEach(function (f, i) {
        if (i > 0) resFuentes.appendChild(document.createTextNode(", "));
        var a = document.createElement("a");
        a.href = f.urlBoe || ("https://www.boe.es/diario_boe/txt.php?id=" + encodeURIComponent(f.boeId));
        a.target = "_blank";
        a.rel = "noopener noreferrer";
        a.textContent = f.boeId + " (" + f.year + ")";
        a.style.color = "var(--primary)";
        resFuentes.appendChild(a);
      });
    } else {
      resFuentes.textContent = "Sin resolución BOE cargada para los años afectados.";
    }

    if (data.avisos && data.avisos.length) {
      resAvisos.hidden = false;
      var ul = document.createElement("ul");
      data.avisos.forEach(function (txt) {
        var li = document.createElement("li");
        li.textContent = txt;
        ul.appendChild(li);
      });
      resAvisos.innerHTML = "";
      resAvisos.appendChild(ul);
    } else {
      resAvisos.hidden = true;
    }

    renderTrace();
    try {
      var qs = buildParams().toString();
      history.replaceState(null, "", "/plazos?" + qs);
    } catch (e) {}
  }

  function runCalc() {
    if (!fechaInput.value || !nInput.value) return;
    var qs = buildParams().toString();
    fetch("/api/v1/plazos/calcular?" + qs, { headers: { Accept: "application/json" } })
      .then(function (r) {
        return r.json().then(function (body) { return { ok: r.ok, body: body }; });
      })
      .then(function (res) {
        if (!res.ok) {
          resSection.hidden = true;
          btnCopySummary.hidden = true;
          btnCopyLink.hidden = true;
          errBox.hidden = false;
          errBox.textContent = (res.body && res.body.error) || "Error calculando el plazo.";
          return;
        }
        showResult(res.body);
      })
      .catch(function () {
        errBox.hidden = false;
        errBox.textContent = "No se pudo conectar con la calculadora de plazos. Inténtalo de nuevo.";
      });
  }

  function flash(msg) {
    feedback.textContent = msg;
    setTimeout(function () { feedback.textContent = ""; }, 2400);
  }

  form.querySelectorAll(".plazos-order-btn").forEach(function (btn) {
    btn.addEventListener("click", function () {
      ordenInput.value = btn.dataset.orden;
      syncOrderUI();
      runCalc();
    });
  });

  form.querySelectorAll(".plazos-presets .plazos-chip").forEach(function (chip) {
    chip.addEventListener("click", function () {
      nInput.value = chip.dataset.n;
      unidadSelect.value = chip.dataset.u;
      runCalc();
    });
  });

  document.querySelectorAll(".plazos-trace-filters .plazos-chip").forEach(function (chip) {
    chip.addEventListener("click", function () {
      currentFilter = chip.dataset.filter || "all";
      document.querySelectorAll(".plazos-trace-filters .plazos-chip").forEach(function (c) {
        c.classList.toggle("active", c === chip);
      });
      renderTrace();
    });
  });

  btnHoy.addEventListener("click", function () {
    var d = new Date();
    var pad = function (n) { return String(n).padStart(2, "0"); };
    fechaInput.value = d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate());
    runCalc();
  });

  btnAddLocal.addEventListener("click", function () {
    var v = (localPicker.value || "").trim();
    if (!v) return;
    if (localDates.indexOf(v) === -1) {
      localDates.push(v);
      localDates.sort();
      renderLocalTags();
      runCalc();
    }
    localPicker.value = "";
  });

  [fechaInput, nInput, unidadSelect, ccaaSelect, excInput, procInput].forEach(function (el) {
    el.addEventListener("change", runCalc);
  });

  form.addEventListener("submit", function (e) {
    e.preventDefault();
    runCalc();
  });

  btnCopySummary.addEventListener("click", function () {
    if (!lastResult || !lastResult.resumenTexto) return;
    if (navigator.clipboard) {
      navigator.clipboard.writeText(lastResult.resumenTexto).then(function () {
        flash("Resumen copiado");
      });
    }
  });

  btnCopyLink.addEventListener("click", function () {
    if (navigator.clipboard) {
      navigator.clipboard.writeText(location.href).then(function () {
        flash("Enlace copiado");
      });
    }
  });

  syncOrderUI();
  renderLocalTags();
  runCalc();
})();

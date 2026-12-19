#!/usr/bin/env python3
"""
Worker opcional de Playwright para el crawler diario del CENDOJ (leyesserver).

Flujo adaptado de la lógica pública de interacción del buscador CENDOJ:
  1. Consulta GET /api/v1/internal/cendoj/next (Go aplica el guardia de RAM/disco y prioridad hoy-14d).
  2. Abre el buscador CENDOJ, acepta el modal de Aviso Legal y aplica el rango de 1 día.
  3. Usa escritura secuencial cuando se interactúa con campos con autocompletado JS.
  4. Recorre páginas de resultados con pausas aleatorias respetuosas.
  5. Descarga cada PDF a un temporal, lo envía a POST /api/v1/internal/cendoj/ingest y lo borra al instante.
  6. Ante cualquier CAPTCHA, bloqueo o HTTP 429/403, se pausa automáticamente (estado='pausado') sin intentar saltarlos.
"""

from __future__ import annotations

import os
import random
import sys
import tempfile
import time
from datetime import datetime
from typing import Any, Optional

import requests

# Usar el Chromium instalado junto al script si existe (evita fallos cuando
# install.sh se ejecutó con sudo y el servicio corre como usuario leyesserver).
_LOCAL_BROWSERS = os.path.join(os.path.dirname(os.path.abspath(__file__)), "ms-playwright")
if os.path.isdir(_LOCAL_BROWSERS):
    os.environ.setdefault("PLAYWRIGHT_BROWSERS_PATH", _LOCAL_BROWSERS)

from playwright.sync_api import sync_playwright, TimeoutError as PlaywrightTimeout

CENDOJ_SEARCH_URL = os.environ.get(
    "CENDOJ_SEARCH_URL",
    "https://www.poderjudicial.es/search/indexAN.jsp",
)
SERVER_URL = os.environ.get("LEYESSERVER_URL", "http://127.0.0.1:8080").rstrip("/")
TOKEN = os.environ.get("LEYESSERVER_TOKEN", "").strip()
ONE_SHOT = os.environ.get("CENDOJ_ONE_SHOT", "0").lower() in ("1", "true", "yes")
POLL_SECONDS = int(os.environ.get("CENDOJ_POLL_SECONDS", "300"))
HEADLESS = os.environ.get("CENDOJ_HEADLESS", "1").lower() not in ("0", "false", "no")


def headers() -> dict[str, str]:
    h = {"User-Agent": "leyesserver-cendoj/1.0 (uso personal no comercial)"}
    if TOKEN:
        h["Authorization"] = f"Bearer {TOKEN}"
    return h


def fetch_next_task() -> Optional[dict[str, Any]]:
    r = requests.get(f"{SERVER_URL}/api/v1/internal/cendoj/next", headers=headers(), timeout=30)
    r.raise_for_status()
    return r.json()


def report_progress(
    fecha: str,
    estado: str,
    encontradas: int = 0,
    descargadas: int = 0,
    ultima_pagina: int = 0,
    error: str = "",
) -> None:
    payload = {
        "fecha": fecha,
        "estado": estado,
        "totalEncontradas": encontradas,
        "totalDescargadas": descargadas,
        "ultimaPagina": ultima_pagina,
        "error": error[:400],
    }
    try:
        requests.post(
            f"{SERVER_URL}/api/v1/internal/cendoj/progress",
            headers={**headers(), "Content-Type": "application/json"},
            json=payload,
            timeout=30,
        )
    except Exception as exc:
        print(f"[cendoj] error reportando progreso: {exc}", file=sys.stderr)


def upload_and_delete_pdf(pdf_path: str) -> bool:
    try:
        with open(pdf_path, "rb") as fh:
            r = requests.post(
                f"{SERVER_URL}/api/v1/internal/cendoj/ingest",
                headers=headers(),
                files={"pdf": (os.path.basename(pdf_path), fh, "application/pdf")},
                timeout=120,
            )
        if r.status_code == 200:
            data = r.json()
            print(f"[cendoj] OK {data.get('id', '')} ({data.get('vinculos', 0)} vínculos)")
            return True
        print(f"[cendoj] ingest {r.status_code}: {r.text[:200]}", file=sys.stderr)
        return False
    finally:
        try:
            if os.path.exists(pdf_path):
                os.remove(pdf_path)
        except OSError:
            pass


def has_block_or_captcha(page) -> Optional[str]:
    """Detecta bloqueos o CAPTCHAs realmente visibles (evita falsos positivos
    por la palabra 'captcha' dentro de scripts, comentarios o clases ocultas).
    Nunca intenta saltarlos: solo detiene y pausa el worker."""
    # 1. Widgets / iframes visibles de verificación anti-bot
    for selector in (
        "iframe[src*='recaptcha']",
        "iframe[src*='hcaptcha']",
        "iframe[src*='turnstile']",
        ".g-recaptcha",
        ".h-captcha",
        ".cf-turnstile",
        "img[src*='captcha' i]",
    ):
        try:
            if page.locator(selector).first.is_visible(timeout=300):
                return f"bloqueo/verificación visible detectada ({selector})"
        except Exception:
            continue

    # 2. Mensajes de bloqueo reales en el texto visible de la página
    try:
        visible_text = (page.inner_text("body") or "").lower()
    except Exception:
        return None
    for marker in (
        "too many requests",
        "acceso denegado",
        "demasiadas peticiones",
        "verify you are human",
        "checking your browser",
        "introduzca el código de verificación",
    ):
        if marker in visible_text:
            return f"bloqueo/verificación detectada ({marker})"
    return None


def accept_legal_notice(page) -> None:
    for selector in (
        "button:has-text('Aceptar')",
        "input[value*='Aceptar']",
        "a:has-text('Aceptar')",
        "#btnAceptar",
    ):
        try:
            btn = page.locator(selector).first
            if btn.is_visible(timeout=1500):
                btn.click()
                page.wait_for_timeout(800)
                return
        except Exception:
            continue


def format_cendoj_date(iso_date: str) -> str:
    return datetime.strptime(iso_date, "%Y-%m-%d").strftime("%d/%m/%Y")


def type_sequentially(page, selector: str, value: str) -> bool:
    try:
        loc = page.locator(selector).first
        if not loc.is_visible(timeout=2000):
            return False
        loc.click()
        loc.fill("")
        loc.type(value, delay=65)
        page.wait_for_timeout(300)
        return True
    except Exception:
        return False


def polite_sleep(delay_min: int, delay_max: int) -> None:
    low = max(1, int(delay_min))
    high = max(low, int(delay_max))
    time.sleep(random.uniform(low, high))


def process_day(task: dict[str, Any]) -> None:
    fecha = task["fecha"]
    start_page = max(1, int(task.get("ultimaPagina", 0)) + 1)
    remaining = int(task.get("remainingToday", 50))
    delay_min = int(task.get("DelayMinSec", task.get("delayMinSec", 4)))
    delay_max = int(task.get("DelayMaxSec", task.get("delayMaxSec", 8)))
    juris_raw = (task.get("jurisdicciones") or "").strip()
    fecha_es = format_cendoj_date(fecha)

    print(f"[cendoj] procesando {fecha} ({fecha_es}) desde pág. {start_page}, cuota={remaining}")
    report_progress(fecha, "en_curso", ultima_pagina=start_page - 1)

    encontradas = 0
    descargadas = 0
    current_page = start_page

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=HEADLESS)
        context = browser.new_context(
            accept_downloads=True,
            locale="es-ES",
            user_agent="Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
        )
        page = context.new_page()

        try:
            resp = page.goto(CENDOJ_SEARCH_URL, wait_until="domcontentloaded", timeout=45000)
            if resp and resp.status in (403, 429):
                report_progress(fecha, "pausado", error=f"HTTP {resp.status} en CENDOJ")
                return

            page.wait_for_timeout(1500)
            accept_legal_notice(page)

            if block := has_block_or_captcha(page):
                report_progress(fecha, "pausado", error=block)
                return

            # Rellenar fechas (mismo día)
            filled_from = type_sequentially(page, "input[name*='FECHADESDE'], #FECHADESDE, input[id*='fechaDesde']", fecha_es)
            filled_to = type_sequentially(page, "input[name*='FECHAHASTA'], #FECHAHASTA, input[id*='fechaHasta']", fecha_es)
            if not (filled_from and filled_to):
                report_progress(fecha, "error", error="No se encontraron los campos de fecha en CENDOJ (posible cambio de interfaz).")
                return

            if juris_raw:
                first_juris = juris_raw.split(",")[0].strip()
                if first_juris:
                    try:
                        cb = page.locator(f"label:has-text('{first_juris}')").first
                        if cb.is_visible(timeout=1500):
                            cb.click()
                    except Exception:
                        pass

            # Lanzar búsqueda
            submitted = False
            for selector in (
                "button:has-text('Buscar')",
                "input[type='submit'][value*='Buscar']",
                "#btnBuscar",
            ):
                try:
                    btn = page.locator(selector).first
                    if btn.is_visible(timeout=1500):
                        btn.click()
                        submitted = True
                        break
                except Exception:
                    continue

            if not submitted:
                report_progress(fecha, "error", error="No se encontró el botón Buscar en CENDOJ.")
                return

            page.wait_for_load_state("domcontentloaded", timeout=45000)
            page.wait_for_timeout(2000)

            if block := has_block_or_captcha(page):
                report_progress(fecha, "pausado", error=block)
                return

            # Bucle de paginación
            while descargadas < remaining:
                if block := has_block_or_captcha(page):
                    report_progress(fecha, "pausado", encontradas, descargadas, current_page - 1, block)
                    return

                pdf_links = page.locator("a[href*='.pdf'], a[href*='sentencia'], a[title*='PDF']")
                count = pdf_links.count()
                if count == 0 and current_page == 1:
                    report_progress(fecha, "sin_resultados", 0, 0, 0)
                    print(f"[cendoj] {fecha}: sin resultados")
                    return
                encontradas += count

                for i in range(count):
                    if descargadas >= remaining:
                        break
                    polite_sleep(delay_min, delay_max)
                    tmp_path = None
                    try:
                        with page.expect_download(timeout=30000) as dl_info:
                            pdf_links.nth(i).click()
                        dl = dl_info.value
                        fd, tmp_path = tempfile.mkstemp(prefix="cendoj-", suffix=".pdf")
                        os.close(fd)
                        dl.save_as(tmp_path)
                        if upload_and_delete_pdf(tmp_path):
                            descargadas += 1
                        tmp_path = None
                    except PlaywrightTimeout:
                        continue
                    except Exception as exc:
                        print(f"[cendoj] aviso descarga #{i}: {exc}", file=sys.stderr)
                    finally:
                        if tmp_path and os.path.exists(tmp_path):
                            try:
                                os.remove(tmp_path)
                            except OSError:
                                pass

                report_progress(fecha, "en_curso", encontradas, descargadas, current_page)

                if descargadas >= remaining:
                    print(f"[cendoj] cuota diaria alcanzada en {fecha} ({descargadas} descargadas)")
                    return

                # Intentar ir a la siguiente página
                next_btn = page.locator("a:has-text('Siguiente'), a[rel='next'], li.next a").first
                try:
                    if next_btn.is_visible(timeout=2000) and next_btn.is_enabled():
                        next_btn.click()
                        page.wait_for_load_state("domcontentloaded", timeout=30000)
                        page.wait_for_timeout(1500)
                        current_page += 1
                        continue
                except Exception:
                    pass
                break

            report_progress(fecha, "completado", encontradas, descargadas, current_page)
            print(f"[cendoj] {fecha} completado: {descargadas}/{encontradas}")
        except Exception as exc:
            report_progress(fecha, "error", encontradas, descargadas, current_page - 1, str(exc))
            print(f"[cendoj] error procesando {fecha}: {exc}", file=sys.stderr)
        finally:
            context.close()
            browser.close()


def main() -> int:
    if not TOKEN:
        print("[cendoj] falta LEYESSERVER_TOKEN (genera uno con `leyesserver access`)", file=sys.stderr)
        return 2

    while True:
        try:
            task = fetch_next_task()
        except Exception as exc:
            print(f"[cendoj] no se pudo consultar leyesserver: {exc}", file=sys.stderr)
            if ONE_SHOT:
                return 1
            time.sleep(POLL_SECONDS)
            continue

        if not task or not task.get("active"):
            reason = (task or {}).get("reason", "idle")
            print(f"[cendoj] sin tarea activa ({reason})")
            if ONE_SHOT:
                return 0
            time.sleep(POLL_SECONDS)
            continue

        process_day(task)
        if ONE_SHOT:
            return 0
        time.sleep(5)


if __name__ == "__main__":
    raise SystemExit(main())

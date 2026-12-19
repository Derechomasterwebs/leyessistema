# Worker opcional CENDOJ (`leyesserver-cendoj`)

Complemento **opcional** (desactivado por defecto) que permite automatizar la consulta diaria al buscador del CENDOJ empezando en `hoy - 14 días`, priorizando siempre los días más recientes y retrocediendo hacia el histórico cuando se pone al día. **No sustituye** la subida manual de carpetas desde `/admin`.

## Instalación rápida (1 comando)

```bash
curl -fsSL https://raw.githubusercontent.com/Derechomasterwebs/leyessistema/main/extras/cendoj-crawler/install.sh | sudo bash
```

Instala Playwright + Chromium en `/opt/leyesserver-cendoj` y deja configurado `worker_cmd` (y la programación diaria a las `03:00`) automáticamente en `leyesserver`.

Para desinstalarlo por completo:

```bash
curl -fsSL https://raw.githubusercontent.com/Derechomasterwebs/leyessistema/main/extras/cendoj-crawler/install.sh | sudo bash -s -- --uninstall
```

## Requisitos de recursos y seguridad

- Chromium + Playwright requiere aproximadamente **400–600 MB de RAM** en ejecución y **~500 MB de disco**.
- `leyesserver` (Go) comprueba `MemAvailable` (`/proc/meminfo`) y el espacio libre en disco (`Statfs`) **antes** de lanzar el worker o devolver una tarea en `/api/v1/internal/cendoj/next`. Si no cabe, omite la ejecución y lo muestra en `/admin`.
- Todo PDF descargado se envía a `POST /api/v1/internal/cendoj/ingest`, donde `leyesserver` extrae el texto, lo indexa comprimido en SQLite + FTS5 y **borra el PDF inmediatamente** (también se borra el temporal del worker en un bloque `finally`).
- Si el portal devuelve un HTTP `429`/`403` o detecta un reto/CAPTCHA, el worker **se pausa automáticamente** (`estado="pausado"`) sin intentar saltarlo.

> **Aviso sobre condiciones de uso:** el CGPJ/CENDOJ prohíbe la extracción masiva automatizada sin licencia de reutilización. Mantén límites moderados (`max_per_day`, pausas aleatorias) y usa la carga manual en `/admin` como vía principal si necesitas volúmenes grandes.

## Opción A — Docker (perfil opcional)

```bash
LEYESSERVER_TOKEN=$(docker exec leyesserver leyesserver access --ttl 720h) \
  docker compose --profile cendoj up -d
```

## Opción B — Instalación nativa para ejecución programada desde `/admin`

```bash
sudo mkdir -p /opt/leyesserver-cendoj
sudo cp crawler.py requirements.txt /opt/leyesserver-cendoj/
sudo python3 -m venv /opt/leyesserver-cendoj/venv
sudo /opt/leyesserver-cendoj/venv/bin/pip install -r /opt/leyesserver-cendoj/requirements.txt
sudo /opt/leyesserver-cendoj/venv/bin/playwright install chromium
```

Luego en `/admin` → **Crawler diario opcional CENDOJ**:
1. Activa **Crawler CENDOJ activo** y **Programar activación diaria** (ej. `03:00`).
2. Ajusta **RAM libre mínima (MB)** y **Disco libre mínimo (MB)**.
3. En **Comando worker opcional**, pon:
   ```text
   /opt/leyesserver-cendoj/venv/bin/python /opt/leyesserver-cendoj/crawler.py
   ```
4. Pulsa **Guardar crawler CENDOJ**. Go generará un token efímero en cada ejecución programada y lo revocará al terminar el proceso.

# leyessistema (`leyesserver`)

Webapp **autoalojada en Go** para la consulta de **Legislación Española Consolidada del BOE**. Sustituye al antiguo sitio estático descargando el trabajo pesado al backend:

- **Binario único en Go** (`CGO_ENABLED=0`) con plantillas SSR (`html/template`) y activos embebidos (`embed.FS`).
- **SQLite WAL + FTS5 (`modernc.org/sqlite`, pure Go)** con búsqueda insensible a tildes, ranking BM25, corrección fuzzy en servidor y *snippets* `<mark>`.
- **Arranque limpio desde la API del BOE** con cliente HTTP/2, *rate limiter*, *backoff* con *jitter*, *delta-first*, cola reanudable (`sync_queue`) y *worker pool* concurrente.
- **Paridad funcional completa:** Máquina del Tiempo por fecha del caso, historial de redacciones anteriores, *vacatio legis*, concordancias bidireccionales, Crónicas del TS (listas para subir PDFs desde `/admin`), alias IA (Groq), PDF A4 en servidor (WeasyPrint con caché y *fallback* `@media print`), personalización local con decaimiento de 21 días y tour, PWA con favoritas offline por *bundle*, API v1, `openapi.json`, `llms.txt`, `sitemap.xml` y wrapper Windows Store MSIX (`store/`).
- **Autenticación efímera de `/admin`:** tokens temporales (72 h por defecto) generados desde terminal con `leyesserver access` (solo se almacena su hash SHA-256).

## Instalación en Debian / Ubuntu (APT en GitHub Pages)

```bash
curl -fsSL https://derechomasterwebs.github.io/leyessistema/key.gpg | sudo gpg --dearmor -o /usr/share/keyrings/leyesserver.gpg
echo "deb [signed-by=/usr/share/keyrings/leyesserver.gpg] https://derechomasterwebs.github.io/leyessistema stable main" | sudo tee /etc/apt/sources.list.d/leyesserver.list
sudo apt update && sudo apt install leyesserver
```

*(Para que GitHub Actions firme el repositorio APT, añade los secretos `APT_GPG_PRIVATE_KEY` y opcionalmente `APT_GPG_PASSPHRASE` en el repositorio.)*

## Instalación con Docker

```bash
cp .env.example .env
docker compose up -d --build
```

## Uso rápido por terminal

```bash
# Generar token temporal de administración (72h por defecto)
sudo leyesserver access
sudo leyesserver access --ttl 24h --label portatil
sudo leyesserver access list
sudo leyesserver access revoke all

# Sincronización BOE y mantenimiento
sudo leyesserver sync --limit 100
sudo leyesserver sync --full
sudo leyesserver audit --limit 300
sudo leyesserver remisiones --limit 100
sudo leyesserver gc
sudo leyesserver alias-ia

# Procesar Crónicas del TS por CLI (o subirlas en /admin)
sudo leyesserver cronicas /ruta/a/cronica.pdf

# Backup en caliente consistente
sudo leyesserver backup /var/backups/leyes-$(date +%F).db
```

## Rutas principales

- `/` — Portada SSR con códigos destacados y últimas normas actualizadas.
- `/buscar?q=...` — Búsqueda global FTS5 (normas, artículos y jurisprudencia TS).
- `/l/{idBoe}/{titleN}` — Vista canónica SSR con Máquina del Tiempo (`?fecha=YYYY-MM-DD`).
- `/l/{idBoe}/completa` — Texto íntegro deslizable paginado en lotes desde servidor.
- `/l/{idBoe}/pdf` — PDF A4 generado en servidor (cacheado por norma y fecha).
- `/novedades`, `/tablon`, `/jurisprudencia/{id}`, `/admin`.
- `/api/v1/catalogo.json`, `/api/v1/novedades.json`, `/api/v1/tablon`, `/api/v1/search`, `/api/v1/normas/{idBoe}.json`, `/api/v1/normas/{idBoe}/offline-bundle`, `/leyes/{idBoe}/{bloque}.md`, `/openapi.json`, `/llms.txt`, `/sitemap.xml`, `/health`.


© 2026 Manuel Bernal Carvajal. Todos los derechos reservados. Se autoriza la reproducción y el uso exclusivamente personal y sin fines de lucro, siempre que no se realicen obras derivadas ni modificaciones sobre el material original sin el permiso expreso y por escrito del titular.

# Extensión de Microsoft Edge — `leyesserver` CENDOJ

Extensión ligera (Manifest V3, sin compilación) que trabaja **en equipo** con el crawler del servidor y la subida manual de carpetas:

- **Vinculación por sesión (1 solo uso):** genera un código en `/admin` (**🔗 Vincular extensión Edge**) e introdúcelo en la extensión. Se intercambia por un token temporal de 12 h (`edge-extension`) que puedes revocar con **Desvincular** en cualquier momento.
- **Deduplicación antes de descargar:** antes de bajar cada PDF, la extensión pregunta a `POST /api/v1/internal/cendoj/check` qué sentencias (ECLI/ROJ) ya están indexadas y **solo descarga y sube las que faltan**.
- **Sin llenar tu carpeta de Descargas:** los PDFs se envían en memoria a `POST /api/v1/internal/cendoj/ingest`, donde `leyesserver` extrae el texto, enlaza artículos y **borra el PDF al instante**.
- **Tú vigilas y decides:** si el CENDOJ muestra un aviso legal o verificación visible, la extensión se detiene y espera a que lo resuelvas tú manualmente.

## Instalación en Microsoft Edge (10 segundos)

1. Abre `edge://extensions`.
2. Activa **Modo de desarrollador** (barra lateral izquierda).
3. Pulsa **Cargar descomprimida** y selecciona esta carpeta: `extras/edge-extension`.
4. En tu servidor (`https://tu-dominio/admin`), pulsa **🔗 Vincular extensión Edge** para obtener un código de 8 caracteres (válido 5 minutos, 1 solo uso).
5. Abre el icono de la extensión en Edge, introduce tu URL y el código, y pulsa **Vincular sesión**.

## Uso diario

### Opción A — Autopiloto (ventana dedicada)
1. Pulsa **▶ Iniciar autopiloto** en la extensión.
2. Se abrirá **una ventana dedicada de Edge** (la extensión **solo** controla esa ventana, nunca tus otras pestañas).
3. Consulta la cola `hoy - 14 días` del servidor, rellena la fecha, busca, omite sentencias ya indexadas, descarga los PDFs en memoria, los sube a `leyesserver` y mantiene el PC despierto (`chrome.power`) mientras trabaja.
4. Si el CENDOJ muestra un **CAPTCHA o verificación visible**, **no cancela ni cierra la ventana**: se pausa, trae esa ventana al frente para que la resuelvas tú y muestra el botón **▶ Seguir**.

### Opción B — Modo manual en tu pestaña
1. Pulsa **Pedir siguiente día** (el servidor coordina la misma cola `hoy - 14 días` que usa el crawler).
2. En la pestaña del buscador del CENDOJ, pulsa **Rellenar fecha en CENDOJ** y lanza la búsqueda.
3. Cuando veas los resultados, pulsa **Enviar PDFs de esta página**.

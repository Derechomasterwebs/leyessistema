#!/usr/bin/env bash
set -euo pipefail

# Instalador de un solo comando para el worker opcional Playwright del CENDOJ.
# Uso:
#   curl -fsSL https://raw.githubusercontent.com/Derechomasterwebs/leyessistema/main/extras/cendoj-crawler/install.sh | sudo bash
# Desinstalar:
#   curl -fsSL https://raw.githubusercontent.com/Derechomasterwebs/leyessistema/main/extras/cendoj-crawler/install.sh | sudo bash -s -- --uninstall

INSTALL_DIR="/opt/leyesserver-cendoj"
ENV_FILE="/etc/leyesserver/leyesserver.env"
REPO_RAW="https://raw.githubusercontent.com/Derechomasterwebs/leyessistema/main/extras/cendoj-crawler"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]:-/dev/null}")" 2>/dev/null && pwd || true)"
ACTION="install"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --uninstall) ACTION="uninstall"; shift ;;
    --env) ENV_FILE="${2:-$ENV_FILE}"; shift 2 ;;
    --dir) INSTALL_DIR="${2:-$INSTALL_DIR}"; shift 2 ;;
    *) shift ;;
  esac
done

if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
  echo "Ejecuta este script con sudo." >&2
  exit 1
fi

if [[ "$ACTION" == "uninstall" ]]; then
  rm -rf "$INSTALL_DIR"
  if command -v leyesserver >/dev/null 2>&1 && leyesserver help 2>&1 | grep -q "cendoj-setup"; then
    leyesserver cendoj-setup --env "$ENV_FILE" --clear || true
  fi
  echo "Worker CENDOJ eliminado ($INSTALL_DIR)."
  exit 0
fi

if command -v apt-get >/dev/null 2>&1; then
  if ! command -v python3 >/dev/null 2>&1 || ! python3 -m venv --help >/dev/null 2>&1; then
    echo "[1/4] Instalando python3-venv y python3-pip..."
    apt-get update -qq
    apt-get install -y -qq python3 python3-venv python3-pip curl
  fi
fi

echo "[2/4] Preparando $INSTALL_DIR..."
mkdir -p "$INSTALL_DIR"
if [[ -n "$SCRIPT_DIR" && -f "$SCRIPT_DIR/crawler.py" && -f "$SCRIPT_DIR/requirements.txt" ]]; then
  cp "$SCRIPT_DIR/crawler.py" "$SCRIPT_DIR/requirements.txt" "$INSTALL_DIR/"
else
  curl -fsSL "$REPO_RAW/crawler.py" -o "$INSTALL_DIR/crawler.py"
  curl -fsSL "$REPO_RAW/requirements.txt" -o "$INSTALL_DIR/requirements.txt"
fi
chmod 755 "$INSTALL_DIR/crawler.py"

echo "[3/4] Creando entorno virtual e instalando Playwright + Chromium (puede tardar un par de minutos)..."
export PLAYWRIGHT_BROWSERS_PATH="$INSTALL_DIR/ms-playwright"
mkdir -p "$PLAYWRIGHT_BROWSERS_PATH"
python3 -m venv "$INSTALL_DIR/venv"
"$INSTALL_DIR/venv/bin/pip" install --quiet --upgrade pip
"$INSTALL_DIR/venv/bin/pip" install --quiet -r "$INSTALL_DIR/requirements.txt"
"$INSTALL_DIR/venv/bin/playwright" install chromium
"$INSTALL_DIR/venv/bin/playwright" install-deps chromium || true

# Permisos de lectura/ejecución para el usuario del servicio (si existe leyesserver)
if id -u leyesserver >/dev/null 2>&1; then
  chown -R leyesserver:leyesserver "$INSTALL_DIR"
fi

WORKER_CMD="$INSTALL_DIR/venv/bin/python $INSTALL_DIR/crawler.py"

echo "[4/4] Configurando leyesserver..."
if command -v leyesserver >/dev/null 2>&1 && leyesserver help 2>&1 | grep -q "cendoj-setup"; then
  if [[ -f "$ENV_FILE" ]]; then
    leyesserver cendoj-setup --env "$ENV_FILE" --cmd "$WORKER_CMD" --enable --schedule
  else
    leyesserver cendoj-setup --cmd "$WORKER_CMD" --enable --schedule
  fi
else
  echo ""
  echo "Worker instalado en: $WORKER_CMD"
  echo "Pega esa línea en /admin → Crawler diario opcional CENDOJ → worker_cmd y guarda."
  echo "(O actualiza leyesserver a la última versión para que se configure solo.)"
fi

echo ""
echo "Listo. Ya puedes probarlo desde /admin → ▶ Ejecutar ahora (si cabe)."
echo "Para desinstalarlo en cualquier momento:"
echo "  curl -fsSL $REPO_RAW/install.sh | sudo bash -s -- --uninstall"

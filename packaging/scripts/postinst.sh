#!/bin/sh
set -e

if ! getent group leyesserver >/dev/null 2>&1; then
  addgroup --system leyesserver
fi

if ! id -u leyesserver >/dev/null 2>&1; then
  adduser --system --ingroup leyesserver --home /var/lib/leyesserver --no-create-home --shell /usr/sbin/nologin leyesserver
fi

mkdir -p /var/lib/leyesserver/cache/pdf /var/lib/leyesserver/uploads
chown -R leyesserver:leyesserver /var/lib/leyesserver
chmod 750 /var/lib/leyesserver

if [ -f /etc/leyesserver/leyesserver.env ]; then
  chown root:leyesserver /etc/leyesserver/leyesserver.env
  chmod 640 /etc/leyesserver/leyesserver.env
fi

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload || true
  systemctl enable leyesserver.service || true
  systemctl restart leyesserver.service || true
fi

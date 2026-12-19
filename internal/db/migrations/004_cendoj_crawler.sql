-- Migration 004: Optional CENDOJ daily crawler state queue

CREATE TABLE IF NOT EXISTS cendoj_crawler_state (
    fecha             TEXT PRIMARY KEY,
    estado            TEXT NOT NULL DEFAULT 'pendiente',
    total_encontradas INTEGER NOT NULL DEFAULT 0,
    total_descargadas INTEGER NOT NULL DEFAULT 0,
    ultima_pagina     INTEGER NOT NULL DEFAULT 0,
    intentos          INTEGER NOT NULL DEFAULT 0,
    ultimo_error      TEXT NOT NULL DEFAULT '',
    updated_at        TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_cendoj_state_estado_fecha
    ON cendoj_crawler_state(estado, fecha DESC);

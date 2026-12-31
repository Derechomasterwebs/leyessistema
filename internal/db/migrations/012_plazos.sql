-- Módulo aislado: Calculadora de plazos procesales y administrativos.
-- No altera ninguna tabla existente ni índices FTS5.

CREATE TABLE IF NOT EXISTS plazos_calendarios (
    year               INTEGER NOT NULL,
    tipo               TEXT    NOT NULL, -- 'dias_inhabiles_age' | 'fiestas_laborales'
    boe_id             TEXT    NOT NULL DEFAULT '',
    url_boe            TEXT    NOT NULL DEFAULT '',
    titulo             TEXT    NOT NULL DEFAULT '',
    fecha_publicacion  TEXT    NOT NULL DEFAULT '',
    estado             TEXT    NOT NULL DEFAULT 'pendiente_revision', -- 'activo' | 'pendiente_revision' | 'error'
    resumen_validacion TEXT    NOT NULL DEFAULT '',
    notas              TEXT    NOT NULL DEFAULT '',
    updated_at         TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (year, tipo)
);

CREATE TABLE IF NOT EXISTS plazos_dias_inhabiles (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    year          INTEGER NOT NULL,
    fecha         TEXT    NOT NULL, -- YYYY-MM-DD
    ambito        TEXT    NOT NULL, -- 'nacional' | 'autonomico'
    ccaa          TEXT    NOT NULL DEFAULT '', -- '' si nacional; código normalizado si autonómico
    motivo        TEXT    NOT NULL DEFAULT '',
    fuente_boe_id TEXT    NOT NULL DEFAULT '',
    nota          TEXT    NOT NULL DEFAULT '',
    UNIQUE (year, fecha, ambito, ccaa, fuente_boe_id)
);

CREATE INDEX IF NOT EXISTS idx_plazos_dias_lookup
    ON plazos_dias_inhabiles (year, ccaa, fecha);

CREATE TABLE IF NOT EXISTS plazos_sumarios_revisados (
    fecha             TEXT PRIMARY KEY, -- YYYY-MM-DD
    estado            TEXT NOT NULL,    -- 'ok' | '404' | 'error'
    encontrado_boe_id TEXT NOT NULL DEFAULT '',
    checked_at        TEXT NOT NULL DEFAULT ''
);

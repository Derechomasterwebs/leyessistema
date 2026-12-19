-- Initial schema for leyessistema (SQLite WAL + FTS5)

CREATE TABLE IF NOT EXISTS app_config (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS admin_tokens (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    token_hash   TEXT NOT NULL UNIQUE,
    label        TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    last_used_at TEXT,
    revoked_at   TEXT
);
CREATE INDEX IF NOT EXISTS idx_admin_tokens_expires ON admin_tokens(expires_at);

CREATE TABLE IF NOT EXISTS normas (
    id_boe                  TEXT PRIMARY KEY,
    titulo                  TEXT NOT NULL,
    rango                   TEXT NOT NULL DEFAULT '',
    ambito                  TEXT NOT NULL DEFAULT '',
    relevancia              INTEGER NOT NULL DEFAULT 2,
    fecha_disposicion       TEXT NOT NULL DEFAULT '',
    fecha_publicacion       TEXT NOT NULL DEFAULT '',
    fecha_vigencia          TEXT NOT NULL DEFAULT '',
    fecha_actualizacion_boe TEXT NOT NULL DEFAULT '',
    estatus_derogacion      TEXT NOT NULL DEFAULT '',
    fecha_derogacion        TEXT NOT NULL DEFAULT '',
    estatus_anulacion       TEXT NOT NULL DEFAULT '',
    fecha_anulacion         TEXT NOT NULL DEFAULT '',
    vigencia_agotada        TEXT NOT NULL DEFAULT '',
    proxima_vigencia_boe    TEXT NOT NULL DEFAULT '',
    url_eli                 TEXT NOT NULL DEFAULT '',
    sin_articulado          INTEGER NOT NULL DEFAULT 0,
    total_articulos         INTEGER NOT NULL DEFAULT 0,
    total_bloques           INTEGER NOT NULL DEFAULT 0,
    articulos_con_historial INTEGER NOT NULL DEFAULT 0,
    modificados_ultima      INTEGER NOT NULL DEFAULT 0,
    ultimos_cambios_json    TEXT NOT NULL DEFAULT '[]',
    actualizado_local       TEXT NOT NULL DEFAULT '',
    historial_completo      INTEGER NOT NULL DEFAULT 1,
    remisiones_pendientes   INTEGER NOT NULL DEFAULT 1,
    metadatos_auditados     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_normas_act ON normas(fecha_actualizacion_boe DESC);
CREATE INDEX IF NOT EXISTS idx_normas_ambito ON normas(ambito);
CREATE INDEX IF NOT EXISTS idx_normas_relevancia ON normas(relevancia DESC);

CREATE TABLE IF NOT EXISTS norma_alias (
    id_boe TEXT NOT NULL REFERENCES normas(id_boe) ON DELETE CASCADE,
    alias  TEXT NOT NULL,
    origen TEXT NOT NULL DEFAULT 'auto',
    PRIMARY KEY (id_boe, alias)
);
CREATE INDEX IF NOT EXISTS idx_norma_alias_alias ON norma_alias(alias);

CREATE TABLE IF NOT EXISTS alias_ia_estado (
    id_boe        TEXT PRIMARY KEY,
    sin_siglas    INTEGER NOT NULL DEFAULT 0,
    modelo        TEXT NOT NULL DEFAULT '',
    consultado_en TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS normas_descartadas (
    id_boe                  TEXT PRIMARY KEY,
    fecha_actualizacion_boe TEXT NOT NULL DEFAULT '',
    motivo                  TEXT NOT NULL DEFAULT '',
    descartada_en           TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS bloques (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    id_boe      TEXT NOT NULL REFERENCES normas(id_boe) ON DELETE CASCADE,
    slug        TEXT NOT NULL,
    orden       INTEGER NOT NULL,
    nombre      TEXT NOT NULL,
    libro       TEXT NOT NULL DEFAULT '',
    rango_texto TEXT NOT NULL DEFAULT '',
    UNIQUE(id_boe, slug)
);
CREATE INDEX IF NOT EXISTS idx_bloques_norma ON bloques(id_boe, orden);

CREATE TABLE IF NOT EXISTS articulos (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    id_boe           TEXT NOT NULL REFERENCES normas(id_boe) ON DELETE CASCADE,
    bloque_id        INTEGER NOT NULL REFERENCES bloques(id) ON DELETE CASCADE,
    bloque_slug      TEXT NOT NULL,
    slug             TEXT NOT NULL,
    orden            INTEGER NOT NULL,
    titulo           TEXT NOT NULL,
    libro            TEXT NOT NULL DEFAULT '',
    titulo_norma     TEXT NOT NULL DEFAULT '',
    capitulo         TEXT NOT NULL DEFAULT '',
    seccion          TEXT NOT NULL DEFAULT '',
    derogado         INTEGER NOT NULL DEFAULT 0,
    proxima_vigencia TEXT NOT NULL DEFAULT '',
    nota_mod         TEXT NOT NULL DEFAULT '',
    tiene_historial  INTEGER NOT NULL DEFAULT 0,
    hash_vigente     TEXT NOT NULL DEFAULT '',
    markdown_vigente TEXT NOT NULL DEFAULT '',
    html_vigente     TEXT NOT NULL DEFAULT '',
    UNIQUE(id_boe, slug)
);
CREATE INDEX IF NOT EXISTS idx_articulos_bloque ON articulos(bloque_id, orden);
CREATE INDEX IF NOT EXISTS idx_articulos_norma ON articulos(id_boe, orden);

CREATE TABLE IF NOT EXISTS articulo_versiones (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    articulo_id       INTEGER NOT NULL REFERENCES articulos(id) ON DELETE CASCADE,
    orden             INTEGER NOT NULL DEFAULT 0,
    vigente_desde     TEXT NOT NULL DEFAULT '',
    vigente_hasta     TEXT NOT NULL DEFAULT '',
    id_norma_redaccion TEXT NOT NULL DEFAULT '',
    nota_mod          TEXT NOT NULL DEFAULT '',
    titulo            TEXT NOT NULL DEFAULT '',
    markdown          TEXT NOT NULL DEFAULT '',
    html              TEXT NOT NULL DEFAULT '',
    hash_contenido    TEXT NOT NULL DEFAULT '',
    es_actual         INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_art_versiones_art ON articulo_versiones(articulo_id, orden);
CREATE INDEX IF NOT EXISTS idx_art_versiones_rango ON articulo_versiones(articulo_id, vigente_desde, vigente_hasta);

CREATE TABLE IF NOT EXISTS remisiones_normas (
    origen_id_boe  TEXT NOT NULL,
    destino_id_boe TEXT NOT NULL,
    relacion       TEXT NOT NULL DEFAULT 'referencia',
    PRIMARY KEY (origen_id_boe, destino_id_boe, relacion)
);
CREATE INDEX IF NOT EXISTS idx_rem_normas_destino ON remisiones_normas(destino_id_boe);

CREATE TABLE IF NOT EXISTS remisiones_articulos (
    origen_id_boe    TEXT NOT NULL,
    origen_art_slug  TEXT NOT NULL,
    destino_id_boe   TEXT NOT NULL,
    destino_art_slug TEXT NOT NULL,
    texto            TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (origen_id_boe, origen_art_slug, destino_id_boe, destino_art_slug)
);
CREATE INDEX IF NOT EXISTS idx_rem_arts_origen ON remisiones_articulos(origen_id_boe, origen_art_slug);
CREATE INDEX IF NOT EXISTS idx_rem_arts_destino ON remisiones_articulos(destino_id_boe, destino_art_slug);

CREATE TABLE IF NOT EXISTS jurisprudencia_notas (
    id           TEXT PRIMARY KEY,
    anio         TEXT NOT NULL DEFAULT '',
    anio_num     INTEGER NOT NULL DEFAULT 0,
    sala         TEXT NOT NULL DEFAULT '',
    ecli         TEXT NOT NULL UNIQUE,
    resolucion   TEXT NOT NULL DEFAULT '',
    titulo       TEXT NOT NULL,
    idea_clave   TEXT NOT NULL DEFAULT '',
    epigrafe     TEXT NOT NULL DEFAULT '',
    markdown     TEXT NOT NULL DEFAULT '',
    html         TEXT NOT NULL DEFAULT '',
    ia_pendiente INTEGER NOT NULL DEFAULT 0,
    creado_en    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_juris_anio ON jurisprudencia_notas(anio_num DESC);

CREATE TABLE IF NOT EXISTS jurisprudencia_vinculos (
    nota_id  TEXT NOT NULL REFERENCES jurisprudencia_notas(id) ON DELETE CASCADE,
    id_boe   TEXT NOT NULL,
    art_slug TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (nota_id, id_boe, art_slug)
);
CREATE INDEX IF NOT EXISTS idx_juris_vinc_norma ON jurisprudencia_vinculos(id_boe, art_slug);

CREATE TABLE IF NOT EXISTS novedades_eventos (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    id_boe       TEXT NOT NULL,
    tipo         TEXT NOT NULL,
    fecha        TEXT NOT NULL,
    modificados  INTEGER NOT NULL DEFAULT 0,
    cambios_json TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS idx_novedades_fecha ON novedades_eventos(fecha DESC);

CREATE TABLE IF NOT EXISTS sync_queue (
    id_boe                  TEXT PRIMARY KEY,
    meta_json               TEXT NOT NULL,
    prioridad               INTEGER NOT NULL DEFAULT 1,
    fecha_actualizacion_boe TEXT NOT NULL DEFAULT '',
    enqueued_at             TEXT NOT NULL,
    attempts                INTEGER NOT NULL DEFAULT 0,
    last_error              TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sync_queue_prio ON sync_queue(prioridad ASC, fecha_actualizacion_boe DESC);

CREATE TABLE IF NOT EXISTS sync_runs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    tipo        TEXT NOT NULL,
    started_at  TEXT NOT NULL,
    finished_at TEXT,
    estado      TEXT NOT NULL DEFAULT 'running',
    resumen     TEXT NOT NULL DEFAULT '',
    error_msg   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sync_runs_started ON sync_runs(started_at DESC);

-- Full-Text Search (FTS5) with accent-insensitive tokenization
CREATE VIRTUAL TABLE IF NOT EXISTS fts_normas USING fts5(
    id_boe UNINDEXED,
    titulo,
    alias_texto,
    rango,
    ambito,
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE VIRTUAL TABLE IF NOT EXISTS fts_articulos USING fts5(
    id_boe UNINDEXED,
    bloque_slug UNINDEXED,
    art_slug UNINDEXED,
    titulo,
    texto_vigente,
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE VIRTUAL TABLE IF NOT EXISTS fts_jurisprudencia USING fts5(
    nota_id UNINDEXED,
    ecli,
    titulo,
    texto,
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE VIRTUAL TABLE IF NOT EXISTS fts_articulos_vocab USING fts5vocab(fts_articulos, 'row');

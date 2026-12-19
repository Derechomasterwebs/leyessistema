-- Migration 002: Sentencias (Poder Judicial / PDF uploads) with FTS5 and article links.
-- Original PDFs are NEVER stored; only extracted text, metadata and links are persisted.

CREATE TABLE IF NOT EXISTS sentencias (
    id          TEXT PRIMARY KEY,
    ecli        TEXT NOT NULL DEFAULT '',
    roj         TEXT NOT NULL DEFAULT '',
    organo      TEXT NOT NULL DEFAULT '',
    sala        TEXT NOT NULL DEFAULT '',
    resolucion  TEXT NOT NULL DEFAULT '',
    fecha       TEXT NOT NULL DEFAULT '',
    anio_num    INTEGER NOT NULL DEFAULT 0,
    ponente     TEXT NOT NULL DEFAULT '',
    titulo      TEXT NOT NULL,
    resumen     TEXT NOT NULL DEFAULT '',
    markdown    TEXT NOT NULL DEFAULT '',
    html        TEXT NOT NULL DEFAULT '',
    creado_en   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sentencias_anio ON sentencias(anio_num DESC, fecha DESC);
CREATE INDEX IF NOT EXISTS idx_sentencias_ecli ON sentencias(ecli);

CREATE TABLE IF NOT EXISTS sentencia_vinculos (
    sentencia_id TEXT NOT NULL REFERENCES sentencias(id) ON DELETE CASCADE,
    id_boe       TEXT NOT NULL,
    art_slug     TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (sentencia_id, id_boe, art_slug)
);
CREATE INDEX IF NOT EXISTS idx_sent_vinc_norma ON sentencia_vinculos(id_boe, art_slug);

CREATE VIRTUAL TABLE IF NOT EXISTS fts_sentencias USING fts5(
    sentencia_id UNINDEXED,
    ecli,
    roj,
    titulo,
    texto,
    tokenize = 'unicode61 remove_diacritics 2'
);

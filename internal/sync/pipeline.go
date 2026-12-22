package sync

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/config"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

// Engine orchestrates delta-first BOE catalog radar, concurrent downloads,
// metadata auditing, garbage collection and novedades generation.
type Engine struct {
	db           *db.DB
	client       *boe.Client
	cfg          config.Config
	runMu        sync.Mutex
	onLawUpdated func(ctx context.Context, idBoe string)
}

func NewEngine(database *db.DB, client *boe.Client, cfg config.Config) *Engine {
	return &Engine{db: database, client: client, cfg: cfg}
}

// UpdateConfig updates runtime BOE sync settings without restarting.
func (e *Engine) UpdateConfig(cfg config.Config) {
	e.cfg = cfg
}

// SetOnLawUpdated registers a callback invoked when an existing norm receives modifications.
func (e *Engine) SetOnLawUpdated(fn func(ctx context.Context, idBoe string)) {
	e.onLawUpdated = fn
}

// SyncResult summarizes a sync execution.
type SyncResult struct {
	TotalRemoto      int
	ExcluidasRango   int
	ExcluidasDerog   int
	SaltadasBlacklist int
	Encoladas        int
	Procesadas       int
	Descartadas      int
	Errores          int
	Pendientes       int
}

func (s SyncResult) String() string {
	return fmt.Sprintf(
		"remoto=%d, excl_rango=%d, excl_derog=%d, saltadas_bl=%d, encoladas=%d, procesadas=%d, descartadas=%d, errores=%d, pendientes=%d",
		s.TotalRemoto, s.ExcluidasRango, s.ExcluidasDerog, s.SaltadasBlacklist,
		s.Encoladas, s.Procesadas, s.Descartadas, s.Errores, s.Pendientes,
	)
}

// RunRadar fetches the global BOE catalog and populates sync_queue with only
// new, updated, vacatio-due or missing norms (delta-first).
func (e *Engine) RunRadar(ctx context.Context) (SyncResult, error) {
	var res SyncResult
	now := time.Now().UTC()
	hoyAAAAMMDD := now.Format("20060102")

	items, err := e.client.FetchCatalog(ctx)
	if err != nil {
		return res, fmt.Errorf("fetch boe catalog: %w", err)
	}
	res.TotalRemoto = len(items)

	// Load local state into memory for O(1) comparison.
	type localRow struct {
		fechaAct     string
		fechaDerog   string
		fechaAnul    string
		fechaVig     string
		estatusDerog string
		estatusAnul  string
		proxVig      string
		sinArt       bool
		totalArts    int
	}
	local := map[string]localRow{}
	rows, err := e.db.SQL().QueryContext(ctx,
		`SELECT id_boe, fecha_actualizacion_boe, fecha_derogacion, fecha_anulacion, fecha_vigencia,
		        estatus_derogacion, estatus_anulacion, proxima_vigencia_boe, sin_articulado, total_articulos
		 FROM normas`)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var id string
		var r localRow
		var sinArt int
		if err := rows.Scan(&id, &r.fechaAct, &r.fechaDerog, &r.fechaAnul, &r.fechaVig,
			&r.estatusDerog, &r.estatusAnul, &r.proxVig, &sinArt, &r.totalArts); err != nil {
			_ = rows.Close()
			return res, err
		}
		r.sinArt = sinArt != 0
		local[id] = r
	}
	_ = rows.Close()

	descartadas := map[string]string{}
	dRows, err := e.db.SQL().QueryContext(ctx, `SELECT id_boe, fecha_actualizacion_boe FROM normas_descartadas`)
	if err == nil {
		for dRows.Next() {
			var id, fAct string
			if err := dRows.Scan(&id, &fAct); err == nil {
				descartadas[id] = fAct
			}
		}
		_ = dRows.Close()
	}

	type queueEntry struct {
		meta      boe.CatalogItem
		prioridad int
	}
	var toQueue []queueEntry
	var metaUpdates []boe.CatalogItem

	for _, meta := range items {
		if boe.IsExcludedRango(meta.Rango) {
			res.ExcluidasRango++
			continue
		}
		if e.isExpiredDerog(meta.FechaDerogacion, meta.FechaAnulacion, now) {
			res.ExcluidasDerog++
			continue
		}

		prev, exists := local[meta.IDBOE]
		if !exists {
			if prevFAct, isBL := descartadas[meta.IDBOE]; isBL && prevFAct == meta.FechaActualizacionBOE {
				res.SaltadasBlacklist++
				continue
			}
			toQueue = append(toQueue, queueEntry{
				meta:      meta,
				prioridad: 10 + prioridadAmbito(meta.Ambito),
			})
			continue
		}

		// Preserve known dates from local DB if catalog omitted them.
		if prev.fechaDerog != "" && meta.FechaDerogacion == "" {
			meta.FechaDerogacion = prev.fechaDerog
		}
		if prev.fechaAnul != "" && meta.FechaAnulacion == "" {
			meta.FechaAnulacion = prev.fechaAnul
		}
		if prev.fechaVig != "" && meta.FechaVigencia == "" {
			meta.FechaVigencia = prev.fechaVig
		}
		if prev.estatusDerog != "" && meta.EstatusDerogacion == "" {
			meta.EstatusDerogacion = prev.estatusDerog
		}
		if prev.estatusAnul != "" && meta.EstatusAnulacion == "" {
			meta.EstatusAnulacion = prev.estatusAnul
		}
		if e.isExpiredDerog(meta.FechaDerogacion, meta.FechaAnulacion, now) {
			res.ExcluidasDerog++
			continue
		}

		metaUpdates = append(metaUpdates, meta)
		venceVacatio := prev.proxVig != "" && prev.proxVig <= hoyAAAAMMDD
		cambioBOE := prev.fechaAct != meta.FechaActualizacionBOE
		faltaContenido := !prev.sinArt && prev.totalArts == 0
		if cambioBOE || venceVacatio || faltaContenido {
			toQueue = append(toQueue, queueEntry{
				meta:      meta,
				prioridad: prioridadAmbito(meta.Ambito),
			})
		}
	}

	nowISO := now.Format(time.RFC3339)
	err = e.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		stmtUpd, err := tx.PrepareContext(ctx,
			`UPDATE normas SET estatus_derogacion=?, fecha_derogacion=?, estatus_anulacion=?, fecha_anulacion=?,
			 fecha_vigencia=?, vigencia_agotada=? WHERE id_boe=?`)
		if err != nil {
			return err
		}
		defer stmtUpd.Close()
		for _, m := range metaUpdates {
			if _, err := stmtUpd.ExecContext(ctx, m.EstatusDerogacion, m.FechaDerogacion,
				m.EstatusAnulacion, m.FechaAnulacion, m.FechaVigencia, m.VigenciaAgotada, m.IDBOE); err != nil {
				return err
			}
		}

		stmtQ, err := tx.PrepareContext(ctx,
			`INSERT INTO sync_queue(id_boe, meta_json, prioridad, fecha_actualizacion_boe, enqueued_at, attempts, last_error)
			 VALUES(?, ?, ?, ?, ?, 0, '')
			 ON CONFLICT(id_boe) DO UPDATE SET
			   meta_json=excluded.meta_json,
			   prioridad=excluded.prioridad,
			   fecha_actualizacion_boe=excluded.fecha_actualizacion_boe`)
		if err != nil {
			return err
		}
		defer stmtQ.Close()
		for _, q := range toQueue {
			b, _ := json.Marshal(q.meta)
			if _, err := stmtQ.ExecContext(ctx, q.meta.IDBOE, string(b), q.prioridad, q.meta.FechaActualizacionBOE, nowISO); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}

	res.Encoladas = len(toQueue)
	_ = e.db.SetConfig(ctx, "ultimo_radar_utc", nowISO)
	_ = e.db.SetConfig(ctx, "total_remoto_boe", fmt.Sprintf("%d", res.TotalRemoto))
	_ = e.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_queue`).Scan(&res.Pendientes)
	return res, nil
}

// RunSync executes radar + concurrent worker pool + novedades rebuild.
func (e *Engine) RunSync(ctx context.Context, limit int, full bool) (SyncResult, error) {
	if !e.runMu.TryLock() {
		return SyncResult{}, fmt.Errorf("ya hay una sincronización en curso")
	}
	defer e.runMu.Unlock()

	runID, _ := e.db.StartSyncRun(ctx, "sync_boe")
	res, err := e.RunRadar(ctx)
	if err != nil {
		_ = e.db.FinishSyncRun(ctx, runID, "error", res.String(), err.Error())
		return res, err
	}

	if full {
		limit = 0 // 0 means drain entire queue
	} else if limit <= 0 {
		limit = e.cfg.SyncBatchLimit
	}

	query := `SELECT id_boe, meta_json FROM sync_queue ORDER BY prioridad ASC, fecha_actualizacion_boe DESC`
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := e.db.SQL().QueryContext(ctx, query)
	if err != nil {
		_ = e.db.FinishSyncRun(ctx, runID, "error", res.String(), err.Error())
		return res, err
	}
	var batch []boe.CatalogItem
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err == nil {
			var m boe.CatalogItem
			if json.Unmarshal([]byte(raw), &m) == nil {
				batch = append(batch, m)
			}
		}
	}
	_ = rows.Close()

	if len(batch) > 0 {
		workers := e.cfg.BOEWorkers
		if workers < 1 {
			workers = 1
		}
		if workers > 8 {
			workers = 8
		}
		jobs := make(chan boe.CatalogItem)
		var wg sync.WaitGroup
		var mu sync.Mutex
		now := time.Now().UTC()
		fechaHoy := now.Format("2006-01-02")
		hoyAAAAMMDD := now.Format("20060102")

		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for meta := range jobs {
					if ctx.Err() != nil {
						return
					}
					discarded, err := e.processOneNorma(ctx, meta, now, fechaHoy, hoyAAAAMMDD)
					mu.Lock()
					if err != nil {
						res.Errores++
						log.Printf("[sync] error %s: %v", meta.IDBOE, err)
						_ = e.markQueueError(ctx, meta.IDBOE, err.Error())
					} else if discarded {
						res.Descartadas++
						_ = e.deleteFromQueue(ctx, meta.IDBOE)
					} else {
						res.Procesadas++
						_ = e.deleteFromQueue(ctx, meta.IDBOE)
					}
					mu.Unlock()
				}
			}()
		}

		for _, meta := range batch {
			select {
			case <-ctx.Done():
				close(jobs)
				wg.Wait()
				_ = e.db.FinishSyncRun(ctx, runID, "cancelled", res.String(), ctx.Err().Error())
				return res, ctx.Err()
			case jobs <- meta:
			}
		}
		close(jobs)
		wg.Wait()
	}

	// Refresh novedades/tablon feed after sync
	if err := e.RebuildNovedades(ctx); err != nil {
		log.Printf("[sync] rebuild novedades warning: %v", err)
	}
	_ = e.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_queue`).Scan(&res.Pendientes)
	_ = e.db.SetConfig(ctx, "ultima_sync_utc", time.Now().UTC().Format(time.RFC3339))
	_ = e.db.FinishSyncRun(ctx, runID, "ok", res.String(), "")
	return res, nil
}

func (e *Engine) processOneNorma(ctx context.Context, meta boe.CatalogItem, now time.Time, fechaHoy, hoyAAAAMMDD string) (bool, error) {
	agotada := meta.VigenciaAgotada == "S" || meta.EstatusDerogacion == "S" || meta.EstatusAnulacion == "S"
	audited := false
	if (agotada && meta.FechaDerogacion == "" && meta.FechaAnulacion == "") || meta.FechaVigencia == "" {
		if md, err := e.client.FetchMetadatosJSON(ctx, meta.IDBOE); err == nil && len(md) > 0 {
			applyMetadataMap(&meta, md)
			audited = true
		}
	}

	if e.isExpiredDerog(meta.FechaDerogacion, meta.FechaAnulacion, now) || isDerogadaSinFecha(meta) {
		motivo := meta.FechaDerogacion
		if motivo == "" {
			motivo = meta.FechaAnulacion
		}
		if motivo == "" {
			motivo = "sin fecha informada"
		}
		err := e.db.WithWriteLock(func() error {
			_, err := e.db.SQL().ExecContext(ctx,
				`INSERT INTO normas_descartadas(id_boe, fecha_actualizacion_boe, motivo, descartada_en)
				 VALUES(?, ?, ?, ?)
				 ON CONFLICT(id_boe) DO UPDATE SET fecha_actualizacion_boe=excluded.fecha_actualizacion_boe,
				   motivo=excluded.motivo, descartada_en=excluded.descartada_en`,
				meta.IDBOE, meta.FechaActualizacionBOE, motivo, now.Format(time.RFC3339),
			)
			return err
		})
		return true, err
	}

	xmlBytes, err := e.client.FetchTextoXML(ctx, meta.IDBOE)
	if err != nil {
		return false, err
	}
	articulos, proximaVig, err := boe.ParseNormaXMLComplete(xmlBytes, hoyAAAAMMDD)
	if err != nil {
		return false, err
	}

	relevancia, autoAliases := boe.CalcRelevanciaYAlias(
		meta.IDBOE, meta.Titulo, meta.Rango, meta.Ambito, meta.EstatusDerogacion, meta.VigenciaAgotada,
	)

	if len(articulos) == 0 {
		return false, e.persistEmptyNorma(ctx, meta, fechaHoy, relevancia, autoAliases, audited)
	}

	bloques := boe.AgruparEnBloques(articulos)
	conHistorial := 0
	for _, a := range articulos {
		if len(a.Versiones) > 1 {
			conHistorial++
		}
	}

	// Preserve existing Groq aliases if any.
	var groqAliases []string
	aRows, _ := e.db.SQL().QueryContext(ctx, `SELECT alias FROM norma_alias WHERE id_boe=? AND origen='groq'`, meta.IDBOE)
	if aRows != nil {
		for aRows.Next() {
			var al string
			if aRows.Scan(&al) == nil {
				groqAliases = append(groqAliases, al)
			}
		}
		_ = aRows.Close()
	}

	// Check previous hashes to record changed articles for novedades.
	prevHashes := map[string]string{}
	hRows, _ := e.db.SQL().QueryContext(ctx, `SELECT slug, hash_vigente FROM articulos WHERE id_boe=?`, meta.IDBOE)
	if hRows != nil {
		for hRows.Next() {
			var slug, h string
			if hRows.Scan(&slug, &h) == nil {
				prevHashes[slug] = h
			}
		}
		_ = hRows.Close()
	}

	type cambioDetalle struct {
		Slug     string `json:"slug"`
		Titulo   string `json:"titulo"`
		Nota     string `json:"nota"`
		Derogado bool   `json:"derogado"`
	}
	var cambios []cambioDetalle
	modificados := 0
	for _, a := range articulos {
		prevH, had := prevHashes[a.Slug]
		if !had || prevH != a.HashVigente {
			modificados++
			if len(cambios) < 25 {
				cambios = append(cambios, cambioDetalle{
					Slug:     a.Slug,
					Titulo:   a.Titulo,
					Nota:     a.NotaMod,
					Derogado: a.Derogado,
				})
			}
		}
	}
	cambiosJSON, _ := json.Marshal(cambios)

	auditedInt := 0
	if audited {
		auditedInt = 1
	}

	err = e.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM normas_descartadas WHERE id_boe=?`, meta.IDBOE); err != nil {
			return err
		}

		// Upsert norm row
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO normas(
			   id_boe, titulo, rango, ambito, relevancia,
			   fecha_disposicion, fecha_publicacion, fecha_vigencia, fecha_actualizacion_boe,
			   estatus_derogacion, fecha_derogacion, estatus_anulacion, fecha_anulacion,
			   vigencia_agotada, proxima_vigencia_boe, url_eli,
			   sin_articulado, total_articulos, total_bloques, articulos_con_historial,
			   modificados_ultima, ultimos_cambios_json, actualizado_local,
			   historial_completo, remisiones_pendientes, metadatos_auditados
			 ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0,?,?,?,?,?,?,1,1,?)
			 ON CONFLICT(id_boe) DO UPDATE SET
			   titulo=excluded.titulo, rango=excluded.rango, ambito=excluded.ambito,
			   relevancia=excluded.relevancia,
			   fecha_disposicion=excluded.fecha_disposicion,
			   fecha_publicacion=excluded.fecha_publicacion,
			   fecha_vigencia=excluded.fecha_vigencia,
			   fecha_actualizacion_boe=excluded.fecha_actualizacion_boe,
			   estatus_derogacion=excluded.estatus_derogacion,
			   fecha_derogacion=excluded.fecha_derogacion,
			   estatus_anulacion=excluded.estatus_anulacion,
			   fecha_anulacion=excluded.fecha_anulacion,
			   vigencia_agotada=excluded.vigencia_agotada,
			   proxima_vigencia_boe=excluded.proxima_vigencia_boe,
			   url_eli=excluded.url_eli,
			   sin_articulado=0,
			   total_articulos=excluded.total_articulos,
			   total_bloques=excluded.total_bloques,
			   articulos_con_historial=excluded.articulos_con_historial,
			   modificados_ultima=excluded.modificados_ultima,
			   ultimos_cambios_json=excluded.ultimos_cambios_json,
			   actualizado_local=excluded.actualizado_local,
			   historial_completo=1,
			   remisiones_pendientes=1,
			   metadatos_auditados=CASE WHEN excluded.metadatos_auditados=1 THEN 1 ELSE normas.metadatos_auditados END`,
			meta.IDBOE, meta.Titulo, meta.Rango, meta.Ambito, relevancia,
			meta.FechaDisposicion, meta.FechaPublicacion, meta.FechaVigencia, meta.FechaActualizacionBOE,
			meta.EstatusDerogacion, meta.FechaDerogacion, meta.EstatusAnulacion, meta.FechaAnulacion,
			meta.VigenciaAgotada, proximaVig, meta.URLELI,
			len(articulos), len(bloques), conHistorial,
			modificados, string(cambiosJSON), fechaHoy, auditedInt,
		); err != nil {
			return err
		}

		// Replace aliases
		if _, err := tx.ExecContext(ctx, `DELETE FROM norma_alias WHERE id_boe=?`, meta.IDBOE); err != nil {
			return err
		}
		allAliases := make([]string, 0, len(autoAliases)+len(groqAliases))
		seenAlias := map[string]bool{}
		for _, a := range autoAliases {
			origen := "auto"
			for _, tr := range boe.AliasTroncales[meta.IDBOE] {
				if tr == a {
					origen = "troncal"
					break
				}
			}
			if !seenAlias[a] {
				seenAlias[a] = true
				allAliases = append(allAliases, a)
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO norma_alias(id_boe, alias, origen) VALUES(?,?,?)`, meta.IDBOE, a, origen); err != nil {
					return err
				}
			}
		}
		for _, a := range groqAliases {
			if !seenAlias[a] {
				seenAlias[a] = true
				allAliases = append(allAliases, a)
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO norma_alias(id_boe, alias, origen) VALUES(?,?, 'groq')`, meta.IDBOE, a); err != nil {
					return err
				}
			}
		}

		// Replace bloques/articulos/versiones (cascade deletes children)
		if _, err := tx.ExecContext(ctx, `DELETE FROM bloques WHERE id_boe=?`, meta.IDBOE); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM fts_normas WHERE id_boe=?`, meta.IDBOE); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM fts_articulos WHERE id_boe=?`, meta.IDBOE); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO fts_normas(id_boe, titulo, alias_texto, rango, ambito) VALUES(?,?,?,?,?)`,
			meta.IDBOE, meta.Titulo, strings.Join(allAliases, " "), meta.Rango, meta.Ambito,
		); err != nil {
			return err
		}

		stmtArt, err := tx.PrepareContext(ctx,
			`INSERT INTO articulos(
			   id_boe, bloque_id, bloque_slug, slug, orden, titulo,
			   libro, titulo_norma, capitulo, seccion, derogado, proxima_vigencia,
			   nota_mod, tiene_historial, hash_vigente, markdown_vigente, html_vigente
			 ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmtArt.Close()

		stmtVer, err := tx.PrepareContext(ctx,
			`INSERT INTO articulo_versiones(
			   articulo_id, orden, vigente_desde, vigente_hasta,
			   id_norma_redaccion, nota_mod, titulo, markdown, html, hash_contenido, es_actual
			 ) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmtVer.Close()

		stmtFTS, err := tx.PrepareContext(ctx,
			`INSERT INTO fts_articulos(id_boe, bloque_slug, art_slug, titulo, texto_vigente) VALUES(?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmtFTS.Close()

		artOrder := 0
		for bIdx, b := range bloques {
			resB, err := tx.ExecContext(ctx,
				`INSERT INTO bloques(id_boe, slug, orden, nombre, libro, rango_texto) VALUES(?,?,?,?,?,?)`,
				meta.IDBOE, b.Slug, bIdx, b.Nombre, b.Libro, b.RangoTexto,
			)
			if err != nil {
				return err
			}
			bloqueID, err := resB.LastInsertId()
			if err != nil {
				return err
			}

			for _, a := range b.Articulos {
				artOrder++
				derInt := 0
				if a.Derogado {
					derInt = 1
				}
				histInt := 0
				if len(a.Versiones) > 1 {
					histInt = 1
				}
				resA, err := stmtArt.ExecContext(ctx,
					meta.IDBOE, bloqueID, b.Slug, a.Slug, artOrder, a.Titulo,
					a.Libro, a.TituloNorma, a.Capitulo, a.Seccion, derInt, a.ProximaVigencia,
					a.NotaMod, histInt, a.HashVigente, db.CompressText(a.MarkdownVigente), "",
				)
				if err != nil {
					return err
				}
				artID, err := resA.LastInsertId()
				if err != nil {
					return err
				}
				for vIdx, v := range a.Versiones {
					esAct := 0
					if v.EsActual {
						esAct = 1
					}
					// Current version markdown is stored once on articulos; historical versions are zlib-compressed.
					var verMD any = db.CompressText(v.Markdown)
					if v.EsActual {
						verMD = []byte{}
					}
					if _, err := stmtVer.ExecContext(ctx,
						artID, vIdx, v.VigenteDesde, v.VigenteHasta,
						v.IDNormaRedaccion, v.NotaMod, v.Titulo, verMD, "", v.Hash, esAct,
					); err != nil {
						return err
					}
				}
				if !a.Derogado {
					plain := boe.PlainTextForSearch(a.MarkdownVigente)
					if plain != "" {
						if _, err := stmtFTS.ExecContext(ctx, meta.IDBOE, b.Slug, a.Slug, a.Titulo, plain); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	})
	if err == nil && len(prevHashes) > 0 && modificados > 0 && e.onLawUpdated != nil {
		go e.onLawUpdated(context.Background(), meta.IDBOE)
	}
	return false, err
}

func (e *Engine) persistEmptyNorma(ctx context.Context, meta boe.CatalogItem, fechaHoy string, rel int, aliases []string, audited bool) error {
	aud := 0
	if audited {
		aud = 1
	}
	return e.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO normas(
			   id_boe, titulo, rango, ambito, relevancia,
			   fecha_disposicion, fecha_publicacion, fecha_vigencia, fecha_actualizacion_boe,
			   estatus_derogacion, fecha_derogacion, estatus_anulacion, fecha_anulacion,
			   vigencia_agotada, url_eli, sin_articulado, total_articulos, total_bloques,
			   actualizado_local, historial_completo, remisiones_pendientes, metadatos_auditados
			 ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,0,0,?,1,0,?)
			 ON CONFLICT(id_boe) DO UPDATE SET
			   titulo=excluded.titulo, sin_articulado=1, actualizado_local=excluded.actualizado_local`,
			meta.IDBOE, meta.Titulo, meta.Rango, meta.Ambito, rel,
			meta.FechaDisposicion, meta.FechaPublicacion, meta.FechaVigencia, meta.FechaActualizacionBOE,
			meta.EstatusDerogacion, meta.FechaDerogacion, meta.EstatusAnulacion, meta.FechaAnulacion,
			meta.VigenciaAgotada, meta.URLELI, fechaHoy, aud,
		)
		return err
	})
}

// RunAudit queries /metadatos for norms missing vigencia/derogacion dates.
func (e *Engine) RunAudit(ctx context.Context, limit int) (int, int, error) {
	if limit <= 0 {
		limit = e.cfg.AuditBatchLimit
	}
	runID, _ := e.db.StartSyncRun(ctx, "audit_metadatos")
	rows, err := e.db.SQL().QueryContext(ctx,
		`SELECT id_boe, estatus_derogacion, fecha_derogacion, estatus_anulacion, fecha_anulacion,
		        fecha_vigencia, fecha_disposicion, url_eli
		 FROM normas
		 WHERE metadatos_auditados = 0
		    OR fecha_vigencia = ''
		    OR ((vigencia_agotada='S' OR estatus_derogacion='S' OR estatus_anulacion='S')
		        AND fecha_derogacion='' AND fecha_anulacion='')
		 ORDER BY CASE WHEN vigencia_agotada='S' THEN 0 ELSE 1 END,
		          CASE WHEN fecha_vigencia='' THEN 0 ELSE 1 END
		 LIMIT ?`, limit)
	if err != nil {
		_ = e.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return 0, 0, err
	}
	type cand struct {
		id, eDer, fDer, eAnu, fAnu, fVig, fDisp, eli string
	}
	var list []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.eDer, &c.fDer, &c.eAnu, &c.fAnu, &c.fVig, &c.fDisp, &c.eli); err == nil {
			list = append(list, c)
		}
	}
	_ = rows.Close()

	audited, enriched := 0, 0
	for _, c := range list {
		if ctx.Err() != nil {
			break
		}
		md, err := e.client.FetchMetadatosJSON(ctx, c.id)
		if err != nil {
			continue
		}
		meta := boe.CatalogItem{
			IDBOE:             c.id,
			EstatusDerogacion: c.eDer,
			FechaDerogacion:   c.fDer,
			EstatusAnulacion:  c.eAnu,
			FechaAnulacion:    c.fAnu,
			FechaVigencia:     c.fVig,
			FechaDisposicion:  c.fDisp,
			URLELI:            c.eli,
		}
		changed := applyMetadataMap(&meta, md)
		err = e.db.WithWriteLock(func() error {
			_, err := e.db.SQL().ExecContext(ctx,
				`UPDATE normas SET estatus_derogacion=?, fecha_derogacion=?, estatus_anulacion=?, fecha_anulacion=?,
				 fecha_vigencia=?, fecha_disposicion=?, url_eli=?, metadatos_auditados=1 WHERE id_boe=?`,
				meta.EstatusDerogacion, meta.FechaDerogacion, meta.EstatusAnulacion, meta.FechaAnulacion,
				meta.FechaVigencia, meta.FechaDisposicion, meta.URLELI, meta.IDBOE,
			)
			return err
		})
		if err == nil {
			audited++
			if changed {
				enriched++
			}
		}
	}
	summary := fmt.Sprintf("auditadas=%d, enriquecidas=%d", audited, enriched)
	_ = e.db.FinishSyncRun(ctx, runID, "ok", summary, "")
	return audited, enriched, nil
}

// RunGC purges excluded ranks, norms repealed > RetentionYears ago, or repealed
// without a known date, cleaning remisiones and FTS5 tables too.
func (e *Engine) RunGC(ctx context.Context) (int, error) {
	runID, _ := e.db.StartSyncRun(ctx, "gc")
	now := time.Now().UTC()
	rows, err := e.db.SQL().QueryContext(ctx,
		`SELECT id_boe, rango, estatus_derogacion, fecha_derogacion, estatus_anulacion, fecha_anulacion, vigencia_agotada
		 FROM normas`)
	if err != nil {
		_ = e.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return 0, err
	}
	var toPurge []string
	for rows.Next() {
		var id, rango, eDer, fDer, eAnu, fAnu, vigAg string
		if err := rows.Scan(&id, &rango, &eDer, &fDer, &eAnu, &fAnu, &vigAg); err != nil {
			continue
		}
		if boe.IsExcludedRango(rango) {
			toPurge = append(toPurge, id)
			continue
		}
		esBaja := eDer == "S" || eAnu == "S" || vigAg == "S"
		fBaja := fDer
		if fBaja == "" {
			fBaja = fAnu
		}
		if fBaja != "" && boe.OlderThanYears(fBaja, now, e.cfg.RetentionYears) {
			toPurge = append(toPurge, id)
		} else if esBaja && fBaja == "" {
			toPurge = append(toPurge, id)
		}
	}
	_ = rows.Close()

	if len(toPurge) == 0 {
		_ = e.db.FinishSyncRun(ctx, runID, "ok", "purgadas=0", "")
		return 0, nil
	}

	err = e.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		for _, id := range toPurge {
			_, _ = tx.ExecContext(ctx, `DELETE FROM normas WHERE id_boe=?`, id)
			_, _ = tx.ExecContext(ctx, `DELETE FROM fts_normas WHERE id_boe=?`, id)
			_, _ = tx.ExecContext(ctx, `DELETE FROM fts_articulos WHERE id_boe=?`, id)
			_, _ = tx.ExecContext(ctx, `DELETE FROM remisiones_normas WHERE origen_id_boe=? OR destino_id_boe=?`, id, id)
			_, _ = tx.ExecContext(ctx, `DELETE FROM remisiones_articulos WHERE origen_id_boe=? OR destino_id_boe=?`, id, id)
			_, _ = tx.ExecContext(ctx, `DELETE FROM novedades_eventos WHERE id_boe=?`, id)
		}
		return nil
	})
	if err != nil {
		_ = e.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return 0, err
	}
	_ = e.db.Optimize(ctx)
	_ = e.db.FinishSyncRun(ctx, runID, "ok", fmt.Sprintf("purgadas=%d", len(toPurge)), "")
	return len(toPurge), nil
}

// RecalcBlacklist re-evaluates normas_descartadas against the current RetentionYears.
// Entries whose motivo is a valid repeal/annulment date now within RetentionYears are
// removed from the blacklist so the next sync can import them. Entries without a date
// or still older than RetentionYears remain untouched.
func (e *Engine) RecalcBlacklist(ctx context.Context) (removed int, kept int, err error) {
	runID, _ := e.db.StartSyncRun(ctx, "recalc-blacklist")
	now := time.Now().UTC()

	rows, err := e.db.SQL().QueryContext(ctx, `SELECT id_boe, motivo FROM normas_descartadas`)
	if err != nil {
		_ = e.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return 0, 0, err
	}
	var toRemove []string
	for rows.Next() {
		var id, motivo string
		if rows.Scan(&id, &motivo) != nil {
			continue
		}
		m := strings.TrimSpace(motivo)
		iso := boe.FormatDateISO(m)
		if iso != "" && !boe.OlderThanYears(iso, now, e.cfg.RetentionYears) {
			toRemove = append(toRemove, id)
		} else {
			kept++
		}
	}
	_ = rows.Close()

	if len(toRemove) > 0 {
		err = e.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
			for _, id := range toRemove {
				if _, e := tx.ExecContext(ctx, `DELETE FROM normas_descartadas WHERE id_boe=?`, id); e != nil {
					return e
				}
			}
			return nil
		})
		if err != nil {
			_ = e.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
			return 0, kept, err
		}
	}
	removed = len(toRemove)
	summary := fmt.Sprintf("retencion=%da, liberadas=%d, mantenidas=%d", e.cfg.RetentionYears, removed, kept)
	_ = e.db.FinishSyncRun(ctx, runID, "ok", summary, "")
	return removed, kept, nil
}

// RebuildNovedades regenerates novedades_eventos (last 30 days + next 30d vacatio legis).
func (e *Engine) RebuildNovedades(ctx context.Context) error {
	now := time.Now().UTC()
	hoyISO := now.Format("2006-01-02")
	hace30 := now.AddDate(0, 0, -30).Format("2006-01-02")
	en30 := now.AddDate(0, 0, 30).Format("2006-01-02")

	rows, err := e.db.SQL().QueryContext(ctx,
		`SELECT id_boe, fecha_publicacion, fecha_actualizacion_boe, fecha_derogacion,
		        proxima_vigencia_boe, modificados_ultima, ultimos_cambios_json
		 FROM normas WHERE sin_articulado = 0`)
	if err != nil {
		return err
	}
	type ev struct {
		id, tipo, fecha, cambios string
		mod                      int
	}
	var events []ev
	for rows.Next() {
		var id, fPub, fAct, fDer, fProx, cambios string
		var mod int
		if err := rows.Scan(&id, &fPub, &fAct, &fDer, &fProx, &mod, &cambios); err != nil {
			continue
		}
		pPub := boe.FormatDateISO(fPub)
		pAct := boe.FormatDateISO(fAct)
		pDer := boe.FormatDateISO(fDer)
		pProx := boe.FormatDateISO(fProx)

		tipo, fecha := "", ""
		if pDer != "" && pDer >= hace30 && pDer <= hoyISO {
			tipo, fecha = "derogacion", pDer
		} else if pPub != "" && pPub >= hace30 && pPub <= hoyISO {
			tipo, fecha = "nueva_norma", pPub
		} else if pAct != "" && pAct >= hace30 && pAct <= hoyISO {
			tipo, fecha = "reforma_consolidada", pAct
		}
		if tipo != "" {
			events = append(events, ev{id: id, tipo: tipo, fecha: fecha, mod: mod, cambios: cambios})
		}
		if pProx != "" && pProx > hoyISO && pProx <= en30 {
			events = append(events, ev{id: id, tipo: "proxima_entrada_vigor", fecha: pProx, mod: 0, cambios: "[]"})
		}
	}
	_ = rows.Close()

	return e.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM novedades_eventos`); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO novedades_eventos(id_boe, tipo, fecha, modificados, cambios_json) VALUES(?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, item := range events {
			if _, err := stmt.ExecContext(ctx, item.id, item.tipo, item.fecha, item.mod, item.cambios); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *Engine) isExpiredDerog(fDer, fAnu string, now time.Time) bool {
	if fDer != "" && boe.OlderThanYears(fDer, now, e.cfg.RetentionYears) {
		return true
	}
	if fAnu != "" && boe.OlderThanYears(fAnu, now, e.cfg.RetentionYears) {
		return true
	}
	return false
}

func isDerogadaSinFecha(m boe.CatalogItem) bool {
	baja := m.EstatusDerogacion == "S" || m.EstatusAnulacion == "S" || m.VigenciaAgotada == "S"
	return baja && m.FechaDerogacion == "" && m.FechaAnulacion == ""
}

func prioridadAmbito(ambito string) int {
	a := strings.ToLower(ambito)
	if strings.Contains(a, "auton") {
		return 2
	}
	if strings.Contains(a, "estatal") || strings.Contains(a, "europ") {
		return 0
	}
	return 1
}

func (e *Engine) deleteFromQueue(ctx context.Context, idBoe string) error {
	return e.db.WithWriteLock(func() error {
		_, err := e.db.SQL().ExecContext(ctx, `DELETE FROM sync_queue WHERE id_boe=?`, idBoe)
		return err
	})
}

func (e *Engine) markQueueError(ctx context.Context, idBoe, errMsg string) error {
	return e.db.WithWriteLock(func() error {
		_, err := e.db.SQL().ExecContext(ctx,
			`UPDATE sync_queue SET attempts = attempts + 1, last_error = ? WHERE id_boe = ?`,
			errMsg, idBoe,
		)
		return err
	})
}

func applyMetadataMap(meta *boe.CatalogItem, md map[string]any) bool {
	get := func(k string) string {
		if v, ok := md[k]; ok && v != nil {
			return strings.TrimSpace(fmt.Sprint(v))
		}
		return ""
	}
	changed := false
	set := func(dst *string, val string) {
		if val != "" && *dst != val {
			*dst = val
			changed = true
		}
	}
	set(&meta.EstatusDerogacion, get("estatus_derogacion"))
	set(&meta.FechaDerogacion, get("fecha_derogacion"))
	set(&meta.EstatusAnulacion, get("estatus_anulacion"))
	set(&meta.FechaAnulacion, get("fecha_anulacion"))
	set(&meta.FechaVigencia, get("fecha_vigencia"))
	set(&meta.FechaDisposicion, get("fecha_disposicion"))
	set(&meta.URLELI, get("url_eli"))
	return changed
}

package web

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
	"github.com/Derechomasterwebs/leyessistema/internal/pdf"
	"github.com/Derechomasterwebs/leyessistema/internal/timemachine"
)

func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "API de Legislación Española Consolidada (BOE) — leyesserver",
			"version":     s.version,
			"description": "API dinámica respaldada por SQLite FTS5 con legislación consolidada del BOE, historial temporal, concordancias y bundles offline.",
		},
		"servers": []map[string]string{{"url": s.cfg.SiteURL}},
		"paths": map[string]any{
			"/api/v1/catalogo.json": map[string]any{
				"get": map[string]any{"operationId": "getCatalogo", "summary": "Lista normas consolidadas indexadas (admite limit/offset/ambito)."},
			},
			"/api/v1/novedades.json": map[string]any{
				"get": map[string]any{"operationId": "getNovedades", "summary": "Novedades normativas de los últimos 30 días y vacatio legis."},
			},
			"/api/v1/tablon": map[string]any{
				"get": map[string]any{"operationId": "getTablon", "summary": "Tablón cronológico de cambios normativos (últimos 180 días)."},
			},
			"/api/v1/search": map[string]any{
				"get": map[string]any{"operationId": "search", "summary": "Búsqueda FTS5 en normas, artículos y jurisprudencia TS."},
			},
			"/api/v1/normas/{idBoe}.json": map[string]any{
				"get": map[string]any{"operationId": "getIndiceNorma", "summary": "Índice estructurado por Títulos y artículos de una norma."},
			},
			"/api/v1/normas/{idBoe}/articulos/{artSlug}/concordancias": map[string]any{
				"get": map[string]any{"operationId": "getConcordancias", "summary": "Grafo bidireccional de citas para un artículo."},
			},
			"/api/v1/normas/{idBoe}/offline-bundle": map[string]any{
				"get": map[string]any{"operationId": "getOfflineBundle", "summary": "Paquete compacto de una norma favorita para lectura offline."},
			},
			"/leyes/{idBoe}/{bloque}.md": map[string]any{
				"get": map[string]any{"operationId": "getBloqueMarkdown", "summary": "Texto consolidado en Markdown (con historial) de un Título."},
			},
		},
	})
}

func (s *Server) handleAPICatalogo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ambito := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("ambito")))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

	q := `SELECT id_boe, titulo, rango, ambito, relevancia, fecha_publicacion, fecha_vigencia,
	             fecha_actualizacion_boe, estatus_derogacion, fecha_derogacion, total_articulos, total_bloques
	      FROM normas WHERE sin_articulado=0`
	var args []any
	switch ambito {
	case "estatal":
		q += ` AND LOWER(ambito) LIKE '%estatal%'`
	case "autonomico":
		q += ` AND LOWER(ambito) LIKE '%auton%'`
	case "europeo":
		q += ` AND LOWER(ambito) LIKE '%europ%'`
	}
	q += ` ORDER BY id_boe ASC`
	if limit > 0 {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, limit, offset)
	}

	rows, err := s.db.SQL().QueryContext(ctx, q, args...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	aliasMap := map[string][]string{}
	if aRows, aErr := s.db.SQL().QueryContext(ctx, `SELECT id_boe, alias FROM norma_alias`); aErr == nil {
		for aRows.Next() {
			var id, al string
			if aRows.Scan(&id, &al) == nil {
				aliasMap[id] = append(aliasMap[id], al)
			}
		}
		_ = aRows.Close()
	}

	normas := make([]map[string]any, 0)
	for rows.Next() {
		var id, tit, rango, amb, fPub, fVig, fAct, eDer, fDer string
		var rel, tArt, tBloq int
		if rows.Scan(&id, &tit, &rango, &amb, &rel, &fPub, &fVig, &fAct, &eDer, &fDer, &tArt, &tBloq) != nil {
			continue
		}
		aliases := aliasMap[id]
		if aliases == nil {
			aliases = []string{}
		}
		normas = append(normas, map[string]any{
			"idBoe":                 id,
			"titulo":                tit,
			"rango":                 rango,
			"ambito":                amb,
			"relevancia":            rel,
			"alias":                 aliases,
			"fechaPublicacion":      fPub,
			"fechaVigencia":         fVig,
			"fechaActualizacionBoe": fAct,
			"estatusDerogacion":     eDer,
			"fechaDerogacion":       fDer,
			"totalArticulos":        tArt,
			"totalBloques":          tBloq,
			"urlPublica":            s.cfg.SiteURL + "/l/" + id + "/title1",
			"urlApiIndice":          s.cfg.SiteURL + "/api/v1/normas/" + id + ".json",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"actualizado": s.db.GetConfig(ctx, "ultima_sync_utc", time.Now().UTC().Format(time.RFC3339)),
		"siteUrl":     s.cfg.SiteURL,
		"totalNormas": len(normas),
		"normas":      normas,
	})
}

func (s *Server) handleAPINovedades(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.SQL().QueryContext(r.Context(),
		`SELECT e.id_boe, n.titulo, n.rango, n.ambito, e.tipo, e.fecha, e.modificados
		 FROM novedades_eventos e JOIN normas n ON n.id_boe=e.id_boe
		 ORDER BY e.fecha DESC, e.id_boe DESC`)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	items := make([]map[string]any, 0)
	for rows.Next() {
		var id, tit, rango, amb, tipo, fecha string
		var mod int
		if rows.Scan(&id, &tit, &rango, &amb, &tipo, &fecha, &mod) == nil {
			items = append(items, map[string]any{
				"idBoe": id, "titulo": tit, "rango": rango, "ambito": amb,
				"tipo": tipo, "fecha": fecha, "modificados": mod,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(items), "items": items})
}

func (s *Server) handleAPITablon(w http.ResponseWriter, r *http.Request) {
	hace180 := time.Now().UTC().AddDate(0, 0, -180).Format("20060102")
	rows, err := s.db.SQL().QueryContext(r.Context(),
		`SELECT id_boe, titulo, rango, ambito, estatus_derogacion, fecha_publicacion, fecha_actualizacion_boe, fecha_derogacion
		 FROM normas WHERE sin_articulado=0 AND (fecha_derogacion >= ? OR fecha_actualizacion_boe >= ? OR fecha_publicacion >= ?)
		 ORDER BY COALESCE(NULLIF(fecha_derogacion,''), NULLIF(fecha_actualizacion_boe,''), fecha_publicacion) DESC LIMIT 500`,
		hace180, hace180, hace180)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	entradas := make([]map[string]any, 0)
	for rows.Next() {
		var id, tit, rango, amb, eDer, fPub, fAct, fDer string
		if rows.Scan(&id, &tit, &rango, &amb, &eDer, &fPub, &fAct, &fDer) == nil {
			entradas = append(entradas, map[string]any{
				"idBoe": id, "titulo": tit, "rango": rango, "ambito": amb,
				"fechaPublicacion": fPub, "fechaActualizacionBoe": fAct, "fechaDerogacion": fDer,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(entradas), "entradas": entradas})
}

func (s *Server) handleAPISearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	ambito := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("ambito")))
	ccaa := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("ccaa")))
	if ambito == "autonomico" && ccaa != "" {
		ambito = "autonomico:" + ccaa
	}
	fecha := sanitizeDate(r.URL.Query().Get("fecha"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	res, err := s.search.Global(r.Context(), q, ambito, fecha, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAPINormasDispatch(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/normas/"), "/")
	if rest == "cards" {
		s.handleAPINormaCards(w, r)
		return
	}
	if strings.HasSuffix(rest, ".json") {
		idBoe := strings.ToUpper(strings.TrimSuffix(rest, ".json"))
		if !rxBOEID.MatchString(idBoe) {
			http.NotFound(w, r)
			return
		}
		s.handleAPINormaIndice(w, r, idBoe)
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || !rxBOEID.MatchString(parts[0]) {
		http.NotFound(w, r)
		return
	}
	idBoe := strings.ToUpper(parts[0])
	switch {
	case len(parts) == 2 && parts[1] == "offline-bundle":
		s.handleAPIOfflineBundle(w, r, idBoe)
	case len(parts) == 2 && parts[1] == "relacionadas":
		s.handleAPIRelacionadas(w, r, idBoe)
	case len(parts) == 4 && parts[1] == "articulos" && parts[3] == "concordancias":
		s.handleAPIConcordancias(w, r, idBoe, strings.ToLower(parts[2]))
	case len(parts) == 4 && parts[1] == "articulos" && parts[3] == "jurisprudencia":
		cd := sanitizeDate(r.URL.Query().Get("fecha"))
		writeJSON(w, http.StatusOK, s.loadJurisForNorma(r.Context(), idBoe, strings.ToLower(parts[2]), cd))
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleAPIRelacionadas(w http.ResponseWriter, r *http.Request, idBoe string) {
	rows, err := s.db.SQL().QueryContext(r.Context(),
		`SELECT id, titulo FROM (
		   SELECT destino_id_boe AS id, 2 AS w FROM remisiones_normas WHERE origen_id_boe=?
		   UNION ALL
		   SELECT origen_id_boe AS id, 1 AS w FROM remisiones_normas WHERE destino_id_boe=?
		 ) t
		 JOIN normas n ON n.id_boe = t.id
		 WHERE t.id <> ? AND n.sin_articulado=0
		 GROUP BY t.id
		 ORDER BY SUM(t.w) DESC, n.relevancia DESC
		 LIMIT 12`, idBoe, idBoe, idBoe)
	out := make([]map[string]string, 0)
	if err == nil {
		for rows.Next() {
			var id, tit string
			if rows.Scan(&id, &tit) == nil {
				out = append(out, map[string]string{"idBoe": id, "titulo": tit})
			}
		}
		_ = rows.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{"idBoe": idBoe, "relacionadas": out})
}

func (s *Server) handleAPINormaCards(w http.ResponseWriter, r *http.Request) {
	rawIDs := strings.Split(r.URL.Query().Get("ids"), ",")
	var ids []string
	seen := map[string]bool{}
	for _, x := range rawIDs {
		id := strings.ToUpper(strings.TrimSpace(x))
		if rxBOEID.MatchString(id) && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
		if len(ids) >= 20 {
			break
		}
	}
	cd := sanitizeDate(r.URL.Query().Get("fecha"))
	cards := s.loadLawCardsByIDs(r.Context(), ids, cd)
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards})
}

func (s *Server) handleAPIJurisHTML(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var mdRaw []byte
	var htmlStr string
	if err := s.db.SQL().QueryRowContext(r.Context(),
		`SELECT markdown, html FROM jurisprudencia_notas WHERE id=?`, id).Scan(&mdRaw, &htmlStr); err != nil {
		http.NotFound(w, r)
		return
	}
	if htmlStr == "" && len(mdRaw) > 0 {
		htmlStr = boe.RenderJurisMarkdownToHTML(db.DecompressText(mdRaw))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(htmlStr))
}

func (s *Server) handleAPINormaIndice(w http.ResponseWriter, r *http.Request, idBoe string) {
	ctx := r.Context()
	n, err := s.loadNormaRow(ctx, idBoe)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	bloques := s.loadBloques(ctx, idBoe)
	outBloques := make([]map[string]any, 0, len(bloques))
	for _, b := range bloques {
		rows, err := s.db.SQL().QueryContext(ctx,
			`SELECT slug, titulo, derogado FROM articulos WHERE id_boe=? AND bloque_slug=? ORDER BY orden ASC`, idBoe, b.Slug)
		arts := make([]map[string]any, 0)
		if err == nil {
			for rows.Next() {
				var slug, tit string
				var der int
				if rows.Scan(&slug, &tit, &der) == nil {
					arts = append(arts, map[string]any{"id": slug, "titulo": tit, "derogado": der != 0})
				}
			}
			_ = rows.Close()
		}
		outBloques = append(outBloques, map[string]any{
			"slug":           b.Slug,
			"nombre":         b.Nombre,
			"totalArticulos": len(arts),
			"urlMarkdown":    fmt.Sprintf("%s/leyes/%s/%s.md", s.cfg.SiteURL, idBoe, b.Slug),
			"urlPublica":     fmt.Sprintf("%s/l/%s/%s", s.cfg.SiteURL, idBoe, b.Slug),
			"articulos":      arts,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"idBoe":                 n.IDBOE,
		"titulo":                n.Titulo,
		"rango":                 n.Rango,
		"ambito":                n.Ambito,
		"fechaPublicacion":      n.FechaPublicacion,
		"fechaVigencia":         n.FechaVigencia,
		"fechaActualizacionBoe": n.FechaActualizacionBOE,
		"estatusDerogacion":     n.EstatusDerogacion,
		"fechaDerogacion":       n.FechaDerogacion,
		"urlPublica":            s.cfg.SiteURL + "/l/" + idBoe + "/title1",
		"bloques":               outBloques,
	})
}

func (s *Server) handleAPIConcordancias(w http.ResponseWriter, r *http.Request, idBoe, artSlug string) {
	ctx := r.Context()
	// Outgoing citations from this article (same or other laws)
	citas := make([]map[string]string, 0)
	cRows, err := s.db.SQL().QueryContext(ctx,
		`SELECT r.destino_id_boe, r.destino_art_slug, r.texto,
		        COALESCE(n.titulo, r.destino_id_boe),
		        COALESCE(a.bloque_slug, 'title1'),
		        COALESCE(a.titulo, '')
		 FROM remisiones_articulos r
		 LEFT JOIN normas n ON n.id_boe = r.destino_id_boe
		 LEFT JOIN articulos a ON a.id_boe = r.destino_id_boe AND a.slug = r.destino_art_slug
		 WHERE r.origen_id_boe=? AND r.origen_art_slug=?
		 ORDER BY (r.destino_id_boe = ?) DESC, r.destino_id_boe ASC, r.destino_art_slug ASC
		 LIMIT 60`, idBoe, artSlug, idBoe)
	if err == nil {
		for cRows.Next() {
			var dID, dArt, txt, dTit, dBloque, dArtTit string
			if cRows.Scan(&dID, &dArt, &txt, &dTit, &dBloque, &dArtTit) == nil {
				citas = append(citas, map[string]string{
					"idBoe": dID, "articulo": dArt, "texto": txt,
					"tituloDestino": dTit, "bloqueDestino": dBloque, "tituloArticulo": dArtTit,
				})
			}
		}
		_ = cRows.Close()
	}

	// Incoming citations from other articles (same or other laws) pointing to THIS article
	citadoPorArts := make([]map[string]string, 0)
	inRows, err := s.db.SQL().QueryContext(ctx,
		`SELECT r.origen_id_boe, r.origen_art_slug, r.texto,
		        COALESCE(n.titulo, r.origen_id_boe),
		        COALESCE(a.bloque_slug, 'title1'),
		        COALESCE(a.titulo, r.origen_art_slug)
		 FROM remisiones_articulos r
		 LEFT JOIN normas n ON n.id_boe = r.origen_id_boe
		 LEFT JOIN articulos a ON a.id_boe = r.origen_id_boe AND a.slug = r.origen_art_slug
		 WHERE r.destino_id_boe=? AND r.destino_art_slug=?
		 ORDER BY (r.origen_id_boe = ?) DESC, r.origen_id_boe ASC, r.origen_art_slug ASC
		 LIMIT 60`, idBoe, artSlug, idBoe)
	if err == nil {
		for inRows.Next() {
			var oID, oArt, txt, oTit, oBloque, oArtTit string
			if inRows.Scan(&oID, &oArt, &txt, &oTit, &oBloque, &oArtTit) == nil {
				citadoPorArts = append(citadoPorArts, map[string]string{
					"idBoe": oID, "articulo": oArt, "texto": txt,
					"tituloOrigen": oTit, "bloqueOrigen": oBloque, "tituloArticulo": oArtTit,
				})
			}
		}
		_ = inRows.Close()
	}

	salientes := make([]map[string]string, 0)
	sRows, err := s.db.SQL().QueryContext(ctx,
		`SELECT r.destino_id_boe, r.relacion, COALESCE(n.titulo, '')
		 FROM remisiones_normas r LEFT JOIN normas n ON n.id_boe=r.destino_id_boe
		 WHERE r.origen_id_boe=? LIMIT 30`, idBoe)
	if err == nil {
		for sRows.Next() {
			var dID, rel, tit string
			if sRows.Scan(&dID, &rel, &tit) == nil {
				salientes = append(salientes, map[string]string{"idBoe": dID, "relacion": rel, "titulo": tit})
			}
		}
		_ = sRows.Close()
	}

	citadaPor := make([]map[string]string, 0)
	eRows, err := s.db.SQL().QueryContext(ctx,
		`SELECT r.origen_id_boe, r.relacion, COALESCE(n.titulo, '')
		 FROM remisiones_normas r LEFT JOIN normas n ON n.id_boe=r.origen_id_boe
		 WHERE r.destino_id_boe=? LIMIT 30`, idBoe)
	if err == nil {
		for eRows.Next() {
			var oID, rel, tit string
			if eRows.Scan(&oID, &rel, &tit) == nil {
				citadaPor = append(citadaPor, map[string]string{"idBoe": oID, "relacion": rel, "titulo": tit})
			}
		}
		_ = eRows.Close()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"citasArticulo":      citas,
		"citadoPorArticulos": citadoPorArts,
		"citasSalientes":     salientes,
		"citadaPor":          citadaPor,
	})
}

func (s *Server) handleAPIOfflineBundle(w http.ResponseWriter, r *http.Request, idBoe string) {
	ctx := r.Context()
	n, err := s.loadNormaRow(ctx, idBoe)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT bloque_slug, slug, titulo, derogado, markdown_vigente FROM articulos WHERE id_boe=? ORDER BY orden ASC`, idBoe)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	arts := make([]map[string]any, 0)
	for rows.Next() {
		var bSlug, slug, tit string
		var mdRaw []byte
		var der int
		if rows.Scan(&bSlug, &slug, &tit, &der, &mdRaw) == nil {
			arts = append(arts, map[string]any{
				"bloque": bSlug, "id": slug, "titulo": tit, "derogado": der != 0, "md": db.DecompressText(mdRaw),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"idBoe":                 n.IDBOE,
		"titulo":                n.Titulo,
		"fechaActualizacionBoe": n.FechaActualizacionBOE,
		"articulos":             arts,
	})
}

func (s *Server) handleLegacyMarkdown(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/leyes/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || !rxBOEID.MatchString(parts[0]) || !strings.HasSuffix(parts[1], ".md") {
		http.NotFound(w, r)
		return
	}
	idBoe := strings.ToUpper(parts[0])
	bloque := strings.ToLower(strings.TrimSuffix(parts[1], ".md"))

	rows, err := s.db.SQL().QueryContext(r.Context(),
		`SELECT id, slug, markdown_vigente FROM articulos WHERE id_boe=? AND bloque_slug=? ORDER BY orden ASC`,
		idBoe, bloque)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer rows.Close()

	var sb strings.Builder
	count := 0
	for rows.Next() {
		var artID int64
		var slug string
		var mdRaw []byte
		if rows.Scan(&artID, &slug, &mdRaw) != nil {
			continue
		}
		md := db.DecompressText(mdRaw)
		if count > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString("<!-- ART:" + slug + " -->\n")
		sb.WriteString(strings.TrimSpace(md))

		vRows, vErr := s.db.SQL().QueryContext(r.Context(),
			`SELECT vigente_desde, vigente_hasta, id_norma_redaccion, nota_mod, markdown
			 FROM articulo_versiones WHERE articulo_id=? AND es_actual=0 ORDER BY orden ASC`, artID)
		if vErr == nil {
			hasHist := false
			for vRows.Next() {
				var desde, hasta, idNorma, nota string
				var vmdRaw []byte
				if vRows.Scan(&desde, &hasta, &idNorma, &nota, &vmdRaw) == nil {
					vmd := db.DecompressText(vmdRaw)
					if !hasHist {
						sb.WriteString("\n\n<!-- HISTORIAL_BOE -->\n\n## 📜 Historial de redacciones anteriores\n\n")
						hasHist = true
					} else {
						sb.WriteString("\n\n---\n\n")
					}
					cierre := hasta
					if cierre == "" {
						cierre = "reforma anterior"
					}
					fmt.Fprintf(&sb, "### Anterior (vigente hasta el %s", cierre)
					if desde != "" {
						fmt.Fprintf(&sb, " — en vigor desde %s", desde)
					}
					if idNorma != "" {
						fmt.Fprintf(&sb, " | redacción %s", idNorma)
					}
					sb.WriteString(")\n\n" + strings.TrimSpace(vmd))
				}
			}
			_ = vRows.Close()
		}
		count++
	}
	if count == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = w.Write([]byte(sb.String() + "\n"))
}

func (s *Server) handleNormaPDF(w http.ResponseWriter, r *http.Request, idBoe string) {
	ctx := r.Context()
	n, err := s.loadNormaRow(ctx, idBoe)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	cd := sanitizeDate(r.URL.Query().Get("fecha"))
	fPubISO := boe.FormatDateISO(n.FechaPublicacion)
	fVigISO := boe.FormatDateISO(n.FechaVigencia)
	fBajaISO := boe.FormatDateISO(n.FechaDerogacion)
	if fBajaISO == "" {
		fBajaISO = boe.FormatDateISO(n.FechaAnulacion)
	}
	yaDer := cd != "" && (n.EstatusDerogacion == "S" || n.EstatusAnulacion == "S" || n.VigenciaAgotada == "S") && fBajaISO != "" && fBajaISO <= cd

	bloques := s.loadBloques(ctx, idBoe)
	artViews, _ := s.loadArticuloViews(ctx, n, "", true, 0, 0, cd, fPubISO, fBajaISO, fVigISO, yaDer)

	var htmlBuf bytes.Buffer
	fechaEtq := fmt.Sprintf("Edición consolidada vigente (%s)", boe.FormatDateHuman(timemachine.HoyISO()))
	if cd != "" {
		fechaEtq = fmt.Sprintf("Edición Máquina del Tiempo (redacción vigente a %s)", boe.FormatDateHuman(cd))
	}
	htmlBuf.WriteString(`<!DOCTYPE html><html lang="es"><head><meta charset="utf-8"><style>
@page { size: A4; margin: 20mm 18mm; }
body { font-family: Georgia, serif; color: #0f172a; line-height: 1.5; font-size: 10.5pt; }
.cover { page-break-after: always; padding-top: 24mm; }
.kicker { font-family: sans-serif; font-size: 8.5pt; letter-spacing: 0.08em; color: #1d4ed8; font-weight: 700; }
h1 { font-size: 20pt; margin: 10px 0 18px; }
.meta { font-family: sans-serif; font-size: 9pt; border: 1px solid #cbd5e1; padding: 12px; border-radius: 6px; margin-bottom: 18px; }
.toc ol { font-family: sans-serif; font-size: 9pt; padding-left: 18px; }
.jer { font-family: sans-serif; font-size: 9pt; font-weight: 700; color: #1d4ed8; margin: 18px 0 8px; padding-left: 8px; border-left: 3px solid #1d4ed8; }
.art { margin-bottom: 14px; page-break-inside: avoid; }
.art h3 { font-family: sans-serif; font-size: 10.5pt; margin: 0 0 4px; }
.art.der { opacity: 0.65; }
table { border-collapse: collapse; width: 100%; font-size: 9pt; margin: 8px 0; }
th, td { border: 1px solid #cbd5e1; padding: 4px 6px; }
</style></head><body><section class="cover">`)
	fmt.Fprintf(&htmlBuf, `<div class="kicker">CÓDIGO JURÍDICO · LEGISLACIÓN ESPAÑOLA CONSOLIDADA</div><h1>%s</h1>`, html.EscapeString(n.Titulo))
	fmt.Fprintf(&htmlBuf, `<div class="meta"><strong>Identificador BOE:</strong> %s<br><strong>Rango / Ámbito:</strong> %s · %s<br><strong>Vigencia:</strong> %s<br><strong>Preceptos:</strong> %d · <strong>Bloques:</strong> %d<br><strong>Fuente:</strong> %s/l/%s/title1</div>`,
		html.EscapeString(n.IDBOE), html.EscapeString(n.Rango), html.EscapeString(n.Ambito), html.EscapeString(fechaEtq), len(artViews), len(bloques), html.EscapeString(s.cfg.SiteURL), html.EscapeString(n.IDBOE))
	if len(bloques) > 1 {
		htmlBuf.WriteString(`<div class="toc"><h2>Sumario</h2><ol>`)
		for _, b := range bloques {
			fmt.Fprintf(&htmlBuf, `<li><strong>%s</strong> (%s)</li>`, html.EscapeString(b.Nombre), html.EscapeString(b.RangoTexto))
		}
		htmlBuf.WriteString(`</ol></div>`)
	}
	htmlBuf.WriteString(`</section>`)
	for _, a := range artViews {
		if a.JerarquiaNueva != "" {
			fmt.Fprintf(&htmlBuf, `<div class="jer">%s</div>`, html.EscapeString(a.JerarquiaNueva))
		}
		cls := "art"
		if a.EsDerogado {
			cls = "art der"
		}
		fmt.Fprintf(&htmlBuf, `<article class="%s"><h3>%s</h3>%s</article>`, cls, html.EscapeString(a.Titulo), a.BodyHTML)
	}
	htmlBuf.WriteString(`</body></html>`)

	cacheKey := fmt.Sprintf("%s|%s|%s", n.IDBOE, n.FechaActualizacionBOE, cd)
	pdfPath, err := s.pdf.RenderOrCached(ctx, cacheKey, htmlBuf.Bytes())
	if err != nil {
		if errors.Is(err, pdf.ErrUnavailable) {
			// Graceful fallback: return printable HTML with auto-print hint
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(bytes.Replace(htmlBuf.Bytes(), []byte("</body>"), []byte(`<script>window.onload=()=>window.print()</script></body>`), 1))
			return
		}
		http.Error(w, "Error generando PDF: "+err.Error(), http.StatusInternalServerError)
		return
	}
	filename := fmt.Sprintf("%s.pdf", n.IDBOE)
	if cd != "" {
		filename = fmt.Sprintf("%s-%s.pdf", n.IDBOE, cd)
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	http.ServeFile(w, r, pdfPath)
}

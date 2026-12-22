package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
	"github.com/Derechomasterwebs/leyessistema/internal/search"
)

var (
	rxBOEID   = regexp.MustCompile(`(?i)^BOE-[A-Z]-\d{4}-\d+$`)
	rxSafeDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	rxCitas   = regexp.MustCompile(`(?i)\bart(?:[íi]culos?|\.?)\s*([\d,\s(?:y|e|bis|ter|quater|quinquies|sexies)]+?)\s*(?:del?\s+|de\s+la\s+|de\s+el\s+)?([A-ZÁÉÍÓÚÑa-záéíóúñ]{2,20})\b`)
)

// PageContext carries lightweight metadata about what the user is currently viewing.
type PageContext struct {
	PageType     string `json:"pageType"` // home | norma | search | novedades | tablon | sentencia | jurisprudencia
	IDBOE        string `json:"idBoe"`
	Bloque       string `json:"bloque"`
	ArtSlug      string `json:"artSlug"`
	Fecha        string `json:"fecha"`
	Ambito       string `json:"ambito"`
	Query        string `json:"query"`
	SentenciaID  string `json:"sentenciaId"`
	JurisID      string `json:"jurisId"`
	SelectedText string `json:"selectedText"`
	VisibleText  string `json:"visibleText"`
	URL          string `json:"url"`
}

// SourceRef is a clickable reference returned to the UI trace panel.
type SourceRef struct {
	Kind  string `json:"kind"` // ley | articulo | concordancia | juris | sentencia | novedad
	Label string `json:"label"`
	URL   string `json:"url"`
}

// ContextBundle is the authoritative DB-backed context built for a page or BYOK client.
type ContextBundle struct {
	Summary     string      `json:"summary"`
	ContextText string      `json:"contextText"`
	Sources     []SourceRef `json:"sources"`
}

// Tools provides direct SQLite RAG access over laws, articles, history, remisiones,
// Supreme Court chronicles, sentencias and recent BOE updates.
type Tools struct {
	db     *db.DB
	search *search.Service
}

func NewTools(database *db.DB, searchSvc *search.Service) *Tools {
	return &Tools{db: database, search: searchSvc}
}

// Definitions returns the OpenAI-compatible function tool definitions exposed to the LLM.
func (t *Tools) Definitions() []ToolDef {
	return []ToolDef{
		{
			Type: "function",
			Function: map[string]any{
				"name":        "buscar_legislacion",
				"description": "Busca normas y artículos en la base de datos FTS5 local (BOE consolidado estatal y autonómico). Admite siglas (cc, cp, lec, lecrim, lpac, lrjsp, lgt, et, ce...), citas exactas ('138 cp') y filtro de ámbito o fecha de Máquina del Tiempo.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query":  map[string]any{"type": "string", "description": "Términos jurídicos, siglas o cita (ej. '138 cp' o 'prescripción acción hipotecaria')."},
						"ambito": map[string]any{"type": "string", "description": "Opcional: 'all', 'estatal', 'autonomico', 'autonomico:madrid', etc."},
						"fecha":  map[string]any{"type": "string", "description": "Opcional: fecha YYYY-MM-DD para Máquina del Tiempo."},
						"id_boe": map[string]any{"type": "string", "description": "Opcional: restringir la búsqueda dentro de una norma concreta (ej. BOE-A-1995-25444)."},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			Type: "function",
			Function: map[string]any{
				"name":        "leer_articulos",
				"description": "Lee en paralelo el texto completo exacto (vigente o histórico en una fecha dada) de uno o varios artículos de una norma española por ID BOE o sigla/nombre.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"ley":               map[string]any{"type": "string", "description": "ID BOE (BOE-A-1995-25444), sigla (CP, CC, LEC, CE...) o nombre de la norma."},
						"articulos":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Lista de números de artículo (ej. ['138', '142', '142 bis'])."},
						"fecha":             map[string]any{"type": "string", "description": "Opcional: fecha YYYY-MM-DD para recuperar la redacción vigente en ese día."},
						"incluir_historial": map[string]any{"type": "boolean", "description": "True solo si preguntan por redacciones anteriores, reformas o derogaciones."},
					},
					"required": []string{"ley", "articulos"},
				},
			},
		},
		{
			Type: "function",
			Function: map[string]any{
				"name":        "ver_concordancias",
				"description": "Devuelve las remisiones y concordancias bidireccionales de un artículo (qué artículos/leyes cita y quién lo cita).",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"ley":      map[string]any{"type": "string", "description": "ID BOE o sigla (ej. 'CP' o 'BOE-A-1995-25444')."},
						"articulo": map[string]any{"type": "string", "description": "Número o slug del artículo (ej. '138' o 'art-138')."},
					},
					"required": []string{"ley", "articulo"},
				},
			},
		},
		{
			Type: "function",
			Function: map[string]any{
				"name":        "buscar_jurisprudencia_y_sentencias",
				"description": "Busca en las Crónicas del Tribunal Supremo y en las sentencias indexadas en la app.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "description": "Tema jurídico, ECLI o precepto."},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			Type: "function",
			Function: map[string]any{
				"name":        "consultar_novedades",
				"description": "Consulta las novedades legislativas recientes (últimos 30 días, reformas consolidadas y vacatio legis).",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"limit": map[string]any{"type": "integer", "description": "Máximo de novedades a devolver (por defecto 15)."},
					},
				},
			},
		},
	}
}

// Execute runs a named tool and returns JSON output plus discovered SourceRefs for UI display.
func (t *Tools) Execute(ctx context.Context, name, rawArgs string, fallbackDate string) (string, []SourceRef) {
	var args map[string]any
	_ = json.Unmarshal([]byte(rawArgs), &args)

	getString := func(k string) string {
		if v, ok := args[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	getBool := func(k string) bool {
		if v, ok := args[k].(bool); ok {
			return v
		}
		return false
	}

	switch name {
	case "buscar_legislacion":
		q := getString("query")
		ambito := getString("ambito")
		fecha := sanitizeDate(getString("fecha"))
		if fecha == "" {
			fecha = sanitizeDate(fallbackDate)
		}
		idBoe := strings.ToUpper(getString("id_boe"))
		if idBoe != "" && rxBOEID.MatchString(idBoe) {
			hits, err := t.search.InLaw(ctx, idBoe, q, fecha, 10)
			if err != nil {
				return jsonErr(err.Error()), nil
			}
			var refs []SourceRef
			for i, h := range hits {
				if i < 6 {
					refs = append(refs, SourceRef{
						Kind:  "articulo",
						Label: fmt.Sprintf("%s · %s", idBoe, h.ArtTitulo),
						URL:   fmt.Sprintf("/l/%s/%s#art=%s", idBoe, h.BloqueSlug, h.NumArt),
					})
				}
			}
			b, _ := json.Marshal(hits)
			return string(b), refs
		}

		res, err := t.search.Global(ctx, q, ambito, fecha, 10)
		if err != nil {
			return jsonErr(err.Error()), nil
		}
		var refs []SourceRef
		if res.DirectHit != nil {
			refs = append(refs, SourceRef{
				Kind:  "articulo",
				Label: fmt.Sprintf("%s · %s", res.DirectHit.IDBOE, res.DirectHit.ArtTitulo),
				URL:   fmt.Sprintf("/l/%s/%s#art=%s", res.DirectHit.IDBOE, res.DirectHit.BloqueSlug, res.DirectHit.NumArt),
			})
		}
		for i, a := range res.Articulos {
			if i >= 6 {
				break
			}
			refs = append(refs, SourceRef{
				Kind:  "articulo",
				Label: fmt.Sprintf("%s · %s", a.IDBOE, a.ArtTitulo),
				URL:   fmt.Sprintf("/l/%s/%s#art=%s", a.IDBOE, a.BloqueSlug, a.NumArt),
			})
		}
		for i, n := range res.Normas {
			if i >= 4 {
				break
			}
			refs = append(refs, SourceRef{
				Kind:  "ley",
				Label: fmt.Sprintf("%s (%s)", truncateRunes(n.Titulo, 65), n.IDBOE),
				URL:   fmt.Sprintf("/l/%s/title1", n.IDBOE),
			})
		}
		b, _ := json.Marshal(res)
		return truncateRunes(string(b), 12000), refs

	case "leer_articulos":
		ley := getString("ley")
		fecha := sanitizeDate(getString("fecha"))
		if fecha == "" {
			fecha = sanitizeDate(fallbackDate)
		}
		inclHist := getBool("incluir_historial")
		var arts []string
		if rawList, ok := args["articulos"].([]any); ok {
			for _, it := range rawList {
				if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
					arts = append(arts, strings.TrimSpace(s))
				}
			}
		} else if single := getString("articulo"); single != "" {
			arts = append(arts, single)
		}
		return t.ReadArticles(ctx, ley, arts, fecha, inclHist)

	case "ver_concordancias":
		ley := getString("ley")
		art := getString("articulo")
		return t.GetConcordancias(ctx, ley, art)

	case "buscar_jurisprudencia_y_sentencias":
		q := getString("query")
		res, err := t.search.Global(ctx, q, "all", "", 8)
		if err != nil {
			return jsonErr(err.Error()), nil
		}
		var refs []SourceRef
		for i, j := range res.Juris {
			if i >= 5 {
				break
			}
			refs = append(refs, SourceRef{
				Kind:  "juris",
				Label: fmt.Sprintf("Crónica %s (%s) · %s", j.Anio, j.Sala, truncateRunes(j.Titulo, 55)),
				URL:   "/jurisprudencia/" + j.ID,
			})
		}
		for i, sn := range res.Sentencias {
			if i >= 5 {
				break
			}
			refs = append(refs, SourceRef{
				Kind:  "sentencia",
				Label: fmt.Sprintf("%s · %s", sn.ECLI, truncateRunes(sn.Titulo, 55)),
				URL:   "/sentencias/" + sn.ID,
			})
		}
		b, _ := json.Marshal(map[string]any{
			"jurisprudencia_ts": res.Juris,
			"sentencias":        res.Sentencias,
		})
		return truncateRunes(string(b), 9000), refs

	case "consultar_novedades":
		limit := 15
		if v, ok := args["limit"].(float64); ok && v >= 1 && v <= 40 {
			limit = int(v)
		}
		return t.GetNovedades(ctx, limit)

	default:
		return jsonErr("herramienta desconocida: " + name), nil
	}
}

// BuildPageContext loads authoritative DB content for what the user is currently viewing.
func (t *Tools) BuildPageContext(ctx context.Context, pc PageContext) ContextBundle {
	var bundle ContextBundle
	var sb strings.Builder
	fecha := sanitizeDate(pc.Fecha)

	if pc.IDBOE != "" && rxBOEID.MatchString(pc.IDBOE) {
		idBoe := strings.ToUpper(pc.IDBOE)
		var titulo, rango, ambito, eDer, fAct string
		err := t.db.SQL().QueryRowContext(ctx,
			`SELECT titulo, rango, ambito, estatus_derogacion, fecha_actualizacion_boe FROM normas WHERE id_boe = ?`, idBoe).
			Scan(&titulo, &rango, &ambito, &eDer, &fAct)
		if err == nil {
			estado := "VIGENTE"
			if eDer == "S" {
				estado = "DEROGADA"
			}
			bundle.Summary = fmt.Sprintf("%s (%s)", truncateRunes(titulo, 55), idBoe)
			fmt.Fprintf(&sb, "NORMA QUE ESTÁ VIENDO EL USUARIO:\n- ID BOE: %s\n- Título: %s\n- Rango: %s | Ámbito: %s | Estado: %s | Actualizada BOE: %s\n",
				idBoe, titulo, rango, ambito, estado, boe.FormatDateHuman(fAct))
			if fecha != "" {
				fmt.Fprintf(&sb, "- Fecha Máquina del Tiempo activa: %s\n", fecha)
			}
			bundle.Sources = append(bundle.Sources, SourceRef{
				Kind:  "ley",
				Label: fmt.Sprintf("%s (%s)", truncateRunes(titulo, 60), idBoe),
				URL:   fmt.Sprintf("/l/%s/%s", idBoe, safeBloque(pc.Bloque)),
			})

			loadedArt := false
			if pc.ArtSlug != "" {
				artSlug := strings.TrimSpace(pc.ArtSlug)
				numArt := strings.TrimPrefix(normalizeArtSlug(artSlug), "art-")
				out, artRefs := t.ReadArticles(ctx, idBoe, []string{numArt}, fecha, false)
				if strings.Contains(out, `"error"`) && !strings.EqualFold(artSlug, numArt) {
					// Retry with original slug (e.g. dispositions like da-1, dt-2, df-1)
					out2, artRefs2 := t.ReadArticles(ctx, idBoe, []string{artSlug}, fecha, false)
					if !strings.Contains(out2, `"error"`) {
						out, artRefs = out2, artRefs2
					}
				}
				if !strings.Contains(out, `"error"`) {
					fmt.Fprintf(&sb, "\nARTÍCULO ENFOCADO EN PANTALLA:\n%s\n", truncateRunes(out, 4500))
					bundle.Summary = fmt.Sprintf("%s · Art. %s", truncateRunes(titulo, 38), numArt)
					bundle.Sources = append(bundle.Sources, artRefs...)
					loadedArt = true
				}
			}
			// If no specific article was matched (or user hasn't scrolled to one), load the first
			// few articles of the active block so the AI always has real normative text in context.
			if !loadedArt {
				var q string
				var qArgs []any
				if blk := safeBloque(pc.Bloque); blk != "" && blk != "completa" && blk != "pdf" {
					q = `SELECT slug, titulo, derogado, markdown_vigente FROM articulos WHERE id_boe = ? AND bloque_slug = ? ORDER BY orden ASC LIMIT 4`
					qArgs = []any{idBoe, blk}
				} else {
					q = `SELECT slug, titulo, derogado, markdown_vigente FROM articulos WHERE id_boe = ? ORDER BY orden ASC LIMIT 4`
					qArgs = []any{idBoe}
				}
				if rows, err := t.db.SQL().QueryContext(ctx, q, qArgs...); err == nil {
					var excerpt strings.Builder
					for rows.Next() {
						var slug, atit string
						var der int
						var mdRaw []byte
						if rows.Scan(&slug, &atit, &der, &mdRaw) == nil {
							st := ""
							if der == 1 {
								st = " [DEROGADO]"
							}
							fmt.Fprintf(&excerpt, "\n- %s%s (%s):\n%s\n", atit, st, slug, truncateRunes(db.DecompressText(mdRaw), 900))
						}
					}
					_ = rows.Close()
					if excerpt.Len() > 0 {
						fmt.Fprintf(&sb, "\nPRECEPTOS DEL BLOQUE ACTUAL (%s):\n%s\n", safeBloque(pc.Bloque), truncateRunes(excerpt.String(), 3800))
					}
				}
			}
		}
	} else if pc.PageType == "search" && strings.TrimSpace(pc.Query) != "" {
		bundle.Summary = fmt.Sprintf("Búsqueda: «%s»", truncateRunes(pc.Query, 40))
		fmt.Fprintf(&sb, "El usuario está viendo los resultados de búsqueda para: %q\n", pc.Query)
	} else if pc.PageType == "novedades" {
		bundle.Summary = "Novedades legislativas"
		novJSON, refs := t.GetNovedades(ctx, 10)
		fmt.Fprintf(&sb, "El usuario está viendo la página de Novedades normativas (últimos 30 días):\n%s\n", truncateRunes(novJSON, 3000))
		bundle.Sources = append(bundle.Sources, refs...)
	} else if pc.PageType == "tablon" {
		bundle.Summary = "Tablón de reformas"
		fmt.Fprintf(&sb, "El usuario está viendo el Tablón cronológico de cambios normativos.\n")
	} else if pc.PageType == "jurisprudencia" && strings.TrimSpace(pc.JurisID) != "" {
		var anio, sala, ecli, titulo, idea string
		var mdRaw []byte
		err := t.db.SQL().QueryRowContext(ctx,
			`SELECT anio, sala, ecli, titulo, idea_clave, markdown FROM jurisprudencia_notas WHERE id = ?`, pc.JurisID).
			Scan(&anio, &sala, &ecli, &titulo, &idea, &mdRaw)
		if err == nil {
			bundle.Summary = fmt.Sprintf("Crónica %s (%s)", ecli, sala)
			fmt.Fprintf(&sb, "NOTA DE JURISPRUDENCIA TS EN PANTALLA:\n- ECLI: %s | Año: %s | Sala: %s\n- Título: %s\n- Idea clave: %s\n- Extracto:\n%s\n",
				ecli, anio, sala, titulo, idea, truncateRunes(db.DecompressText(mdRaw), 3200))
			bundle.Sources = append(bundle.Sources, SourceRef{
				Kind:  "juris",
				Label: fmt.Sprintf("Crónica %s (%s) · %s", anio, sala, truncateRunes(titulo, 55)),
				URL:   "/jurisprudencia/" + pc.JurisID,
			})
		}
	} else if pc.PageType == "sentencia" && strings.TrimSpace(pc.SentenciaID) != "" {
		var ecli, roj, organo, titulo string
		var mdRaw []byte
		err := t.db.SQL().QueryRowContext(ctx,
			`SELECT ecli, roj, organo, titulo, markdown FROM sentencias WHERE id = ?`, pc.SentenciaID).
			Scan(&ecli, &roj, &organo, &titulo, &mdRaw)
		if err == nil {
			bundle.Summary = fmt.Sprintf("Sentencia %s", ecli)
			fmt.Fprintf(&sb, "SENTENCIA QUE ESTÁ VIENDO EL USUARIO:\n- ECLI: %s | ROJ: %s | Órgano: %s\n- Título: %s\n- Extracto:\n%s\n",
				ecli, roj, organo, titulo, truncateRunes(db.DecompressText(mdRaw), 3500))
			bundle.Sources = append(bundle.Sources, SourceRef{
				Kind:  "sentencia",
				Label: fmt.Sprintf("%s · %s", ecli, truncateRunes(titulo, 55)),
				URL:   "/sentencias/" + pc.SentenciaID,
			})
		}
	}

	if sel := strings.TrimSpace(pc.SelectedText); sel != "" {
		fmt.Fprintf(&sb, "\nFRAGMENTO SELECCIONADO POR EL USUARIO:\n\"\"\"\n%s\n\"\"\"\n", truncateRunes(sel, 2200))
	}
	if vis := strings.TrimSpace(pc.VisibleText); vis != "" && (pc.ArtSlug == "" || sb.Len() < 400) {
		fmt.Fprintf(&sb, "\nEXTRACTO VISIBLE EN PANTALLA:\n\"\"\"\n%s\n\"\"\"\n", truncateRunes(vis, 2400))
	}

	bundle.ContextText = strings.TrimSpace(sb.String())
	return bundle
}

// ResolveNormID finds a norm's BOE ID and title by exact ID, alias, or title search.
func (t *Tools) ResolveNormID(ctx context.Context, raw string) (idBoe, titulo string, ok bool) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", "", false
	}
	if rxBOEID.MatchString(clean) {
		id := strings.ToUpper(clean)
		if err := t.db.SQL().QueryRowContext(ctx, `SELECT titulo FROM normas WHERE id_boe = ?`, id).Scan(&titulo); err == nil {
			return id, titulo, true
		}
		return id, id, true
	}

	norm := strings.Join(strings.Fields(boe.StripAccents(clean)), " ")
	// 1. Exact alias match
	err := t.db.SQL().QueryRowContext(ctx,
		`SELECT n.id_boe, n.titulo
		 FROM norma_alias a
		 JOIN normas n ON n.id_boe = a.id_boe
		 WHERE LOWER(a.alias) = LOWER(?)
		 ORDER BY n.relevancia DESC, n.total_articulos DESC
		 LIMIT 1`, norm).Scan(&idBoe, &titulo)
	if err == nil && idBoe != "" {
		return idBoe, titulo, true
	}

	// 2. Fallback to FTS5 norm search
	res, err := t.search.Global(ctx, clean, "all", "", 3)
	if err == nil && len(res.Normas) > 0 {
		return res.Normas[0].IDBOE, res.Normas[0].Titulo, true
	}
	return "", "", false
}

// ReadArticles loads one or more articles directly from SQLite, respecting Time Machine fecha.
func (t *Tools) ReadArticles(ctx context.Context, ley string, articulos []string, fecha string, incluirHistorial bool) (string, []SourceRef) {
	idBoe, titulo, ok := t.ResolveNormID(ctx, ley)
	if !ok {
		return jsonErr(fmt.Sprintf("no se encontró ninguna norma coincidente con %q", ley)), nil
	}
	if len(articulos) == 0 {
		return jsonErr("debes indicar al menos un número de artículo"), nil
	}
	if len(articulos) > 6 {
		articulos = articulos[:6]
	}

	type artOut struct {
		Norma          string `json:"norma"`
		IDBOE          string `json:"id_boe"`
		Articulo       string `json:"articulo"`
		Slug           string `json:"slug"`
		Estado         string `json:"estado"`
		ProximaVig     string `json:"proxima_vigencia,omitempty"`
		NotaMod        string `json:"nota_mod,omitempty"`
		Enlace         string `json:"enlace"`
		CitaMarkdown   string `json:"cita_markdown"`
		Texto          string `json:"texto"`
		Historial      string `json:"historial_reformas,omitempty"`
		FechaAplicada  string `json:"fecha_aplicada,omitempty"`
		Error          string `json:"error,omitempty"`
	}

	var results []artOut
	var refs []SourceRef

	for _, rawArt := range articulos {
		slug := normalizeArtSlug(rawArt)
		num := strings.TrimPrefix(slug, "art-")
		var artID int64
		var bloqueSlug, artTitle, proxVig, notaMod string
		var derogado, tieneHist int
		var mdRaw []byte

		err := t.db.SQL().QueryRowContext(ctx,
			`SELECT id, bloque_slug, titulo, derogado, proxima_vigencia, nota_mod, tiene_historial, markdown_vigente
			 FROM articulos
			 WHERE id_boe = ? AND slug = ?
			 LIMIT 1`, idBoe, slug).
			Scan(&artID, &bloqueSlug, &artTitle, &derogado, &proxVig, &notaMod, &tieneHist, &mdRaw)
		if err != nil {
			results = append(results, artOut{
				Norma:    titulo,
				IDBOE:    idBoe,
				Articulo: rawArt,
				Error:    fmt.Sprintf("artículo %s no localizado en %s", rawArt, idBoe),
			})
			continue
		}

		texto := db.DecompressText(mdRaw)
		estado := "VIGENTE"
		if derogado == 1 {
			estado = "DEROGADO"
		}
		fechaApplied := ""

		// Time Machine: select version active at `fecha` if provided.
		if fecha != "" && rxSafeDate.MatchString(fecha) {
			fCompact := strings.ReplaceAll(fecha, "-", "")
			var verMD []byte
			var vDesde, vHasta, vNota string
			verErr := t.db.SQL().QueryRowContext(ctx,
				`SELECT markdown, vigente_desde, vigente_hasta, nota_mod
				 FROM articulo_versiones
				 WHERE articulo_id = ?
				   AND (vigente_desde = '' OR vigente_desde <= ?)
				   AND (vigente_hasta = '' OR vigente_hasta >= ?)
				 ORDER BY orden DESC
				 LIMIT 1`, artID, fCompact, fCompact).
				Scan(&verMD, &vDesde, &vHasta, &vNota)
			if verErr == nil && len(verMD) > 0 {
				texto = db.DecompressText(verMD)
				notaMod = vNota
				fechaApplied = fecha
				estado = "HISTORICO_EN_FECHA"
			}
		}

		enlace := fmt.Sprintf("/l/%s/%s#art=%s", idBoe, bloqueSlug, num)
		if fecha != "" {
			enlace += "&fecha=" + fecha
		}
		cita := fmt.Sprintf("[%s (%s) · %s](%s)", truncateRunes(titulo, 50), idBoe, artTitle, enlace)

		out := artOut{
			Norma:         titulo,
			IDBOE:         idBoe,
			Articulo:      artTitle,
			Slug:          slug,
			Estado:        estado,
			ProximaVig:    proxVig,
			NotaMod:       notaMod,
			Enlace:        enlace,
			CitaMarkdown:  cita,
			Texto:         truncateRunes(texto, 3600),
			FechaAplicada: fechaApplied,
		}

		if incluirHistorial && tieneHist == 1 {
			rows, hErr := t.db.SQL().QueryContext(ctx,
				`SELECT vigente_desde, vigente_hasta, nota_mod, markdown
				 FROM articulo_versiones
				 WHERE articulo_id = ? AND es_actual = 0
				 ORDER BY orden DESC
				 LIMIT 4`, artID)
			if hErr == nil {
				var hParts []string
				for rows.Next() {
					var d, h, n string
					var hm []byte
					if rows.Scan(&d, &h, &n, &hm) == nil {
						hParts = append(hParts, fmt.Sprintf("[%s → %s | %s]\n%s",
							boe.FormatDateHuman(d), boe.FormatDateHuman(h), n, truncateRunes(db.DecompressText(hm), 700)))
					}
				}
				_ = rows.Close()
				out.Historial = strings.Join(hParts, "\n---\n")
			}
		}

		results = append(results, out)
		refs = append(refs, SourceRef{
			Kind:  "articulo",
			Label: fmt.Sprintf("%s · %s", idBoe, artTitle),
			URL:   enlace,
		})
	}

	b, _ := json.Marshal(map[string]any{
		"norma":     titulo,
		"id_boe":    idBoe,
		"articulos": results,
	})
	return truncateRunes(string(b), 14000), refs
}

// GetConcordancias retrieves incoming and outgoing article/norm cross-references.
func (t *Tools) GetConcordancias(ctx context.Context, ley, articulo string) (string, []SourceRef) {
	idBoe, titulo, ok := t.ResolveNormID(ctx, ley)
	if !ok {
		return jsonErr(fmt.Sprintf("no se encontró ninguna norma coincidente con %q", ley)), nil
	}
	slug := normalizeArtSlug(articulo)

	type remItem struct {
		IDBOE  string `json:"id_boe"`
		Art    string `json:"articulo"`
		Bloque string `json:"bloque"`
		Texto  string `json:"texto"`
		Enlace string `json:"enlace"`
	}
	var salientes, entrantes []remItem
	var refs []SourceRef

	rows, err := t.db.SQL().QueryContext(ctx,
		`SELECT r.destino_id_boe, r.destino_art_slug, COALESCE(a.bloque_slug, 'title1'), r.texto
		 FROM remisiones_articulos r
		 LEFT JOIN articulos a ON a.id_boe = r.destino_id_boe AND a.slug = r.destino_art_slug
		 WHERE r.origen_id_boe = ? AND r.origen_art_slug = ?
		 LIMIT 12`, idBoe, slug)
	if err == nil {
		for rows.Next() {
			var it remItem
			if rows.Scan(&it.IDBOE, &it.Art, &it.Bloque, &it.Texto) == nil {
				it.Enlace = fmt.Sprintf("/l/%s/%s#art=%s", it.IDBOE, it.Bloque, strings.TrimPrefix(it.Art, "art-"))
				salientes = append(salientes, it)
				if len(refs) < 5 {
					refs = append(refs, SourceRef{Kind: "concordancia", Label: fmt.Sprintf("%s · %s", it.IDBOE, it.Art), URL: it.Enlace})
				}
			}
		}
		_ = rows.Close()
	}

	rows2, err := t.db.SQL().QueryContext(ctx,
		`SELECT r.origen_id_boe, r.origen_art_slug, COALESCE(a.bloque_slug, 'title1'), COALESCE(a.titulo, r.texto)
		 FROM remisiones_articulos r
		 LEFT JOIN articulos a ON a.id_boe = r.origen_id_boe AND a.slug = r.origen_art_slug
		 WHERE r.destino_id_boe = ? AND r.destino_art_slug = ?
		 LIMIT 12`, idBoe, slug)
	if err == nil {
		for rows2.Next() {
			var it remItem
			if rows2.Scan(&it.IDBOE, &it.Art, &it.Bloque, &it.Texto) == nil {
				it.Enlace = fmt.Sprintf("/l/%s/%s#art=%s", it.IDBOE, it.Bloque, strings.TrimPrefix(it.Art, "art-"))
				entrantes = append(entrantes, it)
			}
		}
		_ = rows2.Close()
	}

	b, _ := json.Marshal(map[string]any{
		"norma":            titulo,
		"id_boe":           idBoe,
		"articulo":         slug,
		"citas_salientes":  salientes,
		"citado_por_otros": entrantes,
	})
	return string(b), refs
}

// GetNovedades returns recent BOE legislative updates and vacatio legis notices.
func (t *Tools) GetNovedades(ctx context.Context, limit int) (string, []SourceRef) {
	type nov struct {
		IDBOE  string `json:"id_boe"`
		Titulo string `json:"titulo"`
		Tipo   string `json:"tipo"`
		Fecha  string `json:"fecha"`
		Enlace string `json:"enlace"`
	}
	var list []nov
	var refs []SourceRef

	rows, err := t.db.SQL().QueryContext(ctx,
		`SELECT e.id_boe, n.titulo, e.tipo, e.fecha
		 FROM novedades_eventos e
		 JOIN normas n ON n.id_boe = e.id_boe
		 ORDER BY e.fecha DESC, e.id_boe DESC
		 LIMIT ?`, limit)
	if err == nil {
		for rows.Next() {
			var it nov
			if rows.Scan(&it.IDBOE, &it.Titulo, &it.Tipo, &it.Fecha) == nil {
				it.Fecha = boe.FormatDateHuman(it.Fecha)
				it.Enlace = fmt.Sprintf("/l/%s/title1", it.IDBOE)
				list = append(list, it)
				if len(refs) < 5 {
					refs = append(refs, SourceRef{
						Kind:  "novedad",
						Label: fmt.Sprintf("%s · %s", it.IDBOE, truncateRunes(it.Titulo, 50)),
						URL:   it.Enlace,
					})
				}
			}
		}
		_ = rows.Close()
	}
	b, _ := json.Marshal(map[string]any{"novedades": list})
	return string(b), refs
}

// PreloadCitations scans a question for direct article citations (e.g. "art. 138 CP")
// and returns authoritative text snippets before the first LLM turn.
func (t *Tools) PreloadCitations(ctx context.Context, question, fecha string) (string, []SourceRef) {
	matches := rxCitas.FindAllStringSubmatch(question, 6)
	if len(matches) == 0 {
		return "", nil
	}
	rxNum := regexp.MustCompile(`(?i)\d+(?:\s*(?:bis|ter|quater|quinquies|sexies))?`)
	grouped := map[string][]string{}
	order := []string{}
	stopLaws := map[string]bool{"del": true, "que": true, "los": true, "las": true, "una": true, "uno": true, "con": true, "por": true, "para": true, "este": true, "esta": true, "sobre": true}

	for _, m := range matches {
		rawArts, law := m[1], strings.TrimSpace(m[2])
		if stopLaws[strings.ToLower(law)] || len(law) < 2 {
			continue
		}
		nums := rxNum.FindAllString(rawArts, 4)
		if len(nums) == 0 {
			continue
		}
		k := strings.ToLower(law)
		if _, exists := grouped[k]; !exists {
			order = append(order, law)
		}
		for _, n := range nums {
			grouped[k] = append(grouped[k], strings.TrimSpace(n))
		}
	}

	var parts []string
	var refs []SourceRef
	for i, law := range order {
		if i >= 3 {
			break
		}
		arts := uniqueStrings(grouped[strings.ToLower(law)])
		if len(arts) > 4 {
			arts = arts[:4]
		}
		out, r := t.ReadArticles(ctx, law, arts, fecha, false)
		if !strings.Contains(out, `"error"`) || len(r) > 0 {
			parts = append(parts, out)
			refs = append(refs, r...)
		}
	}
	if len(parts) == 0 {
		return "", nil
	}
	return strings.Join(parts, "\n\n"), refs
}

func normalizeArtSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(boe.StripAccents(raw)))
	s = strings.TrimPrefix(s, "articulo ")
	s = strings.TrimPrefix(s, "art. ")
	s = strings.TrimPrefix(s, "art ")
	s = strings.TrimPrefix(s, "art-")
	s = strings.Join(strings.Fields(s), "-")
	if s == "" {
		return ""
	}
	return "art-" + s
}

func safeBloque(b string) string {
	b = strings.ToLower(strings.TrimSpace(b))
	if b == "" {
		return "title1"
	}
	for _, r := range b {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return "title1"
		}
	}
	return b
}

func sanitizeDate(raw string) string {
	v := strings.TrimSpace(raw)
	if rxSafeDate.MatchString(v) {
		return v
	}
	return ""
}

func jsonErr(msg string) string {
	b, _ := json.Marshal(map[string]string{"error": msg})
	return string(b)
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + " [...]"
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

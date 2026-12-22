package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
	"github.com/Derechomasterwebs/leyessistema/internal/search"
)

var (
	rxBOEID    = regexp.MustCompile(`(?i)^BOE-[A-Z]-\d{4}-\d+$`)
	rxSafeDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	// Matches "art. 138 CP", "arts. 14 y 15 de la CE", "artículo 1902 del Código Civil", "art. 142 bis CP".
	rxCitas = regexp.MustCompile(`(?i)\bart(?:[íi]culos?|s\.?|\.)\s+(\d+(?:\s*(?:bis|ter|quater|quinquies|sexies|septies|octies))?(?:\s*(?:,|y|e)\s*\d+(?:\s*(?:bis|ter|quater|quinquies|sexies|septies|octies))?)*)\s+(?:de\s+(?:la|el|las|los)\s+|del\s+)?([A-ZÁÉÍÓÚÜÑa-záéíóúüñ]{2,}(?:\s+(?:de|del|la|el|los|las|[A-ZÁÉÍÓÚÜÑa-záéíóúüñ]{2,})){0,3})`)
	rxArtNum = regexp.MustCompile(`(?i)\d+(?:\s*(?:bis|ter|quater|quinquies|sexies|septies|octies))?`)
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

type normCacheEntry struct {
	idBoe  string
	titulo string
	ok     bool
	exp    time.Time
}

type ragCacheEntry struct {
	out  string
	refs []SourceRef
	exp  time.Time
}

const (
	ragCacheTTL     = 10 * time.Minute
	ragCacheMaxSize = 256
)

// Tools provides direct SQLite RAG access over laws, articles, history, remisiones,
// Supreme Court chronicles, sentencias and recent BOE updates.
type Tools struct {
	db     *db.DB
	search *search.Service

	mu        sync.RWMutex
	normCache map[string]normCacheEntry
	ragCache  map[string]ragCacheEntry
}

func NewTools(database *db.DB, searchSvc *search.Service) *Tools {
	return &Tools{
		db:        database,
		search:    searchSvc,
		normCache: map[string]normCacheEntry{},
		ragCache:  map[string]ragCacheEntry{},
	}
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
				"description": "Lee el texto completo exacto (vigente o histórico en una fecha dada) de uno o varios artículos. Permite leer UNA norma (ley + articulos) o VARIAS normas a la vez (consultas).",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"ley":       map[string]any{"type": "string", "description": "ID BOE (BOE-A-1995-25444), sigla (CP, CC, LEC, CE...) o nombre de la norma."},
						"articulos": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Lista de números de artículo (ej. ['138', '142', '142 bis'])."},
						"consultas": map[string]any{
							"type":        "array",
							"description": "Opcional para leer varias leyes a la vez (máx. 4 normas): [{'ley':'CP','articulos':['138']},{'ley':'CC','articulos':['1902']}].",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"ley":       map[string]any{"type": "string"},
									"articulos": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								},
								"required": []string{"ley", "articulos"},
							},
						},
						"fecha":             map[string]any{"type": "string", "description": "Opcional: fecha YYYY-MM-DD para recuperar la redacción vigente en ese día."},
						"incluir_historial": map[string]any{"type": "boolean", "description": "True solo si preguntan por redacciones anteriores, reformas o derogaciones."},
					},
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
// Public read-only BOE tools are cached briefly in memory (zero user data).
func (t *Tools) Execute(ctx context.Context, name, rawArgs string, fallbackDate string) (string, []SourceRef) {
	cacheable := name == "buscar_legislacion" || name == "leer_articulos" || name == "ver_concordancias"
	var cacheKey string
	if cacheable {
		cacheKey = canonicalToolCallKey(name, rawArgs) + "|d=" + sanitizeDate(fallbackDate)
		t.mu.RLock()
		entry, ok := t.ragCache[cacheKey]
		t.mu.RUnlock()
		if ok && time.Now().Before(entry.exp) {
			return entry.out, entry.refs
		}
	}
	out, refs := t.executeUncached(ctx, name, rawArgs, fallbackDate)
	if cacheable && out != "" && !strings.HasPrefix(out, "ERROR:") {
		t.mu.Lock()
		if len(t.ragCache) >= ragCacheMaxSize {
			now := time.Now()
			for k, v := range t.ragCache {
				if now.After(v.exp) || len(t.ragCache) >= ragCacheMaxSize {
					delete(t.ragCache, k)
					if len(t.ragCache) < ragCacheMaxSize/2 {
						break
					}
				}
			}
		}
		t.ragCache[cacheKey] = ragCacheEntry{
			out:  out,
			refs: refs,
			exp:  time.Now().Add(ragCacheTTL),
		}
		t.mu.Unlock()
	}
	return out, refs
}

func (t *Tools) executeUncached(ctx context.Context, name, rawArgs string, fallbackDate string) (string, []SourceRef) {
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
			hits, err := t.search.InLaw(ctx, idBoe, q, fecha, 8)
			if err != nil {
				return "ERROR: " + err.Error(), nil
			}
			if len(hits) == 0 {
				if exp := expandLegalQuery(q); exp != "" {
					hits, _ = t.search.InLaw(ctx, idBoe, exp, fecha, 8)
				}
			}
			if len(hits) == 0 {
				return fmt.Sprintf("Sin resultados en %s para %q.", idBoe, q), nil
			}
			var sb strings.Builder
			var refs []SourceRef
			fmt.Fprintf(&sb, "RESULTADOS EN %s (%d):\n", idBoe, len(hits))
			for i, h := range hits {
				if i >= 6 {
					break
				}
				link := fmt.Sprintf("/l/%s/%s#art=%s", idBoe, h.BloqueSlug, h.NumArt)
				if fecha != "" {
					link += "&fecha=" + fecha
				}
				snip := truncateRunes(stripHTMLToPlain(string(h.SnippetHTML)), 260)
				if snip != "" {
					fmt.Fprintf(&sb, "- [%s · %s](%s): %s\n", idBoe, h.ArtTitulo, link, snip)
				} else {
					fmt.Fprintf(&sb, "- [%s · %s](%s)\n", idBoe, h.ArtTitulo, link)
				}
				refs = append(refs, SourceRef{
					Kind:  "articulo",
					Label: fmt.Sprintf("%s · %s", idBoe, h.ArtTitulo),
					URL:   link,
				})
			}
			return strings.TrimSpace(sb.String()), refs
		}

		res, err := t.search.Global(ctx, q, ambito, fecha, 8)
		if err != nil {
			return "ERROR: " + err.Error(), nil
		}
		return formatGlobalSearchCompact(res, fecha)

	case "leer_articulos":
		fecha := sanitizeDate(getString("fecha"))
		if fecha == "" {
			fecha = sanitizeDate(fallbackDate)
		}
		inclHist := getBool("incluir_historial")
		if rawConsultas, ok := args["consultas"].([]any); ok && len(rawConsultas) > 0 {
			var parts []string
			var allRefs []SourceRef
			for i, item := range rawConsultas {
				if i >= 4 {
					break
				}
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				leyItem, _ := m["ley"].(string)
				leyItem = strings.TrimSpace(leyItem)
				var artsItem []string
				if rawArts, ok := m["articulos"].([]any); ok {
					for _, a := range rawArts {
						if s, ok := a.(string); ok && strings.TrimSpace(s) != "" {
							artsItem = append(artsItem, strings.TrimSpace(s))
						}
					}
				}
				if leyItem == "" || len(artsItem) == 0 {
					continue
				}
				txt, refs := t.ReadArticles(ctx, leyItem, artsItem, fecha, inclHist)
				if txt != "" {
					parts = append(parts, txt)
					allRefs = append(allRefs, refs...)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n\n---\n\n"), allRefs
			}
			return "ERROR: 'consultas' no contiene peticiones válidas de ley y artículos.", nil
		}
		ley := getString("ley")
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
			return "ERROR: " + err.Error(), nil
		}
		if len(res.Juris) == 0 && len(res.Sentencias) == 0 {
			if exp := expandLegalQuery(q); exp != "" {
				if res2, err2 := t.search.Global(ctx, exp, "all", "", 8); err2 == nil {
					res = res2
				}
			}
		}
		var sb strings.Builder
		var refs []SourceRef
		if len(res.Juris) > 0 {
			sb.WriteString("CRÓNICAS DEL TRIBUNAL SUPREMO:\n")
			for i, j := range res.Juris {
				if i >= 5 {
					break
				}
				link := "/jurisprudencia/" + j.ID
				snip := truncateRunes(stripHTMLToPlain(string(j.SnippetHTML)), 260)
				fmt.Fprintf(&sb, "- [Crónica %s (%s) · %s](%s)", j.Anio, j.Sala, truncateRunes(j.Titulo, 70), link)
				if j.ECLI != "" {
					fmt.Fprintf(&sb, " [%s]", j.ECLI)
				}
				if snip != "" {
					fmt.Fprintf(&sb, ": %s", snip)
				}
				sb.WriteString("\n")
				refs = append(refs, SourceRef{
					Kind:  "juris",
					Label: fmt.Sprintf("Crónica %s (%s) · %s", j.Anio, j.Sala, truncateRunes(j.Titulo, 55)),
					URL:   link,
				})
			}
		}
		if len(res.Sentencias) > 0 {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString("SENTENCIAS INDEXADAS:\n")
			for i, sn := range res.Sentencias {
				if i >= 5 {
					break
				}
				link := "/sentencias/" + sn.ID
				snip := truncateRunes(stripHTMLToPlain(string(sn.SnippetHTML)), 260)
				fmt.Fprintf(&sb, "- [%s · %s](%s) (%s, %s)", sn.ECLI, truncateRunes(sn.Titulo, 70), link, sn.Organo, boe.FormatDateHuman(sn.Fecha))
				if snip != "" {
					fmt.Fprintf(&sb, ": %s", snip)
				}
				sb.WriteString("\n")
				refs = append(refs, SourceRef{
					Kind:  "sentencia",
					Label: fmt.Sprintf("%s · %s", sn.ECLI, truncateRunes(sn.Titulo, 55)),
					URL:   link,
				})
			}
		}
		if sb.Len() == 0 {
			return fmt.Sprintf("No hay Crónicas TS ni sentencias indexadas en la base de datos local para %q.", q), nil
		}
		return strings.TrimSpace(sb.String()), refs

	case "consultar_novedades":
		limit := 15
		if v, ok := args["limit"].(float64); ok && v >= 1 && v <= 40 {
			limit = int(v)
		}
		return t.GetNovedades(ctx, limit)

	default:
		return "ERROR: herramienta desconocida: " + name, nil
	}
}

func formatGlobalSearchCompact(res search.GlobalResult, fecha string) (string, []SourceRef) {
	var sb strings.Builder
	var refs []SourceRef
	switch res.MatchQuality {
	case "relaxed":
		sb.WriteString("AVISO DE PRECISIÓN: no hubo coincidencia exacta con todos los términos; estos resultados son PARCIALES (solo coinciden algunos términos). NO los cites como regla aplicable sin comprobar el texto completo con leer_articulos.\n\n")
	case "synonym":
		sb.WriteString("AVISO DE PRECISIÓN: resultados obtenidos mediante sinónimos jurídicos. Verifica con leer_articulos el texto completo antes de afirmar lo que regula cada precepto.\n\n")
	case "fuzzy":
		sb.WriteString("AVISO DE PRECISIÓN: resultados obtenidos mediante corrección ortográfica aproximada. Verifica con leer_articulos.\n\n")
	}
	if res.DirectHit != nil {
		d := res.DirectHit
		link := fmt.Sprintf("/l/%s/%s#art=%s", d.IDBOE, d.BloqueSlug, d.NumArt)
		if fecha != "" {
			link += "&fecha=" + fecha
		}
		snip := truncateRunes(stripHTMLToPlain(string(d.SnippetHTML)), 280)
		fmt.Fprintf(&sb, "COINCIDENCIA DIRECTA: [%s · %s](%s) (%s)\n", d.IDBOE, d.ArtTitulo, link, truncateRunes(d.NormaTitulo, 60))
		if snip != "" {
			fmt.Fprintf(&sb, "  %s\n", snip)
		}
		refs = append(refs, SourceRef{
			Kind:  "articulo",
			Label: fmt.Sprintf("%s · %s", d.IDBOE, d.ArtTitulo),
			URL:   link,
		})
	}
	if len(res.Normas) > 0 {
		sb.WriteString("NORMAS COINCIDENTES:\n")
		for i, n := range res.Normas {
			if i >= 4 {
				break
			}
			estado := "VIGENTE"
			if n.EstatusDerogacion == "S" {
				estado = "DEROGADA"
			} else if n.EstatusAnulacion == "S" {
				estado = "ANULADA"
			}
			link := fmt.Sprintf("/l/%s/title1", n.IDBOE)
			if fecha != "" {
				link += "?fecha=" + fecha
			}
			fmt.Fprintf(&sb, "- [%s (%s)](%s) | %s | %s | %s\n", truncateRunes(n.Titulo, 75), n.IDBOE, link, n.Rango, n.Ambito, estado)
			refs = append(refs, SourceRef{
				Kind:  "ley",
				Label: fmt.Sprintf("%s (%s)", truncateRunes(n.Titulo, 65), n.IDBOE),
				URL:   link,
			})
		}
	}
	if len(res.Articulos) > 0 {
		sb.WriteString("ARTÍCULOS COINCIDENTES:\n")
		for i, a := range res.Articulos {
			if i >= 6 {
				break
			}
			link := fmt.Sprintf("/l/%s/%s#art=%s", a.IDBOE, a.BloqueSlug, a.NumArt)
			if fecha != "" {
				link += "&fecha=" + fecha
			}
			snip := truncateRunes(stripHTMLToPlain(string(a.SnippetHTML)), 220)
			fmt.Fprintf(&sb, "- [%s · %s](%s) — %s\n", a.IDBOE, a.ArtTitulo, link, snip)
			refs = append(refs, SourceRef{
				Kind:  "articulo",
				Label: fmt.Sprintf("%s · %s", a.IDBOE, a.ArtTitulo),
				URL:   link,
			})
		}
	}
	if sb.Len() == 0 {
		return fmt.Sprintf("Sin resultados en legislación consolidada para %q.", res.Query), nil
	}
	return strings.TrimSpace(sb.String()), refs
}

// BuildPageContext loads authoritative DB content for what the user is currently viewing.
// It intentionally avoids polluting the prompt with scraped UI HTML/buttons.
func (t *Tools) BuildPageContext(ctx context.Context, pc PageContext) ContextBundle {
	var bundle ContextBundle
	var sb strings.Builder
	fecha := sanitizeDate(pc.Fecha)
	hasAuthoritativeDB := false

	if pc.IDBOE != "" && rxBOEID.MatchString(pc.IDBOE) {
		idBoe := strings.ToUpper(pc.IDBOE)
		var titulo, rango, ambito, eDer, fAct string
		err := t.db.SQL().QueryRowContext(ctx,
			`SELECT titulo, rango, ambito, estatus_derogacion, fecha_actualizacion_boe FROM normas WHERE id_boe = ?`, idBoe).
			Scan(&titulo, &rango, &ambito, &eDer, &fAct)
		if err == nil {
			hasAuthoritativeDB = true
			estado := "VIGENTE"
			if eDer == "S" {
				estado = "DEROGADA"
			}
			bundle.Summary = fmt.Sprintf("%s (%s)", truncateRunes(titulo, 55), idBoe)
			fmt.Fprintf(&sb, "NORMA EN PANTALLA: %s (%s)\nRango: %s | Ámbito: %s | Estado: %s | Actualizada BOE: %s\n",
				titulo, idBoe, rango, ambito, estado, boe.FormatDateHuman(fAct))
			if fecha != "" {
				fmt.Fprintf(&sb, "Máquina del Tiempo activa: %s\n", fecha)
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
				res, artRefs := t.readArticlesStructured(ctx, idBoe, []string{numArt}, fecha, false, 3000)
				if res.foundCount == 0 && !strings.EqualFold(artSlug, numArt) {
					res2, artRefs2 := t.readArticlesStructured(ctx, idBoe, []string{artSlug}, fecha, false, 3000)
					if res2.foundCount > 0 {
						res, artRefs = res2, artRefs2
					}
				}
				if res.foundCount > 0 {
					fmt.Fprintf(&sb, "\nARTÍCULO ENFOCADO EN PANTALLA:\n%s\n", res.text)
					bundle.Summary = fmt.Sprintf("%s · Art. %s", truncateRunes(titulo, 38), numArt)
					bundle.Sources = append(bundle.Sources, artRefs...)
					loadedArt = true
				}
			}
			if !loadedArt {
				var q string
				var qArgs []any
				if blk := safeBloque(pc.Bloque); blk != "" && blk != "completa" && blk != "pdf" {
					q = `SELECT slug, titulo, derogado, markdown_vigente FROM articulos WHERE id_boe = ? AND bloque_slug = ? ORDER BY orden ASC LIMIT 3`
					qArgs = []any{idBoe, blk}
				} else {
					q = `SELECT slug, titulo, derogado, markdown_vigente FROM articulos WHERE id_boe = ? ORDER BY orden ASC LIMIT 3`
					qArgs = []any{idBoe}
				}
				if rows, err := t.db.SQL().QueryContext(ctx, q, qArgs...); err == nil {
					var excerpt strings.Builder
					for rows.Next() {
						var slug, atit string
						var der int
						var mdRaw []byte
						if rows.Scan(&slug, &atit, &der, &mdRaw) == nil {
							st := "VIGENTE"
							if der == 1 {
								st = "DEROGADO"
							}
							fmt.Fprintf(&excerpt, "\n- %s [%s]:\n%s\n", atit, st, truncateRunes(db.DecompressText(mdRaw), 850))
						}
					}
					_ = rows.Close()
					if excerpt.Len() > 0 {
						fmt.Fprintf(&sb, "\nPRECEPTOS DEL BLOQUE (%s):\n%s\n", safeBloque(pc.Bloque), strings.TrimSpace(excerpt.String()))
					}
				}
			}
		}
	} else if pc.PageType == "search" && strings.TrimSpace(pc.Query) != "" {
		hasAuthoritativeDB = true
		bundle.Summary = fmt.Sprintf("Búsqueda: «%s»", truncateRunes(pc.Query, 40))
		fmt.Fprintf(&sb, "El usuario está viendo resultados de búsqueda para: %q\n", pc.Query)
		if res, err := t.search.Global(ctx, pc.Query, pc.Ambito, fecha, 5); err == nil {
			txt, refs := formatGlobalSearchCompact(res, fecha)
			if txt != "" {
				fmt.Fprintf(&sb, "\n%s\n", txt)
				bundle.Sources = append(bundle.Sources, refs...)
			}
		}
	} else if pc.PageType == "novedades" {
		hasAuthoritativeDB = true
		bundle.Summary = "Novedades legislativas"
		novTxt, refs := t.GetNovedades(ctx, 10)
		fmt.Fprintf(&sb, "Novedades normativas recientes (últimos 30 días):\n%s\n", novTxt)
		bundle.Sources = append(bundle.Sources, refs...)
	} else if pc.PageType == "tablon" {
		hasAuthoritativeDB = true
		bundle.Summary = "Tablón de reformas"
		sb.WriteString("El usuario está viendo el Tablón cronológico de cambios normativos.\n")
	} else if pc.PageType == "jurisprudencia" && strings.TrimSpace(pc.JurisID) != "" {
		var anio, sala, ecli, titulo, idea string
		var mdRaw []byte
		err := t.db.SQL().QueryRowContext(ctx,
			`SELECT anio, sala, ecli, titulo, idea_clave, markdown FROM jurisprudencia_notas WHERE id = ?`, pc.JurisID).
			Scan(&anio, &sala, &ecli, &titulo, &idea, &mdRaw)
		if err == nil {
			hasAuthoritativeDB = true
			bundle.Summary = fmt.Sprintf("Crónica %s (%s)", ecli, sala)
			fmt.Fprintf(&sb, "CRÓNICA TS EN PANTALLA: %s | Año: %s | Sala: %s\nTítulo: %s\nIdea clave: %s\nExtracto:\n%s\n",
				ecli, anio, sala, titulo, idea, truncateRunes(db.DecompressText(mdRaw), 2600))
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
			hasAuthoritativeDB = true
			bundle.Summary = fmt.Sprintf("Sentencia %s", ecli)
			fmt.Fprintf(&sb, "SENTENCIA EN PANTALLA: %s | ROJ: %s | Órgano: %s\nTítulo: %s\nExtracto:\n%s\n",
				ecli, roj, organo, titulo, truncateRunes(db.DecompressText(mdRaw), 2800))
			bundle.Sources = append(bundle.Sources, SourceRef{
				Kind:  "sentencia",
				Label: fmt.Sprintf("%s · %s", ecli, truncateRunes(titulo, 55)),
				URL:   "/sentencias/" + pc.SentenciaID,
			})
		}
	}

	if sel := stripHTMLToPlain(pc.SelectedText); sel != "" {
		fmt.Fprintf(&sb, "\nFRAGMENTO SELECCIONADO POR EL USUARIO:\n\"\"\"\n%s\n\"\"\"\n", truncateRunes(sel, 2000))
	}
	// Only fall back to client VisibleText when DB context could NOT be loaded.
	if !hasAuthoritativeDB {
		if vis := stripHTMLToPlain(pc.VisibleText); vis != "" {
			fmt.Fprintf(&sb, "\nEXTRACTO VISIBLE EN PANTALLA:\n\"\"\"\n%s\n\"\"\"\n", truncateRunes(vis, 1800))
		}
	}

	bundle.ContextText = strings.TrimSpace(sb.String())
	return bundle
}

// PreloadForQuery returns authoritative article text for BYOK clients so they do not hallucinate.
func (t *Tools) PreloadForQuery(ctx context.Context, pc *PageContext, question string, limit int) ContextBundle {
	if limit <= 0 || limit > 6 {
		limit = 4
	}
	var parts []string
	var refs []SourceRef
	seen := map[string]bool{}
	addRef := func(in []SourceRef) {
		for _, r := range in {
			if r.URL != "" && !seen[r.URL] {
				seen[r.URL] = true
				refs = append(refs, r)
			}
		}
	}
	fecha := ""
	summary := ""
	if pc != nil {
		fecha = sanitizeDate(pc.Fecha)
		cb := t.BuildPageContext(ctx, *pc)
		if cb.ContextText != "" {
			parts = append(parts, cb.ContextText)
			summary = cb.Summary
			addRef(cb.Sources)
		}
	}
	if q := strings.TrimSpace(question); q != "" {
		if preTxt, preRefs := t.PreloadCitations(ctx, q, fecha); preTxt != "" {
			parts = append(parts, "ARTÍCULOS CITADOS EN LA PREGUNTA:\n"+preTxt)
			addRef(preRefs)
		} else if res, err := t.search.Global(ctx, q, "", fecha, limit); err == nil {
			if len(res.Articulos) > 0 {
				var blocks []string
				for i, a := range res.Articulos {
					if i >= 3 {
						break
					}
					artRes, artRefs := t.readArticlesStructured(ctx, a.IDBOE, []string{a.NumArt}, fecha, false, 1400)
					if artRes.foundCount > 0 {
						blocks = append(blocks, artRes.text)
						addRef(artRefs)
					}
				}
				if len(blocks) > 0 {
					parts = append(parts, "ARTÍCULOS RELEVANTES (FTS5):\n"+strings.Join(blocks, "\n\n"))
				}
			}
		}
	}
	return ContextBundle{
		Summary:     summary,
		ContextText: strings.Join(parts, "\n\n"),
		Sources:     refs,
	}
}

// ResolveNormID finds a norm's BOE ID and title by exact ID, alias, or title search (with TTL cache).
func (t *Tools) ResolveNormID(ctx context.Context, raw string) (idBoe, titulo string, ok bool) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", "", false
	}
	cacheKey := strings.ToLower(boe.StripAccents(clean))
	t.mu.RLock()
	if ent, hit := t.normCache[cacheKey]; hit && time.Now().Before(ent.exp) {
		t.mu.RUnlock()
		return ent.idBoe, ent.titulo, ent.ok
	}
	t.mu.RUnlock()

	store := func(id, tit string, found bool) (string, string, bool) {
		t.mu.Lock()
		if len(t.normCache) > 512 {
			t.normCache = map[string]normCacheEntry{}
		}
		t.normCache[cacheKey] = normCacheEntry{idBoe: id, titulo: tit, ok: found, exp: time.Now().Add(10 * time.Minute)}
		t.mu.Unlock()
		return id, tit, found
	}

	if rxBOEID.MatchString(clean) {
		id := strings.ToUpper(clean)
		if err := t.db.SQL().QueryRowContext(ctx, `SELECT titulo FROM normas WHERE id_boe = ?`, id).Scan(&titulo); err == nil {
			return store(id, titulo, true)
		}
		return store(id, id, true)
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
		return store(idBoe, titulo, true)
	}

	// 2. Fallback to FTS5 norm search
	res, err := t.search.Global(ctx, clean, "all", "", 3)
	if err == nil && len(res.Normas) > 0 {
		return store(res.Normas[0].IDBOE, res.Normas[0].Titulo, true)
	}
	return store("", "", false)
}

type readArticlesResult struct {
	text       string
	foundCount int
	errMsg     string
}

func (t *Tools) readArticlesStructured(ctx context.Context, ley string, articulos []string, fecha string, incluirHistorial bool, perArtMax int) (readArticlesResult, []SourceRef) {
	idBoe, titulo, ok := t.ResolveNormID(ctx, ley)
	if !ok {
		return readArticlesResult{errMsg: fmt.Sprintf("no se encontró ninguna norma coincidente con %q", ley)}, nil
	}
	if len(articulos) == 0 {
		return readArticlesResult{errMsg: "debes indicar al menos un número de artículo"}, nil
	}
	if len(articulos) > 6 {
		articulos = articulos[:6]
	}
	if perArtMax <= 0 {
		perArtMax = 2200
	}

	var sb strings.Builder
	var refs []SourceRef
	found := 0

	fmt.Fprintf(&sb, "NORMA: %s (%s)\n", truncateRunes(titulo, 85), idBoe)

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
			// Fallback for dispositions stored without "art-" prefix (e.g. da-1, dt-2, df-1)
			altSlug := strings.ToLower(strings.TrimSpace(boe.StripAccents(rawArt)))
			err = t.db.SQL().QueryRowContext(ctx,
				`SELECT id, bloque_slug, titulo, derogado, proxima_vigencia, nota_mod, tiene_historial, markdown_vigente
				 FROM articulos
				 WHERE id_boe = ? AND slug = ?
				 LIMIT 1`, idBoe, altSlug).
				Scan(&artID, &bloqueSlug, &artTitle, &derogado, &proxVig, &notaMod, &tieneHist, &mdRaw)
			if err == nil {
				slug = altSlug
				num = altSlug
			}
		}
		if err != nil {
			fmt.Fprintf(&sb, "\n- Art. %s: no localizado en %s\n", rawArt, idBoe)
			continue
		}

		found++
		texto := db.DecompressText(mdRaw)
		estado := "VIGENTE"
		if derogado == 1 {
			estado = "DEROGADO"
		}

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
				estado = "HISTORICO_EN_" + fecha
			} else {
				estado = "SIN_VERSION_HISTORICA_EN_" + fecha + " (mostrando redacción actual)"
			}
		}

		enlace := fmt.Sprintf("/l/%s/%s#art=%s", idBoe, bloqueSlug, num)
		if fecha != "" {
			enlace += "&fecha=" + fecha
		}

		fmt.Fprintf(&sb, "\n[%s | %s | %s]\n", artTitle, estado, enlace)
		if proxVig != "" {
			fmt.Fprintf(&sb, "ALERTA REFORMA PENDIENTE (vacatio legis): en vigor desde %s\n", boe.FormatDateHuman(proxVig))
		}
		if strings.TrimSpace(notaMod) != "" {
			fmt.Fprintf(&sb, "Nota: %s\n", truncateRunes(strings.TrimSpace(notaMod), 240))
		}
		fmt.Fprintf(&sb, "%s\n", truncateRunes(strings.TrimSpace(texto), perArtMax))

		// Mini-grafo normativo automático (vLex/Tirant style): hasta 4 concordancias directas al leer 1–3 artículos.
		if len(articulos) <= 3 {
			if hint := t.inlineConcordanciasHint(ctx, idBoe, "art-"+num); hint != "" {
				fmt.Fprintf(&sb, "Concordancias: %s\n", hint)
			}
		}

		if incluirHistorial && tieneHist == 1 {
			rows, hErr := t.db.SQL().QueryContext(ctx,
				`SELECT vigente_desde, vigente_hasta, nota_mod, markdown
				 FROM articulo_versiones
				 WHERE articulo_id = ? AND es_actual = 0
				 ORDER BY orden DESC
				 LIMIT 3`, artID)
			if hErr == nil {
				var hParts []string
				for rows.Next() {
					var d, h, n string
					var hm []byte
					if rows.Scan(&d, &h, &n, &hm) == nil {
						hParts = append(hParts, fmt.Sprintf("  - [%s → %s | %s]: %s",
							boe.FormatDateHuman(d), boe.FormatDateHuman(h), truncateRunes(n, 100), truncateRunes(strings.TrimSpace(db.DecompressText(hm)), 550)))
					}
				}
				_ = rows.Close()
				if len(hParts) > 0 {
					sb.WriteString("HISTORIAL:\n")
					sb.WriteString(strings.Join(hParts, "\n"))
					sb.WriteString("\n")
				}
			}
		}

		refs = append(refs, SourceRef{
			Kind:  "articulo",
			Label: fmt.Sprintf("%s · %s", idBoe, artTitle),
			URL:   enlace,
		})
	}

	return readArticlesResult{
		text:       strings.TrimSpace(sb.String()),
		foundCount: found,
	}, refs
}

// ReadArticles loads one or more articles directly from SQLite in compact Markdown, respecting Time Machine fecha.
func (t *Tools) ReadArticles(ctx context.Context, ley string, articulos []string, fecha string, incluirHistorial bool) (string, []SourceRef) {
	perArt := 2200
	if len(articulos) >= 4 {
		perArt = 1500
	}
	res, refs := t.readArticlesStructured(ctx, ley, articulos, fecha, incluirHistorial, perArt)
	if res.errMsg != "" {
		return "ERROR: " + res.errMsg, nil
	}
	return res.text, refs
}

// GetConcordancias retrieves incoming and outgoing article/norm cross-references in compact format.
func (t *Tools) GetConcordancias(ctx context.Context, ley, articulo string) (string, []SourceRef) {
	idBoe, titulo, ok := t.ResolveNormID(ctx, ley)
	if !ok {
		return fmt.Sprintf("ERROR: no se encontró ninguna norma coincidente con %q", ley), nil
	}
	slug := normalizeArtSlug(articulo)

	var sb strings.Builder
	var refs []SourceRef
	fmt.Fprintf(&sb, "CONCORDANCIAS DE %s (%s) · %s:\n", truncateRunes(titulo, 65), idBoe, slug)

	salCount := 0
	rows, err := t.db.SQL().QueryContext(ctx,
		`SELECT r.destino_id_boe, r.destino_art_slug, COALESCE(a.bloque_slug, 'title1'), r.texto
		 FROM remisiones_articulos r
		 LEFT JOIN articulos a ON a.id_boe = r.destino_id_boe AND a.slug = r.destino_art_slug
		 WHERE r.origen_id_boe = ? AND r.origen_art_slug = ?
		 LIMIT 10`, idBoe, slug)
	if err == nil {
		var lines []string
		for rows.Next() {
			var dBOE, dArt, dBlk, txt string
			if rows.Scan(&dBOE, &dArt, &dBlk, &txt) == nil {
				link := fmt.Sprintf("/l/%s/%s#art=%s", dBOE, dBlk, strings.TrimPrefix(dArt, "art-"))
				lines = append(lines, fmt.Sprintf("- [%s · %s](%s) (%s)", dBOE, dArt, link, truncateRunes(txt, 70)))
				salCount++
				if len(refs) < 5 {
					refs = append(refs, SourceRef{Kind: "concordancia", Label: fmt.Sprintf("%s · %s", dBOE, dArt), URL: link})
				}
			}
		}
		_ = rows.Close()
		if len(lines) > 0 {
			sb.WriteString("Cita a:\n")
			sb.WriteString(strings.Join(lines, "\n"))
			sb.WriteString("\n")
		}
	}

	entCount := 0
	rows2, err := t.db.SQL().QueryContext(ctx,
		`SELECT r.origen_id_boe, r.origen_art_slug, COALESCE(a.bloque_slug, 'title1'), COALESCE(a.titulo, r.texto)
		 FROM remisiones_articulos r
		 LEFT JOIN articulos a ON a.id_boe = r.origen_id_boe AND a.slug = r.origen_art_slug
		 WHERE r.destino_id_boe = ? AND r.destino_art_slug = ?
		 LIMIT 10`, idBoe, slug)
	if err == nil {
		var lines []string
		for rows2.Next() {
			var oBOE, oArt, oBlk, txt string
			if rows2.Scan(&oBOE, &oArt, &oBlk, &txt) == nil {
				link := fmt.Sprintf("/l/%s/%s#art=%s", oBOE, oBlk, strings.TrimPrefix(oArt, "art-"))
				lines = append(lines, fmt.Sprintf("- [%s · %s](%s) (%s)", oBOE, oArt, link, truncateRunes(txt, 70)))
				entCount++
			}
		}
		_ = rows2.Close()
		if len(lines) > 0 {
			sb.WriteString("Citado por:\n")
			sb.WriteString(strings.Join(lines, "\n"))
			sb.WriteString("\n")
		}
	}

	if salCount == 0 && entCount == 0 {
		sb.WriteString("Sin concordancias registradas en la base de datos local.\n")
	}
	return strings.TrimSpace(sb.String()), refs
}

// GetNovedades returns recent BOE legislative updates and vacatio legis notices in compact format.
func (t *Tools) GetNovedades(ctx context.Context, limit int) (string, []SourceRef) {
	var sb strings.Builder
	var refs []SourceRef

	rows, err := t.db.SQL().QueryContext(ctx,
		`SELECT e.id_boe, n.titulo, e.tipo, e.fecha
		 FROM novedades_eventos e
		 JOIN normas n ON n.id_boe = e.id_boe
		 ORDER BY e.fecha DESC, e.id_boe DESC
		 LIMIT ?`, limit)
	if err == nil {
		for rows.Next() {
			var idBoe, titulo, tipo, fecha string
			if rows.Scan(&idBoe, &titulo, &tipo, &fecha) == nil {
				link := fmt.Sprintf("/l/%s/title1", idBoe)
				fmt.Fprintf(&sb, "- %s | %s | [%s (%s)](%s)\n", boe.FormatDateHuman(fecha), tipo, truncateRunes(titulo, 75), idBoe, link)
				if len(refs) < 5 {
					refs = append(refs, SourceRef{
						Kind:  "novedad",
						Label: fmt.Sprintf("%s · %s", idBoe, truncateRunes(titulo, 50)),
						URL:   link,
					})
				}
			}
		}
		_ = rows.Close()
	}
	if sb.Len() == 0 {
		return "No hay novedades recientes registradas.", nil
	}
	return strings.TrimSpace(sb.String()), refs
}

// anchorConcepts maps high-frequency Spanish legal concepts to canonical anchor articles.
// They are only included in context when actually resolved and read from the local SQLite database.
var anchorConcepts = []struct {
	needle string
	law    string
	arts   []string
}{
	{"legitima defensa", "CP", []string{"20"}},
	{"estado de necesidad", "CP", []string{"20"}},
	{"responsabilidad civil extracontractual", "CC", []string{"1902"}},
	{"silencio administrativo", "LPAC", []string{"24"}},
	{"recurso de alzada", "LPAC", []string{"121", "122"}},
	{"recurso de reposicion", "LPAC", []string{"123", "124"}},
	{"prescripcion acciones personales", "CC", []string{"1964"}},
	{"despido disciplinario", "ET", []string{"54", "55"}},
	{"despido improcedente", "ET", []string{"56"}},
	{"tutela judicial efectiva", "CE", []string{"24"}},
	{"derecho al honor", "CE", []string{"18"}},
	{"clausula penal", "CC", []string{"1152"}},
	{"enriquecimiento injusto", "CC", []string{"1895"}},
}

// PreloadCitations scans a question for direct article citations (e.g. "art. 138 CP", "art. 1902 del Código Civil")
// or classic legal concepts and returns authoritative text snippets before the first LLM turn.
func (t *Tools) PreloadCitations(ctx context.Context, question, fecha string) (string, []SourceRef) {
	matches := rxCitas.FindAllStringSubmatch(question, 6)
	grouped := map[string][]string{}
	order := []string{}
	stopLaws := map[string]bool{
		"del": true, "que": true, "los": true, "las": true, "una": true, "uno": true,
		"con": true, "por": true, "para": true, "este": true, "esta": true, "sobre": true,
		"como": true, "pero": true, "cuyo": true, "cuya": true, "donde": true,
	}

	for _, m := range matches {
		rawArts, rawLaw := m[1], strings.TrimSpace(m[2])
		// Trim trailing conversational stopwords from multi-word captures (e.g. "CE y el" -> "CE").
		law := cleanLawCandidate(rawLaw, stopLaws)
		if law == "" || stopLaws[strings.ToLower(law)] || len(law) < 2 {
			continue
		}
		nums := rxArtNum.FindAllString(rawArts, 4)
		if len(nums) == 0 {
			continue
		}
		k := strings.ToLower(boe.StripAccents(law))
		if _, exists := grouped[k]; !exists {
			order = append(order, law)
		}
		for _, n := range nums {
			grouped[k] = append(grouped[k], strings.TrimSpace(n))
		}
	}

	// If no explicit article was cited, check verified anchor concepts (zero LLM/API cost).
	if len(order) == 0 {
		qNorm := strings.ToLower(boe.StripAccents(question))
		for _, ac := range anchorConcepts {
			if strings.Contains(qNorm, ac.needle) {
				k := strings.ToLower(boe.StripAccents(ac.law))
				if _, exists := grouped[k]; !exists {
					order = append(order, ac.law)
				}
				grouped[k] = append(grouped[k], ac.arts...)
				if len(order) >= 2 {
					break
				}
			}
		}
	}

	if len(order) == 0 {
		return "", nil
	}

	var parts []string
	var refs []SourceRef
	for i, law := range order {
		if i >= 3 {
			break
		}
		arts := uniqueStrings(grouped[strings.ToLower(boe.StripAccents(law))])
		if len(arts) > 4 {
			arts = arts[:4]
		}
		res, r := t.readArticlesStructured(ctx, law, arts, fecha, false, 1800)
		if res.foundCount > 0 {
			parts = append(parts, res.text)
			refs = append(refs, r...)
		}
	}
	if len(parts) == 0 {
		return "", nil
	}
	return strings.Join(parts, "\n\n"), refs
}

func cleanLawCandidate(raw string, stop map[string]bool) string {
	words := strings.Fields(strings.TrimRight(raw, ".,;:?!()"))
	for len(words) > 0 {
		last := strings.ToLower(words[len(words)-1])
		if stop[last] || last == "de" || last == "la" || last == "el" || last == "en" || last == "se" || last == "es" || last == "su" || last == "al" {
			words = words[:len(words)-1]
			continue
		}
		break
	}
	return strings.Join(words, " ")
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

// inlineConcordanciasHint returns up to 4 compact cross-references for an article so Leia
// sees immediate normative links across laws without needing an extra tool round-trip.
func (t *Tools) inlineConcordanciasHint(ctx context.Context, idBoe, artSlug string) string {
	if t.db == nil || t.db.SQL() == nil || idBoe == "" || artSlug == "" {
		return ""
	}
	slug := normalizeArtSlug(artSlug)
	rows, err := t.db.SQL().QueryContext(ctx,
		`SELECT destino_id_boe, destino_art_slug
		 FROM remisiones_articulos
		 WHERE origen_id_boe = ? AND origen_art_slug = ? AND destino_id_boe <> ''
		 LIMIT 4`, idBoe, slug)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var refs []string
	seen := map[string]bool{}
	for rows.Next() {
		var dBOE, dArt string
		if rows.Scan(&dBOE, &dArt) == nil && dBOE != "" {
			label := dBOE
			if dArt != "" {
				label += " · " + strings.TrimPrefix(dArt, "art-")
			}
			if !seen[label] {
				seen[label] = true
				refs = append(refs, label)
			}
		}
	}
	return strings.Join(refs, "; ")
}


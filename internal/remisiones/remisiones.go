package remisiones

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

var (
	aliasClasicos = map[string]string{
		"constitucion espanola":                       "BOE-A-1978-31229",
		"codigo civil":                                "BOE-A-1889-4763",
		"codigo penal":                                "BOE-A-1995-25444",
		"codigo de comercio":                          "BOE-A-1885-6627",
		"ley de enjuiciamiento civil":                 "BOE-A-2000-323",
		"ley de enjuiciamiento criminal":              "BOE-A-1882-6036",
		"estatuto de los trabajadores":                "BOE-A-2015-11430",
		"ley general tributaria":                      "BOE-A-2003-23186",
		"procedimiento administrativo comun":          "BOE-A-2015-10565",
		"regimen juridico del sector publico":         "BOE-A-2015-10566",
		"jurisdiccion social":                         "BOE-A-2011-15936",
		"jurisdiccion contencioso-administrativa":     "BOE-A-1998-16718",
		"ley organica del poder judicial":             "BOE-A-1985-12666",
		"ley de sociedades de capital":                "BOE-A-2010-10544",
		"ley general de la seguridad social":          "BOE-A-2015-11724",
		"proteccion de datos personales":              "BOE-A-2018-16673",
		"estatuto basico del empleado publico":        "BOE-A-2015-11719",
	}

	// Official dictionaries from:
	// - https://www.boe.es/datosabiertos/api/datos-auxiliares/relaciones-anteriores
	// - https://www.boe.es/datosabiertos/api/datos-auxiliares/relaciones-posteriores
	relacionesAnteriores = map[string]string{
		"201": "CORRECCIÓN de errores", "202": "CORRECCIÓN de erratas",
		"203": "CORRIGE errores", "204": "CORRIGE erratas",
		"210": "DEROGA", "211": "DEROGA lo indicado",
		"212": "DEROGA con la excepción indicada", "213": "DEROGA en cuanto se oponga",
		"214": "DEROGA en la forma indicada", "215": "DEROGA parcialmente",
		"216": "DEROGA de forma reiterada", "217": "DEROGA tácitamente",
		"220": "ANULA", "221": "ANULA las ediciones anteriores de las normas",
		"230": "DEJA SIN EFECTO", "231": "SUSPENDE", "235": "SUPRIME",
		"245": "SUSTITUYE", "247": "ENMIENDAS",
		"270": "MODIFICA", "271": "MODIFICA el plan publicado por",
		"272": "MODIFICA determinados preceptos",
		"300": "PUBLICA", "301": "PUBLICA Acuerdo de convalidación",
		"303": "PUBLICA el texto revisado", "330": "CITA", "331": "EN RELACIÓN con",
		"400": "ACEPTA", "401": "PRORROGA", "402": "INTERPRETA",
		"404": "ACTUALIZA", "406": "AMPLÍA", "407": "AÑADE", "408": "COMPLETA",
		"420": "APRUEBA", "421": "AUTORIZA", "422": "RATIFICA",
		"426": "TRANSPONE", "427": "TRANSPONE parcialmente",
		"430": "ADHESIÓN", "440": "DE CONFORMIDAD con",
		"470": "DECLARA", "480": "DECLARA la vigencia", "490": "DESARROLLA",
		"520": "Conflicto promovido en relación con",
		"530": "Cuestión promovida por supuesta inconstitucionalidad",
		"540": "DISPONE el cumplimiento de la Sentencia",
		"552": "Recurso promovido contra", "693": "DICTADA",
		"694": "Recurso planteado en relación con",
	}

	relacionesPosteriores = map[string]string{
		"201": "CORRECCIÓN de errores", "202": "CORRECCIÓN de erratas",
		"203": "SE CORRIGEN errores", "204": "SE CORRIGEN erratas",
		"210": "SE DEROGA", "211": "SE DEROGA lo indicado",
		"212": "SE DEROGA con la excepción indicada", "213": "SE DEROGA en cuanto se oponga",
		"214": "SE DEROGA en la forma indicada", "215": "SE DEROGA parcialmente",
		"216": "Se DEROGA de forma reiterada", "217": "SE DEROGA tácitamente",
		"220": "SE ANULA", "221": "SE ANULAN las ediciones anteriores de las normas",
		"230": "SE DEJA SIN EFECTO", "231": "SE SUSPENDE", "235": "SE SUPRIME",
		"245": "SE SUSTITUYE", "247": "SE PUBLICA Enmienda",
		"270": "SE MODIFICA", "271": "SE MODIFICA el plan",
		"272": "SE MODIFICAN determinados preceptos",
		"300": "SE PUBLICA", "301": "SE PUBLICA Acuerdo de convalidación",
		"303": "SE PUBLICA el texto revisado", "330": "CITA", "331": "SE DICTA EN RELACIÓN",
		"400": "SE ACEPTA", "401": "SE PRORROGA", "402": "SE INTERPRETA",
		"404": "SE ACTUALIZA", "406": "SE AMPLÍA", "407": "SE AÑADE", "408": "SE COMPLETA",
		"420": "SE APRUEBA", "421": "SE AUTORIZA", "422": "SE RATIFICA",
		"426": "SE TRANSPONE", "427": "SE TRANSPONE parcialmente",
		"430": "ADHESIÓN", "440": "SE DICTA DE CONFORMIDAD",
		"470": "SE DECLARA", "480": "SE DECLARA la vigencia", "490": "SE DESARROLLA",
		"520": "Conflicto", "530": "Cuestión",
		"540": "SE DISPONE el cumplimiento de la Sentencia",
		"552": "Recurso", "693": "SE DICTA", "694": "Recurso",
	}

	rxNormaNumAno = regexp.MustCompile(`(?i)\b(?:Ley\s+Org[áa]nica|Ley|Real\s+Decreto[- ]ley|Real\s+Decreto\s+Legislativo|Real\s+Decreto|Orden|Reglamento)\s+(\d{1,4}/\d{4})\b`)
	rxArtCita     = regexp.MustCompile(`(?i)\b(?:art[íi]culos?|arts?\.?)\s+(\d+(?:\s+` + boe.OrdinalLatino + `(?:\s+[a-z]\b)?|\s+[a-z]\b)?)(?:\s+(?:de\s+la\s+presente\s+Ley|de\s+esta\s+Ley|del\s+presente\s+C[óo]digo|(?:del|de\s+(?:la|el))\s+(?:texto\s+refundido\s+de\s+(?:la|el)\s+|Ley\s+de(?:l|\s+la)\s+)?([A-ZÁÉÍÓÚÑa-záéíóúñ][^.;:\n,)]{3,95}?))(?:[,.;:\)\]\n]|$))?`)
)

// Service builds bidirectional cross-references combining BOE /analisis JSON
// and lexical citation extraction over current articles.
type Service struct {
	db     *db.DB
	client *boe.Client
}

func NewService(database *db.DB, client *boe.Client) *Service {
	return &Service{db: database, client: client}
}

// Run updates remisiones for up to limit pending norms.
func (s *Service) Run(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	runID, _ := s.db.StartSyncRun(ctx, "remisiones")

	// Build catalog lookup tables
	catalogIDs := map[string]bool{}
	byNumAno := map[string]string{}
	byAmbito := map[string]string{}
	rows, err := s.db.SQL().QueryContext(ctx, `SELECT id_boe, titulo, ambito FROM normas`)
	if err != nil {
		_ = s.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return 0, err
	}
	for rows.Next() {
		var id, titulo, ambito string
		if rows.Scan(&id, &titulo, &ambito) != nil {
			continue
		}
		catalogIDs[id] = true
		byAmbito[id] = strings.ToLower(ambito)
		if m := rxNormaNumAno.FindStringSubmatch(titulo); len(m) > 1 {
			key := m[1]
			if _, exists := byNumAno[key]; !exists || strings.Contains(strings.ToLower(ambito), "estatal") {
				byNumAno[key] = id
			}
		}
	}
	_ = rows.Close()

	// Select pending norms
	pRows, err := s.db.SQL().QueryContext(ctx,
		`SELECT id_boe FROM normas WHERE remisiones_pendientes=1 AND sin_articulado=0 LIMIT ?`, limit)
	if err != nil {
		_ = s.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return 0, err
	}
	var pendientes []string
	for pRows.Next() {
		var id string
		if pRows.Scan(&id) == nil {
			pendientes = append(pendientes, id)
		}
	}
	_ = pRows.Close()

	procesadas := 0
	for _, idBoe := range pendientes {
		if ctx.Err() != nil {
			break
		}
		analisis, _ := s.client.FetchAnalisisJSON(ctx, idBoe)
		salientes, entrantes := extractAnalisisRefs(analisis, catalogIDs)
		artCitas := s.extractArticleCitations(ctx, idBoe, byNumAno)

		err := s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
			for _, ref := range salientes {
				if ref.idBoe == idBoe {
					continue
				}
				_, _ = tx.ExecContext(ctx,
					`INSERT OR IGNORE INTO remisiones_normas(origen_id_boe, destino_id_boe, relacion) VALUES(?,?,?)`,
					idBoe, ref.idBoe, ref.relacion,
				)
			}
			for _, ref := range entrantes {
				if ref.idBoe == idBoe {
					continue
				}
				_, _ = tx.ExecContext(ctx,
					`INSERT OR IGNORE INTO remisiones_normas(origen_id_boe, destino_id_boe, relacion) VALUES(?,?,?)`,
					ref.idBoe, idBoe, ref.relacion,
				)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM remisiones_articulos WHERE origen_id_boe=?`, idBoe); err != nil {
				return err
			}
			stmt, err := tx.PrepareContext(ctx,
				`INSERT OR IGNORE INTO remisiones_articulos(origen_id_boe, origen_art_slug, destino_id_boe, destino_art_slug, texto)
				 VALUES(?,?,?,?,?)`)
			if err != nil {
				return err
			}
			defer stmt.Close()
			for _, c := range artCitas {
				if _, err := stmt.ExecContext(ctx, idBoe, c.origenArt, c.destinoID, c.destinoArt, c.texto); err != nil {
					return err
				}
			}
			_, err = tx.ExecContext(ctx, `UPDATE normas SET remisiones_pendientes=0 WHERE id_boe=?`, idBoe)
			return err
		})
		if err == nil {
			procesadas++
		}
	}

	_ = eFinish(ctx, s.db, runID, fmt.Sprintf("procesadas=%d", procesadas))
	return procesadas, nil
}

func eFinish(ctx context.Context, database *db.DB, id int64, resumen string) error {
	return database.FinishSyncRun(ctx, id, "ok", resumen, "")
}

type normRef struct {
	idBoe    string
	relacion string
}

func resolveRelLabel(raw map[string]any, dict map[string]string) string {
	switch rv := raw["relacion"].(type) {
	case string:
		s := strings.TrimSpace(rv)
		if label, ok := dict[s]; ok {
			return label
		}
		if s != "" {
			return s
		}
	case map[string]any:
		if s, ok := rv["texto"].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		if s, ok := rv["codigo"].(string); ok {
			code := strings.TrimSpace(s)
			if label, ok := dict[code]; ok {
				return label
			}
			if code != "" {
				return code
			}
		}
	}
	return "referencia"
}

func extractAnalisisRefs(analisis map[string]any, catalogIDs map[string]bool) (salientes, entrantes []normRef) {
	if len(analisis) == 0 {
		return nil, nil
	}
	var walk func(node any, dict map[string]string, dst *[]normRef, seen map[string]bool)
	walk = func(node any, dict map[string]string, dst *[]normRef, seen map[string]bool) {
		switch v := node.(type) {
		case []any:
			for _, el := range v {
				walk(el, dict, dst, seen)
			}
		case map[string]any:
			idRef := ""
			if s, ok := v["id_norma"].(string); ok {
				idRef = strings.ToUpper(strings.TrimSpace(s))
			} else if s, ok := v["identificador"].(string); ok {
				idRef = strings.ToUpper(strings.TrimSpace(s))
			}
			rel := resolveRelLabel(v, dict)
			if strings.HasPrefix(idRef, "BOE-") && catalogIDs[idRef] && len(*dst) < 60 {
				k := idRef + "::" + rel
				if !seen[k] {
					seen[k] = true
					*dst = append(*dst, normRef{idBoe: idRef, relacion: rel})
				}
			}
			for _, child := range v {
				switch child.(type) {
				case map[string]any, []any:
					walk(child, dict, dst, seen)
				}
			}
		}
	}

	// BOE /analisis JSON wraps references inside "referencias": {"anteriores": [...], "posteriores": [...]}
	// or occasionally at top level. Check both safely.
	roots := []map[string]any{analisis}
	if refsMap, ok := analisis["referencias"].(map[string]any); ok {
		roots = append(roots, refsMap)
	}

	seenS := map[string]bool{}
	seenE := map[string]bool{}
	for _, root := range roots {
		for _, k := range []string{"anteriores", "referencias_anteriores"} {
			if n, ok := root[k]; ok {
				walk(n, relacionesAnteriores, &salientes, seenS)
			}
		}
		for _, k := range []string{"posteriores", "referencias_posteriores"} {
			if n, ok := root[k]; ok {
				walk(n, relacionesPosteriores, &entrantes, seenE)
			}
		}
	}
	return salientes, entrantes
}

type artCitation struct {
	origenArt  string
	destinoID  string
	destinoArt string
	texto      string
}

func (s *Service) extractArticleCitations(ctx context.Context, idBoe string, byNumAno map[string]string) []artCitation {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT slug, markdown_vigente FROM articulos WHERE id_boe=?`, idBoe)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []artCitation
	for rows.Next() {
		var slugOrig string
		var mdRaw []byte
		if rows.Scan(&slugOrig, &mdRaw) != nil {
			continue
		}
		md := db.DecompressText(mdRaw)
		lines := strings.Split(md, "\n")
		if len(lines) < 2 {
			continue
		}
		body := strings.Join(lines[1:], "\n")
		seen := map[string]bool{}
		count := 0
		for _, m := range rxArtCita.FindAllStringSubmatch(body, -1) {
			numRaw := strings.TrimSpace(m[1])
			normaRaw := ""
			if len(m) > 2 {
				normaRaw = strings.TrimSpace(m[2])
			}
			destArt := "art-" + boe.Slugify(numRaw)
			destID := resolveNormaDestino(normaRaw, byNumAno)
			if destID == "" {
				if normaRaw != "" && len(normaRaw) > 12 {
					continue
				}
				destID = idBoe
			}
			if destID == idBoe && destArt == slugOrig {
				continue
			}
			key := destID + "::" + destArt
			if seen[key] {
				continue
			}
			seen[key] = true
			txt := strings.TrimSpace(m[0])
			if len(txt) > 100 {
				txt = txt[:100]
			}
			out = append(out, artCitation{
				origenArt:  slugOrig,
				destinoID:  destID,
				destinoArt: destArt,
				texto:      txt,
			})
			count++
			if count >= 25 {
				break
			}
		}
	}
	return out
}

func resolveNormaDestino(frag string, byNumAno map[string]string) string {
	if frag == "" {
		return ""
	}
	if m := rxNormaNumAno.FindStringSubmatch(frag); len(m) > 1 {
		if id, ok := byNumAno[m[1]]; ok {
			return id
		}
	}
	norm := boe.StripAccents(frag)
	for alias, id := range aliasClasicos {
		if strings.Contains(norm, alias) {
			return id
		}
	}
	return ""
}

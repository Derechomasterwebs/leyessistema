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
		"constitucion espanola":       "BOE-A-1978-31229",
		"codigo civil":                "BOE-A-1889-4763",
		"codigo penal":                "BOE-A-1995-25444",
		"codigo de comercio":          "BOE-A-1885-6627",
		"ley de enjuiciamiento civil": "BOE-A-2000-323",
		"ley de enjuiciamiento criminal": "BOE-A-1882-6036",
		"estatuto de los trabajadores": "BOE-A-2015-11430",
		"ley general tributaria":      "BOE-A-2003-23186",
	}

	rxNormaNumAno = regexp.MustCompile(`(?i)\b(?:Ley\s+Org[áa]nica|Ley|Real\s+Decreto[- ]ley|Real\s+Decreto\s+Legislativo|Real\s+Decreto|Orden|Reglamento)\s+(\d{1,4}/\d{4})\b`)
	rxArtCita     = regexp.MustCompile(`(?i)\b(?:art[íi]culos?|arts?\.?)\s+(\d+(?:\s+` + boe.OrdinalLatino + `(?:\s+[a-z])?|\s+[a-z])?)(?:\s+(?:de\s+la\s+presente\s+Ley|de\s+esta\s+Ley|del\s+presente\s+C[óo]digo|de\s+(?:la\s+|el\s+)?([A-ZÁÉÍÓÚÑ][^.;:\n]{4,90}?))(?:[,.;:\)\]\n]|$))?`)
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

func extractAnalisisRefs(analisis map[string]any, catalogIDs map[string]bool) (salientes, entrantes []normRef) {
	if len(analisis) == 0 {
		return nil, nil
	}
	var walk func(node any, dst *[]normRef, seen map[string]bool)
	walk = func(node any, dst *[]normRef, seen map[string]bool) {
		switch v := node.(type) {
		case []any:
			for _, el := range v {
				walk(el, dst, seen)
			}
		case map[string]any:
			idRef := ""
			if s, ok := v["id_norma"].(string); ok {
				idRef = strings.ToUpper(strings.TrimSpace(s))
			} else if s, ok := v["identificador"].(string); ok {
				idRef = strings.ToUpper(strings.TrimSpace(s))
			}
			rel := "referencia"
			switch rv := v["relacion"].(type) {
			case string:
				if strings.TrimSpace(rv) != "" {
					rel = strings.TrimSpace(rv)
				}
			case map[string]any:
				if s, ok := rv["texto"].(string); ok && strings.TrimSpace(s) != "" {
					rel = strings.TrimSpace(s)
				} else if s, ok := rv["codigo"].(string); ok && strings.TrimSpace(s) != "" {
					rel = strings.TrimSpace(s)
				}
			}
			if strings.HasPrefix(idRef, "BOE-") && catalogIDs[idRef] && len(*dst) < 40 {
				k := idRef + "::" + rel
				if !seen[k] {
					seen[k] = true
					*dst = append(*dst, normRef{idBoe: idRef, relacion: rel})
				}
			}
			for _, child := range v {
				switch child.(type) {
				case map[string]any, []any:
					walk(child, dst, seen)
				}
			}
		}
	}

	seenS := map[string]bool{}
	seenE := map[string]bool{}
	for _, k := range []string{"anteriores", "referencias_anteriores"} {
		if n, ok := analisis[k]; ok {
			walk(n, &salientes, seenS)
		}
	}
	for _, k := range []string{"posteriores", "referencias_posteriores"} {
		if n, ok := analisis[k]; ok {
			walk(n, &entrantes, seenE)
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

package eurlex

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

const (
	// DefaultSPARQLURL is the official public EU Publications Office CELLAR SPARQL endpoint.
	DefaultSPARQLURL = "https://publications.europa.eu/webapi/rdf/sparql"
	// DefaultResourceBase is the official CELLAR REST content-negotiation endpoint.
	DefaultResourceBase = "https://publications.europa.eu/resource/celex/"
)

// ActMeta describes a single EU legal act returned by CELLAR SPARQL.
type ActMeta struct {
	CELEX string
	Title string
	Date  string // YYYY-MM-DD
	Rango string
}

// ParsedArticle represents one extracted article or section of an EU legal act.
type ParsedArticle struct {
	Slug     string
	Titulo   string
	Markdown string
}

// Service fetches official EU legislation (Sector 3: Regulations, Directives,
// Decisions) in Spanish from EUR-Lex CELLAR without API keys or browsers.
type Service struct {
	db           *db.DB
	httpClient   *http.Client
	sparqlURL    string
	resourceBase string
}

// NewService constructs a CELLAR API client backed by the shared SQLite DB.
func NewService(database *db.DB) *Service {
	return &Service{
		db: database,
		httpClient: &http.Client{
			Timeout: 45 * time.Second,
		},
		sparqlURL:    DefaultSPARQLURL,
		resourceBase: DefaultResourceBase,
	}
}

// IDForCELEX returns the canonical leyesserver ID used in /l/{id}/title1 URLs.
func IDForCELEX(celex string) string {
	return "CELEX-" + strings.ToUpper(strings.TrimSpace(celex))
}

func inferEURango(celex string) string {
	c := strings.ToUpper(celex)
	switch {
	case strings.Contains(c, "R"):
		return "Reglamento (UE)"
	case strings.Contains(c, "L"):
		return "Directiva (UE)"
	case strings.Contains(c, "D"):
		return "Decisión (UE)"
	default:
		return "Norma UE"
	}
}

type sparqlResponse struct {
	Results struct {
		Bindings []struct {
			Celex struct {
				Value string `json:"value"`
			} `json:"celex"`
			Title struct {
				Value string `json:"value"`
			} `json:"title"`
			Date struct {
				Value string `json:"value"`
			} `json:"date"`
		} `json:"bindings"`
	} `json:"results"`
}

// Discover queries CELLAR SPARQL for recent EU Sector 3 Regulations and Directives
// strictly in Spanish (SPA).
func (s *Service) Discover(ctx context.Context, limit int) ([]ActMeta, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	query := fmt.Sprintf(`PREFIX cdm: <http://publications.europa.eu/ontology/cdm#>
SELECT DISTINCT ?celex ?title ?date WHERE {
  ?work cdm:resource_legal_id_celex ?celex .
  ?work cdm:work_date_document ?date .
  ?expr cdm:expression_belongs_to_work ?work .
  ?expr cdm:expression_uses_language <http://publications.europa.eu/resource/authority/language/SPA> .
  ?expr cdm:expression_title ?title .
  FILTER(REGEX(STR(?celex), "^3[0-9]{4}[RL][0-9]+$"))
  FILTER(LANG(?title) = "es" || LANG(?title) = "")
}
ORDER BY DESC(?date)
LIMIT %d`, limit)

	form := url.Values{}
	form.Set("query", query)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.sparqlURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/sparql-results+json")
	req.Header.Set("User-Agent", "leyesserver/2.1 (+https://github.com/Derechomasterwebs/leyessistema)")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("consulta SPARQL CELLAR: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("CELLAR SPARQL HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed sparqlResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("parse SPARQL JSON: %w", err)
	}

	seen := map[string]bool{}
	out := make([]ActMeta, 0, len(parsed.Results.Bindings))
	for _, b := range parsed.Results.Bindings {
		celex := strings.ToUpper(strings.TrimSpace(b.Celex.Value))
		if celex == "" || seen[celex] {
			continue
		}
		seen[celex] = true
		d := strings.TrimSpace(b.Date.Value)
		if len(d) > 10 {
			d = d[:10]
		}
		title := strings.Join(strings.Fields(b.Title.Value), " ")
		if title == "" {
			title = celex
		}
		out = append(out, ActMeta{
			CELEX: celex,
			Title: title,
			Date:  d,
			Rango: inferEURango(celex),
		})
	}
	return out, nil
}

// FetchHTML downloads the Spanish XHTML/HTML text of an EU act via CELLAR content
// negotiation. Refuses non-Spanish fallback responses.
func (s *Service) FetchHTML(ctx context.Context, celex string) (string, error) {
	endpoint := s.resourceBase + url.PathEscape(strings.ToUpper(strings.TrimSpace(celex)))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/xhtml+xml, text/html;q=0.9")
	req.Header.Set("Accept-Language", "spa, es;q=0.9")
	req.Header.Set("User-Agent", "leyesserver/2.1 (+https://github.com/Derechomasterwebs/leyessistema)")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("descarga CELLAR %s: %w", celex, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("CELLAR %s HTTP %d", celex, resp.StatusCode)
	}
	if cl := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Language"))); cl != "" {
		if !strings.Contains(cl, "es") && !strings.Contains(cl, "spa") {
			return "", fmt.Errorf("CELLAR %s solo disponible en idioma no español (%s)", celex, cl)
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return "", err
	}
	return string(body), nil
}

var (
	rxScriptStyle = regexp.MustCompile(`(?is)<(script|style|head)[^>]*>.*?</(script|style|head)>`)
	rxBlockTags   = regexp.MustCompile(`(?i)</?(p|div|li|tr|h[1-6]|br)[^>]*>`)
	rxAllTags     = regexp.MustCompile(`<[^>]+>`)
	rxArtHeading  = regexp.MustCompile(`(?i)^(art[íi]culo\s+(\d+(?:\s+[a-z]+)?))\b[.\s:-]*`)
)

// ParseActHTML extracts readable Markdown articles from an EUR-Lex XHTML/HTML document.
func ParseActHTML(meta ActMeta, rawHTML string) []ParsedArticle {
	clean := rxScriptStyle.ReplaceAllString(rawHTML, "\n")
	clean = rxBlockTags.ReplaceAllString(clean, "\n")
	clean = rxAllTags.ReplaceAllString(clean, " ")
	clean = html.UnescapeString(clean)

	var lines []string
	for _, ln := range strings.Split(clean, "\n") {
		s := strings.Join(strings.Fields(ln), " ")
		if s != "" {
			lines = append(lines, s)
		}
	}

	var articles []ParsedArticle
	var curTitle string
	var curSlug string
	var curBody strings.Builder

	flush := func() {
		body := strings.TrimSpace(curBody.String())
		if curTitle == "" || body == "" {
			curBody.Reset()
			return
		}
		articles = append(articles, ParsedArticle{
			Slug:     curSlug,
			Titulo:   curTitle,
			Markdown: body,
		})
		curBody.Reset()
	}

	seenSlugs := map[string]int{}
	for _, ln := range lines {
		if m := rxArtHeading.FindStringSubmatch(ln); len(m) > 2 && len(ln) <= 140 {
			flush()
			numSlug := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(m[2]), " ", "-"))
			slug := "art-" + numSlug
			if seenSlugs[slug] > 0 {
				seenSlugs[slug]++
				slug = fmt.Sprintf("%s-%d", slug, seenSlugs[slug])
			} else {
				seenSlugs[slug] = 1
			}
			curTitle = strings.TrimSpace(m[1])
			curSlug = slug
			rest := strings.TrimSpace(strings.TrimPrefix(ln, m[0]))
			if rest != "" {
				curBody.WriteString(rest + "\n\n")
			}
			continue
		}
		if curTitle != "" {
			curBody.WriteString(ln + "\n\n")
		}
	}
	flush()

	// Fallback: store full text cleanly as a single readable section if no article markers matched.
	if len(articles) == 0 && len(lines) > 0 {
		text := strings.Join(lines, "\n\n")
		if len(text) > 120000 {
			text = text[:120000]
		}
		articles = append(articles, ParsedArticle{
			Slug:     "art-texto",
			Titulo:   "Texto completo",
			Markdown: text,
		})
	}
	return articles
}

// Run discovers recent EU legislation from CELLAR SPARQL, fetches Spanish HTML,
// and stores new/updated acts in SQLite/FTS5 with ambito = "Europeo".
func (s *Service) Run(ctx context.Context, limit int) (string, error) {
	if limit <= 0 {
		limit = 20
	}
	runID, _ := s.db.StartSyncRun(ctx, "sync_eurlex")
	acts, err := s.Discover(ctx, limit)
	if err != nil {
		_ = s.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return "", err
	}

	okCount, skipCount, errCount := 0, 0, 0
	for _, act := range acts {
		if ctx.Err() != nil {
			break
		}
		idBoe := IDForCELEX(act.CELEX)
		var existingDate string
		_ = s.db.SQL().QueryRowContext(ctx,
			`SELECT fecha_actualizacion_boe FROM normas WHERE id_boe = ?`, idBoe,
		).Scan(&existingDate)
		if existingDate != "" && act.Date != "" && existingDate >= act.Date {
			skipCount++
			continue
		}

		rawHTML, err := s.FetchHTML(ctx, act.CELEX)
		if err != nil {
			errCount++
			continue
		}
		arts := ParseActHTML(act, rawHTML)
		if len(arts) == 0 {
			errCount++
			continue
		}
		if err := s.saveAct(ctx, idBoe, act, arts); err != nil {
			errCount++
			continue
		}
		okCount++
	}

	summary := fmt.Sprintf("encontradas=%d, nuevas=%d, sin_cambios=%d, errores=%d", len(acts), okCount, skipCount, errCount)
	_ = s.db.FinishSyncRun(ctx, runID, "ok", summary, "")
	return summary, nil
}

func (s *Service) saveAct(ctx context.Context, idBoe string, act ActMeta, arts []ParsedArticle) error {
	now := time.Now().UTC().Format(time.RFC3339)
	eli := "https://eur-lex.europa.eu/legal-content/ES/TXT/?uri=CELEX:" + act.CELEX
	return s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO normas(
			   id_boe, titulo, rango, ambito, relevancia, fecha_disposicion, fecha_publicacion,
			   fecha_vigencia, fecha_actualizacion_boe, url_eli, sin_articulado,
			   total_articulos, total_bloques, actualizado_local, historial_completo,
			   remisiones_pendientes, metadatos_auditados
			 ) VALUES(?,?,?,?,2,?,?,?,?,?,0,?,1,?,1,0,1)
			 ON CONFLICT(id_boe) DO UPDATE SET
			   titulo=excluded.titulo, rango=excluded.rango, ambito=excluded.ambito,
			   fecha_publicacion=excluded.fecha_publicacion, fecha_actualizacion_boe=excluded.fecha_actualizacion_boe,
			   url_eli=excluded.url_eli, total_articulos=excluded.total_articulos,
			   actualizado_local=excluded.actualizado_local`,
			idBoe, act.Title, act.Rango, "Europeo", act.Date, act.Date, act.Date,
			act.Date, eli, len(arts), now,
		); err != nil {
			return err
		}

		_, _ = tx.ExecContext(ctx, `DELETE FROM bloques WHERE id_boe = ?`, idBoe)
		_, _ = tx.ExecContext(ctx, `DELETE FROM articulos WHERE id_boe = ?`, idBoe)
		_, _ = tx.ExecContext(ctx, `DELETE FROM fts_articulos WHERE id_boe = ?`, idBoe)
		_, _ = tx.ExecContext(ctx, `DELETE FROM fts_normas WHERE id_boe = ?`, idBoe)

		_, _ = tx.ExecContext(ctx,
			`INSERT INTO fts_normas(id_boe, titulo, alias_texto, rango, ambito) VALUES(?, ?, ?, ?, ?)`,
			idBoe, act.Title, act.CELEX, act.Rango, "Europeo",
		)

		res, err := tx.ExecContext(ctx,
			`INSERT INTO bloques(id_boe, slug, orden, nombre, libro, rango_texto)
			 VALUES(?, 'title1', 1, 'Texto consolidado', '', '')`,
			idBoe,
		)
		if err != nil {
			return err
		}
		bloqueID, _ := res.LastInsertId()

		for i, a := range arts {
			compressed := db.CompressText(a.Markdown)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO articulos(id_boe, bloque_id, bloque_slug, slug, orden, titulo, markdown_vigente, html_vigente, hash_vigente)
				 VALUES(?, ?, 'title1', ?, ?, ?, ?, '', '')`,
				idBoe, bloqueID, a.Slug, i+1, a.Titulo, compressed,
			); err != nil {
				return err
			}
			_, _ = tx.ExecContext(ctx,
				`INSERT INTO fts_articulos(id_boe, bloque_slug, art_slug, titulo, texto_vigente)
				 VALUES(?, 'title1', ?, ?, ?)`,
				idBoe, a.Slug, a.Titulo, boe.PlainTextForSearch(a.Markdown),
			)
		}
		return nil
	})
}

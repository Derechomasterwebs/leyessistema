package search

import (
	"context"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"sort"
	"strings"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

// NormHit represents a matching norm card in global search results.
type NormHit struct {
	IDBOE                 string `json:"idBoe"`
	Titulo                string `json:"titulo"`
	Rango                 string `json:"rango"`
	Ambito                string `json:"ambito"`
	Relevancia            int    `json:"relevancia"`
	FechaPublicacion      string `json:"fechaPublicacion"`
	FechaActualizacionBOE string `json:"fechaActualizacionBoe"`
	EstatusDerogacion     string `json:"estatusDerogacion"`
	FechaDerogacion       string `json:"fechaDerogacion"`
	EstatusAnulacion      string `json:"estatusAnulacion"`
	FechaAnulacion        string `json:"fechaAnulacion"`
	FechaVigencia         string `json:"fechaVigencia"`
	VigenciaAgotada       string `json:"vigenciaAgotada"`
	TotalArticulos        int    `json:"totalArticulos"`
	Score                 float64 `json:"score"`
}

// ArticleHit represents a matching article snippet in global or in-law search.
type ArticleHit struct {
	IDBOE        string        `json:"idBoe"`
	NormaTitulo  string        `json:"normaTitulo"`
	Ambito       string        `json:"ambito"`
	BloqueSlug   string        `json:"bloqueSlug"`
	ArtSlug      string        `json:"artSlug"`
	ArtTitulo    string        `json:"artTitulo"`
	SnippetHTML  template.HTML `json:"snippetHtml"`
	NumArt       string        `json:"numArt"`
	Score        float64       `json:"score"`
}

// JurisHit represents a matching Supreme Court chronicle note.
type JurisHit struct {
	ID          string        `json:"id"`
	Anio        string        `json:"anio"`
	Sala        string        `json:"sala"`
	ECLI        string        `json:"ecli"`
	Titulo      string        `json:"titulo"`
	SnippetHTML template.HTML `json:"snippetHtml"`
}

// SentenciaHit represents a matching uploaded judicial ruling (Poder Judicial).
type SentenciaHit struct {
	ID          string        `json:"id"`
	ECLI        string        `json:"ecli"`
	ROJ         string        `json:"roj"`
	Organo      string        `json:"organo"`
	Fecha       string        `json:"fecha"`
	Titulo      string        `json:"titulo"`
	SnippetHTML template.HTML `json:"snippetHtml"`
}

// Correction records an automatic fuzzy spelling correction applied to a query.
type Correction struct {
	Original  string `json:"original"`
	Corrected string `json:"corrected"`
}

// GlobalResult bundles direct citation jump, norms, articles, Supreme Court notes and sentencias.
type GlobalResult struct {
	Query        string         `json:"query"`
	Terms        []string       `json:"terms"`
	MatchQuality string         `json:"matchQuality,omitempty"` // exact | synonym | relaxed | fuzzy
	Corrections  []Correction   `json:"corrections"`
	DirectHit    *ArticleHit    `json:"directHit,omitempty"`
	Normas       []NormHit      `json:"normas"`
	Articulos    []ArticleHit   `json:"articulos"`
	Juris        []JurisHit     `json:"jurisprudencia"`
	Sentencias   []SentenciaHit `json:"sentencias"`
}

// Service performs fast server-side SQLite FTS5 searches with accent
// insensitivity, ranking and snippet highlighting.
type Service struct {
	db *db.DB
}

func NewService(database *db.DB) *Service {
	return &Service{db: database}
}

var rxPrefixArt = regexp.MustCompile(`(?i)^(?:art(?:[íi]culo|\.?)\s*)`)
var rxQuotedPhrase = regexp.MustCompile(`"([^"]+)"`)
var rxCitationArtFirst = regexp.MustCompile(`(?i)^(?:art(?:[íi]culo|\.?)\s*)(\d+(?:\s*(?:bis|ter|quater|quinquies|sexies|septies|octies|nonies|decies))?)\s+(?:de\s+(?:la|el|las|los)\s+)?(.+)$`)
var rxCitationLawFirst = regexp.MustCompile(`(?i)^(.+?)\s+art(?:[íi]culo|\.?)\s*(\d+(?:\s*(?:bis|ter|quater|quinquies|sexies|septies|octies|nonies|decies))?)$`)
var rxCitationNumFirst = regexp.MustCompile(`(?i)^(\d+(?:\s*(?:bis|ter|quater))?)\s+(?:del?\s+|de\s+la\s+)?([a-záéíóúüñ]{2,}(?:\s+[a-záéíóúüñ]+){0,3})$`)

var spanishStopwords = map[string]bool{
	"de": true, "del": true, "la": true, "las": true, "el": true, "los": true,
	"en": true, "al": true, "por": true, "para": true, "con": true, "sin": true,
	"que": true, "un": true, "una": true, "unos": true, "unas": true, "se": true,
	"su": true, "sus": true, "es": true, "son": true, "o": true, "y": true,
	"lo": true, "le": true, "les": true, "sobre": true, "entre": true, "art": true,
	"articulo": true, "articulos": true,
	// Conversational noise from natural-language questions (fallback keeps them if query would be empty).
	"como": true, "cuando": true, "donde": true, "cual": true, "cuales": true,
	"cuanto": true, "cuantos": true, "cuanta": true, "cuantas": true, "quien": true,
	"puedo": true, "puede": true, "pueden": true, "debo": true, "debe": true, "deben": true,
	"hay": true, "tengo": true, "tiene": true, "tienen": true, "quiero": true, "necesito": true,
	"dice": true, "dicen": true, "segun": true, "caso": true, "hacer": true,
	"esta": true, "este": true, "estos": true, "estas": true, "eso": true, "esa": true,
	"tras": true, "ante": true, "bajo": true, "hacia": true, "hasta": true, "desde": true,
	"todo": true, "toda": true, "cada": true, "mas": true, "menos": true, "muy": true,
	"tambien": true, "pero": true, "porque": true,
}

// searchSynonyms maps everyday terms to statutory Spanish equivalents used in FTS5 OR groups.
var searchSynonyms = map[string][]string{
	"despido":      {"despido", "extincion", "indemnizacion"},
	"alquiler":     {"arrendamiento", "arrendador", "arrendatario"},
	"casero":       {"arrendador", "arrendamiento"},
	"inquilino":    {"arrendatario", "arrendamiento"},
	"fianza":       {"fianza", "garantia", "arrendamiento"},
	"hipoteca":     {"hipoteca", "hipotecaria", "garantia"},
	"herencia":     {"herencia", "sucesion", "testamento", "legitima"},
	"divorcio":     {"divorcio", "separacion", "nulidad"},
	"custodia":     {"guarda", "custodia", "potestad"},
	"multa":        {"multa", "sancion", "pecuniaria"},
	"estafa":       {"estafa", "defraudacion", "engano"},
	"robo":         {"robo", "hurto"},
	"lesiones":     {"lesiones", "integridad"},
	"impago":       {"impago", "incumplimiento", "mora"},
	"reclamar":     {"reclamacion", "accion", "demanda"},
	"plazo":        {"plazo", "termino", "prescripcion", "caducidad"},
	"caduca":       {"caducidad", "prescripcion", "plazo"},
	"prescribe":    {"prescripcion", "plazo"},
	"autonomo":     {"autonomo", "reta"},
	"vacaciones":   {"vacaciones", "permiso", "descanso"},
	"clausula":     {"clausula", "abusiva", "condiciones"},
	"consumidor":   {"consumidor", "usuario"},
	"proteccion":   {"proteccion", "datos", "privacidad"},
	"silencio":     {"silencio", "administrativo", "estimatorio", "desestimatorio"},
	"recurso":      {"recurso", "alzada", "reposicion", "casacion", "apelacion"},
	"indemnizacion": {"indemnizacion", "resarcimiento", "perjuicios", "danos"},
}

// Global searches direct citations ("art 1902 cc"), norms (alias/ID/title/FTS5),
// articles (FTS5 + bm25 + quoted phrases + OR-group synonym expansion + RRF fusion)
// and Supreme Court notes (FTS5).
func (s *Service) Global(ctx context.Context, rawQ, ambitoFilter, caseDate string, limit int) (GlobalResult, error) {
	q := strings.TrimSpace(rawQ)
	res := GlobalResult{Query: q}
	if q == "" {
		return res, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 40
	}

	phrases, remainder := extractQuotedPhrases(q)
	rawWords := tokenizeQuery(remainder)
	res.Terms = append(append([]string{}, rawWords...), phrases...)

	// 0. Instant citation jump (e.g. "art 1902 cc", "artículo 14 ce", "rgpd art 6")
	if hit := s.resolveDirectCitation(ctx, q, ambitoFilter, caseDate); hit != nil {
		res.DirectHit = hit
	}

	// 1. Match norms (alias exact/prefix, ID BOE, title LIKE)
	normQuery := strings.TrimSpace(remainder)
	if normQuery == "" {
		normQuery = q
	}
	res.Normas = s.searchNorms(ctx, normQuery, rawWords, ambitoFilter, caseDate, 12)

	// 2. Match articles via FTS5 (strict AND + exact quoted phrases)
	ftsExpr := buildFTSQueryWithPhrases(rawWords, phrases)
	if ftsExpr != "" {
		strictHits := s.searchArticlesFTS(ctx, ftsExpr, rawWords, ambitoFilter, caseDate, limit)
		res.Articulos = strictHits
		if len(strictHits) > 0 {
			res.MatchQuality = "exact"
		}

		// 2b. Synonym OR-group expansion fused via RRF when strict results are sparse.
		if len(res.Articulos) < 6 && len(rawWords) > 0 {
			if synExpr := buildFTSSynonymQuery(rawWords, phrases); synExpr != "" && synExpr != ftsExpr {
				synHits := s.searchArticlesFTS(ctx, synExpr, rawWords, ambitoFilter, caseDate, limit)
				if len(synHits) > 0 {
					res.Articulos = fuseArticlesRRF(strictHits, synHits, limit)
					if len(strictHits) == 0 {
						res.MatchQuality = "synonym"
					}
				}
			}
		}

		// 2c. Relaxed OR fallback for multi-word natural-language queries with zero hits.
		if len(res.Articulos) == 0 && len(phrases) == 0 && len(rawWords) >= 2 {
			if orExpr := buildFTSRelaxedORQuery(rawWords); orExpr != "" {
				orHits := s.searchArticlesFTS(ctx, orExpr, rawWords, ambitoFilter, caseDate, limit)
				if len(orHits) > 0 {
					res.Articulos = orHits
					res.MatchQuality = "relaxed"
				}
			}
		}

		// 2d. Fuzzy typo fallback if still no article results and no quoted phrase constraint.
		if len(res.Articulos) == 0 && len(phrases) == 0 && len(rawWords) > 0 {
			correctedWords, corrs := s.fuzzyCorrectTerms(ctx, rawWords)
			if len(corrs) > 0 {
				res.Corrections = corrs
				res.Terms = correctedWords
				if corrExpr := buildFTSQuery(correctedWords); corrExpr != "" {
					fuzzHits := s.searchArticlesFTS(ctx, corrExpr, correctedWords, ambitoFilter, caseDate, limit)
					if len(fuzzHits) > 0 {
						res.Articulos = fuzzHits
						res.MatchQuality = "fuzzy"
					}
				}
			}
		}

		// 3. Match Supreme Court jurisprudence notes & uploaded sentencias
		res.Juris = s.searchJurisFTS(ctx, ftsExpr, caseDate, 10)
		res.Sentencias = s.searchSentenciasFTS(ctx, ftsExpr, caseDate, 12)
	}
	return res, nil
}

// InLaw searches articles within a single norm by article number, title or FTS5.
func (s *Service) InLaw(ctx context.Context, idBoe, rawQ, caseDate string, limit int) ([]ArticleHit, error) {
	q := strings.TrimSpace(rawQ)
	if q == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 60 {
		limit = 25
	}

	qLow := strings.ToLower(q)
	sinPref := strings.TrimSpace(rxPrefixArt.ReplaceAllString(qLow, ""))
	slugExact := "art-" + strings.ReplaceAll(sinPref, " ", "-")

	seen := map[string]bool{}
	var out []ArticleHit

	// 1. Exact/prefix article number or title match
	tRows, err := s.db.SQL().QueryContext(ctx,
		`SELECT bloque_slug, slug, titulo FROM articulos
		 WHERE id_boe=? AND (LOWER(slug)=? OR LOWER(slug) LIKE ? OR LOWER(titulo) LIKE ?)
		 ORDER BY CASE WHEN LOWER(slug)=? THEN 0 WHEN LOWER(slug) LIKE ? THEN 1 ELSE 2 END, orden ASC
		 LIMIT ?`,
		idBoe, slugExact, slugExact+"%", "%"+qLow+"%", slugExact, slugExact+"%", limit,
	)
	if err == nil {
		for tRows.Next() {
			var bSlug, aSlug, aTit string
			if tRows.Scan(&bSlug, &aSlug, &aTit) == nil {
				seen[aSlug] = true
				out = append(out, ArticleHit{
					IDBOE:      idBoe,
					BloqueSlug: bSlug,
					ArtSlug:    aSlug,
					ArtTitulo:  aTit,
					NumArt:     strings.TrimPrefix(aSlug, "art-"),
				})
			}
		}
		_ = tRows.Close()
	}

	if len(out) >= limit {
		return out[:limit], nil
	}

	// 2. Full-text search inside this law via FTS5
	words := tokenizeQuery(q)
	if ftsExpr := buildFTSQuery(words); ftsExpr != "" {
		aRows, err := s.db.SQL().QueryContext(ctx,
			`SELECT f.bloque_slug, f.art_slug, f.titulo,
			        snippet(fts_articulos, 4, '<mark>', '</mark>', '…', 28)
			 FROM fts_articulos f
			 WHERE f.fts_articulos MATCH ? AND f.id_boe = ?
			 ORDER BY bm25(fts_articulos, 0, 0, 0, 2.0, 1.0)
			 LIMIT ?`,
			ftsExpr, idBoe, limit,
		)
		if err == nil {
			for aRows.Next() {
				var bSlug, aSlug, aTit, snip string
				if aRows.Scan(&bSlug, &aSlug, &aTit, &snip) == nil && !seen[aSlug] {
					seen[aSlug] = true
					out = append(out, ArticleHit{
						IDBOE:       idBoe,
						BloqueSlug:  bSlug,
						ArtSlug:     aSlug,
						ArtTitulo:   aTit,
						SnippetHTML: template.HTML(sanitizeSnippet(snip)),
						NumArt:      strings.TrimPrefix(aSlug, "art-"),
					})
					if len(out) >= limit {
						break
					}
				}
			}
			_ = aRows.Close()
		}
	}
	return out, nil
}

func (s *Service) searchNorms(ctx context.Context, rawQ string, words []string, ambitoFilter, caseDate string, limit int) []NormHit {
	qLow := strings.ToLower(rawQ)
	qNorm := boe.NormalizeToken(rawQ)

	// Load candidate norms via alias, ID or title match
	sqlQ := `SELECT DISTINCT n.id_boe, n.titulo, n.rango, n.ambito, n.relevancia,
	                n.fecha_publicacion, n.fecha_actualizacion_boe,
	                n.estatus_derogacion, n.fecha_derogacion,
	                n.estatus_anulacion, n.fecha_anulacion,
	                n.fecha_vigencia, n.vigencia_agotada, n.total_articulos
	         FROM normas n
	         LEFT JOIN norma_alias a ON a.id_boe = n.id_boe
	         WHERE (LOWER(n.id_boe) LIKE ? OR LOWER(n.titulo) LIKE ? OR LOWER(a.alias) LIKE ?)`
	args := []any{"%" + qLow + "%", "%" + qLow + "%", qLow + "%"}
	if fts := buildFTSQuery(words); fts != "" {
		sqlQ += ` OR n.id_boe IN (SELECT id_boe FROM fts_normas WHERE fts_normas MATCH ? LIMIT 40)`
		args = append(args, fts)
	}
	sqlQ += ` LIMIT 100`

	rows, err := s.db.SQL().QueryContext(ctx, sqlQ, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var scored []NormHit
	for rows.Next() {
		var h NormHit
		if err := rows.Scan(&h.IDBOE, &h.Titulo, &h.Rango, &h.Ambito, &h.Relevancia,
			&h.FechaPublicacion, &h.FechaActualizacionBOE,
			&h.EstatusDerogacion, &h.FechaDerogacion,
			&h.EstatusAnulacion, &h.FechaAnulacion,
			&h.FechaVigencia, &h.VigenciaAgotada, &h.TotalArticulos); err != nil {
			continue
		}
		if !MatchAmbitoNorm(h.Ambito, h.Titulo, ambitoFilter) {
			continue
		}
		if caseDate != "" {
			if fp := boe.FormatDateISO(h.FechaPublicacion); fp != "" && caseDate < fp {
				continue
			}
		}

		// Load aliases for exact/prefix scoring
		var score float64
		aRows, _ := s.db.SQL().QueryContext(ctx, `SELECT alias FROM norma_alias WHERE id_boe=?`, h.IDBOE)
		if aRows != nil {
			for aRows.Next() {
				var al string
				if aRows.Scan(&al) == nil {
					if al == qLow || boe.NormalizeToken(al) == qNorm {
						score += 120
					} else if len(qNorm) >= 2 && (strings.HasPrefix(al, qLow) || strings.HasPrefix(boe.NormalizeToken(al), qNorm)) {
						score += 55
					}
				}
			}
			_ = aRows.Close()
		}

		idLow := strings.ToLower(h.IDBOE)
		titLow := strings.ToLower(h.Titulo)
		if idLow == qLow {
			score += 100
		} else if len(qLow) >= 3 && strings.Contains(idLow, qLow) {
			score += 60
		}
		if len(qLow) >= 3 && strings.Contains(titLow, qLow) {
			score += 30
		} else if len(words) > 0 {
			score += 18
		}
		if score == 0 {
			continue
		}
		score += float64(h.Relevancia) * 12
		if strings.Contains(strings.ToLower(h.Ambito), "estatal") {
			score += 6
		}
		if caseDate == "" && (h.EstatusDerogacion == "S" || h.VigenciaAgotada == "S") {
			score -= 18
		}
		h.Score = score
		scored = append(scored, h)
	}

	sort.Slice(scored, func(i, j int) bool {
		if scored[i].Score != scored[j].Score {
			return scored[i].Score > scored[j].Score
		}
		return scored[i].FechaActualizacionBOE > scored[j].FechaActualizacionBOE
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	return scored
}

func (s *Service) searchArticlesFTS(ctx context.Context, ftsExpr string, queryWords []string, ambitoFilter, caseDate string, limit int) []ArticleHit {
	sqlLimit := limit * 3
	if sqlLimit < 40 {
		sqlLimit = 40
	}
	if ambitoFilter != "" && ambitoFilter != "all" {
		sqlLimit = limit * 8
		if sqlLimit < 160 {
			sqlLimit = 160
		}
	}
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT f.id_boe, n.titulo, n.ambito, n.relevancia, n.fecha_publicacion,
		        COALESCE(n.estatus_derogacion, ''), COALESCE(n.vigencia_agotada, ''),
		        f.bloque_slug, f.art_slug, f.titulo,
		        snippet(fts_articulos, 4, '<mark>', '</mark>', '…', 30) AS snip,
		        bm25(fts_articulos, 0, 0, 0, 2.5, 1.0) AS rank
		 FROM fts_articulos f
		 JOIN normas n ON n.id_boe = f.id_boe
		 WHERE f.fts_articulos MATCH ?
		 ORDER BY rank ASC
		 LIMIT ?`,
		ftsExpr, sqlLimit,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []ArticleHit
	for rows.Next() {
		var h ArticleHit
		var rel int
		var fPub, estDer, vigAgot, snip string
		var rank float64
		if err := rows.Scan(&h.IDBOE, &h.NormaTitulo, &h.Ambito, &rel, &fPub,
			&estDer, &vigAgot, &h.BloqueSlug, &h.ArtSlug, &h.ArtTitulo, &snip, &rank); err != nil {
			continue
		}
		if !MatchAmbitoNorm(h.Ambito, h.NormaTitulo, ambitoFilter) {
			continue
		}
		if caseDate != "" {
			if fp := boe.FormatDateISO(fPub); fp != "" && caseDate < fp {
				continue
			}
		}
		h.SnippetHTML = template.HTML(sanitizeSnippet(snip))
		h.NumArt = strings.TrimPrefix(h.ArtSlug, "art-")
		// Combine negative bm25 (lower is better) with relevance boost
		score := -rank + float64(rel-2)*0.35
		if strings.Contains(strings.ToLower(h.Ambito), "estatal") {
			score += 0.5
		}
		// Prefer currently active norms when Time Machine is off.
		if caseDate == "" && (estDer == "S" || vigAgot == "S") {
			score -= 2.2
		}
		// Boost when query words appear directly in the article title.
		if len(queryWords) > 0 && h.ArtTitulo != "" {
			titNorm := normPlain(h.ArtTitulo)
			for _, w := range queryWords {
				if len(w) >= 3 && strings.Contains(titNorm, w) {
					score += 0.85
				}
			}
		}
		h.Score = score
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })

	// Apply gentle per-norm diversity decay so a single law doesn't crowd out the top hits.
	if len(out) > limit {
		perNorm := map[string]int{}
		for i := range out {
			cnt := perNorm[out[i].IDBOE]
			perNorm[out[i].IDBOE] = cnt + 1
			if cnt >= 2 {
				out[i].Score -= float64(cnt-1) * 0.45
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
		out = out[:limit]
	}
	return out
}

func (s *Service) searchJurisFTS(ctx context.Context, ftsExpr, caseDate string, limit int) []JurisHit {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT j.id, j.anio, j.sala, j.ecli, j.titulo, j.anio_num,
		        snippet(fts_jurisprudencia, 3, '<mark>', '</mark>', '…', 24)
		 FROM fts_jurisprudencia f
		 JOIN jurisprudencia_notas j ON j.id = f.nota_id
		 WHERE f.fts_jurisprudencia MATCH ?
		 ORDER BY bm25(fts_jurisprudencia, 0, 1.5, 2.0, 1.0)
		 LIMIT ?`,
		ftsExpr, limit*2,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var cutoffYear int
	if len(caseDate) >= 4 {
		fmt.Sscanf(caseDate[:4], "%d", &cutoffYear)
	}
	var out []JurisHit
	for rows.Next() {
		var h JurisHit
		var anioNum int
		var snip string
		if rows.Scan(&h.ID, &h.Anio, &h.Sala, &h.ECLI, &h.Titulo, &anioNum, &snip) != nil {
			continue
		}
		if cutoffYear > 0 && anioNum > 0 && anioNum > cutoffYear {
			continue
		}
		h.SnippetHTML = template.HTML(sanitizeSnippet(snip))
		out = append(out, h)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (s *Service) searchSentenciasFTS(ctx context.Context, ftsExpr, caseDate string, limit int) []SentenciaHit {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT s.id, s.ecli, s.roj, s.organo, s.fecha, s.titulo, s.anio_num,
		        snippet(fts_sentencias, 4, '<mark>', '</mark>', '…', 28)
		 FROM fts_sentencias f
		 JOIN sentencias s ON s.id = f.sentencia_id
		 WHERE f.fts_sentencias MATCH ?
		 ORDER BY bm25(fts_sentencias, 0, 1.8, 1.6, 2.0, 1.0)
		 LIMIT ?`,
		ftsExpr, limit*2,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var cutoffYear int
	if len(caseDate) >= 4 {
		fmt.Sscanf(caseDate[:4], "%d", &cutoffYear)
	}
	var out []SentenciaHit
	for rows.Next() {
		var h SentenciaHit
		var anioNum int
		var snip string
		if rows.Scan(&h.ID, &h.ECLI, &h.ROJ, &h.Organo, &h.Fecha, &h.Titulo, &anioNum, &snip) != nil {
			continue
		}
		if cutoffYear > 0 && anioNum > 0 && anioNum > cutoffYear {
			continue
		}
		if caseDate != "" && h.Fecha != "" && h.Fecha > caseDate {
			continue
		}
		h.SnippetHTML = template.HTML(sanitizeSnippet(snip))
		out = append(out, h)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (s *Service) fuzzyCorrectTerms(ctx context.Context, words []string) ([]string, []Correction) {
	corrected := make([]string, len(words))
	var corrs []Correction
	for i, w := range words {
		corrected[i] = w
		if len(w) < 4 {
			continue
		}
		prefix := w[:2]
		maxDist := 1
		if len(w) >= 8 {
			maxDist = 2
		}
		// Query FTS5 vocab or fallback safely (use \xff to include trailing z/accented tokens)
		rows, err := s.db.SQL().QueryContext(ctx,
			`SELECT term, doc FROM fts_articulos_vocab WHERE term >= ? AND term < ? ORDER BY doc DESC LIMIT 400`,
			prefix, prefix+"\xff",
		)
		if err != nil {
			continue
		}
		bestTok := ""
		bestDist := maxDist + 1
		bestDoc := -1
		for rows.Next() {
			var tok string
			var doc int
			if rows.Scan(&tok, &doc) != nil {
				continue
			}
			d := levenshtein(w, tok)
			if d > 0 && d <= maxDist && (d < bestDist || (d == bestDist && doc > bestDoc)) {
				bestDist = d
				bestTok = tok
				bestDoc = doc
			}
		}
		_ = rows.Close()
		if bestTok != "" {
			corrected[i] = bestTok
			corrs = append(corrs, Correction{Original: w, Corrected: bestTok})
		}
	}
	return corrected, corrs
}

func (s *Service) resolveDirectCitation(ctx context.Context, rawQ, ambitoFilter, caseDate string) *ArticleHit {
	q := strings.TrimSpace(rawQ)
	var numRaw, lawRef string
	switch {
	case rxCitationArtFirst.MatchString(q):
		m := rxCitationArtFirst.FindStringSubmatch(q)
		numRaw, lawRef = m[1], m[2]
	case rxCitationLawFirst.MatchString(q):
		m := rxCitationLawFirst.FindStringSubmatch(q)
		lawRef, numRaw = m[1], m[2]
	case rxCitationNumFirst.MatchString(q):
		m := rxCitationNumFirst.FindStringSubmatch(q)
		numRaw, lawRef = m[1], m[2]
	default:
		return nil
	}
	numClean := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(numRaw))), "-")
	lawRef = strings.TrimSpace(lawRef)
	if numClean == "" || len(lawRef) < 2 {
		return nil
	}
	lawWords := tokenizeQuery(lawRef)
	norms := s.searchNorms(ctx, lawRef, lawWords, ambitoFilter, caseDate, 3)
	if len(norms) == 0 {
		return nil
	}
	artSlug := "art-" + numClean
	for _, n := range norms {
		var bSlug, slug, tit, md string
		err := s.db.SQL().QueryRowContext(ctx,
			`SELECT bloque_slug, slug, titulo, markdown_vigente
			 FROM articulos
			 WHERE id_boe = ? AND (LOWER(slug) = ? OR LOWER(slug) LIKE ?)
			 ORDER BY CASE WHEN LOWER(slug) = ? THEN 0 ELSE 1 END, orden ASC
			 LIMIT 1`,
			n.IDBOE, artSlug, artSlug+"-%", artSlug,
		).Scan(&bSlug, &slug, &tit, &md)
		if err != nil {
			continue
		}
		snip := strings.TrimSpace(md)
		snip = strings.ReplaceAll(snip, "\n", " ")
		runes := []rune(snip)
		if len(runes) > 240 {
			snip = string(runes[:240]) + "…"
		}
		return &ArticleHit{
			IDBOE:       n.IDBOE,
			NormaTitulo: n.Titulo,
			Ambito:      n.Ambito,
			BloqueSlug:  bSlug,
			ArtSlug:     slug,
			ArtTitulo:   tit,
			SnippetHTML: template.HTML(html.EscapeString(snip)),
			NumArt:      strings.TrimPrefix(slug, "art-"),
			Score:       999,
		}
	}
	return nil
}

func extractQuotedPhrases(q string) ([]string, string) {
	var phrases []string
	matches := rxQuotedPhrase.FindAllStringSubmatch(q, -1)
	for _, m := range matches {
		p := strings.TrimSpace(m[1])
		// Normalize words inside the phrase safely for FTS5
		var clean []string
		for _, tok := range strings.Fields(p) {
			n := boe.NormalizeToken(tok)
			if n != "" {
				clean = append(clean, n)
			}
		}
		if len(clean) > 0 {
			phrases = append(phrases, strings.Join(clean, " "))
		}
	}
	rem := rxQuotedPhrase.ReplaceAllString(q, " ")
	return phrases, rem
}

func tokenizeQuery(q string) []string {
	parts := strings.Fields(q)
	var filtered []string
	var fallback []string
	seen := map[string]bool{}
	for _, p := range parts {
		tok := boe.NormalizeToken(p)
		if len(tok) < 2 || seen[tok] {
			continue
		}
		seen[tok] = true
		if len(fallback) < 8 {
			fallback = append(fallback, tok)
		}
		if !spanishStopwords[tok] && len(filtered) < 8 {
			filtered = append(filtered, tok)
		}
	}
	if len(filtered) > 0 {
		return filtered
	}
	return fallback
}

func buildFTSQuery(words []string) string {
	return buildFTSQueryWithPhrases(words, nil)
}

func buildFTSQueryWithPhrases(words, phrases []string) string {
	var parts []string
	for _, p := range phrases {
		parts = append(parts, `"`+strings.ReplaceAll(p, `"`, "")+`"`)
	}
	for _, w := range words {
		if len(w) >= 3 {
			parts = append(parts, w+"*")
		} else if len(w) >= 2 {
			parts = append(parts, w)
		}
	}
	return strings.Join(parts, " AND ")
}

// buildFTSSynonymQuery builds an FTS5 expression where each word with known legal synonyms
// expands into an OR group instead of AND-ing all synonyms together.
func buildFTSSynonymQuery(words, phrases []string) string {
	var parts []string
	for _, p := range phrases {
		parts = append(parts, `"`+strings.ReplaceAll(p, `"`, "")+`"`)
	}
	expanded := false
	for _, w := range words {
		if syns, ok := searchSynonyms[w]; ok && len(syns) > 1 {
			var grp []string
			seen := map[string]bool{}
			for _, s := range syns {
				if !seen[s] && len(s) >= 2 {
					seen[s] = true
					if len(s) >= 3 {
						grp = append(grp, s+"*")
					} else {
						grp = append(grp, s)
					}
				}
			}
			if len(grp) > 1 {
				expanded = true
				parts = append(parts, "("+strings.Join(grp, " OR ")+")")
				continue
			}
		}
		if len(w) >= 3 {
			parts = append(parts, w+"*")
		} else if len(w) >= 2 {
			parts = append(parts, w)
		}
	}
	if !expanded {
		return ""
	}
	return strings.Join(parts, " AND ")
}

// buildFTSRelaxedORQuery joins query terms with OR as a fallback when strict AND returns zero results.
func buildFTSRelaxedORQuery(words []string) string {
	var parts []string
	for _, w := range words {
		if len(w) >= 3 {
			parts = append(parts, w+"*")
		} else if len(w) >= 2 {
			parts = append(parts, w)
		}
	}
	if len(parts) < 2 {
		return ""
	}
	return strings.Join(parts, " OR ")
}

// fuseArticlesRRF merges ranked article lists using Reciprocal Rank Fusion (1 / (60 + rank)),
// giving slightly more weight to the primary strict list.
func fuseArticlesRRF(primary, secondary []ArticleHit, limit int) []ArticleHit {
	const k = 60.0
	type entry struct {
		hit   ArticleHit
		score float64
	}
	byKey := make(map[string]*entry, len(primary)+len(secondary))
	addList := func(list []ArticleHit, weight float64) {
		for idx, h := range list {
			key := h.IDBOE + "|" + h.ArtSlug
			contrib := weight / (k + float64(idx+1))
			if e, ok := byKey[key]; ok {
				e.score += contrib
			} else {
				byKey[key] = &entry{hit: h, score: contrib}
			}
		}
	}
	addList(primary, 1.25)
	addList(secondary, 1.0)

	out := make([]ArticleHit, 0, len(byKey))
	for _, e := range byKey {
		h := e.hit
		h.Score = e.score
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func normPlain(s string) string {
	r := strings.NewReplacer(
		"á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n",
		"à", "a", "è", "e", "ì", "i", "ò", "o", "ù", "u",
	)
	return r.Replace(strings.ToLower(strings.TrimSpace(s)))
}

var ccaaKeywords = map[string][]string{
	"andalucia":          {"andalucia", "junta de andalucia"},
	"aragon":             {"aragon"},
	"asturias":           {"asturias", "principado de asturias"},
	"balears":            {"balears", "baleares"},
	"canarias":           {"canarias"},
	"cantabria":          {"cantabria"},
	"castilla-la mancha": {"castilla-la mancha", "castilla la mancha"},
	"castilla y leon":    {"castilla y leon"},
	"cataluna":           {"cataluna", "catalunya", "generalitat de catalunya"},
	"valenciana":         {"valenciana", "valencia", "comunitat valenciana", "generalidad valenciana"},
	"extremadura":        {"extremadura"},
	"galicia":            {"galicia"},
	"la rioja":           {"la rioja", "rioja"},
	"madrid":             {"madrid"},
	"murcia":             {"murcia"},
	"navarra":            {"navarra", "foral de navarra"},
	"pais vasco":         {"pais vasco", "euskadi"},
	"ceuta":              {"ceuta"},
	"melilla":            {"melilla"},
}

// MatchAmbito reports whether a norm's ambito matches the requested filter,
// supporting "autonomico:<ccaa>" to include Estatal + that CCAA.
func MatchAmbito(ambito, filter string) bool {
	return MatchAmbitoNorm(ambito, "", filter)
}

// MatchAmbitoNorm checks both ambito and (for generic BOE "Autonómico" norms)
// the norm title against the selected CCAA keywords.
func MatchAmbitoNorm(ambito, titulo, filter string) bool {
	if filter == "" || filter == "all" {
		return true
	}
	a := normPlain(ambito)
	f := normPlain(filter)
	if strings.HasPrefix(f, "autonomico:") {
		ccaa := strings.TrimSpace(strings.TrimPrefix(f, "autonomico:"))
		if ccaa == "" {
			return strings.Contains(a, "auton")
		}
		if strings.Contains(a, "estatal") || strings.Contains(a, "europ") || strings.Contains(a, ccaa) {
			return true
		}
		// Real BOE records often store just "Autonómico" in ambito, with the CCAA in titulo.
		if strings.Contains(a, "auton") && titulo != "" {
			t := normPlain(titulo)
			if kws, ok := ccaaKeywords[ccaa]; ok {
				for _, kw := range kws {
					if strings.Contains(t, kw) {
						return true
					}
				}
			} else if strings.Contains(t, ccaa) {
				return true
			}
		}
		return false
	}
	switch f {
	case "estatal":
		return strings.Contains(a, "estatal")
	case "autonomico":
		return strings.Contains(a, "auton")
	case "europeo":
		return strings.Contains(a, "europ")
	default:
		return true
	}
}

func matchAmbito(ambito, filter string) bool {
	return MatchAmbitoNorm(ambito, "", filter)
}

func sanitizeSnippet(snip string) string {
	esc := html.EscapeString(snip)
	esc = strings.ReplaceAll(esc, "&lt;mark&gt;", "<mark>")
	esc = strings.ReplaceAll(esc, "&lt;/mark&gt;", "</mark>")
	return esc
}

func levenshtein(a, b string) int {
	if len(a)-len(b) > 2 || len(b)-len(a) > 2 {
		return 99
	}
	dp := make([]int, len(a)+1)
	for i := range dp {
		dp[i] = i
	}
	for j := 1; j <= len(b); j++ {
		prev := dp[0]
		dp[0] = j
		for i := 1; i <= len(a); i++ {
			temp := dp[i]
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			m := prev + cost
			if dp[i]+1 < m {
				m = dp[i] + 1
			}
			if dp[i-1]+1 < m {
				m = dp[i-1] + 1
			}
			dp[i] = m
			prev = temp
		}
	}
	return dp[len(a)]
}

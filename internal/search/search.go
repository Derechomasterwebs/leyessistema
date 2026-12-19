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

// GlobalResult bundles norms, articles, Supreme Court notes and sentencias.
type GlobalResult struct {
	Query       string         `json:"query"`
	Terms       []string       `json:"terms"`
	Corrections []Correction   `json:"corrections"`
	Normas      []NormHit      `json:"normas"`
	Articulos   []ArticleHit   `json:"articulos"`
	Juris       []JurisHit     `json:"jurisprudencia"`
	Sentencias  []SentenciaHit `json:"sentencias"`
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

// Global searches norms (alias/ID/title/FTS5), articles (FTS5 + bm25) and
// Supreme Court notes (FTS5).
func (s *Service) Global(ctx context.Context, rawQ, ambitoFilter, caseDate string, limit int) (GlobalResult, error) {
	q := strings.TrimSpace(rawQ)
	res := GlobalResult{Query: q}
	if q == "" {
		return res, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 40
	}

	rawWords := tokenizeQuery(q)
	res.Terms = rawWords

	// 1. Match norms (alias exact/prefix, ID BOE, title LIKE)
	res.Normas = s.searchNorms(ctx, q, rawWords, ambitoFilter, caseDate, 12)

	// 2. Match articles via FTS5 (prefix match)
	ftsExpr := buildFTSQuery(rawWords)
	if ftsExpr != "" {
		res.Articulos = s.searchArticlesFTS(ctx, ftsExpr, ambitoFilter, caseDate, limit)
		// Fuzzy fallback if no article results
		if len(res.Articulos) == 0 && len(rawWords) > 0 {
			correctedWords, corrs := s.fuzzyCorrectTerms(ctx, rawWords)
			if len(corrs) > 0 {
				res.Corrections = corrs
				res.Terms = correctedWords
				if corrExpr := buildFTSQuery(correctedWords); corrExpr != "" {
					res.Articulos = s.searchArticlesFTS(ctx, corrExpr, ambitoFilter, caseDate, limit)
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
		if !matchAmbito(h.Ambito, ambitoFilter) {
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

func (s *Service) searchArticlesFTS(ctx context.Context, ftsExpr, ambitoFilter, caseDate string, limit int) []ArticleHit {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT f.id_boe, n.titulo, n.ambito, n.relevancia, n.fecha_publicacion,
		        f.bloque_slug, f.art_slug, f.titulo,
		        snippet(fts_articulos, 4, '<mark>', '</mark>', '…', 30) AS snip,
		        bm25(fts_articulos, 0, 0, 0, 2.0, 1.0) AS rank
		 FROM fts_articulos f
		 JOIN normas n ON n.id_boe = f.id_boe
		 WHERE f.fts_articulos MATCH ?
		 ORDER BY rank ASC
		 LIMIT ?`,
		ftsExpr, limit*2,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []ArticleHit
	for rows.Next() {
		var h ArticleHit
		var rel int
		var fPub, snip string
		var rank float64
		if err := rows.Scan(&h.IDBOE, &h.NormaTitulo, &h.Ambito, &rel, &fPub,
			&h.BloqueSlug, &h.ArtSlug, &h.ArtTitulo, &snip, &rank); err != nil {
			continue
		}
		if !matchAmbito(h.Ambito, ambitoFilter) {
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
		h.Score = -rank + float64(rel-2)*0.35
		if strings.Contains(strings.ToLower(h.Ambito), "estatal") {
			h.Score += 0.5
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > limit {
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
		// Query FTS5 vocab or fallback safely
		rows, err := s.db.SQL().QueryContext(ctx,
			`SELECT term, doc FROM fts_articulos_vocab WHERE term >= ? AND term < ? ORDER BY doc DESC LIMIT 400`,
			prefix, prefix+"z",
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

func tokenizeQuery(q string) []string {
	parts := strings.Fields(q)
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		tok := boe.NormalizeToken(p)
		if len(tok) >= 2 && !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func buildFTSQuery(words []string) string {
	var parts []string
	for _, w := range words {
		if len(w) >= 3 {
			parts = append(parts, w+"*")
		} else if len(w) >= 2 {
			parts = append(parts, w)
		}
	}
	return strings.Join(parts, " AND ")
}

func normPlain(s string) string {
	r := strings.NewReplacer(
		"á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n",
		"à", "a", "è", "e", "ì", "i", "ò", "o", "ù", "u",
	)
	return r.Replace(strings.ToLower(strings.TrimSpace(s)))
}

// MatchAmbito reports whether a norm's ambito matches the requested filter,
// supporting "autonomico:<ccaa>" to include Estatal + Europeo + that CCAA.
func MatchAmbito(ambito, filter string) bool {
	return matchAmbito(ambito, filter)
}

func matchAmbito(ambito, filter string) bool {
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
		// What applies in a CCAA: statewide (Estatal) + EU (Europeo) + that CCAA's own norms.
		return strings.Contains(a, "estatal") || strings.Contains(a, "europ") || strings.Contains(a, ccaa)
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

package cronicas

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/config"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

var (
	aliasJuris = map[string]string{
		"ce":                           "BOE-A-1978-31229",
		"constitucion":                 "BOE-A-1978-31229",
		"constitucion espanola":        "BOE-A-1978-31229",
		"cc":                           "BOE-A-1889-4763",
		"codigo civil":                 "BOE-A-1889-4763",
		"cp":                           "BOE-A-1995-25444",
		"codigo penal":                 "BOE-A-1995-25444",
		"ccom":                         "BOE-A-1885-6627",
		"codigo de comercio":           "BOE-A-1885-6627",
		"lec":                          "BOE-A-2000-323",
		"ley de enjuiciamiento civil":  "BOE-A-2000-323",
		"lecrim":                       "BOE-A-1882-6036",
		"lcrim":                        "BOE-A-1882-6036",
		"ley de enjuiciamiento criminal": "BOE-A-1882-6036",
		"lopj":                         "BOE-A-1985-12666",
		"ljca":                         "BOE-A-1998-16718",
		"lrjs":                         "BOE-A-2011-15936",
		"lpac":                         "BOE-A-2015-10565",
		"lpacap":                       "BOE-A-2015-10565",
		"lrjsp":                        "BOE-A-2015-10566",
		"et":                           "BOE-A-2015-11430",
		"estatuto de los trabajadores": "BOE-A-2015-11430",
		"lgt":                          "BOE-A-2003-23186",
		"ley general tributaria":       "BOE-A-2003-23186",
		"lcsp":                         "BOE-A-2017-12902",
		"lopdgdd":                      "BOE-A-2018-16673",
		"lopd":                         "BOE-A-2018-16673",
		"trlc":                         "BOE-A-2020-4859",
		"lc":                           "BOE-A-2020-4859",
		"ley concursal":                "BOE-A-2020-4859",
		"lau":                          "BOE-A-1994-26003",
		"lph":                          "BOE-A-1960-10906",
		"lsc":                          "BOE-A-2010-10544",
		"trlgdcu":                      "BOE-A-2007-20555",
		"lgdcu":                        "BOE-A-2007-20555",
		"trlgss":                       "BOE-A-2015-11724",
		"lgss":                         "BOE-A-2015-11724",
		"trebep":                       "BOE-A-2015-11722",
		"ebep":                         "BOE-A-2015-11722",
		"lotc":                         "BOE-A-1979-23709",
		"loreg":                        "BOE-A-1985-11672",
		"logp":                         "BOE-A-1979-23708",
		"cpm":                          "BOE-A-2015-11070",
		"codigo penal militar":         "BOE-A-2015-11070",
		"lh":                           "BOE-A-1946-2453",
		"ley hipotecaria":              "BOE-A-1946-2453",
		"lpi":                          "BOE-A-1996-8930",
		"lcs":                          "BOE-A-1980-22501",
		"ley de contrato de seguro":    "BOE-A-1980-22501",
	}

	rxNormaNumAno = regexp.MustCompile(`(?i)\b(?:Ley\s+Org[áa]nica|LO|Ley|Real\s+Decreto[- ]ley|RDL|Real\s+Decreto\s+Legislativo|RDLeg|Real\s+Decreto|RD|Orden|Reglamento)\s+(\d{1,4}/\d{4})\b`)
	rxECLI        = regexp.MustCompile(`(?i)\b(ECLI:ES:TS:(\d{4}):[A-Z0-9]+)\b`)
	rxResolucion  = regexp.MustCompile(`(?i)\b((?:STS|ATS)\s+(?:de\s+\d{1,2}\s+de\s+[a-záéíóú]+\s+de\s+\d{4}|\d{1,2}[-/]\d{1,2}[-/]\d{4}|\d+/\d{4})(?:\s*\([^)]{2,40}\))?)`)
	rxEpigrafe    = regexp.MustCompile(`(?m)^\s*(\d+(?:\.\d+){0,3})\.\s+([A-ZÁÉÍÓÚÑ0-9].{6,})$`)
	rxCitaArts    = regexp.MustCompile(`(?i)\b(?:art[íi]culos?|arts?\.?)\s+(\d+(?:\s*(?:y|,|a|al|-)\s*\d+)*(?:\s+(?:bis|ter|qu[aá]ter|quinquies))?)(?:\.\d+(?:\.\d+)?)?(?:\s+(?:de\s+(?:la\s+|el\s+)?|del\s+)?([A-ZÁÉÍÓÚÑ][A-Za-zÁÉÍÓÚÑáéíóúñ0-9/\.\- ]{1,75}?))(?:[,.;:\)\]\n]|$)`)
	rxPagNum      = regexp.MustCompile(`(?i)^\s*(?:p[áa]g\.?\s*)?\d{1,3}(?:\s*/\s*\d{1,3})?\s*$`)
	rxCabeceraTS  = regexp.MustCompile(`(?i)^\s*(?:Cr[óo]nica\s+de\s+(?:la\s+)?Jurisprudencia\s+del\s+Tribunal\s+Supremo|Gabinete\s+T[ée]cnico\s+del\s+Tribunal\s+Supremo)\s*$`)
	rxAnioRange   = regexp.MustCompile(`\b(20\d{2}\s*[-–]\s*20\d{2})\b`)
	rxAnioSingle  = regexp.MustCompile(`\b(20\d{2})\b`)
	rxSala        = regexp.MustCompile(`(?i)\bSala\s+(Primera|Segunda|Tercera|Cuarta|Quinta|1[ªa]?|2[ªa]?|3[ªa]?|4[ªa]?|5[ªa]?)\b`)
	rxHyphenBreak = regexp.MustCompile(`(\p{L})-\n(\p{L})`)
	rxMultiNL     = regexp.MustCompile(`\n{3,}`)
	rxArtNums     = regexp.MustCompile(`(?i)\d+(?:\s+(?:bis|ter|qu[aá]ter|quinquies))?`)
	rxAlphaTok    = regexp.MustCompile(`[a-z0-9]+`)
)

// Service ingests Supreme Court annual chronicle PDFs into SQLite & FTS5.
type Service struct {
	db     *db.DB
	cfg    config.Config
	client *http.Client
}

func NewService(database *db.DB, cfg config.Config) *Service {
	return &Service{
		db:     database,
		cfg:    cfg,
		client: &http.Client{Timeout: 45 * time.Second},
	}
}

// UpdateConfig updates runtime Groq/pdftotext settings without restarting.
func (s *Service) UpdateConfig(cfg config.Config) {
	s.cfg = cfg
}

// ProcessResult reports ingestion counts for a single PDF.
type ProcessResult struct {
	Anio        string
	Sala        string
	NotasNuevas int
	Vinculos    int
	LlamadasIA  int
}

// ProcessPDF extracts text via pdftotext, splits by epigraph requiring a valid
// ECLI, links citations to norms/articles (optionally calling Groq for orphans),
// and persists everything atomically in SQLite + FTS5.
func (s *Service) ProcessPDF(ctx context.Context, pdfPath string, usarIA bool, maxIA int) (ProcessResult, error) {
	var res ProcessResult
	runID, _ := s.db.StartSyncRun(ctx, "cronicas_ts")

	rawText, err := s.extractText(ctx, pdfPath)
	if err != nil {
		_ = s.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return res, err
	}
	clean := cleanText(rawText)
	anio, sala := detectAnioSala(filepath.Base(pdfPath), clean)
	res.Anio = anio
	res.Sala = sala

	notas := splitNotas(clean)
	if len(notas) == 0 {
		err := fmt.Errorf("no se encontraron reseñas con ECLI válido en %s", filepath.Base(pdfPath))
		_ = s.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return res, err
	}

	byNumAno, aliasMap := s.loadNormIndices(ctx)
	useGroq := usarIA && s.cfg.GroqAPIKey != ""
	if maxIA <= 0 {
		maxIA = 40
	}
	iaBlocked := false

	err = s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		for _, item := range notas {
			notaID := boe.Slugify(item.ecli)
			if len(notaID) > 80 {
				notaID = notaID[:80]
			}
			generales, porArt := extractCitations(item.titulo+"\n"+item.cuerpo, byNumAno, aliasMap)
			esHuerfana := len(generales) == 0 && len(porArt) == 0
			tituloCorto := strings.TrimRight(truncateRunes(item.titulo, 110), ".")
			ideaClave := ""
			iaPendiente := 0

			if useGroq && !iaBlocked && esHuerfana && res.LlamadasIA < maxIA {
				iaRes, code, iaErr := s.queryGroqNota(ctx, item.titulo, item.cuerpo)
				res.LlamadasIA++
				if iaErr != nil {
					iaPendiente = 1
					if code == 401 || code == 403 || code == 429 {
						iaBlocked = true
					}
				} else if iaRes != nil {
					if strings.TrimSpace(iaRes.TituloCorto) != "" {
						tituloCorto = truncateRunes(strings.TrimSpace(iaRes.TituloCorto), 120)
					}
					for _, cita := range iaRes.Citas {
						idBoe := resolveNorma(cita.Ley, byNumAno, aliasMap)
						if idBoe == "" {
							continue
						}
						artRaw := strings.TrimSpace(cita.Articulo)
						if artRaw != "" {
							for _, n := range rxArtNums.FindAllString(artRaw, -1) {
								if porArt[idBoe] == nil {
									porArt[idBoe] = map[string]bool{}
								}
								porArt[idBoe]["art-"+boe.Slugify(n)] = true
							}
						} else {
							generales[idBoe] = true
						}
					}
				}
			} else if esHuerfana {
				iaPendiente = 1
			}

			md := formatNotaMarkdown(tituloCorto, anio, sala, item, ideaClave)

			if _, err := tx.ExecContext(ctx,
				`INSERT INTO jurisprudencia_notas(
				   id, anio, anio_num, sala, ecli, resolucion, titulo, idea_clave, epigrafe, markdown, html, ia_pendiente, creado_en
				 ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
				 ON CONFLICT(id) DO UPDATE SET
				   anio=excluded.anio, anio_num=excluded.anio_num, sala=excluded.sala,
				   ecli=excluded.ecli, resolucion=excluded.resolucion, titulo=excluded.titulo,
				   idea_clave=excluded.idea_clave, epigrafe=excluded.epigrafe,
				   markdown=excluded.markdown, html=excluded.html, ia_pendiente=excluded.ia_pendiente`,
				notaID, anio, item.anioNum, sala, item.ecli, item.resolucion,
				tituloCorto, ideaClave, item.epigrafe, db.CompressText(md), "", iaPendiente,
				time.Now().UTC().Format(time.RFC3339),
			); err != nil {
				return err
			}

			_, _ = tx.ExecContext(ctx, `DELETE FROM fts_jurisprudencia WHERE nota_id=?`, notaID)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO fts_jurisprudencia(nota_id, ecli, titulo, texto) VALUES(?,?,?,?)`,
				notaID, item.ecli, tituloCorto, boe.PlainTextForSearch(md),
			); err != nil {
				return err
			}

			_, _ = tx.ExecContext(ctx, `DELETE FROM jurisprudencia_vinculos WHERE nota_id=?`, notaID)
			for idBoe, arts := range porArt {
				for artSlug := range arts {
					if _, err := tx.ExecContext(ctx,
						`INSERT OR IGNORE INTO jurisprudencia_vinculos(nota_id, id_boe, art_slug) VALUES(?,?,?)`,
						notaID, idBoe, artSlug,
					); err == nil {
						res.Vinculos++
					}
				}
			}
			for idBoe := range generales {
				if len(porArt[idBoe]) > 0 {
					continue
				}
				if _, err := tx.ExecContext(ctx,
					`INSERT OR IGNORE INTO jurisprudencia_vinculos(nota_id, id_boe, art_slug) VALUES(?,?, '')`,
					notaID, idBoe,
				); err == nil {
					res.Vinculos++
				}
			}
			res.NotasNuevas++
		}
		return nil
	})
	if err != nil {
		_ = s.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return res, err
	}

	summary := fmt.Sprintf("archivo=%s, anio=%s, sala=%s, notas=%d, vinculos=%d, ia=%d",
		filepath.Base(pdfPath), res.Anio, res.Sala, res.NotasNuevas, res.Vinculos, res.LlamadasIA)
	_ = s.db.FinishSyncRun(ctx, runID, "ok", summary, "")
	return res, nil
}

func (s *Service) extractText(ctx context.Context, pdfPath string) (string, error) {
	f, err := os.Open(pdfPath)
	if err != nil {
		return "", fmt.Errorf("no se pudo abrir %s: %w", filepath.Base(pdfPath), err)
	}
	var head [5]byte
	n, _ := f.Read(head[:])
	_ = f.Close()
	if n < 5 || string(head[:]) != "%PDF-" {
		return "", fmt.Errorf("el archivo recibido (%s) no es un PDF válido (¿página HTML o redirección en vez de PDF?)", filepath.Base(pdfPath))
	}

	bin := s.cfg.PDFToTextBin
	if bin == "" {
		bin = "pdftotext"
	}
	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, bin, "-enc", "UTF-8", pdfPath, "-")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return "", fmt.Errorf("error ejecutando %s: %s (%w)", bin, detail, err)
		}
		return "", fmt.Errorf("error ejecutando %s (¿está instalado poppler-utils?): %w", bin, err)
	}
	return string(out), nil
}

type rawNota struct {
	epigrafe   string
	titulo     string
	cuerpo     string
	ecli       string
	anioNum    int
	resolucion string
}

func cleanText(raw string) string {
	var lines []string
	for _, ln := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(ln)
		if s == "" {
			lines = append(lines, "")
			continue
		}
		if rxPagNum.MatchString(s) || rxCabeceraTS.MatchString(s) {
			continue
		}
		lines = append(lines, s)
	}
	t := strings.Join(lines, "\n")
	t = rxHyphenBreak.ReplaceAllString(t, "$1$2")
	t = rxMultiNL.ReplaceAllString(t, "\n\n")
	return strings.TrimSpace(t)
}

func detectAnioSala(filename, textStart string) (string, string) {
	sample := filename + "\n" + truncateRunes(textStart, 2500)
	anio := "sin-anio"
	if m := rxAnioRange.FindStringSubmatch(sample); len(m) > 1 {
		anio = strings.ReplaceAll(strings.ReplaceAll(m[1], "–", "-"), " ", "")
	} else if m := rxAnioSingle.FindStringSubmatch(filename); len(m) > 1 {
		anio = m[1]
	}

	sala := "Tribunal Supremo"
	if m := rxSala.FindStringSubmatch(sample); len(m) > 1 {
		switch strings.ToLower(m[1]) {
		case "primera", "1", "1ª", "1a":
			sala = "Sala 1ª"
		case "segunda", "2", "2ª", "2a":
			sala = "Sala 2ª"
		case "tercera", "3", "3ª", "3a":
			sala = "Sala 3ª"
		case "cuarta", "4", "4ª", "4a":
			sala = "Sala 4ª"
		case "quinta", "5", "5ª", "5a":
			sala = "Sala 5ª"
		default:
			sala = "Sala " + m[1]
		}
	} else if regexp.MustCompile(`(?i)art[íi]culo\s+39\s+LOPJ|Sala\s+de\s+Conflictos`).MatchString(sample) {
		sala = "Sala Conflictos (art. 39 LOPJ)"
	} else if regexp.MustCompile(`(?i)art[íi]culo\s+42\s+LOPJ`).MatchString(sample) {
		sala = "Sala Especial (art. 42 LOPJ)"
	} else if regexp.MustCompile(`(?i)art[íi]culo\s+61\s+LOPJ`).MatchString(sample) {
		sala = "Sala Especial (art. 61 LOPJ)"
	} else if regexp.MustCompile(`(?i)art[íi]culo\s+38\s+LOPJ|Tribunal\s+de\s+Conflictos`).MatchString(sample) {
		sala = "Tribunal Conflictos (art. 38 LOPJ)"
	}
	return anio, sala
}

func splitNotas(text string) []rawNota {
	idxs := rxEpigrafe.FindAllStringSubmatchIndex(text, -1)
	var out []rawNota
	for i, loc := range idxs {
		ep := strings.TrimSpace(text[loc[2]:loc[3]])
		tit := strings.Join(strings.Fields(text[loc[4]:loc[5]]), " ")
		start := loc[1]
		end := len(text)
		if i+1 < len(idxs) {
			end = idxs[i+1][0]
		}
		body := strings.TrimSpace(text[start:end])
		me := rxECLI.FindStringSubmatch(body)
		if len(me) < 3 {
			continue // ECLI mandatory to discard TOC/headers
		}
		ecli := strings.ToUpper(me[1])
		anioNum, _ := strconv.Atoi(me[2])
		res := ""
		if mr := rxResolucion.FindStringSubmatch(body); len(mr) > 1 {
			res = strings.Join(strings.Fields(mr[1]), " ")
		}
		out = append(out, rawNota{
			epigrafe:   ep,
			titulo:     tit,
			cuerpo:     body,
			ecli:       ecli,
			anioNum:    anioNum,
			resolucion: res,
		})
	}
	return out
}

func (s *Service) loadNormIndices(ctx context.Context) (byNumAno map[string]string, aliasMap map[string]string) {
	byNumAno = map[string]string{}
	aliasMap = map[string]string{}
	for k, v := range aliasJuris {
		aliasMap[k] = v
	}

	rows, err := s.db.SQL().QueryContext(ctx, `SELECT id_boe, titulo, ambito FROM normas`)
	if err == nil {
		for rows.Next() {
			var id, tit, amb string
			if rows.Scan(&id, &tit, &amb) != nil {
				continue
			}
			if m := rxNormaNumAno.FindStringSubmatch(tit); len(m) > 1 {
				if _, ok := byNumAno[m[1]]; !ok || strings.Contains(strings.ToLower(amb), "estatal") {
					byNumAno[m[1]] = id
				}
			}
		}
		_ = rows.Close()
	}

	aRows, err := s.db.SQL().QueryContext(ctx, `SELECT id_boe, alias FROM norma_alias`)
	if err == nil {
		for aRows.Next() {
			var id, al string
			if aRows.Scan(&id, &al) == nil {
				norm := strings.TrimSpace(boe.StripAccents(al))
				if len(norm) >= 2 {
					if _, ok := aliasMap[norm]; !ok {
						aliasMap[norm] = id
					}
				}
			}
		}
		_ = aRows.Close()
	}
	return byNumAno, aliasMap
}

func resolveNorma(frag string, byNumAno, aliasMap map[string]string) string {
	if frag == "" {
		return ""
	}
	if m := rxNormaNumAno.FindStringSubmatch(frag); len(m) > 1 {
		if id, ok := byNumAno[m[1]]; ok {
			return id
		}
	}
	norm := strings.TrimSpace(boe.StripAccents(frag))
	for _, tok := range rxAlphaTok.FindAllString(norm, -1) {
		if id, ok := aliasMap[tok]; ok {
			return id
		}
	}
	bestLen, bestID := 0, ""
	for al, id := range aliasMap {
		if len(al) >= 4 && len(al) > bestLen && strings.Contains(norm, al) {
			bestLen = len(al)
			bestID = id
		}
	}
	return bestID
}

func extractCitations(text string, byNumAno, aliasMap map[string]string) (map[string]bool, map[string]map[string]bool) {
	generales := map[string]bool{}
	porArt := map[string]map[string]bool{}

	for _, m := range rxNormaNumAno.FindAllStringSubmatch(text, -1) {
		if id, ok := byNumAno[m[1]]; ok {
			generales[id] = true
		}
	}
	for _, m := range rxCitaArts.FindAllStringSubmatch(text, -1) {
		if len(m) < 3 {
			continue
		}
		idBoe := resolveNorma(strings.TrimSpace(m[2]), byNumAno, aliasMap)
		if idBoe == "" {
			continue
		}
		delete(generales, idBoe)
		if porArt[idBoe] == nil {
			porArt[idBoe] = map[string]bool{}
		}
		for _, num := range rxArtNums.FindAllString(m[1], -1) {
			porArt[idBoe]["art-"+boe.Slugify(num)] = true
		}
	}
	return generales, porArt
}

func formatNotaMarkdown(tituloCorto, anio, sala string, item rawNota, ideaClave string) string {
	var sb strings.Builder
	sb.WriteString("# " + tituloCorto + "\n\n")
	meta := []string{
		"**Crónica TS:** " + anio,
		"**Órgano:** " + sala,
	}
	if item.resolucion != "" {
		meta = append(meta, "**Resolución:** "+item.resolucion)
	}
	if item.ecli != "" {
		meta = append(meta, "**ECLI:** `"+item.ecli+"`")
	}
	sb.WriteString(strings.Join(meta, " · ") + "\n\n")
	if ideaClave != "" {
		sb.WriteString("> **Criterio clave:** " + ideaClave + "\n\n")
	}
	if item.titulo != "" && item.titulo != tituloCorto {
		sb.WriteString("### " + item.epigrafe + ". " + item.titulo + "\n\n")
	}
	for _, p := range strings.Split(item.cuerpo, "\n\n") {
		p = strings.Join(strings.Fields(p), " ")
		if p != "" {
			sb.WriteString(p + "\n\n")
		}
	}
	return strings.TrimSpace(sb.String()) + "\n"
}

type groqNotaResp struct {
	TituloCorto string `json:"tituloCorto"`
	Citas       []struct {
		Ley      string `json:"ley"`
		Articulo string `json:"articulo"`
	} `json:"citas"`
}

func (s *Service) queryGroqNota(ctx context.Context, titulo, cuerpo string) (*groqNotaResp, int, error) {
	recorte := truncateRunes(titulo+"\n\n"+cuerpo, 1800)
	payload := map[string]any{
		"model":                 s.cfg.GroqModel,
		"temperature":           0,
		"max_completion_tokens": 700,
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   "nota_jurisprudencia_ts",
				"strict": true,
				"schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"tituloCorto": map[string]any{"type": "string"},
						"citas": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"ley":      map[string]any{"type": "string"},
									"articulo": map[string]any{"type": "string"},
								},
								"required":             []string{"ley", "articulo"},
								"additionalProperties": false,
							},
						},
					},
					"required":             []string{"tituloCorto", "citas"},
					"additionalProperties": false,
				},
			},
		},
		"messages": []map[string]string{
			{"role": "system", "content": "Eres un jurista español experto en legislación del BOE y jurisprudencia del TS. Extrae tituloCorto (máx. 12 palabras) y citas de leyes/artículos españoles."},
			{"role": "user", "content": recorte},
		},
	}
	if strings.Contains(strings.ToLower(s.cfg.GroqModel), "gpt-oss") {
		payload["reasoning_effort"] = "low"
		payload["include_reasoning"] = false
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.groq.com/openai/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.GroqAPIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", boe.UserAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("groq http %d", resp.StatusCode)
	}
	var env struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &env); err != nil || len(env.Choices) == 0 {
		return nil, resp.StatusCode, fmt.Errorf("respuesta Groq inválida")
	}
	var out groqNotaResp
	if err := json.Unmarshal([]byte(env.Choices[0].Message.Content), &out); err != nil {
		return nil, resp.StatusCode, err
	}
	return &out, resp.StatusCode, nil
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

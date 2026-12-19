package cronicas

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

var (
	rxAnyECLI   = regexp.MustCompile(`(?i)\b(ECLI:ES:[A-Z0-9]+:(\d{4}):[A-Z0-9]+)\b`)
	rxROJ       = regexp.MustCompile(`(?i)\bROJ:\s*([A-Z0-9 ]+/\d{4})`)
	rxSentNum   = regexp.MustCompile(`(?i)\bN[ºo\.]\s*de\s*Resoluci[óo]n:\s*([^\n]{2,40})`)
	rxOrgano    = regexp.MustCompile(`(?i)\b[ÓO]rgano:\s*([^\n]{3,140})`)
	rxPonente   = regexp.MustCompile(`(?i)\bPonente:\s*([^\n]{3,120})`)
	rxFechaLine = regexp.MustCompile(`(?i)\bFecha:\s*(\d{2}/\d{2}/\d{4}|\d{4}-\d{2}-\d{2})`)
	rxProcedim  = regexp.MustCompile(`(?i)\bTipo\s+de\s+Resoluci[óo]n:\s*([^\n]{3,60})`)
	rxAnyYear   = regexp.MustCompile(`\b(19\d{2}|20\d{2})\b`)
)

// SentenciaResult summarizes a single ingested judicial ruling PDF.
type SentenciaResult struct {
	ID       string
	Titulo   string
	ECLI     string
	Vinculos int
}

// ProcessSentenciaPDF extracts text from a judicial ruling PDF (CENDOJ / Poder
// Judicial), detects metadata, links all mentioned norms and articles, stores
// only the extracted text in SQLite/FTS5, and deletes the temporary PDF when
// deleteAfter is true.
func (s *Service) ProcessSentenciaPDF(ctx context.Context, pdfPath string, deleteAfter bool) (SentenciaResult, error) {
	if deleteAfter {
		defer os.Remove(pdfPath)
	}
	var res SentenciaResult

	rawText, err := s.extractText(ctx, pdfPath)
	if err != nil {
		return res, err
	}
	clean := cleanText(rawText)
	if len(strings.TrimSpace(clean)) < 80 {
		return res, fmt.Errorf("el PDF %s no contiene texto extraíble suficiente", filepath.Base(pdfPath))
	}

	ecli := ""
	anioNum := 0
	if m := rxAnyECLI.FindStringSubmatch(clean); len(m) > 2 {
		ecli = strings.ToUpper(strings.TrimSpace(m[1]))
		anioNum, _ = strconv.Atoi(m[2])
	}
	roj := firstGroup(rxROJ, clean)
	organo := firstGroup(rxOrgano, clean)
	ponente := firstGroup(rxPonente, clean)
	fechaRaw := firstGroup(rxFechaLine, clean)
	fechaISO := normalizeHumanOrISO(fechaRaw)
	if anioNum == 0 && len(fechaISO) >= 4 {
		anioNum, _ = strconv.Atoi(fechaISO[:4])
	}
	if anioNum == 0 {
		if m := rxAnyYear.FindStringSubmatch(filepath.Base(pdfPath)); len(m) > 1 {
			anioNum, _ = strconv.Atoi(m[1])
		}
	}

	numRes := firstGroup(rxSentNum, clean)
	tipoRes := firstGroup(rxProcedim, clean)
	resolucion := strings.TrimSpace(strings.TrimSpace(tipoRes) + " " + strings.TrimSpace(numRes))
	sala := ""
	if m := rxSala.FindStringSubmatch(organo + " " + truncateRunes(clean, 1500)); len(m) > 1 {
		sala = "Sala " + m[1]
	}

	// Build stable ID (prefer ECLI, fallback to ROJ or content hash)
	idBase := ecli
	if idBase == "" && roj != "" {
		idBase = roj
	}
	if idBase == "" {
		h := sha1.Sum([]byte(clean[:min(len(clean), 2000)]))
		idBase = "sent-" + hex.EncodeToString(h[:8])
	}
	id := boe.Slugify(idBase)
	if len(id) > 80 {
		id = id[:80]
	}

	// Build descriptive title
	baseName := strings.TrimSuffix(filepath.Base(pdfPath), filepath.Ext(pdfPath))
	titulo := baseName
	switch {
	case resolucion != "" && organo != "":
		titulo = fmt.Sprintf("%s — %s", resolucion, organo)
	case resolucion != "":
		titulo = resolucion
	case organo != "":
		titulo = organo
	case ecli != "":
		titulo = ecli
	}
	if fechaISO != "" {
		titulo += " (" + boe.FormatDateHuman(fechaISO) + ")"
	}
	titulo = truncateRunes(strings.TrimSpace(titulo), 160)

	// Extract concise summary snippet
	resumen := buildResumen(clean)

	// Format markdown + HTML
	var md strings.Builder
	md.WriteString("# " + titulo + "\n\n")
	var meta []string
	if ecli != "" {
		meta = append(meta, "**ECLI:** `"+ecli+"`")
	}
	if roj != "" {
		meta = append(meta, "**ROJ:** `"+roj+"`")
	}
	if organo != "" {
		meta = append(meta, "**Órgano:** "+organo)
	}
	if fechaISO != "" {
		meta = append(meta, "**Fecha:** "+boe.FormatDateHuman(fechaISO))
	}
	if ponente != "" {
		meta = append(meta, "**Ponente:** "+ponente)
	}
	if len(meta) > 0 {
		md.WriteString(strings.Join(meta, " · ") + "\n\n---\n\n")
	}
	for _, p := range strings.Split(clean, "\n\n") {
		p = strings.Join(strings.Fields(p), " ")
		if p != "" {
			md.WriteString(p + "\n\n")
		}
	}
	mdStr := strings.TrimSpace(md.String()) + "\n"

	byNumAno, aliasMap := s.loadNormIndices(ctx)
	generales, porArt := extractCitations(clean, byNumAno, aliasMap)

	err = s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sentencias(
			   id, ecli, roj, organo, sala, resolucion, fecha, anio_num, ponente, titulo, resumen, markdown, html, creado_en
			 ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			 ON CONFLICT(id) DO UPDATE SET
			   ecli=excluded.ecli, roj=excluded.roj, organo=excluded.organo, sala=excluded.sala,
			   resolucion=excluded.resolucion, fecha=excluded.fecha, anio_num=excluded.anio_num,
			   ponente=excluded.ponente, titulo=excluded.titulo, resumen=excluded.resumen,
			   markdown=excluded.markdown, html=excluded.html`,
			id, ecli, roj, organo, sala, resolucion, fechaISO, anioNum, ponente,
			titulo, resumen, db.CompressText(mdStr), "", time.Now().UTC().Format(time.RFC3339),
		); err != nil {
			return err
		}

		_, _ = tx.ExecContext(ctx, `DELETE FROM fts_sentencias WHERE sentencia_id=?`, id)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO fts_sentencias(sentencia_id, ecli, roj, titulo, texto) VALUES(?,?,?,?,?)`,
			id, ecli, roj, titulo, boe.PlainTextForSearch(mdStr),
		); err != nil {
			return err
		}

		_, _ = tx.ExecContext(ctx, `DELETE FROM sentencia_vinculos WHERE sentencia_id=?`, id)
		for idBoe, arts := range porArt {
			for artSlug := range arts {
				if _, err := tx.ExecContext(ctx,
					`INSERT OR IGNORE INTO sentencia_vinculos(sentencia_id, id_boe, art_slug) VALUES(?,?,?)`,
					id, idBoe, artSlug,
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
				`INSERT OR IGNORE INTO sentencia_vinculos(sentencia_id, id_boe, art_slug) VALUES(?,?, '')`,
				id, idBoe,
			); err == nil {
				res.Vinculos++
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}

	res.ID = id
	res.Titulo = titulo
	res.ECLI = ecli
	return res, nil
}

// CompletePendingIA retries Groq linking on previously saved Crónica TS notes
// marked ia_pendiente = 1 (equivalent to --completar-ia in 09_cronicas_ts.py).
func (s *Service) CompletePendingIA(ctx context.Context, maxIA int) (procesadas, vinculos int, err error) {
	if s.cfg.GroqAPIKey == "" {
		return 0, 0, fmt.Errorf("GROQ_API_KEY no configurada")
	}
	if maxIA <= 0 {
		maxIA = 40
	}
	runID, _ := s.db.StartSyncRun(ctx, "cronicas_completar_ia")

	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT id, titulo, markdown FROM jurisprudencia_notas WHERE ia_pendiente=1 LIMIT ?`, maxIA)
	if err != nil {
		_ = s.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return 0, 0, err
	}
	type pendingNote struct {
		id, titulo, md string
	}
	var list []pendingNote
	for rows.Next() {
		var p pendingNote
		var mdRaw []byte
		if rows.Scan(&p.id, &p.titulo, &mdRaw) == nil {
			p.md = db.DecompressText(mdRaw)
			list = append(list, p)
		}
	}
	_ = rows.Close()

	byNumAno, aliasMap := s.loadNormIndices(ctx)
	for _, item := range list {
		if ctx.Err() != nil {
			break
		}
		iaRes, code, iaErr := s.queryGroqNota(ctx, item.titulo, item.md)
		if iaErr != nil {
			if code == 401 || code == 403 || code == 429 {
				break
			}
			continue
		}
		if iaRes == nil {
			continue
		}
		err := s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
			for _, cita := range iaRes.Citas {
				idBoe := resolveNorma(cita.Ley, byNumAno, aliasMap)
				if idBoe == "" {
					continue
				}
				artRaw := strings.TrimSpace(cita.Articulo)
				if artRaw != "" {
					for _, n := range rxArtNums.FindAllString(artRaw, -1) {
						if _, err := tx.ExecContext(ctx,
							`INSERT OR IGNORE INTO jurisprudencia_vinculos(nota_id, id_boe, art_slug) VALUES(?,?,?)`,
							item.id, idBoe, "art-"+boe.Slugify(n),
						); err == nil {
							vinculos++
						}
					}
				} else {
					if _, err := tx.ExecContext(ctx,
						`INSERT OR IGNORE INTO jurisprudencia_vinculos(nota_id, id_boe, art_slug) VALUES(?,?, '')`,
						item.id, idBoe,
					); err == nil {
						vinculos++
					}
				}
			}
			_, err := tx.ExecContext(ctx, `UPDATE jurisprudencia_notas SET ia_pendiente=0 WHERE id=?`, item.id)
			return err
		})
		if err == nil {
			procesadas++
		}
	}
	_ = s.db.FinishSyncRun(ctx, runID, "ok", fmt.Sprintf("completadas=%d, vinculos=%d", procesadas, vinculos), "")
	return procesadas, vinculos, nil
}

func firstGroup(rx *regexp.Regexp, s string) string {
	if m := rx.FindStringSubmatch(s); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func normalizeHumanOrISO(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) == 10 && raw[2] == '/' && raw[5] == '/' {
		return raw[6:10] + "-" + raw[3:5] + "-" + raw[0:2]
	}
	return boe.FormatDateISO(raw)
}

func buildResumen(clean string) string {
	for _, p := range strings.Split(clean, "\n\n") {
		t := strings.Join(strings.Fields(p), " ")
		if len(t) >= 120 {
			return truncateRunes(t, 280)
		}
	}
	return truncateRunes(strings.Join(strings.Fields(clean), " "), 280)
}

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/pdf"
	"github.com/Derechomasterwebs/leyessistema/internal/timemachine"
)

const pdfTemplateVersion = "v3"

func (s *Server) buildNormaPDFHTML(ctx context.Context, idBoe, cd string) (htmlDoc []byte, filename string, nTitle string, artCount int, err error) {
	n, err := s.loadNormaRow(ctx, idBoe)
	if err != nil {
		return nil, "", "", 0, err
	}
	fPubISO := boe.FormatDateISO(n.FechaPublicacion)
	fVigISO := boe.FormatDateISO(n.FechaVigencia)
	fBajaISO := boe.FormatDateISO(n.FechaDerogacion)
	if fBajaISO == "" {
		fBajaISO = boe.FormatDateISO(n.FechaAnulacion)
	}
	yaDer := cd != "" && (n.EstatusDerogacion == "S" || n.EstatusAnulacion == "S" || n.VigenciaAgotada == "S") && fBajaISO != "" && fBajaISO <= cd

	bloques := s.loadBloques(ctx, idBoe)
	artViews, _ := s.loadArticuloViews(ctx, n, "", true, 0, 0, cd, fPubISO, fBajaISO, fVigISO, yaDer)

	fechaEtq := fmt.Sprintf("Edición consolidada vigente (%s)", boe.FormatDateHuman(timemachine.HoyISO()))
	shortFecha := boe.FormatDateHuman(timemachine.HoyISO())
	if cd != "" {
		fechaEtq = fmt.Sprintf("Edición Máquina del Tiempo (redacción vigente a %s)", boe.FormatDateHuman(cd))
		shortFecha = "Fecha caso: " + boe.FormatDateHuman(cd)
	}

	var buf bytes.Buffer
	buf.WriteString(`<!DOCTYPE html><html lang="es"><head><meta charset="utf-8"><style>
@page {
  size: A4;
  margin: 22mm 17mm 20mm 17mm;
  @top-left { content: "`)
	buf.WriteString(escapeCSSString(truncateStrWeb(n.Titulo, 65)))
	buf.WriteString(`"; font-family: DejaVu Sans, sans-serif; font-size: 7.5pt; color: #64748b; border-bottom: 0.5pt solid #cbd5e1; padding-bottom: 3pt; }
  @top-right { content: "`)
	buf.WriteString(escapeCSSString(n.IDBOE))
	buf.WriteString(`"; font-family: DejaVu Sans, sans-serif; font-size: 7.5pt; color: #64748b; border-bottom: 0.5pt solid #cbd5e1; padding-bottom: 3pt; }
  @bottom-left { content: "`)
	buf.WriteString(escapeCSSString("BOE Datos Abiertos · " + shortFecha))
	buf.WriteString(`"; font-family: DejaVu Sans, sans-serif; font-size: 7.5pt; color: #64748b; }
  @bottom-right { content: "Página " counter(page) " de " counter(pages); font-family: DejaVu Sans, sans-serif; font-size: 7.5pt; color: #475569; font-weight: 600; }
}
@page :first {
  margin: 20mm 18mm;
  @top-left { content: none; }
  @top-right { content: none; }
  @bottom-left { content: none; }
  @bottom-right { content: none; }
}
body { font-family: DejaVu Serif, Georgia, serif; color: #0f172a; line-height: 1.52; font-size: 9.8pt; }
.cover { page-break-after: always; padding-top: 26mm; }
.kicker { font-family: DejaVu Sans, sans-serif; font-size: 8.5pt; letter-spacing: 0.1em; color: #1d4ed8; font-weight: 700; text-transform: uppercase; }
.cover h1 { font-size: 21pt; line-height: 1.24; margin: 12px 0 22px; color: #0f172a; }
.cover-bar { width: 64px; height: 4px; background: #1d4ed8; border-radius: 2px; margin-bottom: 20px; }
.meta { font-family: DejaVu Sans, sans-serif; font-size: 8.8pt; border: 1px solid #cbd5e1; background: #f8fafc; padding: 14px 16px; border-radius: 6px; margin-bottom: 22px; line-height: 1.65; }
.meta strong { color: #1e293b; }
.toc { margin-top: 18px; page-break-inside: auto; }
.toc h2 { font-family: DejaVu Sans, sans-serif; font-size: 11.5pt; color: #1e3a8a; border-bottom: 1px solid #cbd5e1; padding-bottom: 5px; margin: 0 0 10px; }
.toc ol { font-family: DejaVu Sans, sans-serif; font-size: 8.6pt; padding-left: 18px; margin: 0; list-style-type: decimal; }
.toc li { margin-bottom: 4px; page-break-inside: avoid; }
.toc a { color: #0f172a; text-decoration: none; display: block; }
.toc a::after { content: leader('.') target-counter(attr(href), page); color: #64748b; font-weight: 600; }
.toc-range { color: #64748b; font-size: 7.8pt; }
.jer { font-family: DejaVu Sans, sans-serif; font-size: 9pt; font-weight: 700; color: #1d4ed8; margin: 18px 0 9px; padding: 4px 0 4px 9px; border-left: 3px solid #1d4ed8; background: #eff6ff; page-break-after: avoid; }
.art { margin-bottom: 13px; page-break-inside: avoid; }
.art-head { margin: 0 0 4px; }
.art h3 { display: inline; font-family: DejaVu Sans, sans-serif; font-size: 10pt; font-weight: 700; color: #0f172a; margin: 0; }
.badge { display: inline-block; font-family: DejaVu Sans, sans-serif; font-size: 7pt; font-weight: 700; text-transform: uppercase; padding: 1px 5px; border-radius: 3px; margin-left: 6px; vertical-align: middle; }
.badge-der { background: #fee2e2; color: #991b1b; }
.badge-vac { background: #fef3c7; color: #92400e; }
.art.der { opacity: 0.72; }
.art-body p { margin: 0 0 5px; text-align: justify; hyphens: auto; }
.art-body ul, .art-body ol { margin: 3px 0 6px; padding-left: 18px; }
table { border-collapse: collapse; width: 100%; font-size: 8.5pt; margin: 8px 0; }
th, td { border: 1px solid #cbd5e1; padding: 4px 6px; vertical-align: top; }
th { background: #f1f5f9; font-family: DejaVu Sans, sans-serif; }
</style></head><body><section class="cover">`)

	fmt.Fprintf(&buf, `<div class="kicker">Código Jurídico · Legislación Española Consolidada</div><h1>%s</h1><div class="cover-bar"></div>`, html.EscapeString(n.Titulo))
	fmt.Fprintf(&buf, `<div class="meta"><strong>Identificador BOE:</strong> %s<br><strong>Rango / Ámbito:</strong> %s · %s<br><strong>Edición:</strong> %s<br><strong>Publicación BOE:</strong> %s · <strong>Última actualización:</strong> %s<br><strong>Preceptos:</strong> %d · <strong>Bloques:</strong> %d<br><strong>Ver actualizaciones:</strong> %s/l/%s/title1<br><strong>Fuente oficial (BOE):</strong> https://www.boe.es/buscar/act.php?id=%s</div>`,
		html.EscapeString(n.IDBOE),
		html.EscapeString(n.Rango),
		html.EscapeString(n.Ambito),
		html.EscapeString(fechaEtq),
		html.EscapeString(boe.FormatDateHuman(fPubISO)),
		html.EscapeString(boe.FormatDateHuman(boe.FormatDateISO(n.FechaActualizacionBOE))),
		len(artViews),
		len(bloques),
		html.EscapeString(s.cfg.SiteURL),
		html.EscapeString(n.IDBOE),
		html.EscapeString(n.IDBOE),
	)

	if len(bloques) > 1 {
		buf.WriteString(`<div class="toc"><h2>Índice sistemático</h2><ol>`)
		for _, b := range bloques {
			fmt.Fprintf(&buf, `<li><a href="#blk-%s"><strong>%s</strong> <span class="toc-range">(%s)</span></a></li>`,
				html.EscapeString(b.Slug), html.EscapeString(b.Nombre), html.EscapeString(b.RangoTexto))
		}
		buf.WriteString(`</ol></div>`)
	}
	buf.WriteString(`</section>`)

	seenBloque := make(map[string]bool)
	for _, a := range artViews {
		if a.BloqueSlug != "" && !seenBloque[a.BloqueSlug] {
			seenBloque[a.BloqueSlug] = true
			fmt.Fprintf(&buf, `<div id="blk-%s"></div>`, html.EscapeString(a.BloqueSlug))
		}
		if a.JerarquiaNueva != "" {
			fmt.Fprintf(&buf, `<div class="jer">%s</div>`, html.EscapeString(a.JerarquiaNueva))
		}
		cls := "art"
		badge := ""
		if a.EsDerogado {
			cls = "art der"
			badge = `<span class="badge badge-der">Derogado</span>`
		} else if a.ReformaPendHuman != "" {
			badge = fmt.Sprintf(`<span class="badge badge-vac">En vigor %s</span>`, html.EscapeString(a.ReformaPendHuman))
		}
		fmt.Fprintf(&buf, `<article class="%s"><div class="art-head"><h3>%s</h3>%s</div><div class="art-body">%s</div></article>`,
			cls, html.EscapeString(a.Titulo), badge, a.BodyHTML)
	}
	buf.WriteString(`</body></html>`)

	filename = fmt.Sprintf("%s.pdf", n.IDBOE)
	if cd != "" {
		filename = fmt.Sprintf("%s-%s.pdf", n.IDBOE, cd)
	}
	return buf.Bytes(), filename, n.Titulo, len(artViews), nil
}

func escapeCSSString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func (s *Server) handlePDFJobCreate(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	if s.guard != nil {
		if ok, reason := s.guard.AllowHeavyTask(); !ok {
			w.Header().Set("Retry-After", "60")
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": reason})
			return
		}
	}
	if s.pdfQueue == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Cola de PDFs no inicializada."})
		return
	}
	var body struct {
		IDBOE        string `json:"idBoe"`
		Fecha        string `json:"fecha"`
		SendTelegram bool   `json:"sendTelegram"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido."})
		return
	}
	idBoe := strings.ToUpper(strings.TrimSpace(body.IDBOE))
	if !rxBOEID.MatchString(idBoe) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Identificador BOE inválido."})
		return
	}
	cd := sanitizeDate(body.Fecha)

	n, err := s.loadNormaRow(r.Context(), idBoe)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Norma no encontrada."})
		return
	}

	var tgChatID int64
	if body.SendTelegram {
		u, ok := s.currentAIUser(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión con Telegram para recibir el PDF en tu chat."})
			return
		}
		tgChatID = u.TelegramID
	} else if u, ok := s.currentAIUser(r); ok {
		tgChatID = 0
		_ = u
	}

	filename := fmt.Sprintf("%s.pdf", n.IDBOE)
	if cd != "" {
		filename = fmt.Sprintf("%s-%s.pdf", n.IDBOE, cd)
	}
	cacheKey := fmt.Sprintf("%s|%s|%s|%s", pdfTemplateVersion, n.IDBOE, n.FechaActualizacionBOE, cd)

	snap, err := s.pdfQueue.Enqueue(cacheKey, n.IDBOE, cd, n.Titulo, filename, n.TotalArticulos, tgChatID, func(ctx context.Context) ([]byte, string, error) {
		doc, fn, _, _, buildErr := s.buildNormaPDFHTML(ctx, n.IDBOE, cd)
		return doc, fn, buildErr
	})
	if err != nil {
		if errors.Is(err, pdf.ErrUnavailable) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error":    "WeasyPrint no está instalado en el servidor. Puedes usar la descarga/impresión directa.",
				"fallback": fmt.Sprintf("/l/%s/pdf", n.IDBOE),
			})
			return
		}
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handlePDFJobStatus(w http.ResponseWriter, r *http.Request) {
	if s.pdfQueue == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Cola no disponible."})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var chatID int64
	if u, ok := s.currentAIUser(r); ok {
		chatID = u.TelegramID
	}
	snap, ok := s.pdfQueue.Get(id, chatID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Trabajo PDF no encontrado o caducado."})
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handlePDFJobDownload(w http.ResponseWriter, r *http.Request) {
	if s.pdfQueue == nil {
		http.Error(w, "Cola no disponible", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	pdfPath, filename, ok := s.pdfQueue.FilePath(id)
	if !ok {
		http.Error(w, "PDF aún no listo o caducado", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	http.ServeFile(w, r, pdfPath)
}

func (s *Server) handlePDFJobSendTelegram(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	if s.pdfQueue == nil || s.tg == nil || !s.tg.IsConfigured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Envío por Telegram no configurado en este servidor."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión con Telegram para enviarte el PDF."})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	snap, err := s.pdfQueue.RequestTelegram(id, u.TelegramID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"job":    snap,
		"botUrl": s.telegramBotStartURL(),
	})
}

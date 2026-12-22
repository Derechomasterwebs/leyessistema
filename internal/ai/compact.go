package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"

	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

var (
	rxHTMLTags      = regexp.MustCompile(`<[^>]+>`)
	rxMultiSpaces   = regexp.MustCompile(`[ \t\f\v\r]+`)
	rxMultiNewlines = regexp.MustCompile(`\n{3,}`)
	rxPageNumNoise  = regexp.MustCompile(`(?im)^\s*(?:p[aá]g(?:ina)?\.?\s*\d+(?:\s*(?:de|/)\s*\d+)?|[-–—]?\s*\d+\s*[-–—]?)\s*$`)
	rxMdLink        = regexp.MustCompile(`\[([^\]]+)\]\((/(?:l|sentencias|jurisprudencia)/[^)\s]+)\)`)
	rxLawLinkPath   = regexp.MustCompile(`(?i)^/l/(BOE-[A-Z]-\d{4}-\d+)(?:/[a-z0-9-]+)?(?:#art=([^&]+))?`)
	rxSentLinkPath  = regexp.MustCompile(`^/sentencias/([^?#]+)`)
	rxJurisLinkPath = regexp.MustCompile(`^/jurisprudencia/([^?#]+)`)
	rxLawCiteInline = regexp.MustCompile(`(?i)\bart(?:[íi]culos?|\.?)\s*\d+`)
)

// stripHTMLToPlain removes HTML tags (like FTS5 <mark>), decodes entities, and normalizes whitespace.
func stripHTMLToPlain(s string) string {
	if s == "" {
		return ""
	}
	clean := rxHTMLTags.ReplaceAllString(s, " ")
	clean = html.UnescapeString(clean)
	clean = strings.ReplaceAll(clean, "\u00a0", " ")
	clean = rxMultiSpaces.ReplaceAllString(clean, " ")
	return strings.TrimSpace(clean)
}

// compactAttachmentText preprocesses uploaded PDF/text/HTML/JSON/CSV files before sending to an LLM
// to drastically reduce token waste while preserving legally relevant content (start + end).
func compactAttachmentText(name, kind, raw string, maxRunes int) (string, int) {
	if maxRunes <= 0 {
		maxRunes = 10000
	}
	origLen := len([]rune(raw))
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	lowerName := strings.ToLower(name)
	// Compact JSON by stripping indentation/pretty-print whitespace.
	if strings.HasSuffix(lowerName, ".json") || (strings.HasPrefix(strings.TrimSpace(s), "{") && strings.HasSuffix(strings.TrimSpace(s), "}")) {
		var tmp any
		if json.Unmarshal([]byte(s), &tmp) == nil {
			if b, err := json.Marshal(tmp); err == nil {
				s = string(b)
			}
		}
	} else if strings.HasSuffix(lowerName, ".html") || strings.HasSuffix(lowerName, ".htm") || strings.HasSuffix(lowerName, ".xml") {
		s = rxHTMLTags.ReplaceAllString(s, "\n")
		s = html.UnescapeString(s)
	}

	// Normalize spaces line by line and remove isolated page-number noise.
	lines := strings.Split(s, "\n")
	freq := map[string]int{}
	if kind == "pdf" {
		for _, ln := range lines {
			t := strings.TrimSpace(rxMultiSpaces.ReplaceAllString(ln, " "))
			if len(t) >= 8 && len(t) <= 120 {
				freq[strings.ToLower(t)]++
			}
		}
	}

	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		t := strings.TrimSpace(rxMultiSpaces.ReplaceAllString(ln, " "))
		if t == "" {
			out = append(out, "")
			continue
		}
		if rxPageNumNoise.MatchString(t) {
			continue
		}
		// Remove repeated PDF headers/footers that appear on 3+ pages.
		if kind == "pdf" && !strings.HasPrefix(t, "[Pág.") && len(t) >= 8 && len(t) <= 120 && freq[strings.ToLower(t)] >= 3 {
			continue
		}
		// Trim trailing empty CSV delimiters.
		if strings.HasSuffix(lowerName, ".csv") {
			t = strings.TrimRight(t, ",; \t")
		}
		out = append(out, t)
	}

	compacted := strings.Join(out, "\n")
	compacted = rxMultiNewlines.ReplaceAllString(compacted, "\n\n")
	compacted = strings.TrimSpace(compacted)

	// Smart legal truncation: preserve opening (parties/facts) and closing (petitum/signature/fallo).
	r := []rune(compacted)
	if len(r) > maxRunes {
		headLen := (maxRunes * 70) / 100
		tailLen := maxRunes - headLen - 40
		if tailLen < 400 {
			compacted = string(r[:maxRunes]) + " [...]"
		} else {
			omitted := len(r) - headLen - tailLen
			compacted = fmt.Sprintf("%s\n\n[... %d caracteres omitidos del tramo central ...]\n\n%s",
				strings.TrimSpace(string(r[:headLen])),
				omitted,
				strings.TrimSpace(string(r[len(r)-tailLen:])))
		}
	}

	newLen := len([]rune(compacted))
	savedPct := 0
	if origLen > 0 && newLen < origLen {
		savedPct = ((origLen - newLen) * 100) / origLen
	}
	return compacted, savedPct
}

// legalSynonyms maps everyday Spanish legal terms to statutory BOE terminology for query expansion.
var legalSynonyms = map[string]string{
	"alquiler":     "arrendamiento vivienda LAU",
	"arrendar":     "arrendamiento renta",
	"casero":       "arrendador arrendamiento",
	"inquilino":    "arrendatario vivienda",
	"desahucio":    "desahucio lanzamiento arrendamiento",
	"despido":      "extinción contrato despido improcedente",
	"finiquito":    "indemnización extinción contrato",
	"baja":         "incapacidad temporal seguridad social",
	"herencia":     "sucesión legítima testamento",
	"testamento":   "sucesión testamentaria heredero",
	"divorcio":     "separación divorcio nulidad matrimonial",
	"pension":      "pensión alimentos compensatoria",
	"multa":        "sanción administrativa procedimiento sancionador",
	"recurso":      "recurso alzada reposición contencioso",
	"hipoteca":     "préstamo hipotecario ejecución hipotecaria",
	"fianza":       "fianza garantía arrendamiento",
	"estafa":       "estafa defraudación engaño",
	"robo":         "robo hurto fuerza violencia",
	"lesiones":     "lesiones delito menoscabo integridad",
	"autonomo":     "trabajador autónomo RETA",
	"vacaciones":   "vacaciones anuales permiso retribuido",
	"impago":       "incumplimiento mora reclamación cantidad",
	"clausula":     "cláusula abusiva condiciones generales contratación",
	"consumidor":   "consumidores usuarios defensa",
}

// expandLegalQuery returns one expanded query string using statutory Spanish terms when applicable.
func expandLegalQuery(q string) string {
	lower := strings.ToLower(q)
	var extra []string
	seen := map[string]bool{}
	for k, v := range legalSynonyms {
		if strings.Contains(lower, k) && !seen[v] {
			seen[v] = true
			extra = append(extra, v)
			if len(extra) >= 2 {
				break
			}
		}
	}
	if len(extra) == 0 {
		return ""
	}
	return strings.TrimSpace(q + " " + strings.Join(extra, " "))
}

// detectIntent classifies the query to avoid redundant tool-calling steps on direct lookups.
func detectIntent(msg string, preloadedCount int, hasFocusedArt bool, mode string) string {
	if mode == "redactor" {
		return "redactor"
	}
	if mode == "deep" {
		return "deep"
	}
	lower := strings.ToLower(strings.TrimSpace(msg))
	if strings.Contains(lower, "reforma") || strings.Contains(lower, "evolución") || strings.Contains(lower, "anterior") ||
		strings.Contains(lower, "jurisprudencia") || strings.Contains(lower, "sentencia") || strings.Contains(lower, "concordancia") ||
		strings.Contains(lower, "compar") || strings.Contains(lower, "diferencia") {
		return "deep"
	}
	// Never disable tools when the question may involve multiple laws or legal relations.
	isMultiLawOrRelational := len(rxCitas.FindAllString(msg, 3)) > 1 ||
		strings.Contains(lower, "relación") || strings.Contains(lower, "relacion") ||
		strings.Contains(lower, "frente a") || strings.Contains(lower, "junto con") ||
		strings.Contains(lower, "además") || strings.Contains(lower, "ademas") ||
		strings.Contains(lower, "compatib") || strings.Contains(lower, "concurso") ||
		strings.Contains(lower, "combinad") || strings.Contains(lower, " y la ") ||
		strings.Contains(lower, " y el ") || strings.Contains(lower, " y en ")
	if isMultiLawOrRelational {
		return "general"
	}
	// Short direct article lookup where we already fetched the authoritative article text.
	if preloadedCount > 0 && len([]rune(lower)) <= 120 && rxLawCiteInline.MatchString(lower) {
		return "direct"
	}
	if hasFocusedArt && len([]rune(lower)) <= 140 &&
		(strings.Contains(lower, "resume") || strings.Contains(lower, "explica") || strings.Contains(lower, "qué dice") ||
			strings.Contains(lower, "que dice") || strings.Contains(lower, "significa") || strings.Contains(lower, "plazo")) {
		return "contextual"
	}
	return "general"
}

// VerifyCitations checks every internal Markdown link (/l/..., /sentencias/..., /jurisprudencia/...)
// against the retrieved sources and SQLite database. Unverified/fabricated links are downgraded to plain text.
func VerifyCitations(ctx context.Context, database *db.DB, reply string, sources []SourceRef) (string, int, int) {
	allowed := map[string]bool{}
	for _, s := range sources {
		if s.URL != "" {
			allowed[normalizeCitationURL(s.URL)] = true
		}
	}

	verified := 0
	unverified := 0
	checkCache := map[string]bool{}

	cleaned := rxMdLink.ReplaceAllStringFunc(reply, func(full string) string {
		m := rxMdLink.FindStringSubmatch(full)
		if len(m) != 3 {
			return full
		}
		label, rawURL := m[1], m[2]
		normURL := normalizeCitationURL(rawURL)

		if allowed[normURL] {
			verified++
			return full
		}
		if ok, cached := checkCache[normURL]; cached {
			if ok {
				verified++
				return full
			}
			unverified++
			return label + " *(cita no verificada)*"
		}

		exists := verifyLinkInDB(ctx, database, rawURL)
		checkCache[normURL] = exists
		if exists {
			unverified++
			return full + " *(no consultado en este turno)*"
		}
		unverified++
		return label + " *(cita no verificada)*"
	})

	return cleaned, verified, unverified
}

func normalizeCitationURL(u string) string {
	u = strings.TrimSpace(u)
	if idx := strings.Index(u, "&fecha="); idx > 0 {
		u = u[:idx]
	}
	if idx := strings.Index(u, "?fecha="); idx > 0 {
		u = u[:idx]
	}
	return strings.ToLower(u)
}

func verifyLinkInDB(ctx context.Context, database *db.DB, rawURL string) bool {
	if database == nil || database.SQL() == nil {
		return false
	}
	if m := rxLawLinkPath.FindStringSubmatch(rawURL); len(m) >= 2 {
		idBoe := strings.ToUpper(m[1])
		artNum := ""
		if len(m) >= 3 {
			artNum = strings.TrimSpace(m[2])
		}
		if artNum != "" {
			slug := normalizeArtSlug(artNum)
			var one int
			if err := database.SQL().QueryRowContext(ctx, `SELECT 1 FROM articulos WHERE id_boe = ? AND slug = ? LIMIT 1`, idBoe, slug).Scan(&one); err == nil {
				return true
			}
			// Also accept exact slug without art- prefix (dispositions).
			if err := database.SQL().QueryRowContext(ctx, `SELECT 1 FROM articulos WHERE id_boe = ? AND slug = ? LIMIT 1`, idBoe, strings.ToLower(artNum)).Scan(&one); err == nil {
				return true
			}
			return false
		}
		var one int
		return database.SQL().QueryRowContext(ctx, `SELECT 1 FROM normas WHERE id_boe = ? LIMIT 1`, idBoe).Scan(&one) == nil
	}
	if m := rxSentLinkPath.FindStringSubmatch(rawURL); len(m) == 2 {
		var one int
		return database.SQL().QueryRowContext(ctx, `SELECT 1 FROM sentencias WHERE id = ? LIMIT 1`, m[1]).Scan(&one) == nil
	}
	if m := rxJurisLinkPath.FindStringSubmatch(rawURL); len(m) == 2 {
		var one int
		return database.SQL().QueryRowContext(ctx, `SELECT 1 FROM jurisprudencia_notas WHERE id = ? LIMIT 1`, m[1]).Scan(&one) == nil
	}
	return false
}

// GenerateFollowUps builds up to 3 contextual follow-up prompt chips without an extra LLM call.
func GenerateFollowUps(mode string, sources []SourceRef) []string {
	hasArt := false
	hasJuris := false
	firstArt := ""
	for _, s := range sources {
		if s.Kind == "articulo" && !hasArt {
			hasArt = true
			firstArt = s.Label
		}
		if s.Kind == "juris" || s.Kind == "sentencia" {
			hasJuris = true
		}
	}

	var out []string
	if hasArt {
		if firstArt != "" && len([]rune(firstArt)) <= 42 {
			out = append(out, fmt.Sprintf("¿Qué concordancias o reformas tiene %s?", firstArt))
		} else {
			out = append(out, "Comprobar concordancias y reformas anteriores")
		}
	}
	if !hasJuris {
		out = append(out, "Buscar jurisprudencia o sentencias aplicables")
	}
	if mode != "redactor" {
		out = append(out, "Redactar un escrito o cláusula práctica sobre esto")
	} else {
		out = append(out, "Revisar plazos procesales y posibles excepciones")
	}
	if len(out) > 3 {
		out = out[:3]
	}
	return out
}

// SuggestChatTitle produces a concise, readable conversation title from the first user prompt.
func SuggestChatTitle(msg string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(msg)), " ")
	clean = strings.TrimLeft(clean, "¿?¡! ")
	if clean == "" {
		return "Nueva consulta"
	}
	if len([]rune(clean)) <= 48 {
		return clean
	}
	r := []rune(clean)
	cut := string(r[:48])
	if sp := strings.LastIndex(cut, " "); sp > 20 {
		cut = cut[:sp]
	}
	return strings.TrimRight(cut, " ,.;:¿?") + "…"
}

// extractiveSummaryFallback preserves key turns/citations when LLM summarization fails.
func extractiveSummaryFallback(prev string, older []HistoryTurn) string {
	var sb strings.Builder
	if strings.TrimSpace(prev) != "" {
		sb.WriteString(truncateRunes(strings.TrimSpace(prev), 800))
		sb.WriteString("\n")
	}
	for _, h := range older {
		if strings.EqualFold(h.Role, "user") {
			sb.WriteString("- Consulta: ")
			sb.WriteString(truncateRunes(strings.TrimSpace(h.Content), 180))
			sb.WriteString("\n")
		}
	}
	return truncateRunes(strings.TrimSpace(sb.String()), 1800)
}

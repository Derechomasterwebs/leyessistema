package boe

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	OrdinalLatino = `(?:bis|ter|qu[aá]ter|quinquies|sexies|septies|octies|novies|decies|undecies|duodecies|terdecies|quaterdecies)`
)

var (
	RxArticuloInicio = regexp.MustCompile(`(?i)^(?:art[íi]culos?|arts?\.?)\b`)
	RxDerogado       = regexp.MustCompile(`(?i)\b(?:derogad[oa]s?|suprimid[oa]s?|sin\s+contenido|anulad[oa]s?|declarad[oa]s?\s+inconstitucional(?:es)?|dejado\s+sin\s+efecto)\b`)
	RxSlugArt        = regexp.MustCompile(`(?i)(?:art[íi]culo|art\.?)\s+(\d+(?:\s+` + OrdinalLatino + `(?:\s+(?:[a-z]|\d+)(?:\s*[\.\-–—:\(\[]|\s*$))?|\s+[a-z](?:\s*[\.\-–—:\(\[]|\s*$))?)`)
	RxGroupedArts    = regexp.MustCompile(`(?i)^(?:art[íi]culos|arts\.?)\s+([\d\s,yal]+?)(?:\s*(?:[\.\(\[\-–—:]|derogad|suprimid|sin\s+contenido|anulad)|\s*$)`)
	RxHasGroupSep    = regexp.MustCompile(`(?i)\b(?:a|al|y)\b|,`)
	RxGroupRange     = regexp.MustCompile(`(?i)^(\d+)\s+(?:a|al)\s+(\d+)$`)
	RxGroupSplit     = regexp.MustCompile(`(?i)\s*,\s*|\s+y\s+`)
	RxParensContent  = regexp.MustCompile(`\(([^)]+)\)`)
	RxSpaces         = regexp.MustCompile(`\s+`)
	RxNonAlnum       = regexp.MustCompile(`[^a-zA-Z0-9]+`)
	RxDigits         = regexp.MustCompile(`\d+`)
	RxNumAnio        = regexp.MustCompile(`\b(\d{1,4}/\d{4})\b`)
	RxSiglaParens    = regexp.MustCompile(`\(([A-ZÁÉÍÓÚÑ]{2,12})\)`)
	RxModificadora   = regexp.MustCompile(`(?i)(?:\bpor la que se modifica|\bpor el que se modifica|\bde modificaci[oó]n de|\bde reforma de|\bcorrecci[oó]n de errores|\bpor la que se actualiza|\bpor el que se actualiza)`)
)

// ExcludedRangoPrefixes mirrors 00_radar_catalogo.py & 04_garbage_collector.py.
var ExcludedRangoPrefixes = []string{
	"orden",
	"resolucion",
	"circular",
	"instruccion",
	"acuerdo",
	"convenio",
	"correccion",
	"anuncio",
}

// PalabrasNotaMod identifies substantive legislative modification notes.
var PalabrasNotaMod = []string{
	"modifica", "añade", "redacción", "deroga", "suprime",
	"renumera", "anula", "inconstitucional", "corrección de errores",
}

// AliasTroncales preserves core canonical abbreviations from 06_seo_y_buscador.py.
var AliasTroncales = map[string][]string{
	"BOE-A-1978-31229": {"ce", "constitucion", "constitucion espanola"},
	"BOE-A-1889-4763":  {"cc", "codigo civil"},
	"BOE-A-1995-25444": {"cp", "codigo penal", "lo 10/1995"},
	"BOE-A-2000-323":   {"lec", "enjuiciamiento civil", "ley 1/2000"},
	"BOE-A-1882-6036":  {"lecrim", "lcrim", "enjuiciamiento criminal"},
	"BOE-A-1985-12666": {"lopj", "poder judicial", "lo 6/1985"},
	"BOE-A-1998-16718": {"ljca", "contencioso", "contencioso administrativo", "ley 29/1998"},
	"BOE-A-2011-15936": {"lrjs", "jurisdiccion social", "ley 36/2011"},
	"BOE-A-2015-10565": {"lpacap", "lpac", "procedimiento administrativo", "ley 39/2015"},
	"BOE-A-2015-10566": {"lrjsp", "regimen juridico sector publico", "ley 40/2015"},
	"BOE-A-2015-11430": {"et", "estatuto trabajadores", "estatuto de los trabajadores"},
	"BOE-A-2003-23186": {"lgt", "ley general tributaria", "ley 58/2003"},
	"BOE-A-2017-12902": {"lcsp", "contratos sector publico", "ley 9/2017"},
	"BOE-A-2018-16673": {"lopdgdd", "lopd", "proteccion datos", "lo 3/2018"},
	"BOE-A-2020-4859":  {"trlc", "ley concursal", "concursal"},
	"BOE-A-1994-26003": {"lau", "arrendamientos urbanos", "ley 29/1994"},
	"BOE-A-1960-10906": {"lph", "propiedad horizontal", "ley 49/1960"},
	"BOE-A-2010-10544": {"lsc", "sociedades de capital"},
	"BOE-A-2007-20555": {"trlgdcu", "lgdcu", "consumidores y usuarios"},
	"BOE-A-2015-11724": {"trlgss", "lgss", "seguridad social"},
	"BOE-A-2015-11722": {"trebep", "ebep", "empleado publico"},
	"BOE-A-1979-23709": {"lotc", "tribunal constitucional", "lo 2/1979"},
	"BOE-A-1985-11672": {"loreg", "regimen electoral", "lo 5/1985"},
	"BOE-A-1979-23708": {"logp", "general penitenciaria", "lo 1/1979"},
}

// CodigosDestacados are shown on the home page by default.
var CodigosDestacados = []string{
	"BOE-A-1978-31229",
	"BOE-A-1889-4763",
	"BOE-A-1995-25444",
	"BOE-A-2000-323",
	"BOE-A-1882-6036",
	"BOE-A-2015-10565",
	"BOE-A-2015-10566",
	"BOE-A-2015-11430",
}

// StripAccents removes combining diacritics and lowercases the input.
func StripAccents(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case 'á', 'à', 'ä', 'â', 'Á', 'À', 'Ä', 'Â':
			b.WriteRune('a')
		case 'é', 'è', 'ë', 'ê', 'É', 'È', 'Ë', 'Ê':
			b.WriteRune('e')
		case 'í', 'ì', 'ï', 'î', 'Í', 'Ì', 'Ï', 'Î':
			b.WriteRune('i')
		case 'ó', 'ò', 'ö', 'ô', 'Ó', 'Ò', 'Ö', 'Ô':
			b.WriteRune('o')
		case 'ú', 'ù', 'ü', 'û', 'Ú', 'Ù', 'Ü', 'Û':
			b.WriteRune('u')
		case 'ñ', 'Ñ':
			b.WriteRune('n')
		case 'ç', 'Ç':
			b.WriteRune('c')
		default:
			if !unicode.Is(unicode.Mn, r) {
				b.WriteRune(unicode.ToLower(r))
			}
		}
	}
	return b.String()
}

// NormalizeToken strips accents and keeps only lowercase ASCII alphanumerics.
func NormalizeToken(s string) string {
	noAcc := StripAccents(s)
	var b strings.Builder
	b.Grow(len(noAcc))
	for _, r := range noAcc {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Slugify produces a lowercase hyphen-separated ASCII slug.
func Slugify(s string) string {
	noAcc := StripAccents(s)
	slug := RxNonAlnum.ReplaceAllString(noAcc, "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return "item"
	}
	return slug
}

// SlugArticulo extracts canonical art-N (plus optional ordinal/letter) slugs.
func SlugArticulo(encabezado string) string {
	if m := RxSlugArt.FindStringSubmatch(encabezado); len(m) > 1 {
		return "art-" + Slugify(m[1])
	}
	s := Slugify(strings.TrimRight(strings.TrimSpace(encabezado), "."))
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

// ExtraerNumerosAgrupados expands headings like "Artículos 10 al 15."
func ExtraerNumerosAgrupados(titulo string) []int {
	m := RxGroupedArts.FindStringSubmatch(titulo)
	if len(m) < 2 {
		return nil
	}
	expr := strings.TrimSpace(m[1])
	if !RxHasGroupSep.MatchString(expr) {
		return nil
	}
	var nums []int
	for _, part := range RxGroupSplit.Split(expr, -1) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if rm := RxGroupRange.FindStringSubmatch(part); len(rm) == 3 {
			ini, _ := strconv.Atoi(rm[1])
			fin, _ := strconv.Atoi(rm[2])
			if ini <= fin && (fin-ini) <= 300 {
				for i := ini; i <= fin; i++ {
					nums = append(nums, i)
				}
			} else {
				return nil
			}
		} else if n, err := strconv.Atoi(part); err == nil {
			nums = append(nums, n)
		} else {
			return nil
		}
	}
	if len(nums) > 1 {
		return nums
	}
	return nil
}

// IsExcludedRango checks whether the legal rank is excluded from ingestion.
func IsExcludedRango(rango string) bool {
	norm := strings.TrimSpace(StripAccents(rango))
	if norm == "" {
		return false
	}
	for _, pref := range ExcludedRangoPrefixes {
		if strings.HasPrefix(norm, pref) {
			return true
		}
	}
	return false
}

// FormatDateISO normalizes YYYYMMDD, YYYYMMDDTHHMMSSZ or YYYY-MM-DD to YYYY-MM-DD.
func FormatDateISO(raw string) string {
	v := strings.TrimSpace(raw)
	if len(v) >= 8 && isAllDigits(v[:8]) {
		return v[:4] + "-" + v[4:6] + "-" + v[6:8]
	}
	if len(v) >= 10 && v[4] == '-' && v[7] == '-' {
		return v[:10]
	}
	return ""
}

// FormatDateHuman formats YYYYMMDD / YYYY-MM-DD as DD/MM/YYYY.
func FormatDateHuman(raw string) string {
	iso := FormatDateISO(raw)
	if iso == "" {
		return raw
	}
	return iso[8:10] + "/" + iso[5:7] + "/" + iso[0:4]
}

// OlderThanYears checks if a BOE date string is strictly older than years relative to ref.
func OlderThanYears(fechaStr string, ref time.Time, years int) bool {
	digits := strings.Join(RxDigits.FindAllString(fechaStr, -1), "")
	if len(digits) < 8 {
		return false
	}
	dt, err := time.Parse("20060102", digits[:8])
	if err != nil {
		return false
	}
	return ref.UTC().Sub(dt).Hours()/24 > float64(years)*365.25
}

// HashText returns SHA-256 of whitespace-normalized text.
func HashText(s string) string {
	norm := strings.TrimSpace(RxSpaces.ReplaceAllString(s, " "))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

// IsDerogadoText detects repealed/empty article headings or short bodies.
func IsDerogadoText(titulo, cuerpo string) bool {
	if RxDerogado.MatchString(titulo) {
		return true
	}
	if len(cuerpo) <= 120 && RxDerogado.MatchString(cuerpo) {
		return true
	}
	return false
}

// DefaultDerogadoText extracts the parenthetical repeal reason when present.
func DefaultDerogadoText(titulo string) string {
	if m := RxParensContent.FindStringSubmatch(titulo); len(m) > 1 && RxDerogado.MatchString(m[1]) {
		return "(" + strings.TrimSpace(m[1]) + ")"
	}
	return "(Derogado)"
}

// CalcRelevanciaYAlias computes relevance (1-5) and auto-extracted aliases.
func CalcRelevanciaYAlias(idBoe, titulo, rango, ambito, estatusDerog, vigAgotada string) (int, []string) {
	rangoLow := strings.ToLower(rango)
	ambitoLow := strings.ToLower(ambito)
	esDerogada := estatusDerog == "S" || vigAgotada == "S"

	var rel int
	if _, ok := AliasTroncales[idBoe]; ok {
		rel = 5
	} else if RxModificadora.MatchString(titulo) {
		rel = 1
	} else {
		esEstatal := strings.Contains(ambitoLow, "estatal")
		titLow := strings.ToLower(titulo)
		if strings.Contains(rangoLow, "constitución") ||
			strings.HasPrefix(titLow, "código ") ||
			strings.HasPrefix(titLow, "estatuto ") ||
			strings.HasPrefix(titLow, "ley de enjuiciamiento") {
			if esEstatal {
				rel = 4
			} else {
				rel = 3
			}
		} else if strings.Contains(rangoLow, "ley orgánica") || rangoLow == "ley" || strings.Contains(rangoLow, "real decreto legislativo") {
			if esEstatal {
				rel = 3
			} else {
				rel = 2
			}
		} else {
			rel = 2
		}
		if esDerogada && rel > 1 {
			rel--
		}
	}

	seen := map[string]bool{}
	var aliases []string
	add := func(v string) {
		clean := strings.TrimSpace(strings.ToLower(v))
		if len(clean) >= 2 && !seen[clean] {
			seen[clean] = true
			aliases = append(aliases, clean)
		}
	}

	for _, a := range AliasTroncales[idBoe] {
		add(a)
	}
	for _, m := range RxNumAnio.FindAllStringSubmatch(titulo, -1) {
		add(m[1])
	}
	for _, m := range RxSiglaParens.FindAllStringSubmatch(titulo, -1) {
		add(NormalizeToken(m[1]))
	}
	return rel, aliases
}

// TablaAMarkdown renders normalized rows as a GitHub-flavored Markdown table.
func TablaAMarkdown(rows [][]string) string {
	var clean [][]string
	maxCols := 0
	for _, r := range rows {
		nonEmpty := false
		cr := make([]string, len(r))
		for i, c := range r {
			val := strings.ReplaceAll(strings.TrimSpace(c), "|", `\|`)
			cr[i] = val
			if val != "" {
				nonEmpty = true
			}
		}
		if nonEmpty {
			clean = append(clean, cr)
			if len(cr) > maxCols {
				maxCols = len(cr)
			}
		}
	}
	if len(clean) == 0 || maxCols == 0 {
		return ""
	}
	norm := make([][]string, len(clean))
	for i, r := range clean {
		nr := make([]string, maxCols)
		copy(nr, r)
		norm[i] = nr
	}
	sep := make([]string, maxCols)
	for i := range sep {
		sep[i] = "---"
	}
	var sb strings.Builder
	sb.WriteString("| " + strings.Join(norm[0], " | ") + " |\n")
	sb.WriteString("| " + strings.Join(sep, " | ") + " |")
	for _, r := range norm[1:] {
		sb.WriteString("\n| " + strings.Join(r, " | ") + " |")
	}
	return sb.String()
}

// RenderMarkdownToHTML converts legal article Markdown into safe HTML (skipping
// the leading H1 article heading, matching the legacy reader).
func RenderMarkdownToHTML(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var out strings.Builder
	inList := false
	var tableRows [][]string

	flushList := func() {
		if inList {
			out.WriteString("</ul>\n")
			inList = false
		}
	}
	flushTable := func() {
		if len(tableRows) == 0 {
			return
		}
		out.WriteString("<table><thead><tr>")
		for _, c := range tableRows[0] {
			out.WriteString("<th>" + html.EscapeString(c) + "</th>")
		}
		out.WriteString("</tr></thead><tbody>")
		for i := 2; i < len(tableRows); i++ {
			out.WriteString("<tr>")
			for _, c := range tableRows[i] {
				out.WriteString("<td>" + html.EscapeString(c) + "</td>")
			}
			out.WriteString("</tr>")
		}
		out.WriteString("</tbody></table>\n")
		tableRows = nil
	}

	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			flushList()
			flushTable()
			continue
		}
		if i == 0 && strings.HasPrefix(line, "# ") {
			continue
		}
		if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") {
			flushList()
			inner := line[1 : len(line)-1]
			parts := strings.Split(inner, "|")
			row := make([]string, len(parts))
			for j, p := range parts {
				row[j] = strings.TrimSpace(p)
			}
			tableRows = append(tableRows, row)
			continue
		}
		flushTable()

		if strings.HasPrefix(line, "- ") {
			if !inList {
				out.WriteString("<ul>\n")
				inList = true
			}
			out.WriteString("<li>" + html.EscapeString(strings.TrimPrefix(line, "- ")) + "</li>\n")
			continue
		}
		flushList()

		switch {
		case strings.HasPrefix(line, "### "):
			out.WriteString("<h4>" + html.EscapeString(strings.TrimPrefix(line, "### ")) + "</h4>\n")
		case strings.HasPrefix(line, "## "):
			out.WriteString("<h3>" + html.EscapeString(strings.TrimPrefix(line, "## ")) + "</h3>\n")
		case strings.HasPrefix(line, "> "):
			out.WriteString("<blockquote>" + html.EscapeString(strings.TrimPrefix(line, "> ")) + "</blockquote>\n")
		case line == "---":
			out.WriteString("<hr>\n")
		default:
			out.WriteString("<p>" + html.EscapeString(line) + "</p>\n")
		}
	}
	flushList()
	flushTable()
	return strings.TrimSpace(out.String())
}

// RenderJurisMarkdownToHTML converts Supreme Court chronicle Markdown into HTML
// supporting inline `code`, **bold**, and *italic*.
func RenderJurisMarkdownToHTML(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var out strings.Builder
	inList := false

	flushList := func() {
		if inList {
			out.WriteString("</ul>\n")
			inList = false
		}
	}

	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			flushList()
			continue
		}
		if i == 0 && strings.HasPrefix(line, "# ") {
			continue
		}
		if strings.HasPrefix(line, "- ") {
			if !inList {
				out.WriteString("<ul>\n")
				inList = true
			}
			out.WriteString("<li>" + renderInlineMD(strings.TrimPrefix(line, "- ")) + "</li>\n")
			continue
		}
		flushList()

		switch {
		case strings.HasPrefix(line, "### "):
			out.WriteString("<h4>" + renderInlineMD(strings.TrimPrefix(line, "### ")) + "</h4>\n")
		case strings.HasPrefix(line, "## "):
			out.WriteString("<h3>" + renderInlineMD(strings.TrimPrefix(line, "## ")) + "</h3>\n")
		case strings.HasPrefix(line, "> "):
			out.WriteString("<blockquote>" + renderInlineMD(strings.TrimPrefix(line, "> ")) + "</blockquote>\n")
		case line == "---":
			out.WriteString("<hr>\n")
		default:
			out.WriteString("<p>" + renderInlineMD(line) + "</p>\n")
		}
	}
	flushList()
	return strings.TrimSpace(out.String())
}

var (
	rxInlineCode = regexp.MustCompile("`([^`\n]+)`")
	rxInlineBold = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	rxInlineItal = regexp.MustCompile(`(^|[\s(])\*([^*\n]+)\*`)
)

func renderInlineMD(s string) string {
	e := html.EscapeString(s)
	e = rxInlineCode.ReplaceAllString(e, "<code>$1</code>")
	e = rxInlineBold.ReplaceAllString(e, "<strong>$1</strong>")
	e = rxInlineItal.ReplaceAllString(e, "$1<em>$2</em>")
	return e
}

// PlainTextForSearch strips Markdown headings/table borders for FTS5 indexing.
func PlainTextForSearch(md string) string {
	lines := strings.Split(md, "\n")
	var out []string
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if i == 0 && strings.HasPrefix(t, "# ") {
			continue
		}
		if t == "" || t == "---" {
			continue
		}
		t = strings.ReplaceAll(t, "|", " ")
		t = strings.TrimPrefix(t, "- ")
		t = strings.TrimPrefix(t, "> ")
		out = append(out, t)
	}
	return strings.TrimSpace(RxSpaces.ReplaceAllString(strings.Join(out, " "), " "))
}

// ResumirRangoArticulos builds a concise article range label for a block.
func ResumirRangoArticulos(slugs []string) string {
	if len(slugs) == 0 {
		return ""
	}
	var numerados []string
	for _, id := range slugs {
		if strings.HasPrefix(strings.ToLower(id), "art-") && len(id) > 4 && id[4] >= '0' && id[4] <= '9' {
			numerados = append(numerados, strings.ReplaceAll(id[4:], "-", " "))
		}
	}
	if len(numerados) == 1 {
		return "Art. " + numerados[0]
	}
	if len(numerados) > 1 {
		first := numerados[0]
		last := numerados[len(numerados)-1]
		if first == last {
			return fmt.Sprintf("Art. %s (%d)", first, len(slugs))
		}
		return fmt.Sprintf("Arts. %s a %s · %d arts.", first, last, len(slugs))
	}
	if len(slugs) == 1 {
		return "1 precepto"
	}
	return fmt.Sprintf("%d preceptos", len(slugs))
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

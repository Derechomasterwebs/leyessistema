package plazos

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ParsedCalendar holds the metadata, extracted holidays, notes, and validation outcome for a BOE XML resolution.
type ParsedCalendar struct {
	Year              int
	Tipo              string // TipoDiasInhabilesAGE | TipoFiestasLaborales
	BOEID             string
	URLBOE            string
	Titulo            string
	FechaPublicacion  string
	Holidays          []Holiday
	Notas             []string
	Valid             bool
	ResumenValidacion string
}

var (
	rxYearInTitle = regexp.MustCompile(`\b(20\d{2})\b`)
	rxDayPrefix   = regexp.MustCompile(`(?i)^\s*D[ií]a\s+(\d{1,2})\s*[:.]\s*(.+)$`)
	rxDateLong    = regexp.MustCompile(`(?i)\b(\d{1,2})\s+de\s+(enero|febrero|marzo|abril|mayo|junio|julio|agosto|septiembre|setiembre|octubre|noviembre|diciembre)\b`)
	rxMonthHeader = regexp.MustCompile(`(?i)^\s*(enero|febrero|marzo|abril|mayo|junio|julio|agosto|septiembre|setiembre|octubre|noviembre|diciembre)\s*[:.]?\s*(.*)$`)
)

var monthMap = map[string]time.Month{
	"enero":      time.January,
	"febrero":    time.February,
	"marzo":      time.March,
	"abril":      time.April,
	"mayo":       time.May,
	"junio":      time.June,
	"julio":      time.July,
	"agosto":     time.August,
	"septiembre": time.September,
	"setiembre":  time.September,
	"octubre":    time.October,
	"noviembre":  time.November,
	"diciembre":  time.December,
}

type boeDocXML struct {
	Metadatos struct {
		Identificador    string `xml:"identificador"`
		Titulo           string `xml:"titulo"`
		FechaPublicacion string `xml:"fecha_publicacion"`
		URLHTML          string `xml:"url_html"`
	} `xml:"metadatos"`
	Texto struct {
		Raw []byte `xml:",innerxml"`
	} `xml:"texto"`
}

// ParseBOECalendarXML parses an official BOE diario_boe XML document for either:
// - "calendario de días inhábiles" (Secretaría de Estado de Función Pública)
// - "relación de fiestas laborales" (Dirección General de Trabajo)
func ParseBOECalendarXML(rawXML []byte, fallbackID string) (ParsedCalendar, error) {
	var doc boeDocXML
	if err := xml.Unmarshal(rawXML, &doc); err != nil {
		return ParsedCalendar{}, fmt.Errorf("parse boe xml: %w", err)
	}
	id := strings.ToUpper(strings.TrimSpace(doc.Metadatos.Identificador))
	if id == "" {
		id = strings.ToUpper(strings.TrimSpace(fallbackID))
	}
	titulo := normalizeSpaces(doc.Metadatos.Titulo)
	tipo := detectResolutionTipo(titulo)
	if tipo == "" {
		return ParsedCalendar{}, fmt.Errorf("el documento %s no parece ser un calendario de días inhábiles ni de fiestas laborales (%q)", id, titulo)
	}
	year := detectYear(titulo)
	if year == 0 {
		return ParsedCalendar{}, fmt.Errorf("no se pudo determinar el año objetivo en %s (%q)", id, titulo)
	}

	urlBOE := strings.TrimSpace(doc.Metadatos.URLHTML)
	if !strings.HasPrefix(urlBOE, "https://www.boe.es/") && !strings.HasPrefix(urlBOE, "http://www.boe.es/") {
		urlBOE = ""
	}
	if strings.HasPrefix(urlBOE, "http://www.boe.es/") {
		urlBOE = "https://" + strings.TrimPrefix(urlBOE, "http://")
	}
	if urlBOE == "" && id != "" {
		urlBOE = "https://www.boe.es/diario_boe/txt.php?id=" + id
	}
	fechaPub := normalizeBOECompactDate(doc.Metadatos.FechaPublicacion)

	lines := extractTextLines(doc.Texto.Raw)
	var holidays []Holiday
	var notas []string
	if tipo == TipoDiasInhabilesAGE {
		holidays, notas = parseDiasInhabilesLines(lines, year, id)
	} else {
		holidays, notas = parseFiestasLaboralesLines(lines, year, id)
	}

	// Deduplicate holidays cleanly.
	holidays = dedupHolidays(holidays)
	valid, summary := ValidateParsedCalendar(year, tipo, holidays)

	return ParsedCalendar{
		Year:              year,
		Tipo:              tipo,
		BOEID:             id,
		URLBOE:            urlBOE,
		Titulo:            titulo,
		FechaPublicacion:  fechaPub,
		Holidays:          holidays,
		Notas:             notas,
		Valid:             valid,
		ResumenValidacion: summary,
	}, nil
}

func detectResolutionTipo(titulo string) string {
	tl := strings.ToLower(titulo)
	if strings.Contains(tl, "corrección de errores") || strings.Contains(tl, "correccion de errores") {
		if strings.Contains(tl, "días inhábiles") || strings.Contains(tl, "dias inhabiles") {
			return TipoDiasInhabilesAGE
		}
		if strings.Contains(tl, "fiestas laborales") {
			return TipoFiestasLaborales
		}
	}
	if strings.Contains(tl, "calendario de días inhábiles") || strings.Contains(tl, "calendario de dias inhabiles") {
		if strings.Contains(tl, "administración general del estado") || strings.Contains(tl, "administracion general del estado") {
			return TipoDiasInhabilesAGE
		}
	}
	if strings.Contains(tl, "fiestas laborales") {
		return TipoFiestasLaborales
	}
	return ""
}

func detectYear(titulo string) int {
	// Usually "... para el año 2027" is the last year mentioned in the title.
	matches := rxYearInTitle.FindAllString(titulo, -1)
	if len(matches) == 0 {
		return 0
	}
	y, _ := strconv.Atoi(matches[len(matches)-1])
	return y
}

func normalizeBOECompactDate(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 8 {
		return s[:4] + "-" + s[4:6] + "-" + s[6:8]
	}
	return s
}

func normalizeSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// extractTextLines flattens BOE XML paragraphs/table rows into clean lines.
func extractTextLines(innerXML []byte) []string {
	dec := xml.NewDecoder(bytes.NewReader(append([]byte("<root>"), append(innerXML, []byte("</root>")...)...)))
	var lines []string
	var cur strings.Builder
	flush := func() {
		t := normalizeSpaces(cur.String())
		if t != "" {
			lines = append(lines, t)
		}
		cur.Reset()
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch strings.ToLower(el.Name.Local) {
			case "p", "tr", "br", "li", "h1", "h2", "h3", "h4":
				flush()
			}
		case xml.EndElement:
			switch strings.ToLower(el.Name.Local) {
			case "p", "tr", "li", "h1", "h2", "h3", "h4":
				flush()
			case "td", "th":
				cur.WriteString(" | ")
			}
		case xml.CharData:
			cur.Write(el)
		}
	}
	flush()
	return lines
}

func parseDiasInhabilesLines(lines []string, year int, boeID string) ([]Holiday, []string) {
	var out []Holiday
	var notas []string
	var curMonth time.Month
	inNotas := false

	for _, line := range lines {
		ll := strings.ToLower(line)
		if strings.HasPrefix(ll, "notas aclaratorias") || strings.HasPrefix(ll, "nota:") {
			inNotas = true
			continue
		}
		if inNotas {
			if len(line) > 20 && (strings.Contains(ll, "canarias") || strings.Contains(ll, "arán") || strings.Contains(ll, "aran") || strings.Contains(ll, "isla")) {
				notas = append(notas, line)
			}
			continue
		}

		if m := rxMonthHeader.FindStringSubmatch(line); len(m) == 3 {
			if mm, ok := monthMap[strings.ToLower(m[1])]; ok {
				curMonth = mm
			}
			if strings.Contains(strings.ToLower(m[2]), "día ") || strings.Contains(strings.ToLower(m[2]), "dia ") {
				line = m[2]
			} else {
				continue
			}
		}

		if curMonth == 0 {
			continue
		}

		if dm := rxDayPrefix.FindStringSubmatch(line); len(dm) == 3 {
			dayNum, err := strconv.Atoi(dm[1])
			if err != nil || dayNum < 1 || dayNum > 31 {
				continue
			}
			d := time.Date(year, curMonth, dayNum, 0, 0, 0, 0, time.UTC)
			if d.Month() != curMonth {
				continue
			}
			desc := strings.TrimSpace(dm[2])
			descLower := strings.ToLower(desc)
			fk := dateKey(d)

			if strings.Contains(descLower, "todo el territorio nacional") {
				out = append(out, Holiday{
					Year:        year,
					Fecha:       fk,
					Ambito:      "nacional",
					Motivo:      "Inhábil nacional (AGE)",
					FuenteBOEID: boeID,
				})
				continue
			}

			regions := detectRegionsInText(descLower)
			for _, code := range regions {
				out = append(out, Holiday{
					Year:        year,
					Fecha:       fk,
					Ambito:      "autonomico",
					CCAA:        code,
					Motivo:      "Inhábil autonómico (" + CCAAName(code) + ")",
					FuenteBOEID: boeID,
				})
			}
		}
	}
	return out, notas
}

// parseFiestasLaboralesLines parses the Dirección General de Trabajo annual resolution.
// Handles both table cells separated by " | " and prose lines mentioning a date + regions.
func parseFiestasLaboralesLines(lines []string, year int, boeID string) ([]Holiday, []string) {
	var out []Holiday
	var notas []string

	for _, line := range lines {
		ll := strings.ToLower(line)
		if strings.Contains(ll, "canarias") && strings.Contains(ll, "isla") {
			notas = append(notas, line)
		}
		if strings.Contains(ll, "arán") || strings.Contains(ll, "aran") {
			notas = append(notas, line)
		}

		dm := rxDateLong.FindStringSubmatch(ll)
		if len(dm) != 3 {
			continue
		}
		dayNum, err := strconv.Atoi(dm[1])
		if err != nil || dayNum < 1 || dayNum > 31 {
			continue
		}
		mm, ok := monthMap[dm[2]]
		if !ok {
			continue
		}
		d := time.Date(year, mm, dayNum, 0, 0, 0, 0, time.UTC)
		if d.Month() != mm {
			continue
		}
		fk := dateKey(d)

		// Split by pipe when coming from a BOE table row to extract the holiday name cleanly.
		motivo := extractHolidayMotivo(line)
		if strings.Contains(ll, "nacional") && !strings.Contains(ll, "sustitu") && !strings.Contains(ll, "optad") {
			out = append(out, Holiday{
				Year:        year,
				Fecha:       fk,
				Ambito:      "nacional",
				Motivo:      motivo,
				FuenteBOEID: boeID,
			})
			continue
		}

		regions := detectRegionsInText(ll)
		if len(regions) > 0 {
			for _, code := range regions {
				out = append(out, Holiday{
					Year:        year,
					Fecha:       fk,
					Ambito:      "autonomico",
					CCAA:        code,
					Motivo:      motivo,
					FuenteBOEID: boeID,
				})
			}
		}
	}
	return out, notas
}

func extractHolidayMotivo(line string) string {
	if parts := strings.Split(line, "|"); len(parts) >= 2 {
		for _, p := range parts[1:] {
			t := strings.TrimSpace(p)
			if t != "" && len(t) <= 80 {
				return t
			}
		}
	}
	t := strings.TrimSpace(line)
	if len(t) > 90 {
		return t[:90] + "…"
	}
	return t
}

var regionMatchers = []struct {
	code     string
	patterns []string
}{
	{"andalucia", []string{"andalucía", "andalucia"}},
	{"aragon", []string{"aragón", "aragon"}},
	{"asturias", []string{"asturias"}},
	{"balears", []string{"illes balears", "islas baleares", "baleares"}},
	{"canarias", []string{"canarias"}},
	{"cantabria", []string{"cantabria"}},
	{"castilla-la mancha", []string{"castilla-la mancha", "castilla la mancha"}},
	{"castilla y leon", []string{"castilla y león", "castilla y leon"}},
	{"cataluna", []string{"cataluña", "catalunya", "cataluna"}},
	{"valenciana", []string{"comunitat valenciana", "comunidad valenciana", "valenciana"}},
	{"extremadura", []string{"extremadura"}},
	{"galicia", []string{"galicia"}},
	{"la rioja", []string{"la rioja"}},
	{"madrid", []string{"comunidad de madrid", "madrid"}},
	{"murcia", []string{"región de murcia", "region de murcia", "murcia"}},
	{"navarra", []string{"navarra"}},
	{"pais vasco", []string{"país vasco", "pais vasco", "euskadi"}},
	{"ceuta", []string{"ceuta"}},
	{"melilla", []string{"melilla"}},
}

func detectRegionsInText(lower string) []string {
	var found []string
	seen := map[string]bool{}
	for _, rm := range regionMatchers {
		for _, p := range rm.patterns {
			if strings.Contains(lower, p) && !seen[rm.code] {
				seen[rm.code] = true
				found = append(found, rm.code)
				break
			}
		}
	}
	return found
}

func dedupHolidays(in []Holiday) []Holiday {
	seen := map[string]Holiday{}
	for _, h := range in {
		k := h.Fecha + "|" + h.Ambito + "|" + h.CCAA
		if prev, ok := seen[k]; ok {
			// Prefer a more descriptive motivo if available.
			if len(h.Motivo) > len(prev.Motivo) {
				seen[k] = h
			}
			continue
		}
		seen[k] = h
	}
	out := make([]Holiday, 0, len(seen))
	for _, h := range seen {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Fecha != out[j].Fecha {
			return out[i].Fecha < out[j].Fecha
		}
		if out[i].Ambito != out[j].Ambito {
			return out[i].Ambito < out[j].Ambito
		}
		return out[i].CCAA < out[j].CCAA
	})
	return out
}

// ValidateParsedCalendar runs safety invariants before allowing automatic activation.
func ValidateParsedCalendar(year int, tipo string, holidays []Holiday) (bool, string) {
	if len(holidays) == 0 {
		return false, "sin festivos extraídos (el formato XML puede haber cambiado)"
	}

	natDates := map[string]bool{}
	regCounts := map[string]int{}
	for _, h := range holidays {
		if h.Ambito == "nacional" {
			natDates[h.Fecha] = true
		} else if h.Ambito == "autonomico" && h.CCAA != "" {
			regCounts[h.CCAA]++
		}
	}

	// Permanent Spanish national holidays (checked only when they do not fall on a Sunday).
	fixed := []struct {
		m time.Month
		d int
	}{
		{time.January, 1},
		{time.January, 6},
		{time.May, 1},
		{time.August, 15},
		{time.October, 12},
		{time.November, 1},
		{time.December, 6},
		{time.December, 8},
		{time.December, 25},
	}

	var missingNat []string
	for _, f := range fixed {
		dt := time.Date(year, f.m, f.d, 0, 0, 0, 0, time.UTC)
		if dt.Weekday() == time.Sunday {
			continue
		}
		// Some regions may move Jan 6 or Dec 25 rarely, so we check national presence for dias_inhabiles_age.
		if tipo == TipoDiasInhabilesAGE && !natDates[dateKey(dt)] {
			// Also allow if it appears on most regions (substituted case)
			cnt := 0
			for _, h := range holidays {
				if h.Fecha == dateKey(dt) {
					cnt++
				}
			}
			if cnt < 10 {
				missingNat = append(missingNat, dateKey(dt))
			}
		}
	}

	var badRegions []string
	if tipo == TipoDiasInhabilesAGE {
		for _, info := range CCAAList {
			total := len(natDates) + regCounts[info.Code]
			if total < 8 || total > 20 {
				badRegions = append(badRegions, fmt.Sprintf("%s=%d", info.Code, total))
			}
		}
	}

	if len(missingNat) > 0 {
		return false, fmt.Sprintf("faltan festivos nacionales fijos (%s); requiere revisión manual", strings.Join(missingNat, ", "))
	}
	if len(badRegions) > 0 {
		return false, fmt.Sprintf("recuento anómalo por CCAA (%s); requiere revisión manual", strings.Join(badRegions, ", "))
	}
	if tipo == TipoDiasInhabilesAGE {
		return true, fmt.Sprintf("OK: %d nacionales, %d registros totales en 19 regiones", len(natDates), len(holidays))
	}
	return true, fmt.Sprintf("OK (contraste): %d registros extraídos", len(holidays))
}

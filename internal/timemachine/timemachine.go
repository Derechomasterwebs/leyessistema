package timemachine

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
)

var rxDerogadoBody = regexp.MustCompile(`(?i)\((?:derogad|suprimid|sin contenido|anulad)`)

// VersionRow mirrors a row from articulo_versiones ordered newest -> oldest.
type VersionRow struct {
	VigenteDesde     string // YYYY-MM-DD
	VigenteHasta     string // YYYY-MM-DD or ""
	IDNormaRedaccion string
	NotaMod          string
	Titulo           string
	Markdown         string
	HTML             string
	EsActual         bool
}

// ResolvedArticle contains the resolved version for a given caseDate.
type ResolvedArticle struct {
	Titulo           string
	Markdown         string
	HTML             string
	Historial        []VersionRow
	EsDerogado       bool
	NoExistiaEnFecha bool
	FechaBajaISO     string
	VigenteDesdeISO  string
	ReformaPendISO   string
	EtiquetaVigencia string
}

// HoyISO returns today's UTC date in YYYY-MM-DD format.
func HoyISO() string {
	return time.Now().UTC().Format("2006-01-02")
}

// NormaStatusBadge returns the display label and CSS class for a norm's status.
func NormaStatusBadge(estatusDerog, estatusAnul, vigAgotada, fDerog, fAnul, fVig, caseDate string) (texto, clase string) {
	derogada := estatusDerog == "S" || estatusAnul == "S" || vigAgotada == "S"
	fBaja := boe.FormatDateISO(fDerog)
	if fBaja == "" {
		fBaja = boe.FormatDateISO(fAnul)
	}
	fVigISO := boe.FormatDateISO(fVig)
	hoy := HoyISO()

	if caseDate != "" {
		if derogada && fBaja != "" && fBaja <= caseDate {
			return fmt.Sprintf("Derogada desde %s", boe.FormatDateHuman(fBaja)), "derogada"
		}
		if derogada && fBaja != "" && caseDate < fBaja {
			return fmt.Sprintf("Vigente hasta %s", boe.FormatDateHuman(fBaja)), "vigente"
		}
		if fVigISO != "" && caseDate < fVigISO {
			return fmt.Sprintf("Vacatio legis (en vigor el %s)", boe.FormatDateHuman(fVigISO)), "vacatio"
		}
		return fmt.Sprintf("Vigente en %s", boe.FormatDateHuman(caseDate)), "vigente"
	}

	if derogada {
		if fBaja != "" {
			return fmt.Sprintf("Derogada (%s)", boe.FormatDateHuman(fBaja)), "derogada"
		}
		return "Derogada", "derogada"
	}
	if fVigISO != "" && fVigISO > hoy {
		return fmt.Sprintf("Vacatio legis (en vigor el %s)", boe.FormatDateHuman(fVigISO)), "vacatio"
	}
	return "Vigente actualmente", "vigente"
}

// Resolve picks the exact article redaction in force on caseDate (or the
// current version when caseDate is empty), plus older versions for the
// collapsible history panel.
func Resolve(versions []VersionRow, caseDate, fPubISO, fBajaISO, fVigInicioISO, fFuturoArtISO string, artDerogadoFlag bool) ResolvedArticle {
	if len(versions) == 0 {
		return ResolvedArticle{EsDerogado: artDerogadoFlag}
	}
	actual := versions[0]
	hist := versions[1:]
	hoy := HoyISO()

	// Default (current) view
	if caseDate == "" {
		esDer := artDerogadoFlag ||
			(fBajaISO != "" && fBajaISO <= hoy) ||
			rxDerogadoBody.MatchString(actual.Markdown)
		fBaja := ""
		if esDer {
			if fBajaISO != "" {
				fBaja = fBajaISO
			} else if len(hist) > 0 && hist[0].VigenteHasta != "" {
				fBaja = hist[0].VigenteHasta
			}
		}
		refPend := ""
		if fFuturoArtISO != "" && fFuturoArtISO > hoy {
			refPend = fFuturoArtISO
		}
		desde := actual.VigenteDesde
		if desde == "" {
			desde = fVigInicioISO
		}
		if desde == "" {
			desde = fPubISO
		}
		return ResolvedArticle{
			Titulo:          actual.Titulo,
			Markdown:        actual.Markdown,
			HTML:            actual.HTML,
			Historial:       hist,
			EsDerogado:      esDer,
			FechaBajaISO:    fBaja,
			VigenteDesdeISO: desde,
			ReformaPendISO:  refPend,
		}
	}

	// Time-machine mode
	fNacimiento := fVigInicioISO
	if fNacimiento == "" {
		fNacimiento = fPubISO
	}
	if fNacimiento != "" && caseDate < fNacimiento {
		return ResolvedArticle{
			EsDerogado:       true,
			NoExistiaEnFecha: true,
			EtiquetaVigencia: fmt.Sprintf("Aún no en vigor en %s (entrada en vigor: %s)", boe.FormatDateHuman(caseDate), boe.FormatDateHuman(fNacimiento)),
		}
	}

	limitSup := fBajaISO
	if limitSup == "" {
		limitSup = "9999-12-31"
	}

	// Normalize effective [desde, hasta) intervals
	normed := make([]VersionRow, len(versions))
	copy(normed, versions)
	if normed[0].VigenteHasta == "" {
		normed[0].VigenteHasta = limitSup
	}
	if normed[0].VigenteDesde == "" && len(normed) > 1 && normed[1].VigenteHasta != "" {
		normed[0].VigenteDesde = normed[1].VigenteHasta
	}
	if normed[0].VigenteDesde == "" {
		normed[0].VigenteDesde = fNacimiento
	}

	selected := -1
	for i, v := range normed {
		d := v.VigenteDesde
		if d == "" {
			d = "0000-01-01"
		}
		h := v.VigenteHasta
		if h == "" {
			h = "9999-12-31"
		}
		if d <= caseDate && caseDate < h {
			selected = i
			break
		}
	}

	if selected == -1 {
		oldest := normed[len(normed)-1]
		if oldest.VigenteDesde != "" && caseDate < oldest.VigenteDesde {
			return ResolvedArticle{
				EsDerogado:       true,
				NoExistiaEnFecha: true,
				EtiquetaVigencia: fmt.Sprintf("Precepto no vigente en %s (introducido el %s)", boe.FormatDateHuman(caseDate), boe.FormatDateHuman(oldest.VigenteDesde)),
			}
		}
		selected = 0
	}

	chosen := normed[selected]
	anteriores := versions[selected+1:]
	esDer := (fBajaISO != "" && fBajaISO <= caseDate) || rxDerogadoBody.MatchString(chosen.Markdown)

	var label string
	switch {
	case esDer:
		fDer := chosen.VigenteDesde
		if fDer == "" {
			fDer = fBajaISO
		}
		if fDer != "" {
			label = fmt.Sprintf("Derogado desde %s", boe.FormatDateHuman(fDer))
		} else {
			label = "Derogado"
		}
	case chosen.VigenteHasta == "" || chosen.VigenteHasta == "9999-12-31":
		if chosen.VigenteDesde != "" && chosen.VigenteDesde != "0000-01-01" {
			label = fmt.Sprintf("Vigente en %s (desde %s)", boe.FormatDateHuman(caseDate), boe.FormatDateHuman(chosen.VigenteDesde))
		} else {
			label = fmt.Sprintf("Vigente en %s", boe.FormatDateHuman(caseDate))
		}
	default:
		if chosen.VigenteDesde != "" && chosen.VigenteDesde != "0000-01-01" {
			label = fmt.Sprintf("Vigente entre %s y %s", boe.FormatDateHuman(chosen.VigenteDesde), boe.FormatDateHuman(chosen.VigenteHasta))
		} else {
			label = fmt.Sprintf("Vigente hasta %s", boe.FormatDateHuman(chosen.VigenteHasta))
		}
	}

	fBaja := ""
	if esDer {
		if fBajaISO != "" {
			fBaja = fBajaISO
		} else {
			fBaja = chosen.VigenteDesde
		}
	}
	return ResolvedArticle{
		Titulo:           chosen.Titulo,
		Markdown:         chosen.Markdown,
		HTML:             chosen.HTML,
		Historial:        anteriores,
		EsDerogado:       esDer,
		FechaBajaISO:     fBaja,
		VigenteDesdeISO:  chosen.VigenteDesde,
		EtiquetaVigencia: label,
	}
}

// FormatVersionHeader produces the human-readable label for a historical version.
func FormatVersionHeader(v VersionRow) string {
	desde := boe.FormatDateHuman(v.VigenteDesde)
	hasta := boe.FormatDateHuman(v.VigenteHasta)
	base := "Redacción anterior"
	if desde != "" && hasta != "" && v.VigenteHasta != "9999-12-31" {
		base = fmt.Sprintf("Vigente desde %s hasta %s", desde, hasta)
	} else if hasta != "" && v.VigenteHasta != "9999-12-31" {
		base = fmt.Sprintf("Vigente hasta %s", hasta)
	} else if desde != "" {
		base = fmt.Sprintf("En vigor desde %s", desde)
	}
	if strings.TrimSpace(v.IDNormaRedaccion) != "" {
		base += " (" + v.IDNormaRedaccion + ")"
	}
	return base
}

package plazos

import (
	"fmt"
	"strings"
	"time"
)

const (
	TipoDiasInhabilesAGE = "dias_inhabiles_age"
	TipoFiestasLaborales = "fiestas_laborales"

	EstadoActivo            = "activo"
	EstadoPendienteRevision = "pendiente_revision"
	EstadoError             = "error"

	OrdenCivil          = "civil"
	OrdenSocial         = "social"
	OrdenContencioso    = "contencioso"
	OrdenPenal          = "penal"
	OrdenAdministrativo = "administrativo"

	UnidadDiasHabiles   = "dias_habiles"
	UnidadDiasNaturales = "dias_naturales"
	UnidadMeses         = "meses"
	UnidadAnios         = "anios"
)

// CCAAInfo represents an Autonomous Community or Autonomous City using the same keys as layout.html.
type CCAAInfo struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// CCAAList lists all 17 Autonomous Communities plus Ceuta and Melilla.
var CCAAList = []CCAAInfo{
	{Code: "andalucia", Name: "Andalucía"},
	{Code: "aragon", Name: "Aragón"},
	{Code: "asturias", Name: "Principado de Asturias"},
	{Code: "balears", Name: "Illes Balears"},
	{Code: "canarias", Name: "Canarias"},
	{Code: "cantabria", Name: "Cantabria"},
	{Code: "castilla-la mancha", Name: "Castilla-La Mancha"},
	{Code: "castilla y leon", Name: "Castilla y León"},
	{Code: "cataluna", Name: "Cataluña"},
	{Code: "valenciana", Name: "Comunitat Valenciana"},
	{Code: "extremadura", Name: "Extremadura"},
	{Code: "galicia", Name: "Galicia"},
	{Code: "la rioja", Name: "La Rioja"},
	{Code: "madrid", Name: "Comunidad de Madrid"},
	{Code: "murcia", Name: "Región de Murcia"},
	{Code: "navarra", Name: "Comunidad Foral de Navarra"},
	{Code: "pais vasco", Name: "País Vasco"},
	{Code: "ceuta", Name: "Ceuta"},
	{Code: "melilla", Name: "Melilla"},
}

// CCAAName returns the display label for a normalized CCAA code.
func CCAAName(code string) string {
	c := strings.ToLower(strings.TrimSpace(code))
	if c == "" {
		return "Ámbito nacional (sin CCAA específica)"
	}
	for _, info := range CCAAList {
		if info.Code == c {
			return info.Name
		}
	}
	return code
}

// IsValidCCAA reports whether code is empty (national) or one of the 19 Spanish regions.
func IsValidCCAA(code string) bool {
	c := strings.ToLower(strings.TrimSpace(code))
	if c == "" {
		return true
	}
	for _, info := range CCAAList {
		if info.Code == c {
			return true
		}
	}
	return false
}

// CalendarRecord describes the status of a BOE calendar resolution stored in SQLite.
type CalendarRecord struct {
	Year              int    `json:"year"`
	Tipo              string `json:"tipo"`
	BOEID             string `json:"boeId"`
	URLBOE            string `json:"urlBoe"`
	Titulo            string `json:"titulo"`
	FechaPublicacion  string `json:"fechaPublicacion"`
	Estado            string `json:"estado"`
	ResumenValidacion string `json:"resumenValidacion"`
	Notas             string `json:"notas"`
	UpdatedAt         string `json:"updatedAt"`
	TotalDias         int    `json:"totalDias"`
}

// Holiday represents one non-working day entry from the BOE or manual local input.
type Holiday struct {
	Year        int    `json:"year"`
	Fecha       string `json:"fecha"`
	Ambito      string `json:"ambito"` // "nacional" | "autonomico" | "local"
	CCAA        string `json:"ccaa"`
	Motivo      string `json:"motivo"`
	FuenteBOEID string `json:"fuenteBoeId"`
	Nota        string `json:"nota"`
}

// CalcInput holds the user parameters for a deadline calculation.
type CalcInput struct {
	FechaNotificacion        string   `json:"fechaNotificacion"`
	Cantidad                 int      `json:"cantidad"`
	Unidad                   string   `json:"unidad"`
	Orden                    string   `json:"orden"`
	CCAA                     string   `json:"ccaa"`
	Excepcion                bool     `json:"excepcion"`
	NotificacionProcuradores bool     `json:"notificacionProcuradores"`
	FestivosLocales          []string `json:"festivosLocales"`
}

// DiaDetalle explains how a single calendar day was treated in the deadline calculation.
type DiaDetalle struct {
	Fecha       string `json:"fecha"`
	FechaHuman  string `json:"fechaHuman"`
	DiaSemana   string `json:"diaSemana"`
	Estado      string `json:"estado"` // "notificacion" | "cuenta" | "inhabil" | "vencimiento" | "gracia"
	NumeroDia   int    `json:"numeroDia,omitempty"`
	Etiqueta    string `json:"etiqueta"`
	Motivo      string `json:"motivo"`
	FuenteBOEID string `json:"fuenteBoeId,omitempty"`
}

// FuenteUsada links a BOE calendar resolution used during the calculation.
type FuenteUsada struct {
	Year   int    `json:"year"`
	Tipo   string `json:"tipo"`
	BOEID  string `json:"boeId"`
	URLBOE string `json:"urlBoe"`
	Estado string `json:"estado"`
}

// CalcResult holds the complete calculation output including day-by-day trace.
type CalcResult struct {
	FechaNotificacion      string        `json:"fechaNotificacion"`
	FechaNotificacionHuman string        `json:"fechaNotificacionHuman"`
	FechaInicioEfectiva    string        `json:"fechaInicioEfectiva"`
	FechaVencimiento       string        `json:"fechaVencimiento"`
	FechaVencimientoHuman  string        `json:"fechaVencimientoHuman"`
	VencimientoHora        string        `json:"vencimientoHora"`
	TieneDiaGracia         bool          `json:"tieneDiaGracia"`
	FechaGracia            string        `json:"fechaGracia,omitempty"`
	FechaGraciaHuman       string        `json:"fechaGraciaHuman,omitempty"`
	GraciaHora             string        `json:"graciaHora,omitempty"`
	DiasContados           int           `json:"diasContados"`
	DiasExcluidos          int           `json:"diasExcluidos"`
	DiasTotalesCalendario  int           `json:"diasTotalesCalendario"`
	Orden                  string        `json:"orden"`
	OrdenLabel             string        `json:"ordenLabel"`
	CCAA                   string        `json:"ccaa"`
	CCAALabel              string        `json:"ccaaLabel"`
	Unidad                 string        `json:"unidad"`
	Cantidad               int           `json:"cantidad"`
	ExcepcionAplicada      bool          `json:"excepcionAplicada"`
	BaseLegal              string        `json:"baseLegal"`
	Avisos                 []string      `json:"avisos"`
	Fuentes                []FuenteUsada `json:"fuentes"`
	Dias                   []DiaDetalle  `json:"dias"`
	ResumenTexto           string        `json:"resumenTexto"`
}

var spanishWeekdays = [...]string{
	time.Sunday:    "Domingo",
	time.Monday:    "Lunes",
	time.Tuesday:   "Martes",
	time.Wednesday: "Miércoles",
	time.Thursday:  "Jueves",
	time.Friday:    "Viernes",
	time.Saturday:  "Sábado",
}

var spanishMonths = [...]string{
	"",
	"enero", "febrero", "marzo", "abril", "mayo", "junio",
	"julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre",
}

func formatDateHuman(t time.Time) string {
	return fmt.Sprintf("%s, %d de %s de %d", spanishWeekdays[t.Weekday()], t.Day(), spanishMonths[t.Month()], t.Year())
}

func parseISODate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("fecha inválida %q (usa AAAA-MM-DD)", s)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), nil
}

func dateKey(t time.Time) string {
	return t.Format("2006-01-02")
}

// OrdenLabel returns a friendly Spanish name for a jurisdictional order.
func OrdenLabel(orden string) string {
	switch orden {
	case OrdenCivil:
		return "Civil (LEC)"
	case OrdenSocial:
		return "Social (LRJS)"
	case OrdenContencioso:
		return "Contencioso-Administrativo (LJCA)"
	case OrdenPenal:
		return "Penal (LECrim)"
	case OrdenAdministrativo:
		return "Administrativo (Ley 39/2015)"
	default:
		return "Civil (LEC)"
	}
}

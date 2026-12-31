package web

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/plazos"
)

// SetPlazosService attaches the optional, isolated deadline calculator service.
// Leaving it nil disables /plazos cleanly without affecting any other route.
func (s *Server) SetPlazosService(svc *plazos.Service) {
	s.plazos = svc
}

// withPlazosIsolation ensures any panic inside the plazos module is caught locally
// and can never crash or interfere with the rest of the HTTP server.
func (s *Server) withPlazosIsolation(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[plazos] panic recuperado en %s: %v", r.URL.Path, rec)
				if strings.HasPrefix(r.URL.Path, "/api/") {
					writeJSON(w, http.StatusInternalServerError, map[string]any{
						"error": "El módulo de plazos encontró un error interno temporal. El resto del portal sigue operativo.",
					})
					return
				}
				http.Error(w, "El módulo de plazos encontró un error interno temporal. Vuelve a intentarlo más tarde.", http.StatusInternalServerError)
			}
		}()
		next(w, r)
	}
}

func (s *Server) handlePlazosPage(w http.ResponseWriter, r *http.Request) {
	bv := s.newBaseView(
		r,
		"Calculadora de Plazos Procesales — Código Jurídico",
		"Calculadora orientativa de plazos judiciales (Civil, Social, Contencioso, Penal) y administrativos (Ley 39/2015) con desglose día a día y festivos del BOE.",
		"/plazos",
		false,
	)

	enabled := s.plazos != nil && s.plazos.IsEnabled(r.Context())
	var calendars []plazos.CalendarRecord
	if enabled {
		calendars, _ = s.plazos.ListCalendars(r.Context())
	}

	today := time.Now().Format("2006-01-02")
	q := r.URL.Query()
	initFecha := strings.TrimSpace(q.Get("fecha"))
	if initFecha == "" || !rxSafeDate.MatchString(initFecha) {
		initFecha = today
	}
	initOrden := strings.TrimSpace(q.Get("orden"))
	if initOrden == "" {
		initOrden = plazos.OrdenCivil
	}
	initUnidad := strings.TrimSpace(q.Get("unidad"))
	if initUnidad == "" {
		initUnidad = plazos.UnidadDiasHabiles
	}
	initN := strings.TrimSpace(q.Get("n"))
	if initN == "" {
		initN = "15"
	}

	s.render(w, "plazos.html", struct {
		baseView
		Enabled    bool
		CCAAs      []plazos.CCAAInfo
		Calendars  []plazos.CalendarRecord
		InitFecha  string
		InitOrden  string
		InitUnidad string
		InitN      string
		InitCCAA   string
		InitExc    bool
		InitProc   bool
		InitLocal  string
	}{
		baseView:   bv,
		Enabled:    enabled,
		CCAAs:      plazos.CCAAList,
		Calendars:  calendars,
		InitFecha:  initFecha,
		InitOrden:  initOrden,
		InitUnidad: initUnidad,
		InitN:      initN,
		InitCCAA:   strings.TrimSpace(q.Get("ccaa")),
		InitExc:    q.Get("exc") == "1",
		InitProc:   q.Get("proc") == "1",
		InitLocal:  strings.TrimSpace(q.Get("locales")),
	}, http.StatusOK)
}

func (s *Server) handleAPIPlazosCalcular(w http.ResponseWriter, r *http.Request) {
	if s.plazos == nil || !s.plazos.IsEnabled(r.Context()) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "El módulo de calculadora de plazos está desactivado temporalmente.",
		})
		return
	}

	q := r.URL.Query()
	n, err := strconv.Atoi(strings.TrimSpace(q.Get("n")))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Indica un número válido de días, meses o años."})
		return
	}

	var locales []string
	if raw := strings.TrimSpace(q.Get("locales")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p != "" {
				locales = append(locales, p)
			}
		}
	}

	res, err := s.plazos.Calculate(r.Context(), plazos.CalcInput{
		FechaNotificacion:        q.Get("fecha"),
		Cantidad:                 n,
		Unidad:                   q.Get("unidad"),
		Orden:                    q.Get("orden"),
		CCAA:                     q.Get("ccaa"),
		Excepcion:                q.Get("exc") == "1" || q.Get("exc") == "true",
		NotificacionProcuradores: q.Get("proc") == "1" || q.Get("proc") == "true",
		FestivosLocales:          locales,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAPIPlazosCalendarios(w http.ResponseWriter, r *http.Request) {
	if s.plazos == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"calendarios": []any{}})
		return
	}
	list, err := s.plazos.ListCalendars(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudieron consultar los calendarios."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":     s.plazos.IsEnabled(r.Context()),
		"calendarios": list,
		"stats":       s.plazos.GetScanStats(r.Context()),
	})
}

func (s *Server) handleAdminPlazosScan(w http.ResponseWriter, r *http.Request) {
	if s.plazos == nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Módulo de plazos no inicializado."), http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	checked, found, err := s.plazos.ScanStep(ctx, time.Now())
	var msg string
	if err != nil {
		msg = fmt.Sprintf("Rastreo de plazos con aviso: %v", err)
	} else if len(found) > 0 {
		msg = fmt.Sprintf("Rastreo BOE completado: %d sumarios revisados, encontrados: %s.", checked, strings.Join(found, ", "))
	} else {
		msg = fmt.Sprintf("Rastreo BOE completado: %d sumarios revisados (sin nuevas resoluciones).", checked)
	}
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) handleAdminPlazosImport(w http.ResponseWriter, r *http.Request) {
	if s.plazos == nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Módulo de plazos no inicializado."), http.StatusSeeOther)
		return
	}
	boeID := strings.ToUpper(strings.TrimSpace(r.FormValue("boe_id")))
	if boeID == "" {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Indica un identificador BOE-A-..."), http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	parsed, err := s.plazos.ImportBOEByID(ctx, boeID)
	var msg string
	if err != nil {
		msg = fmt.Sprintf("No se pudo importar %s: %v", boeID, err)
	} else {
		msg = fmt.Sprintf("Importado %s (%d, %s): %s", parsed.BOEID, parsed.Year, parsed.Tipo, parsed.ResumenValidacion)
	}
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) handleAdminPlazosApprove(w http.ResponseWriter, r *http.Request) {
	if s.plazos == nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Módulo de plazos no inicializado."), http.StatusSeeOther)
		return
	}
	year, err := strconv.Atoi(strings.TrimSpace(r.FormValue("year")))
	tipo := strings.TrimSpace(r.FormValue("tipo"))
	if err != nil || year < 2000 || tipo == "" {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Parámetros de aprobación no válidos."), http.StatusSeeOther)
		return
	}
	if err := s.plazos.ApproveCalendar(r.Context(), year, tipo); err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Error aprobando calendario: "+err.Error()), http.StatusSeeOther)
		return
	}
	msg := fmt.Sprintf("Calendario %d (%s) marcado como ACTIVO.", year, tipo)
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

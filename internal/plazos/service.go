package plazos

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

const (
	// MaxSumariosPerScan enforces the gentle hourly BOE request budget.
	MaxSumariosPerScan = 10
)

// Service encapsulates storage, calculation, and pivot-based BOE scanning for /plazos.
// All failures are contained inside this package so they never affect the rest of the server.
type Service struct {
	db       *db.DB
	boe      *boe.Client
	mu       sync.Mutex
	onNotify func(msg string)
}

// NewService creates a new isolated plazos Service.
func NewService(database *db.DB, boeClient *boe.Client) *Service {
	return &Service{
		db:  database,
		boe: boeClient,
	}
}

// SetNotifier sets an optional alert callback (e.g. Telegram) for anomalies or corrections.
func (s *Service) SetNotifier(fn func(msg string)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onNotify = fn
	s.mu.Unlock()
}

func (s *Service) notify(msg string) {
	s.mu.Lock()
	fn := s.onNotify
	s.mu.Unlock()
	if fn != nil {
		go func() {
			defer func() { _ = recover() }()
			fn(msg)
		}()
	}
}

// IsEnabled checks the cfg_plazos_enabled kill-switch in app_config (defaults to true).
func (s *Service) IsEnabled(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	var val string
	err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM app_config WHERE key = 'cfg_plazos_enabled'`).Scan(&val)
	if err != nil {
		return true
	}
	v := strings.ToLower(strings.TrimSpace(val))
	return v != "0" && v != "false" && v != "no"
}

// Calculate loads the relevant holidays from SQLite and runs the pure deadline calculator.
func (s *Service) Calculate(ctx context.Context, in CalcInput) (CalcResult, error) {
	snap := CalendarSnapshot{
		Holidays:   map[string][]Holiday{},
		LoadedYear: map[int]bool{},
		Fuentes:    map[int][]FuenteUsada{},
		NotasCCAA:  map[int][]string{},
	}
	if s != nil && s.db != nil {
		if err := s.fillSnapshot(ctx, &snap, in.CCAA); err != nil {
			log.Printf("[plazos] aviso cargando snapshot de BD: %v", err)
		}
	}
	return Calculate(in, snap)
}

func (s *Service) fillSnapshot(ctx context.Context, snap *CalendarSnapshot, ccaa string) error {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT year, tipo, boe_id, url_boe, estado, notas FROM plazos_calendarios WHERE estado IN ('activo', 'pendiente_revision') ORDER BY year, tipo`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var year int
		var tipo, boeID, urlBOE, estado, notasRaw string
		if err := rows.Scan(&year, &tipo, &boeID, &urlBOE, &estado, &notasRaw); err != nil {
			continue
		}
		if estado == EstadoActivo {
			snap.LoadedYear[year] = true
		}
		if boeID != "" {
			snap.Fuentes[year] = append(snap.Fuentes[year], FuenteUsada{
				Year:   year,
				Tipo:   tipo,
				BOEID:  boeID,
				URLBOE: urlBOE,
				Estado: estado,
			})
		}
		if notasRaw != "" {
			var notas []string
			if json.Unmarshal([]byte(notasRaw), &notas) == nil {
				snap.NotasCCAA[year] = append(snap.NotasCCAA[year], notas...)
			}
		}
	}

	c := strings.ToLower(strings.TrimSpace(ccaa))
	hRows, err := s.db.SQL().QueryContext(ctx,
		`SELECT h.year, h.fecha, h.ambito, h.ccaa, h.motivo, h.fuente_boe_id, h.nota
		 FROM plazos_dias_inhabiles h
		 JOIN plazos_calendarios c ON c.year = h.year AND c.boe_id = h.fuente_boe_id
		 WHERE c.estado = 'activo' AND (h.ambito = 'nacional' OR h.ccaa = ?)
		 ORDER BY h.fecha`, c)
	if err != nil {
		return err
	}
	defer hRows.Close()
	for hRows.Next() {
		var h Holiday
		if err := hRows.Scan(&h.Year, &h.Fecha, &h.Ambito, &h.CCAA, &h.Motivo, &h.FuenteBOEID, &h.Nota); err != nil {
			continue
		}
		snap.Holidays[h.Fecha] = append(snap.Holidays[h.Fecha], h)
	}
	return nil
}

// ListCalendars returns all stored calendar resolutions and their holiday counts.
func (s *Service) ListCalendars(ctx context.Context) ([]CalendarRecord, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.SQL().QueryContext(ctx, `
		SELECT c.year, c.tipo, c.boe_id, c.url_boe, c.titulo, c.fecha_publicacion,
		       c.estado, c.resumen_validacion, c.notas, c.updated_at,
		       (SELECT COUNT(*) FROM plazos_dias_inhabiles h WHERE h.year = c.year AND h.fuente_boe_id = c.boe_id)
		FROM plazos_calendarios c
		ORDER BY c.year DESC, c.tipo ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []CalendarRecord
	for rows.Next() {
		var rec CalendarRecord
		if err := rows.Scan(&rec.Year, &rec.Tipo, &rec.BOEID, &rec.URLBOE, &rec.Titulo, &rec.FechaPublicacion,
			&rec.Estado, &rec.ResumenValidacion, &rec.Notas, &rec.UpdatedAt, &rec.TotalDias); err != nil {
			continue
		}
		list = append(list, rec)
	}
	return list, nil
}

// ScanStats summarizes how many BOE daily sumarios have been checked by the pivot scanner.
type ScanStats struct {
	TotalRevisados int    `json:"totalRevisados"`
	TotalOK        int    `json:"totalOk"`
	Total404       int    `json:"total404"`
	TotalErrores   int    `json:"totalErrores"`
	UltimoCheck    string `json:"ultimoCheck"`
}

// GetScanStats returns persisted pivot scanner progress.
func (s *Service) GetScanStats(ctx context.Context) ScanStats {
	var st ScanStats
	if s == nil || s.db == nil {
		return st
	}
	_ = s.db.SQL().QueryRowContext(ctx, `
		SELECT COUNT(*),
		       SUM(CASE WHEN estado='ok' THEN 1 ELSE 0 END),
		       SUM(CASE WHEN estado='404' THEN 1 ELSE 0 END),
		       SUM(CASE WHEN estado='error' THEN 1 ELSE 0 END),
		       COALESCE(MAX(checked_at), '')
		FROM plazos_sumarios_revisados`).Scan(&st.TotalRevisados, &st.TotalOK, &st.Total404, &st.TotalErrores, &st.UltimoCheck)
	return st
}

// ImportBOEByID fetches, parses, validates, and stores an official BOE resolution (e.g. BOE-A-2026-23826).
func (s *Service) ImportBOEByID(ctx context.Context, boeID string) (ParsedCalendar, error) {
	if s == nil || s.boe == nil || s.db == nil {
		return ParsedCalendar{}, errors.New("servicio de plazos no disponible")
	}
	id := strings.ToUpper(strings.TrimSpace(boeID))
	if !strings.HasPrefix(id, "BOE-A-") {
		return ParsedCalendar{}, fmt.Errorf("identificador BOE no válido: %q (ejemplo: BOE-A-2026-23826)", boeID)
	}
	raw, err := s.boe.FetchDiarioXML(ctx, id)
	if err != nil {
		return ParsedCalendar{}, fmt.Errorf("descargando XML %s: %w", id, err)
	}
	parsed, err := ParseBOECalendarXML(raw, id)
	if err != nil {
		return ParsedCalendar{}, err
	}
	if err := s.saveParsedCalendar(ctx, parsed); err != nil {
		return ParsedCalendar{}, err
	}
	return parsed, nil
}

// ApproveCalendar manually promotes a pending_revision calendar to activo.
func (s *Service) ApproveCalendar(ctx context.Context, year int, tipo string) error {
	if s == nil || s.db == nil {
		return errors.New("servicio de plazos no disponible")
	}
	if tipo != TipoDiasInhabilesAGE && tipo != TipoFiestasLaborales {
		return fmt.Errorf("tipo de calendario no válido: %q", tipo)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return s.db.WithWriteLock(func() error {
		res, err := s.db.SQL().ExecContext(ctx,
			`UPDATE plazos_calendarios SET estado = ?, updated_at = ? WHERE year = ? AND tipo = ?`,
			EstadoActivo, now, year, tipo)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("no existe calendario %d/%s", year, tipo)
		}
		return nil
	})
}

func (s *Service) saveParsedCalendar(ctx context.Context, p ParsedCalendar) error {
	estado := EstadoPendienteRevision
	if p.Valid && !strings.Contains(strings.ToLower(p.Titulo), "corrección de errores") && !strings.Contains(strings.ToLower(p.Titulo), "correccion de errores") {
		estado = EstadoActivo
	}
	notasJSON, _ := json.Marshal(p.Notas)
	now := time.Now().UTC().Format(time.RFC3339)

	err := s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO plazos_calendarios (year, tipo, boe_id, url_boe, titulo, fecha_publicacion, estado, resumen_validacion, notas, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(year, tipo) DO UPDATE SET
				boe_id = excluded.boe_id,
				url_boe = excluded.url_boe,
				titulo = excluded.titulo,
				fecha_publicacion = excluded.fecha_publicacion,
				estado = excluded.estado,
				resumen_validacion = excluded.resumen_validacion,
				notas = excluded.notas,
				updated_at = excluded.updated_at`,
			p.Year, p.Tipo, p.BOEID, p.URLBOE, p.Titulo, p.FechaPublicacion,
			estado, p.ResumenValidacion, string(notasJSON), now,
		)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM plazos_dias_inhabiles WHERE year = ? AND fuente_boe_id = ?`, p.Year, p.BOEID); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `
			INSERT OR IGNORE INTO plazos_dias_inhabiles (year, fecha, ambito, ccaa, motivo, fuente_boe_id, nota)
			VALUES (?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, h := range p.Holidays {
			if _, err := stmt.ExecContext(ctx, h.Year, h.Fecha, h.Ambito, h.CCAA, h.Motivo, h.FuenteBOEID, h.Nota); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if estado == EstadoPendienteRevision {
		s.notify(fmt.Sprintf("📅 [Plazos] Calendario %d (%s, %s) guardado como PENDIENTE DE REVISIÓN: %s", p.Year, p.Tipo, p.BOEID, p.ResumenValidacion))
	} else {
		log.Printf("[plazos] calendario %d (%s, %s) activado: %s", p.Year, p.Tipo, p.BOEID, p.ResumenValidacion)
	}
	return nil
}

// PickPivotCandidates returns up to limit unvisited dates (YYYY-MM-DD) within [winStart, winEnd]
// ordered by proximity to pivot (alternating backwards and forwards, never exceeding maxDate).
func PickPivotCandidates(pivot, winStart, winEnd, maxDate time.Time, visited map[string]string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	if winEnd.After(maxDate) {
		winEnd = maxDate
	}
	if pivot.After(maxDate) {
		pivot = maxDate
	}
	if winStart.After(winEnd) {
		return nil
	}

	type cand struct {
		date string
		dist int
		back bool
	}
	var cands []cand
	for d := winStart; !d.After(winEnd); d = d.AddDate(0, 0, 1) {
		k := dateKey(d)
		st := visited[k]
		if st == "ok" || st == "404" {
			continue
		}
		diff := int(d.Sub(pivot).Hours() / 24)
		abs := diff
		back := diff < 0
		if abs < 0 {
			abs = -abs
		}
		cands = append(cands, cand{date: k, dist: abs, back: back})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].dist != cands[j].dist {
			return cands[i].dist < cands[j].dist
		}
		return cands[i].back && !cands[j].back
	})
	if len(cands) > limit {
		cands = cands[:limit]
	}
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.date
	}
	return out
}

// ScanStep executes one gentle scan pass (at most MaxSumariosPerScan daily BOE sumarios)
// around the October 15 (fiestas laborales) and November 15 (días inhábiles AGE) pivots.
// It is safe to call from an hourly cron or on demand from /admin.
func (s *Service) ScanStep(ctx context.Context, now time.Time) (int, []string, error) {
	if s == nil || s.db == nil || s.boe == nil {
		return 0, nil, errors.New("servicio de plazos no disponible")
	}
	if !s.IsEnabled(ctx) {
		return 0, nil, nil
	}

	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	// Decide which target year needs calendars (current year or next year published in autumn).
	type targetTask struct {
		targetYear int
		pubYear    int
		tipo       string
		pivotMonth time.Month
	}
	var tasks []targetTask
	for _, ty := range []int{today.Year(), today.Year() + 1} {
		if !s.hasCalendar(ctx, ty, TipoDiasInhabilesAGE) {
			tasks = append(tasks, targetTask{targetYear: ty, pubYear: ty - 1, tipo: TipoDiasInhabilesAGE, pivotMonth: time.November})
		}
		if !s.hasCalendar(ctx, ty, TipoFiestasLaborales) {
			tasks = append(tasks, targetTask{targetYear: ty, pubYear: ty - 1, tipo: TipoFiestasLaborales, pivotMonth: time.October})
		}
	}

	visited := s.loadVisitedMap(ctx)
	var datesToCheck []string
	for _, tk := range tasks {
		remaining := MaxSumariosPerScan - len(datesToCheck)
		if remaining <= 0 {
			break
		}
		pivot := time.Date(tk.pubYear, tk.pivotMonth, 15, 0, 0, 0, 0, time.UTC)
		winStart := time.Date(tk.pubYear, time.September, 1, 0, 0, 0, 0, time.UTC)
		winEnd := time.Date(tk.pubYear, time.December, 31, 0, 0, 0, 0, time.UTC)
		picks := PickPivotCandidates(pivot, winStart, winEnd, today, visited, remaining)
		for _, p := range picks {
			if visited[p] == "" || visited[p] == "error" {
				datesToCheck = append(datesToCheck, p)
				visited[p] = "queued"
			}
		}
	}

	// If all calendars for current/next year are loaded, check today's sumario once per day for corrections.
	if len(datesToCheck) == 0 {
		tk := dateKey(today)
		if prev := visited[tk]; prev != "ok" && prev != "404" {
			datesToCheck = append(datesToCheck, tk)
		}
	}

	var found []string
	checked := 0
	for _, dStr := range datesToCheck {
		if ctx.Err() != nil {
			break
		}
		checked++
		items, err := s.boe.FetchSumario(ctx, dStr)
		if err != nil {
			if errors.Is(err, boe.ErrNotFound) {
				s.markVisited(ctx, dStr, "404", "")
				continue
			}
			s.markVisited(ctx, dStr, "error", "")
			log.Printf("[plazos] error consultando sumario %s: %v", dStr, err)
			continue
		}

		matchedID := ""
		for _, it := range items {
			if tipo := detectResolutionTipo(it.Titulo); tipo != "" {
				matchedID = it.IDBOE
				if _, impErr := s.ImportBOEByID(ctx, it.IDBOE); impErr != nil {
					log.Printf("[plazos] fallo importando %s (%s): %v", it.IDBOE, it.Titulo, impErr)
				} else {
					found = append(found, fmt.Sprintf("%s (%s)", it.IDBOE, dStr))
				}
			}
		}
		s.markVisited(ctx, dStr, "ok", matchedID)
	}
	return checked, found, nil
}

func (s *Service) hasCalendar(ctx context.Context, year int, tipo string) bool {
	var cnt int
	_ = s.db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM plazos_calendarios WHERE year = ? AND tipo = ? AND estado IN ('activo', 'pendiente_revision')`,
		year, tipo).Scan(&cnt)
	return cnt > 0
}

func (s *Service) loadVisitedMap(ctx context.Context) map[string]string {
	m := map[string]string{}
	rows, err := s.db.SQL().QueryContext(ctx, `SELECT fecha, estado FROM plazos_sumarios_revisados`)
	if err != nil {
		return m
	}
	defer rows.Close()
	for rows.Next() {
		var f, st string
		if rows.Scan(&f, &st) == nil {
			m[f] = st
		}
	}
	return m
}

func (s *Service) markVisited(ctx context.Context, fecha, estado, foundID string) {
	now := time.Now().UTC().Format(time.RFC3339)
	_ = s.db.WithWriteLock(func() error {
		_, err := s.db.SQL().ExecContext(ctx, `
			INSERT INTO plazos_sumarios_revisados (fecha, estado, encontrado_boe_id, checked_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(fecha) DO UPDATE SET
				estado = excluded.estado,
				encontrado_boe_id = CASE WHEN excluded.encontrado_boe_id <> '' THEN excluded.encontrado_boe_id ELSE plazos_sumarios_revisados.encontrado_boe_id END,
				checked_at = excluded.checked_at`,
			fecha, estado, foundID, now)
		return err
	})
}

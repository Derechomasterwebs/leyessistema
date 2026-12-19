package cendoj

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/auth"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

const cfgPrefix = "cfg_cendoj_"

// Config controls the optional daily CENDOJ crawler.
type Config struct {
	Enabled           bool   `json:"enabled"`
	AutoSchedule      bool   `json:"autoSchedule"`
	ScheduleHour      int    `json:"scheduleHour"`
	ScheduleMinute    int    `json:"scheduleMinute"`
	LagDays           int    `json:"lagDays"`
	MaxPerDay         int    `json:"maxPerDay"`
	DelayMinSec       int    `json:"delayMinSec"`
	DelayMaxSec       int    `json:"delayMaxSec"`
	MinFreeRAMMB      int    `json:"minFreeRamMb"`
	MinFreeDiskMB     int    `json:"minFreeDiskMb"`
	Jurisdicciones    string `json:"jurisdicciones"`
	WorkerCmd         string `json:"workerCmd"`
	Paused            bool   `json:"paused"`
	PauseReason       string `json:"pauseReason"`
	LastRunDate       string `json:"lastRunDate"`
	LastSkipReason    string `json:"lastSkipReason"`
	LastSkipAt        string `json:"lastSkipAt"`
	IngestedToday     int    `json:"ingestedToday"`
	IngestedTodayDate string `json:"ingestedTodayDate"`
}

// Task is returned by NextTask to the optional Playwright worker.
type Task struct {
	Active         bool   `json:"active"`
	Reason         string `json:"reason,omitempty"`
	Fecha          string `json:"fecha,omitempty"`
	UltimaPagina   int    `json:"ultimaPagina,omitempty"`
	RemainingToday int    `json:"remainingToday,omitempty"`
	DelayMinSec    int    `json:"delayMinSec,omitempty"`
	DelayMaxSec    int    `json:"delayMaxSec,omitempty"`
	Jurisdicciones string `json:"jurisdicciones,omitempty"`
}

// ProgressUpdate reports progress for a specific date from the worker.
type ProgressUpdate struct {
	Fecha            string `json:"fecha"`
	Estado           string `json:"estado"`
	TotalEncontradas int    `json:"totalEncontradas"`
	TotalDescargadas int    `json:"totalDescargadas"`
	UltimaPagina     int    `json:"ultimaPagina"`
	Error            string `json:"error"`
}

// StatusView summarizes config, host resources and queue progress for /admin.
type StatusView struct {
	Cfg               Config          `json:"cfg"`
	ScheduleHHMM      string          `json:"scheduleHhmm"`
	Resources         SystemResources `json:"resources"`
	FitsNow           bool            `json:"fitsNow"`
	FitReason         string          `json:"fitReason"`
	Running           bool            `json:"running"`
	LastCompletedDate string          `json:"lastCompletedDate"`
	OldestDate        string          `json:"oldestDate"`
	PendingCount      int             `json:"pendingCount"`
	CompletedCount    int             `json:"completedCount"`
	ErrorCount        int             `json:"errorCount"`
	TotalDownloaded   int             `json:"totalDownloaded"`
}

// Service manages the CENDOJ priority date queue, resource guard and optional
// scheduled worker supervision.
type Service struct {
	db         *db.DB
	auth       *auth.Store
	diskPath   string
	listenAddr string

	runMu   sync.Mutex
	running bool
}

// NewService constructs a CENDOJ crawler manager.
func NewService(database *db.DB, authStore *auth.Store, diskPath, listenAddr string) *Service {
	if diskPath == "" {
		diskPath = "."
	}
	if listenAddr == "" {
		listenAddr = ":8080"
	}
	return &Service{
		db:         database,
		auth:       authStore,
		diskPath:   diskPath,
		listenAddr: listenAddr,
	}
}

func defaultConfig() Config {
	return Config{
		Enabled:        false,
		AutoSchedule:   false,
		ScheduleHour:   3,
		ScheduleMinute: 0,
		LagDays:        14,
		MaxPerDay:      100,
		DelayMinSec:    4,
		DelayMaxSec:    8,
		MinFreeRAMMB:   768,
		MinFreeDiskMB:  1024,
	}
}

// LoadConfig reads cfg_cendoj_* entries from SQLite app_config.
func (s *Service) LoadConfig(ctx context.Context) Config {
	c := defaultConfig()
	m := s.db.GetConfigPrefix(ctx, cfgPrefix)
	if v, ok := m["enabled"]; ok {
		c.Enabled = parseBool(v)
	}
	if v, ok := m["auto_schedule"]; ok {
		c.AutoSchedule = parseBool(v)
	}
	if v, ok := m["schedule_hour"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 23 {
			c.ScheduleHour = n
		}
	}
	if v, ok := m["schedule_minute"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 59 {
			c.ScheduleMinute = n
		}
	}
	if v, ok := m["lag_days"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 365 {
			c.LagDays = n
		}
	}
	if v, ok := m["max_per_day"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 5000 {
			c.MaxPerDay = n
		}
	}
	if v, ok := m["delay_min_sec"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 120 {
			c.DelayMinSec = n
		}
	}
	if v, ok := m["delay_max_sec"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 180 {
			c.DelayMaxSec = n
		}
	}
	if c.DelayMaxSec < c.DelayMinSec {
		c.DelayMaxSec = c.DelayMinSec
	}
	if v, ok := m["min_free_ram_mb"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.MinFreeRAMMB = n
		}
	}
	if v, ok := m["min_free_disk_mb"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.MinFreeDiskMB = n
		}
	}
	c.Jurisdicciones = strings.TrimSpace(m["jurisdicciones"])
	c.WorkerCmd = strings.TrimSpace(m["worker_cmd"])
	c.Paused = parseBool(m["paused"])
	c.PauseReason = m["pause_reason"]
	c.LastRunDate = m["last_run_date"]
	c.LastSkipReason = m["last_skip_reason"]
	c.LastSkipAt = m["last_skip_at"]
	c.IngestedTodayDate = m["ingested_today_date"]
	if n, err := strconv.Atoi(m["ingested_today"]); err == nil && n >= 0 {
		c.IngestedToday = n
	}
	return c
}

// SaveConfig persists user-editable crawler settings into app_config.
func (s *Service) SaveConfig(ctx context.Context, c Config) error {
	if c.ScheduleHour < 0 || c.ScheduleHour > 23 {
		c.ScheduleHour = 3
	}
	if c.ScheduleMinute < 0 || c.ScheduleMinute > 59 {
		c.ScheduleMinute = 0
	}
	if c.LagDays < 1 {
		c.LagDays = 14
	}
	if c.MaxPerDay < 1 {
		c.MaxPerDay = 100
	}
	if c.DelayMinSec < 1 {
		c.DelayMinSec = 4
	}
	if c.DelayMaxSec < c.DelayMinSec {
		c.DelayMaxSec = c.DelayMinSec
	}
	if c.MinFreeRAMMB < 0 {
		c.MinFreeRAMMB = 0
	}
	if c.MinFreeDiskMB < 0 {
		c.MinFreeDiskMB = 0
	}
	kv := map[string]string{
		"enabled":          strconv.FormatBool(c.Enabled),
		"auto_schedule":    strconv.FormatBool(c.AutoSchedule),
		"schedule_hour":    strconv.Itoa(c.ScheduleHour),
		"schedule_minute":  strconv.Itoa(c.ScheduleMinute),
		"lag_days":         strconv.Itoa(c.LagDays),
		"max_per_day":      strconv.Itoa(c.MaxPerDay),
		"delay_min_sec":    strconv.Itoa(c.DelayMinSec),
		"delay_max_sec":    strconv.Itoa(c.DelayMaxSec),
		"min_free_ram_mb":  strconv.Itoa(c.MinFreeRAMMB),
		"min_free_disk_mb": strconv.Itoa(c.MinFreeDiskMB),
		"jurisdicciones":   strings.TrimSpace(c.Jurisdicciones),
		"worker_cmd":       strings.TrimSpace(c.WorkerCmd),
	}
	for k, v := range kv {
		if err := s.db.SetConfig(ctx, cfgPrefix+k, v); err != nil {
			return err
		}
	}
	return nil
}

// SetPaused pauses or resumes the crawler.
func (s *Service) SetPaused(ctx context.Context, paused bool, reason string) error {
	if err := s.db.SetConfig(ctx, cfgPrefix+"paused", strconv.FormatBool(paused)); err != nil {
		return err
	}
	return s.db.SetConfig(ctx, cfgPrefix+"pause_reason", strings.TrimSpace(reason))
}

// ForceDate queues a specific YYYY-MM-DD date as pendiente from page 0.
func (s *Service) ForceDate(ctx context.Context, fecha string) error {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(fecha))
	if err != nil {
		return fmt.Errorf("fecha inválida (usa YYYY-MM-DD)")
	}
	norm := t.Format("2006-01-02")
	now := time.Now().UTC().Format(time.RFC3339)
	return s.db.WithWriteLock(func() error {
		_, err := s.db.SQL().ExecContext(ctx,
			`INSERT INTO cendoj_crawler_state(fecha, estado, ultima_pagina, intentos, ultimo_error, updated_at)
			 VALUES(?, 'pendiente', 0, 0, '', ?)
			 ON CONFLICT(fecha) DO UPDATE SET estado='pendiente', ultima_pagina=0, ultimo_error='', updated_at=excluded.updated_at`,
			norm, now,
		)
		return err
	})
}

// RecordIngested increments the daily ingested counter for the given date.
func (s *Service) RecordIngested(ctx context.Context, now time.Time) {
	today := now.Format("2006-01-02")
	cfg := s.LoadConfig(ctx)
	count := 1
	if cfg.IngestedTodayDate == today {
		count = cfg.IngestedToday + 1
	}
	_ = s.db.SetConfig(ctx, cfgPrefix+"ingested_today_date", today)
	_ = s.db.SetConfig(ctx, cfgPrefix+"ingested_today", strconv.Itoa(count))
}

// NextTask checks enabled/paused/resource/budget guards, seeds missing recent
// days up to hoy - lag_days, prioritizes the newest unfinished day (including
// prior errors/pauses so no day is ever silently discarded), and steps backward
// into historical dates only when recent days are completed.
func (s *Service) NextTask(ctx context.Context, now time.Time) (Task, error) {
	return s.NextTaskWithOpts(ctx, now, false)
}

// NextTaskWithOpts behaves like NextTask, optionally ignoring the unattended
// daily quota (used by the user-supervised Edge extension which prompts every
// 100 rulings with "Seguir / Parar").
func (s *Service) NextTaskWithOpts(ctx context.Context, now time.Time, ignoreQuota bool) (Task, error) {
	cfg := s.LoadConfig(ctx)
	if !cfg.Enabled && !ignoreQuota {
		return Task{Active: false, Reason: "desactivado"}, nil
	}
	if cfg.Paused && !ignoreQuota {
		reason := "pausado"
		if cfg.PauseReason != "" {
			reason = "pausado: " + cfg.PauseReason
		}
		return Task{Active: false, Reason: reason}, nil
	}

	if !ignoreQuota {
		ok, fitReason, _ := CheckFit(s.diskPath, cfg.MinFreeRAMMB, cfg.MinFreeDiskMB)
		if !ok {
			_ = s.db.SetConfig(ctx, cfgPrefix+"last_skip_reason", fitReason)
			_ = s.db.SetConfig(ctx, cfgPrefix+"last_skip_at", now.UTC().Format(time.RFC3339))
			return Task{Active: false, Reason: "recursos_insuficientes: " + fitReason}, nil
		}
	}

	remaining := 100
	if !ignoreQuota {
		today := now.Format("2006-01-02")
		usedToday := 0
		if cfg.IngestedTodayDate == today {
			usedToday = cfg.IngestedToday
		}
		remaining = cfg.MaxPerDay - usedToday
		if remaining <= 0 {
			return Task{Active: false, Reason: "cuota_diaria_alcanzada"}, nil
		}
	}

	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -cfg.LagDays)
	if err := s.seedRecentDays(ctx, cutoff, now); err != nil {
		return Task{}, err
	}

	// Only 'completado' and 'sin_resultados' are treated as already checked.
	// Any prior 'error', 'pausado', or 'omitido_recursos' day is automatically
	// recovered and resumed from ultima_pagina so no day is discarded.
	var fecha string
	var ultimaPag int
	err := s.db.SQL().QueryRowContext(ctx,
		`SELECT fecha, ultima_pagina FROM cendoj_crawler_state
		 WHERE estado NOT IN ('completado', 'sin_resultados')
		 ORDER BY fecha DESC LIMIT 1`,
	).Scan(&fecha, &ultimaPag)

	if err == sql.ErrNoRows {
		// All recent days are caught up; step backward one day for historical backfill.
		var oldest sql.NullString
		_ = s.db.SQL().QueryRowContext(ctx, `SELECT MIN(fecha) FROM cendoj_crawler_state`).Scan(&oldest)
		base := cutoff
		if oldest.Valid && oldest.String != "" {
			if parsed, pErr := time.Parse("2006-01-02", oldest.String); pErr == nil {
				base = parsed.AddDate(0, 0, -1)
			}
		}
		if base.Year() < 1990 {
			return Task{Active: false, Reason: "historico_completado"}, nil
		}
		fecha = base.Format("2006-01-02")
		ultimaPag = 0
		stamp := now.UTC().Format(time.RFC3339)
		_ = s.db.WithWriteLock(func() error {
			_, e := s.db.SQL().ExecContext(ctx,
				`INSERT OR IGNORE INTO cendoj_crawler_state(fecha, estado, ultima_pagina, updated_at) VALUES(?, 'pendiente', 0, ?)`,
				fecha, stamp,
			)
			return e
		})
	} else if err != nil {
		return Task{}, err
	}

	return Task{
		Active:         true,
		Fecha:          fecha,
		UltimaPagina:   ultimaPag,
		RemainingToday: remaining,
		DelayMinSec:    cfg.DelayMinSec,
		DelayMaxSec:    cfg.DelayMaxSec,
		Jurisdicciones: cfg.Jurisdicciones,
	}, nil
}

func (s *Service) seedRecentDays(ctx context.Context, cutoff, now time.Time) error {
	var maxFecha sql.NullString
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT MAX(fecha) FROM cendoj_crawler_state`).Scan(&maxFecha); err != nil {
		return err
	}
	stamp := now.UTC().Format(time.RFC3339)
	if !maxFecha.Valid || maxFecha.String == "" {
		return s.db.WithWriteLock(func() error {
			_, err := s.db.SQL().ExecContext(ctx,
				`INSERT OR IGNORE INTO cendoj_crawler_state(fecha, estado, ultima_pagina, updated_at) VALUES(?, 'pendiente', 0, ?)`,
				cutoff.Format("2006-01-02"), stamp,
			)
			return err
		})
	}
	last, err := time.Parse("2006-01-02", maxFecha.String)
	if err != nil {
		return nil
	}
	// Seed up to 60 missing recent days between last+1 and cutoff.
	added := 0
	return s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		for d := last.AddDate(0, 0, 1); !d.After(cutoff) && added < 60; d = d.AddDate(0, 0, 1) {
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO cendoj_crawler_state(fecha, estado, ultima_pagina, updated_at) VALUES(?, 'pendiente', 0, ?)`,
				d.Format("2006-01-02"), stamp,
			); err != nil {
				return err
			}
			added++
		}
		return nil
	})
}

// RecordProgress persists worker progress for a date and auto-pauses when
// estado is "pausado" (for example on CAPTCHA or HTTP 429).
func (s *Service) RecordProgress(ctx context.Context, u ProgressUpdate) error {
	fecha := strings.TrimSpace(u.Fecha)
	if _, err := time.Parse("2006-01-02", fecha); err != nil {
		return fmt.Errorf("fecha inválida: %s", fecha)
	}
	estado := strings.TrimSpace(u.Estado)
	switch estado {
	case "pendiente", "en_curso", "completado", "sin_resultados", "error", "pausado", "omitido_recursos":
	default:
		estado = "en_curso"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	err := s.db.WithWriteLock(func() error {
		_, e := s.db.SQL().ExecContext(ctx,
			`INSERT INTO cendoj_crawler_state(fecha, estado, total_encontradas, total_descargadas, ultima_pagina, intentos, ultimo_error, updated_at)
			 VALUES(?, ?, ?, ?, ?, 1, ?, ?)
			 ON CONFLICT(fecha) DO UPDATE SET
			   estado=excluded.estado,
			   total_encontradas=MAX(total_encontradas, excluded.total_encontradas),
			   total_descargadas=MAX(total_descargadas, excluded.total_descargadas),
			   ultima_pagina=excluded.ultima_pagina,
			   intentos=intentos+1,
			   ultimo_error=excluded.ultimo_error,
			   updated_at=excluded.updated_at`,
			fecha, estado, u.TotalEncontradas, u.TotalDescargadas, u.UltimaPagina, strings.TrimSpace(u.Error), now,
		)
		return e
	})
	if err != nil {
		return err
	}
	if estado == "pausado" {
		reason := strings.TrimSpace(u.Error)
		if reason == "" {
			reason = "bloqueo o reto detectado en CENDOJ"
		}
		_ = s.SetPaused(ctx, true, reason)
	}
	return nil
}

// Status returns a full snapshot for the /admin dashboard.
func (s *Service) Status(ctx context.Context, now time.Time) StatusView {
	cfg := s.LoadConfig(ctx)
	ok, reason, res := CheckFit(s.diskPath, cfg.MinFreeRAMMB, cfg.MinFreeDiskMB)
	today := now.Format("2006-01-02")
	if cfg.IngestedTodayDate != today {
		cfg.IngestedToday = 0
	}

	s.runMu.Lock()
	running := s.running
	s.runMu.Unlock()

	sv := StatusView{
		Cfg:          cfg,
		ScheduleHHMM: fmt.Sprintf("%02d:%02d", cfg.ScheduleHour, cfg.ScheduleMinute),
		Resources:    res,
		FitsNow:      ok,
		FitReason:    reason,
		Running:      running,
	}
	_ = s.db.SQL().QueryRowContext(ctx,
		`SELECT COALESCE(MAX(fecha),'') FROM cendoj_crawler_state WHERE estado IN ('completado','sin_resultados')`,
	).Scan(&sv.LastCompletedDate)
	_ = s.db.SQL().QueryRowContext(ctx,
		`SELECT COALESCE(MIN(fecha),'') FROM cendoj_crawler_state`,
	).Scan(&sv.OldestDate)
	_ = s.db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM cendoj_crawler_state WHERE estado IN ('pendiente','en_curso')`,
	).Scan(&sv.PendingCount)
	_ = s.db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM cendoj_crawler_state WHERE estado IN ('completado','sin_resultados')`,
	).Scan(&sv.CompletedCount)
	_ = s.db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM cendoj_crawler_state WHERE estado='error'`,
	).Scan(&sv.ErrorCount)
	_ = s.db.SQL().QueryRowContext(ctx,
		`SELECT COALESCE(SUM(total_descargadas),0) FROM cendoj_crawler_state`,
	).Scan(&sv.TotalDownloaded)
	return sv
}

// StartScheduler runs a lightweight minute ticker that automatically launches
// the configured optional worker at ScheduleHour:ScheduleMinute only when the
// Go resource guard confirms RAM and disk are sufficient.
func (s *Service) StartScheduler(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			cfg := s.LoadConfig(ctx)
			if !cfg.Enabled || !cfg.AutoSchedule || cfg.Paused || cfg.WorkerCmd == "" {
				continue
			}
			today := now.Format("2006-01-02")
			if cfg.LastRunDate == today {
				continue
			}
			if now.Hour() != cfg.ScheduleHour || now.Minute() != cfg.ScheduleMinute {
				continue
			}
			started, msg := s.TriggerWorker(ctx, now)
			if started {
				log.Printf("[cendoj] scheduler: %s", msg)
			} else {
				log.Printf("[cendoj] scheduler omitido: %s", msg)
			}
		}
	}
}

// TriggerWorker verifies resources before spawning WorkerCmd in the background.
// It returns (false, reason) without launching anything if the process does not fit.
func (s *Service) TriggerWorker(ctx context.Context, now time.Time) (bool, string) {
	cfg := s.LoadConfig(ctx)
	if !cfg.Enabled {
		return false, "El crawler CENDOJ está desactivado."
	}
	if cfg.Paused {
		return false, "El crawler está pausado: " + cfg.PauseReason
	}
	if cfg.WorkerCmd == "" {
		return false, "No hay comando worker configurado (usa el contenedor Docker/systemd externo o indica worker_cmd)."
	}

	ok, reason, _ := CheckFit(s.diskPath, cfg.MinFreeRAMMB, cfg.MinFreeDiskMB)
	if !ok {
		_ = s.db.SetConfig(ctx, cfgPrefix+"last_skip_reason", reason)
		_ = s.db.SetConfig(ctx, cfgPrefix+"last_skip_at", now.UTC().Format(time.RFC3339))
		_ = s.db.SetConfig(ctx, cfgPrefix+"last_run_date", now.Format("2006-01-02"))
		return false, "Omitido por recursos insuficientes: " + reason
	}

	s.runMu.Lock()
	if s.running {
		s.runMu.Unlock()
		return false, "Ya hay una ejecución del crawler en curso."
	}
	s.running = true
	s.runMu.Unlock()

	parts := strings.Fields(cfg.WorkerCmd)
	if len(parts) == 0 {
		s.runMu.Lock()
		s.running = false
		s.runMu.Unlock()
		return false, "worker_cmd inválido."
	}

	_ = s.db.SetConfig(ctx, cfgPrefix+"last_run_date", now.Format("2006-01-02"))
	_ = s.db.SetConfig(ctx, cfgPrefix+"last_skip_reason", "")

	// Issue a short-lived ephemeral token scoped for this single worker run.
	var token, tokenIDStr string
	if s.auth != nil {
		raw, info, err := s.auth.Create(ctx, 2*time.Hour, "cendoj-worker")
		if err == nil {
			token = raw
			tokenIDStr = strconv.FormatInt(info.ID, 10)
		}
	}

	baseURL := localBaseURL(s.listenAddr)
	runID, _ := s.db.StartSyncRun(ctx, "cendoj_crawler")

	go func() {
		defer func() {
			s.runMu.Lock()
			s.running = false
			s.runMu.Unlock()
			if s.auth != nil && tokenIDStr != "" {
				if id, err := strconv.ParseInt(tokenIDStr, 10, 64); err == nil {
					_ = s.auth.Revoke(context.Background(), id)
				}
			}
		}()

		cmdCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Minute)
		defer cancel()

		cmd := exec.CommandContext(cmdCtx, parts[0], parts[1:]...)
		cmd.Env = append(os.Environ(),
			"LEYESSERVER_URL="+baseURL,
			"LEYESSERVER_TOKEN="+token,
			"CENDOJ_ONE_SHOT=1",
		)
		out, err := cmd.CombinedOutput()
		snippet := strings.TrimSpace(string(out))
		if len(snippet) > 400 {
			snippet = snippet[len(snippet)-400:]
		}
		if err != nil {
			log.Printf("[cendoj] worker error: %v (%s)", err, snippet)
			_ = s.db.FinishSyncRun(context.Background(), runID, "error", "", err.Error()+" "+snippet)
			return
		}
		_ = s.db.FinishSyncRun(context.Background(), runID, "ok", snippet, "")
	}()

	return true, "Worker CENDOJ iniciado en segundo plano (recursos verificados OK)."
}

func localBaseURL(listenAddr string) string {
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		return "http://127.0.0.1:8080"
	}
	if strings.HasPrefix(addr, ":") {
		return "http://127.0.0.1" + addr
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return "http://127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return addr
	}
	return "http://" + addr
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

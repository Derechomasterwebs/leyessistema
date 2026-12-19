package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/cendoj"
)

func (s *Server) requireAdminJSON(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.isAdminAuthenticated(r); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "token admin requerido o caducado"})
			return
		}
		next(w, r)
	}
}

func (s *Server) handleCendojNext(w http.ResponseWriter, r *http.Request) {
	task, err := s.cendoj.NextTask(r.Context(), time.Now())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleCendojProgress(w http.ResponseWriter, r *http.Request) {
	var u cendoj.ProgressUpdate
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&u); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido"})
		return
	}
	if err := s.cendoj.RecordProgress(r.Context(), u); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCendojIngest(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "error leyendo PDF multipart"})
		return
	}
	file, header, err := r.FormFile("pdf")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "campo pdf requerido"})
		return
	}
	defer file.Close()

	safeName := filepath.Base(header.Filename)
	if !strings.HasSuffix(strings.ToLower(safeName), ".pdf") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "solo se admiten archivos .pdf"})
		return
	}

	_ = os.MkdirAll(s.cfg.UploadsDir, 0o750)
	tmpPath := filepath.Join(s.cfg.UploadsDir, fmt.Sprintf("cendoj-%d-%s", time.Now().UnixNano(), safeName))
	dst, err := os.Create(tmpPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "no se pudo crear PDF temporal"})
		return
	}
	if _, err := io.Copy(dst, file); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "error escribiendo PDF temporal"})
		return
	}
	_ = dst.Close()

	// ProcessSentenciaPDF extracts text, compresses markdown into SQLite + FTS5,
	// links cited norms/articles, and always deletes tmpPath afterwards.
	res, err := s.cronicas.ProcessSentenciaPDF(r.Context(), tmpPath, true)
	if err != nil {
		log.Printf("[cendoj] ingest error %s: %v", safeName, err)
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	s.cendoj.RecordIngested(r.Context(), time.Now())
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"id":       res.ID,
		"titulo":   res.Titulo,
		"ecli":     res.ECLI,
		"vinculos": res.Vinculos,
	})
}

func (s *Server) handleAdminCendojSaveConfig(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Error leyendo configuración de CENDOJ."), http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	cfg := s.cendoj.LoadConfig(ctx)
	cfg.Enabled = r.FormValue("cendoj_enabled") == "1"
	cfg.AutoSchedule = r.FormValue("cendoj_auto_schedule") == "1"

	if hhmm := strings.TrimSpace(r.FormValue("cendoj_schedule_time")); hhmm != "" {
		parts := strings.SplitN(hhmm, ":", 2)
		if len(parts) == 2 {
			if h, err := strconv.Atoi(parts[0]); err == nil && h >= 0 && h <= 23 {
				cfg.ScheduleHour = h
			}
			if m, err := strconv.Atoi(parts[1]); err == nil && m >= 0 && m <= 59 {
				cfg.ScheduleMinute = m
			}
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("cendoj_lag_days"))); err == nil {
		cfg.LagDays = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("cendoj_max_per_day"))); err == nil {
		cfg.MaxPerDay = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("cendoj_delay_min_sec"))); err == nil {
		cfg.DelayMinSec = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("cendoj_delay_max_sec"))); err == nil {
		cfg.DelayMaxSec = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("cendoj_min_free_ram_mb"))); err == nil {
		cfg.MinFreeRAMMB = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("cendoj_min_free_disk_mb"))); err == nil {
		cfg.MinFreeDiskMB = n
	}
	cfg.Jurisdicciones = strings.TrimSpace(r.FormValue("cendoj_jurisdicciones"))
	cfg.WorkerCmd = strings.TrimSpace(r.FormValue("cendoj_worker_cmd"))

	if err := s.cendoj.SaveConfig(ctx, cfg); err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Error guardando configuración CENDOJ: "+err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Configuración del crawler CENDOJ guardada en SQLite."), http.StatusSeeOther)
}

func (s *Server) handleAdminCendojAction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	action := strings.TrimSpace(r.FormValue("action"))
	var msg string
	switch action {
	case "run":
		_, msg = s.cendoj.TriggerWorker(context.Background(), time.Now())
	case "pause":
		_ = s.cendoj.SetPaused(ctx, true, "pausado manualmente desde /admin")
		msg = "Crawler CENDOJ pausado."
	case "resume":
		_ = s.cendoj.SetPaused(ctx, false, "")
		msg = "Crawler CENDOJ reanudado."
	case "force_date":
		fecha := strings.TrimSpace(r.FormValue("fecha"))
		if err := s.cendoj.ForceDate(ctx, fecha); err != nil {
			msg = err.Error()
		} else {
			msg = "Fecha " + fecha + " añadida como pendiente prioritaria en la cola CENDOJ."
		}
	default:
		msg = "Acción CENDOJ desconocida."
	}
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

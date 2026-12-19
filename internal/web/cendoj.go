package web

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	edgeext "github.com/Derechomasterwebs/leyessistema/extras/edge-extension"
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
	ignoreQuota := r.URL.Query().Get("ignore_quota") == "1" || r.URL.Query().Get("client") == "edge"
	task, err := s.cendoj.NextTaskWithOpts(r.Context(), time.Now(), ignoreQuota)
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
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "PDF demasiado grande (máx. 32 MB) o multipart inválido"})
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

	// Verify PDF magic bytes (%PDF-) before even writing to disk.
	var head [5]byte
	hn, _ := io.ReadFull(file, head[:])
	if hn < 5 || string(head[:]) != "%PDF-" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "el archivo recibido no es un PDF válido (%PDF-)"})
		return
	}

	_ = os.MkdirAll(s.cfg.UploadsDir, 0o750)
	tmpPath := filepath.Join(s.cfg.UploadsDir, fmt.Sprintf("cendoj-%d-%s", time.Now().UnixNano(), safeName))
	dst, err := os.Create(tmpPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "no se pudo crear PDF temporal"})
		return
	}
	defer os.Remove(tmpPath)
	if _, err := dst.Write(head[:hn]); err != nil {
		_ = dst.Close()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "error escribiendo PDF temporal"})
		return
	}
	if _, err := io.Copy(dst, file); err != nil {
		_ = dst.Close()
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
		"ok":          true,
		"id":          res.ID,
		"titulo":      res.Titulo,
		"ecli":        res.ECLI,
		"vinculos":    res.Vinculos,
		"confirmedAt": time.Now().UTC().Format("15:04:05"),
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

func (s *Server) handleCendojCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []struct {
			Key  string `json:"key"`
			ECLI string `json:"ecli"`
			ROJ  string `json:"roj"`
		} `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido"})
		return
	}
	skip := make([]string, 0)
	for _, it := range req.Items {
		ecli := strings.ToUpper(strings.TrimSpace(it.ECLI))
		roj := strings.ToUpper(strings.TrimSpace(it.ROJ))
		if ecli == "" && roj == "" {
			continue
		}
		var exists int
		if ecli != "" {
			_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT 1 FROM sentencias WHERE UPPER(ecli) = ? LIMIT 1`, ecli).Scan(&exists)
		}
		if exists == 0 && roj != "" {
			rojCompact := strings.ReplaceAll(roj, " ", "")
			_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT 1 FROM sentencias WHERE REPLACE(UPPER(roj), ' ', '') = ? LIMIT 1`, rojCompact).Scan(&exists)
		}
		if exists == 1 && it.Key != "" {
			skip = append(skip, it.Key)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"skip":          skip,
		"existingCount": len(skip),
	})
}

const pairAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func generatePairCode() (string, error) {
	var b strings.Builder
	for i := 0; i < 8; i++ {
		if i == 4 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(pairAlphabet))))
		if err != nil {
			return "", err
		}
		b.WriteByte(pairAlphabet[n.Int64()])
	}
	return b.String(), nil
}

func normalizePairCode(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	return strings.ReplaceAll(strings.ReplaceAll(s, "-", ""), " ", "")
}

func (s *Server) handleAdminCendojPair(w http.ResponseWriter, r *http.Request) {
	code, err := generatePairCode()
	if err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Error generando código de vinculación."), http.StatusSeeOther)
		return
	}
	sum := sha256.Sum256([]byte(normalizePairCode(code)))
	s.pairMu.Lock()
	s.pairHash = sum[:]
	s.pairExpiry = time.Now().UTC().Add(5 * time.Minute)
	s.pairMu.Unlock()

	msg := fmt.Sprintf("Código de vinculación Edge (válido 5 min, 1 solo uso): %s — introdúcelo en la extensión junto a esta URL.", code)
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) handleCendojPairExchange(w http.ResponseWriter, r *http.Request) {
	if !s.allowLoginAttempt(clientIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Demasiados intentos. Espera unos minutos."})
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido"})
		return
	}
	norm := normalizePairCode(req.Code)
	if len(norm) != 8 {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Código de vinculación inválido"})
		return
	}
	got := sha256.Sum256([]byte(norm))

	s.pairMu.Lock()
	valid := len(s.pairHash) == len(got) && time.Now().UTC().Before(s.pairExpiry) && subtle.ConstantTimeCompare(s.pairHash, got[:]) == 1
	if valid {
		// Single-use: burn immediately on success
		s.pairHash = nil
		s.pairExpiry = time.Time{}
	}
	s.pairMu.Unlock()

	if !valid {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Código inválido, caducado o ya usado. Genera uno nuevo en /admin."})
		return
	}

	rawToken, info, err := s.auth.Create(r.Context(), 12*time.Hour, "edge-extension")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo crear el token de sesión"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"token":     rawToken,
		"tokenId":   info.ID,
		"expiresAt": info.ExpiresAt.UTC().Format(time.RFC3339),
		"serverUrl": s.cfg.SiteURL,
	})
}

func (s *Server) handleCendojPairRevoke(w http.ResponseWriter, r *http.Request) {
	info, ok := s.isAdminAuthenticated(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "token inválido"})
		return
	}
	if err := s.auth.Revoke(r.Context(), info.ID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminCendojExtensionZip(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := fs.WalkDir(edgeext.FS, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		data, err := edgeext.FS.ReadFile(path)
		if err != nil {
			return err
		}
		fw, err := zw.Create("leyesserver-edge/" + path)
		if err != nil {
			return err
		}
		_, err = fw.Write(data)
		return err
	})
	if err != nil {
		http.Error(w, "error generando zip de la extensión", http.StatusInternalServerError)
		return
	}
	if err := zw.Close(); err != nil {
		http.Error(w, "error cerrando zip de la extensión", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="leyesserver-edge-extension.zip"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}



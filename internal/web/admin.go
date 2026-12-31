package web

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/auth"
)

func (s *Server) isAdminAuthenticated(r *http.Request) (auth.TokenInfo, bool) {
	c, err := r.Cookie(auth.CookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		// Also accept Authorization: Bearer <token> for CLI automation
		hdr := r.Header.Get("Authorization")
		if strings.HasPrefix(strings.ToLower(hdr), "bearer ") {
			info, err := s.auth.Validate(r.Context(), strings.TrimSpace(hdr[7:]))
			return info, err == nil
		}
		return auth.TokenInfo{}, false
	}
	info, err := s.auth.Validate(r.Context(), c.Value)
	return info, err == nil
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.isAdminAuthenticated(r); !ok {
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func (s *Server) handleAdminLoginPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.isAdminAuthenticated(r); ok {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	bv := s.newBaseView(r, "Acceso Admin — leyesserver", "Inicio de sesión temporal de administración.", "/admin/login", true)
	s.render(w, "admin_login.html", struct {
		baseView
		Error string
	}{baseView: bv, Error: r.URL.Query().Get("err")}, http.StatusOK)
}

func (s *Server) handleAdminLoginSubmit(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !s.allowLoginAttempt(ip) {
		http.Redirect(w, r, "/admin/login?err="+url.QueryEscape("Demasiados intentos. Espera unos minutos."), http.StatusSeeOther)
		return
	}
	token := strings.TrimSpace(r.FormValue("token"))
	info, err := s.auth.Validate(r.Context(), token)
	if err != nil {
		http.Redirect(w, r, "/admin/login?err="+url.QueryEscape("Token inválido, caducado o revocado."), http.StatusSeeOther)
		return
	}
	secure := s.cfg.CookieSecureAuto && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
	http.SetCookie(w, &http.Cookie{
		Name:     auth.CookieName,
		Value:    token,
		Path:     "/admin",
		Expires:  info.ExpiresAt,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.CookieName,
		Value:    "",
		Path:     "/admin",
		MaxAge:   -1,
		HttpOnly: true,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleAdminDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	info, _ := s.isAdminAuthenticated(r)

	var stats struct {
		TotalNormas      int
		TotalArticulos   int
		PendientesCola   int
		TotalDescartadas int
		TokensActivos    int
	}
	_ = s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM normas`).Scan(&stats.TotalNormas)
	_ = s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM articulos`).Scan(&stats.TotalArticulos)
	_ = s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_queue`).Scan(&stats.PendientesCola)
	_ = s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM normas_descartadas`).Scan(&stats.TotalDescartadas)
	if active, err := s.auth.List(ctx, false); err == nil {
		stats.TokensActivos = len(active)
	}

	type runRow struct {
		ID        int64
		Tipo      string
		StartedAt string
		Estado    string
		Resumen   string
		ErrorMsg  string
	}
	var runs []runRow
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT id, tipo, started_at, estado, resumen, error_msg FROM sync_runs ORDER BY id DESC LIMIT 25`)
	if err == nil {
		for rows.Next() {
			var rr runRow
			if rows.Scan(&rr.ID, &rr.Tipo, &rr.StartedAt, &rr.Estado, &rr.Resumen, &rr.ErrorMsg) == nil {
				rr.StartedAt = formatTimestampShort(rr.StartedAt)
				runs = append(runs, rr)
			}
		}
		_ = rows.Close()
	}

	maskKey := func(k string) string {
		if k == "" {
			return ""
		}
		if len(k) > 4 {
			return "••••" + k[len(k)-4:]
		}
		return "••••"
	}
	groqMasked := maskKey(s.cfg.GroqAPIKey)
	geminiMasked := maskKey(s.cfg.GeminiAPIKey)
	tgTokenMasked := maskKey(s.cfg.TelegramBotToken)

	var aiUsers any
	if s.tg != nil {
		if list, err := s.tg.ListUsers(ctx, r.URL.Query().Get("ai_status")); err == nil {
			aiUsers = list
		}
	}

	plazosEnabled := s.plazos != nil && s.plazos.IsEnabled(ctx)
	var plazosCalendars any
	var plazosStats any
	if s.plazos != nil {
		plazosCalendars, _ = s.plazos.ListCalendars(ctx)
		plazosStats = s.plazos.GetScanStats(ctx)
	}

	bv := s.newBaseView(r, "Panel Admin — leyesserver", "Administración del servidor legislativo.", "/admin", true)
	s.render(w, "admin.html", struct {
		baseView
		SessionExpires  string
		PDFReady        bool
		GroqReady       bool
		GroqMasked      string
		GeminiReady     bool
		GeminiMasked    string
		TelegramReady   bool
		TelegramMasked  string
		AIUsers         any
		AIStatusFilter  string
		Cfg             any
		Flash           string
		Stats           any
		Guard           any
		Runs            []runRow
		PlazosEnabled   bool
		PlazosStats     any
		PlazosCalendars any
	}{
		baseView:        bv,
		SessionExpires:  info.ExpiresAt.Local().Format("02/01/2006 15:04"),
		PDFReady:        s.pdf.Available(),
		GroqReady:       s.cfg.GroqAPIKey != "",
		GroqMasked:      groqMasked,
		GeminiReady:     s.cfg.GeminiAPIKey != "",
		GeminiMasked:    geminiMasked,
		TelegramReady:   s.cfg.TelegramBotToken != "",
		TelegramMasked:  tgTokenMasked,
		AIUsers:         aiUsers,
		AIStatusFilter:  r.URL.Query().Get("ai_status"),
		Cfg:             s.cfg,
		Flash:           r.URL.Query().Get("msg"),
		Stats:           stats,
		Guard:           s.guard.Snapshot(),
		Runs:            runs,
		PlazosEnabled:   plazosEnabled,
		PlazosStats:     plazosStats,
		PlazosCalendars: plazosCalendars,
	}, http.StatusOK)
}

func (s *Server) handleAdminTriggerJob(w http.ResponseWriter, r *http.Request) {
	job := r.PathValue("job")
	msg := ""
	switch job {
	case "sync":
		go func() {
			_, err := s.sync.RunSync(context.Background(), s.cfg.SyncBatchLimit, false)
			if err != nil {
				log.Printf("[admin] sync error: %v", err)
			}
		}()
		msg = "Sincronización BOE por lote iniciada en segundo plano."
	case "sync-full":
		go func() {
			_, err := s.sync.RunSync(context.Background(), 0, true)
			if err != nil {
				log.Printf("[admin] full sync error: %v", err)
			}
		}()
		msg = "Sincronización BOE completa iniciada en segundo plano."
	case "audit":
		go func() {
			_, _, err := s.sync.RunAudit(context.Background(), s.cfg.AuditBatchLimit)
			if err != nil {
				log.Printf("[admin] audit error: %v", err)
			}
		}()
		msg = "Auditoría de metadatos iniciada en segundo plano."
	case "remisiones":
		go func() {
			_, err := s.remisiones.Run(context.Background(), s.cfg.RemisionesLimit)
			if err != nil {
				log.Printf("[admin] remisiones error: %v", err)
			}
		}()
		msg = "Actualización de remisiones iniciada en segundo plano."
	case "reset-remisiones":
		_ = s.db.WithWriteLock(func() error {
			_, err := s.db.SQL().ExecContext(r.Context(), `UPDATE normas SET remisiones_pendientes=1 WHERE sin_articulado=0`)
			return err
		})
		go func() {
			_, err := s.remisiones.Run(context.Background(), s.cfg.RemisionesLimit)
			if err != nil {
				log.Printf("[admin] reset-remisiones error: %v", err)
			}
		}()
		msg = "Todas las normas marcadas para reprocesar relaciones; primer lote iniciado en segundo plano."
	case "gc":
		go func() {
			_, err := s.sync.RunGC(context.Background())
			if err != nil {
				log.Printf("[admin] gc error: %v", err)
			}
		}()
		msg = "Garbage Collector iniciado en segundo plano."
	case "prune-pdf":
		removed, freed := s.pdf.PruneCache(50<<20, 24*time.Hour)
		msg = fmt.Sprintf("Caché PDF podada: %d archivos eliminados (%.1f MB liberados).", removed, float64(freed)/(1<<20))
	case "recalc-blacklist":
		removed, kept, err := s.sync.RecalcBlacklist(r.Context())
		if err != nil {
			msg = "Error recalculando lista negra: " + err.Error()
		} else {
			msg = fmt.Sprintf("Lista negra recalculada (%d años de retención): %d normas liberadas para próxima sincronización, %d mantenidas.", s.cfg.RetentionYears, removed, kept)
		}
	case "alias-ia":
		go func() {
			_, err := s.aliasIA.Run(context.Background(), s.cfg.GroqDailyLimit, true)
			if err != nil {
				log.Printf("[admin] alias-ia error: %v", err)
			}
		}()
		msg = "Enriquecimiento de alias IA (Groq) iniciado en segundo plano."
	case "reset-alias-ia":
		_ = s.db.WithWriteLock(func() error {
			_, err := s.db.SQL().ExecContext(r.Context(), `DELETE FROM alias_ia_estado`)
			return err
		})
		msg = "Estado de alias IA reseteado (próxima pasada revisará todas las normas relevantes)."
	case "purge-celex":
		var deleted int64
		_ = s.db.WithWriteLock(func() error {
			for _, stmt := range []string{
				`DELETE FROM fts_articulos WHERE id_boe LIKE 'CELEX-%'`,
				`DELETE FROM fts_normas WHERE id_boe LIKE 'CELEX-%'`,
				`DELETE FROM articulos WHERE id_boe LIKE 'CELEX-%'`,
				`DELETE FROM bloques WHERE id_boe LIKE 'CELEX-%'`,
				`DELETE FROM norma_alias WHERE id_boe LIKE 'CELEX-%'`,
				`DELETE FROM novedades_eventos WHERE id_boe LIKE 'CELEX-%'`,
			} {
				_, _ = s.db.SQL().ExecContext(r.Context(), stmt)
			}
			res, err := s.db.SQL().ExecContext(r.Context(), `DELETE FROM normas WHERE id_boe LIKE 'CELEX-%'`)
			if err == nil {
				deleted, _ = res.RowsAffected()
			}
			return err
		})
		msg = fmt.Sprintf("Limpieza completada: %d normas CELEX (EUR-Lex) eliminadas de SQLite.", deleted)
	case "restart":
		// Exit code 75 (EX_TEMPFAIL) triggers systemd Restart=on-failure cleanly after response is sent.
		go func() {
			time.Sleep(450 * time.Millisecond)
			log.Println("[admin] Reinicio solicitado desde /admin; saliendo con código 75 para systemd.")
			_ = s.db.Close()
			os.Exit(75)
		}()
		msg = "Reiniciando leyesserver… Espera unos 5 segundos y recarga la página."
	default:
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) handleAdminUploadCronica(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(128 << 20); err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Error leyendo el archivo PDF."), http.StatusSeeOther)
		return
	}
	file, header, err := r.FormFile("pdf")
	if err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Debes adjuntar un archivo PDF."), http.StatusSeeOther)
		return
	}
	defer file.Close()

	safeName := filepath.Base(header.Filename)
	if !strings.HasSuffix(strings.ToLower(safeName), ".pdf") {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Solo se admiten archivos .pdf."), http.StatusSeeOther)
		return
	}
	_ = os.MkdirAll(s.cfg.UploadsDir, 0o750)
	tmpPath := filepath.Join(s.cfg.UploadsDir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), safeName))
	out, err := os.Create(tmpPath)
	if err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("No se pudo guardar el PDF temporal."), http.StatusSeeOther)
		return
	}
	if _, err := io.Copy(out, file); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Error escribiendo el PDF."), http.StatusSeeOther)
		return
	}
	_ = out.Close()
	defer os.Remove(tmpPath)

	usarIA := r.FormValue("usar_ia") == "1"
	res, err := s.cronicas.ProcessPDF(r.Context(), tmpPath, usarIA, 40)
	if err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Error procesando Crónica TS: "+err.Error()), http.StatusSeeOther)
		return
	}
	msg := fmt.Sprintf("Crónica %s (%s) procesada: %d notas, %d vínculos, %d llamadas IA. PDF original eliminado.",
		res.Anio, res.Sala, res.NotasNuevas, res.Vinculos, res.LlamadasIA)
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) handleAdminUploadSentencias(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(256 << 20); err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Error leyendo la carpeta o los PDFs."), http.StatusSeeOther)
		return
	}
	files := r.MultipartForm.File["pdfs"]
	if len(files) == 0 {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("No se seleccionaron archivos PDF."), http.StatusSeeOther)
		return
	}
	_ = os.MkdirAll(s.cfg.UploadsDir, 0o750)
	okCount, errCount, totalLinks := 0, 0, 0

	for _, fh := range files {
		safeName := filepath.Base(fh.Filename)
		if !strings.HasSuffix(strings.ToLower(safeName), ".pdf") {
			continue
		}
		src, err := fh.Open()
		if err != nil {
			errCount++
			continue
		}
		tmpPath := filepath.Join(s.cfg.UploadsDir, fmt.Sprintf("sent-%d-%s", time.Now().UnixNano(), safeName))
		dst, err := os.Create(tmpPath)
		if err != nil {
			_ = src.Close()
			errCount++
			continue
		}
		_, copyErr := io.Copy(dst, src)
		_ = src.Close()
		_ = dst.Close()
		if copyErr != nil {
			_ = os.Remove(tmpPath)
			errCount++
			continue
		}
		res, procErr := s.cronicas.ProcessSentenciaPDF(r.Context(), tmpPath, true)
		if procErr != nil {
			log.Printf("[admin] sentencia error %s: %v", safeName, procErr)
			errCount++
			continue
		}
		okCount++
		totalLinks += res.Vinculos
	}
	msg := fmt.Sprintf("Sentencias procesadas: %d OK (%d vínculos a leyes/artículos), %d errores. Todos los PDFs originales han sido eliminados.",
		okCount, totalLinks, errCount)
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) handleAdminSaveConfig(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Error leyendo el formulario de configuración."), http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	ov := map[string]string{
		"site_url":                  strings.TrimSpace(r.FormValue("site_url")),
		"groq_model":                strings.TrimSpace(r.FormValue("groq_model")),
		"groq_daily_limit":          strings.TrimSpace(r.FormValue("groq_daily_limit")),
		"gemini_model":              strings.TrimSpace(r.FormValue("gemini_model")),
		"ai_chat_daily_limit":       strings.TrimSpace(r.FormValue("ai_chat_daily_limit")),
		"ai_chat_global_limit":      strings.TrimSpace(r.FormValue("ai_chat_global_limit")),
		"telegram_bot_username":     strings.TrimPrefix(strings.TrimSpace(r.FormValue("telegram_bot_username")), "@"),
		"telegram_root_approver_id": strings.TrimSpace(r.FormValue("telegram_root_approver_id")),
		"boe_rps":                   strings.TrimSpace(r.FormValue("boe_rps")),
		"boe_workers":               strings.TrimSpace(r.FormValue("boe_workers")),
		"sync_batch_limit":          strings.TrimSpace(r.FormValue("sync_batch_limit")),
		"audit_batch_limit":         strings.TrimSpace(r.FormValue("audit_batch_limit")),
		"remisiones_batch_limit":    strings.TrimSpace(r.FormValue("remisiones_batch_limit")),
		"retention_years":           strings.TrimSpace(r.FormValue("retention_years")),
		"sync_interval":             strings.TrimSpace(r.FormValue("sync_interval")),
		"weasyprint_bin":            strings.TrimSpace(r.FormValue("weasyprint_bin")),
		"pdftotext_bin":             strings.TrimSpace(r.FormValue("pdftotext_bin")),
	}
	if r.FormValue("enable_scheduler") == "1" {
		ov["enable_scheduler"] = "true"
	} else {
		ov["enable_scheduler"] = "false"
	}
	if r.FormValue("tutorial_enabled") == "1" {
		ov["tutorial_enabled"] = "true"
	} else {
		ov["tutorial_enabled"] = "false"
	}

	clearGroq := r.FormValue("clear_groq") == "1"
	newKey := strings.TrimSpace(r.FormValue("groq_api_key"))
	if clearGroq {
		ov["__clear_groq"] = "1"
		_ = s.db.SetConfig(ctx, "cfg_groq_api_key", "")
	} else if newKey != "" {
		ov["groq_api_key"] = newKey
		_ = s.db.SetConfig(ctx, "cfg_groq_api_key", newKey)
	}

	if r.FormValue("clear_gemini") == "1" {
		ov["__clear_gemini"] = "1"
		_ = s.db.SetConfig(ctx, "cfg_gemini_api_key", "")
	} else if gk := strings.TrimSpace(r.FormValue("gemini_api_key")); gk != "" {
		ov["gemini_api_key"] = gk
		_ = s.db.SetConfig(ctx, "cfg_gemini_api_key", gk)
	}

	if r.FormValue("clear_telegram_token") == "1" {
		ov["__clear_telegram_token"] = "1"
		_ = s.db.SetConfig(ctx, "cfg_telegram_bot_token", "")
	} else if tt := strings.TrimSpace(r.FormValue("telegram_bot_token")); tt != "" {
		ov["telegram_bot_token"] = tt
		_ = s.db.SetConfig(ctx, "cfg_telegram_bot_token", tt)
	}

	for k, v := range ov {
		if k == "groq_api_key" || k == "__clear_groq" ||
			k == "gemini_api_key" || k == "__clear_gemini" ||
			k == "telegram_bot_token" || k == "__clear_telegram_token" || v == "" {
			continue
		}
		_ = s.db.SetConfig(ctx, "cfg_"+k, v)
	}

	// Apply live without requiring restart
	s.cfg.ApplyOverrides(ov)
	s.sync.UpdateConfig(s.cfg)
	s.aliasIA.UpdateConfig(s.cfg)
	s.cronicas.UpdateConfig(s.cfg)
	if s.ai != nil {
		s.ai.UpdateConfig(s.cfg)
	}
	if s.tg != nil {
		s.tg.UpdateConfig(ctx, s.cfg)
	}

	msg := "Configuración guardada en SQLite y aplicada en vivo (IA y bot de Telegram actualizados)."
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) allowLoginAttempt(ip string) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	cutoff := time.Now().Add(-10 * time.Minute)
	var kept []time.Time
	for _, t := range s.loginAttempts[ip] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= 12 {
		s.loginAttempts[ip] = kept
		return false
	}
	kept = append(kept, time.Now())
	s.loginAttempts[ip] = kept
	return true
}

func clientIP(r *http.Request) string {
	if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
		return strings.TrimSpace(strings.Split(xf, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

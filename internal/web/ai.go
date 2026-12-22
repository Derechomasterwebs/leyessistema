package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/ai"
	"github.com/Derechomasterwebs/leyessistema/internal/telegram"
)

func (s *Server) isSameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if siteURL, err := url.Parse(s.cfg.SiteURL); err == nil && siteURL.Host != "" && strings.EqualFold(u.Host, siteURL.Host) {
		return true
	}
	return false
}

func (s *Server) currentAIUser(r *http.Request) (telegram.User, bool) {
	if s.tg == nil {
		return telegram.User{}, false
	}
	c, err := r.Cookie(telegram.SessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return telegram.User{}, false
	}
	return s.tg.ValidateSession(r.Context(), c.Value)
}

func (s *Server) handleAIMe(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{
		"botConfigured": s.tg != nil && s.tg.IsConfigured(),
		"botUsername":   "",
		"botUrl":        s.telegramBotStartURL(),
		"aiConfigured":  s.ai != nil && s.ai.HasAnyKey(),
		"status":        "guest",
	}
	if s.tg != nil {
		resp["botUsername"] = s.tg.BotUsername()
	}
	if u, ok := s.currentAIUser(r); ok {
		resp["status"] = u.Status
		resp["user"] = map[string]any{
			"telegramId": u.TelegramID,
			"username":   u.Username,
			"firstName":  u.FirstName,
			"lastName":   u.LastName,
			"photoUrl":   u.PhotoURL,
			"isApprover": u.IsApprover,
			"usedToday":  u.UsedToday,
			"dailyLimit": s.tg.EffectiveLimit(u),
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAITelegramAuth(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	if !s.allowLoginAttempt(clientIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Demasiados intentos. Espera unos minutos."})
		return
	}
	if s.tg == nil || !s.tg.IsConfigured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "El inicio de sesión con Telegram no está configurado en /admin."})
		return
	}
	var payload telegram.LoginPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Payload JSON inválido."})
		return
	}
	if err := telegram.VerifyLoginPayload(payload, s.tg.BotToken(), time.Now()); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
		return
	}

	u, isNewPending, err := s.tg.UpsertLoginUser(r.Context(), payload, clientIP(r), r.UserAgent())
	if err != nil {
		log.Printf("[ai-auth] upsert error for %d: %v", payload.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo registrar el usuario."})
		return
	}
	if isNewPending {
		go func(user telegram.User) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			s.tg.NotifyNewRequest(ctx, user)
		}(u)
	}

	rawToken, exp, err := s.tg.CreateSessionWithMeta(r.Context(), u.TelegramID, clientIP(r), r.UserAgent())
	if err != nil {
		log.Printf("[ai-auth] create session error for %d: %v", u.TelegramID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo crear la sesión."})
		return
	}
	secure := s.cfg.CookieSecureAuto && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
	http.SetCookie(w, &http.Cookie{
		Name:     telegram.SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"status": u.Status,
		"user": map[string]any{
			"telegramId": u.TelegramID,
			"username":   u.Username,
			"firstName":  u.FirstName,
			"lastName":   u.LastName,
			"photoUrl":   u.PhotoURL,
			"isApprover": u.IsApprover,
			"usedToday":  u.UsedToday,
			"dailyLimit": s.tg.EffectiveLimit(u),
		},
	})
}

func (s *Server) handleAILogout(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	if s.tg != nil {
		if c, err := r.Cookie(telegram.SessionCookieName); err == nil {
			_ = s.tg.DeleteSession(r.Context(), c.Value)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     telegram.SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAIDeleteMe(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "No hay sesión de Telegram activa."})
		return
	}
	// Prevent bypassing the Telegram PIN confirmation required for full account deletion.
	if s.tg != nil && s.tg.IsConfigured() {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error":    "Por seguridad, confirma el borrado con PIN de Telegram en /privacidad#derechos.",
			"redirect": "/privacidad#derechos",
		})
		return
	}
	if err := s.tg.DeleteUser(r.Context(), u.TelegramID); err != nil {
		log.Printf("[ai-auth] delete-me error for %d: %v", u.TelegramID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudieron borrar tus datos."})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     telegram.SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAIContext(w http.ResponseWriter, r *http.Request) {
	if s.ai == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Servicio IA no inicializado."})
		return
	}
	var pc ai.PageContext
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&pc); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido."})
		return
	}
	bundle := s.ai.BuildContext(r.Context(), pc)
	writeJSON(w, http.StatusOK, bundle)
}

func (s *Server) handleAIChat(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	if s.guard != nil {
		if ok, reason := s.guard.AllowHeavyTask(); !ok {
			w.Header().Set("Retry-After", "60")
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": reason})
			return
		}
	}
	if s.ai == nil || !s.ai.HasAnyKey() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "El servidor no tiene claves IA (Groq/Gemini) configuradas en /admin. Puedes usar el modo 'Mi API (BYOK)'."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión con Telegram (o usa tu propia API en local) para chatear."})
		return
	}
	if u.Status != "approved" {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Tu acceso aún no está aprobado (estado: " + u.Status + ")."})
		return
	}

	var req ai.ChatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Solicitud inválida o demasiado grande."})
		return
	}

	used, limit, qErr := s.tg.CheckAndConsumeQuota(r.Context(), u)
	if qErr != nil {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": qErr.Error()})
		return
	}

	res, err := s.ai.Chat(r.Context(), req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"reply":      res.Reply,
		"traces":     res.Traces,
		"sources":    res.Sources,
		"provider":   res.Provider,
		"model":      res.Model,
		"summary":    res.Summary,
		"summarized": res.Summarized,
		"keptRecent": res.KeptRecent,
		"quota": map[string]int{
			"used":  used,
			"limit": limit,
		},
	})
}

func (s *Server) handleAdminAIUserAction(w http.ResponseWriter, r *http.Request) {
	if s.tg == nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Servicio Telegram no disponible."), http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Formulario inválido."), http.StatusSeeOther)
		return
	}
	tid, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("telegram_id")), 10, 64)
	if err != nil || tid <= 0 {
		http.Redirect(w, r, "/admin?msg="+url.QueryEscape("Telegram ID inválido."), http.StatusSeeOther)
		return
	}
	action := strings.TrimSpace(r.FormValue("action"))
	ctx := r.Context()
	msg := ""

	switch action {
	case "approve":
		err = s.tg.SetUserStatus(ctx, tid, "approved", 0, "Panel /admin")
		msg = fmt.Sprintf("Usuario %d aprobado para Chat IA.", tid)
	case "reject":
		err = s.tg.SetUserStatus(ctx, tid, "rejected", 0, "Panel /admin")
		msg = fmt.Sprintf("Usuario %d rechazado.", tid)
	case "revoke":
		err = s.tg.SetUserStatus(ctx, tid, "revoked", 0, "Panel /admin")
		msg = fmt.Sprintf("Usuario %d desautorizado (sesiones cerradas).", tid)
	case "toggle_approver":
		val := r.FormValue("is_approver") == "1"
		err = s.tg.SetApprover(ctx, tid, val)
		if val {
			msg = fmt.Sprintf("Usuario %d ahora puede aprobar solicitudes desde Telegram (sin acceso a /admin).", tid)
		} else {
			msg = fmt.Sprintf("Permiso de aprobador Telegram retirado al usuario %d.", tid)
		}
	case "set_limit":
		lim, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("daily_limit")))
		err = s.tg.SetDailyLimit(ctx, tid, lim)
		msg = fmt.Sprintf("Límite diario del usuario %d actualizado a %d (0 = global).", tid, lim)
	default:
		msg = "Acción desconocida."
	}

	if err != nil {
		msg = "Error actualizando usuario: " + err.Error()
	}
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

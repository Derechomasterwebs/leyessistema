package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/telegram"
)

type deletePINEntry struct {
	hash      string
	expiresAt time.Time
	sentAt    time.Time
	attempts  int
}

var (
	deletePINMu    sync.Mutex
	deletePINStore = make(map[int64]*deletePINEntry)
)

func hashPIN(pin string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(pin)))
	return hex.EncodeToString(sum[:])
}

func randomSixDigitPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func currentSessionCookie(r *http.Request) string {
	c, err := r.Cookie(telegram.SessionCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(c.Value)
}

func (s *Server) handleUserSessionsGet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "No hay sesión activa."})
		return
	}
	sessions, err := s.tg.ListSessions(r.Context(), u.TelegramID, currentSessionCookie(r))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudieron listar las sesiones."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (s *Server) handleUserSessionsRevokeOthers(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "No hay sesión activa."})
		return
	}
	n, err := s.tg.RevokeOtherSessions(r.Context(), u.TelegramID, currentSessionCookie(r))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudieron cerrar las otras sesiones."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": n})
}

func (s *Server) handleUserSessionRevokeOne(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "No hay sesión activa."})
		return
	}
	sid := strings.TrimSpace(r.PathValue("id"))
	if sid == "" || len(sid) > 64 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "ID de sesión inválido."})
		return
	}
	if err := s.tg.RevokeSessionByID(r.Context(), u.TelegramID, sid); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo cerrar esa sesión."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUserDeletePIN(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "No hay sesión de Telegram activa."})
		return
	}
	if s.tg == nil || !s.tg.IsConfigured() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pinRequired": false})
		return
	}

	now := time.Now().UTC()
	deletePINMu.Lock()
	prev := deletePINStore[u.TelegramID]
	if prev != nil && now.Sub(prev.sentAt) < 45*time.Second {
		waitSec := int(45 - now.Sub(prev.sentAt).Seconds())
		deletePINMu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error": fmt.Sprintf("Ya te hemos enviado un PIN hace un momento. Espera %d s antes de pedir otro.", waitSec),
		})
		return
	}
	deletePINMu.Unlock()

	pin, err := randomSixDigitPIN()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo generar el PIN."})
		return
	}
	if err := s.tg.SendDeletePIN(r.Context(), u.TelegramID, pin); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": "No se pudo enviar el PIN a tu Telegram. Asegúrate de haber pulsado Iniciar en @" + s.tg.BotUsername() + ".",
		})
		return
	}

	deletePINMu.Lock()
	for tid, e := range deletePINStore {
		if now.After(e.expiresAt) {
			delete(deletePINStore, tid)
		}
	}
	deletePINStore[u.TelegramID] = &deletePINEntry{
		hash:      hashPIN(pin),
		expiresAt: now.Add(5 * time.Minute),
		sentAt:    now,
		attempts:  0,
	}
	deletePINMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pinRequired": true, "expiresInSeconds": 300})
}

func (s *Server) handleUserDeleteAll(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "No hay sesión de Telegram activa."})
		return
	}
	var body struct {
		PIN string `json:"pin"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body)

	// Require Telegram PIN whenever the bot is configured.
	if s.tg != nil && s.tg.IsConfigured() {
		now := time.Now().UTC()
		deletePINMu.Lock()
		entry := deletePINStore[u.TelegramID]
		if entry == nil || now.After(entry.expiresAt) {
			delete(deletePINStore, u.TelegramID)
			deletePINMu.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Primero solicita un PIN a tu Telegram (el anterior no existe o ha caducado)."})
			return
		}
		if entry.attempts >= 5 {
			delete(deletePINStore, u.TelegramID)
			deletePINMu.Unlock()
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Demasiados intentos incorrectos. Solicita un nuevo PIN."})
			return
		}
		gotHash := hashPIN(body.PIN)
		if subtle.ConstantTimeCompare([]byte(entry.hash), []byte(gotHash)) != 1 {
			entry.attempts++
			left := 5 - entry.attempts
			deletePINMu.Unlock()
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": fmt.Sprintf("PIN incorrecto (%d intentos restantes).", left)})
			return
		}
		delete(deletePINStore, u.TelegramID)
		deletePINMu.Unlock()
	}

	if err := s.tg.DeleteUser(r.Context(), u.TelegramID); err != nil {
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

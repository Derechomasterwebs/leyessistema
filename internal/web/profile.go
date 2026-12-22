package web

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"time"
)

const maxUserProfileBytes = 64 << 10

type userProfilePayload struct {
	Version     int            `json:"version"`
	UpdatedAt   int64          `json:"updatedAt"`
	Laws        map[string]any `json:"laws"`
	RelatedLaws map[string]any `json:"relatedLaws"`
	Topics      map[string]any `json:"topics"`
	Ambitos     map[string]any `json:"ambitos"`
}

func (s *Server) handleUserProfileGet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para sincronizar tu personalización."})
		return
	}
	var raw, updatedAt string
	err := s.db.SQL().QueryRowContext(r.Context(),
		`SELECT profile_json, updated_at FROM user_personalization WHERE telegram_id = ?`,
		u.TelegramID).Scan(&raw, &updatedAt)
	if err == sql.ErrNoRows || raw == "" {
		writeJSON(w, http.StatusOK, map[string]any{"profile": nil})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Error cargando tu personalización."})
		return
	}
	var prof userProfilePayload
	if json.Unmarshal([]byte(raw), &prof) != nil {
		writeJSON(w, http.StatusOK, map[string]any{"profile": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": prof, "updatedAt": updatedAt})
}

func (s *Server) handleUserProfilePut(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para guardar tu personalización."})
		return
	}
	var prof userProfilePayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxUserProfileBytes)).Decode(&prof); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Perfil JSON inválido o demasiado grande."})
		return
	}
	if prof.Version != 2 {
		prof.Version = 2
	}
	if prof.Laws == nil {
		prof.Laws = map[string]any{}
	}
	if prof.RelatedLaws == nil {
		prof.RelatedLaws = map[string]any{}
	}
	if prof.Topics == nil {
		prof.Topics = map[string]any{}
	}
	if prof.Ambitos == nil {
		prof.Ambitos = map[string]any{}
	}
	if len(prof.Laws) > 150 || len(prof.RelatedLaws) > 150 || len(prof.Topics) > 50 || len(prof.Ambitos) > 50 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Demasiadas entradas en el perfil."})
		return
	}
	now := time.Now().UTC()
	if prof.UpdatedAt <= 0 {
		prof.UpdatedAt = now.UnixMilli()
	}
	encoded, err := json.Marshal(prof)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo serializar el perfil."})
		return
	}
	nowStr := now.Format(time.RFC3339)
	if _, err := s.db.SQL().ExecContext(r.Context(),
		`INSERT INTO user_personalization (telegram_id, profile_json, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(telegram_id) DO UPDATE SET
		   profile_json = excluded.profile_json,
		   updated_at   = excluded.updated_at`,
		u.TelegramID, string(encoded), nowStr); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo guardar tu personalización."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updatedAt": nowStr})
}

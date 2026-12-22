package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const (
	maxUserNotes      = 500
	maxUserHighlights = 1000
	maxNoteChars      = 4000
	maxHighlightChars = 500
)

type UserNote struct {
	IDBOE     string `json:"idBoe"`
	ArtSlug   string `json:"artSlug"`
	Body      string `json:"body"`
	UpdatedAt string `json:"updatedAt"`
}

type UserHighlight struct {
	ID        string `json:"id"`
	IDBOE     string `json:"idBoe"`
	ArtSlug   string `json:"artSlug"`
	Quote     string `json:"quote"`
	Color     string `json:"color"`
	CreatedAt string `json:"createdAt"`
}

func safeHLColor(c string) string {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case "green", "blue", "pink":
		return strings.ToLower(strings.TrimSpace(c))
	default:
		return "yellow"
	}
}

func (s *Server) handleUserAnnotationsGet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para sincronizar notas y subrayados."})
		return
	}
	idBoe := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("idBoe")))
	if idBoe != "" && !rxBOEID.MatchString(idBoe) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "idBoe inválido."})
		return
	}

	notes := make([]UserNote, 0)
	hls := make([]UserHighlight, 0)

	var nRowsQuery, hRowsQuery string
	var args []any
	if idBoe != "" {
		nRowsQuery = `SELECT id_boe, art_slug, body, updated_at FROM user_notes WHERE telegram_id = ? AND id_boe = ? LIMIT ?`
		hRowsQuery = `SELECT id, id_boe, art_slug, quote, color, created_at FROM user_highlights WHERE telegram_id = ? AND id_boe = ? ORDER BY created_at ASC LIMIT ?`
		args = []any{u.TelegramID, idBoe, maxUserNotes}
	} else {
		nRowsQuery = `SELECT id_boe, art_slug, body, updated_at FROM user_notes WHERE telegram_id = ? ORDER BY updated_at DESC LIMIT ?`
		hRowsQuery = `SELECT id, id_boe, art_slug, quote, color, created_at FROM user_highlights WHERE telegram_id = ? ORDER BY created_at DESC LIMIT ?`
		args = []any{u.TelegramID, maxUserNotes}
	}

	if rows, err := s.db.SQL().QueryContext(r.Context(), nRowsQuery, args...); err == nil {
		for rows.Next() {
			var n UserNote
			if rows.Scan(&n.IDBOE, &n.ArtSlug, &n.Body, &n.UpdatedAt) == nil {
				notes = append(notes, n)
			}
		}
		_ = rows.Close()
	}

	var hArgs []any
	if idBoe != "" {
		hArgs = []any{u.TelegramID, idBoe, maxUserHighlights}
	} else {
		hArgs = []any{u.TelegramID, maxUserHighlights}
	}
	if rows, err := s.db.SQL().QueryContext(r.Context(), hRowsQuery, hArgs...); err == nil {
		for rows.Next() {
			var h UserHighlight
			if rows.Scan(&h.ID, &h.IDBOE, &h.ArtSlug, &h.Quote, &h.Color, &h.CreatedAt) == nil {
				hls = append(hls, h)
			}
		}
		_ = rows.Close()
	}

	writeJSON(w, http.StatusOK, map[string]any{"notes": notes, "highlights": hls})
}

func (s *Server) handleUserNotePut(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para guardar notas."})
		return
	}
	var n UserNote
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&n); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido."})
		return
	}
	idBoe := strings.ToUpper(strings.TrimSpace(n.IDBOE))
	artSlug := truncateStrWeb(n.ArtSlug, 80)
	if !rxBOEID.MatchString(idBoe) || artSlug == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "idBoe o artSlug inválido."})
		return
	}
	body := truncateStrWeb(n.Body, maxNoteChars)
	if body == "" {
		_ = s.db.WithWriteLock(func() error {
			_, e := s.db.SQL().ExecContext(r.Context(),
				`DELETE FROM user_notes WHERE telegram_id = ? AND id_boe = ? AND art_slug = ?`,
				u.TelegramID, idBoe, artSlug)
			return e
		})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": true})
		return
	}
	var cnt int
	_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM user_notes WHERE telegram_id = ?`, u.TelegramID).Scan(&cnt)
	if cnt >= maxUserNotes {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Has alcanzado el límite de notas privadas."})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	err := s.db.WithWriteLock(func() error {
		_, e := s.db.SQL().ExecContext(r.Context(),
			`INSERT INTO user_notes(telegram_id, id_boe, art_slug, body, updated_at)
			 VALUES(?,?,?,?,?)
			 ON CONFLICT(telegram_id, id_boe, art_slug) DO UPDATE SET body=excluded.body, updated_at=excluded.updated_at`,
			u.TelegramID, idBoe, artSlug, body, now)
		return e
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo guardar la nota."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "note": UserNote{IDBOE: idBoe, ArtSlug: artSlug, Body: body, UpdatedAt: now}})
}

func (s *Server) handleUserHighlightPost(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para sincronizar subrayados."})
		return
	}
	var h UserHighlight
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&h); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido."})
		return
	}
	idBoe := strings.ToUpper(strings.TrimSpace(h.IDBOE))
	artSlug := truncateStrWeb(h.ArtSlug, 80)
	quote := truncateStrWeb(h.Quote, maxHighlightChars)
	if !rxBOEID.MatchString(idBoe) || artSlug == "" || len([]rune(quote)) < 3 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Datos de subrayado inválidos."})
		return
	}
	if h.ID == "" {
		h.ID = newShortID()
	} else {
		h.ID = truncateStrWeb(h.ID, 64)
	}
	var cnt int
	_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM user_highlights WHERE telegram_id = ?`, u.TelegramID).Scan(&cnt)
	if cnt >= maxUserHighlights {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Has alcanzado el límite de subrayados."})
		return
	}
	h.IDBOE = idBoe
	h.ArtSlug = artSlug
	h.Quote = quote
	h.Color = safeHLColor(h.Color)
	h.CreatedAt = time.Now().UTC().Format(time.RFC3339)

	err := s.db.WithWriteLock(func() error {
		_, e := s.db.SQL().ExecContext(r.Context(),
			`INSERT INTO user_highlights(telegram_id, id, id_boe, art_slug, quote, color, created_at)
			 VALUES(?,?,?,?,?,?,?)
			 ON CONFLICT(telegram_id, id) DO UPDATE SET color=excluded.color, quote=excluded.quote`,
			u.TelegramID, h.ID, h.IDBOE, h.ArtSlug, h.Quote, h.Color, h.CreatedAt)
		return e
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo guardar el subrayado."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "highlight": h})
}

func (s *Server) handleUserHighlightDelete(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "No hay sesión activa."})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || len(id) > 64 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "ID inválido."})
		return
	}
	err := s.db.WithWriteLock(func() error {
		_, e := s.db.SQL().ExecContext(r.Context(),
			`DELETE FROM user_highlights WHERE telegram_id = ? AND id = ?`, u.TelegramID, id)
		return e
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo borrar el subrayado."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

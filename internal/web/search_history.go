package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const (
	searchHistoryRetentionDays = 180
	maxUserSearchHistoryItems  = 50
	maxSearchHistoryQueryLen   = 120
)

type UserSearchHistoryItem struct {
	Query      string `json:"query"`
	SearchedAt string `json:"searchedAt"`
}

func searchHistoryCutoffRFC3339(now time.Time) string {
	return now.UTC().Add(-time.Duration(searchHistoryRetentionDays) * 24 * time.Hour).Format(time.RFC3339)
}

func (s *Server) pruneExpiredSearchHistory(r *http.Request, telegramID int64, cutoff string) {
	_, _ = s.db.SQL().ExecContext(r.Context(),
		`DELETE FROM user_search_history WHERE telegram_id = ? AND searched_at < ?`,
		telegramID, cutoff)
}

func (s *Server) handleUserSearchHistoryGet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para sincronizar tu historial de búsquedas."})
		return
	}
	cutoff := searchHistoryCutoffRFC3339(time.Now())
	s.pruneExpiredSearchHistory(r, u.TelegramID, cutoff)

	rows, err := s.db.SQL().QueryContext(r.Context(),
		`SELECT query, searched_at
		 FROM user_search_history
		 WHERE telegram_id = ? AND searched_at >= ?
		 ORDER BY searched_at DESC
		 LIMIT ?`,
		u.TelegramID, cutoff, maxUserSearchHistoryItems)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Error cargando historial de búsquedas."})
		return
	}
	defer rows.Close()

	items := make([]UserSearchHistoryItem, 0)
	for rows.Next() {
		var it UserSearchHistoryItem
		if rows.Scan(&it.Query, &it.SearchedAt) == nil {
			items = append(items, it)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":         items,
		"retentionDays": searchHistoryRetentionDays,
	})
}

func (s *Server) handleUserSearchHistoryPost(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para guardar tu historial de búsquedas."})
		return
	}
	var payload struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido."})
		return
	}
	clean := truncateStrWeb(strings.Join(strings.Fields(payload.Query), " "), maxSearchHistoryQueryLen)
	if len([]rune(clean)) < 3 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "skipped": true})
		return
	}

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	cutoff := searchHistoryCutoffRFC3339(now)

	// Deduplicate case-insensitively before inserting.
	_, _ = s.db.SQL().ExecContext(r.Context(),
		`DELETE FROM user_search_history WHERE telegram_id = ? AND LOWER(query) = LOWER(?)`,
		u.TelegramID, clean)

	if _, err := s.db.SQL().ExecContext(r.Context(),
		`INSERT INTO user_search_history (telegram_id, query, searched_at) VALUES (?, ?, ?)`,
		u.TelegramID, clean, nowStr); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo guardar la búsqueda."})
		return
	}

	// Enforce 180-day retention and per-user row cap.
	s.pruneExpiredSearchHistory(r, u.TelegramID, cutoff)
	_, _ = s.db.SQL().ExecContext(r.Context(),
		`DELETE FROM user_search_history
		 WHERE telegram_id = ? AND query NOT IN (
		   SELECT query FROM user_search_history
		   WHERE telegram_id = ?
		   ORDER BY searched_at DESC
		   LIMIT ?
		 )`,
		u.TelegramID, u.TelegramID, maxUserSearchHistoryItems)

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "query": clean, "searchedAt": nowStr})
}

func (s *Server) handleUserSearchHistoryDelete(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para borrar tu historial de búsquedas."})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q != "" {
		_, _ = s.db.SQL().ExecContext(r.Context(),
			`DELETE FROM user_search_history WHERE telegram_id = ? AND LOWER(query) = LOWER(?)`,
			u.TelegramID, q)
	} else {
		_, _ = s.db.SQL().ExecContext(r.Context(),
			`DELETE FROM user_search_history WHERE telegram_id = ?`,
			u.TelegramID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

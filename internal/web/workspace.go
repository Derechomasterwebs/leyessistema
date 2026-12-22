package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const (
	maxUserTabs      = 30
	maxUserBookmarks = 300
	maxUserFollows   = 200
)

type WorkspaceTab struct {
	TabID    string `json:"id"`
	URL      string `json:"url"`
	Title    string `json:"title"`
	IDBOE    string `json:"idBoe"`
	Bloque   string `json:"bloque"`
	ArtSlug  string `json:"artSlug"`
	Fecha    string `json:"fecha"`
	ScrollY  int    `json:"scrollY"`
	IsActive bool   `json:"active"`
}

type UserBookmark struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	IDBOE     string `json:"idBoe"`
	Bloque    string `json:"bloque"`
	ArtSlug   string `json:"artSlug"`
	Fecha     string `json:"fecha"`
	Note      string `json:"note"`
	Folder    string `json:"folder"`
	CreatedAt string `json:"createdAt"`
}

type UserFollow struct {
	IDBOE     string `json:"idBoe"`
	Titulo    string `json:"titulo"`
	CreatedAt string `json:"createdAt"`
}

func safeRelativeURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" || !strings.HasPrefix(u, "/") || strings.HasPrefix(u, "//") {
		return ""
	}
	if strings.ContainsAny(u, "\r\n\t<>\"") {
		return ""
	}
	if len(u) > 512 {
		u = u[:512]
	}
	return u
}

func truncateStrWeb(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max])
}

func newShortID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) handleUserTabsGet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para sincronizar pestañas."})
		return
	}
	rows, err := s.db.SQL().QueryContext(r.Context(),
		`SELECT tab_id, url, title, id_boe, bloque, art_slug, fecha, scroll_y, is_active
		 FROM user_workspace_tabs
		 WHERE telegram_id = ?
		 ORDER BY sort_order ASC
		 LIMIT ?`, u.TelegramID, maxUserTabs)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Error cargando pestañas."})
		return
	}
	defer rows.Close()

	tabs := make([]WorkspaceTab, 0)
	for rows.Next() {
		var t WorkspaceTab
		var active int
		if rows.Scan(&t.TabID, &t.URL, &t.Title, &t.IDBOE, &t.Bloque, &t.ArtSlug, &t.Fecha, &t.ScrollY, &active) == nil {
			t.IsActive = active == 1
			tabs = append(tabs, t)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tabs": tabs})
}

func (s *Server) handleUserTabsPut(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para sincronizar pestañas."})
		return
	}
	var payload struct {
		Tabs []WorkspaceTab `json:"tabs"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Payload inválido."})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	clean := make([]WorkspaceTab, 0, len(payload.Tabs))
	seen := make(map[string]bool)
	for _, t := range payload.Tabs {
		if len(clean) >= maxUserTabs {
			break
		}
		uStr := safeRelativeURL(t.URL)
		if uStr == "" {
			continue
		}
		id := truncateStrWeb(t.TabID, 64)
		if id == "" || seen[id] {
			id = newShortID()
		}
		seen[id] = true
		idBoe := strings.ToUpper(strings.TrimSpace(t.IDBOE))
		if !rxBOEID.MatchString(idBoe) {
			idBoe = ""
		}
		scrollY := t.ScrollY
		if scrollY < 0 {
			scrollY = 0
		}
		if scrollY > 500000 {
			scrollY = 500000
		}
		clean = append(clean, WorkspaceTab{
			TabID:    id,
			URL:      uStr,
			Title:    truncateStrWeb(t.Title, 140),
			IDBOE:    idBoe,
			Bloque:   truncateStrWeb(t.Bloque, 80),
			ArtSlug:  truncateStrWeb(t.ArtSlug, 80),
			Fecha:    sanitizeDate(t.Fecha),
			ScrollY:  scrollY,
			IsActive: t.IsActive,
		})
	}

	ctx := r.Context()
	err := s.db.WithWriteLock(func() error {
		tx, err := s.db.SQL().BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_workspace_tabs WHERE telegram_id = ?`, u.TelegramID); err != nil {
			_ = tx.Rollback()
			return err
		}
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO user_workspace_tabs(
				telegram_id, tab_id, url, title, id_boe, bloque, art_slug, fecha, scroll_y, sort_order, is_active, updated_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		defer stmt.Close()
		for i, t := range clean {
			act := 0
			if t.IsActive {
				act = 1
			}
			if _, err := stmt.ExecContext(ctx, u.TelegramID, t.TabID, t.URL, t.Title, t.IDBOE, t.Bloque, t.ArtSlug, t.Fecha, t.ScrollY, i, act, now); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		return tx.Commit()
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudieron guardar las pestañas."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(clean)})
}

func (s *Server) handleUserBookmarksGet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para ver tus marcadores."})
		return
	}
	rows, err := s.db.SQL().QueryContext(r.Context(),
		`SELECT id, url, title, id_boe, bloque, art_slug, fecha, note, folder, created_at
		 FROM user_bookmarks
		 WHERE telegram_id = ?
		 ORDER BY created_at DESC
		 LIMIT ?`, u.TelegramID, maxUserBookmarks)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Error cargando marcadores."})
		return
	}
	defer rows.Close()

	out := make([]UserBookmark, 0)
	for rows.Next() {
		var b UserBookmark
		if rows.Scan(&b.ID, &b.URL, &b.Title, &b.IDBOE, &b.Bloque, &b.ArtSlug, &b.Fecha, &b.Note, &b.Folder, &b.CreatedAt) == nil {
			out = append(out, b)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookmarks": out})
}

func (s *Server) handleUserBookmarksPost(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para guardar marcadores."})
		return
	}
	var b UserBookmark
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&b); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido."})
		return
	}
	uStr := safeRelativeURL(b.URL)
	if uStr == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "URL inválida."})
		return
	}
	if b.ID == "" {
		b.ID = newShortID()
	} else {
		b.ID = truncateStrWeb(b.ID, 64)
	}
	idBoe := strings.ToUpper(strings.TrimSpace(b.IDBOE))
	if !rxBOEID.MatchString(idBoe) {
		idBoe = ""
	}
	b.URL = uStr
	b.Title = truncateStrWeb(b.Title, 160)
	b.IDBOE = idBoe
	b.Bloque = truncateStrWeb(b.Bloque, 80)
	b.ArtSlug = truncateStrWeb(b.ArtSlug, 80)
	b.Fecha = sanitizeDate(b.Fecha)
	b.Note = truncateStrWeb(b.Note, 300)
	b.Folder = truncateStrWeb(b.Folder, 60)
	b.CreatedAt = time.Now().UTC().Format(time.RFC3339)

	var count int
	_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM user_bookmarks WHERE telegram_id = ?`, u.TelegramID).Scan(&count)
	if count >= maxUserBookmarks {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Has alcanzado el máximo de marcadores internos."})
		return
	}

	err := s.db.WithWriteLock(func() error {
		_, e := s.db.SQL().ExecContext(r.Context(),
			`INSERT INTO user_bookmarks(telegram_id, id, url, title, id_boe, bloque, art_slug, fecha, note, folder, created_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?)
			 ON CONFLICT(telegram_id, id) DO UPDATE SET
			   url=excluded.url, title=excluded.title, id_boe=excluded.id_boe,
			   bloque=excluded.bloque, art_slug=excluded.art_slug, fecha=excluded.fecha,
			   note=excluded.note, folder=excluded.folder`,
			u.TelegramID, b.ID, b.URL, b.Title, b.IDBOE, b.Bloque, b.ArtSlug, b.Fecha, b.Note, b.Folder, b.CreatedAt,
		)
		return e
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo guardar el marcador."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bookmark": b})
}

func (s *Server) handleUserBookmarksDelete(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para borrar marcadores."})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || len(id) > 64 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "ID inválido."})
		return
	}
	err := s.db.WithWriteLock(func() error {
		_, e := s.db.SQL().ExecContext(r.Context(),
			`DELETE FROM user_bookmarks WHERE telegram_id = ? AND id = ?`, u.TelegramID, id)
		return e
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo borrar el marcador."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUserFollowsGet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para ver tus seguimientos."})
		return
	}
	rows, err := s.db.SQL().QueryContext(r.Context(),
		`SELECT id_boe, titulo, created_at FROM user_law_follows WHERE telegram_id = ? ORDER BY created_at DESC LIMIT ?`,
		u.TelegramID, maxUserFollows)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Error cargando seguimientos."})
		return
	}
	defer rows.Close()

	out := make([]UserFollow, 0)
	for rows.Next() {
		var f UserFollow
		if rows.Scan(&f.IDBOE, &f.Titulo, &f.CreatedAt) == nil {
			out = append(out, f)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"follows": out})
}

func (s *Server) handleUserFollowStatus(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"loggedIn": false, "following": false})
		return
	}
	idBoe := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("idBoe")))
	if !rxBOEID.MatchString(idBoe) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "idBoe inválido."})
		return
	}
	var cnt int
	_ = s.db.SQL().QueryRowContext(r.Context(),
		`SELECT COUNT(*) FROM user_law_follows WHERE telegram_id = ? AND id_boe = ?`, u.TelegramID, idBoe).Scan(&cnt)
	writeJSON(w, http.StatusOK, map[string]any{"loggedIn": true, "following": cnt > 0})
}

func (s *Server) handleUserFollowsPost(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión con Telegram para recibir avisos por Telegram."})
		return
	}
	var body struct {
		IDBOE  string `json:"idBoe"`
		Titulo string `json:"titulo"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido."})
		return
	}
	idBoe := strings.ToUpper(strings.TrimSpace(body.IDBOE))
	if !rxBOEID.MatchString(idBoe) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "idBoe inválido."})
		return
	}
	titulo := truncateStrWeb(body.Titulo, 220)
	if titulo == "" {
		_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT titulo FROM normas WHERE id_boe = ?`, idBoe).Scan(&titulo)
	}
	var cnt int
	_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM user_law_follows WHERE telegram_id = ?`, u.TelegramID).Scan(&cnt)
	if cnt >= maxUserFollows {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Has alcanzado el límite de leyes seguidas."})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	err := s.db.WithWriteLock(func() error {
		_, e := s.db.SQL().ExecContext(r.Context(),
			`INSERT INTO user_law_follows(telegram_id, id_boe, titulo, created_at)
			 VALUES(?,?,?,?)
			 ON CONFLICT(telegram_id, id_boe) DO UPDATE SET titulo=excluded.titulo`,
			u.TelegramID, idBoe, titulo, now)
		return e
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo guardar el seguimiento."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"following": true,
		"idBoe":     idBoe,
		"botUrl":    s.telegramBotStartURL(),
	})
}

func (s *Server) handleUserFollowsDelete(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "No hay sesión activa."})
		return
	}
	idBoe := strings.ToUpper(strings.TrimSpace(r.PathValue("idBoe")))
	if !rxBOEID.MatchString(idBoe) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "idBoe inválido."})
		return
	}
	err := s.db.WithWriteLock(func() error {
		_, e := s.db.SQL().ExecContext(r.Context(),
			`DELETE FROM user_law_follows WHERE telegram_id = ? AND id_boe = ?`, u.TelegramID, idBoe)
		return e
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo cancelar el seguimiento."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "following": false})
}

func (s *Server) telegramBotStartURL() string {
	if s.tg == nil || !s.tg.IsConfigured() {
		return ""
	}
	u := s.tg.BotUsername()
	if u == "" {
		return ""
	}
	return "https://t.me/" + u + "?start=avisos"
}

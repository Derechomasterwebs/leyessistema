package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

const (
	aiChatTTL            = 30 * 24 * time.Hour
	aiChatExtendWindow   = 10 * 24 * time.Hour
	aiChatMaxPerUser     = 60
	aiChatMaxTitleChars  = 80
	aiChatMaxSummary     = 12000
	aiChatMaxMessagesRaw = 2 << 20 // 2 MiB per conversation JSON
)

var rxAIChatID = regexp.MustCompile(`^[a-zA-Z0-9_-]{3,64}$`)

type SyncedAIChat struct {
	ID              string          `json:"id"`
	Title           string          `json:"title"`
	Summary         string          `json:"summary"`
	SummarizedCount int             `json:"summarizedCount"`
	Messages        json.RawMessage `json:"messages"`
	Pending         bool            `json:"pending"`
	PendingError    string          `json:"pendingError,omitempty"`
	CreatedAt       int64           `json:"createdAt"`
	UpdatedAt       int64           `json:"updatedAt"`
	ExpiresAt       int64           `json:"expiresAt"`
}

var lastGlobalAIChatPurge int64 // unix seconds, throttled to every 15 min

func (s *Server) purgeExpiredAIChats(ctx context.Context, nowMs int64) {
	if s.db == nil {
		return
	}
	nowSec := nowMs / 1000
	last := atomic.LoadInt64(&lastGlobalAIChatPurge)
	if nowSec-last < 900 {
		return
	}
	if !atomic.CompareAndSwapInt64(&lastGlobalAIChatPurge, last, nowSec) {
		return
	}
	_, _ = s.db.SQL().ExecContext(ctx, `DELETE FROM user_ai_chats WHERE expires_at <= ?`, nowMs)
}

func (s *Server) handleUserAIChatsGet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para sincronizar tus chats."})
		return
	}
	nowMs := time.Now().UnixMilli()
	s.purgeExpiredAIChats(r.Context(), nowMs)

	// Lightweight version fingerprint so unchanged polls return 304 without reading message blobs.
	var cnt, maxUpd, maxExp, pendingSum int64
	if err := s.db.SQL().QueryRowContext(r.Context(), `
		SELECT COUNT(*), COALESCE(MAX(updated_at), 0), COALESCE(MAX(expires_at), 0), COALESCE(SUM(pending), 0)
		FROM user_ai_chats
		WHERE telegram_id = ? AND expires_at > ?
	`, u.TelegramID, nowMs).Scan(&cnt, &maxUpd, &maxExp, &pendingSum); err == nil {
		etag := fmt.Sprintf(`W/"%d-%d-%d-%d"`, cnt, maxUpd, maxExp, pendingSum)
		w.Header().Set("ETag", etag)
		if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	rows, err := s.db.SQL().QueryContext(r.Context(), `
		SELECT id, title, summary, summarized_count, messages_json, pending, pending_error, created_at, updated_at, expires_at
		FROM user_ai_chats
		WHERE telegram_id = ? AND expires_at > ?
		ORDER BY updated_at DESC
		LIMIT ?
	`, u.TelegramID, nowMs, aiChatMaxPerUser)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudieron cargar los chats."})
		return
	}
	defer rows.Close()

	chats := make([]SyncedAIChat, 0)
	for rows.Next() {
		var c SyncedAIChat
		var rawMsgs string
		var pendingInt int
		if err := rows.Scan(&c.ID, &c.Title, &c.Summary, &c.SummarizedCount, &rawMsgs, &pendingInt, &c.PendingError, &c.CreatedAt, &c.UpdatedAt, &c.ExpiresAt); err != nil {
			continue
		}
		if rawMsgs == "" || !json.Valid([]byte(rawMsgs)) {
			rawMsgs = "[]"
		}
		c.Messages = json.RawMessage(rawMsgs)
		c.Pending = pendingInt == 1
		chats = append(chats, c)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"chats":        chats,
		"serverTimeMs": nowMs,
	})
}

func (s *Server) handleUserAIChatPut(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para sincronizar tus chats."})
		return
	}
	chatID := strings.TrimSpace(r.PathValue("id"))
	if !rxAIChatID.MatchString(chatID) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "ID de conversación inválido."})
		return
	}

	var body struct {
		Title           string          `json:"title"`
		Summary         string          `json:"summary"`
		SummarizedCount int             `json:"summarizedCount"`
		Messages        json.RawMessage `json:"messages"`
		CreatedAt       int64           `json:"createdAt"`
		UpdatedAt       int64           `json:"updatedAt"`
		ExpiresAt       int64           `json:"expiresAt"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, aiChatMaxMessagesRaw+64<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "JSON inválido o conversación demasiado grande."})
		return
	}

	rawMsgs := strings.TrimSpace(string(body.Messages))
	if rawMsgs == "" {
		rawMsgs = "[]"
	}
	if len(rawMsgs) > aiChatMaxMessagesRaw || !json.Valid([]byte(rawMsgs)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Mensajes inválidos o demasiado grandes."})
		return
	}

	nowMs := time.Now().UnixMilli()
	maxExpMs := nowMs + aiChatTTL.Milliseconds()
	title := truncateStrWeb(strings.TrimSpace(body.Title), aiChatMaxTitleChars)
	if title == "" {
		title = "Consulta"
	}
	summary := truncateStrWeb(strings.TrimSpace(body.Summary), aiChatMaxSummary)
	summarizedCount := body.SummarizedCount
	if summarizedCount < 0 {
		summarizedCount = 0
	}
	createdAt := body.CreatedAt
	if createdAt <= 0 || createdAt > nowMs+60000 {
		createdAt = nowMs
	}
	updatedAt := body.UpdatedAt
	if updatedAt <= 0 || updatedAt > nowMs+60000 {
		updatedAt = nowMs
	}

	// Never let PUT extend an existing chat beyond its server-stored expiry or beyond +30d,
	// and never let a stale tab overwrite a newer server revision.
	var existingExp, existingUpd int64
	var existingPending int
	err := s.db.SQL().QueryRowContext(r.Context(), `SELECT expires_at, updated_at, pending FROM user_ai_chats WHERE telegram_id = ? AND id = ?`, u.TelegramID, chatID).Scan(&existingExp, &existingUpd, &existingPending)
	expiresAt := body.ExpiresAt
	if err == nil && existingExp > 0 {
		expiresAt = existingExp
	} else {
		if expiresAt <= nowMs || expiresAt > maxExpMs {
			expiresAt = maxExpMs
		}
	}

	// Do not clobber a server-side generation in progress.
	if err == nil && existingPending == 1 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "El servidor está generando una respuesta para esta conversación."})
		return
	}
	if err == nil && body.UpdatedAt > 0 && existingUpd > body.UpdatedAt {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "Existe una versión más reciente en el servidor.", "serverUpdatedAt": existingUpd})
		return
	}

	_, err = s.db.SQL().ExecContext(r.Context(), `
		INSERT INTO user_ai_chats (telegram_id, id, title, summary, summarized_count, messages_json, pending, pending_error, created_at, updated_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, '', ?, ?, ?)
		ON CONFLICT(telegram_id, id) DO UPDATE SET
			title = excluded.title,
			summary = excluded.summary,
			summarized_count = excluded.summarized_count,
			messages_json = excluded.messages_json,
			updated_at = excluded.updated_at,
			expires_at = excluded.expires_at
	`, u.TelegramID, chatID, title, summary, summarizedCount, rawMsgs, createdAt, updatedAt, expiresAt)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo guardar la conversación."})
		return
	}

	// Keep at most aiChatMaxPerUser chats per user (drop oldest).
	_, _ = s.db.SQL().ExecContext(r.Context(), `
		DELETE FROM user_ai_chats
		WHERE telegram_id = ? AND id NOT IN (
			SELECT id FROM user_ai_chats WHERE telegram_id = ? ORDER BY updated_at DESC LIMIT ?
		)
	`, u.TelegramID, u.TelegramID, aiChatMaxPerUser)

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "expiresAt": expiresAt})
}

func (s *Server) handleUserAIChatExtend(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para prorrogar chats."})
		return
	}
	chatID := strings.TrimSpace(r.PathValue("id"))
	if !rxAIChatID.MatchString(chatID) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "ID inválido."})
		return
	}

	nowMs := time.Now().UnixMilli()
	var expiresAt int64
	err := s.db.SQL().QueryRowContext(r.Context(), `SELECT expires_at FROM user_ai_chats WHERE telegram_id = ? AND id = ?`, u.TelegramID, chatID).Scan(&expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Conversación no encontrada."})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo consultar la conversación."})
		return
	}
	if expiresAt <= nowMs {
		_, _ = s.db.SQL().ExecContext(r.Context(), `DELETE FROM user_ai_chats WHERE telegram_id = ? AND id = ?`, u.TelegramID, chatID)
		writeJSON(w, http.StatusGone, map[string]any{"error": "La conversación ya ha caducado."})
		return
	}
	if expiresAt-nowMs > aiChatExtendWindow.Milliseconds() {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":     "Solo puedes prorrogar una conversación cuando falten 10 días o menos para su caducidad.",
			"expiresAt": expiresAt,
		})
		return
	}

	newExp := expiresAt + aiChatTTL.Milliseconds()
	_, err = s.db.SQL().ExecContext(r.Context(), `UPDATE user_ai_chats SET expires_at = ? WHERE telegram_id = ? AND id = ?`, newExp, u.TelegramID, chatID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "No se pudo prorrogar la conversación."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "expiresAt": newExp})
}

func (s *Server) handleUserAIChatDelete(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origen no autorizado."})
		return
	}
	u, ok := s.currentAIUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Inicia sesión para borrar chats."})
		return
	}
	chatID := strings.TrimSpace(r.PathValue("id"))
	if !rxAIChatID.MatchString(chatID) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "ID inválido."})
		return
	}
	_, _ = s.db.SQL().ExecContext(r.Context(), `DELETE FROM user_ai_chats WHERE telegram_id = ? AND id = ?`, u.TelegramID, chatID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// serverAIChatPersist stores the user prompt before calling the LLM and writes the assistant reply
// back to SQLite even if the client disconnects or closes the browser mid-generation.
func (s *Server) persistAIChatPending(ctx context.Context, telegramID int64, chatID, title, summary string, summarizedCount int, history []map[string]any, userMsg map[string]any) {
	if s.db == nil || !rxAIChatID.MatchString(chatID) {
		return
	}
	nowMs := time.Now().UnixMilli()
	var existingRaw string
	var existingCreated, existingExp int64
	err := s.db.SQL().QueryRowContext(ctx, `SELECT messages_json, created_at, expires_at FROM user_ai_chats WHERE telegram_id = ? AND id = ?`, telegramID, chatID).
		Scan(&existingRaw, &existingCreated, &existingExp)

	var msgs []map[string]any
	if err == nil && existingRaw != "" {
		_ = json.Unmarshal([]byte(existingRaw), &msgs)
	}
	if len(msgs) == 0 && len(history) > 0 {
		msgs = append(msgs, history...)
	}
	msgs = append(msgs, userMsg)
	rawBytes, _ := json.Marshal(msgs)
	if len(rawBytes) > aiChatMaxMessagesRaw {
		return
	}

	createdAt := existingCreated
	if createdAt <= 0 {
		createdAt = nowMs
	}
	expiresAt := existingExp
	minExp := nowMs + aiChatTTL.Milliseconds()
	if expiresAt < minExp {
		expiresAt = minExp
	}
	cleanTitle := truncateStrWeb(strings.TrimSpace(title), aiChatMaxTitleChars)
	if cleanTitle == "" {
		cleanTitle = "Consulta"
	}

	_, _ = s.db.SQL().ExecContext(ctx, `
		INSERT INTO user_ai_chats (telegram_id, id, title, summary, summarized_count, messages_json, pending, pending_error, created_at, updated_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, '', ?, ?, ?)
		ON CONFLICT(telegram_id, id) DO UPDATE SET
			title = CASE WHEN user_ai_chats.title = '' THEN excluded.title ELSE user_ai_chats.title END,
			summary = excluded.summary,
			summarized_count = excluded.summarized_count,
			messages_json = excluded.messages_json,
			pending = 1,
			pending_error = '',
			updated_at = excluded.updated_at,
			expires_at = excluded.expires_at
	`, telegramID, chatID, cleanTitle, truncateStrWeb(summary, aiChatMaxSummary), summarizedCount, string(rawBytes), createdAt, nowMs, expiresAt)
}

func (s *Server) persistAIChatResult(ctx context.Context, telegramID int64, chatID string, assistantMsg map[string]any, summary string, summarizedCount int, hasSummary bool) {
	if s.db == nil || !rxAIChatID.MatchString(chatID) {
		return
	}
	nowMs := time.Now().UnixMilli()
	var existingRaw, existingSummary string
	var existingCount int
	err := s.db.SQL().QueryRowContext(ctx, `SELECT messages_json, summary, summarized_count FROM user_ai_chats WHERE telegram_id = ? AND id = ?`, telegramID, chatID).
		Scan(&existingRaw, &existingSummary, &existingCount)
	if err != nil {
		return
	}
	var msgs []map[string]any
	_ = json.Unmarshal([]byte(existingRaw), &msgs)
	msgs = append(msgs, assistantMsg)
	rawBytes, _ := json.Marshal(msgs)
	if len(rawBytes) > aiChatMaxMessagesRaw {
		rawBytes = []byte(existingRaw)
	}
	finalSummary := existingSummary
	finalCount := existingCount
	if hasSummary {
		finalSummary = truncateStrWeb(summary, aiChatMaxSummary)
		finalCount = summarizedCount
	}
	_, _ = s.db.SQL().ExecContext(ctx, `
		UPDATE user_ai_chats
		SET messages_json = ?, summary = ?, summarized_count = ?, pending = 0, pending_error = '', updated_at = ?
		WHERE telegram_id = ? AND id = ?
	`, string(rawBytes), finalSummary, finalCount, nowMs, telegramID, chatID)
}

func (s *Server) persistAIChatError(ctx context.Context, telegramID int64, chatID, errMsg string) {
	if s.db == nil || !rxAIChatID.MatchString(chatID) {
		return
	}
	_, _ = s.db.SQL().ExecContext(ctx, `
		UPDATE user_ai_chats
		SET pending = 0, pending_error = ?, updated_at = ?
		WHERE telegram_id = ? AND id = ?
	`, truncateStrWeb(errMsg, 400), time.Now().UnixMilli(), telegramID, chatID)
}

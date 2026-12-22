package telegram

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/config"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

const (
	SessionCookieName = "lex_ai_session"
	sessionTTL        = 30 * 24 * time.Hour
	maxAuthAge        = 24 * time.Hour
)

// LoginPayload matches the JSON/object returned by the Telegram Login Widget.
type LoginPayload struct {
	ID          int64  `json:"id"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	Username    string `json:"username"`
	PhotoURL    string `json:"photo_url"`
	AuthDate    int64  `json:"auth_date"`
	Hash        string `json:"hash"`
	RequestNote string `json:"request_note"`
}

// User represents a Telegram user registered for the AI chat.
type User struct {
	TelegramID      int64  `json:"telegramId"`
	Username        string `json:"username"`
	FirstName       string `json:"firstName"`
	LastName        string `json:"lastName"`
	PhotoURL        string `json:"photoUrl"`
	Status          string `json:"status"` // pending | approved | rejected | revoked
	IsApprover      bool   `json:"isApprover"`
	DailyLimit      int    `json:"dailyLimit"`
	RequestNote     string `json:"requestNote"`
	LastIP          string `json:"lastIp"`
	UserAgent       string `json:"userAgent"`
	ApprovedBy      int64  `json:"approvedBy"`
	ApprovedByLabel string `json:"approvedByLabel"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
	LastLoginAt     string `json:"lastLoginAt"`
	UsedToday       int    `json:"usedToday"`
}

func (u User) DisplayName() string {
	full := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if full != "" {
		return full
	}
	if u.Username != "" {
		return "@" + u.Username
	}
	return fmt.Sprintf("ID %d", u.TelegramID)
}

// VerifyLoginPayload verifies the official Telegram Login Widget HMAC-SHA256 signature.
func VerifyLoginPayload(p LoginPayload, botToken string, now time.Time) error {
	if strings.TrimSpace(botToken) == "" {
		return fmt.Errorf("bot de Telegram no configurado")
	}
	if p.ID <= 0 || strings.TrimSpace(p.Hash) == "" || p.AuthDate <= 0 {
		return fmt.Errorf("datos de autenticación de Telegram incompletos")
	}
	if now.Unix()-p.AuthDate > int64(maxAuthAge.Seconds()) || p.AuthDate-now.Unix() > 300 {
		return fmt.Errorf("la firma de Telegram ha caducado; vuelve a pulsar el botón")
	}

	fields := map[string]string{
		"id":        strconv.FormatInt(p.ID, 10),
		"auth_date": strconv.FormatInt(p.AuthDate, 10),
	}
	if p.FirstName != "" {
		fields["first_name"] = p.FirstName
	}
	if p.LastName != "" {
		fields["last_name"] = p.LastName
	}
	if p.Username != "" {
		fields["username"] = p.Username
	}
	if p.PhotoURL != "" {
		fields["photo_url"] = p.PhotoURL
	}

	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var lines []string
	for _, k := range keys {
		lines = append(lines, k+"="+fields[k])
	}
	dataCheckString := strings.Join(lines, "\n")

	secretKey := sha256.Sum256([]byte(strings.TrimSpace(botToken)))
	mac := hmac.New(sha256.New, secretKey[:])
	mac.Write([]byte(dataCheckString))
	expectedHex := hex.EncodeToString(mac.Sum(nil))
	gotHex := strings.ToLower(strings.TrimSpace(p.Hash))

	if subtle.ConstantTimeCompare([]byte(expectedHex), []byte(gotHex)) != 1 {
		return fmt.Errorf("firma criptográfica de Telegram inválida")
	}
	return nil
}

// Service manages AI chat Telegram users, sessions, quotas, and the optional approval bot.
type Service struct {
	db     *db.DB
	cfgMu  sync.RWMutex
	cfg    config.Config
	client *http.Client

	pollMu     sync.Mutex
	pollCancel context.CancelFunc
	pollToken  string
}

func NewService(database *db.DB, cfg config.Config) *Service {
	return &Service{
		db:     database,
		cfg:    cfg,
		client: &http.Client{Timeout: 40 * time.Second},
	}
}

func (s *Service) getConfig() config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

// UpdateConfig applies new bot/limit config live and restarts polling if the token changed.
func (s *Service) UpdateConfig(ctx context.Context, cfg config.Config) {
	s.cfgMu.Lock()
	s.cfg = cfg
	s.cfgMu.Unlock()
	s.RestartBot(ctx)
}

func (s *Service) BotUsername() string {
	return strings.TrimPrefix(strings.TrimSpace(s.getConfig().TelegramBotUsername), "@")
}

func (s *Service) BotToken() string {
	return strings.TrimSpace(s.getConfig().TelegramBotToken)
}

func (s *Service) IsConfigured() bool {
	c := s.getConfig()
	return strings.TrimSpace(c.TelegramBotToken) != "" && strings.TrimSpace(c.TelegramBotUsername) != ""
}

func sanitizePhotoURL(raw string) string {
	u := strings.TrimSpace(raw)
	if strings.HasPrefix(u, "https://") {
		return truncateStr(u, 300)
	}
	return ""
}

// UpsertLoginUser saves or updates a user after Telegram HMAC verification.
// Returns (user, isNewPending, error).
func (s *Service) UpsertLoginUser(ctx context.Context, p LoginPayload, ip, ua string) (User, bool, error) {
	cfg := s.getConfig()
	now := time.Now().UTC().Format(time.RFC3339)
	ua = truncateStr(strings.TrimSpace(ua), 220)
	note := truncateStr(strings.TrimSpace(p.RequestNote), 350)
	ip = truncateStr(strings.TrimSpace(ip), 64)
	photo := sanitizePhotoURL(p.PhotoURL)
	p.PhotoURL = photo

	var existingStatus string
	var existingApprover int
	err := s.db.SQL().QueryRowContext(ctx,
		`SELECT status, is_approver FROM ai_users WHERE telegram_id = ?`, p.ID).
		Scan(&existingStatus, &existingApprover)

	isNew := err == sql.ErrNoRows
	isRoot := cfg.TelegramRootApproverID > 0 && p.ID == cfg.TelegramRootApproverID

	status := existingStatus
	isApprover := existingApprover
	if isNew {
		if isRoot {
			status = "approved"
			isApprover = 1
		} else {
			status = "pending"
			isApprover = 0
		}
	} else if isRoot {
		status = "approved"
		isApprover = 1
	}

	err = s.db.WithWriteLock(func() error {
		if isNew {
			_, e := s.db.SQL().ExecContext(ctx,
				`INSERT INTO ai_users(
					telegram_id, username, first_name, last_name, photo_url,
					status, is_approver, daily_limit, request_note, last_ip, user_agent,
					created_at, updated_at, last_login_at
				) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				p.ID, p.Username, p.FirstName, p.LastName, p.PhotoURL,
				status, isApprover, 0, note, ip, ua,
				now, now, now,
			)
			return e
		}
		_, e := s.db.SQL().ExecContext(ctx,
			`UPDATE ai_users
			 SET username=?, first_name=?, last_name=?, photo_url=?,
			     status=?, is_approver=?, last_ip=?, user_agent=?,
			     request_note=CASE WHEN ? <> '' THEN ? ELSE request_note END,
			     updated_at=?, last_login_at=?
			 WHERE telegram_id=?`,
			p.Username, p.FirstName, p.LastName, p.PhotoURL,
			status, isApprover, ip, ua,
			note, note,
			now, now, p.ID,
		)
		return e
	})
	if err != nil {
		return User{}, false, err
	}

	u, err := s.GetUser(ctx, p.ID)
	if err != nil {
		return User{}, false, err
	}
	return u, isNew && status == "pending", nil
}

func (s *Service) GetUser(ctx context.Context, telegramID int64) (User, error) {
	today := time.Now().UTC().Format("2006-01-02")
	var u User
	var isApp int
	err := s.db.SQL().QueryRowContext(ctx,
		`SELECT u.telegram_id, u.username, u.first_name, u.last_name, u.photo_url,
		        u.status, u.is_approver, u.daily_limit, u.request_note, u.last_ip, u.user_agent,
		        u.approved_by, u.approved_by_label, u.created_at, u.updated_at, u.last_login_at,
		        COALESCE(us.requests_count, 0)
		 FROM ai_users u
		 LEFT JOIN ai_usage us ON us.telegram_id = u.telegram_id AND us.fecha_utc = ?
		 WHERE u.telegram_id = ?`, today, telegramID).
		Scan(&u.TelegramID, &u.Username, &u.FirstName, &u.LastName, &u.PhotoURL,
			&u.Status, &isApp, &u.DailyLimit, &u.RequestNote, &u.LastIP, &u.UserAgent,
			&u.ApprovedBy, &u.ApprovedByLabel, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt,
			&u.UsedToday)
	u.IsApprover = isApp == 1
	return u, err
}

func (s *Service) ListUsers(ctx context.Context, statusFilter string) ([]User, error) {
	today := time.Now().UTC().Format("2006-01-02")
	query := `SELECT u.telegram_id, u.username, u.first_name, u.last_name, u.photo_url,
		        u.status, u.is_approver, u.daily_limit, u.request_note, u.last_ip, u.user_agent,
		        u.approved_by, u.approved_by_label, u.created_at, u.updated_at, u.last_login_at,
		        COALESCE(us.requests_count, 0)
		 FROM ai_users u
		 LEFT JOIN ai_usage us ON us.telegram_id = u.telegram_id AND us.fecha_utc = ?`
	var args []any
	args = append(args, today)
	if statusFilter != "" && statusFilter != "all" {
		query += ` WHERE u.status = ?`
		args = append(args, statusFilter)
	}
	query += ` ORDER BY CASE u.status WHEN 'pending' THEN 0 WHEN 'approved' THEN 1 ELSE 2 END, u.updated_at DESC LIMIT 300`

	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []User
	for rows.Next() {
		var u User
		var isApp int
		if err := rows.Scan(&u.TelegramID, &u.Username, &u.FirstName, &u.LastName, &u.PhotoURL,
			&u.Status, &isApp, &u.DailyLimit, &u.RequestNote, &u.LastIP, &u.UserAgent,
			&u.ApprovedBy, &u.ApprovedByLabel, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt,
			&u.UsedToday); err == nil {
			u.IsApprover = isApp == 1
			out = append(out, u)
		}
	}
	return out, nil
}

// SetUserStatus updates a user's status (approved | rejected | revoked | pending).
// Revoking or rejecting also invalidates all active AI sessions immediately.
func (s *Service) SetUserStatus(ctx context.Context, telegramID int64, status string, actorID int64, actorLabel string) error {
	switch status {
	case "pending", "approved", "rejected", "revoked":
	default:
		return fmt.Errorf("estado inválido: %s", status)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	err := s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx,
			`UPDATE ai_users SET status=?, approved_by=?, approved_by_label=?, updated_at=? WHERE telegram_id=?`,
			status, actorID, actorLabel, now, telegramID,
		); e != nil {
			return e
		}
		if status == "revoked" || status == "rejected" {
			_, _ = tx.ExecContext(ctx, `DELETE FROM ai_sessions WHERE telegram_id=?`, telegramID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Best-effort DM notification to the user.
	if s.IsConfigured() {
		go s.notifyUserStatusChange(context.Background(), telegramID, status)
	}
	return nil
}

func (s *Service) SetApprover(ctx context.Context, telegramID int64, isApprover bool) error {
	val := 0
	if isApprover {
		val = 1
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return s.db.WithWriteLock(func() error {
		_, err := s.db.SQL().ExecContext(ctx,
			`UPDATE ai_users SET is_approver=?, updated_at=? WHERE telegram_id=?`,
			val, now, telegramID,
		)
		return err
	})
}

func (s *Service) SetDailyLimit(ctx context.Context, telegramID int64, limit int) error {
	if limit < 0 {
		limit = 0
	}
	if limit > 10000 {
		limit = 10000
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return s.db.WithWriteLock(func() error {
		_, err := s.db.SQL().ExecContext(ctx,
			`UPDATE ai_users SET daily_limit=?, updated_at=? WHERE telegram_id=?`,
			limit, now, telegramID,
		)
		return err
	})
}

func (s *Service) EffectiveLimit(u User) int {
	if u.DailyLimit > 0 {
		return u.DailyLimit
	}
	cfg := s.getConfig()
	if cfg.AIChatDailyLimit > 0 {
		return cfg.AIChatDailyLimit
	}
	return 40
}

// CreateSession generates a cryptographically random opaque session token stored hashed in SQLite.
func (s *Service) CreateSession(ctx context.Context, telegramID int64) (rawToken string, expiresAt time.Time, err error) {
	rawBytes := make([]byte, 32)
	if _, err = rand.Read(rawBytes); err != nil {
		return "", time.Time{}, err
	}
	rawToken = hex.EncodeToString(rawBytes)
	hash := hashToken(rawToken)
	now := time.Now().UTC()
	expiresAt = now.Add(sessionTTL)

	err = s.db.WithWriteLock(func() error {
		_, e := s.db.SQL().ExecContext(ctx,
			`INSERT INTO ai_sessions(token_hash, telegram_id, created_at, expires_at, last_used_at)
			 VALUES(?,?,?,?,?)`,
			hash, telegramID, now.Format(time.RFC3339), expiresAt.Format(time.RFC3339), now.Format(time.RFC3339),
		)
		return e
	})
	return rawToken, expiresAt, err
}

func (s *Service) ValidateSession(ctx context.Context, rawToken string) (User, bool) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return User{}, false
	}
	hash := hashToken(rawToken)
	var telegramID int64
	var expStr string
	err := s.db.SQL().QueryRowContext(ctx,
		`SELECT telegram_id, expires_at FROM ai_sessions WHERE token_hash = ?`, hash).
		Scan(&telegramID, &expStr)
	if err != nil {
		return User{}, false
	}
	exp, err := time.Parse(time.RFC3339, expStr)
	if err != nil || time.Now().UTC().After(exp) {
		_ = s.DeleteSession(ctx, rawToken)
		return User{}, false
	}
	u, err := s.GetUser(ctx, telegramID)
	if err != nil {
		return User{}, false
	}
	return u, true
}

func (s *Service) DeleteSession(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	hash := hashToken(rawToken)
	return s.db.WithWriteLock(func() error {
		_, err := s.db.SQL().ExecContext(ctx, `DELETE FROM ai_sessions WHERE token_hash = ?`, hash)
		return err
	})
}

// DeleteUser permanently deletes a user's AI record, active sessions and daily usage stats.
func (s *Service) DeleteUser(ctx context.Context, telegramID int64) error {
	return s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM ai_sessions WHERE telegram_id = ?`, telegramID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM ai_usage WHERE telegram_id = ?`, telegramID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM ai_users WHERE telegram_id = ?`, telegramID); err != nil {
			return err
		}
		return nil
	})
}

// CheckAndConsumeQuota enforces per-user and global daily request caps atomically.
func (s *Service) CheckAndConsumeQuota(ctx context.Context, u User) (used, limit int, err error) {
	cfg := s.getConfig()
	limit = s.EffectiveLimit(u)
	globalLimit := cfg.AIChatGlobalLimit
	if globalLimit <= 0 {
		globalLimit = 400
	}
	today := time.Now().UTC().Format("2006-01-02")

	err = s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		var userCount, globalCount int
		_ = tx.QueryRowContext(ctx,
			`SELECT requests_count FROM ai_usage WHERE telegram_id = ? AND fecha_utc = ?`, u.TelegramID, today).
			Scan(&userCount)
		_ = tx.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(requests_count), 0) FROM ai_usage WHERE fecha_utc = ?`, today).
			Scan(&globalCount)

		if userCount >= limit {
			used = userCount
			return fmt.Errorf("has alcanzado tu límite diario de %d consultas IA", limit)
		}
		if globalCount >= globalLimit {
			used = userCount
			return fmt.Errorf("se ha alcanzado el límite diario global del servidor (%d consultas); inténtalo mañana o usa tu propia API", globalLimit)
		}
		if _, e := tx.ExecContext(ctx,
			`INSERT INTO ai_usage(telegram_id, fecha_utc, requests_count) VALUES(?, ?, 1)
			 ON CONFLICT(telegram_id, fecha_utc) DO UPDATE SET requests_count = requests_count + 1`,
			u.TelegramID, today,
		); e != nil {
			return e
		}
		used = userCount + 1
		return nil
	})
	return used, limit, err
}

// ApproverIDs returns all Telegram IDs allowed to approve/reject AI users in the bot chat.
func (s *Service) ApproverIDs(ctx context.Context) []int64 {
	seen := map[int64]bool{}
	var ids []int64
	if root := s.getConfig().TelegramRootApproverID; root > 0 {
		seen[root] = true
		ids = append(ids, root)
	}
	rows, err := s.db.SQL().QueryContext(ctx, `SELECT telegram_id FROM ai_users WHERE is_approver = 1 AND status = 'approved'`)
	if err == nil {
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		_ = rows.Close()
	}
	return ids
}

func (s *Service) isApprover(ctx context.Context, telegramID int64) bool {
	for _, id := range s.ApproverIDs(ctx) {
		if id == telegramID {
			return true
		}
	}
	return false
}

// NotifyNewRequest sends rich user info and inline approve/reject/revoke buttons to all approvers.
func (s *Service) NotifyNewRequest(ctx context.Context, u User) {
	token := strings.TrimSpace(s.getConfig().TelegramBotToken)
	if token == "" {
		return
	}
	approvers := s.ApproverIDs(ctx)
	if len(approvers) == 0 {
		log.Printf("[telegram] solicitud pendiente de %d (%s) pero no hay aprobadores configurados", u.TelegramID, u.DisplayName())
		return
	}

	var sb strings.Builder
	sb.WriteString("<b>🔔 Nueva solicitud de acceso — Chat IA</b>\n\n")
	fmt.Fprintf(&sb, "👤 <b>Nombre:</b> %s\n", html.EscapeString(u.DisplayName()))
	if u.Username != "" {
		fmt.Fprintf(&sb, "🔗 <b>Usuario:</b> @%s\n", html.EscapeString(u.Username))
	} else {
		sb.WriteString("🔗 <b>Usuario:</b> <i>(sin @username)</i>\n")
	}
	fmt.Fprintf(&sb, "🆔 <b>Telegram ID:</b> <code>%d</code>\n", u.TelegramID)
	if u.RequestNote != "" {
		fmt.Fprintf(&sb, "💬 <b>Nota:</b> %s\n", html.EscapeString(u.RequestNote))
	}
	if u.LastIP != "" {
		fmt.Fprintf(&sb, "🌐 <b>IP:</b> <code>%s</code>\n", html.EscapeString(u.LastIP))
	}
	if u.UserAgent != "" {
		fmt.Fprintf(&sb, "📱 <b>Cliente:</b> %s\n", html.EscapeString(truncateStr(u.UserAgent, 90)))
	}
	if safePhoto := sanitizePhotoURL(u.PhotoURL); safePhoto != "" {
		fmt.Fprintf(&sb, "🖼 <b>Foto:</b> <a href=\"%s\">Ver avatar</a>\n", html.EscapeString(safePhoto))
	}
	fmt.Fprintf(&sb, "📅 <b>Fecha:</b> %s", html.EscapeString(u.CreatedAt))

	markup := map[string]any{
		"inline_keyboard": [][]map[string]string{
			{
				{"text": "✅ Aprobar", "callback_data": fmt.Sprintf("ai_approve:%d", u.TelegramID)},
				{"text": "❌ Rechazar", "callback_data": fmt.Sprintf("ai_reject:%d", u.TelegramID)},
			},
			{
				{"text": "🚫 Desautorizar / Revocar", "callback_data": fmt.Sprintf("ai_revoke:%d", u.TelegramID)},
			},
		},
	}

	for _, adminID := range approvers {
		_ = s.botCall(ctx, token, "sendMessage", map[string]any{
			"chat_id":                  adminID,
			"text":                     sb.String(),
			"parse_mode":               "HTML",
			"disable_web_page_preview": true,
			"reply_markup":             markup,
		}, nil)
	}
}

func (s *Service) notifyUserStatusChange(ctx context.Context, telegramID int64, status string) {
	token := strings.TrimSpace(s.getConfig().TelegramBotToken)
	if token == "" {
		return
	}
	var msg string
	switch status {
	case "approved":
		msg = "✅ <b>¡Acceso aprobado!</b> Ya puedes usar el Chat IA integrado en " + html.EscapeString(s.getConfig().SiteURL)
	case "rejected":
		msg = "❌ Tu solicitud de acceso al Chat IA no ha sido aprobada en este momento."
	case "revoked":
		msg = "🚫 Tu acceso al Chat IA ha sido revocado por un administrador."
	default:
		return
	}
	_ = s.botCall(ctx, token, "sendMessage", map[string]any{
		"chat_id":    telegramID,
		"text":       msg,
		"parse_mode": "HTML",
	}, nil)
}

// StartBot begins Telegram long polling in background if TELEGRAM_BOT_TOKEN is set.
func (s *Service) StartBot(parent context.Context) {
	s.RestartBot(parent)
}

func (s *Service) RestartBot(parent context.Context) {
	s.pollMu.Lock()
	defer s.pollMu.Unlock()

	token := strings.TrimSpace(s.getConfig().TelegramBotToken)
	if s.pollCancel != nil && token == s.pollToken {
		return
	}
	if s.pollCancel != nil {
		s.pollCancel()
		s.pollCancel = nil
		s.pollToken = ""
	}
	if token == "" {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.pollCancel = cancel
	s.pollToken = token
	go s.pollLoop(ctx, token)
}

func (s *Service) pollLoop(ctx context.Context, token string) {
	log.Println("[telegram] bot de aprobación iniciado (long polling)")
	var offset int64
	for {
		if ctx.Err() != nil {
			log.Println("[telegram] bot de aprobación detenido")
			return
		}
		var resp struct {
			OK     bool `json:"ok"`
			Result []struct {
				UpdateID      int64 `json:"update_id"`
				Message       *struct {
					MessageID int64  `json:"message_id"`
					Text      string `json:"text"`
					From      struct {
						ID        int64  `json:"id"`
						Username  string `json:"username"`
						FirstName string `json:"first_name"`
					} `json:"from"`
					Chat struct {
						ID int64 `json:"id"`
					} `json:"chat"`
				} `json:"message"`
				CallbackQuery *struct {
					ID   string `json:"id"`
					Data string `json:"data"`
					From struct {
						ID        int64  `json:"id"`
						Username  string `json:"username"`
						FirstName string `json:"first_name"`
					} `json:"from"`
					Message *struct {
						MessageID int64 `json:"message_id"`
						Chat      struct {
							ID int64 `json:"id"`
						} `json:"chat"`
					} `json:"message"`
				} `json:"callback_query"`
			} `json:"result"`
		}

		err := s.botCall(ctx, token, "getUpdates", map[string]any{
			"offset":          offset,
			"timeout":         25,
			"allowed_updates": []string{"message", "callback_query"},
		}, &resp)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}

		for _, upd := range resp.Result {
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
			}
			if upd.CallbackQuery != nil {
				cq := upd.CallbackQuery
				s.handleCallback(ctx, token, cq.ID, cq.Data, cq.From.ID, cq.From.FirstName, cq.From.Username, cq.Message)
			} else if upd.Message != nil {
				m := upd.Message
				s.handleBotCommand(ctx, token, m.Chat.ID, m.From.ID, m.From.FirstName, m.From.Username, m.Text)
			}
		}
	}
}

func (s *Service) handleCallback(ctx context.Context, token, cqID, data string, fromID int64, fromName, fromUser string, msg *struct {
	MessageID int64 `json:"message_id"`
	Chat      struct {
		ID int64 `json:"id"`
	} `json:"chat"`
}) {
	if !s.isApprover(ctx, fromID) {
		_ = s.botCall(ctx, token, "answerCallbackQuery", map[string]any{
			"callback_query_id": cqID,
			"text":              "No tienes permisos para aprobar usuarios.",
			"show_alert":        true,
		}, nil)
		return
	}

	action, rawID, ok := strings.Cut(data, ":")
	if !ok {
		return
	}
	targetID, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || targetID <= 0 {
		return
	}

	var status, label string
	switch action {
	case "ai_approve":
		status, label = "approved", "✅ APROBADO"
	case "ai_reject":
		status, label = "rejected", "❌ RECHAZADO"
	case "ai_revoke":
		status, label = "revoked", "🚫 REVOCADO"
	default:
		return
	}

	actorLabel := strings.TrimSpace(fromName)
	if fromUser != "" {
		actorLabel += " (@" + fromUser + ")"
	}
	if err := s.SetUserStatus(ctx, targetID, status, fromID, actorLabel); err != nil {
		_ = s.botCall(ctx, token, "answerCallbackQuery", map[string]any{
			"callback_query_id": cqID,
			"text":              "Error: " + err.Error(),
			"show_alert":        true,
		}, nil)
		return
	}

	_ = s.botCall(ctx, token, "answerCallbackQuery", map[string]any{
		"callback_query_id": cqID,
		"text":              label,
	}, nil)

	if msg != nil {
		_ = s.botCall(ctx, token, "editMessageReplyMarkup", map[string]any{
			"chat_id":      msg.Chat.ID,
			"message_id":   msg.MessageID,
			"reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{}},
		}, nil)
		_ = s.botCall(ctx, token, "sendMessage", map[string]any{
			"chat_id":    msg.Chat.ID,
			"text":       fmt.Sprintf("%s — Usuario <code>%d</code> actualizado por %s.", label, targetID, html.EscapeString(actorLabel)),
			"parse_mode": "HTML",
		}, nil)
	}
}

func (s *Service) handleBotCommand(ctx context.Context, token string, chatID, fromID int64, fromName, fromUser, text string) {
	cmdLine := strings.TrimSpace(text)
	if !strings.HasPrefix(cmdLine, "/") {
		return
	}
	parts := strings.Fields(cmdLine)
	cmd := strings.ToLower(strings.Split(parts[0], "@")[0])

	if cmd == "/start" {
		if s.isApprover(ctx, fromID) {
			_ = s.botCall(ctx, token, "sendMessage", map[string]any{
				"chat_id":    chatID,
				"text":       "<b>Panel de aprobaciones Chat IA</b>\nComandos disponibles:\n• /pendientes — Ver solicitudes pendientes\n• /aprobar &lt;id&gt;\n• /rechazar &lt;id&gt;\n• /revocar &lt;id&gt;\n\nTambién recibirás aquí los PDFs y avisos de las leyes que sigas.",
				"parse_mode": "HTML",
			}, nil)
		} else {
			_ = s.botCall(ctx, token, "sendMessage", map[string]any{
				"chat_id":    chatID,
				"text":       fmt.Sprintf("✅ <b>¡Canal activado, %s!</b>\nA partir de ahora podremos enviarte:\n• PDFs generados en segundo plano.\n• Avisos cuando cambien las leyes que sigas.\n\n<i>Nota:</i> tu cuenta ya sirve para sincronizar pestañas y marcadores. El uso de la IA con nuestras APIs sigue requiriendo aprobación del administrador.\n\nTu Telegram ID: <code>%d</code>", html.EscapeString(fromName), fromID),
				"parse_mode": "HTML",
			}, nil)
		}
		return
	}

	if !s.isApprover(ctx, fromID) {
		return
	}

	actorLabel := strings.TrimSpace(fromName)
	if fromUser != "" {
		actorLabel += " (@" + fromUser + ")"
	}

	switch cmd {
	case "/pendientes":
		users, err := s.ListUsers(ctx, "pending")
		if err != nil || len(users) == 0 {
			_ = s.botCall(ctx, token, "sendMessage", map[string]any{
				"chat_id": chatID,
				"text":    "No hay solicitudes pendientes.",
			}, nil)
			return
		}
		for _, u := range users {
			s.NotifyNewRequest(ctx, u)
		}
	case "/aprobar", "/rechazar", "/revocar":
		if len(parts) < 2 {
			_ = s.botCall(ctx, token, "sendMessage", map[string]any{
				"chat_id": chatID,
				"text":    "Uso: " + cmd + " <telegram_id>",
			}, nil)
			return
		}
		targetID, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return
		}
		st := map[string]string{"/aprobar": "approved", "/rechazar": "rejected", "/revocar": "revoked"}[cmd]
		if err := s.SetUserStatus(ctx, targetID, st, fromID, actorLabel); err == nil {
			_ = s.botCall(ctx, token, "sendMessage", map[string]any{
				"chat_id":    chatID,
				"text":       fmt.Sprintf("Usuario <code>%d</code> marcado como <b>%s</b>.", targetID, st),
				"parse_mode": "HTML",
			}, nil)
		}
	}
}

func (s *Service) botCall(ctx context.Context, token, method string, payload any, out any) error {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/%s", token, method)
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("telegram %s request error", method)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		cleaned := strings.ReplaceAll(err.Error(), token, "[REDACTED]")
		return fmt.Errorf("telegram %s network error: %s", method, cleaned)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("telegram %s read error", method)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("telegram %s http %d: %s", method, resp.StatusCode, truncateStr(strings.ReplaceAll(string(body), token, "[REDACTED]"), 160))
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

func (s *Service) SendDocument(ctx context.Context, chatID int64, filename, filePath, caption string) error {
	token := strings.TrimSpace(s.getConfig().TelegramBotToken)
	if token == "" {
		return fmt.Errorf("bot de Telegram no configurado")
	}
	if chatID <= 0 {
		return fmt.Errorf("chat_id inválido")
	}
	st, err := os.Stat(filePath)
	if err != nil {
		return fmt.Errorf("no se pudo leer el PDF: %w", err)
	}
	// Telegram Bot API limit for sendDocument is 50 MB; fallback to a download link if larger.
	const maxTelegramFileBytes = 49 << 20
	if st.Size() > maxTelegramFileBytes {
		idBoe := strings.TrimSuffix(filepath.Base(filename), ".pdf")
		if idx := strings.Index(idBoe, "-20"); idx > 0 {
			idBoe = idBoe[:idx]
		}
		link := strings.TrimRight(s.getConfig().SiteURL, "/") + "/l/" + idBoe + "/pdf"
		msg := fmt.Sprintf("%s\n\n⚠️ El archivo ocupa %.1f MB (supera el límite de 50 MB de Telegram). Descárgalo directamente aquí:\n%s",
			caption, float64(st.Size())/(1<<20), html.EscapeString(link))
		return s.botCall(ctx, token, "sendMessage", map[string]any{
			"chat_id":                  chatID,
			"text":                     msg,
			"parse_mode":               "HTML",
			"disable_web_page_preview": true,
		}, nil)
	}

	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("error abriendo PDF: %w", err)
	}
	defer f.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	if caption != "" {
		_ = mw.WriteField("caption", truncateStr(caption, 950))
		_ = mw.WriteField("parse_mode", "HTML")
	}
	safeName := filepath.Base(strings.TrimSpace(filename))
	if safeName == "" || safeName == "." {
		safeName = "documento.pdf"
	}
	part, err := mw.CreateFormFile("document", safeName)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, f); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}

	apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendDocument", token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, &body)
	if err != nil {
		return fmt.Errorf("error creando petición sendDocument")
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	client := &http.Client{Timeout: 90 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		cleaned := strings.ReplaceAll(err.Error(), token, "[REDACTED]")
		return fmt.Errorf("error de red enviando PDF a Telegram: %s", cleaned)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.ReplaceAll(string(respBody), token, "[REDACTED]")
		if strings.Contains(strings.ToLower(msg), "bot can't initiate") || strings.Contains(strings.ToLower(msg), "forbidden") {
			return fmt.Errorf("primero pulsa Iniciar en @%s para autorizar mensajes", s.BotUsername())
		}
		return fmt.Errorf("error Telegram (%d): %s", resp.StatusCode, truncateStr(msg, 160))
	}
	return nil
}

// NotifyLawUpdated sends a Telegram alert to every user following idBoe in user_law_follows.
func (s *Service) NotifyLawUpdated(ctx context.Context, idBoe string) int {
	token := strings.TrimSpace(s.getConfig().TelegramBotToken)
	if token == "" || s.db == nil {
		return 0
	}
	idBoe = strings.ToUpper(strings.TrimSpace(idBoe))
	if idBoe == "" {
		return 0
	}
	var titulo string
	_ = s.db.SQL().QueryRowContext(ctx, `SELECT titulo FROM normas WHERE id_boe = ?`, idBoe).Scan(&titulo)
	if titulo == "" {
		titulo = idBoe
	}

	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT telegram_id FROM user_law_follows WHERE id_boe = ?`, idBoe)
	if err != nil {
		return 0
	}
	defer rows.Close()

	var targets []int64
	for rows.Next() {
		var tid int64
		if rows.Scan(&tid) == nil && tid > 0 {
			targets = append(targets, tid)
		}
	}
	if len(targets) == 0 {
		return 0
	}

	link := strings.TrimRight(s.getConfig().SiteURL, "/") + "/l/" + idBoe + "/title1"
	msg := fmt.Sprintf("🔔 <b>Actualización legislativa</b>\n<b>%s</b> (<code>%s</code>) ha sido actualizada en el BOE.\n\n<a href=\"%s\">Consultar norma actualizada →</a>",
		html.EscapeString(truncateStr(titulo, 180)), html.EscapeString(idBoe), html.EscapeString(link))

	sent := 0
	for _, tid := range targets {
		sendCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		err := s.botCall(sendCtx, token, "sendMessage", map[string]any{
			"chat_id":                  tid,
			"text":                     msg,
			"parse_mode":               "HTML",
			"disable_web_page_preview": true,
		}, nil)
		cancel()
		if err == nil {
			sent++
		} else {
			log.Printf("[telegram] aviso ley %s a %d falló: %v", idBoe, tid, err)
		}
	}
	return sent
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func truncateStr(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

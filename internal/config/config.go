package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration for leyesserver loaded from environment
// variables (with sensible defaults for self-hosted Debian/Docker installs).
type Config struct {
	ListenAddr       string
	SiteURL          string
	DataDir          string
	DBPath           string
	PDFCacheDir      string
	UploadsDir       string
	EnvFile          string
	BOERPS           float64
	BOEWorkers       int
	SyncInterval     time.Duration
	SyncBatchLimit   int
	AuditBatchLimit  int
	RemisionesLimit  int
	RetentionYears   int
	GroqAPIKey             string
	GroqModel              string
	GroqDailyLimit         int
	GeminiAPIKey           string
	GeminiModel            string
	AIChatDailyLimit       int
	AIChatGlobalLimit      int
	TelegramBotToken       string
	TelegramBotUsername    string
	TelegramRootApproverID int64
	DefaultTokenTTL        time.Duration
	WeasyPrintBin          string
	PDFToTextBin           string
	EnableScheduler        bool
	CookieSecureAuto       bool
	TutorialEnabled        bool
}

// Load reads configuration from environment variables. If envPath is provided
// (or /etc/leyesserver/leyesserver.env exists), simple KEY=VALUE pairs are
// loaded without overriding variables already set in the process environment.
func Load(envPath string) Config {
	if envPath != "" {
		loadEnvFile(envPath)
	} else if fileExists("/etc/leyesserver/leyesserver.env") {
		loadEnvFile("/etc/leyesserver/leyesserver.env")
	} else if fileExists(".env") {
		loadEnvFile(".env")
	}

	dataDir := getEnv("DATA_DIR", "/var/lib/leyesserver")
	dbPath := getEnv("DB_PATH", filepath.Join(dataDir, "leyes.db"))
	pdfCacheDir := getEnv("PDF_CACHE_DIR", filepath.Join(dataDir, "cache", "pdf"))
	uploadsDir := getEnv("UPLOADS_DIR", filepath.Join(dataDir, "uploads"))

	siteURL := strings.TrimRight(getEnv("SITE_URL", "https://bcloud.es.eu.org"), "/")
	if !strings.HasPrefix(siteURL, "http://") && !strings.HasPrefix(siteURL, "https://") {
		siteURL = "https://" + siteURL
	}

	return Config{
		ListenAddr:             getEnv("LISTEN_ADDR", ":8080"),
		SiteURL:                siteURL,
		DataDir:                dataDir,
		DBPath:                 dbPath,
		PDFCacheDir:            pdfCacheDir,
		UploadsDir:             uploadsDir,
		EnvFile:                envPath,
		BOERPS:                 getEnvFloat("BOE_RPS", 4.0),
		BOEWorkers:             getEnvInt("BOE_WORKERS", 4),
		SyncInterval:           getEnvDuration("SYNC_INTERVAL", 6*time.Hour),
		SyncBatchLimit:         getEnvInt("SYNC_BATCH_LIMIT", 100),
		AuditBatchLimit:        getEnvInt("AUDIT_BATCH_LIMIT", 300),
		RemisionesLimit:        getEnvInt("REMISIONES_BATCH_LIMIT", 100),
		RetentionYears:         getEnvInt("RETENTION_YEARS", 5),
		GroqAPIKey:             strings.TrimSpace(os.Getenv("GROQ_API_KEY")),
		GroqModel:              getEnv("GROQ_MODEL", "openai/gpt-oss-120b"),
		GroqDailyLimit:         getEnvInt("GROQ_DAILY_LIMIT", 100),
		GeminiAPIKey:           strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiModel:            getEnv("GEMINI_MODEL", "gemini-2.5-flash"),
		AIChatDailyLimit:       getEnvInt("AI_CHAT_DAILY_LIMIT", 40),
		AIChatGlobalLimit:      getEnvInt("AI_CHAT_GLOBAL_LIMIT", 400),
		TelegramBotToken:       strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
		TelegramBotUsername:    strings.TrimPrefix(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_USERNAME")), "@"),
		TelegramRootApproverID: getEnvInt64("TELEGRAM_ROOT_APPROVER_ID", 0),
		DefaultTokenTTL:        getEnvDuration("ADMIN_TOKEN_TTL", 72*time.Hour),
		WeasyPrintBin:          getEnv("WEASYPRINT_BIN", "weasyprint"),
		PDFToTextBin:           getEnv("PDFTOTEXT_BIN", "pdftotext"),
		EnableScheduler:        getEnvBool("ENABLE_SCHEDULER", true),
		CookieSecureAuto:       getEnvBool("COOKIE_SECURE_AUTO", true),
		TutorialEnabled:        getEnvBool("TUTORIAL_ENABLED", true),
	}
}

func (c Config) EnsureDirs() error {
	dirs := []string{
		c.DataDir,
		filepath.Dir(c.DBPath),
		c.PDFCacheDir,
		c.UploadsDir,
	}
	for _, d := range dirs {
		if d == "" || d == "." {
			continue
		}
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
	}
	return nil
}

// ApplyOverrides merges string key/value pairs (from SQLite app_config) onto c.
// Unknown or invalid values are ignored safely.
func (c *Config) ApplyOverrides(ov map[string]string) {
	if v := strings.TrimSpace(ov["site_url"]); v != "" {
		v = strings.TrimRight(v, "/")
		if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
			v = "https://" + v
		}
		c.SiteURL = v
	}
	if v := strings.TrimSpace(ov["groq_api_key"]); v != "" || ov["__clear_groq"] == "1" {
		if ov["__clear_groq"] == "1" {
			c.GroqAPIKey = ""
		} else {
			c.GroqAPIKey = v
		}
	}
	if v := strings.TrimSpace(ov["groq_model"]); v != "" {
		c.GroqModel = v
	}
	if n, err := strconv.Atoi(strings.TrimSpace(ov["groq_daily_limit"])); err == nil && n > 0 {
		c.GroqDailyLimit = n
	}
	if v := strings.TrimSpace(ov["gemini_api_key"]); v != "" || ov["__clear_gemini"] == "1" {
		if ov["__clear_gemini"] == "1" {
			c.GeminiAPIKey = ""
		} else {
			c.GeminiAPIKey = v
		}
	}
	if v := strings.TrimSpace(ov["gemini_model"]); v != "" {
		c.GeminiModel = v
	}
	if n, err := strconv.Atoi(strings.TrimSpace(ov["ai_chat_daily_limit"])); err == nil && n > 0 && n <= 10000 {
		c.AIChatDailyLimit = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(ov["ai_chat_global_limit"])); err == nil && n > 0 && n <= 100000 {
		c.AIChatGlobalLimit = n
	}
	if v := strings.TrimSpace(ov["telegram_bot_token"]); v != "" || ov["__clear_telegram_token"] == "1" {
		if ov["__clear_telegram_token"] == "1" {
			c.TelegramBotToken = ""
		} else {
			c.TelegramBotToken = v
		}
	}
	if v, ok := ov["telegram_bot_username"]; ok && strings.TrimSpace(v) != "" {
		c.TelegramBotUsername = strings.TrimPrefix(strings.TrimSpace(v), "@")
	}
	if v, ok := ov["telegram_root_approver_id"]; ok && strings.TrimSpace(v) != "" {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n >= 0 {
			c.TelegramRootApproverID = n
		}
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(ov["boe_rps"]), 64); err == nil && f > 0 && f <= 20 {
		c.BOERPS = f
	}
	if v, ok := ov["tutorial_enabled"]; ok {
		lv := strings.ToLower(strings.TrimSpace(v))
		if lv == "0" || lv == "false" || lv == "no" || lv == "off" {
			c.TutorialEnabled = false
		} else if lv == "1" || lv == "true" || lv == "yes" || lv == "on" {
			c.TutorialEnabled = true
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(ov["boe_workers"])); err == nil && n >= 1 && n <= 8 {
		c.BOEWorkers = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(ov["sync_batch_limit"])); err == nil && n > 0 {
		c.SyncBatchLimit = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(ov["audit_batch_limit"])); err == nil && n > 0 {
		c.AuditBatchLimit = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(ov["remisiones_batch_limit"])); err == nil && n > 0 {
		c.RemisionesLimit = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(ov["retention_years"])); err == nil && n >= 1 && n <= 50 {
		c.RetentionYears = n
	}
	if d, err := time.ParseDuration(strings.TrimSpace(ov["sync_interval"])); err == nil && d >= 15*time.Minute {
		c.SyncInterval = d
	}
	if v, ok := ov["enable_scheduler"]; ok && v != "" {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on", "si", "sí":
			c.EnableScheduler = true
		case "0", "false", "no", "off":
			c.EnableScheduler = false
		}
	}
	if v := strings.TrimSpace(ov["weasyprint_bin"]); v != "" {
		c.WeasyPrintBin = v
	}
	if v := strings.TrimSpace(ov["pdftotext_bin"]); v != "" {
		c.PDFToTextBin = v
	}
}

func loadEnvFile(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, raw := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func getEnvInt64(key string, fallback int64) int64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fallback
	}
	return n
}

func getEnvFloat(key string, fallback float64) float64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 {
		return fallback
	}
	return f
}

func getEnvBool(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return fallback
	}
	switch v {
	case "1", "true", "yes", "on", "si", "sí":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

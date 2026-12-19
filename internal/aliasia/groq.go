package aliasia

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/config"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

const (
	groqEndpoint = "https://api.groq.com/openai/v1/chat/completions"
	configKeyRun = "alias_ia_ultima_ejecucion_utc"
)

var rxDigitsOnly = regexp.MustCompile(`^\d+(?:/\d+)?$`)

// Service enriches legal abbreviations via Groq API (max 1 run / 24h).
type Service struct {
	db     *db.DB
	cfg    config.Config
	client *http.Client
}

func NewService(database *db.DB, cfg config.Config) *Service {
	return &Service{
		db:     database,
		cfg:    cfg,
		client: &http.Client{Timeout: 45 * time.Second},
	}
}

// UpdateConfig updates runtime Groq/limit settings without restarting.
func (s *Service) UpdateConfig(cfg config.Config) {
	s.cfg = cfg
}

// Result summarizes an alias enrichment run.
type Result struct {
	Skipped    bool
	Reason     string
	Procesadas int
	ConSiglas  int
	SinSiglas  int
	Pendientes int
}

// Run processes relevant norms (relevancia >= 3) without recorded alias state.
func (s *Service) Run(ctx context.Context, limit int, force bool) (Result, error) {
	var res Result
	if s.cfg.GroqAPIKey == "" {
		res.Skipped = true
		res.Reason = "GROQ_API_KEY no configurada"
		return res, nil
	}
	now := time.Now().UTC()
	if !force {
		lastStr := s.db.GetConfig(ctx, configKeyRun, "")
		if lastStr != "" {
			if dt, err := time.Parse(time.RFC3339, lastStr); err == nil && now.Sub(dt) < 24*time.Hour {
				res.Skipped = true
				res.Reason = "ya ejecutado en las últimas 24h"
				return res, nil
			}
		}
	}
	if limit <= 0 {
		limit = s.cfg.GroqDailyLimit
	}
	if limit <= 0 {
		limit = 100
	}

	runID, _ := s.db.StartSyncRun(ctx, "alias_ia")
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT n.id_boe, n.titulo FROM normas n
		 LEFT JOIN alias_ia_estado a ON a.id_boe = n.id_boe
		 WHERE n.sin_articulado = 0 AND n.relevancia >= 3 AND a.id_boe IS NULL
		 ORDER BY n.id_boe ASC`)
	if err != nil {
		_ = s.db.FinishSyncRun(ctx, runID, "error", "", err.Error())
		return res, err
	}
	type cand struct{ id, titulo string }
	var pending []cand
	for rows.Next() {
		var c cand
		if rows.Scan(&c.id, &c.titulo) == nil {
			pending = append(pending, c)
		}
	}
	_ = rows.Close()

	if len(pending) == 0 {
		_ = s.db.SetConfig(ctx, configKeyRun, now.Format(time.RFC3339))
		_ = s.db.FinishSyncRun(ctx, runID, "ok", "pendientes=0", "")
		return res, nil
	}

	target := pending
	if len(target) > limit {
		target = target[:limit]
	}

	consecutiveErrs := 0
	quotaStopped := false

	for idx, c := range target {
		if ctx.Err() != nil {
			break
		}
		aliases, statusCode, err := s.queryGroq(ctx, c.id, c.titulo)
		if err != nil {
			if statusCode == 401 || statusCode == 403 || statusCode == 429 {
				quotaStopped = true
				break
			}
			consecutiveErrs++
			if consecutiveErrs >= 3 {
				break
			}
			continue
		}
		consecutiveErrs = 0

		sinSiglas := 0
		if len(aliases) == 0 {
			sinSiglas = 1
			res.SinSiglas++
		} else {
			res.ConSiglas++
		}

		err = s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO alias_ia_estado(id_boe, sin_siglas, modelo, consultado_en)
				 VALUES(?,?,?,?)
				 ON CONFLICT(id_boe) DO UPDATE SET sin_siglas=excluded.sin_siglas,
				   modelo=excluded.modelo, consultado_en=excluded.consultado_en`,
				c.id, sinSiglas, s.cfg.GroqModel, time.Now().UTC().Format(time.RFC3339),
			); err != nil {
				return err
			}
			for _, al := range aliases {
				if _, err := tx.ExecContext(ctx,
					`INSERT OR IGNORE INTO norma_alias(id_boe, alias, origen) VALUES(?, ?, 'groq')`,
					c.id, al,
				); err != nil {
					return err
				}
			}
			// Keep fts_normas alias_texto in sync
			if len(aliases) > 0 {
				var merged string
				_ = tx.QueryRowContext(ctx, `SELECT GROUP_CONCAT(alias, ' ') FROM norma_alias WHERE id_boe=?`, c.id).Scan(&merged)
				_, _ = tx.ExecContext(ctx, `UPDATE fts_normas SET alias_texto=? WHERE id_boe=?`, merged, c.id)
			}
			return nil
		})
		if err == nil {
			res.Procesadas++
		}

		if idx < len(target)-1 {
			select {
			case <-ctx.Done():
				break
			case <-time.After(2200 * time.Millisecond):
			}
		}
	}

	if res.Procesadas > 0 || quotaStopped {
		_ = s.db.SetConfig(ctx, configKeyRun, now.Format(time.RFC3339))
	}
	res.Pendientes = len(pending) - res.Procesadas
	if res.Pendientes < 0 {
		res.Pendientes = 0
	}
	summary := fmt.Sprintf("procesadas=%d, con_siglas=%d, sin_siglas=%d, pendientes=%d",
		res.Procesadas, res.ConSiglas, res.SinSiglas, res.Pendientes)
	_ = s.db.FinishSyncRun(ctx, runID, "ok", summary, "")
	return res, nil
}

func (s *Service) queryGroq(ctx context.Context, idBoe, titulo string) ([]string, int, error) {
	if len(titulo) > 260 {
		titulo = titulo[:260]
	}
	systemPrompt := "Eres un jurista español experto en legislación del BOE. " +
		"Dada una norma española, devuelve SOLO las siglas o abreviaciones " +
		"realmente usadas en la práctica jurídica española (ej. 'lgt', 'lau', 'lph', 'lsc', 'lprl', 'loreg'). " +
		"REGLAS:\n" +
		"- NO inventes siglas juntando iniciales si esa abreviación no se usa habitualmente en España.\n" +
		"- Si la norma no tiene sigla consolidada en la práctica, devuelve {\"alias\": []}.\n" +
		"- Máximo 3 alias en minúsculas y sin el número de ley."

	payload := map[string]any{
		"model":                 s.cfg.GroqModel,
		"temperature":           0,
		"max_completion_tokens": 512,
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   "alias_norma_boe",
				"strict": true,
				"schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"alias": map[string]any{
							"type":  "array",
							"items": map[string]any{"type": "string"},
						},
					},
					"required":             []string{"alias"},
					"additionalProperties": false,
				},
			},
		},
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": fmt.Sprintf("Norma (%s): %s", idBoe, titulo)},
		},
	}
	if strings.Contains(strings.ToLower(s.cfg.GroqModel), "gpt-oss") {
		payload["reasoning_effort"] = "low"
		payload["include_reasoning"] = false
	}

	b, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, groqEndpoint, bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.GroqAPIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", boe.UserAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("groq http %d: %s", resp.StatusCode, truncate(string(body), 200))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, resp.StatusCode, err
	}
	if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
		return nil, resp.StatusCode, fmt.Errorf("respuesta Groq vacía")
	}
	var inner struct {
		Alias []string `json:"alias"`
	}
	if err := json.Unmarshal([]byte(parsed.Choices[0].Message.Content), &inner); err != nil {
		return nil, resp.StatusCode, err
	}

	seen := map[string]bool{}
	var out []string
	for _, a := range inner.Alias {
		norm := strings.Join(strings.Fields(boe.StripAccents(a)), " ")
		if len(norm) >= 2 && len(norm) <= 28 && !rxDigitsOnly.MatchString(norm) && !seen[norm] {
			seen[norm] = true
			out = append(out, norm)
		}
		if len(out) >= 3 {
			break
		}
	}
	return out, resp.StatusCode, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/config"
)

const (
	groqChatEndpoint   = "https://api.groq.com/openai/v1/chat/completions"
	geminiChatEndpoint = "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions"
)

// Provider describes one upstream OpenAI-compatible model endpoint in the fallback pool.
type Provider struct {
	Name     string
	URL      string
	Key      string
	Model    string
	IsGemini bool
}

// ToolCall represents an OpenAI-compatible function tool call.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
}

// Message represents an OpenAI-compatible chat message (content can be string or multimodal array).
type Message struct {
	Role       string     `json:"role"`
	Content    any        `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolDef represents an OpenAI-compatible tool definition.
type ToolDef struct {
	Type     string         `json:"type"`
	Function map[string]any `json:"function"`
}

// ChatResponse is the minimal parsed response from /chat/completions.
type ChatResponse struct {
	Choices []struct {
		Message Message `json:"message"`
	} `json:"choices"`
	ProviderUsed string `json:"-"`
	ModelUsed    string `json:"-"`
}

// Pool builds and calls the ordered fallback list of free/configured AI providers.
type Pool struct {
	cfg    config.Config
	client *http.Client
}

func NewPool(cfg config.Config) *Pool {
	return &Pool{
		cfg:    cfg,
		client: &http.Client{Timeout: 65 * time.Second},
	}
}

func (p *Pool) UpdateConfig(cfg config.Config) {
	p.cfg = cfg
}

func (p *Pool) HasAnyKey() bool {
	return strings.TrimSpace(p.cfg.GroqAPIKey) != "" || strings.TrimSpace(p.cfg.GeminiAPIKey) != ""
}

// Providers returns the ordered fallback pool for the requested mode and modality.
func (p *Pool) Providers(mode string, hasImages bool) []Provider {
	var pool []Provider
	geminiKey := strings.TrimSpace(p.cfg.GeminiAPIKey)
	groqKey := strings.TrimSpace(p.cfg.GroqAPIKey)
	geminiModel := strings.TrimSpace(p.cfg.GeminiModel)
	if geminiModel == "" {
		geminiModel = "gemini-2.5-flash"
	}
	groqModel := strings.TrimSpace(p.cfg.GroqModel)
	if groqModel == "" {
		groqModel = "openai/gpt-oss-120b"
	}

	// Vision or deep reasoning prioritizes Gemini if configured.
	if (hasImages || mode == "deep") && geminiKey != "" {
		pool = append(pool, Provider{
			Name:     "Gemini",
			URL:      geminiChatEndpoint,
			Key:      geminiKey,
			Model:    geminiModel,
			IsGemini: true,
		})
	}

	// Groq is ultra-fast for legal text & tool calling.
	if groqKey != "" && !hasImages {
		pool = append(pool, Provider{
			Name:     "Groq",
			URL:      groqChatEndpoint,
			Key:      groqKey,
			Model:    groqModel,
			IsGemini: false,
		})
		// Fallback to a secondary Groq model if primary differs.
		if groqModel != "qwen/qwen3-32b" && groqModel != "llama-3.3-70b-versatile" {
			pool = append(pool, Provider{
				Name:     "Groq-Fallback",
				URL:      groqChatEndpoint,
				Key:      groqKey,
				Model:    "llama-3.3-70b-versatile",
				IsGemini: false,
			})
		}
	}

	// Gemini as reliable fallback for text (or sole provider when Groq is absent).
	if geminiKey != "" && !hasImages && mode != "deep" {
		pool = append(pool, Provider{
			Name:     "Gemini",
			URL:      geminiChatEndpoint,
			Key:      geminiKey,
			Model:    geminiModel,
			IsGemini: true,
		})
	}

	return pool
}

// Call executes /chat/completions across the provider pool with rate-limit fallback
// and thought_signature sanitization when switching between Groq and Gemini.
func (p *Pool) Call(ctx context.Context, messages []Message, tools []ToolDef, mode string, hasImages bool) (ChatResponse, error) {
	pool := p.Providers(mode, hasImages)
	if len(pool) == 0 {
		return ChatResponse{}, fmt.Errorf("no hay claves de API (Groq o Gemini) configuradas en /admin")
	}

	var errs []string
	for _, prov := range pool {
		safeMsgs := sanitizeMessagesForProvider(messages, prov.IsGemini)
		payload := map[string]any{
			"model":       prov.Model,
			"messages":    safeMsgs,
			"temperature": 0.1,
		}
		if len(tools) > 0 {
			payload["tools"] = tools
			payload["tool_choice"] = "auto"
		}
		if !prov.IsGemini && strings.Contains(strings.ToLower(prov.Model), "gpt-oss") {
			if mode == "deep" || mode == "redactor" {
				payload["reasoning_effort"] = "medium"
			} else {
				payload["reasoning_effort"] = "low"
			}
		}

		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			errs = append(errs, prov.Name+": marshal error")
			continue
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, prov.URL, bytes.NewReader(bodyBytes))
		if err != nil {
			errs = append(errs, prov.Name+": request error")
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+prov.Key)
		req.Header.Set("User-Agent", boe.UserAgent)

		resp, err := p.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ChatResponse{}, ctx.Err()
			}
			errs = append(errs, fmt.Sprintf("%s: %v", prov.Name, err))
			continue
		}
		respBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			errs = append(errs, fmt.Sprintf("%s: read error", prov.Name))
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusRequestEntityTooLarge {
			errs = append(errs, fmt.Sprintf("%s HTTP %d", prov.Name, resp.StatusCode))
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			snippet := string(respBody)
			if len(snippet) > 180 {
				snippet = snippet[:180]
			}
			errs = append(errs, fmt.Sprintf("%s HTTP %d: %s", prov.Name, resp.StatusCode, snippet))
			continue
		}

		var parsed ChatResponse
		if err := json.Unmarshal(respBody, &parsed); err != nil {
			errs = append(errs, fmt.Sprintf("%s: invalid JSON", prov.Name))
			continue
		}
		if len(parsed.Choices) == 0 {
			errs = append(errs, fmt.Sprintf("%s: empty choices", prov.Name))
			continue
		}
		parsed.ProviderUsed = prov.Name
		parsed.ModelUsed = prov.Model
		return parsed, nil
	}

	return ChatResponse{}, fmt.Errorf("proveedores IA temporalmente no disponibles (%s)", strings.Join(errs, "; "))
}

// CallStream executes a streaming /chat/completions call, invoking onDelta for each text chunk.
// If a provider returns an HTTP error before emitting any text, it falls back to the next provider.
func (p *Pool) CallStream(ctx context.Context, messages []Message, tools []ToolDef, mode string, hasImages bool, onDelta func(string)) (ChatResponse, error) {
	if onDelta == nil {
		return p.Call(ctx, messages, tools, mode, hasImages)
	}
	pool := p.Providers(mode, hasImages)
	if len(pool) == 0 {
		return ChatResponse{}, fmt.Errorf("no hay claves de API (Groq o Gemini) configuradas en /admin")
	}

	var errs []string
	for _, prov := range pool {
		safeMsgs := sanitizeMessagesForProvider(messages, prov.IsGemini)
		payload := map[string]any{
			"model":       prov.Model,
			"messages":    safeMsgs,
			"temperature": 0.1,
			"stream":      true,
		}
		if len(tools) > 0 {
			payload["tools"] = tools
			payload["tool_choice"] = "auto"
		}
		if !prov.IsGemini && strings.Contains(strings.ToLower(prov.Model), "gpt-oss") {
			if mode == "deep" || mode == "redactor" {
				payload["reasoning_effort"] = "medium"
			} else {
				payload["reasoning_effort"] = "low"
			}
		}

		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			errs = append(errs, prov.Name+": marshal error")
			continue
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, prov.URL, bytes.NewReader(bodyBytes))
		if err != nil {
			errs = append(errs, prov.Name+": request error")
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Authorization", "Bearer "+prov.Key)
		req.Header.Set("User-Agent", boe.UserAgent)

		resp, err := p.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ChatResponse{}, ctx.Err()
			}
			errs = append(errs, fmt.Sprintf("%s: %v", prov.Name, err))
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusRequestEntityTooLarge {
			_ = resp.Body.Close()
			errs = append(errs, fmt.Sprintf("%s HTTP %d", prov.Name, resp.StatusCode))
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
			_ = resp.Body.Close()
			errs = append(errs, fmt.Sprintf("%s HTTP %d: %s", prov.Name, resp.StatusCode, strings.TrimSpace(string(body))))
			continue
		}

		var contentBuf strings.Builder
		toolByIdx := map[int]*ToolCall{}
		var toolOrder []int
		emittedAny := false

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || !strings.HasPrefix(line, "data:") {
				continue
			}
			raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if raw == "[DONE]" {
				break
			}
			var chunk struct {
				Choices []struct {
					Delta struct {
						Content   string `json:"content"`
						ToolCalls []struct {
							Index    int    `json:"index"`
							ID       string `json:"id"`
							Type     string `json:"type"`
							Function struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							} `json:"function"`
							ExtraContent json.RawMessage `json:"extra_content,omitempty"`
						} `json:"tool_calls"`
					} `json:"delta"`
				} `json:"choices"`
			}
			if json.Unmarshal([]byte(raw), &chunk) != nil || len(chunk.Choices) == 0 {
				continue
			}
			delta := chunk.Choices[0].Delta
			if delta.Content != "" {
				emittedAny = true
				contentBuf.WriteString(delta.Content)
				onDelta(delta.Content)
			}
			for _, tc := range delta.ToolCalls {
				cur, ok := toolByIdx[tc.Index]
				if !ok {
					cur = &ToolCall{Type: "function"}
					toolByIdx[tc.Index] = cur
					toolOrder = append(toolOrder, tc.Index)
				}
				if tc.ID != "" {
					cur.ID = tc.ID
				}
				if tc.Type != "" {
					cur.Type = tc.Type
				}
				if tc.Function.Name != "" {
					cur.Function.Name += tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					cur.Function.Arguments += tc.Function.Arguments
				}
				if len(tc.ExtraContent) > 0 {
					cur.ExtraContent = tc.ExtraContent
				}
			}
		}
		scanErr := scanner.Err()
		_ = resp.Body.Close()
		if scanErr != nil && !emittedAny && len(toolOrder) == 0 {
			errs = append(errs, fmt.Sprintf("%s stream: %v", prov.Name, scanErr))
			continue
		}

		msg := Message{Role: "assistant", Content: contentBuf.String()}
		for _, idx := range toolOrder {
			tc := toolByIdx[idx]
			if tc != nil && tc.Function.Name != "" {
				msg.ToolCalls = append(msg.ToolCalls, *tc)
			}
		}
		if contentBuf.Len() == 0 && len(msg.ToolCalls) == 0 {
			if emittedAny {
				break
			}
			errs = append(errs, fmt.Sprintf("%s: empty stream", prov.Name))
			continue
		}

		var out ChatResponse
		out.Choices = append(out.Choices, struct {
			Message Message `json:"message"`
		}{Message: msg})
		out.ProviderUsed = prov.Name
		out.ModelUsed = prov.Model
		return out, nil
	}

	return ChatResponse{}, fmt.Errorf("proveedores IA temporalmente no disponibles (%s)", strings.Join(errs, "; "))
}

// sanitizeMessagesForProvider converts unsigned tool_calls (e.g. from Groq) into
// clean user context before sending to Gemini, which requires thought_signature.
func sanitizeMessagesForProvider(messages []Message, isGemini bool) []Message {
	if !isGemini {
		return messages
	}
	needsSanitize := false
	for _, m := range messages {
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			hasSig := false
			for _, tc := range m.ToolCalls {
				if len(tc.ExtraContent) > 0 && strings.Contains(string(tc.ExtraContent), "thought_signature") {
					hasSig = true
					break
				}
			}
			if !hasSig {
				needsSanitize = true
				break
			}
		}
	}
	if !needsSanitize {
		return messages
	}

	var clean []Message
	var toolResults []string
	for _, m := range messages {
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			continue
		}
		if m.Role == "tool" {
			if s, ok := m.Content.(string); ok {
				toolResults = append(toolResults, s)
			} else if b, err := json.Marshal(m.Content); err == nil {
				toolResults = append(toolResults, string(b))
			}
			continue
		}
		clean = append(clean, m)
	}
	if len(toolResults) > 0 {
		clean = append(clean, Message{
			Role:    "user",
			Content: "[DATOS LEGALES RECUPERADOS DE LA BASE DE DATOS]:\n" + strings.Join(toolResults, "\n\n") + "\n\nCon estos datos verificados, responde ahora de forma completa y estructurada.",
		})
	}
	return clean
}

// HasImages returns true if any message contains an image_url content part.
func HasImages(messages []Message) bool {
	for _, m := range messages {
		parts, ok := m.Content.([]any)
		if !ok {
			continue
		}
		for _, p := range parts {
			mp, ok := p.(map[string]any)
			if ok && mp["type"] == "image_url" {
				return true
			}
		}
	}
	return false
}

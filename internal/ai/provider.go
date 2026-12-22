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
		// Secondary Groq model fallback only if primary differs.
		if !strings.EqualFold(groqModel, "openai/gpt-oss-20b") {
			pool = append(pool, Provider{
				Name:     "Groq-Fallback",
				URL:      groqChatEndpoint,
				Key:      groqKey,
				Model:    "openai/gpt-oss-20b",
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

func buildPayload(prov Provider, safeMsgs []Message, tools []ToolDef, mode string, stream bool, includeReasoning bool) map[string]any {
	temp := 0.0
	if mode == "redactor" {
		temp = 0.15
	}
	payload := map[string]any{
		"model":       prov.Model,
		"messages":    safeMsgs,
		"temperature": temp,
	}
	if stream {
		payload["stream"] = true
	}
	if len(tools) > 0 {
		payload["tools"] = tools
		payload["tool_choice"] = "auto"
	}
	if includeReasoning && !prov.IsGemini && strings.Contains(strings.ToLower(prov.Model), "gpt-oss") {
		if mode == "deep" || mode == "redactor" {
			payload["reasoning_effort"] = "medium"
		} else {
			payload["reasoning_effort"] = "low"
		}
	}
	return payload
}

func (p *Pool) callSingleProvider(ctx context.Context, prov Provider, messages []Message, tools []ToolDef, mode string) (ChatResponse, int, error) {
	safeMsgs := sanitizeMessagesForProvider(messages, prov.IsGemini)
	includeReasoning := true

	for attempt := 0; attempt < 2; attempt++ {
		payload := buildPayload(prov, safeMsgs, tools, mode, false, includeReasoning)
		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			return ChatResponse{}, 0, fmt.Errorf("marshal error")
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, prov.URL, bytes.NewReader(bodyBytes))
		if err != nil {
			return ChatResponse{}, 0, fmt.Errorf("request error")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+prov.Key)
		req.Header.Set("User-Agent", boe.UserAgent)

		resp, err := p.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ChatResponse{}, 0, ctx.Err()
			}
			return ChatResponse{}, 0, err
		}
		respBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return ChatResponse{}, resp.StatusCode, fmt.Errorf("read error")
		}

		// Retry once without reasoning_effort if model rejects that parameter.
		if resp.StatusCode == http.StatusBadRequest && includeReasoning && strings.Contains(strings.ToLower(string(respBody)), "reasoning_effort") {
			includeReasoning = false
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusRequestEntityTooLarge {
			return ChatResponse{}, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			snippet := strings.TrimSpace(string(respBody))
			if len(snippet) > 180 {
				snippet = snippet[:180]
			}
			return ChatResponse{}, resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, snippet)
		}

		var parsed ChatResponse
		if err := json.Unmarshal(respBody, &parsed); err != nil {
			return ChatResponse{}, resp.StatusCode, fmt.Errorf("invalid JSON")
		}
		if len(parsed.Choices) == 0 {
			return ChatResponse{}, resp.StatusCode, fmt.Errorf("empty choices")
		}
		parsed.ProviderUsed = prov.Name
		parsed.ModelUsed = prov.Model
		return parsed, resp.StatusCode, nil
	}

	return ChatResponse{}, 0, fmt.Errorf("request failed after retry")
}

func (p *Pool) callStreamSingleProvider(ctx context.Context, prov Provider, messages []Message, tools []ToolDef, mode string, onDelta func(string)) (ChatResponse, int, bool, error) {
	safeMsgs := sanitizeMessagesForProvider(messages, prov.IsGemini)
	includeReasoning := true

	for attempt := 0; attempt < 2; attempt++ {
		payload := buildPayload(prov, safeMsgs, tools, mode, true, includeReasoning)
		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			return ChatResponse{}, 0, false, fmt.Errorf("marshal error")
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, prov.URL, bytes.NewReader(bodyBytes))
		if err != nil {
			return ChatResponse{}, 0, false, fmt.Errorf("request error")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Authorization", "Bearer "+prov.Key)
		req.Header.Set("User-Agent", boe.UserAgent)

		resp, err := p.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ChatResponse{}, 0, false, ctx.Err()
			}
			return ChatResponse{}, 0, false, err
		}

		if resp.StatusCode == http.StatusBadRequest && includeReasoning {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
			_ = resp.Body.Close()
			if strings.Contains(strings.ToLower(string(body)), "reasoning_effort") {
				includeReasoning = false
				continue
			}
			return ChatResponse{}, resp.StatusCode, false, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusRequestEntityTooLarge {
			_ = resp.Body.Close()
			return ChatResponse{}, resp.StatusCode, false, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
			_ = resp.Body.Close()
			return ChatResponse{}, resp.StatusCode, false, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}

		// Some OpenAI-compatible endpoints ignore stream:true and return plain JSON.
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if strings.Contains(ct, "application/json") {
			rawBody, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr != nil {
				return ChatResponse{}, resp.StatusCode, false, fmt.Errorf("read error")
			}
			var parsed ChatResponse
			if err := json.Unmarshal(rawBody, &parsed); err != nil || len(parsed.Choices) == 0 {
				return ChatResponse{}, resp.StatusCode, false, fmt.Errorf("empty/invalid JSON response")
			}
			parsed.ProviderUsed = prov.Name
			parsed.ModelUsed = prov.Model
			if s, ok := parsed.Choices[0].Message.Content.(string); ok && s != "" && len(parsed.Choices[0].Message.ToolCalls) == 0 {
				onDelta(s)
				return parsed, resp.StatusCode, true, nil
			}
			return parsed, resp.StatusCode, false, nil
		}

		var contentBuf strings.Builder
		toolByIdx := map[int]*ToolCall{}
		var toolOrder []int
		emittedAny := false
		streamErrMsg := ""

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
				Error *struct {
					Message string `json:"message"`
				} `json:"error,omitempty"`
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
					Message *Message `json:"message,omitempty"`
				} `json:"choices"`
			}
			if json.Unmarshal([]byte(raw), &chunk) != nil {
				continue
			}
			if chunk.Error != nil && strings.TrimSpace(chunk.Error.Message) != "" {
				streamErrMsg = strings.TrimSpace(chunk.Error.Message)
				continue
			}
			if len(chunk.Choices) == 0 {
				continue
			}
			delta := chunk.Choices[0].Delta
			if delta.Content != "" {
				emittedAny = true
				contentBuf.WriteString(delta.Content)
				onDelta(delta.Content)
			} else if chunk.Choices[0].Message != nil {
				if s, ok := chunk.Choices[0].Message.Content.(string); ok && s != "" {
					emittedAny = true
					contentBuf.WriteString(s)
					onDelta(s)
				}
				for idx, tc := range chunk.Choices[0].Message.ToolCalls {
					tcCopy := tc
					toolByIdx[idx] = &tcCopy
					toolOrder = append(toolOrder, idx)
				}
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

		msg := Message{Role: "assistant", Content: contentBuf.String()}
		for _, idx := range toolOrder {
			tc := toolByIdx[idx]
			if tc != nil && tc.Function.Name != "" {
				msg.ToolCalls = append(msg.ToolCalls, *tc)
			}
		}
		if contentBuf.Len() == 0 && len(msg.ToolCalls) == 0 {
			if scanErr != nil {
				return ChatResponse{}, resp.StatusCode, emittedAny, fmt.Errorf("stream: %v", scanErr)
			}
			if streamErrMsg != "" {
				return ChatResponse{}, resp.StatusCode, emittedAny, fmt.Errorf("stream error: %s", streamErrMsg)
			}
			return ChatResponse{}, resp.StatusCode, emittedAny, fmt.Errorf("empty stream")
		}

		var out ChatResponse
		out.Choices = append(out.Choices, struct {
			Message Message `json:"message"`
		}{Message: msg})
		out.ProviderUsed = prov.Name
		out.ModelUsed = prov.Model
		return out, resp.StatusCode, emittedAny, nil
	}

	return ChatResponse{}, 0, false, fmt.Errorf("stream failed after retry")
}

// Call executes /chat/completions across the provider pool with rate-limit fallback,
// reasoning_effort retry, and thought_signature sanitization.
func (p *Pool) Call(ctx context.Context, messages []Message, tools []ToolDef, mode string, hasImages bool) (ChatResponse, error) {
	pool := p.Providers(mode, hasImages)
	if len(pool) == 0 {
		return ChatResponse{}, fmt.Errorf("no hay claves de API (Groq o Gemini) configuradas en /admin")
	}

	var errs []string
	var transientRetry []Provider
	for _, prov := range pool {
		res, status, err := p.callSingleProvider(ctx, prov, messages, tools, mode)
		if err == nil {
			return res, nil
		}
		if ctx.Err() != nil {
			return ChatResponse{}, ctx.Err()
		}
		errs = append(errs, fmt.Sprintf("%s: %v", prov.Name, err))
		if status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests {
			transientRetry = append(transientRetry, prov)
		}
	}

	// One short retry on the first transient (429/503) provider if available.
	if len(transientRetry) > 0 && ctx.Err() == nil {
		select {
		case <-time.After(750 * time.Millisecond):
			if res, _, err := p.callSingleProvider(ctx, transientRetry[0], messages, tools, mode); err == nil {
				return res, nil
			}
		case <-ctx.Done():
			return ChatResponse{}, ctx.Err()
		}
	}

	return ChatResponse{}, fmt.Errorf("proveedores IA temporalmente no disponibles (%s)", strings.Join(errs, "; "))
}

// CallStream executes a streaming /chat/completions call, invoking onDelta for each text chunk.
// If a provider returns an empty SSE stream (e.g. reasoning-only or tool-stream quirk), it
// automatically retries that SAME provider in non-streaming mode before falling back.
func (p *Pool) CallStream(ctx context.Context, messages []Message, tools []ToolDef, mode string, hasImages bool, onDelta func(string)) (ChatResponse, error) {
	if onDelta == nil {
		return p.Call(ctx, messages, tools, mode, hasImages)
	}
	pool := p.Providers(mode, hasImages)
	if len(pool) == 0 {
		return ChatResponse{}, fmt.Errorf("no hay claves de API (Groq o Gemini) configuradas en /admin")
	}

	var errs []string
	var transientRetry []Provider
	for _, prov := range pool {
		res, status, emitted, err := p.callStreamSingleProvider(ctx, prov, messages, tools, mode, onDelta)
		if err == nil {
			return res, nil
		}
		if ctx.Err() != nil {
			return ChatResponse{}, ctx.Err()
		}
		// Never duplicate partial text if we already emitted tokens.
		if emitted {
			return ChatResponse{}, fmt.Errorf("%s: %v", prov.Name, err)
		}

		// Automatic non-streaming fallback on the SAME provider when stream returns empty or invalid.
		if err.Error() == "empty stream" || strings.HasPrefix(err.Error(), "stream:") {
			nsRes, nsStatus, nsErr := p.callSingleProvider(ctx, prov, messages, tools, mode)
			if nsErr == nil {
				if s, ok := nsRes.Choices[0].Message.Content.(string); ok && s != "" && len(nsRes.Choices[0].Message.ToolCalls) == 0 {
					onDelta(s)
				}
				return nsRes, nil
			}
			if ctx.Err() != nil {
				return ChatResponse{}, ctx.Err()
			}
			errs = append(errs, fmt.Sprintf("%s: %v (fallback no-stream: %v)", prov.Name, err, nsErr))
			if nsStatus == http.StatusServiceUnavailable || nsStatus == http.StatusTooManyRequests {
				transientRetry = append(transientRetry, prov)
			}
			continue
		}

		errs = append(errs, fmt.Sprintf("%s: %v", prov.Name, err))
		if status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests {
			transientRetry = append(transientRetry, prov)
		}
	}

	// One short non-streaming retry on the first transient (429/503) provider.
	if len(transientRetry) > 0 && ctx.Err() == nil {
		select {
		case <-time.After(750 * time.Millisecond):
			if nsRes, _, nsErr := p.callSingleProvider(ctx, transientRetry[0], messages, tools, mode); nsErr == nil {
				if s, ok := nsRes.Choices[0].Message.Content.(string); ok && s != "" && len(nsRes.Choices[0].Message.ToolCalls) == 0 {
					onDelta(s)
				}
				return nsRes, nil
			}
		case <-ctx.Done():
			return ChatResponse{}, ctx.Err()
		}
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

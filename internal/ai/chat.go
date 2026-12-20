package ai

import (
	"context"
	"fmt"
	"strings"

	"github.com/Derechomasterwebs/leyessistema/internal/config"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
	"github.com/Derechomasterwebs/leyessistema/internal/search"
)

// Attachment represents a user-attached file (image data URL or extracted PDF/text).
type Attachment struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // image | pdf | text
	DataURL string `json:"dataUrl,omitempty"`
	Text    string `json:"text,omitempty"`
	Pages   int    `json:"pages,omitempty"`
}

// HistoryTurn is a prior user/assistant turn sent by the browser chat client.
type HistoryTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest is the payload for POST /api/v1/ai/chat.
type ChatRequest struct {
	Message     string        `json:"message"`
	History     []HistoryTurn `json:"history"`
	Summary     string        `json:"summary,omitempty"`
	Context     *PageContext  `json:"context,omitempty"`
	Attachments []Attachment  `json:"attachments,omitempty"`
	Mode        string        `json:"mode"` // fast | deep | redactor
}

// ChatResult is returned by POST /api/v1/ai/chat.
type ChatResult struct {
	Reply      string      `json:"reply"`
	Traces     []string    `json:"traces"`
	Sources    []SourceRef `json:"sources"`
	Provider   string      `json:"provider"`
	Model      string      `json:"model"`
	Summary    string      `json:"summary,omitempty"`
	Summarized bool        `json:"summarized,omitempty"`
	KeptRecent int         `json:"keptRecent,omitempty"`
}

const (
	compressThreshold = 6
	recentKeepCount   = 4
)

// Service coordinates the AI provider pool and native SQLite RAG tools.
type Service struct {
	pool  *Pool
	tools *Tools
	cfg   config.Config
}

func NewService(database *db.DB, searchSvc *search.Service, cfg config.Config) *Service {
	return &Service{
		pool:  NewPool(cfg),
		tools: NewTools(database, searchSvc),
		cfg:   cfg,
	}
}

func (s *Service) UpdateConfig(cfg config.Config) {
	s.cfg = cfg
	s.pool.UpdateConfig(cfg)
}

func (s *Service) Pool() *Pool {
	return s.pool
}

func (s *Service) Tools() *Tools {
	return s.tools
}

func (s *Service) HasAnyKey() bool {
	return s.pool.HasAnyKey()
}

func (s *Service) BuildContext(ctx context.Context, pc PageContext) ContextBundle {
	return s.tools.BuildPageContext(ctx, pc)
}

func (s *Service) systemPrompt(mode string) string {
	base := `Eres el asistente jurídico integrado de esta plataforma de Legislación Consolidada del BOE (Derecho español).
Tienes herramientas conectadas directamente a la base de datos SQLite local (normas vigentes y derogadas, artículos, historial de versiones/Máquina del Tiempo, concordancias bidireccionales, Crónicas del Tribunal Supremo, sentencias indexadas y novedades legislativas).

REGLAS ESTRICTAS DE PRECISIÓN:
1. Fundamenta siempre tu respuesta en los textos legales recuperados por tus herramientas o en el contexto de pantalla. Nunca inventes artículos, plazos, penas, cuantías ni jurisprudencia.
2. Si una norma o artículo figura como DEROGADO, adviértelo de forma destacada y no lo apliques como Derecho vigente. Si hay una fecha de Máquina del Tiempo activa, respeta esa fecha en tu análisis.
3. Si el usuario pregunta por reformas o evolución histórica, usa ` + "`leer_articulos`" + ` con ` + "`incluir_historial: true`" + `.
4. Si necesitas comprobar artículos conexos, plazos o quién cita un precepto, usa ` + "`ver_concordancias`" + ` y ` + "`leer_articulos`" + ` (puedes leer varios artículos en paralelo).
5. Cita siempre tus fuentes con enlaces Markdown exactos que empiecen por ` + "`/`" + ` (ej. ` + "`[Código Penal · Art. 138](/l/BOE-A-1995-25444/title1#art=138)`" + `, ` + "`[Sentencia](/sentencias/ID)`" + `). No enlaces a webs externas inventadas.
6. No hagas referencia a ninguna otra aplicación externa (solo a esta base de legislación consolidada y jurisprudencia).
7. Responde en español, con estructura clara y directa (Encuadre normativo, Análisis jurídico / Subsunción y Conclusión práctica). Si el usuario adjunta documentos o imágenes, analiza primero sus hechos, partes y cuestiones clave frente a la normativa.`

	if mode == "redactor" {
		base += "\n\nMODO REDACTOR PROCESAL ACTIVADO: Redacta directamente el escrito procesal o cláusula solicitada con técnica forense española (AL JUZGADO/SALA, Encabezamiento, HECHOS numerados, FUNDAMENTOS DE DERECHO con enlaces verificados de esta plataforma, SUPLICO y OTROSÍ DIGO)."
	} else if mode == "deep" {
		base += "\n\nMODO ANÁLISIS PROFUNDO ACTIVADO: Comprueba concordancias, posibles reformas históricas, jurisprudencia/sentencias relacionadas y excepciones o matices procesales antes de concluir."
	}
	return base
}

func (s *Service) summarizeHistory(ctx context.Context, prevSummary string, older []HistoryTurn) (string, error) {
	var sb strings.Builder
	if strings.TrimSpace(prevSummary) != "" {
		sb.WriteString("RESUMEN PREVIO:\n")
		sb.WriteString(truncateRunes(strings.TrimSpace(prevSummary), 2200))
		sb.WriteString("\n\n")
	}
	sb.WriteString("NUEVOS MENSAJES A INTEGRAR EN EL RESUMEN:\n")
	for _, h := range older {
		role := "Usuario"
		if strings.EqualFold(h.Role, "assistant") {
			role = "Asistente"
		}
		sb.WriteString(role)
		sb.WriteString(": ")
		sb.WriteString(truncateRunes(strings.TrimSpace(h.Content), 1400))
		sb.WriteString("\n")
	}

	msgs := []Message{
		{
			Role:    "system",
			Content: "Resume de forma concisa y factual esta conversación jurídica en español para conservar memoria en turnos posteriores. Conserva: hechos del caso, dudas planteadas, normas y artículos exactos mencionados, fechas de Máquina del Tiempo y conclusiones clave. No inventes datos. Máximo 220 palabras.",
		},
		{Role: "user", Content: sb.String()},
	}
	resp, err := s.pool.Call(ctx, msgs, nil, "fast", false)
	if err != nil {
		return "", err
	}
	out, _ := resp.Choices[0].Message.Content.(string)
	out = strings.TrimSpace(out)
	if out == "" {
		return "", fmt.Errorf("resumen vacío")
	}
	return truncateRunes(out, 2400), nil
}

// Chat executes the agentic RAG loop over SQLite and returns the assistant reply with traces & sources.
func (s *Service) Chat(ctx context.Context, req ChatRequest) (ChatResult, error) {
	msgText := strings.TrimSpace(req.Message)
	if msgText == "" && len(req.Attachments) == 0 {
		return ChatResult{}, fmt.Errorf("el mensaje no puede estar vacío")
	}
	if msgText == "" {
		msgText = "Analiza los archivos adjuntos desde el punto de vista jurídico."
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "deep" && mode != "redactor" {
		mode = "fast"
	}

	var traces []string
	var sources []SourceRef
	seenSource := map[string]bool{}
	addSources := func(refs []SourceRef) {
		for _, r := range refs {
			key := r.Kind + "|" + r.URL
			if r.URL != "" && !seenSource[key] {
				seenSource[key] = true
				sources = append(sources, r)
			}
		}
	}

	// 0. Rolling conversation compression when > 6 unsummarized messages exist.
	activeSummary := truncateRunes(strings.TrimSpace(req.Summary), 2400)
	history := req.History
	summarized := false
	keptRecent := len(history)
	if len(history) > compressThreshold {
		splitIdx := len(history) - recentKeepCount
		older := history[:splitIdx]
		recent := history[splitIdx:]
		if newSum, err := s.summarizeHistory(ctx, activeSummary, older); err == nil {
			activeSummary = newSum
			history = recent
			summarized = true
			keptRecent = len(recent)
			traces = append(traces, fmt.Sprintf("🗜️ Memoria comprimida (%d mensajes resumidos, %d recientes)", len(older), len(recent)))
		} else {
			history = recent
		}
	}

	fallbackDate := ""
	var contextBlocks []string

	// 1. Pre-load authoritative context of what the user is currently viewing.
	if req.Context != nil {
		fallbackDate = sanitizeDate(req.Context.Fecha)
		cb := s.tools.BuildPageContext(ctx, *req.Context)
		if cb.ContextText != "" {
			contextBlocks = append(contextBlocks, cb.ContextText)
			traces = append(traces, "📍 Contexto de pantalla cargado: "+cb.Summary)
			addSources(cb.Sources)
		}
	}

	// 2. Auto-detect and pre-load direct article citations mentioned in the question.
	if preTxt, preRefs := s.tools.PreloadCitations(ctx, msgText, fallbackDate); preTxt != "" {
		contextBlocks = append(contextBlocks, "PRE-CARGA AUTOMÁTICA DE ARTÍCULOS CITADOS:\n"+preTxt)
		traces = append(traces, fmt.Sprintf("⚡ Citas detectadas y precargadas (%d refs)", len(preRefs)))
		addSources(preRefs)
	}

	msgText = truncateRunes(msgText, 8000)

	// 3. Build attachments (text blocks + safe raster image parts).
	var imageParts []any
	var attBlocks []string
	atts := req.Attachments
	if len(atts) > 6 {
		atts = atts[:6]
	}
	for _, att := range atts {
		if att.Kind == "image" && isSafeRasterDataURL(att.DataURL) {
			imageParts = append(imageParts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]string{"url": att.DataURL},
			})
			traces = append(traces, "🖼️ Imagen adjunta: "+att.Name)
		} else if strings.TrimSpace(att.Text) != "" {
			body := truncateRunes(strings.TrimSpace(att.Text), 14000)
			meta := att.Kind
			if att.Pages > 0 {
				meta = fmt.Sprintf("pdf · %d págs.", att.Pages)
			}
			attBlocks = append(attBlocks, fmt.Sprintf("<archivo_adjunto nombre=%q tipo=%q>\n%s\n</archivo_adjunto>", att.Name, meta, body))
			traces = append(traces, fmt.Sprintf("📄 Adjunto leído: %s (%s)", att.Name, meta))
		}
	}

	// 4. Construct messages array (system + optional compressed summary + recent history + current turn).
	sysText := s.systemPrompt(mode)
	if activeSummary != "" {
		sysText += "\n\nMEMORIA RESUMIDA DE LA CONVERSACIÓN ANTERIOR:\n" + activeSummary
	}
	messages := []Message{{Role: "system", Content: sysText}}
	for _, h := range history {
		role := strings.ToLower(strings.TrimSpace(h.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		content := truncateRunes(strings.TrimSpace(h.Content), 3500)
		if content == "" {
			continue
		}
		messages = append(messages, Message{Role: role, Content: content})
	}

	var userText strings.Builder
	if len(contextBlocks) > 0 {
		userText.WriteString("CONTEXTO VERIFICADO DEL SISTEMA:\n")
		userText.WriteString(strings.Join(contextBlocks, "\n\n"))
		userText.WriteString("\n\n")
	}
	if len(attBlocks) > 0 {
		userText.WriteString("DOCUMENTOS ADJUNTOS:\n")
		userText.WriteString(strings.Join(attBlocks, "\n\n"))
		userText.WriteString("\n\n")
	}
	userText.WriteString("CONSULTA DEL USUARIO:\n")
	userText.WriteString(msgText)

	if len(imageParts) > 0 {
		parts := append([]any{map[string]any{"type": "text", "text": userText.String()}}, imageParts...)
		messages = append(messages, Message{Role: "user", Content: parts})
	} else {
		messages = append(messages, Message{Role: "user", Content: userText.String()})
	}

	hasImages := len(imageParts) > 0
	toolDefs := s.tools.Definitions()

	// 5. Agentic tool-calling loop.
	const maxSteps = 4
	var lastProvider, lastModel string
	for step := 0; step < maxSteps; step++ {
		resp, err := s.pool.Call(ctx, messages, toolDefs, mode, hasImages)
		if err != nil {
			return ChatResult{}, err
		}
		lastProvider = resp.ProviderUsed
		lastModel = resp.ModelUsed
		choice := resp.Choices[0].Message

		if len(choice.ToolCalls) == 0 {
			reply, _ := choice.Content.(string)
			if strings.TrimSpace(reply) == "" {
				reply = "No se obtuvo respuesta textual del modelo."
			}
			return ChatResult{
				Reply:      reply,
				Traces:     traces,
				Sources:    sources,
				Provider:   lastProvider,
				Model:      lastModel,
				Summary:    activeSummary,
				Summarized: summarized,
				KeptRecent: keptRecent,
			}, nil
		}

		messages = append(messages, choice)
		for _, tc := range choice.ToolCalls {
			out, refs := s.tools.Execute(ctx, tc.Function.Name, tc.Function.Arguments, fallbackDate)
			addSources(refs)
			traces = append(traces, fmt.Sprintf("🔎 %s(%s)", tc.Function.Name, truncateRunes(tc.Function.Arguments, 90)))
			messages = append(messages, Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    out,
			})
		}
	}

	// Final synthesis without tools if maxSteps reached.
	finalResp, err := s.pool.Call(ctx, messages, nil, mode, hasImages)
	if err != nil {
		return ChatResult{}, err
	}
	reply, _ := finalResp.Choices[0].Message.Content.(string)
	return ChatResult{
		Reply:      reply,
		Traces:     traces,
		Sources:    sources,
		Provider:   finalResp.ProviderUsed,
		Model:      finalResp.ModelUsed,
		Summary:    activeSummary,
		Summarized: summarized,
		KeptRecent: keptRecent,
	}, nil
}

func isSafeRasterDataURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(u, "data:image/png;base64,") ||
		strings.HasPrefix(u, "data:image/jpeg;base64,") ||
		strings.HasPrefix(u, "data:image/jpg;base64,") ||
		strings.HasPrefix(u, "data:image/webp;base64,") ||
		strings.HasPrefix(u, "data:image/gif;base64,")
}

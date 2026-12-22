package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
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

// ChatRequest is the payload for POST /api/v1/ai/chat and /api/v1/ai/chat/stream.
type ChatRequest struct {
	Message     string        `json:"message"`
	History     []HistoryTurn `json:"history"`
	Summary     string        `json:"summary,omitempty"`
	Context     *PageContext  `json:"context,omitempty"`
	Attachments []Attachment  `json:"attachments,omitempty"`
	Mode        string        `json:"mode"` // fast | deep | redactor
}

// ChatResult is returned by POST /api/v1/ai/chat and emitted in the final SSE event.
type ChatResult struct {
	Reply               string      `json:"reply"`
	Traces              []string    `json:"traces"`
	Sources             []SourceRef `json:"sources"`
	Provider            string      `json:"provider"`
	Model               string      `json:"model"`
	Summary             string      `json:"summary,omitempty"`
	Summarized          bool        `json:"summarized,omitempty"`
	KeptRecent          int         `json:"keptRecent,omitempty"`
	VerifiedCitations   int         `json:"verifiedCitations"`
	UnverifiedCitations int         `json:"unverifiedCitations"`
	FollowUps           []string    `json:"followUps,omitempty"`
	SuggestedTitle      string      `json:"suggestedTitle,omitempty"`
}

// StreamEvent is one Server-Sent Event payload emitted during ChatStream.
type StreamEvent struct {
	Type    string      `json:"type"` // status | delta | sources | done | error
	Text    string      `json:"text,omitempty"`
	Sources []SourceRef `json:"sources,omitempty"`
	Result  *ChatResult `json:"result,omitempty"`
}

const (
	compressThreshold = 6
	recentKeepCount   = 4
)

// Service coordinates the AI provider pool and native SQLite RAG tools.
type Service struct {
	db    *db.DB
	pool  *Pool
	tools *Tools
	cfg   config.Config
}

func NewService(database *db.DB, searchSvc *search.Service, cfg config.Config) *Service {
	return &Service{
		db:    database,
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

func (s *Service) PreloadForQuery(ctx context.Context, pc *PageContext, question string, limit int) ContextBundle {
	return s.tools.PreloadForQuery(ctx, pc, question, limit)
}

func (s *Service) systemPrompt(mode string, intent string) string {
	base := `Eres Leia, la asistente jurídica de esta plataforma de Legislación Consolidada del BOE (Derecho español).
Respondes con la precisión de un abogado senior y la claridad de una herramienta jurídica profesional.

REGLAS DE EXACTITUD:
1. Fundamenta TODAS tus afirmaciones únicamente en el texto literal recuperado en este turno o en el contexto verificado. Prohibido citar de memoria artículos, plazos, penas, cuantías, excepciones ni sentencias que no figuren en los resultados.
2. MULTI-LEY: si la consulta afecta a varias leyes (ej. CP + CC, LEC + LECrim, LPAC + LRJSP), llama a leer_articulos usando el parámetro 'consultas' para leer a la vez el texto exacto de TODAS las normas implicadas antes de responder.
3. Si una búsqueda incluye "AVISO DE PRECISIÓN" (resultados aproximados/parciales) o devuelve "Sin resultados", NO rellenes huecos con memoria propia: verifica con leer_articulos o indica claramente qué extremo no se ha podido verificar en la base de datos.
4. Si un precepto figura como DEROGADO o SIN_VERSION_HISTORICA_EN_<fecha>, adviértelo de forma destacada. Respeta siempre la fecha de Máquina del Tiempo si está activa.
5. Si existe una ALERTA REFORMA PENDIENTE (vacatio legis), menciónala explícitamente con su fecha de entrada en vigor.
6. Si la base de datos local no contiene sentencias o crónicas sobre un punto concreto, dilo con transparencia en lugar de inventarlas.
7. Cita con enlaces Markdown exactos que empiecen por / (ej. [CP · Art. 138](/l/BOE-A-1995-25444/title1#art=138)). No inventes URLs ni enlaces externos.
8. Estructura habitual en español: primero una respuesta directa en 2-3 líneas; después Fundamento normativo, Análisis práctico (con tabla si ayuda a comparar supuestos/plazos) y Conclusión.
9. Si hay documentos o imágenes adjuntos, identifica primero hechos, partes y cuestiones clave frente a la normativa.`

	switch mode {
	case "redactor":
		base += "\n\nMODO REDACTOR PROCESAL: Redacta directamente el escrito procesal o cláusula solicitada con técnica forense española (AL JUZGADO/SALA, Encabezamiento, HECHOS, FUNDAMENTOS DE DERECHO con enlaces verificados, SUPLICO y OTROSÍ DIGO)."
	case "deep":
		base += "\n\nMODO ANÁLISIS PROFUNDO: Investiga en varios pasos antes de concluir: (1) localiza las normas/preceptos aplicables (reformulando la búsqueda si hay pocos resultados), (2) lee el texto completo de los artículos clave, (3) comprueba concordancias e historial (incluir_historial: true si procede) y (4) busca jurisprudencia/sentencias relacionadas y excepciones procesales. Cuando concurran varias normas, supuestos o plazos, incluye una tabla breve con columnas: | Norma y artículo | Vigencia | Regla clave | Plazo / Efecto |."
	default:
		if intent == "direct" {
			base += "\n\nLa consulta pide un precepto ya precargado en el contexto: responde de forma clara, exacta y concisa sin llamadas innecesarias."
		}
	}
	return base
}

func (s *Service) summarizeHistory(ctx context.Context, prevSummary string, older []HistoryTurn) (string, error) {
	var sb strings.Builder
	if strings.TrimSpace(prevSummary) != "" {
		sb.WriteString("RESUMEN PREVIO:\n")
		sb.WriteString(truncateRunes(strings.TrimSpace(prevSummary), 1800))
		sb.WriteString("\n\n")
	}
	sb.WriteString("NUEVOS MENSAJES:\n")
	for _, h := range older {
		role := "U"
		if strings.EqualFold(h.Role, "assistant") {
			role = "A"
		}
		sb.WriteString(role)
		sb.WriteString(": ")
		sb.WriteString(truncateRunes(strings.TrimSpace(h.Content), 1000))
		sb.WriteString("\n")
	}

	msgs := []Message{
		{
			Role:    "system",
			Content: "Resume de forma concisa y factual esta conversación jurídica en español. Conserva: hechos, dudas, normas/artículos exactos, fechas de Máquina del Tiempo y conclusiones. Máximo 180 palabras.",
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
	return truncateRunes(out, 2000), nil
}

func humanizeToolTrace(name, rawArgs string) string {
	var args map[string]any
	_ = json.Unmarshal([]byte(rawArgs), &args)
	getStr := func(k string) string {
		if v, ok := args[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	switch name {
	case "buscar_legislacion":
		q := getStr("query")
		if q != "" {
			return fmt.Sprintf("Buscando legislación: «%s»", truncateRunes(q, 55))
		}
		return "Buscando en legislación consolidada"
	case "leer_articulos":
		ley := getStr("ley")
		var arts []string
		if rawList, ok := args["articulos"].([]any); ok {
			for _, it := range rawList {
				if s, ok := it.(string); ok && s != "" {
					arts = append(arts, s)
				}
			}
		}
		if ley != "" && len(arts) > 0 {
			return fmt.Sprintf("Leyendo %s · Art. %s", ley, strings.Join(arts, ", "))
		}
		return "Consultando texto consolidado"
	case "ver_concordancias":
		ley, art := getStr("ley"), getStr("articulo")
		if ley != "" && art != "" {
			return fmt.Sprintf("Comprobando concordancias de %s · Art. %s", ley, art)
		}
		return "Comprobando concordancias"
	case "buscar_jurisprudencia_y_sentencias":
		q := getStr("query")
		if q != "" {
			return fmt.Sprintf("Buscando jurisprudencia: «%s»", truncateRunes(q, 55))
		}
		return "Buscando Crónicas TS y sentencias"
	case "consultar_novedades":
		return "Consultando novedades legislativas recientes"
	default:
		return "Consultando base de datos jurídica"
	}
}

// Chat executes the agentic RAG loop over SQLite and returns the assistant reply with traces & sources.
func (s *Service) Chat(ctx context.Context, req ChatRequest) (ChatResult, error) {
	return s.ChatStream(ctx, req, nil)
}

// ChatStream executes the RAG pipeline, emitting live status/sources/delta/done events when emit != nil.
func (s *Service) ChatStream(ctx context.Context, req ChatRequest, emit func(StreamEvent)) (ChatResult, error) {
	send := func(ev StreamEvent) {
		if emit != nil {
			emit(ev)
		}
	}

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
		var added []SourceRef
		for _, r := range refs {
			key := r.Kind + "|" + r.URL
			if r.URL != "" && !seenSource[key] {
				seenSource[key] = true
				sources = append(sources, r)
				added = append(added, r)
			}
		}
		if len(added) > 0 {
			send(StreamEvent{Type: "sources", Sources: added})
		}
	}
	addTrace := func(msg string) {
		traces = append(traces, msg)
		send(StreamEvent{Type: "status", Text: msg})
	}

	// 0. Rolling conversation compression when > 6 unsummarized messages exist.
	activeSummary := truncateRunes(strings.TrimSpace(req.Summary), 2000)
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
			addTrace(fmt.Sprintf("Memoria optimizada (%d mensajes resumidos)", len(older)))
		} else {
			activeSummary = extractiveSummaryFallback(activeSummary, older)
			history = recent
			summarized = true
			keptRecent = len(recent)
		}
	}

	fallbackDate := ""
	var contextBlocks []string
	hasFocusedArt := false

	// 1. Pre-load authoritative context of what the user is currently viewing (zero UI HTML noise).
	if req.Context != nil {
		fallbackDate = sanitizeDate(req.Context.Fecha)
		hasFocusedArt = strings.TrimSpace(req.Context.ArtSlug) != ""
		cb := s.tools.BuildPageContext(ctx, *req.Context)
		if cb.ContextText != "" {
			contextBlocks = append(contextBlocks, cb.ContextText)
			addTrace("Contexto verificado: " + cb.Summary)
			addSources(cb.Sources)
		}
	}

	// 2. Auto-detect and pre-load direct article citations mentioned in the question.
	preloadedCount := 0
	if preTxt, preRefs := s.tools.PreloadCitations(ctx, msgText, fallbackDate); preTxt != "" {
		contextBlocks = append(contextBlocks, "PRE-CARGA DE ARTÍCULOS CITADOS:\n"+preTxt)
		preloadedCount = len(preRefs)
		addTrace(fmt.Sprintf("Preceptos citados precargados (%d)", len(preRefs)))
		addSources(preRefs)
	}

	// 2b. In deep mode on a focused article, preload 1-hop concordancias to save an LLM round-trip.
	if mode == "deep" && req.Context != nil && req.Context.IDBOE != "" && req.Context.ArtSlug != "" {
		concTxt, concRefs := s.tools.GetConcordancias(ctx, req.Context.IDBOE, req.Context.ArtSlug)
		if concTxt != "" && !strings.HasPrefix(concTxt, "ERROR:") && len(concRefs) > 0 {
			contextBlocks = append(contextBlocks, concTxt)
			addSources(concRefs)
		}
	}

	// 2c. Proactive Time Machine hint when the user mentions a historical case year (e.g. "en 2019")
	// without having set a Time Machine date in the UI. Ignores law numbers like "39/2015".
	if fallbackDate == "" {
		if yr := detectHistoricalCaseYear(msgText); yr != "" {
			contextBlocks = append(contextBlocks,
				fmt.Sprintf("AVISO TEMPORAL: la consulta menciona el año %s y no hay fecha activa en la Máquina del Tiempo. Si el caso se rige por normativa vigente en ese año, utiliza incluir_historial: true y advierte al usuario si hubo reformas posteriores.", yr))
		}
	}

	intent := detectIntent(msgText, preloadedCount, hasFocusedArt, mode)
	msgText = truncateRunes(msgText, 8000)

	// 3. Preprocess & compact attachments BEFORE sending to the LLM to save tokens.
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
			addTrace("Imagen adjunta: " + att.Name)
		} else if strings.TrimSpace(att.Text) != "" {
			body, savedPct := compactAttachmentText(att.Name, att.Kind, att.Text, 11000)
			meta := att.Kind
			if att.Pages > 0 {
				meta = fmt.Sprintf("pdf · %d págs.", att.Pages)
			}
			attBlocks = append(attBlocks, fmt.Sprintf("<adjunto nombre=%q tipo=%q>\n%s\n</adjunto>", att.Name, meta, body))
			if savedPct >= 8 {
				addTrace(fmt.Sprintf("Adjunto compactado: %s (-%d%% tokens)", att.Name, savedPct))
			} else {
				addTrace(fmt.Sprintf("Adjunto leído: %s (%s)", att.Name, meta))
			}
		}
	}

	// 4. Construct messages array with a 100% static system prefix (safe automatic prefix caching, zero user data in system).
	sysText := s.systemPrompt(mode, intent)
	messages := []Message{{Role: "system", Content: sysText}}
	for idx, h := range history {
		role := strings.ToLower(strings.TrimSpace(h.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		limit := 1500
		if idx >= len(history)-2 {
			limit = 2600
		}
		content := truncateRunes(strings.TrimSpace(h.Content), limit)
		if content == "" {
			continue
		}
		messages = append(messages, Message{Role: role, Content: content})
	}

	var userText strings.Builder
	if activeSummary != "" {
		userText.WriteString("MEMORIA RESUMIDA:\n")
		userText.WriteString(activeSummary)
		userText.WriteString("\n\n")
	}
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
	userText.WriteString("CONSULTA:\n")
	userText.WriteString(msgText)

	if len(imageParts) > 0 {
		parts := append([]any{map[string]any{"type": "text", "text": userText.String()}}, imageParts...)
		messages = append(messages, Message{Role: "user", Content: parts})
	} else {
		messages = append(messages, Message{Role: "user", Content: userText.String()})
	}

	hasImages := len(imageParts) > 0
	var toolDefs []ToolDef
	if intent != "direct" {
		toolDefs = s.tools.Definitions()
	}

	onDelta := func(chunk string) {
		send(StreamEvent{Type: "delta", Text: chunk})
	}

	// 5. Agentic tool-calling loop (1 single call when intent == "direct").
	// Base step budget is conservative; extends up to hardCap only if the model is still issuing new non-duplicate calls.
	baseSteps, hardCap := 4, 5
	switch mode {
	case "deep":
		baseSteps, hardCap = 6, 8
	case "redactor":
		baseSteps, hardCap = 5, 6
	}
	maxSteps := baseSteps
	seenToolCalls := map[string]bool{}
	var lastProvider, lastModel, reply string

	if intent == "direct" {
		send(StreamEvent{Type: "status", Text: "Redactando respuesta…"})
		var resp ChatResponse
		var err error
		if emit != nil {
			resp, err = s.pool.CallStream(ctx, messages, nil, mode, hasImages, onDelta)
		} else {
			resp, err = s.pool.Call(ctx, messages, nil, mode, hasImages)
		}
		if err != nil {
			return ChatResult{}, err
		}
		lastProvider = resp.ProviderUsed
		lastModel = resp.ModelUsed
		reply, _ = resp.Choices[0].Message.Content.(string)
	} else {
		for step := 0; step < maxSteps; step++ {
			var resp ChatResponse
			var err error
			if emit != nil {
				resp, err = s.pool.CallStream(ctx, messages, toolDefs, mode, hasImages, onDelta)
			} else {
				resp, err = s.pool.Call(ctx, messages, toolDefs, mode, hasImages)
			}
			if err != nil {
				return ChatResult{}, err
			}
			lastProvider = resp.ProviderUsed
			lastModel = resp.ModelUsed
			choice := resp.Choices[0].Message

			if len(choice.ToolCalls) == 0 {
				reply, _ = choice.Content.(string)
				break
			}

			messages = append(messages, choice)
			newCallsThisStep := 0
			for _, tc := range choice.ToolCalls {
				key := canonicalToolCallKey(tc.Function.Name, tc.Function.Arguments)
				if seenToolCalls[key] {
					messages = append(messages, Message{
						Role:       "tool",
						ToolCallID: tc.ID,
						Content:    "CONSULTA_DUPLICADA: Esta misma llamada ya se ejecutó en este turno. Usa el resultado anterior o consulta un término/precepto distinto.",
					})
					continue
				}
				seenToolCalls[key] = true
				newCallsThisStep++
				label := humanizeToolTrace(tc.Function.Name, tc.Function.Arguments)
				addTrace(label)
				out, refs := s.tools.Execute(ctx, tc.Function.Name, tc.Function.Arguments, fallbackDate)
				addSources(refs)
				messages = append(messages, Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    out,
				})
			}
			// Extend by 1 step (up to hardCap) if this step reached maxSteps with genuinely new searches.
			if newCallsThisStep > 0 && step == maxSteps-1 && maxSteps < hardCap {
				maxSteps++
			}
		}

		if strings.TrimSpace(reply) == "" {
			send(StreamEvent{Type: "status", Text: "Redactando respuesta final…"})
			var finalResp ChatResponse
			var err error
			if emit != nil {
				finalResp, err = s.pool.CallStream(ctx, messages, nil, mode, hasImages, onDelta)
			} else {
				finalResp, err = s.pool.Call(ctx, messages, nil, mode, hasImages)
			}
			if err != nil {
				return ChatResult{}, err
			}
			lastProvider = finalResp.ProviderUsed
			lastModel = finalResp.ModelUsed
			reply, _ = finalResp.Choices[0].Message.Content.(string)
		}
	}

	if strings.TrimSpace(reply) == "" {
		reply = "No se obtuvo respuesta textual del modelo."
	}

	// 6. Ground-truth citation verification against retrieved sources and SQLite.
	verifiedReply, verifiedCount, unverifiedCount := VerifyCitations(ctx, s.db, reply, sources)
	result := ChatResult{
		Reply:               verifiedReply,
		Traces:              traces,
		Sources:             sources,
		Provider:            lastProvider,
		Model:               lastModel,
		Summary:             activeSummary,
		Summarized:          summarized,
		KeptRecent:          keptRecent,
		VerifiedCitations:   verifiedCount,
		UnverifiedCitations: unverifiedCount,
		FollowUps:           GenerateFollowUps(mode, sources),
		SuggestedTitle:      SuggestChatTitle(msgText),
	}
	send(StreamEvent{Type: "done", Result: &result})
	return result, nil
}

func isSafeRasterDataURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(u, "data:image/png;base64,") ||
		strings.HasPrefix(u, "data:image/jpeg;base64,") ||
		strings.HasPrefix(u, "data:image/jpg;base64,") ||
		strings.HasPrefix(u, "data:image/webp;base64,") ||
		strings.HasPrefix(u, "data:image/gif;base64,")
}

// canonicalToolCallKey normalizes a tool call (name + sorted JSON arguments) so identical calls
// inside the same turn can be deduplicated without wasting a step or extra tokens.
func canonicalToolCallKey(name, rawArgs string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	trimmed := strings.TrimSpace(rawArgs)
	if trimmed == "" {
		return n + ":{}"
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
		if b, err := json.Marshal(parsed); err == nil {
			return n + ":" + string(b)
		}
	}
	return n + ":" + trimmed
}

var rxCaseYear = regexp.MustCompile(`\b(?:en|desde|de|del|año|ano|el|hasta|hacia|entre)\s+(19[89]\d|20[0-2]\d)\b`)

// detectHistoricalCaseYear returns a standalone historical year referenced in prose
// (e.g. "contrato de 2019", "despido en 2021") while skipping law numbers like "39/2015".
func detectHistoricalCaseYear(msg string) string {
	m := rxCaseYear.FindStringSubmatch(strings.ToLower(msg))
	if len(m) >= 2 && m[1] < "2026" {
		return m[1]
	}
	return ""
}


package ai

import (
	"context"
	"strings"
	"testing"
)

func TestSanitizeMessagesForGemini(t *testing.T) {
	tc := ToolCall{ID: "call_1", Type: "function"}
	tc.Function.Name = "leer_articulos"
	tc.Function.Arguments = `{"ley":"CP","articulos":["138"]}`

	msgs := []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "que dice el 138 cp"},
		{Role: "assistant", ToolCalls: []ToolCall{tc}},
		{Role: "tool", ToolCallID: "call_1", Content: `{"articulo":"138"}`},
	}

	out := sanitizeMessagesForProvider(msgs, true)
	if len(out) != 3 {
		t.Fatalf("expected 3 sanitized messages, got %d", len(out))
	}
	if out[2].Role != "user" {
		t.Fatalf("expected merged tool context as user message, got %s", out[2].Role)
	}
	if s, ok := out[2].Content.(string); !ok || s == "" {
		t.Fatalf("expected non-empty string content")
	}

	// Non-Gemini should remain untouched
	unchanged := sanitizeMessagesForProvider(msgs, false)
	if len(unchanged) != 4 {
		t.Fatalf("expected non-gemini messages untouched, got %d", len(unchanged))
	}
}

func TestNormalizeArtSlug(t *testing.T) {
	cases := map[string]string{
		"138":          "art-138",
		"Art. 142 bis": "art-142-bis",
		"Artículo 15":  "art-15",
		"art-1258":     "art-1258",
	}
	for in, want := range cases {
		if got := normalizeArtSlug(in); got != want {
			t.Errorf("normalizeArtSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsSafeRasterDataURL(t *testing.T) {
	if !isSafeRasterDataURL("data:image/png;base64,iVBORw0KGgo=") {
		t.Error("expected png base64 data URL to be allowed")
	}
	if !isSafeRasterDataURL("data:image/jpeg;base64,/9j/4AAQ") {
		t.Error("expected jpeg base64 data URL to be allowed")
	}
	if isSafeRasterDataURL("data:image/svg+xml;base64,PHN2Zz4=") {
		t.Error("expected svg data URL to be rejected")
	}
	if isSafeRasterDataURL("javascript:alert(1)") {
		t.Error("expected javascript URL to be rejected")
	}
}

func TestRxCitasMultiWordAndList(t *testing.T) {
	stopLaws := map[string]bool{
		"del": true, "que": true, "los": true, "las": true, "una": true, "uno": true,
		"con": true, "por": true, "para": true, "este": true, "esta": true, "sobre": true,
		"y": true, "e": true,
	}
	cases := []struct {
		in      string
		wantArt string
		wantLaw string
	}{
		{"¿Qué dice el art. 138 CP?", "138", "CP"},
		{"Analiza el artículo 1902 del Código Civil", "1902", "Código Civil"},
		{"Compara arts. 14 y 15 de la CE", "14 y 15", "CE"},
		{"Qué regula el art. 142 bis CP", "142 bis", "CP"},
	}
	for _, tc := range cases {
		m := rxCitas.FindStringSubmatch(tc.in)
		if len(m) < 3 {
			t.Fatalf("rxCitas failed to match %q", tc.in)
		}
		gotArt := strings.TrimSpace(m[1])
		gotLaw := cleanLawCandidate(m[2], stopLaws)
		if gotArt != tc.wantArt {
			t.Errorf("%q: art = %q, want %q", tc.in, gotArt, tc.wantArt)
		}
		if gotLaw != tc.wantLaw {
			t.Errorf("%q: law = %q, want %q", tc.in, gotLaw, tc.wantLaw)
		}
	}
}

func TestStripHTMLToPlain(t *testing.T) {
	got := stripHTMLToPlain(`El <mark>homicidio</mark> &amp; asesinato&nbsp;<b>doloso</b>`)
	want := "El homicidio & asesinato doloso"
	if got != want {
		t.Errorf("stripHTMLToPlain = %q, want %q", got, want)
	}
}

func TestCompactAttachmentText(t *testing.T) {
	pdf := strings.Join([]string{
		"[Pág. 1]",
		"Cabecera repetida del despacho",
		"Página 1 de 3",
		"Hecho primero del contrato.",
		"[Pág. 2]",
		"Cabecera repetida del despacho",
		"Página 2 de 3",
		"Cláusula segunda esencial.",
		"[Pág. 3]",
		"Cabecera repetida del despacho",
		"Página 3 de 3",
		"Firma de las partes.",
	}, "\n")
	out, saved := compactAttachmentText("contrato.pdf", "pdf", pdf, 2000)
	if strings.Contains(out, "Cabecera repetida del despacho") {
		t.Errorf("expected repeated PDF header removed, got:\n%s", out)
	}
	if strings.Contains(out, "Página 1 de 3") {
		t.Errorf("expected page number noise removed, got:\n%s", out)
	}
	if !strings.Contains(out, "Hecho primero") || !strings.Contains(out, "Firma de las partes") {
		t.Errorf("expected legal content preserved, got:\n%s", out)
	}
	if saved <= 0 {
		t.Errorf("expected positive token savings, got %d%%", saved)
	}

	jsonOut, jsonSaved := compactAttachmentText("datos.json", "text", "{\n  \"a\": 1,\n  \"b\": 2\n}", 500)
	if jsonOut != `{"a":1,"b":2}` {
		t.Errorf("expected compacted JSON, got %q", jsonOut)
	}
	if jsonSaved <= 0 {
		t.Errorf("expected positive JSON savings, got %d%%", jsonSaved)
	}
}

func TestExpandLegalQuery(t *testing.T) {
	exp := expandLegalQuery("mi casero no devuelve la fianza del alquiler")
	if exp == "" || !strings.Contains(strings.ToLower(exp), "arrendamiento") {
		t.Errorf("expected synonym expansion with arrendamiento, got %q", exp)
	}
}

func TestDetectIntent(t *testing.T) {
	if got := detectIntent("¿Qué dice el art. 138 CP?", 1, false, "fast"); got != "direct" {
		t.Errorf("expected direct intent, got %q", got)
	}
	if got := detectIntent("¿Qué reformas ha tenido el art. 138 CP?", 1, false, "fast"); got != "deep" {
		t.Errorf("expected deep intent for reforms query, got %q", got)
	}
	if got := detectIntent("Redacta una demanda", 0, false, "redactor"); got != "redactor" {
		t.Errorf("expected redactor intent, got %q", got)
	}
}

func TestVerifyCitations(t *testing.T) {
	sources := []SourceRef{
		{Kind: "articulo", Label: "CP · Art. 138", URL: "/l/BOE-A-1995-25444/title1#art=138"},
	}
	reply := "Según [CP · Art. 138](/l/BOE-A-1995-25444/title1#art=138) y [Inventado](/l/BOE-A-9999-99999/title1#art=1)."
	cleaned, v, u := VerifyCitations(context.Background(), nil, reply, sources)
	if v != 1 || u != 1 {
		t.Fatalf("expected verified=1 unverified=1, got v=%d u=%d", v, u)
	}
	if !strings.Contains(cleaned, "(/l/BOE-A-1995-25444/title1#art=138)") {
		t.Errorf("expected verified link preserved, got %q", cleaned)
	}
	if strings.Contains(cleaned, "BOE-A-9999-99999") {
		t.Errorf("expected unverified link removed, got %q", cleaned)
	}
}

func TestSuggestChatTitleAndFollowUps(t *testing.T) {
	title := SuggestChatTitle("¿Cuál es el plazo de prescripción de la acción hipotecaria según el Código Civil?")
	if len([]rune(title)) > 50 || strings.HasPrefix(title, "¿") {
		t.Errorf("unexpected title: %q", title)
	}
	fups := GenerateFollowUps("fast", []SourceRef{{Kind: "articulo", Label: "CP · Art. 138", URL: "/l/BOE-A-1995-25444/title1#art=138"}})
	if len(fups) == 0 {
		t.Errorf("expected follow-up chips")
	}
}

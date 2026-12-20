package ai

import (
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

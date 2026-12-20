package search

import "testing"

func TestMatchAmbitoCCAA(t *testing.T) {
	cases := []struct {
		ambito string
		filter string
		want   bool
	}{
		{"Estatal", "autonomico:andalucia", true},
		{"Europeo", "autonomico:andalucia", true},
		{"Autonómico (Andalucía)", "autonomico:andalucia", true},
		{"Autonómico (Cataluña)", "autonomico:andalucia", false},
		{"Autonómico (Cataluña)", "autonomico:cataluna", true},
		{"Autonómico (País Vasco)", "autonomico:pais vasco", true},
		{"Autonómico (Castilla y León)", "autonomico:castilla y leon", true},
		{"Autonómico (Aragón)", "autonomico:aragon", true},
		{"Autonómico (Andalucía)", "autonomico", true},
		{"Estatal", "autonomico", false},
		{"Europeo", "europeo", true},
		{"Estatal", "europeo", false},
	}
	for _, tc := range cases {
		if got := MatchAmbito(tc.ambito, tc.filter); got != tc.want {
			t.Errorf("MatchAmbito(%q, %q) = %v, want %v", tc.ambito, tc.filter, got, tc.want)
		}
	}
}

func TestSmartQueryHelpers(t *testing.T) {
	phrases, rem := extractQuotedPhrases(`"daño moral" en el codigo civil`)
	if len(phrases) != 1 || phrases[0] != "dano moral" {
		t.Fatalf("unexpected phrases: %#v", phrases)
	}
	words := tokenizeQuery(rem)
	// Stopwords "en" and "el" must be filtered out
	if len(words) != 2 || words[0] != "codigo" || words[1] != "civil" {
		t.Fatalf("unexpected tokens: %#v", words)
	}
	fts := buildFTSQueryWithPhrases(words, phrases)
	want := `"dano moral" AND codigo* AND civil*`
	if fts != want {
		t.Fatalf("buildFTSQueryWithPhrases = %q, want %q", fts, want)
	}

	if !MatchAmbitoNorm("Autonómico", "Ley 4/2023 de la Comunidad Autónoma de Andalucía", "autonomico:andalucia") {
		t.Fatalf("expected generic Autonómico BOE norm mentioning Andalucía to match andalucia")
	}
	if MatchAmbitoNorm("Autonómico", "Ley 4/2023 de la Comunidad Autónoma de Andalucía", "autonomico:cataluna") {
		t.Fatalf("did not expect Andalucía norm to match cataluna")
	}
}


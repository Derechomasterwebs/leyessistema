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

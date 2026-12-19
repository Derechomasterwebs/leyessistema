package eurlex

import "testing"

func TestParseActHTMLAndHelpers(t *testing.T) {
	if got := IDForCELEX("32016R0679"); got != "CELEX-32016R0679" {
		t.Fatalf("IDForCELEX = %q, want CELEX-32016R0679", got)
	}
	if got := inferEURango("32016R0679"); got != "Reglamento (UE)" {
		t.Fatalf("inferEURango = %q", got)
	}
	if got := inferEURango("32019L0770"); got != "Directiva (UE)" {
		t.Fatalf("inferEURango = %q", got)
	}

	raw := `<html><head><title>RGPD</title></head><body>
		<h1>Reglamento General de Protección de Datos</h1>
		<p>Artículo 1. Objeto</p>
		<p>El presente Reglamento establece las normas relativas a la protección de las personas físicas.</p>
		<p>Artículo 2. Ámbito de aplicación material</p>
		<p>Se aplica al tratamiento total o parcialmente automatizado de datos personales.</p>
	</body></html>`

	arts := ParseActHTML(ActMeta{CELEX: "32016R0679", Title: "RGPD", Date: "2016-04-27"}, raw)
	if len(arts) != 2 {
		t.Fatalf("expected 2 articles, got %d", len(arts))
	}
	if arts[0].Slug != "art-1" || arts[1].Slug != "art-2" {
		t.Fatalf("unexpected slugs: %+v", arts)
	}
}

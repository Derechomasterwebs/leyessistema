package remisiones

import "testing"

func TestExtractAnalisisRefsNestedAndCodes(t *testing.T) {
	analisis := map[string]any{
		"referencias": map[string]any{
			"anteriores": []any{
				map[string]any{
					"id_norma": "BOE-A-2015-11430",
					"relacion": map[string]any{"codigo": "270"},
				},
			},
			"posteriores": []any{
				map[string]any{
					"id_norma": "BOE-A-2023-1000",
					"relacion": map[string]any{"codigo": "210"},
				},
			},
		},
	}
	catalog := map[string]bool{
		"BOE-A-2015-11430": true,
		"BOE-A-2023-1000":  true,
	}
	sal, ent := extractAnalisisRefs(analisis, catalog)
	if len(sal) != 1 || sal[0].idBoe != "BOE-A-2015-11430" || sal[0].relacion != "MODIFICA" {
		t.Fatalf("unexpected salientes: %#v", sal)
	}
	if len(ent) != 1 || ent[0].idBoe != "BOE-A-2023-1000" || ent[0].relacion != "SE DEROGA" {
		t.Fatalf("unexpected entrantes: %#v", ent)
	}
}

func TestRxArtCitaMatchesEstatutoDeLosTrabajadores(t *testing.T) {
	text := "El plazo de prescripción de esta acción es el previsto en el apartado 2 del artículo 59 del texto refundido de la Ley del Estatuto de los Trabajadores, iniciándose el cómputo."
	matches := rxArtCita.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		t.Fatalf("expected citation match in %q", text)
	}
	destID := resolveNormaDestino(matches[0][2], map[string]string{})
	if destID != "BOE-A-2015-11430" {
		t.Fatalf("resolveNormaDestino(%q) = %q, want BOE-A-2015-11430", matches[0][2], destID)
	}
}

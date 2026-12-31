package plazos

import (
	"testing"
)

func TestParseBOECalendarXMLDiasInhabiles(t *testing.T) {
	sample := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<documento>
  <metadatos>
    <identificador>BOE-A-2026-23826</identificador>
    <titulo>Resolución de 5 de noviembre de 2026, de la Secretaría de Estado de Función Pública, por la que se establece a efectos de cómputo de plazos, el calendario de días inhábiles en el ámbito de la Administración General del Estado para el año 2027.</titulo>
    <fecha_publicacion>20261114</fecha_publicacion>
    <url_html>https://www.boe.es/diario_boe/txt.php?id=BOE-A-2026-23826</url_html>
  </metadatos>
  <texto>
    <p>Enero:</p>
    <p>Día 1: Inhábil en todo el territorio nacional.</p>
    <p>Día 6: Inhábil en todo el territorio nacional.</p>
    <p>Febrero:</p>
    <p>Día 28: Inhábil en la Comunidad Autónoma de Andalucía.</p>
    <p>Mayo:</p>
    <p>Día 1: Inhábil en todo el territorio nacional.</p>
    <p>Día 2: Inhábil en la Comunidad de Madrid.</p>
    <p>Agosto:</p>
    <p>Día 15: Inhábil en todo el territorio nacional.</p>
    <p>Octubre:</p>
    <p>Día 12: Inhábil en todo el territorio nacional.</p>
    <p>Noviembre:</p>
    <p>Día 1: Inhábil en todo el territorio nacional.</p>
    <p>Diciembre:</p>
    <p>Día 6: Inhábil en todo el territorio nacional.</p>
    <p>Día 8: Inhábil en todo el territorio nacional.</p>
    <p>Día 25: Inhábil en todo el territorio nacional.</p>
    <p>Notas aclaratorias:</p>
    <p>1. En la Comunidad Autónoma de Canarias, en las islas de El Hierro y Tenerife hay festivos insulares específicos.</p>
  </texto>
</documento>`)

	parsed, err := ParseBOECalendarXML(sample, "")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if parsed.Year != 2027 || parsed.Tipo != TipoDiasInhabilesAGE || parsed.BOEID != "BOE-A-2026-23826" {
		t.Fatalf("unexpected metadata: %+v", parsed)
	}
	if !parsed.Valid {
		t.Fatalf("expected valid calendar, got summary: %s", parsed.ResumenValidacion)
	}
	if len(parsed.Notas) != 1 {
		t.Fatalf("expected 1 clarifying note for Canarias, got %d", len(parsed.Notas))
	}
	foundMadrid := false
	for _, h := range parsed.Holidays {
		if h.Fecha == "2027-05-02" && h.CCAA == "madrid" {
			foundMadrid = true
		}
	}
	if !foundMadrid {
		t.Fatalf("expected Madrid holiday on 2027-05-02, got %+v", parsed.Holidays)
	}
}

package boe_test

import (
	"testing"

	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/timemachine"
)

func TestParseNormaXMLAndTimeMachine(t *testing.T) {
	sample := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<response>
  <status><code>200</code></status>
  <data>
    <texto>
      <bloque tipo="encabezado" titulo="TÍTULO I">
        <version fecha_vigencia="20000101">
          <p class="titulo_num">TÍTULO I</p>
          <p class="titulo_tit">De las obligaciones</p>
        </version>
      </bloque>
      <bloque tipo="precepto" titulo="Artículo 1.">
        <version fecha_vigencia="20000101" id_norma="BOE-A-2000-1">
          <p class="articulo">Artículo 1.</p>
          <p>Redacción original del precepto primero.</p>
        </version>
        <version fecha_vigencia="20200601" id_norma="BOE-A-2020-2">
          <p class="articulo">Artículo 1.</p>
          <p>Redacción reformada del precepto primero.</p>
          <blockquote><p>Se modifica por Ley 2/2020.</p></blockquote>
        </version>
        <version fecha_vigencia="20990101" id_norma="BOE-A-2098-9">
          <p class="articulo">Artículo 1.</p>
          <p>Redacción futura en vacatio legis.</p>
        </version>
      </bloque>
    </texto>
  </data>
</response>`)

	arts, proxVig, err := boe.ParseNormaXMLComplete(sample, "20261219")
	if err != nil {
		t.Fatalf("parse xml: %v", err)
	}
	if proxVig != "20990101" {
		t.Fatalf("expected proximaVigencia 20990101, got %q", proxVig)
	}
	if len(arts) != 1 {
		t.Fatalf("expected 1 article, got %d", len(arts))
	}
	a := arts[0]
	if len(a.Versiones) != 2 {
		t.Fatalf("expected 2 versions (current + 1 historical), got %d", len(a.Versiones))
	}

	var vers []timemachine.VersionRow
	for _, v := range a.Versiones {
		vers = append(vers, timemachine.VersionRow{
			VigenteDesde:     v.VigenteDesde,
			VigenteHasta:     v.VigenteHasta,
			IDNormaRedaccion: v.IDNormaRedaccion,
			NotaMod:          v.NotaMod,
			Titulo:           v.Titulo,
			Markdown:         v.Markdown,
			HTML:             v.HTML,
			EsActual:         v.EsActual,
		})
	}

	res2015 := timemachine.Resolve(vers, "2015-05-01", "2000-01-01", "", "2000-01-01", "", false)
	if res2015.Markdown == "" || res2015.EsDerogado {
		t.Fatalf("expected active 2015 version, got %+v", res2015)
	}
	if res2015.HTML != "<p>Redacción original del precepto primero.</p>" {
		t.Fatalf("unexpected 2015 html: %q", res2015.HTML)
	}
	resNow := timemachine.Resolve(vers, "", "2000-01-01", "", "2000-01-01", "2099-01-01", false)
	if resNow.ReformaPendISO != "2099-01-01" {
		t.Fatalf("expected pending reform 2099-01-01, got %q", resNow.ReformaPendISO)
	}
}

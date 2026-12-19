package web_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Derechomasterwebs/leyessistema/internal/aliasia"
	"github.com/Derechomasterwebs/leyessistema/internal/auth"
	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/config"
	"github.com/Derechomasterwebs/leyessistema/internal/cronicas"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
	"github.com/Derechomasterwebs/leyessistema/internal/eurlex"
	"github.com/Derechomasterwebs/leyessistema/internal/pdf"
	"github.com/Derechomasterwebs/leyessistema/internal/push"
	"github.com/Derechomasterwebs/leyessistema/internal/remisiones"
	"github.com/Derechomasterwebs/leyessistema/internal/search"
	syncpkg "github.com/Derechomasterwebs/leyessistema/internal/sync"
	"github.com/Derechomasterwebs/leyessistema/internal/web"
)

func TestHandlerRegistersAllRoutesWithoutPanic(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Config{
		SiteURL:     "https://bcloud.es.eu.org",
		DataDir:     tmp,
		DBPath:      filepath.Join(tmp, "test.db"),
		PDFCacheDir: filepath.Join(tmp, "pdf"),
		UploadsDir:  filepath.Join(tmp, "uploads"),
	}
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()

	boeClient := boe.NewClient(4)
	authStore := auth.NewStore(database)
	srv, err := web.NewServer(
		cfg, "test", database,
		authStore,
		search.NewService(database),
		syncpkg.NewEngine(database, boeClient, cfg),
		remisiones.NewService(database, boeClient),
		aliasia.NewService(database, cfg),
		cronicas.NewService(database, cfg),
		eurlex.NewService(database),
		pdf.NewService("weasyprint", cfg.PDFCacheDir),
		push.NewService(database, cfg.SiteURL),
	)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	h := srv.Handler()

	// Seed a norm and a novedad event containing cambios_json so {{range .Cambios}} is exercised
	_ = database.WithWriteLock(func() error {
		_, err := database.SQL().Exec(`INSERT INTO normas(id_boe, titulo, ambito, fecha_actualizacion_boe, sin_articulado, total_articulos, total_bloques) VALUES('BOE-A-1889-4763', 'Código Civil', 'Estatal', '20261219T061527Z', 0, 1941, 43)`)
		if err != nil {
			return err
		}
		_, err = database.SQL().Exec(`INSERT INTO novedades_eventos(id_boe, tipo, fecha, modificados, cambios_json) VALUES('BOE-A-1889-4763', 'reforma_consolidada', '2026-12-19', 1, '[{"slug":"art-1902","titulo":"Artículo 1902.","nota":"Modificado"}]')`)
		return err
	})

	for _, path := range []string{"/health", "/", "/static/css/styles.css", "/novedades", "/tablon", "/admin/login", "/llms.txt", "/openapi.json", "/robots.txt", "/sitemap.xml", "/manifest.json", "/api/v1/push/vapid-key"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d, want 200", path, rec.Code)
		}
	}

	// Seed EU regulation (CELEX), Andalucia norm, and Cataluna norm to verify CELEX routing + CCAA filtering.
	if err := database.WithWriteLock(func() error {
		if _, err := database.SQL().Exec(`INSERT INTO normas(id_boe, titulo, ambito, fecha_actualizacion_boe, sin_articulado, total_articulos, total_bloques) VALUES('CELEX-32016R0679', 'RGPD (UE) 2016/679', 'Europeo', '20261219T061527Z', 0, 1, 1)`); err != nil {
			return err
		}
		if _, err := database.SQL().Exec(`INSERT INTO bloques(id_boe, slug, nombre, orden) VALUES('CELEX-32016R0679', 'title1', 'Texto principal', 1)`); err != nil {
			return err
		}
		if _, err := database.SQL().Exec(`INSERT INTO articulos(id_boe, bloque_id, bloque_slug, slug, orden, titulo, markdown_vigente, html_vigente, hash_vigente) VALUES('CELEX-32016R0679', 1, 'title1', 'art-1', 1, 'Artículo 1', 'Contenido', '<p>Contenido</p>', 'h1')`); err != nil {
			return err
		}
		if _, err := database.SQL().Exec(`INSERT INTO normas(id_boe, titulo, ambito, fecha_actualizacion_boe, sin_articulado, total_articulos, total_bloques) VALUES('BOE-A-2026-1001', 'Ley de Andalucía Test', 'Autonómico (Andalucía)', '20261219T061527Z', 0, 1, 1)`); err != nil {
			return err
		}
		if _, err := database.SQL().Exec(`INSERT INTO normas(id_boe, titulo, ambito, fecha_actualizacion_boe, sin_articulado, total_articulos, total_bloques) VALUES('BOE-A-2026-1002', 'Ley de Cataluña Test', 'Autonómico (Cataluña)', '20261219T061527Z', 0, 1, 1)`); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("seed ccaa/celex: %v", err)
	}

	reqEU := httptest.NewRequest(http.MethodGet, "/l/CELEX-32016R0679/title1", nil)
	recEU := httptest.NewRecorder()
	h.ServeHTTP(recEU, reqEU)
	if recEU.Code != http.StatusOK {
		t.Fatalf("GET /l/CELEX-32016R0679/title1 returned %d, want 200", recEU.Code)
	}

	reqCCAA := httptest.NewRequest(http.MethodGet, "/?ambito=autonomico&ccaa=andalucia", nil)
	recCCAA := httptest.NewRecorder()
	h.ServeHTTP(recCCAA, reqCCAA)
	if recCCAA.Code != http.StatusOK {
		t.Fatalf("GET /?ambito=autonomico&ccaa=andalucia returned %d, want 200", recCCAA.Code)
	}
	body := recCCAA.Body.String()
	for _, want := range []string{"Ley de Andalucía Test", "RGPD (UE) 2016/679", "Código Civil", `id="ccaa-select"`} {
		if !contains(body, want) {
			t.Errorf("CCAA response missing %q", want)
		}
	}
	if contains(body, "Ley de Cataluña Test") {
		t.Errorf("CCAA response for andalucia must not include Ley de Cataluña Test")
	}

	// Verify Google-like direct citation jump ("art 1 rgpd")
	_ = database.WithWriteLock(func() error {
		_, err := database.SQL().Exec(`INSERT OR IGNORE INTO norma_alias(id_boe, alias, origen) VALUES('CELEX-32016R0679', 'rgpd', 'manual')`)
		return err
	})
	reqJump := httptest.NewRequest(http.MethodGet, "/buscar?q=art+1+rgpd", nil)
	recJump := httptest.NewRecorder()
	h.ServeHTTP(recJump, reqJump)
	if recJump.Code != http.StatusOK {
		t.Fatalf("GET /buscar?q=art+1+rgpd returned %d, want 200", recJump.Code)
	}
	if !contains(recJump.Body.String(), "Salto directo") {
		t.Errorf("expected Salto directo card for art 1 rgpd")
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexString(s, sub) >= 0)
}

func indexString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

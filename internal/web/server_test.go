package web_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Derechomasterwebs/leyessistema/internal/aliasia"
	"github.com/Derechomasterwebs/leyessistema/internal/auth"
	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/cendoj"
	"github.com/Derechomasterwebs/leyessistema/internal/config"
	"github.com/Derechomasterwebs/leyessistema/internal/cronicas"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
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
		pdf.NewService("weasyprint", cfg.PDFCacheDir),
		push.NewService(database, cfg.SiteURL),
		cendoj.NewService(database, authStore, cfg.DataDir, ":8080"),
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
}

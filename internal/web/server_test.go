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
	"github.com/Derechomasterwebs/leyessistema/internal/pdf"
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
	srv, err := web.NewServer(
		cfg, "test", database,
		auth.NewStore(database),
		search.NewService(database),
		syncpkg.NewEngine(database, boeClient, cfg),
		remisiones.NewService(database, boeClient),
		aliasia.NewService(database, cfg),
		cronicas.NewService(database, cfg),
		pdf.NewService("weasyprint", cfg.PDFCacheDir),
	)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	h := srv.Handler()
	for _, path := range []string{"/health", "/", "/static/css/styles.css", "/novedades", "/tablon", "/admin/login", "/llms.txt", "/openapi.json", "/robots.txt", "/sitemap.xml", "/manifest.json"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d, want 200", path, rec.Code)
		}
	}
}

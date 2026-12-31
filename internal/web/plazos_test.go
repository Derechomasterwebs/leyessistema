package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWithPlazosIsolationRecoversPanic(t *testing.T) {
	s := &Server{}
	h := s.withPlazosIsolation(func(w http.ResponseWriter, r *http.Request) {
		panic("fallo simulado en modulo plazos")
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/plazos/calcular?n=15", nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on recovered panic, got %d", rec.Code)
	}
}

func TestAPIPlazosDegradesWhenNil(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/plazos/calcular?fecha=2026-07-28&n=15&orden=civil", nil)
	rec := httptest.NewRecorder()
	s.handleAPIPlazosCalcular(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when plazos service is nil, got %d", rec.Code)
	}
}

package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/ai"
	"github.com/Derechomasterwebs/leyessistema/internal/aliasia"
	"github.com/Derechomasterwebs/leyessistema/internal/assets"
	"github.com/Derechomasterwebs/leyessistema/internal/auth"
	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/config"
	"github.com/Derechomasterwebs/leyessistema/internal/cronicas"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
	"github.com/Derechomasterwebs/leyessistema/internal/guard"
	"github.com/Derechomasterwebs/leyessistema/internal/pdf"
	"github.com/Derechomasterwebs/leyessistema/internal/plazos"
	"github.com/Derechomasterwebs/leyessistema/internal/push"
	"github.com/Derechomasterwebs/leyessistema/internal/remisiones"
	"github.com/Derechomasterwebs/leyessistema/internal/search"
	syncpkg "github.com/Derechomasterwebs/leyessistema/internal/sync"
	"github.com/Derechomasterwebs/leyessistema/internal/telegram"
	"github.com/Derechomasterwebs/leyessistema/internal/timemachine"
)

var (
	rxBOEID     = regexp.MustCompile(`(?i)^BOE-[A-Z]-\d{4}-\d+$`)
	rxSafeDate  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	rxSafeBlock = regexp.MustCompile(`^[a-z0-9-]+$`)
)

// Server serves all SSR pages, API v1 endpoints, meta files and /admin UI.
type Server struct {
	cfg        config.Config
	version    string
	db         *db.DB
	auth       *auth.Store
	search     *search.Service
	sync       *syncpkg.Engine
	remisiones *remisiones.Service
	aliasIA    *aliasia.Service
	cronicas   *cronicas.Service
	pdf        *pdf.Service
	pdfQueue   *pdf.Queue
	push       *push.Service
	ai         *ai.Service
	tg         *telegram.Service
	plazos     *plazos.Service
	guard      *guard.Guard
	stopGuard  chan struct{}
	closeOnce  sync.Once

	templates map[string]*template.Template
	staticFS  http.Handler

	loginMu       sync.Mutex
	loginAttempts map[string][]time.Time
}

// NewServer constructs a configured HTTP server backed by embedded templates/assets.
func NewServer(
	cfg config.Config,
	version string,
	database *db.DB,
	authStore *auth.Store,
	searchSvc *search.Service,
	syncEng *syncpkg.Engine,
	remSvc *remisiones.Service,
	aliasSvc *aliasia.Service,
	cronSvc *cronicas.Service,
	pdfSvc *pdf.Service,
	pushSvc *push.Service,
	aiSvc *ai.Service,
	tgSvc *telegram.Service,
) (*Server, error) {
	subStatic, err := fs.Sub(assets.FS, "static")
	if err != nil {
		return nil, err
	}
	pages := []string{
		"home.html", "search.html", "norma.html",
		"novedades.html", "tablon.html", "plazos.html", "privacidad.html",
		"admin_login.html", "admin.html",
	}
	tmpls := make(map[string]*template.Template, len(pages))
	for _, p := range pages {
		t, err := template.ParseFS(assets.FS, "templates/layout.html", "templates/"+p)
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", p, err)
		}
		tmpls[p] = t
	}

	var q *pdf.Queue
	if pdfSvc != nil {
		q = pdf.NewQueue(pdfSvc, 2)
		if tgSvc != nil {
			q.SetTelegramSender(tgSvc.SendDocument)
		}
	}

	g := guard.New(cfg.PDFCacheDir)
	if pdfSvc != nil {
		g.SetOnLevelChange(func(level string, snap guard.Snapshot) {
			if level == guard.LevelPressure {
				removed, freed := pdfSvc.PruneCache(pdf.DefaultCacheMaxBytes/2, 7*24*time.Hour)
				log.Printf("[guard] PRESIÓN (%s) — caché PDF podada: %d archivos (%.1f MB)", snap.Reason, removed, float64(freed)/(1<<20))
			} else if level == guard.LevelCritical {
				removed, freed := pdfSvc.PruneCache(50<<20, 24*time.Hour)
				log.Printf("[guard] CRÍTICO (%s) — poda agresiva caché PDF: %d archivos (%.1f MB)", snap.Reason, removed, float64(freed)/(1<<20))
			}
		})
	}
	stopGuard := make(chan struct{})
	g.Start(stopGuard, 5*time.Second)

	return &Server{
		cfg:           cfg,
		version:       version,
		db:            database,
		auth:          authStore,
		search:        searchSvc,
		sync:          syncEng,
		remisiones:    remSvc,
		aliasIA:       aliasSvc,
		cronicas:      cronSvc,
		pdf:           pdfSvc,
		pdfQueue:      q,
		push:          pushSvc,
		ai:            aiSvc,
		tg:            tgSvc,
		guard:         g,
		stopGuard:     stopGuard,
		templates:     tmpls,
		staticFS:      http.StripPrefix("/static/", http.FileServer(http.FS(subStatic))),
		loginAttempts: map[string][]time.Time{},
	}, nil
}

// Close stops background server monitors cleanly during shutdown.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		if s.stopGuard != nil {
			close(s.stopGuard)
		}
	})
}

// AllowBackgroundSync reports whether host resources allow periodic background sync work.
func (s *Server) AllowBackgroundSync() bool {
	if s.guard == nil {
		return true
	}
	return s.guard.AllowBackgroundSync()
}

// Handler builds the root http.Handler with GZip compression and security headers.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Health & PWA / Static
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.Handle("GET /static/", s.staticFS)
	mux.HandleFunc("GET /favicon.ico", s.serveStaticFile("static/favicon.ico", "image/x-icon"))
	mux.HandleFunc("GET /sw.js", s.serveStaticFile("static/js/sw.js", "application/javascript; charset=utf-8"))
	mux.HandleFunc("GET /manifest.json", s.handleManifest)

	// SEO & AI agent endpoints
	mux.HandleFunc("GET /robots.txt", s.handleRobots)
	mux.HandleFunc("GET /llms.txt", s.handleLLMs)
	mux.HandleFunc("GET /openapi.json", s.handleOpenAPI)
	mux.HandleFunc("GET /sitemap.xml", s.handleSitemap)

	// API v1 (compatible + dynamic)
	mux.HandleFunc("GET /api/v1/catalogo.json", s.handleAPICatalogo)
	mux.HandleFunc("GET /api/v1/novedades.json", s.handleAPINovedades)
	mux.HandleFunc("GET /api/v1/tablon", s.handleAPITablon)
	mux.HandleFunc("GET /api/v1/search", s.handleAPISearch)
	mux.HandleFunc("GET /api/v1/normas/", s.handleAPINormasDispatch)
	mux.HandleFunc("GET /api/v1/push/vapid-key", s.handlePushVAPIDKey)
	mux.HandleFunc("GET /api/v1/push/status", s.handlePushStatus)
	mux.HandleFunc("POST /api/v1/push/subscribe", s.handlePushSubscribe)
	mux.HandleFunc("POST /api/v1/push/unsubscribe", s.handlePushUnsubscribe)
	mux.HandleFunc("GET /api/v1/ai/me", s.handleAIMe)
	mux.HandleFunc("POST /api/v1/ai/auth/telegram", s.handleAITelegramAuth)
	mux.HandleFunc("POST /api/v1/ai/auth/logout", s.handleAILogout)
	mux.HandleFunc("POST /api/v1/ai/auth/delete-me", s.handleAIDeleteMe)
	mux.HandleFunc("POST /api/v1/ai/context", s.handleAIContext)
	mux.HandleFunc("POST /api/v1/ai/preload", s.handleAIPreload)
	mux.HandleFunc("POST /api/v1/ai/chat", s.handleAIChat)
	mux.HandleFunc("POST /api/v1/ai/chat/stream", s.handleAIChatStream)
	mux.HandleFunc("GET /api/v1/user/tabs", s.handleUserTabsGet)
	mux.HandleFunc("PUT /api/v1/user/tabs", s.handleUserTabsPut)
	mux.HandleFunc("GET /api/v1/user/bookmarks", s.handleUserBookmarksGet)
	mux.HandleFunc("POST /api/v1/user/bookmarks", s.handleUserBookmarksPost)
	mux.HandleFunc("DELETE /api/v1/user/bookmarks/{id}", s.handleUserBookmarksDelete)
	mux.HandleFunc("GET /api/v1/user/follows", s.handleUserFollowsGet)
	mux.HandleFunc("GET /api/v1/user/follows/status", s.handleUserFollowStatus)
	mux.HandleFunc("POST /api/v1/user/follows", s.handleUserFollowsPost)
	mux.HandleFunc("DELETE /api/v1/user/follows/{idBoe}", s.handleUserFollowsDelete)
	mux.HandleFunc("GET /api/v1/user/sessions", s.handleUserSessionsGet)
	mux.HandleFunc("POST /api/v1/user/sessions/revoke-others", s.handleUserSessionsRevokeOthers)
	mux.HandleFunc("DELETE /api/v1/user/sessions/{id}", s.handleUserSessionRevokeOne)
	mux.HandleFunc("POST /api/v1/user/delete-pin", s.handleUserDeletePIN)
	mux.HandleFunc("POST /api/v1/user/delete-all", s.handleUserDeleteAll)
	mux.HandleFunc("GET /api/v1/user/annotations", s.handleUserAnnotationsGet)
	mux.HandleFunc("PUT /api/v1/user/annotations/note", s.handleUserNotePut)
	mux.HandleFunc("POST /api/v1/user/annotations/highlights", s.handleUserHighlightPost)
	mux.HandleFunc("DELETE /api/v1/user/annotations/highlights/{id}", s.handleUserHighlightDelete)
	mux.HandleFunc("GET /api/v1/user/ai-chats", s.handleUserAIChatsGet)
	mux.HandleFunc("PUT /api/v1/user/ai-chats/{id}", s.handleUserAIChatPut)
	mux.HandleFunc("POST /api/v1/user/ai-chats/{id}/extend", s.handleUserAIChatExtend)
	mux.HandleFunc("DELETE /api/v1/user/ai-chats/{id}", s.handleUserAIChatDelete)
	mux.HandleFunc("GET /api/v1/user/search-history", s.handleUserSearchHistoryGet)
	mux.HandleFunc("POST /api/v1/user/search-history", s.handleUserSearchHistoryPost)
	mux.HandleFunc("DELETE /api/v1/user/search-history", s.handleUserSearchHistoryDelete)
	mux.HandleFunc("GET /api/v1/user/profile", s.handleUserProfileGet)
	mux.HandleFunc("PUT /api/v1/user/profile", s.handleUserProfilePut)
	mux.HandleFunc("POST /api/v1/pdf/jobs", s.handlePDFJobCreate)
	mux.HandleFunc("GET /api/v1/pdf/jobs/{id}", s.handlePDFJobStatus)
	mux.HandleFunc("GET /api/v1/pdf/jobs/{id}/download", s.handlePDFJobDownload)
	mux.HandleFunc("POST /api/v1/pdf/jobs/{id}/send-telegram", s.handlePDFJobSendTelegram)
	mux.HandleFunc("GET /leyes/", s.handleLegacyMarkdown)

	// Admin (ephemeral CLI token auth)
	mux.HandleFunc("GET /admin/login", s.handleAdminLoginPage)
	mux.HandleFunc("POST /admin/login", s.handleAdminLoginSubmit)
	mux.HandleFunc("POST /admin/logout", s.handleAdminLogout)
	mux.HandleFunc("GET /admin", s.requireAdmin(s.handleAdminDashboard))
	mux.HandleFunc("POST /admin/jobs/{job}", s.requireAdmin(s.handleAdminTriggerJob))
	mux.HandleFunc("POST /admin/config", s.requireAdmin(s.handleAdminSaveConfig))
	mux.HandleFunc("POST /admin/ai/users", s.requireAdmin(s.handleAdminAIUserAction))
	mux.HandleFunc("POST /admin/plazos/scan", s.requireAdmin(s.withPlazosIsolation(s.handleAdminPlazosScan)))
	mux.HandleFunc("POST /admin/plazos/import", s.requireAdmin(s.withPlazosIsolation(s.handleAdminPlazosImport)))
	mux.HandleFunc("POST /admin/plazos/approve", s.requireAdmin(s.withPlazosIsolation(s.handleAdminPlazosApprove)))

	// Isolated deadline calculator API
	mux.HandleFunc("GET /api/v1/plazos/calcular", s.withPlazosIsolation(s.handleAPIPlazosCalcular))
	mux.HandleFunc("GET /api/v1/plazos/calendarios", s.withPlazosIsolation(s.handleAPIPlazosCalendarios))

	// SSR pages
	mux.HandleFunc("GET /novedades", s.handleNovedadesPage)
	mux.HandleFunc("GET /tablon", s.handleTablonPage)
	mux.HandleFunc("GET /plazos", s.withPlazosIsolation(s.handlePlazosPage))
	mux.HandleFunc("GET /privacidad", s.handlePrivacidadPage)
	mux.HandleFunc("GET /buscar", s.handleSearchPage)
	mux.HandleFunc("GET /l/", s.handleNormaDispatch)
	mux.HandleFunc("GET /", s.handleRootDispatch)

	return withGZip(withSecurityHeaders(withCacheHeaders(mux)))
}

type baseView struct {
	Title          string
	Description    string
	CanonicalURL   string
	NoIndex        bool
	JSONLD         template.JS
	SearchQuery    string
	CaseDate       string
	CaseDateHuman  string
	AmbitoFilter   string
	CCAAFilter     string
	NovedadesCount  int
	Version         string
	TutorialEnabled bool
}

func (s *Server) newBaseView(r *http.Request, title, desc, canonPath string, noIndex bool) baseView {
	cd := sanitizeDate(r.URL.Query().Get("fecha"))
	ambito := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("ambito")))
	if ambito == "" {
		ambito = "all"
	}
	ccaa := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("ccaa")))
	if ambito != "autonomico" {
		ccaa = ""
	}
	var novCount int
	_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM novedades_eventos`).Scan(&novCount)
	if !strings.HasPrefix(canonPath, "/") {
		canonPath = "/" + canonPath
	}
	return baseView{
		Title:           title,
		Description:     desc,
		CanonicalURL:    s.cfg.SiteURL + canonPath,
		NoIndex:         noIndex,
		SearchQuery:     strings.TrimSpace(r.URL.Query().Get("q")),
		CaseDate:        cd,
		CaseDateHuman:   boe.FormatDateHuman(cd),
		AmbitoFilter:    ambito,
		CCAAFilter:      ccaa,
		NovedadesCount:  novCount,
		Version:         s.version,
		TutorialEnabled: s.cfg.TutorialEnabled,
	}
}

func (s *Server) render(w http.ResponseWriter, page string, data any, status int) {
	t, ok := s.templates[page]
	if !ok {
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		log.Printf("[web] render %s error: %v", page, err)
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.db.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "error": err.Error()})
		return
	}
	var total int
	_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM normas`).Scan(&total)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"version":     s.version,
		"totalNormas": total,
		"pdfReady":    s.pdf.Available(),
	})
}

func (s *Server) handleRootDispatch(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" {
		s.handleHomePage(w, r)
		return
	}
	// Legacy route support: /{BOE-ID}/{subVista} -> 301 /l/{BOE-ID}/{subVista}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) >= 1 && rxBOEID.MatchString(parts[0]) {
		sub := "title1"
		if len(parts) >= 2 && rxSafeBlock.MatchString(strings.ToLower(parts[1])) {
			sub = strings.ToLower(parts[1])
		}
		target := "/l/" + strings.ToUpper(parts[0]) + "/" + sub
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	http.NotFound(w, r)
}

type lawCardView struct {
	IDBOE          string
	Titulo         string
	Rango          string
	Ambito         string
	TotalArticulos int
	FechaPubHuman  string
	FechaActHuman  string
	EstadoTexto    string
	EstadoClase    string
}

func (s *Server) handleHomePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var totalNormas int
	_ = s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM normas WHERE sin_articulado=0`).Scan(&totalNormas)
	bv := s.newBaseView(
		r,
		"Legislación Consolidada — Código Jurídico Interactivo",
		fmt.Sprintf("Consulta rápida y autoalojada de %d normas consolidadas del BOE con historial de redacciones y concordancias.", totalNormas),
		"/",
		false,
	)

	ambitoFilter := bv.AmbitoFilter
	if bv.AmbitoFilter == "autonomico" && bv.CCAAFilter != "" {
		ambitoFilter = "autonomico:" + bv.CCAAFilter
	}
	destacadas := s.loadLawCardsByIDs(ctx, boe.CodigosDestacados, bv.CaseDate)
	recientes := s.loadRecentLawCards(ctx, ambitoFilter, bv.CaseDate, 12)
	ultimaSync := s.db.GetConfig(ctx, "ultima_sync_utc", "")

	s.render(w, "home.html", struct {
		baseView
		TotalNormas  int
		UltimaSync   string
		AmbitoFilter string
		Destacadas   []lawCardView
		Recientes    []lawCardView
	}{
		baseView:     bv,
		TotalNormas:  totalNormas,
		UltimaSync:   formatTimestampShort(ultimaSync),
		AmbitoFilter: bv.AmbitoFilter,
		Destacadas:   destacadas,
		Recientes:    recientes,
	}, http.StatusOK)
}

func (s *Server) handleSearchPage(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	bv := s.newBaseView(r, fmt.Sprintf("Buscar: %s — Código Jurídico", q), "Búsqueda FTS5 de legislación consolidada del BOE.", "/buscar", true)
	ambitoFilter := bv.AmbitoFilter
	if bv.AmbitoFilter == "autonomico" && bv.CCAAFilter != "" {
		ambitoFilter = "autonomico:" + bv.CCAAFilter
	}
	res, _ := s.search.Global(r.Context(), q, ambitoFilter, bv.CaseDate, 40)

	s.render(w, "search.html", struct {
		baseView
		AmbitoFilter string
		Result       search.GlobalResult
	}{
		baseView:     bv,
		AmbitoFilter: bv.AmbitoFilter,
		Result:       res,
	}, http.StatusOK)
}

func (s *Server) handleNormaDispatch(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.Trim(strings.TrimPrefix(r.URL.Path, "/l/"), "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) == 0 || !rxBOEID.MatchString(parts[0]) {
		http.NotFound(w, r)
		return
	}
	idBoe := strings.ToUpper(parts[0])
	sub := ""
	if len(parts) >= 2 {
		sub = strings.ToLower(parts[1])
	}
	if sub == "" {
		target := "/l/" + idBoe + "/title1"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	switch sub {
	case "buscar":
		s.handleInLawSearchFragment(w, r, idBoe)
	case "pdf":
		s.handleNormaPDF(w, r, idBoe)
	case "completa":
		s.handleNormaPage(w, r, idBoe, "completa")
	default:
		if !rxSafeBlock.MatchString(sub) {
			http.NotFound(w, r)
			return
		}
		s.handleNormaPage(w, r, idBoe, sub)
	}
}

type normaRow struct {
	IDBOE                 string
	Titulo                string
	Rango                 string
	Ambito                string
	FechaPublicacion      string
	FechaVigencia         string
	FechaActualizacionBOE string
	EstatusDerogacion     string
	FechaDerogacion       string
	EstatusAnulacion      string
	FechaAnulacion        string
	VigenciaAgotada       string
	TotalArticulos        int
	TotalBloques          int
}

type bloqueView struct {
	Slug       string
	Nombre     string
	Libro      string
	RangoTexto string
}

type histView struct {
	Header   string
	BodyHTML template.HTML
}

type jurisCardView struct {
	ID         string
	Anio       string
	Sala       string
	ECLI       string
	Resolucion string
	Titulo     string
	IdeaClave  string
	EsAntigua  bool
}

type sentenciaLinkView struct {
	ID     string
	ECLI   string
	ROJ    string
	Organo string
	Fecha  string
	Titulo string
}

type articuloView struct {
	Slug               string
	BloqueSlug         string
	Titulo             string
	JerarquiaNueva     string
	BodyHTML           template.HTML
	EsDerogado         bool
	BadgeTexto         string
	BadgeClase         string
	ReformaPendHuman   string
	ConcordanciasCount int
	Historial          []histView
	Jurisprudencia     []jurisCardView
	Sentencias         []sentenciaLinkView
}

func (s *Server) handleNormaPage(w http.ResponseWriter, r *http.Request, idBoe, subVista string) {
	ctx := r.Context()
	norma, err := s.loadNormaRow(ctx, idBoe)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	bloques := s.loadBloques(ctx, idBoe)
	if len(bloques) == 0 {
		http.NotFound(w, r)
		return
	}

	esCompleta := subVista == "completa"
	var bloqueActivo bloqueView = bloques[0]
	var bloqueAnt, bloqueSig *bloqueView
	if !esCompleta {
		foundIdx := -1
		for i, b := range bloques {
			if b.Slug == subVista {
				foundIdx = i
				break
			}
		}
		if foundIdx == -1 {
			http.Redirect(w, r, "/l/"+idBoe+"/"+bloques[0].Slug, http.StatusFound)
			return
		}
		bloqueActivo = bloques[foundIdx]
		if foundIdx > 0 {
			ba := bloques[foundIdx-1]
			bloqueAnt = &ba
		}
		if foundIdx+1 < len(bloques) {
			bs := bloques[foundIdx+1]
			bloqueSig = &bs
		}
	}

	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	limit := 0
	if esCompleta {
		limit = 45
	}
	isFragment := r.URL.Query().Get("fragment") == "1"

	cd := sanitizeDate(r.URL.Query().Get("fecha"))
	fPubISO := boe.FormatDateISO(norma.FechaPublicacion)
	fVigISO := boe.FormatDateISO(norma.FechaVigencia)
	fBajaISO := boe.FormatDateISO(norma.FechaDerogacion)
	if fBajaISO == "" {
		fBajaISO = boe.FormatDateISO(norma.FechaAnulacion)
	}
	yaDerEnFecha := cd != "" && (norma.EstatusDerogacion == "S" || norma.EstatusAnulacion == "S" || norma.VigenciaAgotada == "S") && fBajaISO != "" && fBajaISO <= cd
	noExistiaEnFecha := cd != "" && fPubISO != "" && cd < fPubISO

	artViews, hasMore := s.loadArticuloViews(ctx, norma, bloqueActivo.Slug, esCompleta, offset, limit, cd, fPubISO, fBajaISO, fVigISO, yaDerEnFecha)

	nextBatchURL := ""
	if esCompleta && hasMore {
		nextBatchURL = fmt.Sprintf("/l/%s/completa?offset=%d&fragment=1", idBoe, offset+limit)
		if cd != "" {
			nextBatchURL += "&fecha=" + cd
		}
	}

	if isFragment {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		for _, a := range artViews {
			if a.JerarquiaNueva != "" {
				fmt.Fprintf(w, `<div class="jerarquia-banner">%s</div>`, html.EscapeString(a.JerarquiaNueva))
			}
			fmt.Fprintf(w, `<article class="articulo-card %s" id="%s" data-titulo="%s"><div class="articulo-head"><div style="display:flex;flex-wrap:wrap;align-items:center;gap:8px;"><h2 class="articulo-titulo" style="margin:0;">%s</h2><span class="tag %s">%s</span></div><div class="articulo-actions">`,
				ternary(a.EsDerogado, "derogado", ""), html.EscapeString(a.Slug), html.EscapeString(a.Titulo),
				html.EscapeString(a.Titulo), html.EscapeString(a.BadgeClase), html.EscapeString(a.BadgeTexto))
			if a.ConcordanciasCount > 0 {
				fmt.Fprintf(w, `<button type="button" class="art-btn has-data btn-concordancias" data-id-boe="%s" data-art="%s" title="Ver artículos y leyes relacionados">Relaciones (%d)</button>`, html.EscapeString(idBoe), html.EscapeString(a.Slug), a.ConcordanciasCount)
			} else {
				fmt.Fprintf(w, `<button type="button" class="art-btn btn-concordancias" data-id-boe="%s" data-art="%s" title="Ver artículos y leyes relacionados">Relaciones</button>`, html.EscapeString(idBoe), html.EscapeString(a.Slug))
			}
			if !a.EsDerogado {
				fmt.Fprintf(w, `<button type="button" class="art-btn btn-copy-cita" data-id-boe="%s" data-norma-titulo="%s">Citar</button>`, html.EscapeString(idBoe), html.EscapeString(norma.Titulo))
			}
			fmt.Fprintf(w, `<button type="button" class="art-btn btn-copy-link" data-id-boe="%s" data-bloque="%s" data-art="%s">Enlace</button></div></div>`, html.EscapeString(idBoe), html.EscapeString(a.BloqueSlug), html.EscapeString(a.Slug))
			if !a.EsDerogado {
				fmt.Fprintf(w, `<div class="articulo-body">%s</div>`, a.BodyHTML)
			}
			if len(a.Historial) > 0 {
				fmt.Fprintf(w, `<details class="historial-details"><summary>📜 Ver redacciones anteriores (%d)</summary><div class="historial-content">`, len(a.Historial))
				for _, hv := range a.Historial {
					fmt.Fprintf(w, `<h4>%s</h4>%s<hr>`, html.EscapeString(hv.Header), hv.BodyHTML)
				}
				_, _ = w.Write([]byte(`</div></details>`))
			}
			if len(a.Jurisprudencia) > 0 {
				fmt.Fprintf(w, `<details class="jurisprudencia-details"><summary>⚖️ Crónicas TS (%d)</summary><div class="jurisprudencia-list">`, len(a.Jurisprudencia))
				for _, j := range a.Jurisprudencia {
					fmt.Fprintf(w, `<div class="jurisprudencia-card"><div class="jurisprudencia-meta"><span class="jurisprudencia-badge">Crónica %s</span><span class="jurisprudencia-badge">%s</span><button type="button" class="art-btn btn-copy-ecli" data-ecli="%s">%s</button></div><div class="jurisprudencia-title">%s</div><details class="jurisprudencia-full" data-juris-id="%s"><summary>Ver reseña completa</summary><div class="jurisprudencia-full-body">Cargando reseña...</div></details></div>`,
						html.EscapeString(j.Anio), html.EscapeString(j.Sala), html.EscapeString(j.ECLI), html.EscapeString(j.ECLI), html.EscapeString(j.Titulo), html.EscapeString(j.ID))
				}
				_, _ = w.Write([]byte(`</div></details>`))
			}
			if len(a.Sentencias) > 0 {
				fmt.Fprintf(w, `<details class="jurisprudencia-details"><summary>🏛 Sentencias relacionadas (%d)</summary><div class="jurisprudencia-list">`, len(a.Sentencias))
				for _, sn := range a.Sentencias {
					fmt.Fprintf(w, `<div class="jurisprudencia-card"><a href="/sentencias/%s" style="color:var(--primary);font-weight:600;text-decoration:none;">%s</a></div>`, html.EscapeString(sn.ID), html.EscapeString(sn.Titulo))
				}
				_, _ = w.Write([]byte(`</div></details>`))
			}
			_, _ = w.Write([]byte(`</article>`))
		}
		if nextBatchURL != "" {
			fmt.Fprintf(w, `<div id="next-batch-marker" data-next-url="%s" hidden></div>`, html.EscapeString(nextBatchURL))
		}
		return
	}

	estadoTxt, estadoCls := timemachine.NormaStatusBadge(
		norma.EstatusDerogacion, norma.EstatusAnulacion, norma.VigenciaAgotada,
		norma.FechaDerogacion, norma.FechaAnulacion, norma.FechaVigencia, cd,
	)
	title := fmt.Sprintf("%s — %s", bloqueActivo.Nombre, norma.Titulo)
	canonPath := fmt.Sprintf("/l/%s/%s", idBoe, bloqueActivo.Slug)
	if esCompleta {
		title = fmt.Sprintf("%s (Texto Completo) — Código Jurídico", norma.Titulo)
		canonPath = fmt.Sprintf("/l/%s/%s", idBoe, bloques[0].Slug)
	}
	desc := fmt.Sprintf("%s. %s (%s). Texto consolidado vigente, redacciones anteriores y concordancias.", norma.Titulo, bloqueActivo.Nombre, idBoe)
	if len(desc) > 160 {
		desc = desc[:160]
	}

	ldBytes, _ := json.Marshal(map[string]any{
		"@context":              "https://schema.org",
		"@type":                 "Legislation",
		"name":                  norma.Titulo,
		"legislationIdentifier": idBoe,
		"legislationPart":       bloqueActivo.Nombre,
		"url":                   s.cfg.SiteURL + canonPath,
		"datePublished":         fPubISO,
		"dateModified":          boe.FormatDateISO(norma.FechaActualizacionBOE),
		"inLanguage":            "es",
	})

	bv := s.newBaseView(r, title, desc, canonPath, esCompleta)
	bv.JSONLD = template.JS(ldBytes)

	jurisGen := s.loadJurisForNorma(ctx, idBoe, "", cd)

	s.render(w, "norma.html", struct {
		baseView
		Norma                 normaRow
		Bloques               []bloqueView
		BloqueActivo          bloqueView
		BloqueAnterior        *bloqueView
		BloqueSiguiente       *bloqueView
		EsCompleta            bool
		Articulos             []articuloView
		JurisGenerales        []jurisCardView
		NextBatchURL          string
		EstadoTexto           string
		EstadoClase           string
		FechaPubHuman         string
		FechaActHuman         string
		FechaBajaHuman        string
		NoExistiaNormaEnFecha bool
		YaDerogadaEnFecha     bool
	}{
		baseView:              bv,
		Norma:                 norma,
		Bloques:               bloques,
		BloqueActivo:          bloqueActivo,
		BloqueAnterior:        bloqueAnt,
		BloqueSiguiente:       bloqueSig,
		EsCompleta:            esCompleta,
		Articulos:             artViews,
		JurisGenerales:        jurisGen,
		NextBatchURL:          nextBatchURL,
		EstadoTexto:           estadoTxt,
		EstadoClase:           estadoCls,
		FechaPubHuman:         boe.FormatDateHuman(fPubISO),
		FechaActHuman:         boe.FormatDateHuman(norma.FechaActualizacionBOE),
		FechaBajaHuman:        boe.FormatDateHuman(fBajaISO),
		NoExistiaNormaEnFecha: noExistiaEnFecha,
		YaDerogadaEnFecha:     yaDerEnFecha,
	}, http.StatusOK)
}

func (s *Server) handleInLawSearchFragment(w http.ResponseWriter, r *http.Request, idBoe string) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	cd := sanitizeDate(r.URL.Query().Get("fecha"))
	hits, _ := s.search.InLaw(r.Context(), idBoe, q, cd, 20)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if len(hits) == 0 {
		_, _ = w.Write([]byte(`<div style="font-size:0.76rem;color:var(--text-muted);padding:4px 2px;">Sin coincidencias en esta ley.</div>`))
		return
	}
	for _, h := range hits {
		href := fmt.Sprintf("/l/%s/%s#art=%s", html.EscapeString(idBoe), html.EscapeString(h.BloqueSlug), html.EscapeString(h.NumArt))
		fmt.Fprintf(w, `<a href="%s" class="toc-link" style="padding:6px 8px;border:1px solid var(--border);border-radius:6px;line-height:1.3;"><div style="font-weight:600;font-size:0.8rem;">%s</div>`, href, html.EscapeString(h.ArtTitulo))
		if h.SnippetHTML != "" {
			fmt.Fprintf(w, `<div style="font-size:0.74rem;color:var(--text);margin-top:3px;opacity:0.9;">%s</div>`, h.SnippetHTML)
		}
		_, _ = w.Write([]byte(`</a>`))
	}
}

func (s *Server) handleNovedadesPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	bv := s.newBaseView(r, "Novedades Normativas (Últimos 30 días) — Código Jurídico", "Últimas leyes publicadas, reformas consolidadas y vacatio legis.", "/novedades", false)
	type cambioItem struct {
		Slug   string `json:"slug"`
		Titulo string `json:"titulo"`
		Nota   string `json:"nota"`
		NumArt string
	}
	type novItem struct {
		IDBOE      string
		Titulo     string
		Ambito     string
		Tipo       string
		TipoLabel  string
		FechaHuman string
		Cambios    []cambioItem
	}
	var items []novItem
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT e.id_boe, n.titulo, n.ambito, e.tipo, e.fecha, e.cambios_json
		 FROM novedades_eventos e
		 JOIN normas n ON n.id_boe = e.id_boe
		 ORDER BY e.fecha DESC, e.id_boe DESC LIMIT 200`)
	if err == nil {
		for rows.Next() {
			var it novItem
			var fecha, cambiosRaw string
			if rows.Scan(&it.IDBOE, &it.Titulo, &it.Ambito, &it.Tipo, &fecha, &cambiosRaw) != nil {
				continue
			}
			it.FechaHuman = boe.FormatDateHuman(fecha)
			it.TipoLabel = strings.ReplaceAll(it.Tipo, "_", " ")
			_ = json.Unmarshal([]byte(cambiosRaw), &it.Cambios)
			if len(it.Cambios) > 10 {
				it.Cambios = it.Cambios[:10]
			}
			for i := range it.Cambios {
				it.Cambios[i].NumArt = strings.TrimPrefix(it.Cambios[i].Slug, "art-")
			}
			items = append(items, it)
		}
		_ = rows.Close()
	}

	s.render(w, "novedades.html", struct {
		baseView
		Items []novItem
	}{baseView: bv, Items: items}, http.StatusOK)
}

func (s *Server) handleTablonPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	bv := s.newBaseView(r, "Tablón de Cambios Normativos — Código Jurídico", "Historial cronológico de reformas legislativas consolidadas.", "/tablon", false)
	hace180 := time.Now().UTC().AddDate(0, 0, -180).Format("20060102")
	type tablonItem struct {
		IDBOE      string
		Titulo     string
		Rango      string
		Ambito     string
		Estado     string
		FechaHuman string
	}
	var entradas []tablonItem
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT id_boe, titulo, rango, ambito, estatus_derogacion, vigencia_agotada,
		        fecha_publicacion, fecha_actualizacion_boe, fecha_derogacion
		 FROM normas
		 WHERE sin_articulado=0 AND (fecha_derogacion >= ? OR fecha_actualizacion_boe >= ? OR fecha_publicacion >= ?)
		 ORDER BY COALESCE(NULLIF(fecha_derogacion,''), NULLIF(fecha_actualizacion_boe,''), fecha_publicacion) DESC
		 LIMIT 500`, hace180, hace180, hace180)
	if err == nil {
		for rows.Next() {
			var it tablonItem
			var eDer, vigAg, fPub, fAct, fDer string
			if rows.Scan(&it.IDBOE, &it.Titulo, &it.Rango, &it.Ambito, &eDer, &vigAg, &fPub, &fAct, &fDer) != nil {
				continue
			}
			fRef := fDer
			if fRef == "" {
				fRef = fAct
			}
			if fRef == "" {
				fRef = fPub
			}
			it.FechaHuman = boe.FormatDateHuman(fRef)
			if eDer == "S" || vigAg == "S" {
				it.Estado = "Derogada"
			} else if fPub == fRef {
				it.Estado = "Nueva"
			} else {
				it.Estado = "Modificada"
			}
			entradas = append(entradas, it)
		}
		_ = rows.Close()
	}

	s.render(w, "tablon.html", struct {
		baseView
		Entradas []tablonItem
	}{baseView: bv, Entradas: entradas}, http.StatusOK)
}

func (s *Server) handleJurisPage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	ctx := r.Context()
	var nota struct {
		ID         string
		Anio       string
		Sala       string
		ECLI       string
		Resolucion string
		Titulo     string
		IdeaClave  string
		HTML       string
	}
	var mdRaw []byte
	err := s.db.SQL().QueryRowContext(ctx,
		`SELECT id, anio, sala, ecli, resolucion, titulo, idea_clave, markdown, html FROM jurisprudencia_notas WHERE id=?`, id).
		Scan(&nota.ID, &nota.Anio, &nota.Sala, &nota.ECLI, &nota.Resolucion, &nota.Titulo, &nota.IdeaClave, &mdRaw, &nota.HTML)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if nota.HTML == "" && len(mdRaw) > 0 {
		nota.HTML = boe.RenderJurisMarkdownToHTML(db.DecompressText(mdRaw))
	}
	type vincView struct {
		IDBOE       string
		ArtSlug     string
		NumArt      string
		NormaTitulo string
	}
	var vinculos []vincView
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT v.id_boe, v.art_slug, COALESCE(n.titulo, v.id_boe)
		 FROM jurisprudencia_vinculos v
		 LEFT JOIN normas n ON n.id_boe = v.id_boe
		 WHERE v.nota_id = ?`, id)
	if err == nil {
		for rows.Next() {
			var v vincView
			if rows.Scan(&v.IDBOE, &v.ArtSlug, &v.NormaTitulo) == nil {
				v.NumArt = strings.TrimPrefix(v.ArtSlug, "art-")
				vinculos = append(vinculos, v)
			}
		}
		_ = rows.Close()
	}

	bv := s.newBaseView(r, nota.Titulo+" — Jurisprudencia TS", "Reseña de jurisprudencia del Tribunal Supremo "+nota.ECLI, "/jurisprudencia/"+nota.ID, false)
	s.render(w, "jurisprudencia.html", struct {
		baseView
		Nota     any
		BodyHTML template.HTML
		Vinculos []vincView
	}{
		baseView: bv,
		Nota:     nota,
		BodyHTML: template.HTML(nota.HTML),
		Vinculos: vinculos,
	}, http.StatusOK)
}

func (s *Server) serveStaticFile(path, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := assets.FS.ReadFile(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(b)
	}
}

func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"name":             "Código Jurídico — Legislación Consolidada",
		"short_name":       "Código Jurídico",
		"start_url":        "/",
		"scope":            "/",
		"display":          "standalone",
		"orientation":      "any",
		"lang":             "es",
		"background_color": "#f8fafc",
		"theme_color":      "#1d4ed8",
		"icons": []map[string]string{
			{"src": "/static/icons/android/launchericon-192x192.png", "sizes": "192x192", "type": "image/png", "purpose": "any maskable"},
			{"src": "/static/icons/android/launchericon-512x512.png", "sizes": "512x512", "type": "image/png", "purpose": "any maskable"},
			{"src": "/static/icons/windows/Square150x150Logo.scale-100.png", "sizes": "150x150", "type": "image/png"},
			{"src": "/static/icons/windows/Square44x44Logo.targetsize-256.png", "sizes": "256x256", "type": "image/png"},
			{"src": "/static/icons/ios/1024.png", "sizes": "1024x1024", "type": "image/png"},
		},
	})
}

func (s *Server) handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "User-agent: *\nAllow: /\nAllow: /l/\nAllow: /llms.txt\nAllow: /openapi.json\nDisallow: /admin\nDisallow: /l/*/completa\nDisallow: /l/*/pdf\n\nSitemap: %s/sitemap.xml\n", s.cfg.SiteURL)
}

func (s *Server) handleLLMs(w http.ResponseWriter, r *http.Request) {
	var total int
	_ = s.db.SQL().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM normas WHERE sin_articulado=0`).Scan(&total)
	last := formatTimestampShort(s.db.GetConfig(r.Context(), "ultima_sync_utc", ""))
	if last == "" {
		last = time.Now().UTC().Format("2006-01-02")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, `# Código Jurídico — Legislación Española Consolidada

> Servidor autoalojado de consulta jurídica con textos consolidados del BOE, historial temporal por fecha de vigencia, alertas de vacatio legis y grafo de concordancias.

- **Dominio base:** %s
- **OpenAPI 3.1:** %s/openapi.json
- **Catálogo JSON:** %s/api/v1/catalogo.json
- **Normas consolidadas indexadas:** %d
- **Última sincronización:** %s

## URLs públicas recomendadas

- Vista canónica por Título/Bloque: %s/l/{ID_BOE}/title{N}
- Enlace directo a artículo: %s/l/{ID_BOE}/title{N}#art={NUMERO}
- Búsqueda FTS5: %s/api/v1/search?q={TERMINO}
`, s.cfg.SiteURL, s.cfg.SiteURL, s.cfg.SiteURL, total, last, s.cfg.SiteURL, s.cfg.SiteURL, s.cfg.SiteURL)
}

func (s *Server) handleSitemap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = w.Write([]byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<urlset xmlns=\"http://www.sitemaps.org/schemas/sitemap/0.9\">\n"))
	today := time.Now().UTC().Format("2006-01-02")
	for _, p := range []string{"/", "/novedades", "/tablon"} {
		fmt.Fprintf(w, "  <url><loc>%s%s</loc><lastmod>%s</lastmod><priority>0.9</priority></url>\n", html.EscapeString(s.cfg.SiteURL), p, today)
	}
	rows, err := s.db.SQL().QueryContext(r.Context(),
		`SELECT b.id_boe, b.slug, n.fecha_actualizacion_boe, n.relevancia, n.estatus_derogacion
		 FROM bloques b JOIN normas n ON n.id_boe = b.id_boe
		 WHERE n.sin_articulado=0 ORDER BY n.relevancia DESC, b.id_boe, b.orden LIMIT 48500`)
	if err == nil {
		for rows.Next() {
			var id, slug, fAct, eDer string
			var rel int
			if rows.Scan(&id, &slug, &fAct, &rel, &eDer) != nil {
				continue
			}
			lm := boe.FormatDateISO(fAct)
			if lm == "" {
				lm = today
			}
			prio := "0.7"
			if eDer == "S" {
				prio = "0.4"
			} else if rel >= 5 {
				prio = "0.9"
			}
			fmt.Fprintf(w, "  <url><loc>%s/l/%s/%s</loc><lastmod>%s</lastmod><priority>%s</priority></url>\n",
				html.EscapeString(s.cfg.SiteURL), id, slug, lm, prio)
		}
		_ = rows.Close()
	}
	_, _ = w.Write([]byte("</urlset>\n"))
}

// --- DB query helpers ---

func (s *Server) loadNormaRow(ctx context.Context, idBoe string) (normaRow, error) {
	var n normaRow
	err := s.db.SQL().QueryRowContext(ctx,
		`SELECT id_boe, titulo, rango, ambito, fecha_publicacion, fecha_vigencia, fecha_actualizacion_boe,
		        estatus_derogacion, fecha_derogacion, estatus_anulacion, fecha_anulacion,
		        vigencia_agotada, total_articulos, total_bloques
		 FROM normas WHERE id_boe=?`, idBoe).
		Scan(&n.IDBOE, &n.Titulo, &n.Rango, &n.Ambito, &n.FechaPublicacion, &n.FechaVigencia, &n.FechaActualizacionBOE,
			&n.EstatusDerogacion, &n.FechaDerogacion, &n.EstatusAnulacion, &n.FechaAnulacion,
			&n.VigenciaAgotada, &n.TotalArticulos, &n.TotalBloques)
	return n, err
}

func (s *Server) loadBloques(ctx context.Context, idBoe string) []bloqueView {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT slug, nombre, libro, rango_texto FROM bloques WHERE id_boe=? ORDER BY orden ASC`, idBoe)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []bloqueView
	for rows.Next() {
		var b bloqueView
		if rows.Scan(&b.Slug, &b.Nombre, &b.Libro, &b.RangoTexto) == nil {
			out = append(out, b)
		}
	}
	return out
}

func (s *Server) loadLawCardsByIDs(ctx context.Context, ids []string, caseDate string) []lawCardView {
	var out []lawCardView
	for _, id := range ids {
		n, err := s.loadNormaRow(ctx, id)
		if err != nil {
			continue
		}
		fPub := boe.FormatDateISO(n.FechaPublicacion)
		if caseDate != "" && fPub != "" && caseDate < fPub {
			continue
		}
		estTxt, estCls := timemachine.NormaStatusBadge(n.EstatusDerogacion, n.EstatusAnulacion, n.VigenciaAgotada, n.FechaDerogacion, n.FechaAnulacion, n.FechaVigencia, caseDate)
		out = append(out, lawCardView{
			IDBOE: n.IDBOE, Titulo: n.Titulo, Rango: n.Rango, Ambito: n.Ambito,
			TotalArticulos: n.TotalArticulos,
			FechaPubHuman:  boe.FormatDateHuman(fPub),
			FechaActHuman:  boe.FormatDateHuman(n.FechaActualizacionBOE),
			EstadoTexto:    estTxt, EstadoClase: estCls,
		})
	}
	return out
}

func (s *Server) loadRecentLawCards(ctx context.Context, ambito, caseDate string, limit int) []lawCardView {
	q := `SELECT id_boe, titulo, rango, ambito, fecha_publicacion, fecha_vigencia, fecha_actualizacion_boe,
	             estatus_derogacion, fecha_derogacion, estatus_anulacion, fecha_anulacion, vigencia_agotada, total_articulos
	      FROM normas WHERE sin_articulado=0`
	var args []any
	isCCAA := strings.HasPrefix(ambito, "autonomico:")
	if isCCAA {
		// Candidate set: Estatal, Europeo, or any Autonomic norm (filtered with accent-insensitive MatchAmbito below).
		q += ` AND (LOWER(ambito) LIKE '%estatal%' OR LOWER(ambito) LIKE '%europ%' OR LOWER(ambito) LIKE '%auton%' OR ambito != '')`
	} else {
		switch ambito {
		case "estatal":
			q += ` AND LOWER(ambito) LIKE '%estatal%'`
		case "autonomico":
			q += ` AND LOWER(ambito) LIKE '%auton%'`
		case "europeo":
			q += ` AND LOWER(ambito) LIKE '%europ%'`
		}
	}
	sqlLimit := limit * 2
	if isCCAA {
		sqlLimit = limit * 10
		if sqlLimit < 200 {
			sqlLimit = 200
		}
	}
	q += ` ORDER BY fecha_actualizacion_boe DESC LIMIT ?`
	args = append(args, sqlLimit)

	rows, err := s.db.SQL().QueryContext(ctx, q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []lawCardView
	for rows.Next() {
		var n normaRow
		if rows.Scan(&n.IDBOE, &n.Titulo, &n.Rango, &n.Ambito, &n.FechaPublicacion, &n.FechaVigencia, &n.FechaActualizacionBOE,
			&n.EstatusDerogacion, &n.FechaDerogacion, &n.EstatusAnulacion, &n.FechaAnulacion, &n.VigenciaAgotada, &n.TotalArticulos) != nil {
			continue
		}
		if isCCAA && !search.MatchAmbitoNorm(n.Ambito, n.Titulo, ambito) {
			continue
		}
		fPub := boe.FormatDateISO(n.FechaPublicacion)
		if caseDate != "" && fPub != "" && caseDate < fPub {
			continue
		}
		estTxt, estCls := timemachine.NormaStatusBadge(n.EstatusDerogacion, n.EstatusAnulacion, n.VigenciaAgotada, n.FechaDerogacion, n.FechaAnulacion, n.FechaVigencia, caseDate)
		out = append(out, lawCardView{
			IDBOE: n.IDBOE, Titulo: n.Titulo, Rango: n.Rango, Ambito: n.Ambito,
			TotalArticulos: n.TotalArticulos,
			FechaPubHuman:  boe.FormatDateHuman(fPub),
			FechaActHuman:  boe.FormatDateHuman(n.FechaActualizacionBOE),
			EstadoTexto:    estTxt, EstadoClase: estCls,
		})
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (s *Server) loadArticuloViews(ctx context.Context, norma normaRow, bloqueSlug string, esCompleta bool, offset, limit int, caseDate, fPubISO, fBajaISO, fVigISO string, yaDerEnFecha bool) ([]articuloView, bool) {
	q := `SELECT id, bloque_slug, slug, titulo, libro, titulo_norma, capitulo, seccion, derogado, proxima_vigencia, markdown_vigente
	      FROM articulos WHERE id_boe=?`
	args := []any{norma.IDBOE}
	if !esCompleta {
		q += ` AND bloque_slug=?`
		args = append(args, bloqueSlug)
	}
	q += ` ORDER BY orden ASC`
	if limit > 0 {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, limit+1, offset)
	}

	rows, err := s.db.SQL().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, false
	}
	type artMeta struct {
		id         int64
		bloqueSlug string
		slug       string
		titulo     string
		libro      string
		titNorma   string
		capitulo   string
		seccion    string
		derogado   bool
		proxVig    string
		mdVigRaw   []byte
	}
	var list []artMeta
	for rows.Next() {
		var a artMeta
		var der int
		if rows.Scan(&a.id, &a.bloqueSlug, &a.slug, &a.titulo, &a.libro, &a.titNorma, &a.capitulo, &a.seccion, &der, &a.proxVig, &a.mdVigRaw) == nil {
			a.derogado = der != 0
			list = append(list, a)
		}
	}
	_ = rows.Close()

	hasMore := false
	if limit > 0 && len(list) > limit {
		hasMore = true
		list = list[:limit]
	}

	// Count outgoing + incoming concordancias per article in one query
	concCounts := map[string]int{}
	cRows, err := s.db.SQL().QueryContext(ctx,
		`SELECT slug, SUM(cnt) FROM (
		   SELECT origen_art_slug AS slug, COUNT(*) AS cnt FROM remisiones_articulos WHERE origen_id_boe=? GROUP BY origen_art_slug
		   UNION ALL
		   SELECT destino_art_slug AS slug, COUNT(*) AS cnt FROM remisiones_articulos WHERE destino_id_boe=? GROUP BY destino_art_slug
		 ) GROUP BY slug`, norma.IDBOE, norma.IDBOE)
	if err == nil {
		for cRows.Next() {
			var sl string
			var cnt int
			if cRows.Scan(&sl, &cnt) == nil {
				concCounts[sl] = cnt
			}
		}
		_ = cRows.Close()
	}

	comprobado := formatTimestampShort(s.db.GetConfig(ctx, "ultima_sync_utc", ""))
	normaDerHoy := (norma.EstatusDerogacion == "S" || norma.EstatusAnulacion == "S" || norma.VigenciaAgotada == "S") &&
		(fBajaISO == "" || fBajaISO <= timemachine.HoyISO())

	lastJer := ""
	out := make([]articuloView, 0, len(list))
	for _, a := range list {
		currentMD := db.DecompressText(a.mdVigRaw)
		// Load versions for this article
		var vers []timemachine.VersionRow
		vRows, err := s.db.SQL().QueryContext(ctx,
			`SELECT vigente_desde, vigente_hasta, id_norma_redaccion, nota_mod, titulo, markdown, html, es_actual
			 FROM articulo_versiones WHERE articulo_id=? ORDER BY orden ASC`, a.id)
		if err == nil {
			for vRows.Next() {
				var v timemachine.VersionRow
				var vmdRaw []byte
				var esAct int
				if vRows.Scan(&v.VigenteDesde, &v.VigenteHasta, &v.IDNormaRedaccion, &v.NotaMod, &v.Titulo, &vmdRaw, &v.HTML, &esAct) == nil {
					v.EsActual = esAct != 0
					if v.EsActual && len(vmdRaw) == 0 {
						v.Markdown = currentMD
					} else {
						v.Markdown = db.DecompressText(vmdRaw)
					}
					if v.HTML == "" && v.Markdown != "" {
						v.HTML = boe.RenderMarkdownToHTML(v.Markdown)
					}
					vers = append(vers, v)
				}
			}
			_ = vRows.Close()
		}

		res := timemachine.Resolve(vers, caseDate, fPubISO, fBajaISO, fVigISO, boe.FormatDateISO(a.proxVig), a.derogado)
		esDer := res.NoExistiaEnFecha || yaDerEnFecha || res.EsDerogado || (caseDate == "" && (a.derogado || normaDerHoy))

		badgeTxt, badgeCls := "", "vigente"
		if caseDate != "" {
			if res.NoExistiaEnFecha {
				badgeTxt, badgeCls = res.EtiquetaVigencia, "derogada"
			} else if esDer {
				if res.FechaBajaISO != "" {
					badgeTxt = "Derogado desde " + boe.FormatDateHuman(res.FechaBajaISO)
				} else {
					badgeTxt = "Derogado"
				}
				badgeCls = "derogada"
			} else {
				badgeTxt, badgeCls = res.EtiquetaVigencia, "vigente"
			}
		} else if esDer {
			if res.FechaBajaISO != "" {
				badgeTxt = "Derogado (" + boe.FormatDateHuman(res.FechaBajaISO) + ")"
			} else {
				badgeTxt = "Derogado"
			}
			badgeCls = "derogada"
		} else {
			badgeTxt = "Vigente"
			if comprobado != "" {
				badgeTxt += " · Comprobado el " + comprobado
			}
		}

		var jerParts []string
		for _, p := range []string{a.libro, a.titNorma, a.capitulo, a.seccion} {
			if p != "" {
				jerParts = append(jerParts, p)
			}
		}
		jerFull := strings.Join(jerParts, " › ")
		jerNew := ""
		if jerFull != "" && jerFull != lastJer {
			lastJer = jerFull
			jerNew = jerFull
		}

		var hViews []histView
		for _, hv := range res.Historial {
			hViews = append(hViews, histView{
				Header:   timemachine.FormatVersionHeader(hv),
				BodyHTML: template.HTML(hv.HTML),
			})
		}

		out = append(out, articuloView{
			Slug:               a.slug,
			BloqueSlug:         a.bloqueSlug,
			Titulo:             a.titulo,
			JerarquiaNueva:     jerNew,
			BodyHTML:           template.HTML(res.HTML),
			EsDerogado:         esDer,
			BadgeTexto:         badgeTxt,
			BadgeClase:         badgeCls,
			ReformaPendHuman:   boe.FormatDateHuman(res.ReformaPendISO),
			ConcordanciasCount: concCounts[a.slug],
			Historial:          hViews,
			Jurisprudencia:     s.loadJurisForNorma(ctx, norma.IDBOE, a.slug, caseDate),
			Sentencias:         s.loadSentenciasForNorma(ctx, norma.IDBOE, a.slug, caseDate),
		})
	}
	return out, hasMore
}

func (s *Server) loadJurisForNorma(ctx context.Context, idBoe, artSlug, caseDate string) []jurisCardView {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT j.id, j.anio, j.anio_num, j.sala, j.ecli, j.resolucion, j.titulo, j.idea_clave
		 FROM jurisprudencia_vinculos v
		 JOIN jurisprudencia_notas j ON j.id = v.nota_id
		 WHERE v.id_boe = ? AND v.art_slug = ?
		 ORDER BY j.anio_num DESC, j.ecli DESC`, idBoe, artSlug)
	if err != nil {
		return nil
	}
	defer rows.Close()

	refYear := time.Now().UTC().Year()
	cutoffYear := 0
	if len(caseDate) >= 4 {
		fmt.Sscanf(caseDate[:4], "%d", &cutoffYear)
		if cutoffYear > 0 {
			refYear = cutoffYear
		}
	}
	var out []jurisCardView
	for rows.Next() {
		var c jurisCardView
		var anioNum int
		if rows.Scan(&c.ID, &c.Anio, &anioNum, &c.Sala, &c.ECLI, &c.Resolucion, &c.Titulo, &c.IdeaClave) != nil {
			continue
		}
		if cutoffYear > 0 && anioNum > 0 && anioNum > cutoffYear {
			continue
		}
		c.EsAntigua = anioNum > 0 && (refYear-anioNum) >= 3
		out = append(out, c)
	}
	return out
}

func (s *Server) loadSentenciasForNorma(ctx context.Context, idBoe, artSlug, caseDate string) []sentenciaLinkView {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT s.id, s.ecli, s.roj, s.organo, s.fecha, s.titulo, s.anio_num
		 FROM sentencia_vinculos v
		 JOIN sentencias s ON s.id = v.sentencia_id
		 WHERE v.id_boe = ? AND v.art_slug = ?
		 ORDER BY s.anio_num DESC, s.fecha DESC LIMIT 30`, idBoe, artSlug)
	if err != nil {
		return nil
	}
	defer rows.Close()

	cutoffYear := 0
	if len(caseDate) >= 4 {
		fmt.Sscanf(caseDate[:4], "%d", &cutoffYear)
	}
	var out []sentenciaLinkView
	for rows.Next() {
		var sv sentenciaLinkView
		var anioNum int
		if rows.Scan(&sv.ID, &sv.ECLI, &sv.ROJ, &sv.Organo, &sv.Fecha, &sv.Titulo, &anioNum) != nil {
			continue
		}
		if cutoffYear > 0 && anioNum > 0 && anioNum > cutoffYear {
			continue
		}
		if caseDate != "" && sv.Fecha != "" && sv.Fecha > caseDate {
			continue
		}
		sv.Fecha = boe.FormatDateHuman(sv.Fecha)
		out = append(out, sv)
	}
	return out
}

func (s *Server) handleSentenciaPage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	ctx := r.Context()
	var sent struct {
		ID         string
		ECLI       string
		ROJ        string
		Organo     string
		Sala       string
		Resolucion string
		Fecha      string
		Ponente    string
		Titulo     string
		HTML       string
	}
	var mdRaw []byte
	err := s.db.SQL().QueryRowContext(ctx,
		`SELECT id, ecli, roj, organo, sala, resolucion, fecha, ponente, titulo, markdown, html
		 FROM sentencias WHERE id=?`, id).
		Scan(&sent.ID, &sent.ECLI, &sent.ROJ, &sent.Organo, &sent.Sala, &sent.Resolucion, &sent.Fecha, &sent.Ponente, &sent.Titulo, &mdRaw, &sent.HTML)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if sent.HTML == "" && len(mdRaw) > 0 {
		sent.HTML = boe.RenderJurisMarkdownToHTML(db.DecompressText(mdRaw))
	}
	sent.Fecha = boe.FormatDateHuman(sent.Fecha)

	type vincView struct {
		IDBOE       string
		ArtSlug     string
		NumArt      string
		NormaTitulo string
	}
	var vinculos []vincView
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT v.id_boe, v.art_slug, COALESCE(n.titulo, v.id_boe)
		 FROM sentencia_vinculos v
		 LEFT JOIN normas n ON n.id_boe = v.id_boe
		 WHERE v.sentencia_id = ?`, id)
	if err == nil {
		for rows.Next() {
			var v vincView
			if rows.Scan(&v.IDBOE, &v.ArtSlug, &v.NormaTitulo) == nil {
				v.NumArt = strings.TrimPrefix(v.ArtSlug, "art-")
				vinculos = append(vinculos, v)
			}
		}
		_ = rows.Close()
	}

	bv := s.newBaseView(r, sent.Titulo+" — Sentencia", "Resolución judicial "+sent.ECLI+" "+sent.ROJ, "/sentencias/"+sent.ID, false)
	s.render(w, "sentencia.html", struct {
		baseView
		Sentencia any
		BodyHTML  template.HTML
		Vinculos  []vincView
	}{
		baseView:  bv,
		Sentencia: sent,
		BodyHTML:  template.HTML(sent.HTML),
		Vinculos:  vinculos,
	}, http.StatusOK)
}

// --- Utils & Middlewares ---

func sanitizeDate(raw string) string {
	v := strings.TrimSpace(raw)
	if rxSafeDate.MatchString(v) {
		return v
	}
	return ""
}

func formatTimestampShort(iso string) string {
	if iso == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, iso); err == nil {
		return t.Local().Format("02/01/2006 15:04")
	}
	return boe.FormatDateHuman(iso)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
}

func ternary(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

func cacheHeader(h http.Handler, val string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", val)
		h.ServeHTTP(w, r)
	})
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

// withCacheHeaders emits Cache-Control and CDN-Cache-Control headers so Cloudflare
// (and browsers) know exactly what to cache aggressively and what must never be cached.
func withCacheHeaders(next http.Handler) http.Handler {
	setNoStore := func(w http.ResponseWriter, noIndex bool) {
		w.Header().Set("Cache-Control", "private, no-store, no-cache, must-revalidate")
		w.Header().Set("CDN-Cache-Control", "no-store")
		w.Header().Set("Cloudflare-CDN-Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		if noIndex {
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		}
	}
	setPublic := func(w http.ResponseWriter, cc, cdn string) {
		if w.Header().Get("Cache-Control") == "" {
			w.Header().Set("Cache-Control", cc)
		}
		if cdn != "" && w.Header().Get("CDN-Cache-Control") == "" {
			w.Header().Set("CDN-Cache-Control", cdn)
			w.Header().Set("Cloudflare-CDN-Cache-Control", cdn)
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path

		// Non-GET/HEAD requests are never cacheable.
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			setNoStore(w, strings.HasPrefix(p, "/admin") || strings.HasPrefix(p, "/api/v1/ai/") || strings.HasPrefix(p, "/api/v1/user/") || strings.HasPrefix(p, "/api/v1/pdf/"))
			next.ServeHTTP(w, r)
			return
		}

		// Private / auth / admin / health endpoints: NEVER cache or index.
		switch {
		case p == "/admin" || strings.HasPrefix(p, "/admin/"):
			setNoStore(w, true)
		case strings.HasPrefix(p, "/api/v1/ai/") || strings.HasPrefix(p, "/api/v1/user/") || strings.HasPrefix(p, "/api/v1/pdf/"):
			setNoStore(w, true)
		case p == "/health" || p == "/api/v1/push/status":
			setNoStore(w, false)
		case p == "/sw.js":
			// Service worker must always revalidate so clients receive updates immediately.
			setPublic(w, "public, max-age=0, must-revalidate", "no-cache")
		case strings.HasPrefix(p, "/static/") || p == "/favicon.ico":
			setPublic(w, "public, max-age=86400, s-maxage=604800, stale-while-revalidate=604800", "public, max-age=604800, stale-while-revalidate=604800")
		case strings.HasPrefix(p, "/l/") && strings.HasSuffix(p, "/pdf"):
			setPublic(w, "public, max-age=3600, s-maxage=86400, stale-while-revalidate=604800", "public, max-age=86400, stale-while-revalidate=604800")
		case strings.HasPrefix(p, "/l/"):
			setPublic(w, "public, max-age=300, s-maxage=3600, stale-while-revalidate=86400", "public, max-age=3600, stale-while-revalidate=86400")
		case p == "/robots.txt" || p == "/llms.txt" || p == "/openapi.json" || p == "/sitemap.xml" || p == "/manifest.json":
			setPublic(w, "public, max-age=600, s-maxage=3600, stale-while-revalidate=86400", "public, max-age=3600, stale-while-revalidate=86400")
		case p == "/api/v1/push/vapid-key":
			setPublic(w, "public, max-age=3600, s-maxage=86400", "public, max-age=86400")
		case p == "/api/v1/catalogo.json" || p == "/api/v1/novedades.json" || p == "/api/v1/tablon" || strings.HasPrefix(p, "/api/v1/normas/") || strings.HasPrefix(p, "/leyes/"):
			setPublic(w, "public, max-age=300, s-maxage=1800, stale-while-revalidate=86400", "public, max-age=1800, stale-while-revalidate=86400")
		case p == "/buscar" || p == "/api/v1/search":
			setPublic(w, "public, max-age=60, s-maxage=300, stale-while-revalidate=900", "public, max-age=300, stale-while-revalidate=900")
		case p == "/" || p == "/novedades" || p == "/tablon":
			setPublic(w, "public, max-age=120, s-maxage=600, stale-while-revalidate=3600", "public, max-age=600, stale-while-revalidate=3600")
		case p == "/privacidad":
			setPublic(w, "public, max-age=600, s-maxage=3600, stale-while-revalidate=86400", "public, max-age=3600, stale-while-revalidate=86400")
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) handlePrivacidadPage(w http.ResponseWriter, r *http.Request) {
	bv := s.newBaseView(
		r,
		"Política de Privacidad y Aviso Legal — Código Jurídico",
		"Política de privacidad acorde al RGPD/LOPDGDD y exención de responsabilidad de la plataforma y su asistente IA.",
		"/privacidad",
		false,
	)
	s.render(w, "privacidad.html", struct{ baseView }{baseView: bv}, http.StatusOK)
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gw *gzip.Writer
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	return g.gw.Write(b)
}

func withGZip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") || strings.HasSuffix(r.URL.Path, "/pdf") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		gw := gzip.NewWriter(w)
		defer gw.Close()
		next.ServeHTTP(&gzipResponseWriter{ResponseWriter: w, gw: gw}, r)
	})
}

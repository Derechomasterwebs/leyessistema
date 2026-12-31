package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/ai"
	"github.com/Derechomasterwebs/leyessistema/internal/aliasia"
	"github.com/Derechomasterwebs/leyessistema/internal/auth"
	"github.com/Derechomasterwebs/leyessistema/internal/boe"
	"github.com/Derechomasterwebs/leyessistema/internal/config"
	"github.com/Derechomasterwebs/leyessistema/internal/cronicas"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
	"github.com/Derechomasterwebs/leyessistema/internal/pdf"
	"github.com/Derechomasterwebs/leyessistema/internal/plazos"
	"github.com/Derechomasterwebs/leyessistema/internal/push"
	"github.com/Derechomasterwebs/leyessistema/internal/remisiones"
	"github.com/Derechomasterwebs/leyessistema/internal/search"
	syncpkg "github.com/Derechomasterwebs/leyessistema/internal/sync"
	"github.com/Derechomasterwebs/leyessistema/internal/telegram"
	"github.com/Derechomasterwebs/leyessistema/internal/web"
)

var (
	Version = "2.1.3-dev"
	Commit  = "local"
)

func main() {
	if len(os.Args) < 2 {
		cmdServe(nil)
		return
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	switch cmd {
	case "serve":
		cmdServe(args)
	case "access":
		cmdAccess(args)
	case "sync":
		cmdSync(args)
	case "audit":
		cmdAudit(args)
	case "gc":
		cmdGC(args)
	case "remisiones":
		cmdRemisiones(args)
	case "alias-ia":
		cmdAliasIA(args)
	case "cronicas":
		cmdCronicas(args)
	case "backup":
		cmdBackup(args)
	case "version", "--version", "-v":
		fmt.Printf("leyesserver %s (%s)\n", Version, Commit)
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "Subcomando desconocido: %s\n\n", cmd)
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Println(`Uso: leyesserver <comando> [opciones]

Comandos disponibles:
  serve                    Arranca el servidor web SSR + API + scheduler interno
  access [--ttl 72h]       Genera un token temporal de acceso a /admin
  access list              Lista los tokens de /admin activos
  access revoke <id|all>   Revoca un token por ID o todos los activos
  sync [--full] [--limit]  Ejecuta radar + sincronización concurrente contra el BOE
  audit [--limit N]        Audita metadatos faltantes (vigencia/derogación/anulación)
  gc                       Ejecuta el Garbage Collector (>5 años derogadas)
  remisiones [--limit N]   Actualiza grafo bidireccional de concordancias
  alias-ia [--force]       Enriquece siglas jurídicas vía Groq (control 24h)
  backup <destino.db>      Crea una copia consistente en caliente de SQLite
  version                  Muestra la versión del binario`)
}

func openEnv(envFile string) (config.Config, *db.DB) {
	cfg := config.Load(envFile)
	if err := cfg.EnsureDirs(); err != nil {
		log.Fatalf("error creando directorios de datos: %v", err)
	}
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("error abriendo SQLite (%s): %v", cfg.DBPath, err)
	}
	cfg.ApplyOverrides(database.GetConfigPrefix(context.Background(), "cfg_"))
	return cfg, database
}

func cmdServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	listen := fs.String("listen", "", "Dirección de escucha (ej. :8080)")
	_ = fs.Parse(args)

	cfg, database := openEnv(*envFile)
	defer database.Close()
	if *listen != "" {
		cfg.ListenAddr = *listen
	}

	boeClient := boe.NewClient(cfg.BOERPS)
	authStore := auth.NewStore(database)
	searchSvc := search.NewService(database)
	syncEng := syncpkg.NewEngine(database, boeClient, cfg)
	remSvc := remisiones.NewService(database, boeClient)
	aliasSvc := aliasia.NewService(database, cfg)
	cronSvc := cronicas.NewService(database, cfg)
	pdfSvc := pdf.NewService(cfg.WeasyPrintBin, cfg.PDFCacheDir)
	pushSvc := push.NewService(database, cfg.SiteURL)
	aiSvc := ai.NewService(database, searchSvc, cfg)
	tgSvc := telegram.NewService(database, cfg)
	syncEng.SetOnLawUpdated(func(ctx context.Context, idBoe string) {
		_ = pushSvc.NotifyLaw(ctx, idBoe)
		_ = tgSvc.NotifyLawUpdated(ctx, idBoe)
	})

	srv, err := web.NewServer(cfg, Version, database, authStore, searchSvc, syncEng, remSvc, aliasSvc, cronSvc, pdfSvc, pushSvc, aiSvc, tgSvc)
	if err != nil {
		log.Fatalf("error iniciando servidor web: %v", err)
	}

	plazosSvc := plazos.NewService(database, boeClient)
	srv.SetPlazosService(plazosSvc)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	tgSvc.StartBot(ctx)

	if cfg.EnableScheduler && cfg.SyncInterval > 0 {
		go runScheduler(ctx, cfg, database, authStore, syncEng, remSvc, aliasSvc, pdfSvc, tgSvc, srv)
	}
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[plazos] panic recuperado en scanner horario: %v", rec)
			}
		}()
		// Brief startup delay so the HTTP server is up immediately.
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		if srv.AllowBackgroundSync() {
			if checked, found, err := plazosSvc.ScanStep(ctx, time.Now()); err != nil {
				log.Printf("[plazos] aviso en rastreo inicial: %v", err)
			} else if len(found) > 0 {
				log.Printf("[plazos] rastreo inicial OK (%d revisados): %v", checked, found)
			}
		}
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !srv.AllowBackgroundSync() {
					continue
				}
				if checked, found, err := plazosSvc.ScanStep(ctx, time.Now()); err != nil {
					log.Printf("[plazos] aviso en rastreo horario: %v", err)
				} else if len(found) > 0 {
					log.Printf("[plazos] rastreo horario OK (%d revisados): %v", checked, found)
				}
			}
		}
	}()

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("leyesserver %s escuchando en %s (SITE_URL=%s, DB=%s)", Version, cfg.ListenAddr, cfg.SiteURL, cfg.DBPath)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("error HTTP: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("Cerrando leyesserver ordenadamente...")
	srv.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
}

func runScheduler(ctx context.Context, cfg config.Config, database *db.DB, authStore *auth.Store, syncEng *syncpkg.Engine, remSvc *remisiones.Service, aliasSvc *aliasia.Service, pdfSvc *pdf.Service, tgSvc *telegram.Service, srv *web.Server) {
	ticker := time.NewTicker(cfg.SyncInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runSchedulerCycle(ctx, cfg, database, authStore, syncEng, remSvc, aliasSvc, pdfSvc, tgSvc, srv)
		}
	}
}

func runSchedulerCycle(ctx context.Context, cfg config.Config, database *db.DB, authStore *auth.Store, syncEng *syncpkg.Engine, remSvc *remisiones.Service, aliasSvc *aliasia.Service, pdfSvc *pdf.Service, tgSvc *telegram.Service, srv *web.Server) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[scheduler] panic recuperado en ciclo periódico: %v", r)
		}
	}()
	log.Println("[scheduler] Ejecutando ciclo periódico de sincronización...")
	_ = authStore.CleanupExpired(ctx)
	if tgSvc != nil {
		_ = tgSvc.CleanupExpiredSessions(ctx)
	}
	if rem, freed := pdfSvc.PruneCache(pdf.DefaultCacheMaxBytes, pdf.DefaultCacheMaxAge); rem > 0 {
		log.Printf("[scheduler] PDF cache pruned: %d files (%d KB)", rem, freed/1024)
	}
	if srv != nil && !srv.AllowBackgroundSync() {
		log.Println("[scheduler] Omitiendo sync pesada temporalmente (servidor bajo presión de recursos).")
		return
	}
	if res, err := syncEng.RunSync(ctx, cfg.SyncBatchLimit, false); err != nil {
		log.Printf("[scheduler] sync warning: %v", err)
	} else {
		log.Printf("[scheduler] sync OK: %s", res)
	}
	_, _, _ = syncEng.RunAudit(ctx, cfg.AuditBatchLimit)
	_, _ = syncEng.RunGC(ctx)
	_, _ = remSvc.Run(ctx, cfg.RemisionesLimit)
	_, _ = aliasSvc.Run(ctx, cfg.GroqDailyLimit, false)
	_ = database.Optimize(ctx)
}

func cmdAccess(args []string) {
	sub := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("access", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	ttlStr := fs.String("ttl", "72h", "Duración del token (ej. 72h, 24h, 12h)")
	label := fs.String("label", "cli", "Etiqueta descriptiva")
	_ = fs.Parse(args)

	cfg, database := openEnv(*envFile)
	defer database.Close()
	store := auth.NewStore(database)
	ctx := context.Background()

	switch sub {
	case "list":
		tokens, err := store.List(ctx, false)
		if err != nil {
			log.Fatalf("error listando tokens: %v", err)
		}
		if len(tokens) == 0 {
			fmt.Println("No hay tokens activos.")
			return
		}
		for _, t := range tokens {
			last := "nunca"
			if t.LastUsedAt != nil {
				last = t.LastUsedAt.Local().Format("02/01/2006 15:04")
			}
			fmt.Printf("#%-4d label=%-12s expira=%s  último_uso=%s\n",
				t.ID, t.Label, t.ExpiresAt.Local().Format("02/01/2006 15:04"), last)
		}
	case "revoke":
		rest := fs.Args()
		if len(rest) == 0 {
			log.Fatal("Uso: leyesserver access revoke <id|all>")
		}
		if rest[0] == "all" {
			n, err := store.RevokeAll(ctx)
			if err != nil {
				log.Fatalf("error revocando tokens: %v", err)
			}
			fmt.Printf("Revocados %d token(s) activos.\n", n)
			return
		}
		id, err := strconv.ParseInt(rest[0], 10, 64)
		if err != nil {
			log.Fatalf("ID inválido: %s", rest[0])
		}
		if err := store.Revoke(ctx, id); err != nil {
			log.Fatalf("error revocando #%d: %v", id, err)
		}
		fmt.Printf("Token #%d revocado correctamente.\n", id)
	default:
		ttl, err := time.ParseDuration(*ttlStr)
		if err != nil || ttl <= 0 {
			log.Fatalf("TTL inválido: %s", *ttlStr)
		}
		raw, info, err := store.Create(ctx, ttl, *label)
		if err != nil {
			log.Fatalf("error generando token: %v", err)
		}
		fmt.Println("Token temporal de administración generado:")
		fmt.Printf("  ID:     #%d\n", info.ID)
		fmt.Printf("  Token:  %s\n", raw)
		fmt.Printf("  Expira: %s (%s)\n", info.ExpiresAt.Local().Format("2006-01-02 15:04:05 MST"), ttl)
		fmt.Printf("  Panel:  %s/admin/login\n", cfg.SiteURL)
	}
}

func cmdSync(args []string) {
	fs := flag.NewFlagSet("sync", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	limit := fs.Int("limit", 0, "Límite de normas por pasada (0 = valor config)")
	full := fs.Bool("full", false, "Vaciar toda la cola de sincronización")
	_ = fs.Parse(args)

	cfg, database := openEnv(*envFile)
	defer database.Close()
	eng := syncpkg.NewEngine(database, boe.NewClient(cfg.BOERPS), cfg)
	res, err := eng.RunSync(context.Background(), *limit, *full)
	if err != nil {
		log.Fatalf("sync error: %v", err)
	}
	fmt.Println("Sync completada:", res)
}

func cmdAudit(args []string) {
	fs := flag.NewFlagSet("audit", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	limit := fs.Int("limit", 0, "Límite de normas a auditar")
	_ = fs.Parse(args)

	cfg, database := openEnv(*envFile)
	defer database.Close()
	eng := syncpkg.NewEngine(database, boe.NewClient(cfg.BOERPS), cfg)
	aud, enr, err := eng.RunAudit(context.Background(), *limit)
	if err != nil {
		log.Fatalf("audit error: %v", err)
	}
	fmt.Printf("Auditoría completada: %d auditadas (%d enriquecidas).\n", aud, enr)
}

func cmdGC(args []string) {
	fs := flag.NewFlagSet("gc", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	_ = fs.Parse(args)

	cfg, database := openEnv(*envFile)
	defer database.Close()
	eng := syncpkg.NewEngine(database, boe.NewClient(cfg.BOERPS), cfg)
	n, err := eng.RunGC(context.Background())
	if err != nil {
		log.Fatalf("gc error: %v", err)
	}
	fmt.Printf("Garbage Collector completado: %d norma(s) purgada(s).\n", n)
}

func cmdRemisiones(args []string) {
	fs := flag.NewFlagSet("remisiones", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	limit := fs.Int("limit", 0, "Límite de normas")
	_ = fs.Parse(args)

	cfg, database := openEnv(*envFile)
	defer database.Close()
	svc := remisiones.NewService(database, boe.NewClient(cfg.BOERPS))
	n, err := svc.Run(context.Background(), *limit)
	if err != nil {
		log.Fatalf("remisiones error: %v", err)
	}
	fmt.Printf("Remisiones actualizadas: %d norma(s).\n", n)
}

func cmdAliasIA(args []string) {
	fs := flag.NewFlagSet("alias-ia", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	limit := fs.Int("limit", 0, "Máximo de normas")
	force := fs.Bool("force", false, "Ignorar control de 24h")
	_ = fs.Parse(args)

	cfg, database := openEnv(*envFile)
	defer database.Close()
	svc := aliasia.NewService(database, cfg)
	res, err := svc.Run(context.Background(), *limit, *force)
	if err != nil {
		log.Fatalf("alias-ia error: %v", err)
	}
	if res.Skipped {
		fmt.Println("Alias IA omitido:", res.Reason)
		return
	}
	fmt.Printf("Alias IA: %d procesadas (%d con siglas, %d sin siglas, %d pendientes).\n",
		res.Procesadas, res.ConSiglas, res.SinSiglas, res.Pendientes)
}

func cmdCronicas(args []string) {
	fs := flag.NewFlagSet("cronicas", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	usarIA := fs.Bool("usar-ia", false, "Usar Groq en notas huérfanas")
	completarIA := fs.Bool("completar-ia", false, "Reintentar notas previas pendientes de IA")
	maxIA := fs.Int("max-ia", 40, "Máximo de llamadas IA por PDF")
	keep := fs.Bool("keep", false, "Conservar los PDFs originales tras procesarlos (por defecto se eliminan)")
	_ = fs.Parse(args)

	cfg, database := openEnv(*envFile)
	defer database.Close()
	svc := cronicas.NewService(database, cfg)

	if *completarIA {
		p, v, err := svc.CompletePendingIA(context.Background(), *maxIA)
		if err != nil {
			log.Fatalf("completar-ia error: %v", err)
		}
		fmt.Printf("Crónicas IA completadas: %d notas, %d vínculos nuevos.\n", p, v)
		if len(fs.Args()) == 0 {
			return
		}
	}
	if len(fs.Args()) == 0 {
		log.Fatal("Uso: leyesserver cronicas [--usar-ia] [--completar-ia] <archivo.pdf|directorio>")
	}

	target := fs.Args()[0]
	pdfs := collectPDFs(target)
	for _, p := range pdfs {
		res, err := svc.ProcessPDF(context.Background(), p, *usarIA, *maxIA)
		if err != nil {
			log.Printf("ERROR %s: %v", p, err)
			continue
		}
		if !*keep {
			_ = os.Remove(p)
		}
		fmt.Printf("OK %s: Crónica %s (%s) · %d notas · %d vínculos · %d llamadas IA\n",
			filepath.Base(p), res.Anio, res.Sala, res.NotasNuevas, res.Vinculos, res.LlamadasIA)
	}
}

func cmdSentencias(args []string) {
	fs := flag.NewFlagSet("sentencias", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	keep := fs.Bool("keep", false, "Conservar los PDFs originales tras procesarlos (por defecto se eliminan)")
	_ = fs.Parse(args)
	if len(fs.Args()) == 0 {
		log.Fatal("Uso: leyesserver sentencias <archivo.pdf|carpeta>")
	}
	cfg, database := openEnv(*envFile)
	defer database.Close()
	svc := cronicas.NewService(database, cfg)

	pdfs := collectPDFs(fs.Args()[0])
	ok, errs := 0, 0
	for _, p := range pdfs {
		res, err := svc.ProcessSentenciaPDF(context.Background(), p, !*keep)
		if err != nil {
			log.Printf("ERROR %s: %v", p, err)
			errs++
			continue
		}
		ok++
		fmt.Printf("OK %s -> /sentencias/%s (%d vínculos)\n", filepath.Base(p), res.ID, res.Vinculos)
	}
	fmt.Printf("Sentencias finalizadas: %d OK, %d errores.\n", ok, errs)
}

func collectPDFs(target string) []string {
	st, err := os.Stat(target)
	if err != nil {
		log.Fatalf("ruta inválida: %v", err)
	}
	if !st.IsDir() {
		return []string{target}
	}
	var out []string
	_ = filepath.WalkDir(target, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".pdf") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func cmdBackup(args []string) {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	envFile := fs.String("env", "", "Ruta opcional a archivo .env")
	_ = fs.Parse(args)
	if len(fs.Args()) == 0 {
		log.Fatal("Uso: leyesserver backup <destino.db>")
	}
	_, database := openEnv(*envFile)
	defer database.Close()
	dest := fs.Args()[0]
	if err := database.Backup(context.Background(), dest); err != nil {
		log.Fatalf("backup error: %v", err)
	}
	fmt.Println("Backup consistente creado en:", dest)
}



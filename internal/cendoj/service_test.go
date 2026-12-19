package cendoj

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/auth"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

func openTestService(t *testing.T) (*Service, *db.DB) {
	t.Helper()
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return NewService(database, auth.NewStore(database), tmp, ":8080"), database
}

func TestNextTaskGuardsAndPriority(t *testing.T) {
	svc, _ := openTestService(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	// Disabled by default
	task, err := svc.NextTask(ctx, now)
	if err != nil {
		t.Fatalf("NextTask disabled: %v", err)
	}
	if task.Active || task.Reason != "desactivado" {
		t.Fatalf("expected desactivado, got %+v", task)
	}

	// Enable with zero resource floor so tests are host-independent
	cfg := svc.LoadConfig(ctx)
	cfg.Enabled = true
	cfg.LagDays = 14
	cfg.MaxPerDay = 50
	cfg.MinFreeRAMMB = 0
	cfg.MinFreeDiskMB = 0
	if err := svc.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	// First task should be hoy - 14 days (2026-12-05)
	task, err = svc.NextTask(ctx, now)
	if err != nil {
		t.Fatalf("NextTask first: %v", err)
	}
	if !task.Active || task.Fecha != "2026-12-05" {
		t.Fatalf("expected active 2026-12-05, got %+v", task)
	}

	// Mark 2026-12-05 completed; next call should step backward to 2026-12-04
	if err := svc.RecordProgress(ctx, ProgressUpdate{
		Fecha: "2026-12-05", Estado: "completado", TotalEncontradas: 3, TotalDescargadas: 3, UltimaPagina: 1,
	}); err != nil {
		t.Fatalf("RecordProgress: %v", err)
	}
	task, err = svc.NextTask(ctx, now)
	if err != nil {
		t.Fatalf("NextTask backfill: %v", err)
	}
	if !task.Active || task.Fecha != "2026-12-04" {
		t.Fatalf("expected backfill 2026-12-04, got %+v", task)
	}

	// Advance two days: newest pending day (2026-12-07) must be prioritized over 2026-12-04
	later := now.AddDate(0, 0, 2)
	task, err = svc.NextTask(ctx, later)
	if err != nil {
		t.Fatalf("NextTask priority: %v", err)
	}
	if !task.Active || task.Fecha != "2026-12-07" {
		t.Fatalf("expected newest 2026-12-07 prioritized, got %+v", task)
	}

	// Simulate CAPTCHA/429 auto-pause
	if err := svc.RecordProgress(ctx, ProgressUpdate{
		Fecha: "2026-12-07", Estado: "pausado", Error: "HTTP 429 detectado",
	}); err != nil {
		t.Fatalf("RecordProgress pause: %v", err)
	}
	task, err = svc.NextTask(ctx, later)
	if err != nil {
		t.Fatalf("NextTask paused: %v", err)
	}
	if task.Active || !strings.HasPrefix(task.Reason, "pausado") {
		t.Fatalf("expected pausado, got %+v", task)
	}
}

func TestResourceGuardBlocksLaunchWhenTooTight(t *testing.T) {
	svc, _ := openTestService(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	cfg := svc.LoadConfig(ctx)
	cfg.Enabled = true
	cfg.WorkerCmd = "echo should-not-run"
	cfg.MinFreeRAMMB = 999999999 // impossible on any normal host
	if err := svc.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	res := ProbeResources(svc.diskPath)
	if res.RAMAvailableMB < 0 {
		t.Skip("no /proc/meminfo on this platform")
	}

	task, err := svc.NextTask(ctx, now)
	if err != nil {
		t.Fatalf("NextTask: %v", err)
	}
	if task.Active || !strings.HasPrefix(task.Reason, "recursos_insuficientes") {
		t.Fatalf("expected recursos_insuficientes, got %+v", task)
	}

	started, msg := svc.TriggerWorker(ctx, now)
	if started {
		t.Fatalf("expected TriggerWorker to refuse launch when RAM does not fit")
	}
	if !strings.Contains(msg, "recursos") {
		t.Fatalf("expected resource message, got %q", msg)
	}
}

func TestForceDate(t *testing.T) {
	svc, _ := openTestService(t)
	ctx := context.Background()
	if err := svc.ForceDate(ctx, "2026-10-15"); err != nil {
		t.Fatalf("ForceDate: %v", err)
	}
	if err := svc.ForceDate(ctx, "bad-date"); err == nil {
		t.Fatalf("expected error on invalid date")
	}
}

func TestErroredDaysAreRecoveredNotDiscarded(t *testing.T) {
	svc, _ := openTestService(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	cfg := svc.LoadConfig(ctx)
	cfg.Enabled = true
	cfg.MinFreeRAMMB = 0
	cfg.MinFreeDiskMB = 0
	if err := svc.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	if err := svc.RecordProgress(ctx, ProgressUpdate{
		Fecha: "2026-12-05", Estado: "error", UltimaPagina: 2, Error: "timeout temporal",
	}); err != nil {
		t.Fatalf("RecordProgress: %v", err)
	}

	task, err := svc.NextTaskWithOpts(ctx, now, true)
	if err != nil {
		t.Fatalf("NextTaskWithOpts: %v", err)
	}
	if !task.Active || task.Fecha != "2026-12-05" || task.UltimaPagina != 2 {
		t.Fatalf("expected errored day 2026-12-05 resumed at page 2, got %+v", task)
	}
}


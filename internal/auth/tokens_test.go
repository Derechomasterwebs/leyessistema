package auth_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Derechomasterwebs/leyessistema/internal/auth"
	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

func TestDBAndTokenLifecycle(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()

	// Verify FTS5 works with remove_diacritics 2
	err = database.WithWriteLock(func() error {
		_, err := database.SQL().ExecContext(
			ctx,
			`INSERT INTO fts_articulos(id_boe, bloque_slug, art_slug, titulo, texto_vigente)
			 VALUES('BOE-A-1889-4763', 'title1', 'art-1902', 'Artículo 1902.', 'El que por acción u omisión causa daño a otro está obligado a reparar.')`,
		)
		return err
	})
	if err != nil {
		t.Fatalf("insert fts: %v", err)
	}

	var hit string
	if err := database.SQL().QueryRowContext(
		ctx,
		`SELECT art_slug FROM fts_articulos WHERE fts_articulos MATCH 'omision AND dano'`,
	).Scan(&hit); err != nil {
		t.Fatalf("fts5 query failed: %v", err)
	}
	if hit != "art-1902" {
		t.Fatalf("expected art-1902, got %q", hit)
	}

	// Token lifecycle
	store := auth.NewStore(database)
	raw, info, err := store.Create(ctx, 72*time.Hour, "cli-test")
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	if len(raw) < 20 {
		t.Fatalf("unexpected short token: %q", raw)
	}
	got, err := store.Validate(ctx, raw)
	if err != nil {
		t.Fatalf("validate token: %v", err)
	}
	if got.ID != info.ID {
		t.Fatalf("token ID mismatch: got %d want %d", got.ID, info.ID)
	}
	if _, err := store.Validate(ctx, raw+"x"); err == nil {
		t.Fatalf("expected invalid token error")
	}

	active, err := store.List(ctx, false)
	if err != nil || len(active) != 1 {
		t.Fatalf("expected 1 active token, got %d (err=%v)", len(active), err)
	}

	if err := store.Revoke(ctx, info.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := store.Validate(ctx, raw); err == nil {
		t.Fatalf("expected revoked token error")
	}
}

package db_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Derechomasterwebs/leyessistema/internal/db"
)

func TestCompressTextLegalRatio(t *testing.T) {
	sample := strings.Repeat(
		"# Artículo 1902.\n\nEl que por acción u omisión causa daño a otro, interviniendo culpa o negligencia, está obligado a reparar el daño causado.\n\n",
		20,
	)
	comp := db.CompressText(sample)
	if len(comp) >= len(sample)/3 {
		t.Fatalf("expected strong compression on repetitive legal text: raw=%d comp=%d", len(sample), len(comp))
	}
	got := db.DecompressText(comp)
	if got != sample {
		t.Fatalf("round-trip mismatch")
	}
	// Plain text passthrough check
	if db.DecompressText([]byte("texto plano")) != "texto plano" {
		t.Fatalf("plain passthrough failed")
	}
}

func TestOpenWithIncrementalVacuum(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "compact.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if err := d.Optimize(t.Context()); err != nil {
		t.Fatalf("optimize: %v", err)
	}
}

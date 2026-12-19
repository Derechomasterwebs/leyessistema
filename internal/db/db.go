package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB wraps a SQLite WAL database with separate read concurrency and serialized
// writes to avoid SQLITE_BUSY under concurrent BOE sync and web traffic.
type DB struct {
	sqlDB   *sql.DB
	writeMu sync.Mutex
}

// Open initializes the SQLite database at path, applies WAL/FTS5 pragmas, and
// runs embedded schema migrations idempotently.
func Open(path string) (*DB, error) {
	dsn := fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=auto_vacuum(INCREMENTAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-64000)&_pragma=temp_store(MEMORY)",
		filepath.ToSlash(path),
	)
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	sqlDB.SetMaxOpenConns(8)
	sqlDB.SetMaxIdleConns(4)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	d := &DB{sqlDB: sqlDB}
	if err := d.migrate(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) Close() error {
	return d.sqlDB.Close()
}

func (d *DB) SQL() *sql.DB {
	return d.sqlDB
}

func (d *DB) Ping(ctx context.Context) error {
	return d.sqlDB.PingContext(ctx)
}

// WithWriteTx executes fn inside a serialized BEGIN IMMEDIATE transaction.
func (d *DB) WithWriteTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()

	tx, err := d.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// WithWriteLock serializes direct write statements outside an explicit tx.
func (d *DB) WithWriteLock(fn func() error) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	return fn()
}

func (d *DB) migrate(ctx context.Context) error {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".sql" {
			continue
		}
		sqlBytes, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return fmt.Errorf("read migration %s: %w", entry.Name(), err)
		}
		if _, err := d.sqlDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			return fmt.Errorf("apply migration %s: %w", entry.Name(), err)
		}
	}
	return nil
}

// GetConfig returns a value from app_config or fallback if missing.
func (d *DB) GetConfig(ctx context.Context, key, fallback string) string {
	var val string
	err := d.sqlDB.QueryRowContext(ctx, `SELECT value FROM app_config WHERE key = ?`, key).Scan(&val)
	if err != nil {
		return fallback
	}
	return val
}

// SetConfig upserts a key/value pair into app_config.
func (d *DB) SetConfig(ctx context.Context, key, value string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	return d.WithWriteLock(func() error {
		_, err := d.sqlDB.ExecContext(
			ctx,
			`INSERT INTO app_config(key, value, updated_at) VALUES(?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
			key, value, now,
		)
		return err
	})
}

// GetConfigPrefix returns all app_config entries whose key starts with prefix,
// stripping the prefix from the returned map keys.
func (d *DB) GetConfigPrefix(ctx context.Context, prefix string) map[string]string {
	out := map[string]string{}
	rows, err := d.sqlDB.QueryContext(ctx, `SELECT key, value FROM app_config WHERE key LIKE ?`, prefix+"%")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil && len(k) > len(prefix) {
			out[k[len(prefix):]] = v
		}
	}
	return out
}

// Backup performs a hot consistent snapshot using SQLite VACUUM INTO.
func (d *DB) Backup(ctx context.Context, destPath string) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	_, err := d.sqlDB.ExecContext(ctx, `VACUUM INTO ?`, destPath)
	return err
}

// Optimize reclaims free disk pages via incremental_vacuum and refreshes SQLite
// query planner statistics.
func (d *DB) Optimize(ctx context.Context) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if _, err := d.sqlDB.ExecContext(ctx, `PRAGMA incremental_vacuum`); err != nil {
		return err
	}
	_, err := d.sqlDB.ExecContext(ctx, `PRAGMA optimize`)
	return err
}

// StartSyncRun inserts a running record in sync_runs and returns its ID.
func (d *DB) StartSyncRun(ctx context.Context, tipo string) (int64, error) {
	var id int64
	err := d.WithWriteLock(func() error {
		res, err := d.sqlDB.ExecContext(
			ctx,
			`INSERT INTO sync_runs(tipo, started_at, estado) VALUES(?, ?, 'running')`,
			tipo, time.Now().UTC().Format(time.RFC3339),
		)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// FinishSyncRun updates a sync_runs entry with final status, summary and error.
func (d *DB) FinishSyncRun(ctx context.Context, id int64, estado, resumen, errMsg string) error {
	if id <= 0 {
		return nil
	}
	return d.WithWriteLock(func() error {
		_, err := d.sqlDB.ExecContext(
			ctx,
			`UPDATE sync_runs SET finished_at = ?, estado = ?, resumen = ?, error_msg = ? WHERE id = ?`,
			time.Now().UTC().Format(time.RFC3339), estado, resumen, errMsg, id,
		)
		return err
	})
}

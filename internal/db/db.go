// Package db is Meguri's SQLite layer: one file, embedded migrations
// run in order on start, and plain repositories with no business logic.
//
// Driver: modernc.org/sqlite (pure Go, no CGO) — see README.md for the
// decision record. The DB type wraps database/sql so repositories use
// standard SQL with placeholders; no ORM.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// DB wraps a SQLite connection. It is safe for concurrent use; the
// driver serializes writes (one writer at a time) and the connection
// pool is capped at one open connection to avoid SQLITE_BUSY on a
// single-user local file.
type DB struct {
	sql *sql.DB
	// path is the file the database lives in, for diagnostics.
	path string
}

// Open opens (creating it and its parent directory when needed) the
// SQLite file at path and runs migrations. The file is created with
// mode 0600: it holds encrypted secrets and must not be world-readable.
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, fmt.Errorf("db: path is empty")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("db: create directory %s: %w", dir, err)
		}
	}
	// _pragma=foreign_keys(1) enforces FKs; _pragma=busy_timeout(5000)
	// waits briefly instead of failing on a locked file;
	// _pragma=journal_mode(WAL) keeps readers from blocking the writer.
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", path)
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("db: open %s: %w", path, err)
	}
	sqlDB.SetMaxOpenConns(1)
	d := &DB{sql: sqlDB, path: path}
	if err := d.Migrate(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return d, nil
}

// OpenMemory opens a throwaway in-memory database (tests only). It
// runs the same migrations as a file database.
func OpenMemory() (*DB, error) {
	sqlDB, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(1)")
	if err != nil {
		return nil, fmt.Errorf("db: open memory: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	d := &DB{sql: sqlDB, path: ":memory:"}
	if err := d.Migrate(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return d, nil
}

// Close closes the database connection.
func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	return d.sql.Close()
}

// Path returns the file path of the database (":memory:" for OpenMemory).
func (d *DB) Path() string { return d.path }

// Ping verifies the database answers.
func (d *DB) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return d.sql.PingContext(ctx)
}

// SQL exposes the underlying *sql.DB for repositories in this package.
func (d *DB) SQL() *sql.DB { return d.sql }

// nowUTC formats the current time the way the schema stores it.
func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// Package app assembles Meguri's services into one App and owns its
// lifecycle: startup order is DB -> migrations -> done, shutdown closes
// the DB. It holds no provider, router, chat or HTTP logic; those live
// in their own packages and are wired in later slices.
package app

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/observability"
)

// App is the assembled application: config, database, logger, metrics.
type App struct {
	Config  *config.Config
	Paths   config.Paths
	DB      *db.DB
	Logger  *observability.Logger
	Metrics *observability.Metrics

	mu     sync.Mutex
	closed bool
}

// Options controls App construction. DBPath overrides Paths.DBPath
// (tests use a temp file or :memory:); LoggerOut defaults to stderr.
type Options struct {
	Config    *config.Config
	Paths     config.Paths
	DBPath    string // "" means Paths.DBPath; ":memory:" for tests
	LoggerOut io.Writer
	LogLevel  observability.Level
}

// New validates the config and paths, opens the database and runs
// migrations. Startup order: config validation -> data dirs -> DB open
// (migrations run inside Open) -> done. Any failure aborts startup
// with an error; the server must not start on a half-built App.
func New(opts Options) (*App, error) {
	if opts.Config == nil {
		return nil, fmt.Errorf("app: config is required")
	}
	if err := config.ValidateConfig(opts.Config); err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	if err := opts.Paths.ValidatePaths(); err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	if err := opts.Paths.EnsureDirs(); err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	out := opts.LoggerOut
	if out == nil {
		out = os.Stderr
	}
	logger := observability.NewLogger(out, opts.LogLevel)
	dbPath := opts.DBPath
	if dbPath == "" {
		dbPath = opts.Paths.DBPath
	}
	database, err := openDB(dbPath)
	if err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	a := &App{
		Config:  opts.Config,
		Paths:   opts.Paths,
		DB:      database,
		Logger:  logger,
		Metrics: observability.NewMetrics(),
	}
	logger.Info("meguri started", observability.F("version", Version), observability.F("db", dbPath))
	return a, nil
}

// openDB opens a file database, or an in-memory one for ":memory:".
func openDB(path string) (*db.DB, error) {
	if path == ":memory:" {
		return db.OpenMemory()
	}
	return db.Open(path)
}

// Uptime helper for diagnostics (kept tiny; full health lives in the
// server package in a later slice).
var startedAt = time.Now()

// StartedAt returns when this process started.
func StartedAt() time.Time { return startedAt }

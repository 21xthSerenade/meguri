# internal/db — SQLite layer

One SQLite file (`meguri.db`), embedded migrations run in order on
startup, plain repositories with no business logic.

## Driver decision

**Chosen: `modernc.org/sqlite` v1.39.0 (pure Go, no CGO).**

Why, in order tried (2026-12-09, Go 1.23.4, `GOTOOLCHAIN=local`):

1. `modernc.org/sqlite@latest` (v1.64.0) — **rejected**: requires
   Go >= 1.26.0, and the repo pins Go 1.23.4 with `GOTOOLCHAIN=local`,
   so the toolchain cannot auto-upgrade.
2. `modernc.org/sqlite@v1.39.0` — **accepted**: its `go.mod` says
   `go 1.23.0`, it downloads from proxy.golang.org, and a scratch
   program (open `:memory:`, create/insert/select) runs clean.
   v1.40.0 already needs Go 1.24, so v1.39.0 is the newest usable
   version on this toolchain; do not bump it without bumping Go.
3. `mattn/go-sqlite3` (CGO) — **not needed**: gcc exists on this VM,
   but CGO would complicate cross-compilation for the npm wrapper
   (Android arm64, macOS, Windows) and the pure-Go driver works.

Trade-offs to know:

- The driver is big: the module cache is ~400 MB and the first build
  of the package takes ~1–2 min on this VM (later builds are cached).
  The final binary grows by roughly 15–20 MB.
- One writer: `Open` caps the pool at one connection
  (`SetMaxOpenConns(1)`) with WAL + `busy_timeout(5000)`, which fits
  a single-user localhost app and avoids `SQLITE_BUSY`.
- Foreign keys are enforced (`_pragma=foreign_keys(1)`).

## Layout

- `db.go` — `Open(path)` / `OpenMemory()` (tests only), `Close`, `Ping`.
- `migrate.go` — embedded `migrations/*.sql`, applied in version
  order, each in a transaction, recorded in `schema_migrations`.
  Re-running is a no-op. Migrations never drop data.
- `migrations/0001_initial.sql` — providers, provider_accounts,
  oauth_tokens, settings, local_users.
- `migrations/0002_models_pricing.sql` — models, model_pricing, fx_rates.
- `migrations/0003_quota_usage.sql` — usage_events, quota_snapshots.
- `migrations/0004_budgets.sql` — budgets.
- `providers.go`, `accounts.go`, `models.go`, `pricing.go`,
  `quota_usage.go`, `budget.go`, `settings.go`, `local_users.go` —
  repositories: plain structs + CRUD, no business logic. Secrets
  (API keys, OAuth tokens, seed phrases) are stored as opaque
  encrypted bytes; encryption lives in `internal/crypto`.

## Rules for later migrations

- New migration = new file `NNNN_name.sql`, never edit an applied one.
- Only additive changes (`CREATE TABLE/INDEX IF NOT EXISTS`,
  `ALTER TABLE ... ADD COLUMN`); never `DROP` a table or column.
- Keep the file prefix zero-padded to 4 digits so ordering is lexical.

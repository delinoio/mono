// SPDX-License-Identifier: FSL-1.1-ALv2

// Package db opens the Postgres pool, applies the embedded goose migrations
// and runs transactions.
//
// Migration tool (recorded decision in docs/servers-ownsand-api-foundation.md
// Storage): goose SQL migrations embedded from migrations/. Each file is
// named `<version>_<name>.sql` with a zero-padded version and has a
// `-- +goose Up` section and no down section. goose applies each pending
// file once, in version order, inside its own transaction while it holds a
// Postgres session advisory lock, so two instances that start together
// apply each migration exactly once. goose records the applied versions in
// `goose_db_version`. Migrations are forward-only and never edited after
// they reach `main`; a later change adds a new file.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/delinoio/mono/servers/internal/migratelock"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// migrationLockID is the Postgres advisory lock key that serializes
// migration runs of several instances. It differs from the goose default so
// that another goose user of the same database cannot block ownsand-api.
const migrationLockID int64 = 0x6f776e73616e64 // "ownsand"

// migrationTimeZone is the session time zone of the migration connections.
// goose stores the application time in a `timestamp` column without a time
// zone, from now() in the session time zone. Migration 0009 reads the time
// of migration 0008 from that column as UTC, so every session that writes it
// must use UTC.
const migrationTimeZone = "UTC"

// DB is the Postgres pool of the control plane.
type DB struct {
	// Pool serves requests and background work. Its URL can point to a
	// transaction pooler such as PgBouncer when a direct URL is set.
	Pool *pgxpool.Pool
	// session is the separate pool on the direct URL. It is nil when no
	// direct URL is set; SessionPool then returns Pool.
	session *pgxpool.Pool
}

// minimumPoolConns is the smallest accepted pool_max_conns of the request
// pool. A sandbox ordering lock holds one connection while its callback and
// agent result reconciliation use the pool.
const minimumPoolConns = 2

// Open connects to Postgres and checks the connection. Session advisory locks
// and migrations use the same pool, so url must keep each client connection
// on one PostgreSQL server session. See OpenWithDirect.
func Open(ctx context.Context, url string) (*DB, error) {
	return OpenWithDirect(ctx, url, "")
}

// OpenWithDirect connects to Postgres and checks the connections. When
// directURL is not empty, it opens a second pool on directURL for the work
// that needs a stable PostgreSQL server session, and url can point to a
// transaction pooler such as PgBouncer. An empty directURL uses the pool of
// url for that work too.
func OpenWithDirect(ctx context.Context, url, directURL string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// The parser error can contain secrets from the connection string.
		return nil, errors.New("parse database url: invalid connection string")
	}
	var directCfg *pgxpool.Config
	if directURL != "" {
		if directCfg, err = pgxpool.ParseConfig(directURL); err != nil {
			return nil, errors.New("parse direct database url: invalid connection string")
		}
	}
	if cfg.MaxConns < minimumPoolConns {
		return nil, fmt.Errorf("DATABASE_URL pool_max_conns must be at least %d", minimumPoolConns)
	}
	pool, err := openPool(ctx, cfg, "database")
	if err != nil {
		return nil, err
	}
	d := &DB{Pool: pool}
	if directCfg != nil {
		session, err := openPool(ctx, directCfg, "direct database")
		if err != nil {
			pool.Close()
			return nil, err
		}
		d.session = session
	}
	return d, nil
}

// openPool creates a pool and checks one connection. name labels the errors.
func openPool(ctx context.Context, cfg *pgxpool.Config, name string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping %s: %w", name, err)
	}
	return pool, nil
}

// SessionPool returns the pool for the work that needs one PostgreSQL server
// session for the lifetime of a client connection: session advisory locks
// (sandbox ordering) and migrations. It is Pool when no direct URL is set.
func (d *DB) SessionPool() *pgxpool.Pool {
	if d.session != nil {
		return d.session
	}
	return d.Pool
}

// SeparateSession reports whether SessionPool is a pool of its own.
func (d *DB) SeparateSession() bool { return d.session != nil }

// Close closes the pools.
func (d *DB) Close() {
	if d.session != nil {
		d.session.Close()
	}
	d.Pool.Close()
}

// Querier is implemented by the pool and by transactions.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// InTx runs fn in a read-committed transaction and commits it when fn
// returns nil.
func (d *DB) InTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, d.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, fn)
}

// IsCommitOutcomeUnknown reports whether a COMMIT error can hide a successful
// commit. Call it only when the transaction callback already succeeded.
func IsCommitOutcomeUnknown(err error) bool {
	if err == nil || errors.Is(err, pgx.ErrTxCommitRollback) {
		return false
	}
	// pgx can turn an EOF while reading the COMMIT reply into a "conn
	// closed" error that SafeToRetry classifies as before-send. A context
	// error with that classification still means the context ended before
	// pgx sent COMMIT.
	if pgconn.SafeToRetry(err) && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return false
	}
	// A server statement error rejects COMMIT. Connection errors and
	// statement_completion_unknown can hide its outcome.
	var pgErr *pgconn.PgError
	return !errors.As(err, &pgErr) || pgErr.SeverityUnlocalized != "ERROR" ||
		strings.HasPrefix(pgErr.Code, "08") || pgErr.Code == "40003"
}

// CommitRejected reports whether PostgreSQL confirmed that COMMIT failed.
// A connection error can hide a successful commit. In particular, pgx can
// report a closed connection after COMMIT was sent, even when it marks the
// error safe to retry. SQLSTATE 40003 also leaves the outcome unknown.
func CommitRejected(err error) bool {
	if errors.Is(err, pgx.ErrTxCommitRollback) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.SeverityUnlocalized == "ERROR" &&
		!strings.HasPrefix(pgErr.Code, "08") && pgErr.Code != "40003"
}

// Migrations returns the embedded migration files, rooted at the migrations
// directory.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		// The directory is embedded at build time, so this cannot happen.
		panic(err)
	}
	return sub
}

// Migrate applies every embedded migration that the database has not
// applied yet.
func (d *DB) Migrate(ctx context.Context, logger *slog.Logger) error {
	return d.MigrateUpTo(ctx, logger, 0)
}

func migrationConnConfig(config *pgx.ConnConfig) *pgx.ConnConfig {
	config = config.Copy()
	// pgx preserves startup parameter names. PostgreSQL treats their case
	// variants as the same setting.
	for name := range config.RuntimeParams {
		if strings.EqualFold(name, "timezone") {
			delete(config.RuntimeParams, name)
		}
	}
	config.RuntimeParams["timezone"] = migrationTimeZone
	return config
}

// MigrateUpTo applies the embedded migrations that the database has not
// applied yet, up to and including maxVersion; 0 means all of them. Upgrade
// tests use it to build a database at an older schema version and then
// apply the later migrations through the normal runner.
func (d *DB) MigrateUpTo(ctx context.Context, logger *slog.Logger, maxVersion int64) error {
	// The migration connections are separate from the pools, so the session
	// time zone does not change the sessions that serve requests. They use
	// the session endpoint, because goose holds a session advisory lock.
	connConfig := migrationConnConfig(d.SessionPool().Config().ConnConfig)
	sqlDB := stdlib.OpenDB(*connConfig)
	defer func() { _ = sqlDB.Close() }()

	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(migrationLockID))
	if err != nil {
		return fmt.Errorf("migration lock: %w", err)
	}
	// Bound the unlock so a stalled connection cannot block startup shutdown.
	locker = migratelock.Wrap(locker)
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, Migrations(),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	var results []*goose.MigrationResult
	if maxVersion == 0 {
		results, err = provider.Up(ctx)
	} else {
		results, err = provider.UpTo(ctx, maxVersion)
	}
	// Goose reports committed results through PartialError if a later migration fails.
	var partial *goose.PartialError
	if errors.As(err, &partial) {
		results = partial.Applied
	}
	for _, r := range results {
		if r.Error != nil {
			continue
		}
		logger.Info("db_migration_applied",
			slog.Int64("version", r.Source.Version),
			slog.String("name", r.Source.Path),
			slog.Int64("duration_ms", r.Duration.Milliseconds()))
	}
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// IsUniqueViolation reports whether err is a unique constraint violation.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

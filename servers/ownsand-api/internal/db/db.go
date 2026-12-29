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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"

	"github.com/delinoio/mono/servers/internal/dialtrack"
	"github.com/delinoio/mono/servers/internal/migratelock"
	"github.com/delinoio/mono/servers/internal/migrationconn"
	"github.com/delinoio/mono/servers/internal/pgerror"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// migrationLockID is the Postgres advisory lock key that serializes
// migration runs of several instances. It differs from the goose default so
// that another goose user of the same database cannot block ownsand-api.
const migrationLockID int64 = 0x6f776e73616e64 // "ownsand"

// These errors omit the connection string and parsed values.
var (
	errInvalidDatabaseURL             = errors.New("parse database url: invalid connection string")
	errInvalidHealthCheckPeriod       = errors.New("DATABASE_URL pool_health_check_period must be greater than zero")
	errInvalidDirectHealthCheckPeriod = errors.New("DIRECT_DATABASE_URL pool_health_check_period must be greater than zero")
)

// DB is the Postgres pool of the control plane.
type DB struct {
	// Pool serves requests and background work. Its URL can point to a
	// transaction pooler such as PgBouncer when a direct URL is set.
	Pool *pgxpool.Pool
	// session is the separate pool on the direct URL. It is nil when no
	// direct URL is set; SessionPool then returns Pool.
	session *pgxpool.Pool
	// agentUpdates isolates slow update evaluations from request work.
	agentUpdates *pgxpool.Pool
	// The trackers abort connection attempts that are still in
	// progress when the pools close. They are nil for a DB that is not built
	// through the database open functions.
	dials            *dialtrack.Tracker
	sessionDials     *dialtrack.Tracker
	agentUpdateDials *dialtrack.Tracker
}

// minimumPoolConns is the smallest accepted pool_max_conns of the request
// pool. A sandbox ordering lock holds one connection while its callback and
// agent result reconciliation use the pool.
const minimumPoolConns = 2

// Six shared connections leave three ordering slots. One is reserved for
// billing, so both caller slots remain available to distinct organizations.
const minimumDefaultSharedPoolConns = 6

// agentUpdatePoolMaxConns lets two evaluations make progress independently
// while bounding the extra connections on the request endpoint.
const agentUpdatePoolMaxConns = 2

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
// url for that work too and defaults to at least six connections.
//
// A pool_health_check_period in either URL that is zero or negative is
// rejected before any pool opens, because pgxpool panics in a background
// goroutine when it starts the health check with such a period.
func OpenWithDirect(ctx context.Context, url, directURL string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// The parser error can contain secrets from the connection string.
		return nil, errInvalidDatabaseURL
	}
	var directCfg *pgxpool.Config
	if directURL != "" {
		if directCfg, err = pgxpool.ParseConfig(directURL); err != nil {
			return nil, errors.New("parse direct database url: invalid connection string")
		}
	} else if cfg.MaxConns < minimumDefaultSharedPoolConns {
		// pgxpool consumes pool_max_conns. Use the same pgx parser to
		// recover whether it was explicit, including in a service file.
		connCfg, err := pgx.ParseConfig(url)
		if err != nil {
			return nil, errInvalidDatabaseURL
		}
		if _, explicit := connCfg.RuntimeParams["pool_max_conns"]; !explicit {
			cfg.MaxConns = minimumDefaultSharedPoolConns
		}
	}
	return openWithPoolConfigs(ctx, cfg, directCfg)
}

// OpenWithPoolConfig opens the database with caller-supplied request pool
// settings. Both the request and agent update pools use its connection
// settings, including any query tracer.
func OpenWithPoolConfig(ctx context.Context, cfg *pgxpool.Config) (*DB, error) {
	return openWithPoolConfigs(ctx, cfg, nil)
}

func openWithPoolConfigs(ctx context.Context, cfg, directCfg *pgxpool.Config) (*DB, error) {
	if cfg.MaxConns < minimumPoolConns {
		return nil, fmt.Errorf("DATABASE_URL pool_max_conns must be at least %d", minimumPoolConns)
	}
	if cfg.HealthCheckPeriod <= 0 {
		return nil, errInvalidHealthCheckPeriod
	}
	if directCfg != nil && directCfg.HealthCheckPeriod <= 0 {
		return nil, errInvalidDirectHealthCheckPeriod
	}
	pool, dials, err := openPool(ctx, cfg.Copy(), "database")
	if err != nil {
		return nil, err
	}
	d := &DB{Pool: pool, dials: dials}
	if directCfg != nil {
		session, sessionDials, err := openPool(ctx, directCfg, "direct database")
		if err != nil {
			d.Close()
			return nil, err
		}
		d.session = session
		d.sessionDials = sessionDials
	}
	updateCfg := cfg.Copy()
	updateCfg.MaxConns = agentUpdatePoolMaxConns
	updateCfg.MinConns = 0
	updateCfg.MinIdleConns = 0
	d.agentUpdates, d.agentUpdateDials, err = newTrackedPool(ctx, updateCfg, "agent update database")
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// newTrackedPool creates a pool whose pending connections can be aborted.
func newTrackedPool(ctx context.Context, cfg *pgxpool.Config, name string) (*pgxpool.Pool, *dialtrack.Tracker, error) {
	dials := dialtrack.Track(cfg)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		dials.Abort()
		return nil, nil, fmt.Errorf("open %s: %w", name, err)
	}
	return pool, dials, nil
}

// openPool creates a pool and checks one connection. name labels the errors.
// A failure aborts the connection attempts that are still in progress before
// it closes the pool.
func openPool(ctx context.Context, cfg *pgxpool.Config, name string) (*pgxpool.Pool, *dialtrack.Tracker, error) {
	pool, dials, err := newTrackedPool(ctx, cfg, name)
	if err != nil {
		return nil, nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		dials.Abort()
		pool.Close()
		return nil, nil, fmt.Errorf("ping %s: %w", name, err)
	}
	return pool, dials, nil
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

// AgentUpdatePool returns the pool for policy evaluation and recording update
// offers. Fixtures that build a DB directly with one pool use that pool.
func (d *DB) AgentUpdatePool() *pgxpool.Pool {
	if d.agentUpdates != nil {
		return d.agentUpdates
	}
	return d.Pool
}

// Close closes the pools. It aborts connection attempts that are still in
// progress, such as the initial preconnects of a positive pool minimum, so a
// stalled database endpoint cannot delay Close until the connect timeout.
func (d *DB) Close() {
	d.agentUpdateDials.Abort()
	if d.agentUpdates != nil {
		d.agentUpdates.Close()
	}
	d.sessionDials.Abort()
	if d.session != nil {
		d.session.Close()
	}
	d.dials.Abort()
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
// commit. Call it only when the transaction callback already succeeded, so the
// error comes from COMMIT and not from a statement of the callback.
func IsCommitOutcomeUnknown(err error) bool { return pgerror.IsCommitOutcomeUnknown(err) }

// CommitRejected reports whether PostgreSQL confirmed that COMMIT failed. An
// error for which it reports false can hide a successful commit.
func CommitRejected(err error) bool { return pgerror.CommitRejected(err) }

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

// MigrateUpTo applies the embedded migrations that the database has not
// applied yet, up to and including maxVersion; 0 means all of them. Upgrade
// tests use it to build a database at an older schema version and then
// apply the later migrations through the normal runner.
func (d *DB) MigrateUpTo(ctx context.Context, logger *slog.Logger, maxVersion int64) error {
	return d.migrateUpTo(ctx, logger, maxVersion, nil)
}

// versionRecorder wraps the goose version store and records the versions that
// the run inserted. goose inserts a version in the transaction of its
// migration, and a failed commit makes goose return a PartialError, so an
// error that is not a PartialError leaves every recorded version committed.
type versionRecorder struct {
	database.Store
	versions []int64
}

// Insert records version after the store inserted it. Version 0 is the
// bootstrap row of the version table, not a migration.
func (r *versionRecorder) Insert(ctx context.Context, conn database.DBTxConn, req database.InsertRequest) error {
	if err := r.Store.Insert(ctx, conn, req); err != nil {
		return err
	}
	if req.Version != 0 {
		r.versions = append(r.versions, req.Version)
	}
	return nil
}

// migrateUpTo is MigrateUpTo with a hook that wraps the version store of the
// goose provider. Tests use the hook to fail a store call; it is nil in
// production.
func (d *DB) migrateUpTo(ctx context.Context, logger *slog.Logger, maxVersion int64, wrapStore func(database.Store) database.Store) error {
	// The migration connections are separate from the pools, so the session
	// time zone does not change the sessions that serve requests. They use
	// the session endpoint, because goose holds a session advisory lock.
	// They use UTC because migration 0009 reads the time of migration 0008
	// that goose stored without a time zone.
	connConfig := migrationconn.UTC(d.SessionPool().Config().ConnConfig)
	sqlDB := stdlib.OpenDB(*connConfig)
	defer func() { _ = sqlDB.Close() }()

	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(migrationLockID))
	if err != nil {
		return fmt.Errorf("migration lock: %w", err)
	}
	// Bound the unlock so a stalled connection cannot block startup shutdown.
	locker = migratelock.Wrap(locker)
	baseStore, err := database.NewStore(database.DialectPostgres, goose.DefaultTablename)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	recorder := &versionRecorder{Store: baseStore}
	var store database.Store = recorder
	if wrapStore != nil {
		store = wrapStore(store)
	}
	// goose accepts a custom store only with the custom dialect. The store
	// is the Postgres store of goose, so the version table is unchanged.
	provider, err := goose.NewProvider(goose.DialectCustom, sqlDB, Migrations(),
		goose.WithStore(store),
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
	logged := false
	for _, r := range results {
		if r.Error != nil {
			continue
		}
		logged = true
		logger.Info("db_migration_applied",
			slog.Int64("version", r.Source.Version),
			slog.String("name", r.Source.Path),
			slog.Int64("duration_ms", r.Duration.Milliseconds()))
	}
	if !logged && err != nil && partial == nil {
		// goose commits each migration and then reads the final schema
		// version. When that read fails, it returns no results and an error
		// that is not a PartialError, although the migrations committed.
		// The recorded versions are the migrations that this run committed.
		// goose does not return their durations, so the records omit
		// duration_ms.
		names := make(map[int64]string)
		for _, source := range provider.ListSources() {
			names[source.Version] = source.Path
		}
		for _, version := range recorder.versions {
			logger.Info("db_migration_applied",
				slog.Int64("version", version),
				slog.String("name", names[version]))
		}
	}
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// IsUniqueViolation reports whether err is a unique constraint violation.
func IsUniqueViolation(err error) bool { return pgerror.IsUniqueViolation(err) }

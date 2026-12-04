// SPDX-License-Identifier: FSL-1.1-ALv2

// Package db opens the accounts-api Postgres pool, applies the embedded goose
// migrations and runs transactions.
//
// Migrations (recorded decision in docs/servers-accounts-api-foundation.md,
// Storage): goose SQL migrations embedded from migrations/. They are
// forward-only and never edited after they reach `main`; a change adds a new
// file. Every migration must stay compatible with the code of the previous
// release, because the old container keeps serving while the new one
// migrates.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"slices"
	"sync"
	"time"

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
// that another goose user of the same database cannot block accounts-api.
const migrationLockID int64 = 0x6163636f756e7473 // "accounts"

// errInvalidHealthCheckPeriod is a fixed message, because the parsed duration
// and the URL that carried it must not reach the logs.
var errInvalidHealthCheckPeriod = errors.New("DATABASE_URL pool_health_check_period must be greater than zero")

// DB is the Postgres pool of accounts-api.
type DB struct {
	Pool *pgxpool.Pool
	// direct is the connection configuration of a separate session-preserving
	// endpoint for migrations. When it is nil, migrations use Pool.
	direct *pgx.ConnConfig
	// dialer tracks every connection that the pool dials, so Close can cut
	// handshakes that wait for a stalled server.
	dialer *trackingDialer
}

// Open creates the connection pool without waiting for PostgreSQL to be ready.
// Migrations use the same pool, so url must preserve the PostgreSQL server
// session of each client connection. See OpenWithDirect.
func Open(ctx context.Context, url string) (*DB, error) {
	return OpenWithDirect(ctx, url, "")
}

// OpenWithDirect creates the connection pool from url without waiting for
// PostgreSQL to be ready. With both pool minimums at their default of zero,
// the pool connects on first use. A positive pool_min_conns or
// pool_min_idle_conns in the URL can start background connection attempts
// during pool creation.
//
// Migrations hold a session advisory lock across statements, which a
// transaction pooler such as PgBouncer does not preserve. When directURL is
// not empty, migrations connect to directURL, and url can point to a
// transaction pooler. An empty directURL uses url for migrations too.
//
// A pool_health_check_period in url that is zero or negative is rejected,
// because pgxpool panics in a background goroutine when it starts the health
// check with such a period. The option has no effect on the connection of
// directURL, which opens no pool.
//
// The errors never contain a URL, which can hold a password.
func OpenWithDirect(ctx context.Context, url, directURL string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("parse database url: invalid connection string")
	}
	if cfg.HealthCheckPeriod <= 0 {
		return nil, errInvalidHealthCheckPeriod
	}
	var direct *pgx.ConnConfig
	if directURL != "" {
		// pgxpool accepts the pool_* options in the URL that pgx.ParseConfig
		// would send to PostgreSQL as runtime parameters.
		directCfg, err := pgxpool.ParseConfig(directURL)
		if err != nil {
			return nil, errors.New("parse direct database url: invalid connection string")
		}
		direct = directCfg.ConnConfig
	}
	dialer := newTrackingDialer(cfg.ConnConfig.DialFunc)
	cfg.ConnConfig.DialFunc = dialer.dial
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		dialer.closeAll()
		return nil, fmt.Errorf("open database: %w", err)
	}
	return &DB{Pool: pool, direct: direct, dialer: dialer}, nil
}

// Close closes the pool. It first cuts every connection that is still
// dialing or in its startup handshake, because Pool.Close waits for the
// background connection attempts that a positive pool_min_conns starts, and a
// server that accepts a connection and never replies would otherwise hold the
// shutdown until connect_timeout.
func (d *DB) Close() {
	if d.dialer != nil {
		d.dialer.closeAll()
	}
	d.Pool.Close()
}

// trackingDialer wraps the pgx dial function. After closeAll, it refuses new
// dials and closes the connections it already returned, which unblocks any
// handshake read or write on them.
//
// This is a workaround: pgxpool.Pool has no way to cancel the background
// connection attempts that it starts at creation, and its Close blocks until
// they end. It stays until pgxpool offers a cancelable close. Its scope is
// the pool of DB; migration connections of a direct URL do not use it.
type trackingDialer struct {
	inner  func(ctx context.Context, network, addr string) (net.Conn, error)
	mu     sync.Mutex
	closed bool
	conns  map[*trackedConn]struct{}
}

func newTrackingDialer(inner func(ctx context.Context, network, addr string) (net.Conn, error)) *trackingDialer {
	if inner == nil {
		dialer := &net.Dialer{KeepAlive: 5 * time.Minute}
		inner = dialer.DialContext
	}
	return &trackingDialer{inner: inner, conns: make(map[*trackedConn]struct{})}
}

func (t *trackingDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return nil, net.ErrClosed
	}
	conn, err := t.inner(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	tc := &trackedConn{Conn: conn, owner: t}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	t.conns[tc] = struct{}{}
	t.mu.Unlock()
	return tc, nil
}

func (t *trackingDialer) closeAll() {
	t.mu.Lock()
	t.closed = true
	conns := slices.Collect(maps.Keys(t.conns))
	t.mu.Unlock()
	for _, c := range conns {
		_ = c.Conn.Close()
	}
}

type trackedConn struct {
	net.Conn
	owner *trackingDialer
}

func (c *trackedConn) Close() error {
	c.owner.mu.Lock()
	delete(c.owner.conns, c)
	c.owner.mu.Unlock()
	return c.Conn.Close()
}

// Querier is implemented by the pool and by transactions.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// InTx runs fn in a Read Committed transaction and commits it when fn
// returns nil. Set isolation explicitly so reads after a lock wait can
// see changes that committed during the wait.
func (d *DB) InTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, d.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, fn)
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

// Migrate applies every embedded migration that the database has not applied
// yet. A Postgres session advisory lock lets only one instance migrate at a
// time; the others wait and then find nothing to apply. The migrations use
// the direct URL of OpenWithDirect when it is set.
func (d *DB) Migrate(ctx context.Context, logger *slog.Logger) error {
	return d.MigrateTo(ctx, logger, 0)
}

// MigrateTo applies the embedded migrations up to and including version; 0
// applies all of them. Upgrade tests use it to build a database at an older
// schema version.
func (d *DB) MigrateTo(ctx context.Context, logger *slog.Logger, version int64) error {
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(migrationLockID))
	if err != nil {
		return fmt.Errorf("migration lock: %w", err)
	}
	// Bound the unlock so a stalled connection cannot block startup shutdown.
	locker = migratelock.Wrap(locker)
	var sqlDB *sql.DB
	if d.direct != nil {
		sqlDB = stdlib.OpenDB(*d.direct.Copy())
	} else {
		sqlDB = stdlib.OpenDBFromPool(d.Pool)
	}
	defer func() { _ = sqlDB.Close() }()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, Migrations(),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	// Record the applied versions first. Goose reads the latest version after
	// the last migration commits; when that read fails it returns a plain error
	// and drops the results, so the diff is the only record of what committed.
	before, beforeErr := appliedVersions(ctx, provider)
	var results []*goose.MigrationResult
	if version == 0 {
		results, err = provider.Up(ctx)
	} else {
		results, err = provider.UpTo(ctx, version)
	}
	var partial *goose.PartialError
	switch {
	case errors.As(err, &partial):
		results = partial.Applied
	case err != nil && beforeErr == nil && len(results) == 0:
		// Not a migration failure and goose reported nothing, so it may have
		// committed versions that it did not report. When goose returns results
		// together with a plain error (for example a failed session unlock after
		// a successful run), the results below already name every committed
		// version, so the diff would log each of them twice. Read the state again, without the possibly canceled
		// run context, and log each version that appeared during the run.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), committedReadTimeout)
		after, afterErr := appliedVersions(readCtx, provider)
		cancel()
		if afterErr != nil {
			logger.Warn("db_migration_committed_versions_unknown", slog.String("error", afterErr.Error()))
			break
		}
		for _, version := range slices.Sorted(maps.Keys(after)) {
			status := after[version]
			if _, applied := before[status.Source.Version]; !applied {
				logger.Info("db_migration_applied",
					slog.Int64("version", status.Source.Version),
					slog.String("name", status.Source.Path))
			}
		}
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

// committedReadTimeout bounds the readback of committed versions after a
// failed migration run.
const committedReadTimeout = 10 * time.Second

// appliedVersions returns the migrations that the database has applied,
// keyed by version.
func appliedVersions(ctx context.Context, provider *goose.Provider) (map[int64]*goose.MigrationStatus, error) {
	statuses, err := provider.Status(ctx)
	if err != nil {
		return nil, err
	}
	applied := make(map[int64]*goose.MigrationStatus, len(statuses))
	for _, status := range statuses {
		if status.State == goose.StateApplied {
			applied[status.Source.Version] = status
		}
	}
	return applied, nil
}

// IsUniqueViolation reports whether err is a unique constraint violation.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

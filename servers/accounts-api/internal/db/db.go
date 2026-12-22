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
	"strings"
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
	// dialer tracks every dial and connection of the pool, so Close can cut
	// dials and handshakes that wait for a stalled server.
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
	return OpenWithDial(ctx, url, directURL, nil)
}

// OpenWithDial is OpenWithDirect with an optional replacement for the dial
// function of the pool. A nil dial keeps the one that the URL configures, or
// the default net.Dialer. The replacement runs inside the dial tracking, so
// Close cancels it too. It exists only for tests, here and in
// cmd/accounts-api, that stall a dial without a socket.
func OpenWithDial(ctx context.Context, url, directURL string, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*DB, error) {
	return openWithHooks(ctx, url, directURL, dial, nil)
}

// openWithHooks is OpenWithDial with an optional replacement for the host
// lookup function of the pool as well. A nil lookup keeps the one that the
// URL configures, or the default resolver. Tests use it to stall a hostname
// lookup without a resolver.
func openWithHooks(ctx context.Context, url, directURL string, dial func(ctx context.Context, network, addr string) (net.Conn, error), lookup pgconn.LookupFunc) (*DB, error) {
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
	if dial != nil {
		cfg.ConnConfig.DialFunc = dial
	}
	if lookup != nil {
		cfg.ConnConfig.LookupFunc = lookup
	}
	dialer := newTrackingDialer(cfg.ConnConfig.DialFunc, cfg.ConnConfig.LookupFunc)
	cfg.ConnConfig.DialFunc = dialer.dial
	cfg.ConnConfig.LookupFunc = dialer.lookup
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		dialer.closeAll()
		return nil, fmt.Errorf("open database: %w", err)
	}
	return &DB{Pool: pool, direct: direct, dialer: dialer}, nil
}

// Close closes the pool. It first cancels the shutdown context of the pool,
// which ends every hostname lookup and dial that is in flight, and closes
// every connection that is in its startup handshake, because Pool.Close waits
// for the background connection attempts that a positive pool_min_conns
// starts, and a resolver, an address or a server that never answers would
// otherwise hold the shutdown until connect_timeout.
func (d *DB) Close() {
	if d.dialer != nil {
		d.dialer.closeAll()
	}
	d.Pool.Close()
}

// trackingDialer wraps the pgx dial and lookup functions. It owns the
// shutdown context of the pool. After closeAll, it cancels that context,
// refuses new lookups and dials, and closes the connections it already
// returned, which unblocks any lookup, dial, handshake read or handshake write
// that waits for a stalled resolver or server.
//
// This is a workaround: pgxpool.Pool has no way to cancel the background
// connection attempts that it starts at creation, and its Close blocks until
// they end. It stays until pgxpool offers a cancelable close. Its scope is
// the pool of DB; migration connections of a direct URL do not use it.
type trackingDialer struct {
	inner       func(ctx context.Context, network, addr string) (net.Conn, error)
	innerLookup pgconn.LookupFunc
	// shutdown ends when closeAll starts. Every lookup and dial context
	// derives from it in addition to the context of its caller.
	shutdown       context.Context
	cancelShutdown context.CancelFunc
	mu             sync.Mutex
	closed         bool
	conns          map[*trackedConn]struct{}
}

func newTrackingDialer(inner func(ctx context.Context, network, addr string) (net.Conn, error), lookup pgconn.LookupFunc) *trackingDialer {
	if inner == nil {
		dialer := &net.Dialer{KeepAlive: 5 * time.Minute}
		inner = dialer.DialContext
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	shutdown, cancel := context.WithCancel(context.Background())
	return &trackingDialer{
		inner:          inner,
		innerLookup:    lookup,
		shutdown:       shutdown,
		cancelShutdown: cancel,
		conns:          make(map[*trackedConn]struct{}),
	}
}

// withShutdown returns a context that keeps the deadline, values and
// cancellation of ctx and also ends when the shutdown context ends. The
// returned function releases it. It reports false when closeAll already ran.
func (t *trackingDialer) withShutdown(ctx context.Context) (context.Context, context.CancelFunc, bool) {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return nil, nil, false
	}
	derived, cancel := context.WithCancel(ctx)
	// AfterFunc runs cancel at once when the shutdown context has ended
	// already, so a closeAll between the check above and this call still
	// reaches this context.
	stop := context.AfterFunc(t.shutdown, cancel)
	return derived, func() {
		stop()
		cancel()
	}, true
}

func (t *trackingDialer) lookup(ctx context.Context, host string) ([]string, error) {
	lookupCtx, release, ok := t.withShutdown(ctx)
	if !ok {
		return nil, net.ErrClosed
	}
	defer release()
	addrs, err := t.innerLookup(lookupCtx, host)
	if err != nil {
		return nil, err
	}
	if t.shutdown.Err() != nil {
		// closeAll ran while the lookup was in flight, and the lookup returned
		// anyway (it may ignore the context). Do not continue to a dial.
		return nil, net.ErrClosed
	}
	return addrs, nil
}

func (t *trackingDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	dialCtx, release, ok := t.withShutdown(ctx)
	if !ok {
		return nil, net.ErrClosed
	}
	defer release()

	conn, err := t.inner(dialCtx, network, addr)
	if err != nil {
		return nil, err
	}
	// Check closed and register the connection under one lock. Otherwise
	// closeAll could run between the check and the registration and miss this
	// connection.
	t.mu.Lock()
	if t.closed {
		// closeAll ran while the dial was in flight, and the dial returned a
		// socket anyway (it may ignore the context). Do not hand it out.
		t.mu.Unlock()
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	tc := &trackedConn{Conn: conn, owner: t}
	t.conns[tc] = struct{}{}
	t.mu.Unlock()
	return tc, nil
}

func (t *trackingDialer) closeAll() {
	t.mu.Lock()
	t.closed = true
	conns := slices.Collect(maps.Keys(t.conns))
	t.mu.Unlock()
	t.cancelShutdown()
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

// IsCommitOutcomeUnknown reports whether a COMMIT error can hide a successful
// commit. Call it only when the transaction callback already succeeded, so the
// error comes from COMMIT and not from a statement of the callback.
//
// This is a local copy of the helper in the other services: each service keeps
// its own copy so that no service package imports another one. Remove the
// copies when the services share one implementation under servers/internal.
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

// InReadSnapshot runs fn in a read-only Repeatable Read transaction, so every
// statement of fn reads one snapshot of the database. Use it when a read RPC
// must pair rows from separate statements, for example the account access
// check and the balance, so that a commit between the statements cannot
// produce a mix of the state before and after it. The transaction takes no
// row locks and fn cannot write. It ends with a commit when fn returns nil
// and with a rollback otherwise.
func (d *DB) InReadSnapshot(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, d.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, fn)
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
	recorder := &commitRecorder{}
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, Migrations(),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
		// Goose logs each committed migration only in verbose mode. The
		// recorder keeps those records and prints nothing.
		goose.WithVerbose(true),
		goose.WithSlog(slog.New(recorder)),
	)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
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
	case err != nil && len(results) == 0:
		// Not a migration failure and goose reported nothing, but it may have
		// committed versions that it did not report, for example when the read
		// of the final version fails after the last commit. The recorder saw
		// each commit of this run as it happened, so it names exactly the
		// versions that this run committed. A database read after the run
		// cannot tell them from versions that a concurrent run committed once
		// this run released the migration lock. When goose returns results
		// together with a plain error (for example a failed session unlock
		// after a successful run), the results below already name every
		// committed version, so the recorder is not used.
		for _, c := range recorder.committed() {
			logger.Info("db_migration_applied",
				slog.Int64("version", c.version),
				slog.String("name", c.name))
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

// commitRecorder is a slog handler that records the migrations that goose
// reports as committed in its verbose log. Goose writes one record after each
// commit of the run, so the records are the committed versions of this run
// and of no concurrent run, even when goose loses its results.
type commitRecorder struct {
	mu   sync.Mutex
	list []committedMigration
}

type committedMigration struct {
	version int64
	name    string
}

// gooseMigrationCompleted is the message that goose logs after it commits one
// migration.
const gooseMigrationCompleted = "migration completed"

func (r *commitRecorder) committed() []committedMigration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.list)
}

func (r *commitRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *commitRecorder) Handle(_ context.Context, rec slog.Record) error {
	if rec.Message != gooseMigrationCompleted {
		return nil
	}
	var c committedMigration
	var hasVersion bool
	rec.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "version":
			c.version, hasVersion = a.Value.Int64(), true
		case "source":
			c.name = a.Value.String()
		}
		return true
	})
	if hasVersion {
		r.mu.Lock()
		r.list = append(r.list, c)
		r.mu.Unlock()
	}
	return nil
}

func (r *commitRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *commitRecorder) WithGroup(string) slog.Handler      { return r }

// IsUniqueViolation reports whether err is a unique constraint violation.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

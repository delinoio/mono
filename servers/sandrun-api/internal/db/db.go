// SPDX-License-Identifier: FSL-1.1-ALv2

// Package db opens the Postgres pool, applies the embedded goose migrations
// and runs transactions.
//
// Migration tool (recorded decision in docs/servers-sandrun-api-foundation.md
// Storage): goose SQL migrations embedded from migrations/. Each file is
// named `<version>_<name>.sql` with a five-digit zero-padded version and has
// a `-- +goose Up` section and no down section. goose applies each pending
// file once, in version order, inside its own transaction while it holds a
// Postgres session advisory lock, so two instances that start together
// apply each migration exactly once. goose records the applied versions in
// `goose_db_version`. Migrations are forward-only and never edited after
// they reach `main`; a later change adds a new file.
//
// Migrations 00026, 00027 and 00029 are legacy exceptions: they reached
// `main` with a `-- +goose Down` section and stay unchanged. This package only
// applies migrations upward, so that section never runs. The
// goose-down-section rule of scripts/ci/repository-rules.mjs rejects a down
// section in any other migration.
//
// Numbering: 00001 creates the core tables (organizations, memberships,
// invitations, personal API keys, audit events and the lease). Each later
// layer (OwnSand links, GitHub installations, agent integrations, runner
// profiles, requests, runners, webhook deliveries) adds its own file with
// the next free version, for example 00002_ownsand_links.sql. goose refuses
// a pending version that is lower than an applied one, so a branch whose
// number another change took first renumbers its file before it merges.
// New tables that belong to an organization reference
// organizations(organization_id) with ON DELETE CASCADE, so
// DeleteOrganization removes them with the organization row.
package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"

	"github.com/delinoio/mono/servers/internal/migratelock"
	"github.com/delinoio/mono/servers/internal/pgerror"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// migrationLockID is the Postgres advisory lock key that serializes
// migration runs of several instances. It differs from the goose default so
// that another goose user of the same database cannot block sandrun-api.
const migrationLockID int64 = 0x746964652d617069 // "sandrun-api"

// migrationTimeZone is the session time zone of the migration connections.
// goose stores the application time in a `timestamp` column without a time
// zone, from now() in the session time zone. UTC keeps those times
// comparable if a later migration reads them.
const migrationTimeZone = "UTC"

const watchTransactionVersion int64 = 9

// ErrQuiescedV9UpgradeRequired means that the database has pre-v9 history.
var ErrQuiescedV9UpgradeRequired = errors.New("migration v9 requires maintenance: stop all SandRun processes using this database, confirm their transactions have ended, then run sandrun-api migrate-quiesced-v9")

var (
	errPlanetScaleTransactionPooler       = errors.New("DATABASE_URL requires a session-preserving PostgreSQL endpoint unless DIRECT_DATABASE_URL is set (use the PlanetScale direct primary endpoint on port 5432)")
	errPlanetScaleDirectTransactionPooler = errors.New("DIRECT_DATABASE_URL requires a session-preserving PostgreSQL endpoint (use the PlanetScale direct primary endpoint on port 5432)")
)

// errInvalidHealthCheckPeriod is a fixed message, because the parsed duration
// and the URL that carried it must not reach the logs.
var errInvalidHealthCheckPeriod = errors.New("DATABASE_URL pool_health_check_period must be greater than zero")

// DB is the Postgres pool of the control plane.
type DB struct {
	// Pool serves requests and background work. Its URL can point to a
	// transaction pooler such as PgBouncer when a direct URL is set.
	Pool *pgxpool.Pool
	// direct is the connection configuration of a separate session-preserving
	// endpoint. When it is nil, the session connections use the Pool
	// configuration.
	direct *pgx.ConnConfig
	// dials aborts connection attempts that are still in progress when the
	// pool closes. It is nil for a DB that is not built by OpenWithDirect.
	dials *dialTracker
	// session is the untracked connection configuration of the pool
	// endpoint, used when direct is nil. ConnectSession connections outlive
	// the pool handshake tracking and belong to their caller.
	session *pgx.ConnConfig
	// wrapMigrationConnector, when set, wraps the connector of the migration
	// connections. Tests use it to inject driver failures; it is nil in
	// production.
	wrapMigrationConnector func(driver.Connector) driver.Connector
}

// Open connects to Postgres and checks the connection. Session advisory locks
// and migrations use the same endpoint, so url must keep each client
// connection on one PostgreSQL server session. See OpenWithDirect.
func Open(ctx context.Context, url string) (*DB, error) {
	return OpenWithDirect(ctx, url, "")
}

// OpenWithDirect connects to Postgres and checks the connections. The pool
// uses url. Migrations and the dedicated connections of ConnectSession use
// directURL when it is not empty, so url can point to a transaction pooler
// such as PgBouncer. An empty directURL uses url for them too.
//
// A pool_health_check_period in url that is zero or negative is rejected,
// because pgxpool panics in a background goroutine when it starts the health
// check with such a period. The option has no effect on the connection of
// directURL, which opens no pool.
func OpenWithDirect(ctx context.Context, url, directURL string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// The parser error can contain secrets from the connection string.
		return nil, errors.New("parse database url: invalid connection string")
	}
	if cfg.HealthCheckPeriod <= 0 {
		return nil, errInvalidHealthCheckPeriod
	}
	var direct *pgx.ConnConfig
	if directURL != "" {
		// pgxpool keeps the pool_* options out of the runtime parameters
		// that pgx.ParseConfig would send to PostgreSQL.
		directCfg, err := pgxpool.ParseConfig(directURL)
		if err != nil {
			return nil, errors.New("parse direct database url: invalid connection string")
		}
		direct = directCfg.ConnConfig
		if isPlanetScaleTransactionPoolerConfig(direct) {
			return nil, errPlanetScaleDirectTransactionPooler
		}
	} else if isPlanetScaleTransactionPoolerConfig(cfg.ConnConfig) {
		// Organization deletion holds a session advisory lock across
		// transactions, even when startup migrations are disabled.
		return nil, errPlanetScaleTransactionPooler
	}
	session := cfg.ConnConfig.Copy()
	dials := trackPoolDials(cfg)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		dials.abort()
		return nil, fmt.Errorf("open database: %w", err)
	}
	d := &DB{Pool: pool, direct: direct, dials: dials, session: session}
	if err := pool.Ping(ctx); err != nil {
		d.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	if direct != nil {
		conn, err := d.ConnectSession(ctx)
		if err != nil {
			d.Close()
			return nil, fmt.Errorf("ping direct database: %w", err)
		}
		_ = conn.Close(ctx)
	}
	return d, nil
}

// isPlanetScaleTransactionPoolerConfig reports whether the primary host or a
// fallback host of cfg is a PlanetScale PgBouncer endpoint.
func isPlanetScaleTransactionPoolerConfig(cfg *pgx.ConnConfig) bool {
	if isPlanetScaleTransactionPooler(cfg.Host, cfg.Port) {
		return true
	}
	for _, fallback := range cfg.Fallbacks {
		if isPlanetScaleTransactionPooler(fallback.Host, fallback.Port) {
			return true
		}
	}
	return false
}

func isPlanetScaleTransactionPooler(host string, port uint16) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return port == 6432 && (host == "psdb.cloud" || strings.HasSuffix(host, ".psdb.cloud"))
}

// sessionConfig returns the connection configuration of the
// session-preserving endpoint.
func (d *DB) sessionConfig() *pgx.ConnConfig {
	if d.direct != nil {
		return d.direct
	}
	if d.session != nil {
		return d.session
	}
	return d.Pool.Config().ConnConfig
}

// ConnectSession opens a dedicated connection outside the pool to the
// session-preserving endpoint. Use it for session advisory locks and for work
// that must not wait for a pooled connection. The caller closes it.
func (d *DB) ConnectSession(ctx context.Context) (*pgx.Conn, error) {
	return pgx.ConnectConfig(ctx, d.sessionConfig())
}

// Close closes the pool. It aborts connection attempts that are still in
// progress, such as the initial preconnects of a positive pool minimum, so a
// stalled database endpoint cannot delay Close until the connect timeout. The
// attempts include host lookups and dials that have not returned a socket yet.
func (d *DB) Close() {
	d.dials.abort()
	d.Pool.Close()
}

// dialTracker tracks the connections of a pool that have not finished their
// PostgreSQL handshake. pgxpool.Close waits for constructors that still run,
// and pgxpool starts its initial preconnects (pool_min_conns and
// pool_min_idle_conns) with a context that the caller cannot cancel, so a
// stalled endpoint would hold Close for the connect timeout. abort closes
// those connections, cancels the host lookups and dials that have not
// returned a socket yet, and refuses new ones; established connections are
// not touched, so graceful shutdown of in-use connections is unchanged.
type dialTracker struct {
	mu      sync.Mutex
	aborted bool
	pending map[*trackedConn]struct{}
	// abortCtx is canceled by abort. Lookups and dials derive their context
	// from the caller's context and from abortCtx, so they keep the values
	// and deadline of the caller and also stop when the pool closes.
	abortCtx    context.Context
	cancelAbort context.CancelFunc
}

var errDialAborted = errors.New("database pool closed while connecting")

// withAbort returns a context that ends when ctx ends or when the tracker
// aborts, whichever is first. The returned function releases it and must be
// called when the lookup or dial returns.
func (t *dialTracker) withAbort(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(t.abortCtx, func() { cancel(errDialAborted) })
	return ctx, func() {
		stop()
		cancel(nil)
	}
}

func (t *dialTracker) isAborted() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.aborted
}

// trackPoolDials wraps the lookup function, the dial function and the
// AfterConnect hook of cfg. The pool configuration is changed in place; copies
// of cfg.ConnConfig made before the call, such as the session configuration,
// stay untracked.
func trackPoolDials(cfg *pgxpool.Config) *dialTracker {
	t := &dialTracker{pending: make(map[*trackedConn]struct{})}
	t.abortCtx, t.cancelAbort = context.WithCancel(context.Background())
	lookup := cfg.ConnConfig.LookupFunc
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	cfg.ConnConfig.LookupFunc = func(ctx context.Context, host string) ([]string, error) {
		if t.isAborted() {
			return nil, errDialAborted
		}
		ctx, release := t.withAbort(ctx)
		defer release()
		addrs, err := lookup(ctx, host)
		if err != nil && t.isAborted() {
			return nil, errDialAborted
		}
		return addrs, err
	}
	dial := cfg.ConnConfig.DialFunc
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if t.isAborted() {
			return nil, errDialAborted
		}
		dialCtx, release := t.withAbort(ctx)
		defer release()
		conn, err := dial(dialCtx, network, addr)
		if err != nil {
			if t.isAborted() {
				return nil, errDialAborted
			}
			return nil, err
		}
		tc := &trackedConn{Conn: conn, tracker: t}
		t.mu.Lock()
		if t.aborted {
			t.mu.Unlock()
			_ = conn.Close()
			return nil, errDialAborted
		}
		t.pending[tc] = struct{}{}
		t.mu.Unlock()
		return tc, nil
	}
	afterConnect := cfg.AfterConnect
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		// The handshake is complete: the connection is no longer aborted.
		var raw net.Conn = conn.PgConn().Conn()
		for {
			if tc, ok := raw.(*trackedConn); ok {
				t.settle(tc)
				break
			}
			inner, ok := raw.(interface{ NetConn() net.Conn })
			if !ok {
				break
			}
			raw = inner.NetConn()
		}
		if afterConnect != nil {
			return afterConnect(ctx, conn)
		}
		return nil
	}
	return t
}

func (t *dialTracker) settle(tc *trackedConn) {
	t.mu.Lock()
	delete(t.pending, tc)
	t.mu.Unlock()
}

// abort closes the connections that are still connecting and makes later
// dials fail. It is safe to call more than once and on a nil tracker.
func (t *dialTracker) abort() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.aborted = true
	t.cancelAbort()
	pending := t.pending
	t.pending = make(map[*trackedConn]struct{})
	t.mu.Unlock()
	for tc := range pending {
		_ = tc.Conn.Close()
	}
}

type trackedConn struct {
	net.Conn
	tracker *dialTracker
}

func (c *trackedConn) Close() error {
	c.tracker.settle(c)
	return c.Conn.Close()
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
	return inTx(ctx, fixedContext(ctx), func(ctx context.Context) (pgx.Tx, error) {
		return d.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	}, poolXIDStatus(d.Pool), fn)
}

// InTxWithContexts begins a transaction under beginCtx and ends it under
// endCtx. The callback chooses the context for each statement.
func InTxWithContexts(beginCtx, endCtx context.Context, begin func(context.Context) (pgx.Tx, error), fn func(pgx.Tx) error) error {
	return inTx(beginCtx, fixedContext(endCtx), begin, nil, fn)
}

// InTxEndingUnder is InTxWithContexts for a transaction whose end context
// depends on what fn did. It calls end when it commits or rolls back the
// transaction, so end sees the state that fn left.
func InTxEndingUnder(beginCtx context.Context, end func() context.Context, begin func(context.Context) (pgx.Tx, error), fn func(pgx.Tx) error) error {
	return inTx(beginCtx, end, begin, nil, fn)
}

// fixedContext returns an end function that always returns ctx.
func fixedContext(ctx context.Context) func() context.Context {
	return func() context.Context { return ctx }
}

// inTx is InTxEndingUnder with the function that settles an uncertain COMMIT
// (see AfterCommit); nil leaves such an outcome unknown.
func inTx(beginCtx context.Context, end func() context.Context, begin func(context.Context) (pgx.Tx, error), status xidStatusFunc, fn func(pgx.Tx) error) error {
	raw, err := begin(beginCtx)
	if err != nil {
		return err
	}
	tx := &commitTx{Tx: raw, status: status}
	defer func() { _ = tx.Rollback(end()) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(end())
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

// MigrateQuiescedV9 applies pending migrations after the operator confirms that
// all predecessor processes and their transactions have drained.
func (d *DB) MigrateQuiescedV9(ctx context.Context, logger *slog.Logger) error {
	return d.migrate(ctx, logger, 0, true)
}

// MigrateUpTo applies the embedded migrations that the database has not
// applied yet, up to and including maxVersion; 0 means all of them. Upgrade
// tests use it to build a database at an older schema version and then
// apply the later migrations through the normal runner.
func (d *DB) MigrateUpTo(ctx context.Context, logger *slog.Logger, maxVersion int64) error {
	return d.migrate(ctx, logger, maxVersion, false)
}

// migrationConnConfig returns a copy of config for the migration connections
// whose startup parameters hold exactly one time zone entry, set to UTC.
func migrationConnConfig(config *pgx.ConnConfig) *pgx.ConnConfig {
	config = config.Copy()
	// pgx preserves startup parameter names. PostgreSQL treats their case
	// variants as the same setting, so remove every variant before setting UTC.
	for name := range config.RuntimeParams {
		if strings.EqualFold(name, "timezone") {
			delete(config.RuntimeParams, name)
		}
	}
	config.RuntimeParams["timezone"] = migrationTimeZone
	return config
}

func (d *DB) migrate(ctx context.Context, logger *slog.Logger, maxVersion int64, quiesced bool) error {
	// The migration connections are separate from the pool, so the session
	// time zone does not change the sessions that serve requests. They use
	// the session endpoint, because goose holds a session advisory lock.
	connConfig := migrationConnConfig(d.sessionConfig())
	connector := driver.Connector(stdlib.GetConnector(*connConfig))
	if d.wrapMigrationConnector != nil {
		connector = d.wrapMigrationConnector(connector)
	}
	sqlDB := sql.OpenDB(connector)
	defer func() { _ = sqlDB.Close() }()

	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(migrationLockID))
	if err != nil {
		return fmt.Errorf("migration lock: %w", err)
	}
	// Bound the unlock so a stalled connection cannot block startup shutdown.
	locker = migratelock.Wrap(locker)
	checkV9 := maxVersion == 0 || maxVersion >= watchTransactionVersion
	var store database.Store
	if checkV9 {
		store, err = database.NewStore(goose.DialectPostgres, goose.DefaultTablename)
		if err != nil {
			return fmt.Errorf("load migration history store: %w", err)
		}
		locker = watchTransactionLocker{SessionLocker: locker, store: store, logger: logger, quiesced: quiesced}
	}
	// Goose reads the final schema version after the last commit and drops
	// every result when that read fails. Its structured log records each
	// commit as it happens, so observe those records instead of the results.
	applied := &appliedMigrationRecorder{}
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, Migrations(),
		goose.WithVerbose(true),
		goose.WithSlog(slog.New(applied)),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	if maxVersion == 0 {
		_, err = provider.Up(ctx)
	} else {
		_, err = provider.UpTo(ctx, maxVersion)
	}
	// Log every migration that this run committed, including those that Goose
	// did not return because a later step failed.
	for _, m := range applied.committed() {
		logger.Info("db_migration_applied",
			slog.Int64("version", m.version),
			slog.String("name", m.name),
			slog.Int64("duration_ms", m.duration.Milliseconds()))
	}
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	if checkV9 {
		// Forward-only history keeps an applied v9 record after Goose releases
		// the lock. Check the exact record, including when Up had no work.
		applied, err := watchTransactionApplied(ctx, store, sqlDB)
		if err != nil {
			return fmt.Errorf("verify migration v9: %w", err)
		}
		if !applied {
			return errors.New("migration v9 has no applied record")
		}
		if quiesced {
			logger.Info("db_quiesced_v9_upgrade_verified", slog.Int64("version", watchTransactionVersion))
		}
	}
	return nil
}

// committedMigration is a migration that Goose committed during one run.
type committedMigration struct {
	version  int64
	name     string
	duration time.Duration
}

// appliedMigrationRecorder is a slog.Handler that collects the "migration
// completed" records of Goose, which it emits right after each commit. It
// drops every other record.
type appliedMigrationRecorder struct {
	mu   sync.Mutex
	list []committedMigration
}

func (r *appliedMigrationRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *appliedMigrationRecorder) Handle(_ context.Context, rec slog.Record) error {
	if rec.Message != "migration completed" {
		return nil
	}
	var m committedMigration
	var up, ok bool
	rec.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "version":
			m.version, ok = a.Value.Int64(), true
		case "source":
			m.name = a.Value.String()
		case "duration_seconds":
			m.duration = time.Duration(a.Value.Float64() * float64(time.Second))
		case "direction":
			up = a.Value.String() == "up"
		}
		return true
	})
	if !ok || !up {
		return nil
	}
	r.mu.Lock()
	r.list = append(r.list, m)
	r.mu.Unlock()
	return nil
}

// WithAttrs and WithGroup return the recorder itself: Goose passes no
// handler-level attributes.
func (r *appliedMigrationRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *appliedMigrationRecorder) WithGroup(string) slog.Handler      { return r }

func (r *appliedMigrationRecorder) committed() []committedMigration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]committedMigration(nil), r.list...)
}

type watchTransactionLocker struct {
	lock.SessionLocker
	store    database.Store
	logger   *slog.Logger
	quiesced bool
}

func (l watchTransactionLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	if err := l.SessionLocker.SessionLock(ctx, conn); err != nil {
		return err
	}
	// Up and UpTo initialize the history during their unlocked pending check.
	// Check it here on the session that will apply the migrations, while it
	// holds the same advisory lock as every other SandRun migrator.
	if err := l.checkHistory(ctx, conn); err != nil {
		return errors.Join(err, l.SessionUnlock(ctx, conn))
	}
	return nil
}

func (l watchTransactionLocker) checkHistory(ctx context.Context, conn *sql.Conn) error {
	applied, err := watchTransactionApplied(ctx, l.store, conn)
	if err != nil {
		return fmt.Errorf("read migration v9 history: %w", err)
	}
	if applied {
		return nil
	}
	current, err := l.store.GetLatestVersion(ctx, conn)
	if err != nil {
		return fmt.Errorf("read database schema version: %w", err)
	}
	if current == 0 {
		return nil
	}
	if current >= watchTransactionVersion {
		return fmt.Errorf("database schema version %d has no applied record for migration v9", current)
	}
	if !l.quiesced {
		return fmt.Errorf("database schema version %d: %w", current, ErrQuiescedV9UpgradeRequired)
	}
	// The advisory lock excludes other migrators. Only the operator can
	// confirm that old application transactions cannot overlap the DDL.
	l.logger.Info("db_quiesced_v9_upgrade_confirmed", slog.Int64("current_version", current))
	return nil
}

func watchTransactionApplied(ctx context.Context, store database.Store, conn database.DBTxConn) (bool, error) {
	record, err := store.GetMigration(ctx, conn, watchTransactionVersion)
	if errors.Is(err, database.ErrVersionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return record.IsApplied, nil
}

// IsUniqueViolation reports whether err is a unique constraint violation.
func IsUniqueViolation(err error) bool { return pgerror.IsUniqueViolation(err) }

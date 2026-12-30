// SPDX-License-Identifier: FSL-1.1-ALv2

package migratelock

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/delinoio/mono/servers/internal/dbfixture"
)

// The Postgres-backed tests reuse the database URL variable that the CI
// go-test job already sets for the accounts-api tests, so they run in CI
// without a variable of their own. They skip when it is unset.
const testDatabaseEnvVar = "ACCOUNTS_TEST_DATABASE_URL"

// testLockID is the session advisory lock key of the synthetic locker. Each
// test uses its own generated database, and advisory locks are scoped to a
// database, so tests never contend for the key.
const testLockID int64 = 0x6d6c6b74 // "mlkt"

// releaseBudget bounds the observation of a lock release that the server
// performs on its own after a client closes a session, and releasePollInterval
// spaces the probes within it.
const (
	releaseBudget       = 10 * time.Second
	releasePollInterval = 20 * time.Millisecond
)

// probeCloseBudget bounds the clean close of a probe connection. The close
// sends PostgreSQL's termination message and can block on a stalled transport,
// and the query budget of the probe may already be spent by then, so the close
// gets a budget of its own.
const probeCloseBudget = 5 * time.Second

// pgLocker is a synthetic Goose session locker. SessionLock takes a real
// session advisory lock. SessionUnlock releases it unless unlockErr is set;
// then it returns that error and leaves the lock held on a live connection,
// which is how a failed unlock looks to the wrapper.
type pgLocker struct {
	unlockErr error
}

func (pgLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", testLockID)
	return err
}

func (l pgLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	if l.unlockErr != nil {
		return l.unlockErr
	}
	_, err := conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", testLockID)
	return err
}

// newPoolDB opens a database/sql handle over a pgx pool that holds a single
// connection, the way the servers run Goose without DIRECT_DATABASE_URL. With
// one connection, the pool must hand the same session out again unless the
// wrapper destroyed it.
func newPoolDB(t *testing.T) (*sql.DB, *pgxpool.Pool, string) {
	t.Helper()
	url := dbfixture.Fixture{EnvVar: testDatabaseEnvVar, NamePrefix: "migratelock_test_"}.NewEmptyURL(t)
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("parse test database URL failed")
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal("open pgx pool failed")
	}
	t.Cleanup(pool.Close)
	sqlDB := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB, pool, url
}

// dedicatedConn checks out the connection that a test locks on. The cleanup
// releases it when the test ends early: pool.Close waits for every checked-out
// connection, so a leaked one hangs the teardown. It runs before the cleanups of
// newPoolDB because it is registered after them. Tests still close the
// connection themselves where they assert on its release.
func dedicatedConn(t *testing.T, sqlDB *sql.DB) *sql.Conn {
	t.Helper()
	conn, err := sqlDB.Conn(t.Context())
	if err != nil {
		t.Fatalf("take dedicated connection: %v", err)
	}
	// Close reports sql.ErrConnDone when the test already released it.
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func backendPID(t *testing.T, conn *sql.Conn) int {
	t.Helper()
	var pid int
	if err := conn.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatalf("read backend pid: %v", err)
	}
	return pid
}

// closeProbe closes a probe connection within budget. A close that stalls ends
// when the budget does: pgx then closes the transport without waiting for the
// server, so the caller reaches its later assertions and registered cleanups.
// The budget starts from a context that ignores the cancellation of the test
// context, because a canceled test still has to release its probe. The close
// error is only logged: the probe has already reported its lock result, and a
// failed clean close does not change it.
func closeProbe(t *testing.T, conn interface{ Close(context.Context) error }, budget time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), budget)
	defer cancel()
	if err := conn.Close(ctx); err != nil {
		t.Logf("close probe connection: %v", err)
	}
}

// tryLockFromNewSession reports whether an independent connection can take the
// advisory lock right now, and releases it again.
func tryLockFromNewSession(t *testing.T, url string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	other, err := dbfixture.Connect(ctx, url)
	if err != nil {
		t.Fatal("connect independent session failed")
	}
	defer closeProbe(t, other, probeCloseBudget)
	var got bool
	if err := other.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", testLockID).Scan(&got); err != nil {
		t.Fatalf("try advisory lock: %v", err)
	}
	if got {
		if _, err := other.Exec(ctx, "SELECT pg_advisory_unlock($1)", testLockID); err != nil {
			t.Fatalf("release advisory lock: %v", err)
		}
	}
	return got
}

// waitForLockRelease probes until the lock is free or the budget ends, and
// reports whether it saw the lock free. Closing a PostgreSQL session does not
// wait for the backend to exit, so the first probe after a close can still find
// the lock held.
func waitForLockRelease(budget time.Duration, probe func() bool) bool {
	deadline := time.Now().Add(budget)
	for {
		if probe() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(releasePollInterval)
	}
}

func TestSessionUnlockFailureClosesPooledSession(t *testing.T) {
	t.Parallel()
	sqlDB, pool, url := newPoolDB(t)
	want := errors.New("simulated unlock failure")
	locker := Wrap(pgLocker{unlockErr: want})

	conn := dedicatedConn(t, sqlDB)
	if err := locker.SessionLock(t.Context(), conn); err != nil {
		t.Fatalf("SessionLock() = %v", err)
	}
	lockedPID := backendPID(t, conn)
	if tryLockFromNewSession(t, url) {
		t.Fatal("independent session took the lock while the session still held it")
	}

	// The synthetic unlock fails with a live, idle connection.
	err := locker.SessionUnlock(t.Context(), conn)
	if !errors.Is(err, want) {
		t.Fatalf("SessionUnlock() = %v, want the original unlock error", err)
	}
	// Discarding already released the connection, so Close reports it as done.
	if err := conn.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
		t.Fatalf("return connection to the database/sql pool: %v", err)
	}

	// The server frees the lock when it ends the discarded session, which can
	// happen shortly after the client closed it.
	if !waitForLockRelease(releaseBudget, func() bool { return tryLockFromNewSession(t, url) }) {
		t.Fatal("independent session could not take the lock after the failed unlock")
	}
	// The pgx pool must not hand the held session out again.
	reacquired, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatalf("acquire from pgx pool: %v", err)
	}
	defer reacquired.Release()
	if pid := int(reacquired.Conn().PgConn().PID()); pid == lockedPID {
		t.Fatalf("pgx pool reused backend session %d that held the lock", pid)
	}
}

func TestSessionUnlockSuccessKeepsSessionPooled(t *testing.T) {
	t.Parallel()
	sqlDB, pool, url := newPoolDB(t)
	locker := Wrap(pgLocker{})

	conn := dedicatedConn(t, sqlDB)
	if err := locker.SessionLock(t.Context(), conn); err != nil {
		t.Fatalf("SessionLock() = %v", err)
	}
	lockedPID := backendPID(t, conn)
	if err := locker.SessionUnlock(t.Context(), conn); err != nil {
		t.Fatalf("SessionUnlock() = %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("return connection to the database/sql pool: %v", err)
	}

	if !tryLockFromNewSession(t, url) {
		t.Fatal("independent session could not take the lock after a successful unlock")
	}
	// A successful unlock must not close the session: the pool keeps it.
	reacquired, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatalf("acquire from pgx pool: %v", err)
	}
	defer reacquired.Release()
	if pid := int(reacquired.Conn().PgConn().PID()); pid != lockedPID {
		t.Fatalf("pgx pool session = %d, want the reused session %d", pid, lockedPID)
	}
}

func TestSessionUnlockAfterParentCancelReleasesLockOnPooledSession(t *testing.T) {
	t.Parallel()
	sqlDB, _, url := newPoolDB(t)
	locker := Wrap(pgLocker{})

	conn := dedicatedConn(t, sqlDB)
	if err := locker.SessionLock(t.Context(), conn); err != nil {
		t.Fatalf("SessionLock() = %v", err)
	}
	parent, cancelParent := context.WithCancel(t.Context())
	cancelParent()
	if err := locker.SessionUnlock(parent, conn); err != nil {
		t.Fatalf("SessionUnlock() with a canceled parent = %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("return connection to the database/sql pool: %v", err)
	}
	if !tryLockFromNewSession(t, url) {
		t.Fatal("independent session could not take the lock after the detached unlock")
	}
}

func TestUpMigratesUnderTheGivenLockAndReleasesIt(t *testing.T) {
	t.Parallel()
	sqlDB, pool, url := newPoolDB(t)
	migrations := fstest.MapFS{"00001_create.sql": {Data: []byte("-- +goose Up\nCREATE TABLE migrated (id int);\n")}}

	// While another session holds the lock ID, Up waits and applies nothing.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	holder, err := dbfixture.Connect(ctx, url)
	if err != nil {
		t.Fatal("connect independent session failed")
	}
	defer closeProbe(t, holder, probeCloseBudget)
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock($1)", testLockID); err != nil {
		t.Fatalf("take advisory lock: %v", err)
	}
	blocked, cancelBlocked := context.WithTimeout(t.Context(), time.Second)
	defer cancelBlocked()
	if err := Up(blocked, sqlDB, migrations, testLockID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Up() while the lock is held = %v, want deadline exceeded", err)
	}
	var exists bool
	if err := holder.QueryRow(ctx, "SELECT to_regclass('migrated') IS NOT NULL").Scan(&exists); err != nil || exists {
		t.Fatalf("migrated table exists = %t, %v; want no migration while the lock is held", exists, err)
	}
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_unlock($1)", testLockID); err != nil {
		t.Fatalf("release advisory lock: %v", err)
	}

	// The second run has nothing to apply.
	for range 2 {
		if err := Up(t.Context(), sqlDB, migrations, testLockID); err != nil {
			t.Fatalf("Up() = %v", err)
		}
		if !tryLockFromNewSession(t, url) {
			t.Fatal("independent session could not take the lock after Up")
		}
	}
	if _, err := pool.Exec(t.Context(), "INSERT INTO migrated VALUES (1)"); err != nil {
		t.Fatalf("use migrated table: %v", err)
	}
}

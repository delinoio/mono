// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const postgresTestEnvVar = "DBFIXTURE_TEST_DATABASE_URL"

func databaseExists(t *testing.T, conn *pgx.Conn, name string) bool {
	t.Helper()
	exists, err := queryDatabaseExists(t.Context(), conn, name)
	if err != nil {
		t.Fatalf("check database existence: %v", err)
	}
	return exists
}

// queryDatabaseExists reads pg_database by the exact database name and returns
// the query error to the caller, so that a test can choose its own context.
func queryDatabaseExists(ctx context.Context, conn *pgx.Conn, name string) (bool, error) {
	var exists bool
	err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists)
	return exists, err
}

// dropLeakedDatabase is the leak guard of a Postgres-backed test. It drops the
// database when the normal cleanup left it behind, on a bounded context, and
// logs a failure instead of failing the test.
func dropLeakedDatabase(t *testing.T, conn *pgx.Conn, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
		t.Logf("leak guard could not drop database %s", name)
	}
}

// waitsForSession reports whether a session is queued for an advisory lock that
// the session with the backend pid blocks. Only a cleanup of the same database
// asks for that creator's lock, so other tests cannot satisfy it.
func waitsForSession(ctx context.Context, t *testing.T, conn *pgx.Conn, pid uint32) bool {
	t.Helper()
	var waiting bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND $1::int = ANY(pg_blocking_pids(pid)))", int32(pid)).Scan(&waiting); err != nil {
		t.Fatalf("check for a waiting session: %v", err)
	}
	return waiting
}

// TestPostgresLeakGuardDropsLeftoverDatabase proves that the leak guard drops
// a database that the normal cleanup left behind, using a session that is
// still open.
func TestPostgresLeakGuardDropsLeftoverDatabase(t *testing.T) {
	t.Parallel()
	admin := os.Getenv(postgresTestEnvVar)
	if admin == "" {
		t.Skipf("%s is not set; skipping a Postgres-backed test", postgresTestEnvVar)
	}
	var suffix [nameRandomBytes]byte
	_, _ = rand.Read(suffix[:])
	name := "dbfixture_guard_" + hex.EncodeToString(suffix[:])

	ctx, cancel := context.WithTimeout(t.Context(), setupTimeout)
	defer cancel()
	observer, err := Connect(ctx, admin)
	if err != nil {
		t.Fatal("connect observer session failed")
	}
	t.Cleanup(func() { _ = observer.Close(context.Background()) })
	t.Cleanup(func() { dropLeakedDatabase(t, observer, name) })

	if _, err := observer.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal("create database failed")
	}
	dropLeakedDatabase(t, observer, name)
	if databaseExists(t, observer, name) {
		t.Fatal("leak guard left the database behind")
	}
}

// TestPostgresCleanupWaitsForCreatorSession proves the barrier against a real
// server: the cleanup of an ambiguous create blocks while the creator session
// is alive, and drops the database that the creator commits meanwhile.
func TestPostgresCleanupWaitsForCreatorSession(t *testing.T) {
	t.Parallel()
	admin := os.Getenv(postgresTestEnvVar)
	if admin == "" {
		t.Skipf("%s is not set; skipping a Postgres-backed test", postgresTestEnvVar)
	}
	var suffix [nameRandomBytes]byte
	_, _ = rand.Read(suffix[:])
	name := "dbfixture_barrier_" + hex.EncodeToString(suffix[:])

	ctx, cancel := context.WithTimeout(t.Context(), setupTimeout)
	defer cancel()
	creator, err := Connect(ctx, admin)
	if err != nil {
		t.Fatal("connect creator session failed")
	}
	creatorOpen := true
	defer func() {
		if creatorOpen {
			_ = creator.Close(context.Background())
		}
	}()
	observer, err := Connect(ctx, admin)
	if err != nil {
		t.Fatal("connect observer session failed")
	}
	// Cleanups run last-in first-out: the leak guard below runs while the
	// observer session is still open, and this registration closes it after.
	t.Cleanup(func() { _ = observer.Close(context.Background()) })
	done := make(chan struct{})
	cleanupStarted := false
	t.Cleanup(func() {
		if cleanupStarted {
			// A Fatal can return while the background cleanup still runs. Wait
			// for it (bounded) so the guard does not race its drop.
			select {
			case <-done:
			case <-time.After(cleanupTimeout):
			}
		}
		dropLeakedDatabase(t, observer, name)
	})

	if _, err := creator.Exec(ctx, creatorLockSQL(name)); err != nil {
		t.Fatal("take creator lock failed")
	}

	reporter := &cleanupRecorder{}
	cleanupStarted = true
	go func() {
		defer close(done)
		dropDatabase(reporter, name, true, func(ctx context.Context) (adminConn, error) {
			return Connect(ctx, admin)
		})
	}()

	// Release the creator only after the server shows the cleanup session in
	// the lock queue: a cleanup that starts late proves nothing.
	creatorPID := creator.PgConn().PID()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for !waitsForSession(ctx, t, observer, creatorPID) {
		select {
		case <-done:
			t.Fatalf("cleanup finished without waiting for the creator session: %q", reporter.messages)
		case <-poll.C:
		}
	}

	// The create commits after the cleanup started waiting.
	if _, err := creator.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal("create database failed")
	}
	if !databaseExists(t, observer, name) {
		t.Fatal("database is missing after the create")
	}
	// The cleanup must still wait now that the database exists.
	if !waitsForSession(ctx, t, observer, creatorPID) {
		t.Fatal("cleanup stopped waiting before the creator session ended")
	}
	select {
	case <-done:
		t.Fatal("cleanup finished before the creator session ended")
	default:
	}

	creatorOpen = false
	_ = creator.Close(ctx)
	select {
	case <-done:
	case <-time.After(cleanupTimeout):
		t.Fatal("cleanup did not finish after the creator session ended")
	}
	if len(reporter.messages) != 0 {
		t.Fatalf("unexpected cleanup messages: %q", reporter.messages)
	}
	if databaseExists(t, observer, name) {
		t.Fatal("database leaked after the cleanup")
	}
}

// TestPostgresFixtureCreatesAndDropsDatabase covers the unchanged success path
// against a real server. A parent-owned observer session on the admin URL
// reads pg_database, so the final check does not depend on whether a new
// connection to the generated database fails.
func TestPostgresFixtureCreatesAndDropsDatabase(t *testing.T) {
	f := Fixture{EnvVar: postgresTestEnvVar, NamePrefix: "dbfixture_ok_"}
	admin := f.AdminURL(t) // Skips without a server.

	// Parse the pool options without sending them as Postgres session settings.
	cfg, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatalf("parse %s: invalid database configuration", postgresTestEnvVar)
	}
	connectCtx, cancelConnect := context.WithTimeout(t.Context(), setupTimeout)
	defer cancelConnect()
	observer, err := pgx.ConnectConfig(connectCtx, cfg.ConnConfig)
	if err != nil {
		t.Fatal("connect observer session failed")
	}
	// Cleanups run last-in first-out: the leak guard below runs while the
	// observer session is still open, and this registration closes it after.
	t.Cleanup(func() { _ = observer.Close(context.Background()) })
	var name string
	t.Cleanup(func() {
		if name != "" {
			dropLeakedDatabase(t, observer, name)
		}
	})

	ok := t.Run("fixture", func(t *testing.T) {
		child := f.NewEmptyURL(t)
		conn, err := Connect(t.Context(), child)
		if err != nil {
			t.Fatal("connect to generated database failed")
		}
		defer func() { _ = conn.Close(t.Context()) }()
		var current string
		if err := conn.QueryRow(t.Context(), "SELECT current_database()").Scan(&current); err != nil {
			t.Fatalf("read the generated database name: %v", err)
		}
		name = current
		exists, err := queryDatabaseExists(t.Context(), observer, name)
		if err != nil {
			t.Fatalf("observer could not look up the generated database: %v", err)
		}
		if !exists {
			t.Fatal("observer does not see the generated database while the test runs")
		}
	})
	if !ok {
		t.Fatal("fixture subtest failed")
	}
	if name == "" {
		t.Fatal("fixture subtest did not report the generated database name")
	}

	// The subtest cleanup has returned. Use a fresh context: the context of the
	// parent test is still valid, but the check must not depend on it.
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	exists, err := queryDatabaseExists(ctx, observer, name)
	if err != nil {
		t.Fatalf("observer could not look up the generated database after the test cleanup: %v", err)
	}
	if exists {
		t.Fatal("generated database is still listed in pg_database after the test cleanup")
	}
}

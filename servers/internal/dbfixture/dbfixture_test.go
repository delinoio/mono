// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const cleanupFixtureName = "fixture_test_0011223344556677"

var cleanupDriverError = errors.New("driver error for postgres://fixture:fake-password@db.example.test/postgres")

type cleanupRecorder struct {
	messages []string
}

func (*cleanupRecorder) Helper() {}

func (r *cleanupRecorder) Errorf(format string, args ...any) {
	r.messages = append(r.messages, fmt.Sprintf(format, args...))
}

type fakeAdminConn struct {
	execErr     error
	onExec      func()
	statements  []string
	hasDeadline bool
	closed      bool
}

func (c *fakeAdminConn) Exec(ctx context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	c.statements = append(c.statements, sql)
	_, c.hasDeadline = ctx.Deadline()
	if c.onExec != nil {
		c.onExec()
	}
	return pgconn.CommandTag{}, c.execErr
}

func (c *fakeAdminConn) Close(context.Context) error {
	c.closed = true
	return nil
}

type beforeSendError struct{}

func (beforeSendError) Error() string     { return "query was never sent" }
func (beforeSendError) SafeToRetry() bool { return true }

func TestCreateDatabaseCleanup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		err         error
		created     bool
		collision   bool
		wantCleanup bool
		wantWait    bool
		wantCreate  bool
		// raced makes the free-name check miss a database that appears before the create.
		raced bool
	}{
		{name: "success", created: true, wantCleanup: true, wantCreate: true},
		{name: "lost reply", err: io.EOF, created: true, wantCleanup: true, wantWait: true, wantCreate: true},
		{
			name:       "duplicate database",
			err:        &pgconn.PgError{SeverityUnlocalized: "ERROR", Code: "42P04"},
			collision:  true,
			wantCreate: true,
			raced:      true,
		},
		{
			name:       "permission denied",
			err:        &pgconn.PgError{SeverityUnlocalized: "ERROR", Code: "42501"},
			wantCreate: true,
		},
		{name: "before send", err: beforeSendError{}, wantCreate: true},
		{
			name:        "session terminated",
			err:         &pgconn.PgError{SeverityUnlocalized: "FATAL", Code: "57P01"},
			wantCleanup: true,
			wantWait:    true,
			wantCreate:  true,
		},
		{
			// The free-name check finds the database, so the create is never sent
			// and the lost reply of a create cannot hide a database of someone else.
			name:      "existing name with lost duplicate reply",
			err:       io.EOF,
			collision: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := map[string]bool{"unrelated_database": true}
			if tc.collision {
				catalog[cleanupFixtureName] = true
			}
			createConn := &fakeAdminConn{execErr: tc.err}
			if tc.created {
				createConn.onExec = func() { catalog[cleanupFixtureName] = true }
			}
			dropConn := &fakeAdminConn{onExec: func() { delete(catalog, cleanupFixtureName) }}
			connects := 0
			var createErr error
			// events observes the creator lock, the catalog lookup and the create in
			// one sequence, because the lookup must run while the lock is held.
			var events []string
			t.Run("create", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				createErr = createDatabase(cleanupFixtureName, func(sql string) error {
					if sql == creatorLockSQL(cleanupFixtureName) {
						events = append(events, "lock")
						createConn.statements = append(createConn.statements, sql)
						return nil
					}
					events = append(events, "create")
					_, err := createConn.Exec(ctx, sql)
					return err
				}, func() (bool, error) {
					events = append(events, "lookup")
					return catalog[cleanupFixtureName] && !tc.raced, nil
				}, func(waitForCreator bool) {
					t.Cleanup(func() {
						dropDatabase(t, cleanupFixtureName, waitForCreator, func(ctx context.Context) (adminConn, error) {
							connects++
							if ctx.Err() != nil {
								t.Errorf("cleanup began with a canceled context: %v", ctx.Err())
							}
							return dropConn, nil
						})
					})
				})
				wantErr := tc.err
				if !tc.wantCreate {
					wantErr = errDatabaseExists
				}
				if !errors.Is(createErr, wantErr) {
					t.Errorf("create error = %v, want %v", createErr, wantErr)
				}
				want := []string{creatorLockSQL(cleanupFixtureName)}
				wantEvents := []string{"lock", "lookup"}
				if tc.wantCreate {
					want = append(want, "CREATE DATABASE "+cleanupFixtureName)
					wantEvents = append(wantEvents, "create")
				}
				if !slices.Equal(createConn.statements, want) {
					t.Errorf("create statements = %q, want %q", createConn.statements, want)
				}
				if !slices.Equal(events, wantEvents) {
					t.Errorf("create events = %q, want %q", events, wantEvents)
				}
			})
			if tc.wantCleanup {
				var want []string
				if tc.wantWait {
					want = append(want, creatorLockSQL(cleanupFixtureName))
				}
				want = append(want, "DROP DATABASE IF EXISTS "+cleanupFixtureName+" WITH (FORCE)")
				if connects != 1 || !dropConn.closed || !dropConn.hasDeadline || !slices.Equal(dropConn.statements, want) {
					t.Errorf("cleanup connects = %d, closed = %t, deadline = %t, SQL = %q", connects, dropConn.closed, dropConn.hasDeadline, dropConn.statements)
				}
			} else if connects != 0 {
				t.Errorf("unexpected cleanup connections: %d", connects)
			}
			if !catalog["unrelated_database"] || catalog[cleanupFixtureName] != tc.collision {
				t.Errorf("unexpected final catalog: %v", catalog)
			}
		})
	}
}

// creatorBarrier models the advisory lock: the creator session holds it until
// release, and a waiter proceeds only after that or when its context ends.
type creatorBarrier struct {
	released chan struct{}
}

type barrierConn struct {
	fakeAdminConn
	barrier *creatorBarrier
	waited  chan struct{}
}

func (c *barrierConn) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if sql == creatorLockSQL(cleanupFixtureName) {
		c.statements = append(c.statements, sql)
		close(c.waited)
		select {
		case <-c.barrier.released:
			return pgconn.CommandTag{}, nil
		case <-ctx.Done():
			return pgconn.CommandTag{}, fmt.Errorf("%w: postgres://fixture:fake-password@db.example.test/postgres", ctx.Err())
		}
	}
	return c.fakeAdminConn.Exec(ctx, sql, args...)
}

func TestDropDatabaseWaitsForCreatorBeforeDropping(t *testing.T) {
	t.Parallel()
	catalog := map[string]bool{}
	barrier := &creatorBarrier{released: make(chan struct{})}
	conn := &barrierConn{
		fakeAdminConn: fakeAdminConn{onExec: func() { delete(catalog, cleanupFixtureName) }},
		barrier:       barrier,
		waited:        make(chan struct{}),
	}
	reporter := &cleanupRecorder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		dropDatabase(reporter, cleanupFixtureName, true, func(context.Context) (adminConn, error) {
			return conn, nil
		})
	}()

	select {
	case <-conn.waited:
	case <-done:
		t.Fatal("cleanup finished without waiting for the creator session")
	}
	select {
	case <-done:
		t.Fatal("cleanup finished before the creator session released the barrier")
	case <-time.After(50 * time.Millisecond):
	}
	// The create commits after the cleanup started waiting; the drop must see it.
	catalog[cleanupFixtureName] = true
	close(barrier.released)
	<-done

	if catalog[cleanupFixtureName] {
		t.Fatal("database committed by the creator was not dropped")
	}
	if len(reporter.messages) != 0 {
		t.Fatalf("unexpected cleanup messages: %q", reporter.messages)
	}
	want := []string{creatorLockSQL(cleanupFixtureName), "DROP DATABASE IF EXISTS " + cleanupFixtureName + " WITH (FORCE)"}
	if !slices.Equal(conn.statements, want) {
		t.Fatalf("cleanup statements = %q, want %q", conn.statements, want)
	}
	if !conn.closed {
		t.Fatal("admin connection stayed open")
	}
}

func TestDropDatabaseReportsExpiredCreatorWait(t *testing.T) {
	t.Parallel()
	barrier := &creatorBarrier{released: make(chan struct{})}
	conn := &barrierConn{barrier: barrier, waited: make(chan struct{})}
	reporter := &cleanupRecorder{}
	started := time.Now()
	dropDatabaseWithin(reporter, cleanupFixtureName, true, 50*time.Millisecond, func(context.Context) (adminConn, error) {
		return conn, nil
	})

	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("cleanup outlived its budget: %s", elapsed)
	}
	want := []string{"dbtest: wait for the creator of test database " + cleanupFixtureName + " failed"}
	if !slices.Equal(reporter.messages, want) {
		t.Fatalf("cleanup messages = %q, want %q", reporter.messages, want)
	}
	for _, message := range reporter.messages {
		if strings.Contains(message, "fake-password") || strings.Contains(message, "db.example.test") {
			t.Fatalf("cleanup message leaks connection details: %q", message)
		}
	}
	if slices.ContainsFunc(conn.statements, func(sql string) bool { return strings.HasPrefix(sql, "DROP") }) {
		t.Fatalf("cleanup dropped without owning the creator barrier: %q", conn.statements)
	}
	if !conn.closed {
		t.Fatal("admin connection stayed open after the wait expired")
	}
}

func TestCreateDatabaseReportsFreeNameCheckFailure(t *testing.T) {
	t.Parallel()
	var statements, events []string
	err := createDatabase(cleanupFixtureName, func(sql string) error {
		events = append(events, "lock")
		statements = append(statements, sql)
		return nil
	}, func() (bool, error) {
		events = append(events, "lookup")
		return false, cleanupDriverError
	}, func(bool) {
		t.Error("no cleanup may be registered when the create was never sent")
	})
	if !errors.Is(err, cleanupDriverError) {
		t.Fatalf("create error = %v, want %v", err, cleanupDriverError)
	}
	if want := []string{creatorLockSQL(cleanupFixtureName)}; !slices.Equal(statements, want) {
		t.Fatalf("create statements = %q, want %q", statements, want)
	}
	if want := []string{"lock", "lookup"}; !slices.Equal(events, want) {
		t.Fatalf("create events = %q, want %q", events, want)
	}
}

func TestDropDatabaseReportsConnectFailure(t *testing.T) {
	t.Parallel()
	reporter := &cleanupRecorder{}
	dropDatabase(reporter, cleanupFixtureName, false, func(context.Context) (adminConn, error) {
		return nil, cleanupDriverError
	})

	want := []string{"dbtest: connect to drop test database " + cleanupFixtureName + " failed"}
	if !slices.Equal(reporter.messages, want) {
		t.Fatalf("cleanup messages = %q, want %q", reporter.messages, want)
	}
}

func TestDropDatabaseReportsDropFailure(t *testing.T) {
	t.Parallel()
	reporter := &cleanupRecorder{}
	conn := &fakeAdminConn{execErr: cleanupDriverError}
	dropDatabase(reporter, cleanupFixtureName, false, func(context.Context) (adminConn, error) {
		return conn, nil
	})

	want := []string{"dbtest: drop test database " + cleanupFixtureName + " failed"}
	if !slices.Equal(reporter.messages, want) {
		t.Fatalf("cleanup messages = %q, want %q", reporter.messages, want)
	}
	if !conn.closed {
		t.Fatal("admin connection stayed open after the drop failed")
	}
}

func TestDropDatabaseSuccessDropsOnlyTheGeneratedDatabase(t *testing.T) {
	t.Parallel()
	reporter := &cleanupRecorder{}
	conn := &fakeAdminConn{}
	dropDatabase(reporter, cleanupFixtureName, false, func(context.Context) (adminConn, error) {
		return conn, nil
	})

	if len(reporter.messages) != 0 {
		t.Fatalf("unexpected cleanup messages: %q", reporter.messages)
	}
	want := []string{"DROP DATABASE IF EXISTS " + cleanupFixtureName + " WITH (FORCE)"}
	if !slices.Equal(conn.statements, want) {
		t.Fatalf("cleanup statements = %q, want %q", conn.statements, want)
	}
	if !conn.closed {
		t.Fatal("admin connection stayed open after the drop")
	}
	if !conn.hasDeadline {
		t.Fatal("cleanup context has no deadline")
	}
}

func TestRedact(t *testing.T) {
	t.Parallel()
	const (
		admin    = "postgres://fixture:fake%2Fpassword@db.example.test/postgres"
		child    = "postgres://fixture:fake%2Fpassword@db.example.test/fixture_test_0011223344556677"
		password = "fake/password"
	)
	err := fmt.Errorf("connect from %s to %s failed: password %s rejected", admin, child, password)
	got := redact(err, password, admin, child)
	const want = "connect from <redacted-url> to <redacted-url> failed: password <redacted> rejected"
	if got != want {
		t.Error("redact did not retain the diagnostic with the URLs and password removed")
	}
}

func TestNewURLRejectsInvalidConfig(t *testing.T) {
	f := Fixture{EnvVar: "DBFIXTURE_TEST_URL", NamePrefix: "fixture_test_"}
	t.Setenv(f.EnvVar, "postgres://fixture:fake-password@db.example.test/postgres?pool_max_conns=invalid")
	requireAbort(t, "fatal: parse DBFIXTURE_TEST_URL: invalid database configuration", func(tb testing.TB) {
		f.NewURL(tb)
	})
}

func TestNewURLRejectsInvalidPrefix(t *testing.T) {
	t.Parallel()
	for _, prefix := range []string{"Bad-Prefix", "fixture;_", "fixture", strings.Repeat("a", maxPrefixLength) + "_"} {
		t.Run(prefix, func(t *testing.T) {
			f := Fixture{NamePrefix: prefix}
			requireAbort(t, "fatal: dbtest: invalid test database name prefix", func(tb testing.TB) {
				f.NewURL(tb)
			})
		})
	}
}

func TestNewURLRejectsInvalidTemplateKey(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"Bad-Key", "key;", strings.Repeat("a", 17)} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			f := Fixture{
				EnvVar: "DBFIXTURE_TEST_URL", NamePrefix: "fixture_test_", TemplateKey: key,
				Migrate: func(context.Context, string, int64) error { return nil },
			}
			requireAbort(t, "fatal: dbtest: invalid test database template key", func(tb testing.TB) {
				f.NewURL(tb)
			})
		})
	}
}

func TestNewURLSkipsWhenAdminURLIsUnset(t *testing.T) {
	f := Fixture{EnvVar: "DBFIXTURE_TEST_URL", NamePrefix: "fixture_test_"}
	t.Setenv(f.EnvVar, "")
	requireAbort(t, "skip: DBFIXTURE_TEST_URL is not set; skipping a Postgres-backed test", func(tb testing.TB) {
		f.NewURL(tb)
	})
}

// TestChildURLKeepsPassfileAuthentication covers an admin URL without a
// password whose password pgx resolves from a passfile scoped to the admin
// database.
// Not parallel: t.Setenv forbids t.Parallel.
func TestChildURLKeepsPassfileAuthentication(t *testing.T) {
	const (
		secret = "fake-admin-secret"
		admin  = "postgres://fixture@127.0.0.1:5433/postgres?application_name=fixture%20app&sslmode=disable"
	)
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", "")
	t.Setenv("PGPASSWORD", "")
	passfile := filepath.Join(t.TempDir(), "admin-pgpass")
	if err := os.WriteFile(passfile, []byte("127.0.0.1:5433:postgres:fixture:"+secret+"\n*:*:*:*:fake-wildcard-secret\n"), 0o600); err != nil {
		t.Fatal("write the admin passfile failed")
	}
	t.Setenv("PGPASSFILE", passfile)

	adminCfg, err := pgxpool.ParseConfig(admin)
	if err != nil || adminCfg.ConnConfig.Password != secret {
		t.Fatal("the admin URL does not resolve the passfile password")
	}
	child := childURL(t, "DBFIXTURE_TEST_URL", admin, cleanupFixtureName)
	childCfg, err := pgxpool.ParseConfig(child)
	if err != nil {
		t.Fatal("the child URL is not a valid PostgreSQL URL")
	}
	conn := childCfg.ConnConfig
	if conn.Password != secret || conn.User != "fixture" || conn.Database != cleanupFixtureName ||
		conn.Host != "127.0.0.1" || conn.Port != 5433 || conn.RuntimeParams["application_name"] != "fixture app" {
		t.Error("the child URL does not authenticate like the admin URL against the generated database")
	}
	if strings.Contains(child, secret) {
		t.Error("the child URL contains the password")
	}
}

type abortRecorder struct {
	testing.TB
}

func (r abortRecorder) Fatal(args ...any) {
	panic("fatal: " + fmt.Sprint(args...))
}

func (r abortRecorder) Fatalf(format string, args ...any) {
	panic("fatal: " + fmt.Sprintf(format, args...))
}

func (r abortRecorder) Skipf(format string, args ...any) {
	panic("skip: " + fmt.Sprintf(format, args...))
}

func requireAbort(t *testing.T, want string, call func(testing.TB)) {
	t.Helper()
	defer func() {
		if got := recover(); got != want {
			t.Errorf("fixture did not stop with %q", want)
		}
	}()
	call(abortRecorder{TB: t})
}

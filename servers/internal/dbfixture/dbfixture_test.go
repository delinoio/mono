// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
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
	}{
		{name: "success", created: true, wantCleanup: true},
		{name: "lost reply", err: io.EOF, created: true, wantCleanup: true},
		{
			name:      "duplicate database",
			err:       &pgconn.PgError{SeverityUnlocalized: "ERROR", Code: "42P04"},
			collision: true,
		},
		{
			name: "permission denied",
			err:  &pgconn.PgError{SeverityUnlocalized: "ERROR", Code: "42501"},
		},
		{name: "before send", err: beforeSendError{}},
		{
			name:        "session terminated",
			err:         &pgconn.PgError{SeverityUnlocalized: "FATAL", Code: "57P01"},
			wantCleanup: true,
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
			t.Run("create", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				err := createDatabase(cleanupFixtureName, func(sql string) error {
					_, err := createConn.Exec(ctx, sql)
					return err
				}, func() {
					t.Cleanup(func() {
						dropDatabase(t, cleanupFixtureName, func(ctx context.Context) (adminConn, error) {
							connects++
							if ctx.Err() != nil {
								t.Errorf("cleanup began with a canceled context: %v", ctx.Err())
							}
							return dropConn, nil
						})
					})
				})
				if !errors.Is(err, tc.err) {
					t.Errorf("create error = %v, want %v", err, tc.err)
				}
				want := []string{"CREATE DATABASE " + cleanupFixtureName}
				if !slices.Equal(createConn.statements, want) {
					t.Errorf("create statements = %q, want %q", createConn.statements, want)
				}
			})
			if tc.wantCleanup {
				want := []string{"DROP DATABASE IF EXISTS " + cleanupFixtureName + " WITH (FORCE)"}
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

func TestDropDatabaseReportsConnectFailure(t *testing.T) {
	t.Parallel()
	reporter := &cleanupRecorder{}
	dropDatabase(reporter, cleanupFixtureName, func(context.Context) (adminConn, error) {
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
	dropDatabase(reporter, cleanupFixtureName, func(context.Context) (adminConn, error) {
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
	dropDatabase(reporter, cleanupFixtureName, func(context.Context) (adminConn, error) {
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

func TestNewURLSkipsWhenAdminURLIsUnset(t *testing.T) {
	f := Fixture{EnvVar: "DBFIXTURE_TEST_URL", NamePrefix: "fixture_test_"}
	t.Setenv(f.EnvVar, "")
	requireAbort(t, "skip: DBFIXTURE_TEST_URL is not set; skipping a Postgres-backed test", func(tb testing.TB) {
		f.NewURL(tb)
	})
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

// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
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

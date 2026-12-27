// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/jackc/pgx/v5/pgconn"
)

// multiError mimics go.uber.org/multierr, which goose uses to append cleanup
// errors to the migration error.
type multiError []error

func (m multiError) Error() string   { return "multiple errors" }
func (m multiError) Unwrap() []error { return m }

func canceledContext(cause error) context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	return ctx
}

func TestMigrationStoppedByShutdown(t *testing.T) {
	t.Parallel()

	signalCause := errors.New("signal: terminated")
	unlockErr := errors.New("unlock failed")
	live, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	deadline, stopDeadline := context.WithTimeout(context.Background(), 0)
	t.Cleanup(stopDeadline)

	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"nil error", canceledContext(nil), nil, false},
		{"context not canceled", live, context.Canceled, false},
		{"deadline context", deadline, context.DeadlineExceeded, false},
		{"plain cancellation", canceledContext(nil), context.Canceled, true},
		{"wrapped cancellation", canceledContext(nil), fmt.Errorf("apply migrations: %w", context.Canceled), true},
		{"cause only", canceledContext(signalCause), fmt.Errorf("apply migrations: %w", signalCause), true},
		{"cancellation and cause", canceledContext(signalCause), errors.Join(context.Canceled, signalCause), true},
		{"join with cleanup error", canceledContext(nil), errors.Join(context.Canceled, unlockErr), false},
		{"multierr with cleanup error", canceledContext(nil), fmt.Errorf("apply migrations: %w", multiError{context.Canceled, unlockErr}), false},
		{"nested cleanup error", canceledContext(signalCause), multiError{signalCause, fmt.Errorf("close: %w", multiError{context.Canceled, unlockErr})}, false},
		{"cleanup deadline", canceledContext(nil), multiError{context.Canceled, context.DeadlineExceeded}, false},
		{"unrelated error", canceledContext(nil), unlockErr, false},
		{"empty multi error", canceledContext(nil), multiError{}, false},
		{"cause with the last lock-busy error", canceledContext(signalCause), fmt.Errorf("apply migrations: failed to initialize: %w", fmt.Errorf("%w: last error: %w", signalCause, errors.New("failed to acquire lock"))), true},
		{"lock-busy error without a shutdown leaf", canceledContext(signalCause), fmt.Errorf("apply migrations: %w", errors.New("failed to acquire lock")), false},
		{"cancellation with the teardown of the canceled transaction", canceledContext(nil), fmt.Errorf("apply migrations: %w", multiError{
			fmt.Errorf("partial migration error (type:sql,version:6): %w", multiError{context.Canceled, sql.ErrTxDone}),
			fmt.Errorf("reset migration isolation: %w", driver.ErrBadConn),
			fmt.Errorf("discard migration lock connection: %w", sql.ErrConnDone),
			fmt.Errorf("close migration lock session: %w", pgconn.ErrConnClosed),
		}), true},
		{"teardown leaves without a cancellation", canceledContext(nil), multiError{sql.ErrTxDone, driver.ErrBadConn}, false},
		{"teardown leaf of a context that was not canceled", live, multiError{context.Canceled, sql.ErrTxDone}, false},
		{"teardown leaves and an independent cleanup error", canceledContext(nil), multiError{context.Canceled, sql.ErrTxDone, unlockErr}, false},
		{"lock-busy error and cleanup error", canceledContext(signalCause), fmt.Errorf("%w: last error: %w", signalCause, multiError{errors.New("failed to acquire lock"), unlockErr}), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := migrationStoppedByShutdown(tc.ctx, tc.err); got != tc.want {
				t.Fatalf("migrationStoppedByShutdown() = %v, want %v for %v", got, tc.want, tc.err)
			}
		})
	}
}

func TestMigrationStoppedByShutdownKeepsCleanupError(t *testing.T) {
	t.Parallel()

	unlockErr := errors.New("unlock failed")
	err := fmt.Errorf("apply migrations: %w", errors.Join(context.Canceled, unlockErr))
	if migrationStoppedByShutdown(canceledContext(nil), err) {
		t.Fatal("cleanup error was treated as a clean shutdown")
	}
	if !errors.Is(err, unlockErr) {
		t.Fatal("cleanup error is not reachable from the returned error")
	}
}

// TestMigrationStoppedByShutdownAcceptsCanceledDial checks the error of a
// migration connection that the signal cancels while the TCP dial is still
// pending or has not started. net reports it as an error value that matches
// context.Canceled through its Is method only, so the leaf check has to
// accept it. The migration reaches this state in the real process whenever
// the signal lands between the first background preconnect and the end of
// the migration dial.
func TestMigrationStoppedByShutdownAcceptsCanceledDial(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(nil)
	_, dialErr := (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:1")
	if dialErr == nil {
		t.Fatal("dial with a canceled context succeeded")
	}
	if dialErr == context.Canceled || !errors.Is(dialErr, context.Canceled) {
		t.Fatalf("dial error %T %q: want a value that matches context.Canceled only through errors.Is", dialErr, dialErr)
	}
	wrapped := fmt.Errorf("apply migrations: failed to initialize: %w", dialErr)
	if !migrationStoppedByShutdown(ctx, wrapped) {
		t.Fatalf("canceled dial %q was not treated as a clean shutdown", wrapped)
	}
	withCleanup := fmt.Errorf("apply migrations: %w", multiError{dialErr, errors.New("unlock failed")})
	if migrationStoppedByShutdown(ctx, withCleanup) {
		t.Fatal("cleanup error next to a canceled dial was treated as a clean shutdown")
	}
}

// TestMigrateCanceledDuringStalledConnect runs the real migration against a
// server that never answers, with the startup context canceled before the
// migration connection starts and while its handshake is stalled. Both are
// states in which a signal can arrive during startup, and both must read as a
// clean shutdown.
func TestMigrateCanceledDuringStalledConnect(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// cancelAfterAccept cancels once the server accepted the migration
		// connection, so the cancellation hits the stalled handshake.
		cancelAfterAccept bool
	}{
		{name: "before the connection starts"},
		{name: "during the stalled handshake", cancelAfterAccept: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			pool := newStalledPostgres(t)
			direct := newStalledPostgres(t)
			database, err := db.OpenWithDirect(context.Background(), pool.url(20, "0"), direct.url(20, "0"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(database.Close)

			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			if tc.cancelAfterAccept {
				go func() {
					deadline := time.Now().Add(10 * time.Second)
					for time.Now().Before(deadline) {
						if _, ok := direct.firstAcceptTime(); ok {
							break
						}
						time.Sleep(time.Millisecond)
					}
					cancel(nil)
				}()
			} else {
				cancel(nil)
			}
			err = database.Migrate(ctx, slog.New(slog.DiscardHandler))
			if err == nil {
				t.Fatal("migration against a stalled server succeeded")
			}
			if !migrationStoppedByShutdown(ctx, err) {
				t.Fatalf("canceled migration was not treated as a clean shutdown: %v", err)
			}
		})
	}
}

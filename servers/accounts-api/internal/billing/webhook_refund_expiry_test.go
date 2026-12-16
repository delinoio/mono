// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// holdAccountLock returns the backend PID of the transaction that holds the
// account row lock. The transaction runs on a connection that the fixture owns,
// outside the application pool, so the holder never consumes a pooled
// connection that the worker under test needs to reach the lock (the pool may
// be limited to one connection through pool_max_conns). Cleanup rolls the
// transaction back and then closes the connection if the test fails.
func (f *fixture) holdAccountLock(accountID string) (pid int32, release func()) {
	f.t.Helper()
	lockCtx, cancel := context.WithTimeout(ctx(), 20*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(lockCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		f.t.Fatalf("connect billing account lock holder: %v", err)
	}
	// Cleanups run last in, first out: the rollback runs before the close.
	f.t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			f.t.Errorf("close billing account lock holder: %v", err)
		}
	})
	tx, err := conn.Begin(lockCtx)
	if err != nil {
		f.t.Fatalf("begin billing account lock holder: %v", err)
	}
	release = func() {
		releaseCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(releaseCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			f.t.Errorf("release billing account lock: %v", err)
		}
	}
	f.t.Cleanup(release)
	if _, err := lockAccount(lockCtx, tx, accountID); err != nil {
		f.t.Fatal(err)
	}
	return int32(conn.PgConn().PID()), release
}

func (f *fixture) waitForAccountLockWait(holderPID int32) {
	f.t.Helper()
	waitCtx, cancel := context.WithTimeout(ctx(), 20*time.Second)
	defer cancel()
	if err := f.observeAccountLockWait(waitCtx, holderPID); err != nil {
		f.t.Fatal(err)
	}
}

// accountLockWaitQuery reports whether a session waits on a lock that the
// backend holderPID holds.
const accountLockWaitQuery = `SELECT EXISTS (
	SELECT 1 FROM pg_stat_activity
	WHERE datname = current_database() AND wait_event_type = 'Lock'
		AND $1 = ANY(pg_blocking_pids(pid)))`

// connectAccountLockObserver opens the observer connection outside the
// application pool. The returned close function reports a failed close
// through err.
func (f *fixture) connectAccountLockObserver(setupCtx context.Context) (*pgx.Conn, func(err *error), error) {
	// The lock holder and waiter can occupy every pooled connection.
	conn, err := pgx.ConnectConfig(setupCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("connect PostgreSQL lock observer: %w", err)
	}
	return conn, func(err *error) {
		// The observation may have exhausted its context.
		closeCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
		defer cancel()
		if closeErr := conn.Close(closeCtx); closeErr != nil {
			*err = errors.Join(*err, fmt.Errorf("close PostgreSQL lock observer: %w", closeErr))
		}
	}, nil
}

// observeAccountLockWait polls for a session blocked by the lock holder. It
// returns waitCtx.Err() when waitCtx ends before a waiter appears.
func (f *fixture) observeAccountLockWait(waitCtx context.Context, holderPID int32) (err error) {
	conn, closeObserver, err := f.connectAccountLockObserver(waitCtx)
	if err != nil {
		return err
	}
	defer closeObserver(&err)

	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		var waiting bool
		if err := conn.QueryRow(waitCtx, accountLockWaitQuery, holderPID).Scan(&waiting); err != nil {
			if waitCtx.Err() != nil {
				return waitCtx.Err()
			}
			return fmt.Errorf("query PostgreSQL lock waits: %w", err)
		}
		if waiting {
			return nil
		}
		select {
		case <-waitCtx.Done():
			return waitCtx.Err()
		case <-poll.C:
		}
	}
}

// observeNoAccountLockWait confirms that no session waits on the lock holder
// during window. It succeeds only after the observer connected and completed
// at least one query that matched no waiter. A connect failure, a query
// failure or a window that ends before the first query completes is an error
// that differs from a found waiter, so the negative case cannot pass without
// an observation.
func (f *fixture) observeNoAccountLockWait(window time.Duration, holderPID int32) (err error) {
	// Connect under its own bounded context so that a slow connect does not
	// consume the observation window.
	setupCtx, cancelSetup := context.WithTimeout(ctx(), 20*time.Second)
	conn, closeObserver, err := f.connectAccountLockObserver(setupCtx)
	cancelSetup()
	if err != nil {
		return err
	}
	defer closeObserver(&err)

	return observeNoLockWaitWith(conn, window, holderPID)
}

// lockWaitQuerier is the part of a connection that the negative observation
// uses. A test injects a fake to make a query fail without a database.
type lockWaitQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// observeNoLockWaitWith is the polling loop of observeNoAccountLockWait on an
// already connected querier.
func observeNoLockWaitWith(conn lockWaitQuerier, window time.Duration, holderPID int32) error {
	// The first query is not bound by the window: it only has to complete.
	queryCtx, cancelQuery := context.WithTimeout(ctx(), 20*time.Second)
	defer cancelQuery()
	windowEnd := time.NewTimer(window)
	defer windowEnd.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for completed := 0; ; {
		var waiting bool
		if err := conn.QueryRow(queryCtx, accountLockWaitQuery, holderPID).Scan(&waiting); err != nil {
			return fmt.Errorf("query PostgreSQL lock waits (%d completed): %w", completed, err)
		}
		completed++
		if waiting {
			return fmt.Errorf("session waits on lock holder %d, want none", holderPID)
		}
		select {
		case <-windowEnd.C:
			return nil
		case <-poll.C:
		}
	}
}

// fakeLockWaitQuerier answers each query with the next result and repeats the
// last result after that. A result is either a waiting flag or a query error.
type fakeLockWaitQuerier struct {
	results []fakeLockWaitResult
	calls   int
}

type fakeLockWaitResult struct {
	waiting bool
	err     error
}

type fakeLockWaitRow struct{ result fakeLockWaitResult }

func (r fakeLockWaitRow) Scan(dest ...any) error {
	if r.result.err != nil {
		return r.result.err
	}
	*dest[0].(*bool) = r.result.waiting
	return nil
}

func (q *fakeLockWaitQuerier) QueryRow(context.Context, string, ...any) pgx.Row {
	result := q.results[min(q.calls, len(q.results)-1)]
	q.calls++
	return fakeLockWaitRow{result: result}
}

// TestObserveNoLockWaitFailsWhenQueryFails proves, without a database, that
// the negative observation rejects a failed query instead of passing at the
// window end: a mutation that returns nil on a query error fails this test.
func TestObserveNoLockWaitFailsWhenQueryFails(t *testing.T) {
	t.Parallel()
	errQuery := errors.New("connection reset")
	for _, tc := range []struct {
		name          string
		results       []fakeLockWaitResult
		wantCompleted string
	}{
		{name: "first query fails", results: []fakeLockWaitResult{{err: errQuery}}, wantCompleted: "(0 completed)"},
		{name: "later query fails", results: []fakeLockWaitResult{{}, {err: errQuery}}, wantCompleted: "(1 completed)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The window is long: only the query error ends the observation.
			err := observeNoLockWaitWith(&fakeLockWaitQuerier{results: tc.results}, time.Minute, 1)
			if !errors.Is(err, errQuery) {
				t.Fatalf("observe with a failing query: %v, want %v", err, errQuery)
			}
			if !strings.Contains(err.Error(), tc.wantCompleted) {
				t.Fatalf("observe with a failing query: %q, want %q", err, tc.wantCompleted)
			}
		})
	}
	if err := observeNoLockWaitWith(&fakeLockWaitQuerier{results: []fakeLockWaitResult{{}}}, 5*time.Millisecond, 1); err != nil {
		t.Fatalf("observe with completed no-match queries: %v", err)
	}
	if err := observeNoLockWaitWith(&fakeLockWaitQuerier{results: []fakeLockWaitResult{{waiting: true}}}, 5*time.Millisecond, 1); err == nil {
		t.Fatal("observe with a waiter: nil error, want a found-waiter error")
	}
}

func TestAccountLockObserverIgnoresUnrelatedWaiter(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	target, unrelated := f.account(), f.account()
	targetPID, _ := f.holdAccountLock(target)
	unrelatedPID, releaseUnrelated := f.holdAccountLock(unrelated)

	// Use a direct connection for the unrelated waiter so both holders can
	// keep their pooled connections while the unrelated waiter is blocked.
	waiterCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	conn, err := pgx.ConnectConfig(waiterCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- pgx.BeginFunc(waiterCtx, conn, func(tx pgx.Tx) error {
			return LockAccount(waiterCtx, tx, unrelated)
		})
	}()
	defer func() {
		cancel()
		<-done
		closeCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			t.Errorf("close unrelated waiter: %v", err)
		}
	}()

	// Confirm the unrelated waiter is blocked before observing the target.
	f.waitForAccountLockWait(unrelatedPID)
	if err := f.observeNoAccountLockWait(250*time.Millisecond, targetPID); err != nil {
		t.Fatalf("observe target account lock: %v", err)
	}

	releaseUnrelated()
	if err := <-done; err != nil {
		t.Fatalf("unrelated waiter after lock release: %v", err)
	}
}

// TestObserveNoAccountLockWaitRequiresCompletedQuery proves the negative
// observation cannot pass without a completed no-match query: a waiter that
// does wait on the holder must be reported, and an observer that cannot
// complete a query must fail instead of passing at the window end.
func TestObserveNoAccountLockWaitRequiresCompletedQuery(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	holderPID, _ := f.holdAccountLock(acct)
	if err := f.observeNoAccountLockWait(50*time.Millisecond, holderPID); err != nil {
		t.Fatalf("observe holder without a waiter: %v", err)
	}

	waiterCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	conn, err := pgx.ConnectConfig(waiterCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- pgx.BeginFunc(waiterCtx, conn, func(tx pgx.Tx) error {
			return LockAccount(waiterCtx, tx, acct)
		})
	}()
	defer func() {
		cancel()
		<-done
		closeCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			t.Errorf("close waiter: %v", err)
		}
	}()
	f.waitForAccountLockWait(holderPID)
	if err := f.observeNoAccountLockWait(50*time.Millisecond, holderPID); err == nil {
		t.Fatal("observe holder with a waiter: nil error, want a found-waiter error")
	}

	// The positive observer reports the context error when its context ends
	// before any waiter is found.
	canceled, cancelNow := context.WithCancel(t.Context())
	cancelNow()
	if err := f.observeAccountLockWait(canceled, holderPID+1_000_000); !errors.Is(err, context.Canceled) {
		t.Fatalf("observe with a canceled context: %v, want context canceled", err)
	}
}

// grantExpireTime returns the expiry of the grant of a purchase.
func (f *fixture) grantExpireTime(transactionID string) time.Time {
	f.t.Helper()
	var expire time.Time
	if err := f.db.Pool.QueryRow(ctx(), `SELECT expire_time FROM credit_grants WHERE paddle_transaction_id = $1`,
		transactionID).Scan(&expire); err != nil {
		f.t.Fatal(err)
	}
	return expire
}

func TestPaymentWebhookExpiresCreditBeforePurchase(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		kind          LedgerKind
		releaseOffset time.Duration
	}{
		{name: "manual top-up at expiry", kind: LedgerManualTopUp},
		{name: "subscription payment at expiry", kind: LedgerSubscriptionCredit},
		{name: "purchase before expiry", kind: LedgerManualTopUp, releaseOffset: -time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			const seedID, txnID, eventID = "txn_seed", "txn_purchase", "evt_purchase"
			if code := f.webhook(paddle.EventTransactionCompleted, purchase(seedID, acct, LedgerManualTopUp, 400)); code != http.StatusOK {
				t.Fatalf("seed payment status %d", code)
			}
			if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO credit_settings (billing_account_id,
				low_balance_threshold_usd_micros, low_balance_alerted, update_time) VALUES ($1, $2, true, $3)`,
				acct, 12*usd, f.clock.Now()); err != nil {
				t.Fatal(err)
			}

			accountingTime := f.grantExpireTime(seedID).Add(tc.releaseOffset)
			eventTime := accountingTime.Add(-time.Minute)
			f.clock.Set(eventTime)
			data := purchase(txnID, acct, tc.kind, 1000)
			server := httptest.NewServer(f.s.WebhookHandler())
			t.Cleanup(server.Close)
			client := server.Client()
			client.Timeout = 30 * time.Second
			deliver := func(id string, signatureTime time.Time) error {
				body := paddletest.Event(id, paddle.EventTransactionCompleted, eventTime, data)
				req, err := http.NewRequest(http.MethodPost, server.URL+"/webhooks/paddle", bytes.NewReader(body))
				if err != nil {
					return err
				}
				req.Header.Set(paddle.SignatureHeader, paddle.SignatureHeaderValue(whSecret, signatureTime, body))
				resp, err := client.Do(req)
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					return fmt.Errorf("payment %s status %d, want %d", id, resp.StatusCode, http.StatusOK)
				}
				return nil
			}

			holderPID, release := f.holdAccountLock(acct)
			result := startWorker(t, ctx(), release, func(context.Context) error { return deliver(eventID, eventTime) })
			f.waitForAccountLockWait(holderPID)
			f.clock.Set(accountingTime)
			release()
			if err := <-result; err != nil {
				t.Fatal(err)
			}

			wantExpired := tc.releaseOffset == 0
			wantSeedRemaining := 4 * usd
			want := []wantEntry{{LedgerManualTopUp, 4 * usd, 4 * usd}}
			if wantExpired {
				want = append(want, wantEntry{LedgerExpiry, -4 * usd, 0})
				wantSeedRemaining = 0
			}
			want = append(want, wantEntry{tc.kind, 10 * usd, 10*usd + wantSeedRemaining})
			f.wantLedger(acct, want...)
			f.wantLowBalance(acct, 0, wantExpired)
			if got := f.remaining(f.grantIDOf(seedID)); got != wantSeedRemaining {
				t.Errorf("seed grant remaining %d, want %d", got, wantSeedRemaining)
			}
			entries, err := ListLedgerByTime(ctx(), f.db.Pool, acct, time.Time{}, "", len(want))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != len(want) || entries[0].Kind != tc.kind || deref(entries[0].PaddleTransactionID) != txnID ||
				!entries[0].CreateTime.Equal(accountingTime) {
				t.Fatalf("newest ledger entry must be the purchase at %s, got %+v", accountingTime, entries)
			}
			if wantExpired && (entries[1].Kind != LedgerExpiry || !entries[1].CreateTime.Equal(accountingTime)) {
				t.Fatalf("second newest ledger entry must be the expiry at %s, got %+v", accountingTime, entries[1])
			}

			var createdAt, expiresAt, processedAt time.Time
			var remaining int64
			if err := f.db.Pool.QueryRow(ctx(), `SELECT create_time, expire_time, remaining_usd_micros
				FROM credit_grants WHERE paddle_transaction_id = $1`, txnID).Scan(&createdAt, &expiresAt, &remaining); err != nil {
				t.Fatal(err)
			}
			if err := f.db.Pool.QueryRow(ctx(), `SELECT process_time FROM paddle_events WHERE paddle_event_id = $1`, eventID).
				Scan(&processedAt); err != nil {
				t.Fatal(err)
			}
			if !createdAt.Equal(eventTime) || !expiresAt.Equal(GrantExpireTime(eventTime)) ||
				!processedAt.Equal(eventTime) || remaining != 10*usd {
				t.Errorf("grant created at %s, expires at %s, has %d remaining and event processed at %s, want %s, %s, %d and %s",
					createdAt, expiresAt, remaining, processedAt, eventTime, GrantExpireTime(eventTime), 10*usd, eventTime)
			}

			for _, id := range []string{eventID, "evt_purchase_redelivery"} {
				if err := deliver(id, accountingTime); err != nil {
					t.Fatal(err)
				}
			}
			f.wantLedger(acct, want...)
			f.wantLowBalance(acct, 0, wantExpired)
			if got := f.count(`SELECT count(*) FROM credit_grants WHERE paddle_transaction_id = $1`, txnID); got != 1 {
				t.Fatalf("after replays: grants %d, want 1", got)
			}
			t.Logf("observed account lock wait, purchase balance %d, prior grant remaining %d, alert flagged %v, no duplicate credit",
				entries[0].BalanceAfter, f.remaining(f.grantIDOf(seedID)), wantExpired)
		})
	}
}

// refundWhileGrantExpires sends an approved refund webhook that waits for the
// billing account lock, moves the clock to the given time while it waits and
// then releases the lock. It returns the status of the webhook.
func (f *fixture) refundWhileGrantExpires(acct, txn, adjustmentID string, cents int64, clockAfterWait time.Time) int {
	f.t.Helper()
	holderPID, release := f.holdAccountLock(acct)
	status := startWorker(f.t, ctx(), release, func(context.Context) int {
		return f.webhook(paddle.EventAdjustmentUpdated, paddletest.Adjustment(adjustmentID, "refund", "approved", txn, cents))
	})
	f.waitForAccountLockWait(holderPID)
	f.clock.Set(clockAfterWait)
	release()
	return <-status
}

// TestRefundExpiresGrantDueWhileWaitingForLocks checks that a refund that
// waits for the billing account lock expires the grants that became due
// during the wait before it removes credit. The refund removes nothing from
// the expired grant: the expiry is an EXPIRY entry before the REFUND entry,
// and the part of the refund that no usable grant covers becomes debt.
func TestRefundExpiresGrantDueWhileWaitingForLocks(t *testing.T) {
	t.Parallel()
	t.Run("single grant", func(t *testing.T) {
		f := newFixture(t)
		acct := f.account()
		if code := f.webhook(paddle.EventTransactionCompleted, purchase("txn_exp", acct, LedgerManualTopUp, 2500)); code != http.StatusOK {
			t.Fatal(code)
		}
		expire := f.grantExpireTime("txn_exp")
		f.clock.Set(expire.Add(-time.Minute))

		if code := f.refundWhileGrantExpires(acct, "txn_exp", "adj_exp", 2500, expire.Add(time.Minute)); code != http.StatusOK {
			t.Fatalf("status %d", code)
		}
		f.wantLedger(acct,
			wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
			wantEntry{LedgerExpiry, -25 * usd, 0},
			wantEntry{LedgerRefund, -25 * usd, -25 * usd},
		)
		if got := f.balance(acct); got != -25*usd {
			t.Fatalf("balance %d, want %d", got, -25*usd)
		}
		var remaining, refunded int64
		if err := f.db.Pool.QueryRow(ctx(), `SELECT remaining_usd_micros, refunded_usd_micros FROM credit_grants
			WHERE paddle_transaction_id = 'txn_exp'`).Scan(&remaining, &refunded); err != nil {
			t.Fatal(err)
		}
		if remaining != 0 || refunded != 25*usd {
			t.Fatalf("grant remaining %d refunded %d, want 0 and %d", remaining, refunded, 25*usd)
		}
		// The refund is recorded at the time that the locks were acquired.
		var refundTime time.Time
		if err := f.db.Pool.QueryRow(ctx(), `SELECT create_time FROM credit_refunds WHERE paddle_adjustment_id = 'adj_exp'`).
			Scan(&refundTime); err != nil {
			t.Fatal(err)
		}
		if !refundTime.Equal(expire.Add(time.Minute)) {
			t.Fatalf("refund time %s, want %s", refundTime, expire.Add(time.Minute))
		}

		// A repeated or later notification of the adjustment applies nothing.
		if code := f.webhook(paddle.EventAdjustmentCreated, paddletest.Adjustment("adj_exp", "refund", "approved", "txn_exp", 2500)); code != http.StatusOK {
			t.Fatalf("replay status %d", code)
		}
		f.wantLedger(acct,
			wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
			wantEntry{LedgerExpiry, -25 * usd, 0},
			wantEntry{LedgerRefund, -25 * usd, -25 * usd},
		)
		if f.refundCount() != 1 {
			t.Fatalf("credit_refunds rows = %d, want 1", f.refundCount())
		}
	})

	t.Run("another grant is consumed", func(t *testing.T) {
		f := newFixture(t)
		acct := f.account()
		start := f.clock.Now()
		f.webhook(paddle.EventTransactionCompleted, purchase("txn_first", acct, LedgerManualTopUp, 2500))
		f.clock.Set(start.AddDate(0, 1, 0))
		f.webhook(paddle.EventTransactionCompleted, purchase("txn_second", acct, LedgerManualTopUp, 1000))
		expire := f.grantExpireTime("txn_first")
		f.clock.Set(expire.Add(-time.Minute))

		// The second grant is still usable after the first one expires.
		if code := f.refundWhileGrantExpires(acct, "txn_first", "adj_first", 2500, expire.Add(time.Minute)); code != http.StatusOK {
			t.Fatalf("status %d", code)
		}
		f.wantLedger(acct,
			wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
			wantEntry{LedgerManualTopUp, 10 * usd, 35 * usd},
			wantEntry{LedgerExpiry, -25 * usd, 10 * usd},
			wantEntry{LedgerRefund, -25 * usd, -15 * usd},
		)
		var remaining int64
		if err := f.db.Pool.QueryRow(ctx(), `SELECT remaining_usd_micros FROM credit_grants
			WHERE paddle_transaction_id = 'txn_second'`).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		if remaining != 0 {
			t.Fatalf("second grant remaining %d, want 0", remaining)
		}
	})

	t.Run("grant that is still usable pays first", func(t *testing.T) {
		f := newFixture(t)
		acct := f.account()
		start := f.clock.Now()
		f.webhook(paddle.EventTransactionCompleted, purchase("txn_first", acct, LedgerManualTopUp, 2500))
		f.clock.Set(start.AddDate(0, 1, 0))
		f.webhook(paddle.EventTransactionCompleted, purchase("txn_second", acct, LedgerManualTopUp, 1000))
		expire := f.grantExpireTime("txn_first")
		f.clock.Set(expire.Add(-2 * time.Minute))

		// The clock moves, but the grant of the purchase does not expire.
		if code := f.refundWhileGrantExpires(acct, "txn_first", "adj_first", 2500, expire.Add(-time.Minute)); code != http.StatusOK {
			t.Fatalf("status %d", code)
		}
		f.wantLedger(acct,
			wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
			wantEntry{LedgerManualTopUp, 10 * usd, 35 * usd},
			wantEntry{LedgerRefund, -25 * usd, 10 * usd},
		)
		if got := f.remaining(f.grantIDOf("txn_first")); got != 0 {
			t.Fatalf("refunded grant remaining %d, want 0", got)
		}
		if got := f.remaining(f.grantIDOf("txn_second")); got != 10*usd {
			t.Fatalf("other grant remaining %d, want %d", got, 10*usd)
		}
	})
}

// grantIDOf returns the grant ID of a purchase.
func (f *fixture) grantIDOf(transactionID string) string {
	f.t.Helper()
	var id string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT credit_grant_id::text FROM credit_grants WHERE paddle_transaction_id = $1`,
		transactionID).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

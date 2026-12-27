// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
)

// Deadlines of the outcome tests. The Polar call gets callBudget and then
// times out; the account lock stays held for lockHold after the call started,
// which is after the call budget (the old shared deadline) ended and before
// the outcome budget (which starts when the call returns) ends.
const (
	outcomeTestCallBudget    = 300 * time.Millisecond
	outcomeTestHTTPBudget    = time.Second
	outcomeTestLockHold      = 600 * time.Millisecond
	outcomeTestOutcomeBudget = 5 * time.Second
	outcomeTestSetupBudget   = outcomeTestCallBudget / 2
	// outcomeTestCleanupBudget only bounds the fixture's own release commit
	// and rollback of the lock transaction, which no assertion measures. The
	// commit of an idle transaction is instant on a healthy database, but a
	// loaded CI runner stalled it past the earlier 1 s bound ("release the
	// account lock: timeout: context deadline exceeded"). A generous bound
	// fails nothing that runs on time and keeps a hung database from
	// stalling the test, so it needs no relation to the service deadlines
	// above.
	outcomeTestCleanupBudget = 10 * time.Second
)

var errOutcomeTestHTTPDeadline = errors.New("charge fixture: HTTP deadline expired before the service canceled the charge")

// lockOnCharge is an HTTP transport that, when an order is charged,
// locks the billing account from a connection outside the application pool and
// releases the lock after hold, or earlier with releaseNow. So the lock is held from the start of the Polar call, and the
// charge outcome write has to wait for it. The fake Polar server behind it
// hangs until the client gives up, which the client sees as a timeout.
type lockOnCharge struct {
	f    *fixture
	acct string
	hold time.Duration
	// holder is the dedicated connection that takes the account lock. It
	// stays outside the application pool, so a pool of one connection stays
	// free for the service and its outcome write waits for the row.
	holder *pgx.Conn
	// finalize runs in the locking transaction before it commits, like a
	// payment webhook that finalizes the top-up while the lock is held.
	finalize string

	next http.RoundTripper

	fixtureTimedOut atomic.Bool

	mu       sync.Mutex
	releases []<-chan error
	timers   []*time.Timer
}

func (l *lockOnCharge) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/finalize") {
		if err := l.holdAccount(req.Context()); err != nil {
			l.f.t.Error(err)
			if req.Body != nil {
				_ = req.Body.Close()
			}
			return nil, err
		}
		return l.forwardCharge(req)
	}
	return l.next.RoundTrip(req)
}

func (l *lockOnCharge) forwardCharge(req *http.Request) (*http.Response, error) {
	// Give the service deadline time to fire, but bound the wait if the
	// service stops setting it or passing it through to the request.
	ctx, cancel := context.WithTimeoutCause(req.Context(), outcomeTestHTTPBudget, errOutcomeTestHTTPDeadline)
	resp, err := l.next.RoundTrip(req.Clone(ctx))
	if err != nil || resp == nil {
		l.noteFixtureDeadline(ctx)
		cancel()
		return resp, err
	}
	// RoundTrip returns when the headers arrive, but the caller still reads
	// the body. Canceling now would abort that read, so keep the timeout
	// until the body ends.
	l.noteFixtureDeadline(ctx)
	resp.Body = &chargeBody{ReadCloser: resp.Body, l: l, ctx: ctx, cancel: cancel}
	return resp, nil
}

// noteFixtureDeadline records that the fixture deadline, not the service
// deadline, ended the forwarded request.
func (l *lockOnCharge) noteFixtureDeadline(ctx context.Context) {
	if context.Cause(ctx) == errOutcomeTestHTTPDeadline {
		l.fixtureTimedOut.Store(true)
	}
}

// chargeBody keeps the forwarded request's timeout alive until the response
// body reaches EOF, fails or is closed.
type chargeBody struct {
	io.ReadCloser
	l      *lockOnCharge
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

func (b *chargeBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.finish()
	}
	return n, err
}

func (b *chargeBody) Close() error {
	err := b.ReadCloser.Close()
	b.finish()
	return err
}

func (b *chargeBody) finish() {
	b.once.Do(func() {
		b.l.noteFixtureDeadline(b.ctx)
		b.cancel()
	})
}

func (l *lockOnCharge) checkFixtureDeadline(t *testing.T) {
	t.Helper()
	if l.fixtureTimedOut.Load() {
		t.Fatal(errOutcomeTestHTTPDeadline)
	}
}

func (l *lockOnCharge) holdAccount(chargeCtx context.Context) error {
	setupBudget := outcomeTestSetupBudget
	// Reserve time to reach fake Polar even if the transport starts late.
	if deadline, ok := chargeCtx.Deadline(); ok {
		setupBudget = min(setupBudget, time.Until(deadline)/2)
	}
	setupCtx, cancel := context.WithTimeout(chargeCtx, setupBudget)
	defer cancel()

	tx, err := l.holder.Begin(setupCtx)
	if err != nil {
		return fmt.Errorf("charge lock fixture: begin transaction: %w", err)
	}
	if _, err := lockAccount(setupCtx, tx, l.acct); err != nil {
		return errors.Join(fmt.Errorf("charge lock fixture: lock billing account: %w", err), rollbackChargeLock(tx))
	}

	released := make(chan error, 1)
	l.mu.Lock()
	l.releases = append(l.releases, released)
	l.timers = append(l.timers, time.AfterFunc(l.hold, func() {
		released <- l.releaseAccount(tx)
	}))
	l.mu.Unlock()
	return nil
}

// releaseNow ends every hold that is still running, so a test that has its
// result does not wait for the rest of hold.
func (l *lockOnCharge) releaseNow() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, timer := range l.timers {
		if timer.Stop() {
			timer.Reset(0)
		}
	}
}

func (l *lockOnCharge) releaseAccount(tx pgx.Tx) error {
	// The simulated webhook and commit run after the Polar call can expire.
	releaseCtx, cancel := context.WithTimeout(context.Background(), outcomeTestCleanupBudget)
	defer cancel()
	if l.finalize != "" {
		if _, err := tx.Exec(releaseCtx, `UPDATE top_ups SET status = $2 WHERE billing_account_id = $1`, l.acct, l.finalize); err != nil {
			return errors.Join(fmt.Errorf("charge lock fixture: finalize top-up: %w", err), rollbackChargeLock(tx))
		}
	}
	if err := tx.Commit(releaseCtx); err != nil {
		return fmt.Errorf("charge lock fixture: release the account lock: %w", err)
	}
	return nil
}

func rollbackChargeLock(tx pgx.Tx) error {
	rollbackCtx, cancel := context.WithTimeout(context.Background(), outcomeTestCleanupBudget)
	defer cancel()
	// A canceled query can close the holder connection. The server then ends
	// the transaction, so the failed rollback is not an error.
	closed := tx.Conn().IsClosed()
	if err := tx.Rollback(rollbackCtx); err != nil && !closed {
		return fmt.Errorf("charge lock fixture: roll back transaction: %w", err)
	}
	return nil
}

func (l *lockOnCharge) waitForRelease() error {
	l.mu.Lock()
	releases := l.releases
	l.releases = nil
	l.mu.Unlock()
	if len(releases) == 0 {
		return nil
	}

	// Allow the hold, the release and a possible rollback, with time for
	// scheduling delays.
	waitBudget := l.hold + 3*outcomeTestCleanupBudget
	timer := time.NewTimer(waitBudget)
	defer timer.Stop()
	var releaseErr error
	for _, released := range releases {
		select {
		case err := <-released:
			releaseErr = errors.Join(releaseErr, err)
		case <-timer.C:
			return errors.Join(releaseErr, fmt.Errorf("charge lock fixture: timed out waiting for release after %v", waitBudget))
		}
	}
	return releaseErr
}

// outcomeFixture returns a fixture with an active subscription whose Polar
// charge hangs until the call budget ends while another connection holds the
// billing account lock.
func outcomeFixture(t *testing.T, hold time.Duration, outcomeBudget time.Duration, finalize string) (*fixture, string, *lockOnCharge) {
	t.Helper()
	return outcomeFixtureOn(t, newFixture(t), hold, outcomeBudget, finalize)
}

// singleConnectionFixture is newFixture with an application pool of one
// connection, whatever pool limit the test database URL sets.
func singleConnectionFixture(t *testing.T) *fixture {
	t.Helper()
	database, err := db.Open(t.Context(), dbtesturl.AppendParams(dbtest.NewURL(t), "pool_max_conns=1"))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(database.Close)
	return newFixtureOn(t, database)
}

// outcomeFixtureOn is outcomeFixture on a fixture that the caller created.
func outcomeFixtureOn(t *testing.T, f *fixture, hold time.Duration, outcomeBudget time.Duration, finalize string) (*fixture, string, *lockOnCharge) {
	t.Helper()
	acct := f.account()
	f.activate(acct)
	f.polar.FailCharges(&polartest.Failure{Hang: true})
	// Connect before the charge, so that connecting does not use the small
	// setup budget of holdAccount.
	connectCtx, cancel := context.WithTimeout(t.Context(), outcomeTestCleanupBudget)
	defer cancel()
	holder, err := pgx.ConnectConfig(connectCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect charge lock holder: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), outcomeTestCleanupBudget)
		defer cancel()
		if err := holder.Close(closeCtx); err != nil {
			t.Errorf("close charge lock holder: %v", err)
		}
	})
	lock := &lockOnCharge{f: f, acct: acct, hold: hold, holder: holder, finalize: finalize, next: http.DefaultTransport}
	f.s.polar = polar.New(polar.Config{
		BaseURL:     f.polar.URL,
		AccessToken: polartest.AccessToken,
		// The service deadline should end the call before the fixture deadline.
		Client: &http.Client{Transport: lock},
	})
	f.s.providerCallTimeout = outcomeTestCallBudget
	f.s.outcomeTimeout = outcomeBudget
	t.Cleanup(func() {
		if err := lock.waitForRelease(); err != nil {
			t.Error(err)
		}
	})
	return f, acct, lock
}

// noAuthorization is the authorization of CreateTopUp in these tests.
func noAuthorization(pgx.Tx) error { return nil }

// topUpKey is the idempotency key of the manual top-ups in these tests.
const topUpKey = "0197f2c0-0000-7000-8000-000000000001"

func (f *fixture) manualTopUp(acct, key string) error {
	f.t.Helper()
	_, err := f.s.CreateTopUp(ctx(), acct, "admin-user", key, 25*usd, TopUpNewCharge, func(pgx.Tx) error { return nil }, nil, nil)
	return err
}

func wantStatuses(t *testing.T, label string, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: top-up statuses = %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: top-up statuses = %v, want %v", label, got, want)
		}
	}
}

// A Polar call that times out leaves an unknown result. The write of that
// result waits for the billing account lock, and the wait may run past the
// deadline that the call used (the old shared deadline). The write has its
// own deadline, so the unknown result is still recorded, the caller still
// gets the provider-unavailable answer, and a retry with the same key sends
// no second charge.
func TestManualTopUpRecordsUnknownAfterTheCallDeadline(t *testing.T) {
	t.Parallel()
	f, acct, lock := outcomeFixture(t, outcomeTestLockHold, outcomeTestOutcomeBudget, "")

	err := f.manualTopUp(acct, topUpKey)
	lock.checkFixtureDeadline(t)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp error = %v, want unavailable", err)
	}
	wantStatuses(t, "after the timeout", f.topUpStatuses(acct), "unknown")
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}

	// The retry finds the unknown top-up and charges nothing again.
	err = f.manualTopUp(acct, topUpKey)
	lock.checkFixtureDeadline(t)
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
		t.Fatalf("retry error = %v, want unavailable", err)
	}
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the retry = %d, want 1", n)
	}
}

func TestAutoTopUpRecordsUnknownAfterTheCallDeadline(t *testing.T) {
	t.Parallel()
	f, acct, lock := outcomeFixture(t, outcomeTestLockHold, outcomeTestOutcomeBudget, "")
	f.grant(acct, LedgerManualTopUp, 30*usd)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
	if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
		t.Fatal("a deduction below the threshold queued no top-up")
	}

	err := f.s.ProcessAutoTopUps(ctx())
	lock.checkFixtureDeadline(t)
	if err != nil {
		t.Fatalf("ProcessAutoTopUps: %v", err)
	}
	wantStatuses(t, "after the timeout", f.topUpStatuses(acct), "unknown")
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}
	// The worker does not charge an unknown top-up again.
	err = f.s.ProcessAutoTopUps(ctx())
	lock.checkFixtureDeadline(t)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the next run = %d, want 1", n)
	}
}

// A webhook that finalized the top-up while the outcome write waited stays
// authoritative: the conditional update does not overwrite it.
func TestTopUpOutcomeKeepsAFinalizedTopUp(t *testing.T) {
	t.Parallel()
	f, acct, lock := outcomeFixture(t, outcomeTestLockHold, outcomeTestOutcomeBudget, "completed")

	err := f.manualTopUp(acct, topUpKey)
	lock.checkFixtureDeadline(t)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
		t.Fatalf("CreateTopUp error = %v, want unavailable", err)
	}
	wantStatuses(t, "after the finalization", f.topUpStatuses(acct), "completed")
}

// A lock wait that outlasts the outcome deadline is a real database timeout:
// the error is returned instead of the unavailable answer, and the top-up
// stays charging for the top-up timeout to resolve. The pool has one
// connection, and the test observes the outcome transaction waiting for the
// held row, so a timeout while acquiring a connection does not pass.
func TestTopUpOutcomeDeadlineStillReturnsTheDatabaseError(t *testing.T) {
	t.Parallel()
	// The lock stays held until the test releases it after the result; hold
	// only bounds a service that sets no outcome deadline.
	f, acct, lock := outcomeFixtureOn(t, singleConnectionFixture(t), outcomeTestCleanupBudget, time.Second, "")

	waitCtx, stopWaiting := context.WithTimeout(t.Context(), outcomeTestCleanupBudget)
	defer stopWaiting()
	done := make(chan error, 1)
	go func() { done <- f.manualTopUp(acct, topUpKey) }()
	waitForClaimLock(t, waitCtx, f, int(lock.holder.PgConn().PID()), done)
	var err error
	select {
	case err = <-done:
	case <-waitCtx.Done():
		t.Fatal("CreateTopUp did not return while the account stayed locked")
	}
	lock.checkFixtureDeadline(t)
	var connectErr *connect.Error
	if err == nil || errors.As(err, &connectErr) {
		t.Fatalf("CreateTopUp error = %v, want a database error", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CreateTopUp error = %v, want a deadline error", err)
	}
	// Release the lock and wait for the holder before reading the state.
	lock.releaseNow()
	if err := lock.waitForRelease(); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after the database timeout", f.topUpStatuses(acct), "charging")
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges = %d, want 1", n)
	}

	// A retry with the same key finds the open top-up and sends no charge.
	err = f.manualTopUp(acct, topUpKey)
	lock.checkFixtureDeadline(t)
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
		t.Fatalf("retry error = %v, want unavailable", err)
	}
	if n := len(f.polar.Charges()); n != 1 {
		t.Fatalf("charges after the retry = %d, want 1", n)
	}
}

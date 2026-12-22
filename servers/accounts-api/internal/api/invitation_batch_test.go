// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// batchWait bounds each wait of the batch regression tests for an event that
// must already be in progress. It only limits how long a failing test waits.
const batchWait = 5 * time.Second

// getWithContext sends one GET request with rpcCtx, the way a batch worker
// passes its context to an RPC.
func getWithContext(rpcCtx context.Context, server *httptest.Server) error {
	req, err := http.NewRequestWithContext(rpcCtx, http.MethodGet, server.URL, nil)
	if err != nil {
		return err
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// TestRunFixtureBatchReturnsResultsInOrder is the control of the timeout
// tests: a batch that finishes in time returns one error per worker, in order,
// and no diagnostic.
func TestRunFixtureBatchReturnsResultsInOrder(t *testing.T) {
	t.Parallel()
	errBoom := errors.New("boom")
	errs, err := runFixtureBatch(t, "inviter quota", time.Minute, fixtureStopTimeout, 4, func(_ context.Context, i int) error {
		if i%2 == 1 {
			return fmt.Errorf("call %d: %w", i, errBoom)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the batch reported %v, want no diagnostic", err)
	}
	if len(errs) != 4 {
		t.Fatalf("%d results, want 4", len(errs))
	}
	for i, got := range errs {
		if (i%2 == 1) != errors.Is(got, errBoom) || (i%2 == 0) != (got == nil) {
			t.Errorf("result %d = %v, want the error of its own call", i, got)
		}
	}
}

// TestRunFixtureBatchCancelsStalledCalls covers a batch with one normal call
// and one call that a server holds open until its request context ends. At the
// batch deadline the helper must name the stalled batch and call, cancel the
// outstanding request so that the handler sees the cancellation, return only
// after every worker returned, and leave a server that closes at once.
func TestRunFixtureBatchCancelsStalledCalls(t *testing.T) {
	t.Parallel()
	normal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(normal.Close)

	started := make(chan struct{})
	handlerCanceled := make(chan struct{})
	// release is independent of the request context, so a regression of the
	// cancellation fails the assertions below instead of leaking the handler.
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseHandler := func() { releaseOnce.Do(func() { close(release) }) }
	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(handlerCanceled)
		case <-release:
		}
	}))
	// Cleanups run in reverse order: registering the release after the server
	// makes it run first, so Close never waits for a handler that nothing frees.
	t.Cleanup(stalled.Close)
	t.Cleanup(releaseHandler)

	servers := []*httptest.Server{normal, stalled}
	var workersReturned atomic.Int32
	errs, err := runFixtureBatch(t, "inviter quota", 500*time.Millisecond, fixtureStopTimeout, len(servers), func(batchCtx context.Context, i int) error {
		defer workersReturned.Add(1)
		return getWithContext(batchCtx, servers[i])
	})

	if err == nil {
		t.Fatal("the batch reported no timeout although one call stalled")
	}
	for _, want := range []string{"inviter quota batch", "1 of 2 calls did not return within 500ms", "calls [1] were canceled and returned"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("diagnostic %q does not contain %q", err, want)
		}
	}
	if errs != nil {
		t.Errorf("the batch returned results %v with its timeout, want none", errs)
	}
	select {
	case <-started:
	default:
		t.Fatal("the stalled handler was never reached, so the test proves nothing")
	}
	// The helper waits for the workers, so none is left when it returns.
	if n := workersReturned.Load(); n != int32(len(servers)) {
		t.Errorf("%d of %d workers returned when the batch reported its timeout", n, len(servers))
	}
	select {
	case <-handlerCanceled:
	case <-time.After(batchWait):
		t.Fatal("the stalled handler did not observe the cancellation of its request")
	}
	// Close blocks until every outstanding request has finished.
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		stalled.Close()
	}()
	select {
	case <-closed:
	case <-time.After(batchWait):
		t.Fatal("the server did not close after the batch was canceled")
	}
}

// TestRunFixtureBatchReportsCallsThatIgnoreCancellation covers a worker that
// does not pass the batch context to its RPC. The helper must report that
// worker within its stop timeout instead of waiting for it, and the cleanup
// must find the worker returned once the test releases it.
func TestRunFixtureBatchReportsCallsThatIgnoreCancellation(t *testing.T) {
	t.Parallel()
	const stopTimeout = 50 * time.Millisecond
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorker := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseWorker)
	workerReturned := make(chan struct{})

	begin := time.Now()
	errs, err := runFixtureBatch(t, "recipient quota", 100*time.Millisecond, stopTimeout, 1, func(context.Context, int) error {
		defer close(workerReturned)
		close(started)
		// The context is ignored on purpose.
		<-release
		return nil
	})
	if elapsed := time.Since(begin); elapsed < stopTimeout {
		t.Errorf("the batch ended after %s, before the %s stop timeout", elapsed, stopTimeout)
	}
	select {
	case <-started:
	default:
		t.Fatal("the worker never started")
	}
	if err == nil {
		releaseWorker()
		t.Fatal("the batch reported no timeout although a worker ignored the cancellation")
	}
	for _, want := range []string{"recipient quota batch", "1 of 1 calls did not return within 100ms", "still had not returned 50ms after cancellation", "calls [0]"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("diagnostic %q does not contain %q", err, want)
		}
	}
	if errs != nil {
		t.Errorf("the batch returned results %v with its timeout, want none", errs)
	}
	// Return the worker before the test ends: the batch cleanup waits for it.
	releaseWorker()
	select {
	case <-workerReturned:
	case <-time.After(batchWait):
		t.Fatal("the released worker did not return")
	}
}

// TestInvitationBatchTimesOutWhileQuotaLockIsHeld holds the inviter quota
// advisory lock in a separate transaction, so that the invitation requests
// block in PostgreSQL. The batch must report the inviter quota timeout, and
// its workers must return while the holder is still in place. The holder rolls
// back before the fixture closes the pool and drops the database.
func TestInvitationBatchTimesOutWhileQuotaLockIsHeld(t *testing.T) {
	t.Parallel()
	// Two requests each hold a pooled connection while they wait for the lock.
	env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
	owner := newPerson(env, "owner")
	// One account per request: requests of one account queue at the account
	// lock, and only one of them would wait for the inviter quota lock.
	accounts := []string{
		createAccount(t, owner, "Team A").GetBillingAccountId(),
		createAccount(t, owner, "Team B").GetBillingAccountId(),
	}

	const lockName = "inviter quota lock"
	lockKey := "invitation_rate_inviter:" + owner.ID
	// The cleanup of the holder rolls it back before the cleanup of the
	// fixture closes the pool.
	tx := beginDedicatedHolder(t, env)
	var holderPID int
	if err := tx.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&holderPID); err != nil {
		t.Fatalf("read lock holder pid: %v", err)
	}
	execTx(t, tx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey)

	const calls = stagedRequestConns
	const batchTimeout = 3 * time.Second
	type batchResult struct {
		errs []error
		err  error
	}
	result := make(chan batchResult, 1)
	go func() {
		errs, err := runFixtureBatch(t, "inviter quota", batchTimeout, fixtureStopTimeout, calls, func(rpcCtx context.Context, i int) error {
			_, err := createInvitationWithContext(rpcCtx, owner, accounts[i], fmt.Sprintf("held-%d@example.com", i))
			return err
		})
		result <- batchResult{errs, err}
	}()

	// Both requests must wait for the lock behind the holder. Without this
	// observation a batch that timed out for another reason would pass.
	err := observeLockWaiters(env.DB.Pool, lockObservationTimeout,
		fmt.Sprintf("observe %d invitation requests waiting for the %s", calls, lockName),
		`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = 'advisory'
			AND $1 = ANY(pg_blocking_pids(pid))`,
		func(waiting int) (bool, error) { return waiting == calls, nil }, holderPID)
	if err != nil {
		t.Fatal(err)
	}

	var got batchResult
	select {
	case got = <-result:
	case <-time.After(batchTimeout + 2*fixtureStopTimeout):
		t.Fatal("the batch did not report its timeout while the lock was held")
	}
	if got.err == nil {
		t.Fatalf("the batch reported no timeout while the %s was held; results: %v", lockName, got.errs)
	}
	for _, want := range []string{"inviter quota batch", fmt.Sprintf("%d of %d calls did not return within %s", calls, calls, batchTimeout), "were canceled and returned"} {
		if !strings.Contains(got.err.Error(), want) {
			t.Errorf("diagnostic %q does not contain %q", got.err, want)
		}
	}

	// The workers returned while the holder is still in place: the lock is
	// still held, and the canceled requests no longer wait for it.
	holdCtx, cancel := context.WithTimeout(t.Context(), lockObservationTimeout)
	defer cancel()
	probe, err := env.DB.Pool.Begin(holdCtx)
	if err != nil {
		t.Fatalf("begin the probe transaction: %v", err)
	}
	defer func() { _ = probe.Rollback(context.WithoutCancel(holdCtx)) }()
	var acquired bool
	if err := probe.QueryRow(holdCtx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`, lockKey).Scan(&acquired); err != nil {
		t.Fatalf("probe the %s: %v", lockName, err)
	}
	if acquired {
		t.Errorf("the holder no longer holds the %s after the batch returned", lockName)
	}
	waitAdvisoryWaiters(t, env, 0)
	if n := totalInvitationRows(t, env); n != 0 {
		t.Errorf("%d invitation rows, want 0: the canceled requests store none", n)
	}
	rollbackLockHolder(t, tx)
}

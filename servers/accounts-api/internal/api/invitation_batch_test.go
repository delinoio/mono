// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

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

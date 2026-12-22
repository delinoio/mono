// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// These tests use the limits that the contract documents: 30 invitations for
// each inviter and 5 for each address in 24 hours. They are written as
// literals on purpose, so a change of a limit constant fails them.
const (
	rateInviterLimit = 30
	rateEmailLimit   = 5
)

const rateMessage = "too many invitations; try again later"

func createInvitation(p person, accountID, addr string) (*accountsv1.BillingAccountInvitation, error) {
	return createInvitationWithContext(ctx(), p, accountID, addr)
}

// createInvitationWithContext is createInvitation for a caller that owns the
// request context, such as a lock-wait fixture that cancels a stalled RPC.
func createInvitationWithContext(rpcCtx context.Context, p person, accountID, addr string) (*accountsv1.BillingAccountInvitation, error) {
	resp, err := p.Client.CreateInvitation(rpcCtx, connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: addr, Role: roleViewer,
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetInvitation(), nil
}

func revokeInvitation(t *testing.T, p person, accountID, invitationID string) {
	t.Helper()
	if _, err := p.Client.RevokeInvitation(ctx(), connect.NewRequest(&accountsv1.RevokeInvitationRequest{
		BillingAccountId: accountID, InvitationId: invitationID,
	})); err != nil {
		t.Fatalf("RevokeInvitation: %v", err)
	}
}

// inviteAndRevoke creates and revokes an invitation, which does not reset a
// limit.
func inviteAndRevoke(t *testing.T, p person, accountID, addr string) {
	t.Helper()
	inv, err := createInvitation(p, accountID, addr)
	if err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	revokeInvitation(t, p, accountID, inv.GetInvitationId())
}

func totalInvitationRows(t *testing.T, env *testenv.Env) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_account_invitations`).Scan(&n); err != nil {
		t.Fatalf("count invitations: %v", err)
	}
	return n
}

// wantRateLimited asserts the resource_exhausted error of a rejected call. The
// message is the same for both limits.
func wantRateLimited(t *testing.T, err error) {
	t.Helper()
	wantCode(t, err, connect.CodeResourceExhausted)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Message() != rateMessage {
		t.Fatalf("message of the rate limit error = %v, want %q", err, rateMessage)
	}
}

// rateLimitRecords returns the invitation_rate_limited log records.
func rateLimitRecords(t *testing.T, env *testenv.Env) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(env.Logs.String(), "\n") {
		if !strings.Contains(line, `"invitation_rate_limited"`) {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("parse log record: %v", err)
		}
		records = append(records, record)
	}
	return records
}

// The sixth invitation to one address in 24 hours fails, also when every
// earlier invitation was revoked. The failed call sends no email and stores no
// row. Invitations count for 24 hours.
func TestInvitationLimitPerAddress(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	for i := 0; i < rateEmailLimit; i++ {
		inviteAndRevoke(t, owner, accountID, "a@example.com")
	}
	_, err := createInvitation(owner, accountID, "a@example.com")
	wantRateLimited(t, err)
	if n := len(env.Email.Messages()); n != rateEmailLimit {
		t.Errorf("%d emails, want %d: the rejected call sends none", n, rateEmailLimit)
	}
	if n := totalInvitationRows(t, env); n != rateEmailLimit {
		t.Errorf("%d invitation rows, want %d: the rejected call stores none", n, rateEmailLimit)
	}
	// The key of an address ignores the case, so a variant counts the same.
	_, err = createInvitation(owner, accountID, "A@Example.com")
	wantRateLimited(t, err)
	// Another address is not affected.
	inviteAndRevoke(t, owner, accountID, "b@example.com")

	env.Clock.Advance(23 * time.Hour)
	_, err = createInvitation(owner, accountID, "a@example.com")
	wantRateLimited(t, err)

	env.Clock.Advance(time.Hour + time.Minute)
	if _, err := createInvitation(owner, accountID, "a@example.com"); err != nil {
		t.Fatalf("CreateInvitation after the invitations aged out: %v", err)
	}
}

// The address limit counts the invitations of every inviter and every billing
// account.
func TestInvitationLimitPerAddressAcrossInviters(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	first := newPerson(env, "first")
	second := newPerson(env, "second")
	firstAccount := createAccount(t, first, "First").GetBillingAccountId()
	secondAccount := createAccount(t, second, "Second").GetBillingAccountId()

	for i := 0; i < 3; i++ {
		inviteAndRevoke(t, first, firstAccount, "victim@example.com")
	}
	for i := 0; i < rateEmailLimit-3; i++ {
		inviteAndRevoke(t, second, secondAccount, "victim@example.com")
	}
	_, err := createInvitation(second, secondAccount, "victim@example.com")
	wantRateLimited(t, err)
	_, err = createInvitation(first, firstAccount, "victim@example.com")
	wantRateLimited(t, err)
	if n := len(env.Email.Messages()); n != rateEmailLimit {
		t.Errorf("%d emails, want %d", n, rateEmailLimit)
	}
}

// The inviter limit counts across billing accounts and revoked invitations.
func TestInvitationLimitPerInviterAcrossAccounts(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	var accounts []string
	for i := 0; i < 3; i++ {
		accounts = append(accounts, createAccount(t, owner, fmt.Sprintf("Team %d", i)).GetBillingAccountId())
	}
	for i := 0; i < rateInviterLimit; i++ {
		inviteAndRevoke(t, owner, accounts[i%len(accounts)], fmt.Sprintf("guest-%d@example.com", i))
	}
	for _, accountID := range accounts {
		_, err := createInvitation(owner, accountID, "one-more@example.com")
		wantRateLimited(t, err)
	}
	if n := len(env.Email.Messages()); n != rateInviterLimit {
		t.Errorf("%d emails, want %d", n, rateInviterLimit)
	}
	if n := totalInvitationRows(t, env); n != rateInviterLimit {
		t.Errorf("%d invitation rows, want %d", n, rateInviterLimit)
	}
	// Another inviter is not affected.
	other := newPerson(env, "other")
	otherAccount := createAccount(t, other, "Other").GetBillingAccountId()
	if _, err := createInvitation(other, otherAccount, "one-more@example.com"); err != nil {
		t.Fatalf("CreateInvitation of another inviter: %v", err)
	}

	env.Clock.Advance(24*time.Hour + time.Minute)
	if _, err := createInvitation(owner, accounts[0], "one-more@example.com"); err != nil {
		t.Fatalf("CreateInvitation after the invitations aged out: %v", err)
	}
}

// overlapAtQuotaLock holds one invitation quota advisory lock on a dedicated
// connection, starts every call, and waits until PostgreSQL reports that all
// of them wait for that lock behind the holder at once. Only then does it
// release the lock and return the results of the calls in order.
//
// It proves that the transactions overlap at the shared quota lock. A test
// that only starts goroutines and waits for them also passes when the pool
// serializes the requests (pool_max_conns=1), which hides a missing lock. The
// caller's environment must have opted in with
// testenv.WithMinPoolConns(stagedRequestConns) so each staged request can hold
// a pooled connection while it waits.
//
// The failure names the unmet condition: how many of the calls reached the
// lock, the pool capacity, or the call that returned before it waited.
func overlapAtQuotaLock(t *testing.T, env *testenv.Env, lockName, lockPrefix, lockKey string, calls ...func(ctx context.Context) error) []error {
	t.Helper()
	tx := beginDedicatedHolder(t, env)
	var holderPID int
	if err := tx.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&holderPID); err != nil {
		t.Fatalf("read lock holder pid: %v", err)
	}
	execTx(t, tx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockPrefix+lockKey)

	done := make([]<-chan error, len(calls))
	for i, call := range calls {
		var stop func()
		done[i], stop = startFixtureRPC(t, lockRPCTimeout, call)
		// Stops run before the holder rollback cleanup, so a stalled call is
		// canceled while the lock is still held and returns before teardown.
		defer stop()
	}

	// A call can finish before it waits, for example on a validation error.
	lastWaiting := -1
	err := observeLockWaiters(env.DB.Pool, lockObservationTimeout,
		fmt.Sprintf("observe %d calls waiting for the %s", len(calls), lockName),
		`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = 'advisory'
			AND $1 = ANY(pg_blocking_pids(pid))`,
		func(waiting int) (bool, error) {
			lastWaiting = waiting
			for i, ch := range done {
				select {
				case err := <-ch:
					return false, fmt.Errorf("call %d returned (%v) before it waited for the %s", i, err, lockName)
				default:
				}
			}
			return waiting == len(calls), nil
		}, holderPID)
	if err != nil {
		t.Fatalf("%v (last observation: %d of %d calls waited for the lock held by the fixture; database pool max connections: %d, the fixture needs at least %d)",
			err, max(lastWaiting, 0), len(calls), env.DB.Pool.Config().MaxConns, len(calls))
	}

	if err := tx.Commit(t.Context()); err != nil {
		t.Fatalf("release the %s: %v", lockName, err)
	}
	errs := make([]error, len(calls))
	for i, ch := range done {
		select {
		case errs[i] = <-ch:
		case <-time.After(lockRPCTimeout):
			t.Fatalf("call %d did not finish after the %s was released", i, lockName)
		}
	}
	return errs
}

// runFixtureBatch runs calls concurrent workers and waits for all of them
// under one deadline that derives from the test context. Every worker gets the
// batch context, so a stalled RPC is canceled when the deadline expires, when
// the test ends or when the batch fails. The workers return before the helper
// does, which keeps the fixture server and the database pool open until no
// request uses them.
//
// name says which batch this is, for example "inviter quota", so a timeout
// names the stalled batch. The result holds one error per worker. It is
// returned only after every worker has returned, so the caller can read it
// without a race. When the deadline expires the error lists the workers that
// had not returned and the result is nil. stopTimeout bounds how long the
// helper waits for the workers after it cancels their context; a worker that
// ignores the cancellation is reported instead of hanging the test binary.
//
// A cleanup also cancels the context and waits for the workers, so a test that
// leaves early (t.Fatal) still returns every request before the fixture
// cleanup closes the HTTP server and the database pool.
func runFixtureBatch(t *testing.T, name string, timeout, stopTimeout time.Duration, calls int, call func(batchCtx context.Context, i int) error) ([]error, error) {
	t.Helper()
	batchCtx, cancel := context.WithTimeout(t.Context(), timeout)
	errs := make([]error, calls)
	// returned[i] is set when worker i finished on its own: its call returned
	// while the batch context was still live and not with a deadline or
	// cancellation error. A call that returns because the deadline ended its
	// RPC is a stalled call. That includes a call that returns a
	// deadline_exceeded error from the server: Connect sends the client
	// deadline as a timeout, so the server can give up a few milliseconds
	// before the batch context expires. Counting such a call as returned
	// would race with the deadline and hide the stall (no timeout reported,
	// or fewer stalled calls than there were).
	returned := make([]atomic.Bool, calls)
	allReturned := make(chan struct{})
	var wg sync.WaitGroup
	for i := range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = call(batchCtx, i)
			// The batch context is read after the call, so a worker that
			// finished before the deadline is never counted as stalled.
			returned[i].Store(batchCtx.Err() == nil && !endedByDeadline(errs[i]))
		}()
	}
	go func() {
		wg.Wait()
		close(allReturned)
	}()
	// waitForWorkers returns whether every worker returned within stopTimeout.
	waitForWorkers := func() bool {
		timer := time.NewTimer(stopTimeout)
		defer timer.Stop()
		select {
		case <-allReturned:
			return true
		case <-timer.C:
			return false
		}
	}
	t.Cleanup(func() {
		cancel()
		if !waitForWorkers() {
			t.Errorf("fixture batch %s: the workers did not return within %s after cleanup canceled their context", name, stopTimeout)
		}
	})

	select {
	case <-allReturned:
	case <-batchCtx.Done():
	}
	// Decide from the workers that returned before the deadline. A batch whose
	// workers all finished in time at the deadline is a result, not a stall,
	// even if the deadline has already fired when this goroutine looks.
	var stalled []int
	for i := range returned {
		if !returned[i].Load() {
			stalled = append(stalled, i)
		}
	}
	if len(stalled) == 0 {
		cancel()
		if !waitForWorkers() {
			return nil, fmt.Errorf("%s batch: the workers returned in time but did not finish within %s", name, stopTimeout)
		}
		return errs, nil
	}
	cancel()
	reason := context.Cause(batchCtx)
	if reason == nil {
		// A server-side deadline ended the calls just before the batch
		// context expired.
		reason = errors.New("the calls ended with a deadline error before the batch context expired")
	}
	if !waitForWorkers() {
		return nil, fmt.Errorf("%s batch: %d of %d calls did not return within %s (%v) and still had not returned %s after cancellation; calls %v: the calls must pass their context to the RPC",
			name, len(stalled), calls, timeout, reason, stopTimeout, stalled)
	}
	return nil, fmt.Errorf("%s batch: %d of %d calls did not return within %s (%v); calls %v were canceled and returned", name, len(stalled), calls, timeout, reason, stalled)
}

// endedByDeadline reports whether a call failed because a deadline expired or
// its context was canceled, in the client or in the server that received the
// deadline from the request.
func endedByDeadline(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	code := connect.CodeOf(err)
	return code == connect.CodeDeadlineExceeded || code == connect.CodeCanceled
}

// runInvitationBurst runs the calls of one invitation burst through
// runFixtureBatch with the fixture timeout and fails the test with the batch
// diagnostic when the batch stalls. The result is the error of each call.
func runInvitationBurst(t *testing.T, name string, calls int, call func(rpcCtx context.Context, i int) error) []error {
	t.Helper()
	errs, err := runFixtureBatch(t, name, lockRPCTimeout, fixtureStopTimeout, calls, call)
	if err != nil {
		t.Fatal(err)
	}
	return errs
}

// Concurrent calls of one inviter to different addresses cannot go above the
// limit, also across billing accounts, which hold different account locks.
func TestInvitationLimitConcurrentCalls(t *testing.T) {
	t.Parallel()
	// Two staged requests each hold a pooled connection while they wait.
	env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
	owner := newPerson(env, "owner")
	accounts := []string{
		createAccount(t, owner, "Team A").GetBillingAccountId(),
		createAccount(t, owner, "Team B").GetBillingAccountId(),
	}
	const calls = 40
	errs := make([]error, calls)

	// Overlap one call per billing account at the shared inviter lock first.
	// The accounts hold different account locks, so only the inviter quota
	// lock can order them. Then the remaining calls run in one burst.
	staged := make([]func(context.Context) error, len(accounts))
	for i := range staged {
		staged[i] = func(rpcCtx context.Context) error {
			_, err := createInvitationWithContext(rpcCtx, owner, accounts[i], fmt.Sprintf("guest-%d@example.com", i))
			return err
		}
	}
	copy(errs, overlapAtQuotaLock(t, env, "inviter quota lock", "invitation_rate_inviter:", owner.ID, staged...))

	// The burst shares one deadline, and its workers return before the
	// fixture closes the server and the database pool.
	burst := runInvitationBurst(t, "inviter quota", calls-len(accounts), func(rpcCtx context.Context, j int) error {
		i := len(accounts) + j
		_, err := createInvitationWithContext(rpcCtx, owner, accounts[i%len(accounts)], fmt.Sprintf("guest-%d@example.com", i))
		return err
	})
	copy(errs[len(accounts):], burst)
	succeeded, limited := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case connect.CodeOf(err) == connect.CodeResourceExhausted:
			limited++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if succeeded != rateInviterLimit || limited != calls-rateInviterLimit {
		t.Errorf("%d calls succeeded and %d were limited, want %d and %d", succeeded, limited, rateInviterLimit, calls-rateInviterLimit)
	}
	if n := len(env.Email.Messages()); n != rateInviterLimit {
		t.Errorf("%d emails, want %d", n, rateInviterLimit)
	}
	if n := totalInvitationRows(t, env); n != rateInviterLimit {
		t.Errorf("%d invitation rows, want %d", n, rateInviterLimit)
	}
}

// Concurrent calls of different inviters to one address cannot go above the
// address limit either.
func TestInvitationLimitConcurrentCallsToOneAddress(t *testing.T) {
	t.Parallel()
	// Two staged requests each hold a pooled connection while they wait.
	env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
	const callers = 8
	const addr = "victim@example.com"
	people := make([]person, callers)
	accounts := make([]string, callers)
	for i := range people {
		people[i] = newPerson(env, "owner")
		accounts[i] = createAccount(t, people[i], "Team").GetBillingAccountId()
	}
	errs := make([]error, callers)

	// Overlap two callers with different inviters and billing accounts at the
	// shared recipient lock first: neither the inviter locks nor the account
	// locks can order them. Then the other callers run in one burst.
	staged := make([]func(context.Context) error, stagedRequestConns)
	for i := range staged {
		staged[i] = func(rpcCtx context.Context) error {
			_, err := createInvitationWithContext(rpcCtx, people[i], accounts[i], addr)
			return err
		}
	}
	copy(errs, overlapAtQuotaLock(t, env, "recipient quota lock", "invitation_rate_email:", addr, staged...))

	// The burst shares one deadline, and its workers return before the
	// fixture closes the server and the database pool.
	burst := runInvitationBurst(t, "recipient quota", callers-stagedRequestConns, func(rpcCtx context.Context, j int) error {
		i := stagedRequestConns + j
		_, err := createInvitationWithContext(rpcCtx, people[i], accounts[i], addr)
		return err
	})
	copy(errs[stagedRequestConns:], burst)
	succeeded := 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case connect.CodeOf(err) != connect.CodeResourceExhausted:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if succeeded != rateEmailLimit {
		t.Errorf("%d calls succeeded, want %d", succeeded, rateEmailLimit)
	}
	if n := len(env.Email.Messages()); n != rateEmailLimit {
		t.Errorf("%d emails, want %d", n, rateEmailLimit)
	}
}

// The rejection is logged with the account, the inviter and the limit kind,
// and never with the address.
func TestInvitationLimitLogHoldsNoAddress(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	const addr = "secret-recipient@example.com"
	for i := 0; i < rateEmailLimit; i++ {
		inviteAndRevoke(t, owner, accountID, addr)
	}
	if n := len(rateLimitRecords(t, env)); n != 0 {
		t.Fatalf("%d invitation_rate_limited records before a rejection, want 0", n)
	}
	_, err := createInvitation(owner, accountID, addr)
	wantRateLimited(t, err)

	records := rateLimitRecords(t, env)
	if len(records) != 1 {
		t.Fatalf("%d invitation_rate_limited records, want 1", len(records))
	}
	if got := records[0]["limit_kind"]; got != "email" {
		t.Errorf("limit_kind = %v, want email", got)
	}
	if records[0]["billing_account_id"] != accountID || records[0]["inviter_user_id"] != owner.ID {
		t.Errorf("record = %v, want the billing account %s and the inviter %s", records[0], accountID, owner.ID)
	}
	line := ""
	for _, l := range strings.Split(env.Logs.String(), "\n") {
		if strings.Contains(l, `"invitation_rate_limited"`) {
			line = l
		}
	}
	if strings.Contains(strings.ToLower(env.Logs.String()), "secret-recipient") {
		t.Errorf("the logs hold the address: %s", line)
	}

	// The inviter limit logs its own kind.
	other := newPerson(env, "other")
	otherAccount := createAccount(t, other, "Other").GetBillingAccountId()
	for i := 0; i < rateInviterLimit; i++ {
		if _, err := createInvitation(other, otherAccount, fmt.Sprintf("guest-%d@example.com", i)); err != nil {
			t.Fatalf("CreateInvitation: %v", err)
		}
	}
	_, err = createInvitation(other, otherAccount, "last@example.com")
	wantRateLimited(t, err)
	records = rateLimitRecords(t, env)
	if len(records) != 2 || records[1]["limit_kind"] != "inviter" {
		t.Errorf("records = %v, want the second to have limit_kind inviter", records)
	}
}

// An invitation whose email could not be sent is revoked by the compensating
// transaction and still counts, so failing sends cannot reset a limit. A
// pending duplicate keeps the already_exists error and counts nothing.
func TestInvitationLimitCountsFailedSendsAndKeepsDuplicateError(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	env.Email.SetErr(errors.New("resend down"))
	for i := 0; i < rateEmailLimit; i++ {
		_, err := createInvitation(owner, accountID, "a@example.com")
		wantCode(t, err, connect.CodeUnavailable)
	}
	env.Email.SetErr(nil)
	_, err := createInvitation(owner, accountID, "a@example.com")
	wantRateLimited(t, err)

	invite(t, owner, accountID, "b@example.com", roleViewer)
	_, err = createInvitation(owner, accountID, "b@example.com")
	wantCode(t, err, connect.CodeAlreadyExists)
	if n := totalInvitationRows(t, env); n != rateEmailLimit+1 {
		t.Errorf("%d invitation rows, want %d", n, rateEmailLimit+1)
	}
}

// Invitations below the limits are not affected: an owner revokes and invites
// again, and invites the address again after the invitation expired.
func TestInvitationLimitLeavesNormalFlowsAlone(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	const addr = "a@example.com"
	first := invite(t, owner, accountID, addr, roleViewer)
	revokeInvitation(t, owner, accountID, first.GetInvitationId())
	second := invite(t, owner, accountID, addr, roleViewer)

	env.Clock.Advance(8 * 24 * time.Hour)
	retry := invite(t, owner, accountID, addr, roleViewer)
	retryID := retry.GetInvitationId()
	if retryID == "" || retryID == first.GetInvitationId() || retryID == second.GetInvitationId() {
		t.Fatalf("retry invitation ID = %q, want a new ID", retryID)
	}
	retryCreateTime := retry.GetCreateTime().AsTime()
	if oldExpiry := second.GetExpireTime().AsTime(); !retryCreateTime.After(oldExpiry) {
		t.Fatalf("retry creation time = %v, want a time after the previous expiry %v", retryCreateTime, oldExpiry)
	}

	var pending bool
	var expireTime time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT accept_time IS NULL AND revoke_time IS NULL, expire_time
		FROM billing_account_invitations WHERE billing_account_id = $1 AND invitation_id = $2 AND email = $3`,
		accountID, retryID, addr).Scan(&pending, &expireTime); err != nil {
		t.Fatalf("read retry invitation %q: %v", retryID, err)
	}
	if !pending {
		t.Errorf("retry invitation %q is not pending", retryID)
	}
	wantExpiry := retryCreateTime.Add(7 * 24 * time.Hour)
	if !expireTime.Equal(wantExpiry) {
		t.Errorf("stored retry expiry = %v, want %v", expireTime, wantExpiry)
	}
	if got := retry.GetExpireTime().AsTime(); !got.Equal(wantExpiry) {
		t.Errorf("response retry expiry = %v, want %v", got, wantExpiry)
	}
	if n := len(rateLimitRecords(t, env)); n != 0 {
		t.Errorf("%d invitation_rate_limited records, want 0", n)
	}
}

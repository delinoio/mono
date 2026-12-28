// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func mustStartPolarCheckout(t *testing.T, env *testenv.Env, accountID, userID string) polar.Customer {
	t.Helper()
	_, err := env.Credit(userID).StartSubscription(t.Context(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: accountID}))
	wantCode(t, err, 0)
	customer, ok := env.Polar.Customer(accountID)
	if !ok {
		t.Fatal("checkout did not create a Polar customer")
	}
	return customer
}

func removePolarBillingMember(t *testing.T, caller person, accountID, userID string) {
	t.Helper()
	_, err := caller.Client.RemoveMember(t.Context(), connect.NewRequest(&accountsv1.RemoveMemberRequest{
		BillingAccountId: accountID, UserId: userID,
	}))
	wantCode(t, err, 0)
}

func transferPolarBillingOwnership(t *testing.T, caller person, accountID, userID string) {
	t.Helper()
	_, err := caller.Client.TransferOwnership(t.Context(), connect.NewRequest(&accountsv1.TransferOwnershipRequest{
		BillingAccountId: accountID, UserId: userID,
	}))
	wantCode(t, err, 0)
}

func assertSyncedPolarOwner(t *testing.T, env *testenv.Env, accountID, customerID string, owner person) {
	t.Helper()
	members := env.Polar.CustomerMembers(customerID)
	if len(members) != 1 || members[0].Role != polar.MemberRoleOwner || members[0].Email != owner.Email {
		t.Fatalf("Polar members = %+v, want only the current owner %s", members, owner.Email)
	}
	var tracked string
	var pending bool
	err := env.DB.Pool.QueryRow(t.Context(), `SELECT owner_user_id, pending_sync_time IS NOT NULL
		FROM polar_owner_sync WHERE billing_account_id = $1`, accountID).Scan(&tracked, &pending)
	if err != nil || pending || tracked != owner.ID {
		t.Fatalf("owner sync tracking = %q, pending %v, %v; want %q, settled", tracked, pending, err, owner.ID)
	}
}

func assertPolarOwnerRetry(t *testing.T, env *testenv.Env, accountID string) {
	t.Helper()
	var scheduled bool
	err := env.DB.Pool.QueryRow(t.Context(), `SELECT COALESCE(pending_sync_time > last_attempt_time, false)
		FROM polar_owner_sync WHERE billing_account_id = $1`, accountID).Scan(&scheduled)
	if err != nil || !scheduled {
		t.Fatalf("future retry = %v, %v", scheduled, err)
	}
}

func TestPolarOwnerRemovalCleansAllPagesBeforeUpdatingOwner(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	customer := mustStartPolarCheckout(t, env, f.AccountID, f.Admin.ID)
	env.Polar.AddCustomerMember(customer.ID, f.Owner.Email, polar.MemberRoleBillingManager)
	for i := range 100 {
		env.Polar.AddCustomerMember(customer.ID, fmt.Sprintf("extra-%d@example.com", i), polar.MemberRoleMember)
	}

	start := len(env.Polar.Requests())
	removePolarBillingMember(t, f.Owner, f.AccountID, f.Viewer.ID)
	env.Billing.RunOnce(t.Context())
	if got := len(env.Polar.Requests()); got != start {
		t.Fatalf("removing a different member made %d Polar calls", got-start)
	}

	removePolarBillingMember(t, f.Owner, f.AccountID, f.Admin.ID)
	if got := len(env.Polar.Requests()); got != start {
		t.Fatalf("member RPC made %d Polar calls before the worker ran", got-start)
	}
	env.Billing.RunOnce(t.Context())
	assertSyncedPolarOwner(t, env, f.AccountID, customer.ID, f.Owner)

	requests := env.Polar.Requests()[start:]
	if len(requests) != 105 {
		t.Fatalf("made %d requests, want customer lookup, two member pages, 101 deletions and one patch", len(requests))
	}
	if requests[1].Method != http.MethodGet || requests[1].Query != "page=1&limit=100" ||
		requests[2].Method != http.MethodGet || requests[2].Query != "page=2&limit=100" {
		t.Fatalf("member page requests = %+v", requests[1:3])
	}
	for _, req := range requests[3 : len(requests)-1] {
		if req.Method != http.MethodDelete {
			t.Fatalf("expected delete before patch, got %+v", req)
		}
	}
	if requests[len(requests)-1].Method != http.MethodPatch {
		t.Fatal("the final call did not update the owner")
	}
}

func TestPolarOwnerRetriesWithLatestOwnerAndCleansWithoutEmail(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	customer := mustStartPolarCheckout(t, env, f.AccountID, f.Admin.ID)
	extra := env.Polar.AddCustomerMember(customer.ID, f.Viewer2.Email, polar.MemberRoleBillingManager)
	key := http.MethodGet + " /v1/customers/" + customer.ID + "/members"
	env.Polar.Fail(key, &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "Unavailable"})
	transferPolarBillingOwnership(t, f.Owner, f.AccountID, f.Viewer.ID)
	env.Billing.RunOnce(t.Context())
	assertPolarOwnerRetry(t, env, f.AccountID)
	if got := len(env.Polar.CustomerMembers(customer.ID)); got != 2 {
		t.Fatalf("member count after failed list = %d", got)
	}

	// A new transfer is due immediately, even when the earlier attempt was
	// deferred. The new owner's missing email must not block removing access.
	env.Polar.Fail(key, nil)
	env.Directory.Set(f.Viewer2.ID, directoryUser(""))
	deletion := http.MethodDelete + " /v1/customers/" + customer.ID + "/members/" + extra.ID
	env.Polar.Respond(deletion, http.StatusOK, "{}")
	transferPolarBillingOwnership(t, f.Viewer, f.AccountID, f.Viewer2.ID)
	env.Billing.RunOnce(t.Context())
	assertPolarOwnerRetry(t, env, f.AccountID)
	if got := len(env.Polar.CustomerMembers(customer.ID)); got != 2 {
		t.Fatalf("member count after an unconfirmed deletion = %d", got)
	}
	env.Polar.Respond(deletion, 0, "")
	retryPolarOwnerNow(t, env, f.AccountID)
	env.Billing.RunOnce(t.Context())
	assertPolarOwnerRetry(t, env, f.AccountID)
	members := env.Polar.CustomerMembers(customer.ID)
	if len(members) != 1 || members[0].Email != f.Admin.Email {
		t.Fatalf("members while awaiting primary email = %+v", members)
	}
	logs := env.Logs.String()
	if !strings.Contains(logs, `"error_code":"503"`) || !strings.Contains(logs, `"error_code":"owner_email_missing"`) ||
		!strings.Contains(logs, `"error_code":"provider_unconfirmed"`) ||
		strings.Contains(logs, f.Viewer2.Email) || strings.Contains(logs, f.Admin.Email) {
		t.Fatal("owner sync failures must report codes without email addresses")
	}

	// Polar can return a normalized email with a lower-case domain.
	address := strings.Replace(f.Viewer2.Email, "@example.com", "@EXAMPLE.COM", 1)
	env.Directory.Set(f.Viewer2.ID, directoryUser(address))
	retryPolarOwnerNow(t, env, f.AccountID)
	env.Billing.RunOnce(t.Context())
	assertSyncedPolarOwner(t, env, f.AccountID, customer.ID, f.Viewer2)
}

func retryPolarOwnerNow(t *testing.T, env *testenv.Env, accountID string) {
	t.Helper()
	if _, err := env.DB.Pool.Exec(t.Context(), `UPDATE polar_owner_sync SET pending_sync_time = statement_timestamp()
		WHERE billing_account_id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
}

func TestPolarOwnerRecoversAfterFailedReplacementCheckout(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	original := mustStartPolarCheckout(t, env, f.AccountID, f.Owner.ID)
	injectMemberDeleteFailure(t, env)
	_, err := f.Owner.Client.DeleteBillingAccount(t.Context(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodeInternal)
	if _, err := env.DB.Pool.Exec(t.Context(), `DROP TRIGGER fail_member_delete ON billing_account_members`); err != nil {
		t.Fatal(err)
	}
	const checkoutRoute = "POST /v1/checkouts/"
	env.Polar.Fail(checkoutRoute, &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "Unavailable"})
	_, err = env.Credit(f.Admin.ID).StartSubscription(t.Context(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, connect.CodeUnavailable)
	replacement, exists := env.Polar.Customer(f.AccountID)
	if !exists || replacement.ID == original.ID {
		t.Fatalf("replacement customer = %+v, exists %v", replacement, exists)
	}
	if members := env.Polar.CustomerMembers(replacement.ID); len(members) != 1 || members[0].Email != f.Admin.Email {
		t.Fatalf("replacement members after a failed checkout = %+v", members)
	}
	removePolarBillingMember(t, f.Admin, f.AccountID, f.Admin.ID)
	env.Billing.RunOnce(t.Context())
	assertSyncedPolarOwner(t, env, f.AccountID, replacement.ID, f.Owner)
}

func TestPolarOwnerPersonalAndBillingAccountDeletion(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	customer := mustStartPolarCheckout(t, env, f.AccountID, f.Admin.ID)
	_, err := env.AccountClient(env.Issuer.UserToken(t, f.Admin.ID)).DeleteAccount(t.Context(), connect.NewRequest(&accountsv1.DeleteAccountRequest{}))
	wantCode(t, err, 0)
	env.Billing.RunOnce(t.Context())
	assertSyncedPolarOwner(t, env, f.AccountID, customer.ID, f.Owner)

	transferPolarBillingOwnership(t, f.Owner, f.AccountID, f.Viewer.ID)
	_, err = f.Viewer.Client.DeleteBillingAccount(t.Context(), connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
	wantCode(t, err, 0)
	calls := len(env.Polar.Requests())
	env.Billing.RunOnce(t.Context())
	if got := len(env.Polar.Requests()); got != calls {
		t.Fatalf("closed account made %d owner reconciliation calls", got-calls)
	}
	var exists bool
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM polar_owner_sync WHERE billing_account_id = $1)`,
		f.AccountID).Scan(&exists); err != nil || exists {
		t.Fatalf("closed account tracking exists = %v, %v", exists, err)
	}
}

func TestPolarOwnerSerializesProviderCallsAndPreservesNewRequests(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.WithMinPoolConns(3))
	f := newFixture(t, env)
	customer := mustStartPolarCheckout(t, env, f.AccountID, f.Admin.ID)
	transferPolarBillingOwnership(t, f.Owner, f.AccountID, f.Viewer.ID)

	started := make(chan struct{})
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	var gated atomic.Bool
	env.Directory.SetOnUser(func() {
		if gated.CompareAndSwap(false, true) {
			close(started)
			<-resume
		}
	})
	firstDone, stopFirst := startFixtureRPC(t, lockRPCTimeout, func(ctx context.Context) error {
		env.Billing.RunOnce(ctx)
		return ctx.Err()
	})
	t.Cleanup(func() {
		release()
		stopFirst()
	})
	select {
	case <-started:
	case <-time.After(lockRPCTimeout):
		t.Fatal("the worker did not reach the directory lookup")
	}

	transferPolarBillingOwnership(t, f.Viewer, f.AccountID, f.Viewer2.ID)
	calls := len(env.Polar.Requests())
	secondDone, stopSecond := startFixtureRPC(t, lockRPCTimeout, func(ctx context.Context) error {
		env.Billing.RunOnce(ctx)
		return ctx.Err()
	})
	t.Cleanup(stopSecond)
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
	if got := len(env.Polar.Requests()); got != calls {
		t.Fatalf("concurrent reconciliation made %d Polar calls while the first held the lock", got-calls)
	}

	release()
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	var pending bool
	err := env.DB.Pool.QueryRow(t.Context(), `SELECT pending_sync_time IS NOT NULL FROM polar_owner_sync
		WHERE billing_account_id = $1`, f.AccountID).Scan(&pending)
	if err != nil || !pending {
		t.Fatalf("the first worker lost the new request: pending %v, %v", pending, err)
	}
	env.Billing.RunOnce(t.Context())
	assertSyncedPolarOwner(t, env, f.AccountID, customer.ID, f.Viewer2)
}

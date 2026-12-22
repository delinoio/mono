// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// A confirmed delivery failure triggers a compensating revocation that waits
// for the billing account lock. The provider fixture holds that lock while it
// rejects the send, then moves the clock and releases the lock once the
// revocation waits. An invitation that expired during the wait stays expired
// without a revoke time or audit event; a still pending one is revoked.
func TestInvitationDeliveryFailureCompensationAfterLockWait(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		advance     time.Duration
		wantRevoked bool
	}{
		{name: "expired while waiting for the lock", advance: api.InvitationLifetime + time.Second},
		{name: "pending after the wait", advance: time.Hour, wantRevoked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var env *testenv.Env
			var accountID string
			holderErr := make(chan error, 2)
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				holdAccountLockThenAdvance(env, accountID, tc.advance, lockObservationTimeout, holderErr)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"name":"validation_error","message":"rejected"}`))
			}))
			t.Cleanup(provider.Close)
			env = testenv.NewWithResend(t, provider.URL)
			owner := newPerson(env, "owner")
			accountID = createAccount(t, owner, "Team").GetBillingAccountId()

			_, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
				BillingAccountId: accountID, Email: "rejected@example.com", Role: roleViewer,
			}))
			if err == nil {
				t.Fatal("CreateInvitation succeeded after a confirmed delivery failure")
			}
			select {
			case err := <-holderErr:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("the lock holder did not finish")
			}

			var revoked *time.Time
			if err := env.DB.Pool.QueryRow(ctx(), `SELECT revoke_time FROM billing_account_invitations
				WHERE billing_account_id = $1`, accountID).Scan(&revoked); err != nil {
				t.Fatal(err)
			}
			wantAudits := 0
			if tc.wantRevoked {
				wantAudits = 1
			}
			if (revoked != nil) != tc.wantRevoked {
				t.Fatalf("revoke_time = %v, want set: %v", revoked, tc.wantRevoked)
			}
			if n := auditRowCount(t, env, accountID, api.AuditInvitationRevoked); n != wantAudits {
				t.Fatalf("%d invitation_revoked audit rows, want %d", n, wantAudits)
			}
		})
	}
}

// holdAccountLockThenAdvance locks the billing account and returns. In the
// background it waits until another session blocks on the lock, advances the
// clock and commits, then sends the outcome to result. The holder uses its own
// connection, outside the application pool, so the compensation can still get
// a pooled connection and wait on the row lock when the pool has one
// connection. The connection is closed on every path.
//
// The lock query runs inside the caller's HTTP handler, so it has its own
// deadline, acquireTimeout. When another session holds the row past that
// deadline, the query fails with an "acquire account lock" error on result and
// the handler returns, so httptest.Server.Close does not wait on it. The commit
// has a separate deadline, so a stalled commit cannot keep the dedicated
// connection open: release runs after it and closes the connection.
func holdAccountLockThenAdvance(env *testenv.Env, accountID string, advance, acquireTimeout time.Duration,
	result chan<- error) {
	tx, release, err := openDedicatedHolder(env)
	if err != nil {
		result <- err
		return
	}
	acquireCtx, cancelAcquire := context.WithTimeout(context.Background(), acquireTimeout)
	defer cancelAcquire()
	var holderPID, locked int
	if err := tx.QueryRow(acquireCtx, `SELECT pg_backend_pid(), 1 FROM billing_accounts
		WHERE billing_account_id = $1 FOR UPDATE`, accountID).Scan(&holderPID, &locked); err != nil {
		release()
		result <- fmt.Errorf("acquire account lock: %w", err)
		return
	}
	go func() {
		defer release()
		err := observeLockWaiters(env.DB.Pool, lockObservationTimeout, "observe the compensation waiting for the account lock",
			`SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock'
				AND $1 = ANY(pg_blocking_pids(pid))`,
			func(waiting int) (bool, error) { return waiting > 0, nil }, holderPID)
		if err != nil {
			result <- err
			return
		}
		env.Clock.Advance(advance)
		commitCtx, cancelCommit := context.WithTimeout(context.Background(), lockObservationTimeout)
		defer cancelCommit()
		if err := tx.Commit(commitCtx); err != nil {
			result <- fmt.Errorf("commit account lock holder: %w", err)
			return
		}
		result <- nil
	}()
}

// A stalled lock query in the provider fixture returns an acquisition-deadline
// error and lets the provider close while another session still holds the
// account row.
func TestInvitationProviderFixtureBoundsLockAcquisition(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	// A separate session holds the account row for the whole test.
	blocker := beginDedicatedHolder(t, env)
	blockerCtx, cancel := context.WithTimeout(t.Context(), lockObservationTimeout)
	defer cancel()
	var locked int
	if err := blocker.QueryRow(blockerCtx, `SELECT 1 FROM billing_accounts
		WHERE billing_account_id = $1 FOR UPDATE`, accountID).Scan(&locked); err != nil {
		t.Fatalf("hold the account row: %v", err)
	}

	holderErr := make(chan error, 2)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		holdAccountLockThenAdvance(env, accountID, 0, time.Second, holderErr)
		w.WriteHeader(http.StatusUnprocessableEntity)
	}))
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		resp, err := http.Get(provider.URL)
		if err == nil {
			_ = resp.Body.Close()
		}
		provider.Close()
	}()

	select {
	case <-closed:
	case <-time.After(lockObservationTimeout):
		t.Fatal("the provider did not close while the account row was still held")
	}
	select {
	case err := <-holderErr:
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "acquire account lock") {
			t.Fatalf("lock holder error = %v, want an acquisition deadline error", err)
		}
		t.Log(err)
	default:
		t.Fatal("the lock holder reported no result before the provider closed")
	}
}

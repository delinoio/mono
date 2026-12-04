// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestPostCommitBillingUnlink(t *testing.T) {
	t.Parallel()
	type waitKind int
	const (
		poolWait waitKind = iota
		rowLock
		lateAdmission
		clientCancel
	)
	for _, tc := range []struct {
		name      string
		wait      waitKind
		lockTable string
		deleteOrg bool
	}{
		{name: "pool deadline", wait: poolWait},
		{name: "transfer organization lock", wait: rowLock, lockTable: "organizations"},
		{name: "delete pending row lock", wait: rowLock, lockTable: "billing_pending_unlinks", deleteOrg: true},
		{name: "late admission after drain", wait: lateAdmission},
		{name: "client cancellation", wait: clientCancel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			billingCtx, stopBilling := context.WithCancel(t.Context())
			defer stopBilling()
			clock := testenv.NewClock()
			accounts := accountstest.New(t, clock.Now)
			accounts.AddAccount(testenv.TestBillingAccountID, "Fixture account", map[string]accountsv1.BillingAccountRole{"owner": accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
			env := testenv.NewWithClock(t, clock, testenv.WithAccounts(accounts), func(o *app.Options) {
				o.BillingUnlinkContext = billingCtx
				if tc.wait == poolWait {
					o.Timing.PostCommitUnlinkTimeout = time.Second
				}
				timing := billing.DefaultStatusTiming()
				timing.Tick = time.Hour
				o.BillingStatusTiming = &timing
			})
			org := env.NewUnlinkedOrg("owner")
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			if _, err := org.OwnerClient.Billing.LinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{
				OrganizationId: org.ID, BillingAccountId: testenv.TestBillingAccountID,
			})); err != nil {
				t.Fatal(err)
			}
			// Serve the same app through the production HTTP drain. Leaving
			// its workers stopped makes the immediate attempt the only
			// contender for the pending row until the restart below.
			env.Stop()
			committed := make(chan struct{})
			proceed := make(chan struct{})
			release := sync.OnceFunc(func() { close(proceed) })
			defer release()
			env.App.Service.Billing.OnChange(func() {
				close(committed)
				<-proceed
			})

			requestCtx := make(chan context.Context, 1)
			handled := make(chan struct{})
			handler := env.App.Handler()
			srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestCtx <- r.Context()
				defer close(handled)
				handler.ServeHTTP(w, r)
			}), env.Logger)
			defer srv.Close()
			listener := shutdownTestListener(t)
			serverCtx, stopServer := context.WithCancel(t.Context())
			defer stopServer()
			startUsage := make(chan error, 1)
			allowUsage := make(chan struct{})
			resumeUsage := sync.OnceFunc(func() { close(allowUsage) })
			defer resumeUsage()
			usage := &fakeUsage{drain: func(ctx context.Context) error {
				startUsage <- billingCtx.Err()
				select {
				case <-allowUsage:
				case <-ctx.Done():
					return ctx.Err()
				}
				return env.App.DrainUsage(ctx)
			}, flush: env.App.FlushUsageFinal}
			served := make(chan error, 1)
			serverExited := make(chan struct{})
			go func() {
				defer close(serverExited)
				served <- runServers(serverCtx, func() {}, srv, listener, env.Logger, 100*time.Millisecond,
					func() {}, stopBilling, usage, nil, nil)
			}()
			// Runs on every exit, including early t.Fatal, before the cleanup
			// that stops the app and closes the pool.
			defer func() {
				release()
				resumeUsage()
				stopServer()
				joinShutdownServer(t, serverExited)
			}()

			client := ownsandv1connect.NewOrganizationServiceClient(http.DefaultClient, "http://"+listener.Addr().String())
			callCtx, cancelCall := context.WithCancel(ctx)
			defer cancelCall()
			rpc := make(chan error, 1)
			go func() {
				if tc.deleteOrg {
					req := connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})
					req.Header().Set("Authorization", "Bearer "+testenv.UserToken(org.Owner))
					_, err := client.DeleteOrganization(callCtx, req)
					rpc <- err
					return
				}
				req := connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: org.ID, UserId: org.Admin})
				req.Header().Set("Authorization", "Bearer "+testenv.UserToken(org.Owner))
				_, err := client.TransferOwnership(callCtx, req)
				rpc <- err
			}()
			serverRequest := waitForShutdownTest(t, requestCtx)
			waitForShutdownTest(t, committed)

			pool := env.DB.Pool
			observer, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close(t.Context())
			var owner string
			if err := observer.QueryRow(ctx, "SELECT COALESCE((SELECT user_id FROM memberships WHERE organization_id = $1 AND role = $2), '')",
				org.ID, int16(ownsandv1.Role_ROLE_OWNER)).Scan(&owner); err != nil {
				t.Fatal(err)
			}
			wantOwner := org.Admin
			if tc.deleteOrg {
				wantOwner = ""
				var exists bool
				if err := observer.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM organizations WHERE organization_id = $1)", org.ID).Scan(&exists); err != nil || exists {
					t.Fatalf("organization exists after deletion = %t, err %v", exists, err)
				}
			}
			if owner != wantOwner {
				t.Fatalf("committed owner = %q, want %q", owner, wantOwner)
			}
			checkPendingUnlink(t, observer, org.ID, true)

			switch tc.wait {
			case poolWait:
				waitForUnlinkPoolDeadline(t, ctx, pool, release, rpc)
				if !strings.Contains(env.Logs.String(), "context deadline exceeded") {
					t.Fatal("pool wait did not report the attempt deadline")
				}
			case rowLock:
				lock, err := observer.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Rollback(t.Context())
				if _, err := lock.Exec(ctx, fmt.Sprintf("SELECT 1 FROM %s WHERE organization_id = $1 FOR UPDATE", tc.lockTable), org.ID); err != nil {
					t.Fatal(err)
				}
				release()
				waitForUnlinkLock(t, ctx, pool, observer.PgConn().PID(), tc.lockTable)
				stopServer()
				if err := waitForShutdownTest(t, startUsage); !errors.Is(err, context.Canceled) {
					t.Fatalf("billing context at start of usage finishing = %v", err)
				}
				waitForShutdownTest(t, handled)
				waitForUnlinkPoolRelease(t, pool)
				if calls := accounts.Calls(accountstest.MethodUnlinkOrganization); calls != 0 {
					t.Fatalf("Accounts unlink calls while the row is still locked = %d", calls)
				}
				if err := lock.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
			case lateAdmission:
				stopServer()
				if err := waitForShutdownTest(t, startUsage); !errors.Is(err, context.Canceled) {
					t.Fatalf("billing context at start of usage finishing = %v", err)
				}
				before := pool.Stat()
				release()
				waitForShutdownTest(t, handled)
				after := pool.Stat()
				if before.AcquireCount() != after.AcquireCount() || before.CanceledAcquireCount() != after.CanceledAcquireCount() {
					t.Fatal("attempt reached the pool after the public drain")
				}
			case clientCancel:
				cancelCall()
				waitForShutdownTest(t, serverRequest.Done())
				release()
				waitForShutdownTest(t, handled)
			}

			resumeUsage()
			stopServer()
			if err := waitForShutdownTest(t, served); err != nil {
				t.Fatal(err)
			}
			if tc.wait != clientCancel {
				checkPendingUnlink(t, observer, org.ID, true)
				if calls := accounts.Calls(accountstest.MethodUnlinkOrganization); calls != 0 {
					t.Fatalf("Accounts unlink calls before retry = %d", calls)
				}
				env.Restart()
				env.WaitForLease()
				if err := env.App.Service.Billing.RetryPendingUnlinks(ctx); err != nil {
					t.Fatalf("lease holder retry: %v", err)
				}
			}
			checkPendingUnlink(t, observer, org.ID, false)
			if calls := accounts.Calls(accountstest.MethodUnlinkOrganization); calls != 1 {
				t.Fatalf("total Accounts unlink calls = %d, want 1", calls)
			}
			if _, _, linked := accounts.Link(org.ID); linked {
				t.Fatal("Accounts kept its billing link")
			}
		})
	}
}

func waitForUnlinkPoolDeadline(t *testing.T, ctx context.Context, pool *pgxpool.Pool, release func(), rpc <-chan error) {
	t.Helper()
	for range pool.Config().MaxConns {
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
	}
	canceled := pool.Stat().CanceledAcquireCount()
	release()
	if err := waitForShutdownTest(t, rpc); err != nil {
		t.Fatalf("committed RPC returned %v", err)
	}
	if got := pool.Stat().CanceledAcquireCount() - canceled; got != 1 {
		t.Fatalf("canceled pool waits = %d, want 1", got)
	}
}

// pgx destroys a canceled connection asynchronously. Wait for that cleanup
// while the blocking transaction still holds its row lock.
func waitForUnlinkPoolRelease(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for pool.Stat().AcquiredConns() != 0 {
		select {
		case <-ctx.Done():
			t.Fatal("pool still has an acquired connection while the row is locked")
		case <-ticker.C:
		}
	}
}

func checkPendingUnlink(t *testing.T, observer *pgx.Conn, orgID string, want bool) {
	t.Helper()
	var pending bool
	if err := observer.QueryRow(t.Context(), "SELECT EXISTS (SELECT 1 FROM billing_pending_unlinks WHERE organization_id = $1)", orgID).Scan(&pending); err != nil || pending != want {
		t.Fatalf("pending unlink = %t, want %t (err %v)", pending, want, err)
	}
}

func waitForUnlinkLock(t *testing.T, ctx context.Context, pool *pgxpool.Pool, blockerPID uint32, table string) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		// Observe from outside the blocking transaction so each poll
		// sees a fresh pg_stat_activity snapshot.
		err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND $1 = ANY(pg_blocking_pids(pid))
			AND query LIKE $2)`, blockerPID, "%FROM "+table+"%FOR %UPDATE%").Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("immediate unlink did not wait on %s: %v", table, ctx.Err())
		case <-ticker.C:
		}
	}
}

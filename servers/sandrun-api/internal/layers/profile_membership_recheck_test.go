// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// The recheck of a profile write reads the caller's membership under FOR SHARE.
// A fixture holds an uncommitted removal or demotion of that membership: the
// RPC still passes the unlocked Authorize read, waits on the recheck, and must
// be denied once the change commits.
const membershipRecheckQuery = "SELECT role FROM memberships WHERE organization_id = $1 AND user_id = $2 AND membership_id=$3 FOR SHARE"

type profileWrite struct {
	name string
	// call runs the write as user. id is an existing profile (empty for create).
	call   func(ctx context.Context, c *testenv.Clients, orgID, id string) error
	action sandrunv1.AuditAction
}

func profileWrites() []profileWrite {
	return []profileWrite{
		{name: "create", action: sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_CREATED,
			call: func(ctx context.Context, c *testenv.Clients, orgID, _ string) error {
				p := linuxDevProfile()
				p.Name = "created"
				_, err := c.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: orgID, Profile: p}))
				return err
			}},
		{name: "update", action: sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_UPDATED,
			call: func(ctx context.Context, c *testenv.Clients, orgID, id string) error {
				_, err := c.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
					OrganizationId: orgID, RunnerProfileId: id,
					Profile: &sandrunv1.RunnerProfile{Name: "renamed"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}}}))
				return err
			}},
		{name: "delete", action: sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_DELETED,
			call: func(ctx context.Context, c *testenv.Clients, orgID, id string) error {
				_, err := c.Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: orgID, RunnerProfileId: id}))
				return err
			}},
	}
}

// profileWorkers runs the RPC goroutines of one fixture under one bounded
// context. The Env clients have no HTTP timeout, so without the bound an RPC
// that stalls after the fixture observed its lock would block the test until
// the package deadline. A wait reports its own phase when the bound ends, and
// the cleanup joins the started workers before the fixture server and database
// close.
type profileWorkers struct {
	t       *testing.T
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	release []func()
}

// newProfileWorkers must run after the fixture environment is created. Cleanups
// run in reverse order, so the join then runs before the environment closes.
// release functions (for example a gate's open) run before the join.
func newProfileWorkers(t *testing.T, release ...func()) *profileWorkers {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testenv.FixtureRPCTimeout())
	f := &profileWorkers{t: t, ctx: ctx, cancel: cancel, release: release}
	t.Cleanup(f.join)
	return f
}

// start runs call in a worker with the bounded context and returns its result.
func (f *profileWorkers) start(call func(ctx context.Context) error) <-chan error {
	errc := make(chan error, 1)
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		errc <- call(f.ctx)
	}()
	return errc
}

// result waits for the outcome of a worker. It fails with the phase name when
// the fixture bound ends first.
func (f *profileWorkers) result(phase string, errc <-chan error) error {
	f.t.Helper()
	select {
	case err := <-errc:
		return err
	case <-f.ctx.Done():
		f.t.Fatalf("%s: no result within the fixture bound of %v: %v", phase, testenv.FixtureRPCTimeout(), f.ctx.Err())
		return nil
	}
}

// join cancels the workers, releases what holds them and waits for them with a
// bound, so that a worker never outlives the fixture server and database.
func (f *profileWorkers) join() {
	f.t.Helper()
	f.cancel()
	for _, release := range f.release {
		release()
	}
	done := make(chan struct{})
	go func() {
		f.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(lockWaitTimeout):
		f.t.Errorf("profile fixture workers did not finish within %v after cancellation", lockWaitTimeout)
	}
}

func createBaselineProfile(t *testing.T, w *world) string {
	t.Helper()
	resp, err := w.env.User(w.org.Owner).Profile.CreateRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: w.org.ID, Profile: linuxDevProfile()}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetProfile().GetRunnerProfileId()
}

// profileState returns the profile names of the organization and the count of
// profile audit events, so a denied write can be compared with the state before it.
func profileState(t *testing.T, w *world) (names []string, audits int) {
	t.Helper()
	rows, err := w.env.DB.Pool.Query(context.Background(), "SELECT name FROM runner_profiles WHERE organization_id = $1 ORDER BY name", w.org.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := w.env.DB.Pool.QueryRow(context.Background(), "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = ANY($2)", w.org.ID,
		[]int16{int16(sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_CREATED), int16(sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_UPDATED), int16(sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_DELETED)}).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	return names, audits
}

func TestRunnerProfileWritesRecheckCallerMembership(t *testing.T) {
	t.Parallel()
	for _, write := range profileWrites() {
		for _, tc := range []struct {
			name     string
			change   string
			wantCode connect.Code
		}{
			{name: "removed", change: "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", wantCode: connect.CodeNotFound},
			{name: "demoted", change: "UPDATE memberships SET role = 3 WHERE organization_id = $1 AND user_id = $2", wantCode: connect.CodePermissionDenied},
		} {
			t.Run(write.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				workers := newProfileWorkers(t)
				id := createBaselineProfile(t, w)
				namesBefore, auditsBefore := profileState(t, w)

				holder := holdTxOutsidePool(t, w.env, tc.change, w.org.ID, w.org.Admin)
				errc := workers.start(func(ctx context.Context) error {
					return write.call(ctx, w.env.User(w.org.Admin), w.org.ID, id)
				})
				waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: membershipRecheckQuery})
				holder.commit()
				wantCode(t, write.name+" after membership change", workers.result(write.name+" write after the membership change commit", errc), tc.wantCode)

				namesAfter, auditsAfter := profileState(t, w)
				if len(namesAfter) != len(namesBefore) || namesAfter[0] != namesBefore[0] || auditsAfter != auditsBefore {
					t.Fatalf("denied %s changed state: profiles %v -> %v, audit events %d -> %d", write.name, namesBefore, namesAfter, auditsBefore, auditsAfter)
				}
			})
		}
	}
}

// TestRunnerProfileWritesByRole covers the roles that the authorization matrix
// allows (owner, admin) and the role that it denies (member) for every write.
func TestRunnerProfileWritesByRole(t *testing.T) {
	t.Parallel()
	for _, write := range profileWrites() {
		for _, role := range []string{"owner", "admin", "member"} {
			t.Run(write.name+"/"+role, func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				id := createBaselineProfile(t, w)
				_, auditsBefore := profileState(t, w)
				user := map[string]string{"owner": w.org.Owner, "admin": w.org.Admin, "member": w.org.Member}[role]
				err := write.call(context.Background(), w.env.User(user), w.org.ID, id)
				_, auditsAfter := profileState(t, w)
				if role == "member" {
					wantCode(t, write.name+" as member", err, connect.CodePermissionDenied)
					if auditsAfter != auditsBefore {
						t.Fatalf("denied %s wrote %d audit events", write.name, auditsAfter-auditsBefore)
					}
					return
				}
				if err != nil {
					t.Fatalf("%s as %s: %v", write.name, role, err)
				}
				if auditsAfter != auditsBefore+1 {
					t.Fatalf("%s as %s wrote %d audit events, want 1", write.name, role, auditsAfter-auditsBefore)
				}
			})
		}
	}
}

// authorizeMembershipQuery is the unlocked membership read of Authorize.
const authorizeMembershipQuery = "SELECT membership_id::text, role FROM memberships WHERE organization_id = $1 AND user_id = $2"

// authorizeGate holds the next unlocked membership read that a user's RPC
// sends after arm, until open. It is a pgx query tracer (see
// testenv.WithQueryTracer) that runs in the request's goroutine before pgx
// sends the statement.
//
// It exists because of a race that the lock fixtures alone cannot close. The
// first update attempt holds the caller's membership row FOR SHARE until it
// rolls back, so a membership change can only commit after that rollback. The
// retry then starts at once, and its recheck takes FOR SHARE on the same row.
// The membership change is queued for FOR UPDATE on that row, but PostgreSQL
// grants a FOR SHARE to a new caller as long as no transaction holds the row at
// that moment, even while a FOR UPDATE waits. On a loaded host the retry can
// therefore win against the woken waiter, commit with the old role and
// serialize before the membership change. That order is valid, but it is not
// the order that the test asserts. Holding the retry at its Authorize read
// until the change has committed makes the asserted order the only possible one.
// Remove the gate if the update path ever locks the membership in a way that
// queues a later FOR SHARE behind a waiting FOR UPDATE.
type authorizeGate struct {
	// holdFor is the user whose next read the gate holds; nil when unarmed.
	holdFor atomic.Pointer[string]
	reached chan struct{}
	release chan struct{}
	once    sync.Once
}

func newAuthorizeGate() *authorizeGate {
	return &authorizeGate{reached: make(chan struct{}), release: make(chan struct{})}
}

// arm makes the gate hold the next read of userID's RPCs.
func (g *authorizeGate) arm(userID string) { g.holdFor.Store(&userID) }

func (g *authorizeGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if !strings.Contains(data.SQL, authorizeMembershipQuery) {
		return ctx
	}
	target := g.holdFor.Load()
	if p, ok := auth.PrincipalFrom(ctx); target == nil || !ok || p.UserID != *target || !g.holdFor.CompareAndSwap(target, nil) {
		return ctx
	}
	close(g.reached)
	select {
	case <-g.release:
	case <-ctx.Done():
	}
	return ctx
}

func (g *authorizeGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// open lets the held read, and every later one, go on.
func (g *authorizeGate) open() { g.once.Do(func() { close(g.release) }) }

// TestRunnerProfileUpdateRetryUsesCurrentMembership makes the first update
// attempt lose the profile race, and ends or demotes the caller's membership
// while it waits. The membership change commits after the first attempt rolls
// back and before the retry authorizes, so the retry must use the current
// membership and be denied. The retry is held at its Authorize read until the
// change has committed (see authorizeGate).
func TestRunnerProfileUpdateRetryUsesCurrentMembership(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		change   func(ctx context.Context, w *world) error
		wantCode connect.Code
	}{
		{name: "removed", wantCode: connect.CodeNotFound, change: func(ctx context.Context, w *world) error {
			_, err := w.env.User(w.org.Owner).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: w.org.ID, UserId: w.org.Admin}))
			return err
		}},
		{name: "demoted", wantCode: connect.CodePermissionDenied, change: func(ctx context.Context, w *world) error {
			_, err := w.env.User(w.org.Owner).Member.UpdateMemberRole(ctx, connect.NewRequest(&sandrunv1.UpdateMemberRoleRequest{
				OrganizationId: w.org.ID, UserId: w.org.Admin, Role: sandrunv1.Role_ROLE_MEMBER}))
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gate := newAuthorizeGate()
			// The update and the membership change each hold an application
			// connection while they wait for a lock, so a pool_max_conns=1 URL
			// needs two. The tracer copies the raised limit into its own pool.
			w := newWorld(t, testenv.WithPoolCapacityAtLeast(t, 2), testenv.WithQueryTracer(t, gate))
			// A failed phase cancels the workers and opens the gate, then the
			// join waits for them before the fixture closes the server and database.
			workers := newProfileWorkers(t, gate.open)
			id := createBaselineProfile(t, w)
			_, auditsBefore := profileState(t, w)

			// The held warm_count update commits after the first attempt read the
			// profile, so that attempt ends with errProfileChanged and retries.
			holder := holdTxOutsidePool(t, w.env, "UPDATE runner_profiles SET warm_count = 3 WHERE runner_profile_id = $1", id)
			updateErr := workers.start(func(ctx context.Context) error {
				return profileWrites()[1].call(ctx, w.env.User(w.org.Admin), w.org.ID, id)
			})
			updatePID := waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: "FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR UPDATE"})
			// The first attempt holds the membership share lock, so the change
			// waits until that attempt rolls back for its retry.
			changeErr := workers.start(func(ctx context.Context) error { return tc.change(ctx, w) })
			waitForLockWaiter(t, w.env, lockWait{blockerPID: updatePID, query: "FROM memberships"})
			gate.arm(w.org.Admin)
			holder.commit()
			// The first attempt rolled back and the update started its retry,
			// which asks for the membership again. Let the change commit first.
			select {
			case <-gate.reached:
			case err := <-updateErr:
				t.Fatalf("update ended without a retry that reads the membership: %v", err)
			case <-workers.ctx.Done():
				t.Fatalf("update retry did not reach its membership read within the fixture bound of %v: %v", testenv.FixtureRPCTimeout(), workers.ctx.Err())
			}
			if err := workers.result("membership change after the retry gate was reached", changeErr); err != nil {
				t.Fatal(err)
			}
			gate.open()
			wantCode(t, "update retry after membership change", workers.result("update retry after the membership change commit", updateErr), tc.wantCode)

			names, audits := profileState(t, w)
			if len(names) != 1 || names[0] != "dev" || audits != auditsBefore {
				t.Fatalf("denied retry changed state: profiles %v, audit events %d -> %d", names, auditsBefore, audits)
			}
		})
	}
}

// TestRunnerProfileDeletionRechecksCallerBeforeEndingWork checks that a
// deletion that the locked membership recheck denies ends no work: the waiting
// runner keeps its request and no sandbox is deleted. A deletion by a
// caller who is still authorized ends both.
func TestRunnerProfileDeletionRechecksCallerBeforeEndingWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		change   string
		wantCode connect.Code
	}{
		{name: "removed", change: "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", wantCode: connect.CodeNotFound},
		{name: "demoted", change: "UPDATE memberships SET role = 3 WHERE organization_id = $1 AND user_id = $2", wantCode: connect.CodePermissionDenied},
		{name: "authorized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorkWorld(t, devsession.Timing{})
			profileID := w.createProfile(t, devProfileProto("deletion", 0, 0))
			workers := newProfileWorkers(t)
			// Only the deletion may change the seeded runner and request.
			w.env.StopBackground()
			pool := w.env.DB.Pool
			requestID, runnerID := api.NewID(), api.NewID()
			if _, err := pool.Exec(t.Context(), `WITH request AS (
  INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
    state, priority, queue_time, queue_deadline, runner_id, create_time, update_time)
  VALUES ($1, $3, $4, $5, $6, 'waiting-worker', $7, $8, $9::timestamptz, $9::timestamptz + interval '1 hour', $2, $9, $9)
)
INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
  request_id, ownsand_sandbox_id, idempotency_key, create_request, create_time, update_time)
VALUES ($2, $3, $4, $5, $10, $11, $1, gen_random_uuid(), gen_random_uuid(), ''::bytea, $9, $9)`,
				requestID, runnerID, w.org.ID, profileID, sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, work.SourceDevSession,
				sandrunv1.RequestState_REQUEST_STATE_STARTING, sandrunv1.Priority_PRIORITY_NORMAL, w.env.Clock.Now(),
				sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK); err != nil {
				t.Fatal(err)
			}
			namesBefore, auditsBefore := profileState(t, w.world)
			remove := func(ctx context.Context) error {
				return profileWrites()[2].call(ctx, w.env.User(w.org.Admin), w.org.ID, profileID)
			}

			if tc.change == "" {
				if err := workers.result("deletion", workers.start(remove)); err != nil {
					t.Fatal(err)
				}
			} else {
				holder := holdTxOutsidePool(t, w.env, tc.change, w.org.ID, w.org.Admin)
				errc := workers.start(remove)
				waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: membershipRecheckQuery})
				holder.commit()
				wantCode(t, "delete after membership change", workers.result("delete after the membership change commit", errc), tc.wantCode)
			}

			var runnerState sandrunv1.RunnerState
			var requestState sandrunv1.RequestState
			if err := pool.QueryRow(t.Context(), "SELECT state FROM runners WHERE runner_id = $1", runnerID).Scan(&runnerState); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(t.Context(), "SELECT state FROM requests WHERE request_id = $1", requestID).Scan(&requestState); err != nil {
				t.Fatal(err)
			}
			names, audits := profileState(t, w.world)
			if tc.change != "" {
				if runnerState != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK || requestState != sandrunv1.RequestState_REQUEST_STATE_STARTING {
					t.Fatalf("denied deletion changed work: runner %s, request %s", runnerState, requestState)
				}
				if calls := w.fake.Calls("DeleteSandbox"); calls != 0 {
					t.Fatalf("denied deletion made %d DeleteSandbox calls", calls)
				}
				if len(names) != len(namesBefore) || audits != auditsBefore {
					t.Fatalf("denied deletion changed state: profiles %v -> %v, audit events %d -> %d", namesBefore, names, auditsBefore, audits)
				}
				return
			}
			if runnerState != sandrunv1.RunnerState_RUNNER_STATE_DELETED || requestState != sandrunv1.RequestState_REQUEST_STATE_ENDED {
				t.Fatalf("deletion left work: runner %s, request %s", runnerState, requestState)
			}
			if calls := w.fake.Calls("DeleteSandbox"); calls != 1 {
				t.Fatalf("deletion made %d DeleteSandbox calls, want 1", calls)
			}
			if len(names) != len(namesBefore)-1 || audits != auditsBefore+1 {
				t.Fatalf("deletion: profiles %v -> %v, audit events %d -> %d", namesBefore, names, auditsBefore, audits)
			}
		})
	}
}

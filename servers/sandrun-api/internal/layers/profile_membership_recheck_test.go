// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// The recheck of a profile write reads the caller's membership under FOR SHARE.
// A fixture holds an uncommitted removal or demotion of that membership: the
// RPC still passes the unlocked Authorize read, waits on the recheck, and must
// be denied once the change commits.
const membershipRecheckQuery = "SELECT role FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR SHARE"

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
				id := createBaselineProfile(t, w)
				namesBefore, auditsBefore := profileState(t, w)

				holder := holdTxOutsidePool(t, w.env, tc.change, w.org.ID, w.org.Admin)
				errc := make(chan error, 1)
				go func() { errc <- write.call(context.Background(), w.env.User(w.org.Admin), w.org.ID, id) }()
				waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: membershipRecheckQuery})
				holder.commit()
				wantCode(t, write.name+" after membership change", <-errc, tc.wantCode)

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
		change   func(w *world) error
		wantCode connect.Code
	}{
		{name: "removed", wantCode: connect.CodeNotFound, change: func(w *world) error {
			_, err := w.env.User(w.org.Owner).Member.RemoveMember(context.Background(), connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: w.org.ID, UserId: w.org.Admin}))
			return err
		}},
		{name: "demoted", wantCode: connect.CodePermissionDenied, change: func(w *world) error {
			_, err := w.env.User(w.org.Owner).Member.UpdateMemberRole(context.Background(), connect.NewRequest(&sandrunv1.UpdateMemberRoleRequest{
				OrganizationId: w.org.ID, UserId: w.org.Admin, Role: sandrunv1.Role_ROLE_MEMBER}))
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gate := newAuthorizeGate()
			w := newWorld(t, testenv.WithQueryTracer(t, gate))
			defer gate.open()
			id := createBaselineProfile(t, w)
			_, auditsBefore := profileState(t, w)

			// The held warm_count update commits after the first attempt read the
			// profile, so that attempt ends with errProfileChanged and retries.
			holder := holdTxOutsidePool(t, w.env, "UPDATE runner_profiles SET warm_count = 3 WHERE runner_profile_id = $1", id)
			updateErr := make(chan error, 1)
			go func() {
				updateErr <- profileWrites()[1].call(context.Background(), w.env.User(w.org.Admin), w.org.ID, id)
			}()
			updatePID := waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: "FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR UPDATE"})
			// The first attempt holds the membership share lock, so the change
			// waits until that attempt rolls back for its retry.
			changeErr := make(chan error, 1)
			go func() { changeErr <- tc.change(w) }()
			waitForLockWaiter(t, w.env, lockWait{blockerPID: updatePID, query: "FROM memberships"})
			gate.arm(w.org.Admin)
			holder.commit()
			// The first attempt rolled back and the update started its retry,
			// which asks for the membership again. Let the change commit first.
			select {
			case <-gate.reached:
			case err := <-updateErr:
				t.Fatalf("update ended without a retry that reads the membership: %v", err)
			}
			if err := <-changeErr; err != nil {
				t.Fatal(err)
			}
			gate.open()
			wantCode(t, "update retry after membership change", <-updateErr, tc.wantCode)

			names, audits := profileState(t, w)
			if len(names) != 1 || names[0] != "dev" || audits != auditsBefore {
				t.Fatalf("denied retry changed state: profiles %v, audit events %d -> %d", names, auditsBefore, audits)
			}
		})
	}
}

// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) add(s string) {
	r.mu.Lock()
	r.events = append(r.events, s)
	r.mu.Unlock()
}

func (r *recorder) get() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func TestMembershipEndHooks(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	var got api.MembershipEnd
	env := testenv.New(t, testenv.WithExtension(func(r *app.Registry) error {
		r.OnMembershipEnd(api.MembershipEndHook{
			Name: "test",
			InTx: func(ctx context.Context, tx pgx.Tx, e api.MembershipEnd) error {
				// The hook sees the revocation in its transaction.
				var active int
				if err := tx.QueryRow(ctx, "SELECT count(*) FROM api_keys WHERE organization_id = $1 AND user_id = $2 AND revoke_time IS NULL", e.OrganizationID, e.UserID).Scan(&active); err != nil {
					return err
				}
				if active != 0 {
					return errors.New("keys still active")
				}
				rec.add("in_tx")
				return nil
			},
			AfterCommit: func(ctx context.Context, e api.MembershipEnd) {
				got = e
				rec.add("after_commit")
			},
		})
		return nil
	}))
	h := newHookSteps(t)
	org := env.NewOrg("alice")
	k1, _ := env.NewAPIKey(org.ID, org.Member)
	k2, _ := env.NewAPIKey(org.ID, org.Member)
	env.NewAPIKey(org.ID, org.Owner)
	if err := rpcCall(h, "RemoveMember of the member", env.User(org.Admin).Member.RemoveMember, &sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Member}); err != nil {
		t.Fatal(err)
	}
	if e := rec.get(); !slices.Equal(e, []string{"in_tx", "after_commit"}) {
		t.Fatalf("hook calls %v", e)
	}
	slices.Sort(got.RevokedAPIKeyIDs)
	want := []string{k1, k2}
	slices.Sort(want)
	if got.UserID != org.Member || got.Reason != api.MembershipRemoved || got.Actor.UserID != org.Admin || !slices.Equal(got.RevokedAPIKeyIDs, want) {
		t.Fatalf("membership end %+v", got)
	}
	// The owner's key stays active.
	if active := h.count(env.DB.Pool, "count active keys after the removal", "SELECT count(*) FROM api_keys WHERE organization_id = $1 AND revoke_time IS NULL", org.ID); active != 1 {
		t.Fatalf("%d active keys", active)
	}
	actions := auditActions(t, env, org.ID)
	if countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED) != 2 || countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED) != 1 {
		t.Fatalf("audit %v", actions)
	}
	// Leaving runs the hooks with MembershipLeft.
	if err := rpcCall(h, "RemoveMember of the admin leaving", env.User(org.Admin).Member.RemoveMember, &sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Admin}); err != nil {
		t.Fatal(err)
	}
	if got.Reason != api.MembershipLeft || got.Actor.UserID != org.Admin {
		t.Fatalf("leave %+v", got)
	}
}

// membershipEndProbe is what the failing membership-end callback saw in its
// transaction. The callback runs on the request goroutine and the test reads
// the probe after the RPC returned.
type membershipEndProbe struct {
	mu          sync.Mutex
	invitation  string
	entries     int
	memberships int
	activeKeys  int
	revoked     bool
	errs        []error
}

func (p *membershipEndProbe) record(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

func TestMembershipEndHookErrorRollsBack(t *testing.T) {
	t.Parallel()
	var probe membershipEndProbe
	env := testenv.New(t, testenv.WithExtension(func(r *app.Registry) error {
		r.OnMembershipEnd(api.MembershipEndHook{Name: "fails", InTx: func(ctx context.Context, tx pgx.Tx, e api.MembershipEnd) error {
			var invitationID string
			probe.record(func() { probe.entries++; invitationID = probe.invitation })
			// The callback runs after the handler wrote the membership end:
			// the removed membership is gone and the removed user's key and
			// pending invitation are revoked in this transaction.
			var memberships, activeKeys int
			var revoked bool
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM memberships WHERE organization_id = $1 AND user_id = $2", e.OrganizationID, e.UserID).Scan(&memberships); err != nil {
				probe.record(func() { probe.errs = append(probe.errs, fmt.Errorf("probe the removed membership: %w", err)) })
			}
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM api_keys WHERE organization_id = $1 AND user_id = $2 AND revoke_time IS NULL", e.OrganizationID, e.UserID).Scan(&activeKeys); err != nil {
				probe.record(func() { probe.errs = append(probe.errs, fmt.Errorf("probe the removed user's keys: %w", err)) })
			}
			if err := tx.QueryRow(ctx, "SELECT revoke_time IS NOT NULL FROM invitations WHERE invitation_id = $1", invitationID).Scan(&revoked); err != nil {
				probe.record(func() { probe.errs = append(probe.errs, fmt.Errorf("probe the pending invitation: %w", err)) })
			}
			probe.record(func() {
				probe.memberships, probe.activeKeys, probe.revoked = memberships, activeKeys, revoked
			})
			return errors.New("boom")
		}})
		return nil
	}))
	h := newHookSteps(t)
	org := env.NewOrg("alice")
	env.NewAPIKey(org.ID, org.Admin)
	inv := newMembershipInvitation(t, env, org.ID, org.Admin, sandrunv1.Role_ROLE_MEMBER)
	invitationID := inv.GetInvitation().GetInvitationId()
	probe.record(func() { probe.invitation = invitationID })
	err := rpcCall(h, "RemoveMember with the failing hook", env.User(org.Owner).Member.RemoveMember, &sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Admin})
	wantCode(t, "failing hook", err, connect.CodeInternal)
	probe.mu.Lock()
	entries, memberships, activeKeys, revoked, probeErrs := probe.entries, probe.memberships, probe.activeKeys, probe.revoked, errors.Join(probe.errs...)
	probe.mu.Unlock()
	if entries != 1 {
		t.Fatalf("the failing callback ran %d times, want once", entries)
	}
	if probeErrs != nil {
		t.Fatalf("probe the callback transaction: %v", probeErrs)
	}
	if memberships != 0 || activeKeys != 0 || !revoked {
		t.Fatalf("callback transaction saw %d memberships and %d active keys of the removed user, invitation revoked %t; want 0, 0 and true", memberships, activeKeys, revoked)
	}
	members := h.count(env.DB.Pool, "count memberships after the rollback", "SELECT count(*) FROM memberships WHERE organization_id = $1", org.ID)
	active := h.count(env.DB.Pool, "count active keys after the rollback", "SELECT count(*) FROM api_keys WHERE organization_id = $1 AND revoke_time IS NULL", org.ID)
	if members != 3 || active != 1 {
		t.Fatalf("members %d, active keys %d after a rollback", members, active)
	}
	assertPendingInvitationIDs(t, env, org, invitationID)
	assertInvitationRevocationEvents(t, env, org, nil)
}

func TestDeleteOrganizationHooks(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	// orgGone records, for each AfterCommit callback, whether a separate
	// session already saw the organization row deleted. The core runs the
	// deletion on a dedicated session connection, so a query through the
	// shared pool uses another connection and sees only committed data.
	var visibility recorder
	var pool hookQuerier
	limit := testenv.FixtureRPCTimeout()
	failPrepare := true
	env := testenv.New(t, testenv.WithExtension(func(r *app.Registry) error {
		for _, name := range []string{"requests", "credentials"} {
			r.OnOrganizationDeletion(api.OrganizationDeletionHook{
				Name: name,
				Prepare: func(ctx context.Context, d api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
					if failPrepare && name == "credentials" {
						rec.add("prepare_failed:" + name)
						return api.OrganizationDeletionSteps{}, connect.NewError(connect.CodeUnavailable, errors.New("ownsand down"))
					}
					rec.add("prepare:" + name)
					return api.OrganizationDeletionSteps{
						// A hook whose preparation succeeded is aborted when a
						// later hook fails to prepare.
						Abort: func(context.Context) { rec.add("abort:" + name) },
						InTx: func(ctx context.Context, tx pgx.Tx) error {
							var keys int
							if err := tx.QueryRow(ctx, "SELECT count(*) FROM api_keys WHERE organization_id = $1 AND revoke_time IS NULL", d.OrganizationID).Scan(&keys); err != nil {
								return err
							}
							if keys == 0 {
								return errors.New("keys revoked before the hook")
							}
							rec.add("in_tx:" + name)
							return nil
						},
						AfterCommit: func(ctx context.Context) {
							rec.add("after:" + name)
							// The callback context has no deadline: the probe
							// brings its own bound.
							gone, err := organizationGone(ctx, limit, pool, d.OrganizationID)
							if err != nil {
								visibility.add("query error:" + name + ": " + err.Error())
								return
							}
							visibility.add("org_gone:" + name + "=" + strconv.FormatBool(gone))
						},
					}, nil
				},
			})
		}
		return nil
	}))
	pool = env.DB.Pool
	h := newHookSteps(t)
	org := env.NewOrg("alice")
	env.NewAPIKey(org.ID, org.Member)
	owner := env.User(org.Owner)
	err := rpcCall(h, "DeleteOrganization as admin", env.User(org.Admin).Organization.DeleteOrganization, &sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID})
	wantCode(t, "admin deletes", err, connect.CodePermissionDenied)
	if len(rec.get()) != 0 {
		t.Fatalf("hooks ran for a rejected caller: %v", rec.get())
	}
	err = rpcCall(h, "DeleteOrganization with the failing prepare", owner.Organization.DeleteOrganization, &sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID})
	wantCode(t, "failing prepare", err, connect.CodeUnavailable)
	// The failed request prepared the first hook, failed the second and then
	// aborted the first. No transaction or after-commit step ran.
	wantFailed := []string{"prepare:requests", "prepare_failed:credentials", "abort:requests"}
	if got := rec.get(); !slices.Equal(got, wantFailed) {
		t.Fatalf("hook calls of the failed request %v, want %v", got, wantFailed)
	}
	if err := rpcCall(h, "GetOrganization after the failed prepare", owner.Organization.GetOrganization, &sandrunv1.GetOrganizationRequest{OrganizationId: org.ID}); err != nil {
		t.Fatalf("organization gone after a failed prepare: %v", err)
	}
	failPrepare = false
	rec.mu.Lock()
	rec.events = nil
	rec.mu.Unlock()
	if err := rpcCall(h, "DeleteOrganization retry", owner.Organization.DeleteOrganization, &sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}); err != nil {
		t.Fatal(err)
	}
	want := []string{"prepare:requests", "prepare:credentials", "in_tx:requests", "in_tx:credentials", "after:requests", "after:credentials"}
	if got := rec.get(); !slices.Equal(got, want) {
		t.Fatalf("hook order %v, want %v", got, want)
	}
	// AfterCommit must run after COMMIT: another session already sees the
	// organization row deleted when each callback runs.
	wantVisible := []string{"org_gone:requests=true", "org_gone:credentials=true"}
	if got := visibility.get(); !slices.Equal(got, wantVisible) {
		t.Fatalf("organization visibility in AfterCommit %v, want %v", got, wantVisible)
	}
	err = rpcCall(h, "GetOrganization after the deletion", owner.Organization.GetOrganization, &sandrunv1.GetOrganizationRequest{OrganizationId: org.ID})
	wantCode(t, "after deletion", err, connect.CodeNotFound)
	for _, table := range []string{"memberships", "invitations", "api_keys"} {
		n, err := boundedCount(h.parent, h.limit, env.DB.Pool, "count rows in "+table+" after deletion", "SELECT count(*) FROM "+table+" WHERE organization_id = $1", org.ID)
		if err != nil {
			t.Error(err)
			continue
		}
		if n != 0 {
			t.Errorf("%d rows left in %s", n, table)
		}
	}
	// The audit events stay and include the key revocation and the deletion.
	actions := auditActions(t, env, org.ID)
	if actions[0] != sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED || countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED) != 1 {
		t.Fatalf("audit %v", actions)
	}
}

// hookRollbackMarkerTable holds the markers that
// TestDeleteOrganizationHooksFinalTransactionFailure writes through the final
// deletion transaction.
const hookRollbackMarkerTable = "hook_rollback_markers"

// createHookRollbackMarkers creates the marker table in the isolated test
// database.
func createHookRollbackMarkers(t *testing.T, env *testenv.Env) {
	t.Helper()
	ctx, cancel := boundedTestContext(t)
	defer cancel()
	if _, err := env.DB.Pool.Exec(ctx, "CREATE TABLE "+hookRollbackMarkerTable+" (marker text PRIMARY KEY)"); err != nil {
		t.Fatalf("create the hook rollback marker table: %v", err)
	}
}

// TestDeleteOrganizationHooksFinalTransactionFailure fails the deletion
// transaction after the first hooks ran their InTx steps and checks that the
// rollback runs Abort for every prepared hook, never runs AfterCommit,
// removes the marker that the first hook wrote through the final transaction
// and leaves the organization in place.
func TestDeleteOrganizationHooksFinalTransactionFailure(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	// markerInserts and markersSeen record what the first hook wrote through
	// its transaction and what the failing hook saw in the same transaction.
	// The InTx callbacks run on the request goroutine and the test reads the
	// values after the RPC returned.
	var markerInserts, markersSeen recorder
	env := testenv.New(t, testenv.WithExtension(func(r *app.Registry) error {
		for _, name := range []string{"requests", "credentials", "failing"} {
			r.OnOrganizationDeletion(api.OrganizationDeletionHook{
				Name: name,
				Prepare: func(context.Context, api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
					rec.add("prepare:" + name)
					return api.OrganizationDeletionSteps{
						InTx: func(ctx context.Context, tx pgx.Tx) error {
							rec.add("in_tx:" + name)
							switch name {
							case "requests":
								tag, err := tx.Exec(ctx, "INSERT INTO "+hookRollbackMarkerTable+" (marker) VALUES ($1)", "written by "+name)
								if err != nil {
									markerInserts.add("insert error: " + err.Error())
									return err
								}
								markerInserts.add("inserted " + strconv.FormatInt(tag.RowsAffected(), 10))
							case "failing":
								var n int
								if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+hookRollbackMarkerTable).Scan(&n); err != nil {
									markersSeen.add("query error: " + err.Error())
								} else {
									markersSeen.add("markers " + strconv.Itoa(n))
								}
								return errors.New("injected failure after earlier hooks ran")
							}
							return nil
						},
						AfterCommit: func(context.Context) { rec.add("after:" + name) },
						Abort:       func(context.Context) { rec.add("abort:" + name) },
					}, nil
				},
			})
		}
		return nil
	}))
	createHookRollbackMarkers(t, env)
	h := newHookSteps(t)
	org := env.NewOrg("alice")
	key, _ := env.NewAPIKey(org.ID, org.Member)
	owner := env.User(org.Owner)
	err := rpcCall(h, "DeleteOrganization with the failing final transaction", owner.Organization.DeleteOrganization, &sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID})
	wantCode(t, "failing final transaction", err, connect.CodeInternal)
	want := []string{
		"prepare:requests", "prepare:credentials", "prepare:failing",
		"in_tx:requests", "in_tx:credentials", "in_tx:failing",
		"abort:requests", "abort:credentials", "abort:failing",
	}
	if got := rec.get(); !slices.Equal(got, want) {
		t.Fatalf("hook calls %v, want %v", got, want)
	}
	// The first hook wrote exactly one marker through the final transaction
	// and the failing hook saw it there before the injected error.
	if got := markerInserts.get(); !slices.Equal(got, []string{"inserted 1"}) {
		t.Fatalf("first hook marker insert %v, want one inserted row", got)
	}
	if got := markersSeen.get(); !slices.Equal(got, []string{"markers 1"}) {
		t.Fatalf("markers the failing hook saw in the final transaction %v, want one marker", got)
	}
	// A fresh session must not see the marker: the rollback removed it with
	// the rest of the final transaction.
	if markers := h.count(env.DB.Pool, "count markers after the rollback", "SELECT count(*) FROM "+hookRollbackMarkerTable); markers != 0 {
		t.Fatalf("%d markers survived the rolled back deletion", markers)
	}
	// The rollback keeps the organization, its key and its members.
	if err := rpcCall(h, "GetOrganization after the rolled back deletion", owner.Organization.GetOrganization, &sandrunv1.GetOrganizationRequest{OrganizationId: org.ID}); err != nil {
		t.Fatalf("organization gone after a rolled back deletion: %v", err)
	}
	orgs := h.count(env.DB.Pool, "count organizations after the rollback", "SELECT count(*) FROM organizations WHERE organization_id = $1", org.ID)
	members := h.count(env.DB.Pool, "count memberships after the rollback", "SELECT count(*) FROM memberships WHERE organization_id = $1", org.ID)
	active := h.count(env.DB.Pool, "count active keys after the rollback", "SELECT count(*) FROM api_keys WHERE organization_id = $1 AND api_key_id::text = $2 AND revoke_time IS NULL", org.ID, key)
	if orgs != 1 || members != 3 || active != 1 {
		t.Fatalf("organizations %d, members %d, active keys %d after a rollback", orgs, members, active)
	}
}

// TestLeaseComponents checks that a component that a layer registers runs
// on the lease holder.
func TestLeaseComponents(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	env := testenv.New(t, testenv.WithExtension(func(r *app.Registry) error {
		r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "test", RunFunc: func(ctx context.Context) error {
			started <- struct{}{}
			<-ctx.Done()
			return nil
		}})
		return nil
	}))
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("lease component did not start")
	}
	if !env.App.Lease.Held() {
		t.Fatal("lease not held")
	}
}

// TestLeaseUsesDatabaseTime gives the holder and contender app clocks that
// disagree with PostgreSQL and moves the local deadline independently.
func TestLeaseUsesDatabaseTime(t *testing.T) {
	t.Parallel()
	start := time.Now()
	var elapsed atomic.Int64
	var contenderOptions app.Options
	env := testenv.New(t, func(o *app.Options) {
		contenderOptions = *o
		o.Now = func() time.Time { return start.Add(-time.Hour) }
		o.LeaseDeadlineNow = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := env.App.Lease.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	checkTTL := func() {
		t.Helper()
		var seconds float64
		err := env.DB.Pool.QueryRow(ctx,
			"SELECT extract(epoch FROM expire_time - now()) FROM instance_leases WHERE lease_name = $1", lease.Name).Scan(&seconds)
		if err != nil {
			t.Fatal(err)
		}
		if remaining := time.Duration(seconds * float64(time.Second)); remaining > lease.TTL || remaining < lease.TTL-5*time.Second {
			t.Fatalf("database expiry is %v from now, want about %v", remaining, lease.TTL)
		}
	}
	checkTTL()

	contenderOptions.InstanceID = "contender"
	skew := time.Hour
	contenderOptions.Now = func() time.Time { return start.Add(skew) }
	contender, err := app.NewFixture(contenderOptions)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := contender.Lease.TryAcquire(ctx); err != nil || held {
		t.Fatalf("contender with a fast app clock took a live lease: held %v, error %v", held, err)
	}

	setExpiry := func(offset time.Duration) {
		t.Helper()
		tag, err := env.DB.Pool.Exec(ctx,
			"UPDATE instance_leases SET expire_time = now() + make_interval(secs => $2) WHERE lease_name = $1", lease.Name, offset.Seconds())
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("set lease expiry: updated %d rows, error %v", tag.RowsAffected(), err)
		}
	}
	setExpiry(lease.RenewInterval)
	if held, err := env.App.Lease.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("holder could not renew: held %v, error %v", held, err)
	}
	checkTTL()

	elapsed.Store(int64(lease.TTL))
	if env.App.Lease.Held() {
		t.Fatal("holder kept local ownership at its confirmed deadline")
	}
	setExpiry(-time.Second)
	skew = -time.Hour
	if held, err := contender.Lease.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("contender with a slow app clock could not take an expired lease: held %v, error %v", held, err)
	}
	checkTTL()
	if held, err := env.App.Lease.TryAcquire(ctx); err != nil || held {
		t.Fatalf("previous holder reclaimed a live lease: held %v, error %v", held, err)
	}
}

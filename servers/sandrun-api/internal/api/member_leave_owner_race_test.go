// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestSelfLeaveAfterConcurrentOwnershipTransfer makes the caller of a
// self-leave the owner after the unlocked initial authorization and before the
// locked membership read. This is the lock order and the role writes of
// TransferOwnership. The locked guard must report the owner self-leave error,
// not the error for removing another owner, and nothing may end.
func TestSelfLeaveAfterConcurrentOwnershipTransfer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// leaver is the initial role of the caller that becomes the owner.
		leaver func(testenv.Org) string
	}{
		{name: "member", leaver: func(o testenv.Org) string { return o.Member }},
		{name: "admin", leaver: func(o testenv.Org) string { return o.Admin }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var membershipEnds atomic.Int32
			env := testenv.New(t, testenv.WithPoolCapacityAtLeast(t, lockHolderPoolCapacity), testenv.WithExtension(func(r *app.Registry) error {
				r.OnMembershipEnd(api.MembershipEndHook{
					Name: "count",
					InTx: func(context.Context, pgx.Tx, api.MembershipEnd) error {
						membershipEnds.Add(1)
						return nil
					},
					AfterCommit: func(context.Context, api.MembershipEnd) { membershipEnds.Add(1) },
				})
				return nil
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			org := env.NewOrg("owner")
			leaver := tc.leaver(org)
			var membershipID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT membership_id::text FROM memberships WHERE organization_id = $1 AND user_id = $2", org.ID, leaver).Scan(&membershipID); err != nil {
				t.Fatal(err)
			}
			beforeAudit := auditActions(t, env, org.ID)

			holder := beginLockHolder(t, ctx, env)
			if _, err := holder.Exec(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE", org.ID); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := env.User(leaver).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: leaver}))
				done <- err
			}()
			waitForLockWaiter(t, ctx, env, lockWait{
				blockerPID:  holder.Conn().PgConn().PID(),
				queryPrefix: "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE",
			})
			// The old owner becomes admin first, so the one-owner index holds.
			for _, change := range []struct {
				user string
				role sandrunv1.Role
			}{{org.Owner, sandrunv1.Role_ROLE_ADMIN}, {leaver, sandrunv1.Role_ROLE_OWNER}} {
				if _, err := holder.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2", org.ID, change.user, int16(change.role)); err != nil {
					t.Fatal(err)
				}
			}
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}

			err := <-done
			wantCode(t, "self-leave of the new owner", err, connect.CodeFailedPrecondition)
			var rpcErr *connect.Error
			if !errors.As(err, &rpcErr) || rpcErr.Message() != "the owner must transfer ownership before leaving" {
				t.Fatalf("self-leave error = %v, want the owner self-leave message", err)
			}
			var gotID string
			var gotRole int16
			if err := env.DB.Pool.QueryRow(ctx, "SELECT membership_id::text, role FROM memberships WHERE organization_id = $1 AND user_id = $2", org.ID, leaver).Scan(&gotID, &gotRole); err != nil {
				t.Fatalf("membership after the denied leave: %v", err)
			}
			if gotID != membershipID || sandrunv1.Role(gotRole) != sandrunv1.Role_ROLE_OWNER {
				t.Fatalf("membership = %s/%v, want %s/OWNER", gotID, sandrunv1.Role(gotRole), membershipID)
			}
			if got := countAction(auditActions(t, env, org.ID), sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED); got != countAction(beforeAudit, sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED) {
				t.Fatalf("member removal events = %d, want none added", got)
			}
			if got := len(auditActions(t, env, org.ID)); got != len(beforeAudit) {
				t.Fatalf("audit events = %d, want %d", got, len(beforeAudit))
			}
			if got := membershipEnds.Load(); got != 0 {
				t.Fatalf("membership end hook calls = %d, want 0 before denial", got)
			}
		})
	}
}

// TestRemoveOwnerKeepsPermissionError keeps the other locked-owner outcome: an
// admin who removes a different user that is the owner gets permission_denied.
// An owner who leaves, and an eligible member who leaves, keep their results.
func TestRemoveOwnerKeepsPermissionError(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	org := env.NewOrg("owner")

	_, err := env.User(org.Admin).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Owner}))
	wantCode(t, "admin removes the owner", err, connect.CodePermissionDenied)
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || rpcErr.Message() != "the owner cannot be removed" {
		t.Fatalf("admin removes the owner: %v, want the owner removal message", err)
	}
	_, err = env.User(org.Owner).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Owner}))
	wantCode(t, "owner leaves", err, connect.CodeFailedPrecondition)
	if !errors.As(err, &rpcErr) || rpcErr.Message() != "the owner must transfer ownership before leaving" {
		t.Fatalf("owner leaves: %v, want the owner self-leave message", err)
	}
	if _, err := env.User(org.Member).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Member})); err != nil {
		t.Fatalf("eligible member leaves: %v", err)
	}
}

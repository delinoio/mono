// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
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

// invitationLockTracer arms a flag when the statement that locks the
// invitation row of a revocation has returned its row.
type invitationLockTracer struct{ armed *atomic.Bool }

type invitationLockQuery struct{}

func (invitationLockTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "FROM invitations WHERE organization_id = $1 AND invitation_id = $2 FOR UPDATE") {
		return context.WithValue(ctx, invitationLockQuery{}, true)
	}
	return ctx
}

func (tr invitationLockTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if ctx.Value(invitationLockQuery{}) != nil {
		tr.armed.Store(true)
	}
}

// TestRevokeInvitationExpiryBoundary checks that a successful revocation
// records a time at which the invitation was still pending, and that a
// revocation at the expiry time changes nothing.
func TestRevokeInvitationExpiryBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// beforeExpiry is how long before expire_time the revocation starts.
		beforeExpiry time.Duration
		// tickAfterLock moves the clock to expire_time right after the first
		// time that the server reads it under the invitation row lock.
		tickAfterLock bool
		wantCode      connect.Code
	}{
		{name: "before expiry", beforeExpiry: time.Hour},
		{name: "expiry reached after the eligibility check", beforeExpiry: time.Microsecond, tickAfterLock: true},
		{name: "already expired", wantCode: connect.CodeFailedPrecondition},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var armed atomic.Bool
			var env *testenv.Env
			env = testenv.New(t, testenv.WithQueryTracer(t, invitationLockTracer{armed: &armed}), func(o *app.Options) {
				now := o.Now
				o.Now = func() time.Time {
					at := now()
					if tc.tickAfterLock && armed.CompareAndSwap(true, false) {
						env.Clock.Advance(tc.beforeExpiry)
					}
					return at
				}
			})
			org := env.NewOrg("owner")
			created := newMembershipInvitation(t, env, org.ID, org.Owner, sandrunv1.Role_ROLE_MEMBER)
			id := created.GetInvitation().GetInvitationId()
			expires := created.GetInvitation().GetExpireTime().AsTime()
			env.Clock.Advance(api.InvitationLifetime - tc.beforeExpiry)
			started := env.Clock.Now()

			resp, err := env.User(org.Owner).Member.RevokeInvitation(t.Context(), connect.NewRequest(&sandrunv1.RevokeInvitationRequest{
				OrganizationId: org.ID, InvitationId: id,
			}))

			var revoked *time.Time
			if scanErr := env.DB.Pool.QueryRow(t.Context(), "SELECT revoke_time FROM invitations WHERE invitation_id = $1", id).Scan(&revoked); scanErr != nil {
				t.Fatal(scanErr)
			}
			events := countAction(auditActions(t, env, org.ID), sandrunv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED)
			if tc.wantCode != 0 {
				wantCode(t, "revocation of an expired invitation", err, tc.wantCode)
				if revoked != nil || events != 0 {
					t.Fatalf("revoke_time = %v, revocation events = %d, want neither", revoked, events)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.tickAfterLock && env.Clock.Now().Before(expires) {
				t.Fatal("the clock never reached expiry, so the case proves nothing")
			}
			if state := resp.Msg.GetInvitation().GetState(); state != sandrunv1.InvitationState_INVITATION_STATE_REVOKED {
				t.Fatalf("state = %v, want revoked", state)
			}
			if revoked == nil || !revoked.Equal(started) || !revoked.Before(expires) {
				t.Fatalf("revoke_time = %v, want %s, before expire_time %s", revoked, started, expires)
			}
			if events != 1 {
				t.Fatalf("revocation events = %d, want 1", events)
			}
		})
	}
}

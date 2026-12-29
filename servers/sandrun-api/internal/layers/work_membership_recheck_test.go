// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestWorkWritesRecheckCallerMembership(t *testing.T) {
	t.Parallel()
	for _, write := range []struct {
		name   string
		audit  sandrunv1.AuditAction
		queued bool
		call   func(context.Context, *testenv.Clients, string, *sandrunv1.DevSession) error
	}{
		{
			name: "CancelRequest", audit: sandrunv1.AuditAction_AUDIT_ACTION_REQUEST_CANCELED, queued: true,
			call: func(ctx context.Context, c *testenv.Clients, org string, session *sandrunv1.DevSession) error {
				_, err := c.Work.CancelRequest(ctx, connect.NewRequest(&sandrunv1.CancelRequestRequest{
					OrganizationId: org, RequestId: session.GetDevSessionId(),
				}))
				return err
			},
		},
		{
			name: "DeleteRunner", audit: sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_DELETED,
			call: func(ctx context.Context, c *testenv.Clients, org string, session *sandrunv1.DevSession) error {
				_, err := c.Work.DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
					OrganizationId: org, RunnerId: session.GetRunnerId(),
				}))
				return err
			},
		},
		{
			name: "DeleteDevSession", audit: sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_DELETED,
			call: func(ctx context.Context, c *testenv.Clients, org string, session *sandrunv1.DevSession) error {
				_, err := c.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
					OrganizationId: org, DevSessionId: session.GetDevSessionId(),
				}))
				return err
			},
		},
	} {
		t.Run(write.name, func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name     string
				change   string
				wantCode connect.Code
			}{
				{name: "removed", change: "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", wantCode: connect.CodeNotFound},
				{name: "demoted", change: "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2", wantCode: connect.CodePermissionDenied},
				{name: "owner"},
				{name: "admin"},
				{name: "session_owner"},
			} {
				if tc.name == "session_owner" && write.audit != sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_DELETED {
					continue
				}
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					w := newWorkWorld(t, devsession.Timing{})
					profileID := w.createProfile(t, devProfileProto("linux-dev", 0, sandrunv1.Priority_PRIORITY_NORMAL))
					if write.queued {
						w.env.StopBackground()
					}
					session := w.createSessionWithin(t, w.env.User(w.org.Member), profileID)
					if !write.queued {
						session = w.waitState(t, session.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
						w.env.StopBackground()
					}
					before := readWorkWriteState(t, w, session, write.audit)
					caller := w.org.Admin
					switch tc.name {
					case "owner":
						caller = w.org.Owner
					case "session_owner":
						caller = w.org.Member
					}
					workers := newProfileWorkers(t)
					call := func(ctx context.Context) error {
						return write.call(ctx, w.env.User(caller), w.org.ID, session)
					}
					if tc.change != "" {
						args := []any{w.org.ID, caller}
						if tc.name == "demoted" {
							args = append(args, int16(sandrunv1.Role_ROLE_MEMBER))
						}
						holder := holdTxOutsidePool(t, w.env, tc.change, args...)
						errc := workers.start(call)
						waitForLockWaiterOrError(t, w.env, lockWait{blockerPID: holder.pid, query: membershipRecheckQuery}, errc)
						holder.commit()
						wantCode(t, "write after membership change", workers.result("write after membership change", errc), tc.wantCode)
						if after := readWorkWriteState(t, w, session, write.audit); after != before {
							t.Fatalf("denied write changed work or audit events: %+v -> %+v", before, after)
						}
						return
					}
					if err := call(workers.ctx); err != nil {
						t.Fatal(err)
					}
					want := workWriteState{request: sandrunv1.RequestState_REQUEST_STATE_CANCELED, audits: before.audits + 1}
					if !write.queued {
						want.request = sandrunv1.RequestState_REQUEST_STATE_ENDED
						want.runner = sandrunv1.RunnerState_RUNNER_STATE_DELETED
					}
					if after := readWorkWriteState(t, w, session, write.audit); after != want {
						t.Fatalf("work and audit events after authorized write = %+v, want %+v", after, want)
					}
				})
			}
		})
	}
}

type workWriteState struct {
	request   sandrunv1.RequestState
	runner    sandrunv1.RunnerState
	audits    int
	sandboxes int
}

func readWorkWriteState(t *testing.T, w *workWorld, session *sandrunv1.DevSession, action sandrunv1.AuditAction) workWriteState {
	t.Helper()
	state := workWriteState{
		request:   w.session(t, session.GetDevSessionId()).GetState(),
		audits:    countAudit(t, w.env, w.org.ID, action),
		sandboxes: w.fake.Active(w.osOrg),
	}
	if id := session.GetRunnerId(); id != "" {
		state.runner = w.runner(t, id).GetState()
	}
	return state
}

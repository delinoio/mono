// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestRelayOpenRechecksMembershipAtAdmission changes the membership of the
// caller after the first membership check of a relay call and before the
// stream admission. A stream of an ended or superseded membership must be
// rejected without a stream open frame for the agent, and the current
// membership must still admit the stream.
func TestRelayOpenRechecksMembershipAtAdmission(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, peer *testenv.Env, org *testenv.Org)
		check  func(t *testing.T, err error)
		opens  int
	}{
		{
			name: "current membership",
			check: func(t *testing.T, err error) {
				if err != nil {
					t.Fatalf("Exec with the current membership: %v", err)
				}
			},
			opens: 1,
		},
		{
			name: "ended membership",
			change: func(t *testing.T, peer *testenv.Env, org *testenv.Org) {
				if _, err := peer.User(org.Owner).Member.RemoveMember(t.Context(), connect.NewRequest(&ownsandv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Member})); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, err error) {
				if testenv.Code(err) != connect.CodeNotFound {
					t.Fatalf("Exec after the membership ended = %v, want not_found", err)
				}
			},
		},
		{
			name:   "superseded membership",
			change: replaceMembership,
			check: func(t *testing.T, err error) {
				if testenv.Code(err) != connect.CodeUnavailable ||
					errDetail(err).GetSessionEndReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID {
					t.Fatalf("Exec after a replacement membership = %v, want GRANT_INVALID", err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The lease holder does not poll the peer's membership event, so
			// only the admission check can reject the stream.
			env := testenv.New(t, func(o *app.Options) {
				o.Timing.EventPoll = time.Hour
				o.RelayTiming.Acceptance = 20 * time.Second
				o.RelayTiming.RequestDeadline = 20 * time.Second
			})
			org, agent, sandboxID := runningSandbox(t, env)
			peer := env.StartPeer()
			relay := agent.ConnectRelay(serveExec)
			relay.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
			req := newExec(org.ID, sandboxID)
			grant, err := authorizeExec(t, env.User(org.Member), req)
			if err != nil {
				t.Fatal(err)
			}

			entered, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			env.App.Plane.SetBeforeRelayAdmission(func(context.Context) {
				close(entered)
				<-resume
			})
			t.Cleanup(func() {
				release()
				env.App.Plane.SetBeforeRelayAdmission(nil)
			})
			result := make(chan error, 1)
			go func() {
				c := env.ClientsWith(testenv.UserToken(org.Member), grantHeader(grant.GetGrantId()))
				result <- drainStream(c.Relay.Exec(t.Context(), connect.NewRequest(req)))
			}()
			select {
			case <-entered:
			case err := <-result:
				t.Fatalf("Exec ended before the admission check: %v", err)
			case <-time.After(30 * time.Second):
				t.Fatal("the admission hook did not run")
			}
			if tc.change != nil {
				tc.change(t, peer, org)
			}
			release()
			select {
			case err := <-result:
				tc.check(t, err)
			case <-time.After(30 * time.Second):
				t.Fatal("Exec did not return")
			}
			opens := 0
			for _, f := range relay.Frames() {
				if f.GetRelayStreamOpen() != nil {
					opens++
				}
			}
			if opens != tc.opens {
				t.Fatalf("agent saw %d stream open frames, want %d", opens, tc.opens)
			}
		})
	}
}

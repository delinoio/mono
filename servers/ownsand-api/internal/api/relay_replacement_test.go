// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestRelayExecReplacementWithBufferedReply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		replace bool
		rotate  bool
	}{
		{name: "replaced with terminal reply", replace: true},
		{name: "replaced at rotation", replace: true, rotate: true},
		{name: "half-close with terminal reply"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const rotation = time.Second
			env := testenv.New(t, func(o *app.Options) {
				o.RelayTiming.Keepalive = time.Minute
				o.RelayTiming.Acceptance = 10 * time.Second
				o.RelayTiming.RequestDeadline = 10 * time.Second
				o.RelayTiming.Rotation = time.Minute
				if tc.rotate {
					o.RelayTiming.Rotation = rotation
				}
			})
			org, agent, sandboxID := runningSandbox(t, env)
			entered, resume := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(resume) })
			handler := env.App.Handler()
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == ownsandv1connect.RelayServiceExecProcedure {
					w = &stalledCallerWriter{ResponseWriter: w, ctx: r.Context(), entered: entered, resume: resume}
				}
				handler.ServeHTTP(w, r)
			}))
			protocols := new(http.Protocols)
			protocols.SetUnencryptedHTTP2(true)
			server.Config.Protocols = protocols
			server.Start()
			defer server.Close()
			defer unblock()
			transport := &http.Transport{Protocols: protocols}
			defer transport.CloseIdleConnections()
			client := &http.Client{Transport: transport}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			peer := ownsandv1connect.NewRelayAgentServiceClient(client, server.URL).Connect(ctx)
			defer peer.CloseResponse()
			peer.RequestHeader().Set("Authorization", "Bearer "+env.SessionCredential(agent.Device))
			send := func(id uint64, sandbox string, payload proto.Message) {
				t.Helper()
				if err := peer.Send(&ownsandv1.ConnectRequest{Frame: datapath.MustNewFrame(id, sandbox, payload)}); err != nil {
					t.Fatal(err)
				}
			}
			receive := func(match func(*ownsandv1.DataFrame) bool) *ownsandv1.DataFrame {
				t.Helper()
				for {
					msg, err := peer.Receive()
					if err != nil {
						t.Fatal(err)
					}
					if f := msg.GetFrame(); match(f) {
						return f
					}
				}
			}
			send(0, "", &ownsandv1.RelayKeepalive{})
			receive(func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

			req := newExec(org.ID, sandboxID)
			grant, err := authorizeExec(t, org.OwnerClient, req)
			if err != nil {
				t.Fatal(err)
			}
			relayGrant := env.App.Plane.Grants.Get(grant.GetGrantId())
			old := env.App.Plane.Relays.Get(relayGrant.DeviceID, relayGrant.ChannelGen)
			if old == nil {
				t.Fatal("missing original connection")
			}
			request := connect.NewRequest(req)
			request.Header().Set("Authorization", "Bearer "+testenv.UserToken(org.Owner))
			request.Header().Set(api.RelayGrantHeader, grant.GetGrantId())
			relayClient := ownsandv1connect.NewRelayServiceClient(client, server.URL)
			result := make(chan acceptanceResult, 1)
			go func() {
				stream, err := relayClient.Exec(ctx, request)
				var events []*ownsandv1.ExecEvent
				if err == nil {
					events, err = collectExec(t, stream)
				}
				result <- acceptanceResult{events: events, err: err}
			}()

			open := receive(func(f *ownsandv1.DataFrame) bool { return f.GetRelayStreamOpen() != nil })
			id := open.GetStreamId()
			send(id, sandboxID, &ownsandv1.RelayWindowUpdate{IncrementBytes: datapath.MinWindowSize})
			receive(func(f *ownsandv1.DataFrame) bool { return f.GetExecRequest() != nil })
			send(id, sandboxID, &ownsandv1.RequestAccepted{})
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("the accepted event did not enter the caller writer")
			}

			event := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
				Status: &ownsandv1.ExecExited_ExitCode{},
			}}}
			if tc.rotate {
				event.Event = &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("queued")}}
			}
			send(id, sandboxID, event)
			// The echo proves the old connection dispatched the queued event.
			send(0, "", &ownsandv1.RelayKeepalive{EchoRequested: true})
			receive(func(f *ownsandv1.DataFrame) bool { return f.GetRelayKeepalive() != nil })
			if tc.replace {
				replacement := agent.ConnectRelay(nil)
				replacement.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool {
					return f.GetSupportedFrameKinds() != nil
				})
			} else if err := peer.CloseRequest(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-old.Done():
			case <-ctx.Done():
				t.Fatal("the original agent relay did not close")
			}
			if tc.rotate {
				// Keep the caller blocked through rotation, measured from
				// after the stream opened, before checking the final status.
				time.Sleep(rotation)
			}
			unblock()
			select {
			case got := <-result:
				if tc.replace {
					if testenv.Code(got.err) != connect.CodeUnavailable || len(got.events) != 1 || !hasAccepted(got.events) {
						t.Fatalf("Exec events = %v, error = %v, want only accepted and unavailable", got.events, got.err)
					}
				} else if got.err != nil || len(got.events) != 2 || got.events[0].GetAccepted() == nil || got.events[1].GetExited() == nil {
					t.Fatalf("Exec events = %v, error = %v, want accepted and exited", got.events, got.err)
				}
			case <-ctx.Done():
				t.Fatal("the caller did not finish")
			}
		})
	}
}

func TestRelayWriteFileReplacementAfterDequeuingResult(t *testing.T) {
	t.Parallel()
	for _, cancelCaller := range []bool{false, true} {
		name := "unavailable"
		if cancelCaller {
			name = "caller canceled"
		}
		t.Run(name, func(t *testing.T) {
			c := startWriteResultCall(t, 20*time.Second)
			dequeued := make(chan context.Context, 1)
			resume := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(resume) })
			plane := c.env.App.Plane
			plane.SetAfterWriteResponseDequeuedForTest(func(caller, _ context.Context) {
				dequeued <- caller
				<-resume
			})
			defer plane.SetAfterWriteResponseDequeuedForTest(nil)
			defer unblock()
			c.releaseWriteResult()
			var caller context.Context
			select {
			case caller = <-dequeued:
			case <-time.After(10 * time.Second):
				t.Fatal("the handler did not dequeue the result")
			}

			replacement := c.agent.ConnectRelay(nil)
			replacement.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool {
				return f.GetSupportedFrameKinds() != nil
			})
			want := connect.CodeUnavailable
			if cancelCaller {
				want = connect.CodeCanceled
				c.cancel()
				select {
				case <-caller.Done():
				case <-time.After(10 * time.Second):
					t.Fatal("the caller context did not end")
				}
			}
			unblock()
			if err := c.waitDone(t, 10*time.Second); testenv.Code(err) != want {
				t.Fatalf("WriteFile = %v, want %s", err, want)
			}
			waitRelayRPC(t, c.env, c.grant, want)
			c.requireCallFrames(t, 0)
		})
	}
}

// TestRelayReplacementWithoutSwapAtPrincipalLimit checks that a replacement
// that the agent accepts without naming the swap fails like another grant
// limit rejection when the principal has no slot for a second grant.
func TestRelayReplacementWithoutSwapAtPrincipalLimit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	var requests []*ownsandv1.ExecRequest
	var grantIDs []string
	for range grants.MaxPerPrincipal {
		// Refill the AuthorizeRelay rate budget of the principal.
		env.Clock.Advance(200 * time.Millisecond)
		req := newExec(org.ID, sandboxID)
		resp, err := authorizeExec(t, c, req)
		if err != nil {
			t.Fatal(err)
		}
		requests, grantIDs = append(requests, req), append(grantIDs, resp.GetGrantId())
	}
	agent.SetOnGrant(func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck {
		return &ownsandv1.RelayGrantAck{GrantId: g.GetGrantId(), Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED}
	})
	env.Clock.Advance(2 * time.Second)
	authID, _ := uuidv7.NewString()
	_, err := c.DataPath.AuthorizeRelay(t.Context(), connect.NewRequest(&ownsandv1.AuthorizeRelayRequest{
		OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: requests[0].GetExecId(), RequestDigest: relaybinding.ExecDigest(requests[0]), AuthorizationId: authID,
		ReplacesGrantId: &grantIDs[0],
	}))
	if testenv.Code(err) != connect.CodeResourceExhausted || errDetail(err).GetRetryAfter() == nil {
		t.Fatalf("replacement without the swap at the limit: %v", err)
	}
	if n := env.App.Plane.Grants.Len(); n != grants.MaxPerPrincipal {
		t.Fatalf("grants = %d, want %d", n, grants.MaxPerPrincipal)
	}
	if env.App.Plane.Grants.Admittable(grantIDs[0]) == nil {
		t.Fatal("the predecessor was removed")
	}
}

// TestRelayReplacementWithoutSwapAtDeviceLimit checks that a replacement that
// the agent accepts without naming the swap fails like another grant limit
// rejection when the device has no slot for a second grant.
func TestRelayReplacementWithoutSwapAtDeviceLimit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	request := newExec(org.ID, sandboxID)
	predecessor, err := authorizeExec(t, c, request)
	if err != nil {
		t.Fatal(err)
	}
	// Fill the other slots of the device in the registry: the principal limit
	// and the request rate do not let one caller fill a device over the API.
	for i := 1; i < grants.MaxPerDevice; i++ {
		id := fmt.Sprintf("filler-%d", i)
		if _, _, err := env.App.Plane.Grants.Reserve(grants.Request{AuthorizationID: id, DeviceID: agent.Device.ID,
			Principal: auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER, ID: id}}, func() string { return id }); err != nil {
			t.Fatal(err)
		}
	}
	successor := make(chan string, 1)
	agent.SetOnGrant(func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck {
		successor <- g.GetGrantId()
		return &ownsandv1.RelayGrantAck{GrantId: g.GetGrantId(), Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED}
	})
	env.Clock.Advance(2 * time.Second)
	authID, _ := uuidv7.NewString()
	predecessorID := predecessor.GetGrantId()
	_, err = c.DataPath.AuthorizeRelay(t.Context(), connect.NewRequest(&ownsandv1.AuthorizeRelayRequest{
		OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: request.GetExecId(), RequestDigest: relaybinding.ExecDigest(request), AuthorizationId: authID,
		ReplacesGrantId: &predecessorID,
	}))
	if testenv.Code(err) != connect.CodeResourceExhausted || errDetail(err).GetRetryAfter() == nil {
		t.Fatalf("replacement without the swap at the device limit: %v", err)
	}
	if n := env.App.Plane.Grants.Len(); n != grants.MaxPerDevice {
		t.Fatalf("grants = %d, want %d", n, grants.MaxPerDevice)
	}
	if env.App.Plane.Grants.Admittable(predecessorID) == nil {
		t.Fatal("the predecessor was removed")
	}
	// The agent installed the successor, so it is revoked there.
	successorID := <-successor
	agent.WaitFor("successor revocation", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetRelayGrantId() == successorID
	})
	if !strings.Contains(env.Logs.String(), `"grant_limit_reached":true`) {
		t.Fatal("relay_grant_ack does not record the limit rejection")
	}
}

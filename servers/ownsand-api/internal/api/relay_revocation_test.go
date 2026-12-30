// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// revocationTiming keeps every relay timer far beyond revocationWait, so a
// call that ends within revocationWait was ended by the revocation.
var revocationTiming = api.RelayTiming{Rotation: time.Minute, Keepalive: 200 * time.Millisecond, Acceptance: 40 * time.Second,
	RequestDeadline: 40 * time.Second, GrantAck: time.Second, Signaling: 2 * time.Second}

const revocationWait = 10 * time.Second

func withRevocationTiming(opts *app.Options) {
	timing := revocationTiming
	opts.RelayTiming = &timing
}

// relayState is how far a relay stream got when its grant is revoked.
type relayState int

const (
	relayAccepted relayState = iota
	relayUnaccepted
	// relayUnforwarded has no request frame: the agent grants no credit.
	relayUnforwarded
)

type revocationKind int

const (
	revokeByMembershipEnd revocationKind = iota
	revokeByAPIKey
	revokeBySandboxDelete
	revokeByDirectoryDenial
	revokeByDirectoryOutage
)

// revocationCall is one authorized relay call that has not started yet.
type revocationCall struct {
	grantID string
	// run makes the call. It calls onAccepted when the caller receives the
	// accepted event of a server stream.
	run func(ctx context.Context, clients *testenv.Clients, onAccepted func()) error
}

func execCall(t *testing.T, c *testenv.Clients, orgID, sandboxID string) revocationCall {
	req := newExec(orgID, sandboxID)
	grant, err := authorizeExec(t, c, req)
	if err != nil {
		t.Fatal(err)
	}
	return revocationCall{grant.GetGrantId(), func(ctx context.Context, clients *testenv.Clients, onAccepted func()) error {
		stream, err := clients.Relay.Exec(ctx, connect.NewRequest(req))
		if err != nil {
			return err
		}
		for stream.Receive() {
			if stream.Msg().GetEvent().GetAccepted() != nil {
				onAccepted()
			}
		}
		return stream.Err()
	}}
}

// attachCall attaches under the grant of an exec.
func attachCall(t *testing.T, c *testenv.Clients, orgID, sandboxID string) revocationCall {
	req := newExec(orgID, sandboxID)
	grant, err := authorizeExec(t, c, req)
	if err != nil {
		t.Fatal(err)
	}
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: sandboxID, ExecId: req.GetExecId()}
	return revocationCall{grant.GetGrantId(), func(ctx context.Context, clients *testenv.Clients, onAccepted func()) error {
		stream, err := clients.Relay.AttachExec(ctx, connect.NewRequest(attach))
		if err != nil {
			return err
		}
		for stream.Receive() {
			if stream.Msg().GetEvent().GetAccepted() != nil {
				onAccepted()
			}
		}
		return stream.Err()
	}}
}

func readCall(t *testing.T, c *testenv.Clients, orgID, sandboxID string) revocationCall {
	readID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	req := &ownsandv1.ReadFileRequest{OrganizationId: orgID, SandboxId: sandboxID, ReadId: readID, Path: "/etc/hostname", BindingSalt: salt}
	grantID := authorize(t, c, orgID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, readID, relaybinding.ReadFileDigest(req))
	return revocationCall{grantID, func(ctx context.Context, clients *testenv.Clients, onAccepted func()) error {
		stream, err := clients.Relay.ReadFile(ctx, connect.NewRequest(req))
		if err != nil {
			return err
		}
		for stream.Receive() {
			if stream.Msg().GetEvent().GetAccepted() != nil {
				onAccepted()
			}
		}
		return stream.Err()
	}}
}

func writeCall(t *testing.T, c *testenv.Clients, orgID, sandboxID string) revocationCall {
	writeID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	req := &ownsandv1.WriteFileRequest{OrganizationId: orgID, SandboxId: sandboxID, WriteId: writeID, Path: "/tmp/x", BindingSalt: salt, Data: []byte("data")}
	grantID := authorize(t, c, orgID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(req))
	return revocationCall{grantID, func(ctx context.Context, clients *testenv.Clients, _ func()) error {
		_, err := clients.Relay.WriteFile(ctx, connect.NewRequest(req))
		return err
	}}
}

// startRevocationCall connects the fake agent relay, starts the call and
// returns when the stream reached state. The agent never answers beyond the
// accepted notice.
func startRevocationCall(t *testing.T, ctx context.Context, agent *testenv.FakeAgent, clients *testenv.Clients, call revocationCall, state relayState) (*testenv.FakeRelay, uint64, <-chan error) {
	t.Helper()
	received := make(chan *testenv.RelayStream, 1)
	onRequest := func(s *testenv.RelayStream, _ *ownsandv1.DataFrame) {
		if state == relayAccepted {
			s.Send(&ownsandv1.RequestAccepted{})
		}
		received <- s
	}
	var r *testenv.FakeRelay
	if state == relayUnforwarded {
		r = agent.ConnectRelayWithWindow(0, onRequest)
	} else {
		r = agent.ConnectRelay(onRequest)
	}
	accepted := make(chan struct{}, 1)
	result := make(chan error, 1)
	go func() {
		result <- call.run(ctx, clients, func() { accepted <- struct{}{} })
	}()
	if state == relayUnforwarded {
		open := r.WaitFrame("stream open", func(f *ownsandv1.DataFrame) bool {
			return f.GetRelayStreamOpen().GetGrantId() == call.grantID
		})
		return r, open.GetStreamId(), result
	}
	var id uint64
	select {
	case s := <-received:
		id = s.ID
	case err := <-result:
		t.Fatalf("the call ended before the agent received the request: %v", err)
	case <-time.After(revocationWait):
		t.Fatal("the agent did not receive the request")
	}
	return r, id, result
}

func assertRevoked(t *testing.T, result <-chan error) {
	t.Helper()
	select {
	case err := <-result:
		if testenv.Code(err) != connect.CodeUnavailable || errDetail(err).GetSessionEndReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED {
			t.Fatalf("revoked call ended with %v, want unavailable with reason REVOKED", err)
		}
	case <-time.After(revocationWait):
		t.Fatal("the revoked call did not end")
	}
}

func isStreamClose(id uint64) func(*ownsandv1.DataFrame) bool {
	return func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == id && f.GetRelayStreamClose() != nil }
}

// TestSharedRelayRevocationEndsOpenCalls checks that the control plane
// closes the relay streams of a revoked grant itself, so each open call has
// to report the revocation without any frame from the agent.
func TestSharedRelayRevocationEndsOpenCalls(t *testing.T) {
	t.Parallel()
	type newCall func(t *testing.T, c *testenv.Clients, orgID, sandboxID string) revocationCall
	for _, test := range []struct {
		name   string
		call   newCall
		state  relayState
		revoke revocationKind
	}{
		{"exec accepted, API key revoked", execCall, relayAccepted, revokeByAPIKey},
		{"exec accepted, directory outage", execCall, relayAccepted, revokeByDirectoryOutage},
		{"exec accepted, membership ended", execCall, relayAccepted, revokeByMembershipEnd},
		{"attach accepted, directory denial", attachCall, relayAccepted, revokeByDirectoryDenial},
		{"read unaccepted, sandbox deleted", readCall, relayUnaccepted, revokeBySandboxDelete},
		{"exec unforwarded, API key revoked", execCall, relayUnforwarded, revokeByAPIKey},
		{"write forwarded, API key revoked", writeCall, relayUnaccepted, revokeByAPIKey},
		{"write unforwarded, membership ended", writeCall, relayUnforwarded, revokeByMembershipEnd},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			env, d := sharedEnv(t, withRevocationTiming)
			owner := env.User("alice")
			if _, err := owner.Billing.GetBillingStatus(ctx, connect.NewRequest(&ownsandv1.GetBillingStatusRequest{OrganizationId: d.org})); err != nil {
				t.Fatal(err)
			}
			env.AllowBilling(ctx, d.org)
			_, agent := setupAgent(t, env, &testenv.Org{ID: d.org, OwnerClient: owner}, nil)
			created, err := owner.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(d.org)))
			if err != nil {
				t.Fatal(err)
			}
			sandboxID := created.Msg.GetSandbox().GetSandboxId()
			waitState(t, owner, d.org, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

			token := testenv.UserToken("alice")
			keyID := ""
			switch test.revoke {
			case revokeByMembershipEnd, revokeByDirectoryDenial, revokeByDirectoryOutage:
				token = testenv.UserToken("bob")
			case revokeByAPIKey:
				key, err := owner.APIKey.CreateApiKey(ctx, connect.NewRequest(&ownsandv1.CreateApiKeyRequest{OrganizationId: d.org, Name: "ci"}))
				if err != nil {
					t.Fatal(err)
				}
				token, keyID = key.Msg.GetApiKeySecret(), key.Msg.GetApiKey().GetApiKeyId()
			}
			call := test.call(t, env.Clients(token), d.org, sandboxID)
			r, streamID, result := startRevocationCall(t, ctx, agent, env.ClientsWith(token, grantHeader(call.grantID)), call, test.state)

			switch test.revoke {
			case revokeByMembershipEnd:
				d.rejoined.Store(true)
				if _, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET check_after=now() WHERE user_id='bob'"); err != nil {
					t.Fatal(err)
				}
			case revokeByAPIKey:
				_, err = owner.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: d.org, ApiKeyId: keyID}))
			case revokeBySandboxDelete:
				_, err = owner.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: d.org, SandboxId: sandboxID}))
			case revokeByDirectoryOutage:
				d.offline.Store(true)
				env.App.Plane.CheckStreams(ctx)
			case revokeByDirectoryDenial:
				d.revoked.Store(true)
				env.App.Plane.CheckStreams(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}

			assertRevoked(t, result)
			r.WaitFrame("stream close", isStreamClose(streamID))
			if test.state == relayUnforwarded {
				for _, f := range r.Frames() {
					if f.GetStreamId() == streamID && datapath.IsRequestKind(f.GetKind()) {
						t.Fatalf("the request frame reached the agent: %v", f.GetKind())
					}
				}
			}
		})
	}
}

// Agent-initiated revocation still closes a call even if the directory
// has not yet reported a change to the control plane.
func TestAgentRevocationEndsOpenCall(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	env, d := sharedEnv(t, withRevocationTiming)
	owner := env.User("alice")
	if _, err := owner.Billing.GetBillingStatus(ctx, connect.NewRequest(&ownsandv1.GetBillingStatusRequest{OrganizationId: d.org})); err != nil {
		t.Fatal(err)
	}
	env.AllowBilling(ctx, d.org)
	_, agent := setupAgent(t, env, &testenv.Org{ID: d.org, OwnerClient: owner}, nil)
	created, err := owner.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(d.org)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, owner, d.org, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	call := execCall(t, owner, d.org, sandboxID)
	r, streamID, result := startRevocationCall(t, ctx, agent, env.ClientsWith(testenv.UserToken("alice"), grantHeader(call.grantID)), call, relayAccepted)
	r.SendFrame(datapath.MustNewFrame(streamID, sandboxID, &ownsandv1.SessionEnd{Reason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED}))
	assertRevoked(t, result)
}

// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// holdReplacedChannel keeps the teardown of the next closing agent channel
// before it unregisters, so the channel's relay grants stay registered. It
// returns a channel that closes when the teardown is held and the function
// that lets it continue.
func holdReplacedChannel(t *testing.T, env *testenv.Env) (held <-chan struct{}, release func()) {
	t.Helper()
	svc := env.App.Service
	entered, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc.SetBeforeCommandMarkClosedForTest(func(*hub.Conn) {
		once.Do(func() {
			svc.SetBeforeCommandMarkClosedForTest(nil)
			close(entered)
			<-resume
		})
	})
	release = sync.OnceFunc(func() { close(resume) })
	t.Cleanup(func() {
		svc.SetBeforeCommandMarkClosedForTest(nil)
		release()
	})
	return entered, release
}

func relayAuthorization(t *testing.T, orgID, sandboxID string, req *ownsandv1.ExecRequest) *ownsandv1.AuthorizeRelayRequest {
	t.Helper()
	authID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return &ownsandv1.AuthorizeRelayRequest{OrganizationId: orgID, SandboxId: sandboxID,
		OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationId: req.GetExecId(),
		RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}
}

func awaitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal(what)
	}
}

// TestAuthorizeRelayRetryDuringChannelReplacement repeats an AuthorizeRelay
// after a new agent channel replaced the channel of its grant and before the
// replaced channel removed that grant.
func TestAuthorizeRelayRetryDuringChannelReplacement(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agentA, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	exec := newExec(org.ID, sandboxID)
	areq := relayAuthorization(t, org.ID, sandboxID, exec)
	first, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil {
		t.Fatal(err)
	}
	firstID := first.Msg.GetGrantId()
	again, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil || again.Msg.GetGrantId() != firstID {
		t.Fatalf("retry on an unchanged channel: %v %v", again, err)
	}

	held, release := holdReplacedChannel(t, env)
	agentB := env.NewFakeAgent(agentA.Device)
	agentB.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0)
	// The new channel is current but has not reported its state yet.
	agentB.OpenChannelWithoutStateReport()
	awaitSignal(t, held, "the replaced channel did not start its teardown")
	if resp, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq)); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("retry before the new channel is live: %v %v", resp, err)
	}
	report := agentB.SendStateReport()
	agentB.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetStateAck().GetStateReport().GetReportSequence() == report
	})
	testenv.Eventually(t, "the new channel is live", func() bool { return env.App.Service.Hub.Live(agentA.Device.ID) != nil })
	if env.App.Plane.Grants.Get(firstID) == nil {
		t.Fatal("the replaced channel removed its grant, so the test does not cover the retry")
	}

	retry, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil {
		t.Fatal(err)
	}
	retryID := retry.Msg.GetGrantId()
	if retryID == firstID {
		t.Fatalf("the retry returned the grant %s of the replaced channel", firstID)
	}
	agentB.WaitFor("grant on the new channel", func(e *ownsandv1.AgentEnvelope) bool { return e.GetRelayGrant().GetGrantId() == retryID })
	// The late teardown of the replaced channel keeps the new grant.
	release()
	select {
	case <-agentA.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the replaced channel stayed open")
	}
	agentB.ConnectRelay(serveExec)
	execWith := func(grantID string) ([]*ownsandv1.ExecEvent, error) {
		stream, err := env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(grantID)).Relay.Exec(ctx, connect.NewRequest(exec))
		if err != nil {
			return nil, err
		}
		return collectExec(t, stream)
	}
	events, err := execWith(retryID)
	if err != nil || len(events) == 0 || events[len(events)-1].GetExited() == nil {
		t.Fatalf("relay exec with the new grant: %v %v", events, err)
	}
	if _, err := execWith(firstID); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("relay exec with the grant of the replaced channel: %v", err)
	}
}

// TestAuthorizeRelayReplacedBeforeResponse replaces the channel after a
// waiting call reserved its grant and the agent accepted it: the outcome is
// accepted and the grant is still registered when the call decides.
func TestAuthorizeRelayReplacedBeforeResponse(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agentA, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	areq := relayAuthorization(t, org.ID, sandboxID, newExec(org.ID, sandboxID))
	sent := make(chan string, 1)
	agentA.SetOnGrant(func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck { sent <- g.GetGrantId(); return nil })
	t.Cleanup(func() { agentA.SetOnGrant(nil) })
	if _, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq)); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("without an acknowledgement: %v", err)
	}
	var firstID string
	select {
	case firstID = <-sent:
	case <-time.After(10 * time.Second):
		t.Fatal("the grant did not reach the agent")
	}

	entered, resume := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	env.App.Plane.SetGrantWaitObserver(func(string) { close(entered); <-resume })
	result := make(chan error, 1)
	go func() {
		_, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
		result <- err
	}()
	awaitSignal(t, entered, "the retry did not reach the grant wait")
	env.App.Plane.SetGrantWaitObserver(nil)
	agentA.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantAck{RelayGrantAck: &ownsandv1.RelayGrantAck{
		GrantId: firstID, Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED}}})
	testenv.Eventually(t, "the grant is installed", func() bool { return env.App.Plane.Grants.Admittable(firstID) != nil })

	held, _ := holdReplacedChannel(t, env)
	agentB := env.NewFakeAgent(agentA.Device)
	agentB.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0)
	agentB.Connect()
	awaitSignal(t, held, "the replaced channel did not start its teardown")
	unblock()
	select {
	case err := <-result:
		if testenv.Code(err) != connect.CodeUnavailable {
			t.Fatalf("response after the replacement: %v, want unavailable", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the retry did not finish")
	}
	retry, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil || retry.Msg.GetGrantId() == firstID {
		t.Fatalf("retry after the replacement: %v %v", retry, err)
	}
}

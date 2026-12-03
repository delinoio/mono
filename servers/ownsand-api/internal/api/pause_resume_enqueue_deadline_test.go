// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// serverDeadlineMs is the Connect timeout that the pause and resume requests
// carry in these tests. The server applies it to the request context, while
// the client context stays open, so the client receives the code that the
// handler returns instead of a client-side deadline error.
const serverDeadlineMs = 200

// withServerDeadline sets the Connect timeout header on req.
func withServerDeadline[T any](req *connect.Request[T]) *connect.Request[T] {
	req.Header().Set("Connect-Timeout-Ms", strconv.Itoa(serverDeadlineMs))
	return req
}

// runningSandboxOnAgent creates a running sandbox on a fresh agent.
func runningSandboxOnAgent(t *testing.T, env *testenv.Env) (org *testenv.Org, sandboxID string, agent *testenv.FakeAgent) {
	t.Helper()
	org = env.NewOrg("alice")
	_, agent = setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID = created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	return org, sandboxID, agent
}

func assertChannelOpen(t *testing.T, agent *testenv.FakeAgent) {
	t.Helper()
	select {
	case <-agent.Closed():
		t.Fatalf("the agent channel closed: %v", agent.CloseErr())
	default:
	}
}

// TestPauseSandboxCallerDeadlineWhileWaitingForQueueSpace checks that a
// pause whose caller deadline ends while the send waits for queue space
// returns DeadlineExceeded, leaves the channel open and releases the caller
// pause attempt.
func TestPauseSandboxCallerDeadlineWhileWaitingForQueueSpace(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.App.Service.Hub.QueueFullWait = committedStateQueueFullWait
	org, sandboxID, agent := runningSandboxOnAgent(t, env)
	saturate(t, env, agent)

	_, err := org.OwnerClient.Sandbox.PauseSandbox(context.Background(), withServerDeadline(connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: sandboxID})))
	if got := testenv.Code(err); got != connect.CodeDeadlineExceeded {
		t.Fatalf("PauseSandbox code = %v (%v), want deadline_exceeded", got, err)
	}
	assertChannelOpen(t, agent)
	if id := pendingCallerPause(t, env, sandboxID); id != "" {
		t.Fatalf("caller pause attempt %q was not released", id)
	}
}

// TestResumeSandboxCallerDeadlineWhileWaitingForQueueSpace is the resume
// counterpart of the pause test.
func TestResumeSandboxCallerDeadlineWhileWaitingForQueueSpace(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.App.Service.Hub.QueueFullWait = committedStateQueueFullWait
	org, sandboxID, agent := runningSandboxOnAgent(t, env)
	c := org.OwnerClient
	if _, err := c.Sandbox.PauseSandbox(context.Background(), connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: sandboxID})); err != nil {
		t.Fatal(err)
	}
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	saturate(t, env, agent)

	_, err := c.Sandbox.ResumeSandbox(context.Background(), withServerDeadline(connect.NewRequest(&ownsandv1.ResumeSandboxRequest{OrganizationId: org.ID, SandboxId: sandboxID})))
	if got := testenv.Code(err); got != connect.CodeDeadlineExceeded {
		t.Fatalf("ResumeSandbox code = %v (%v), want deadline_exceeded", got, err)
	}
	assertChannelOpen(t, agent)
}

// TestPauseSandboxClosedChannelWhileWaitingForQueueSpace checks that a pause
// still reports Unavailable when the channel closes while the send waits.
func TestPauseSandboxClosedChannelWhileWaitingForQueueSpace(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.App.Service.Hub.QueueFullWait = committedStateQueueFullWait
	org, sandboxID, agent := runningSandboxOnAgent(t, env)
	saturate(t, env, agent)

	rpcCtx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := org.OwnerClient.Sandbox.PauseSandbox(rpcCtx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: sandboxID}))
		done <- err
	}()
	// The attempt is recorded before the send starts to wait.
	testenv.Eventually(t, "caller pause attempt recorded", func() bool { return pendingCallerPause(t, env, sandboxID) != "" })
	agent.Close()
	select {
	case err := <-done:
		if got := testenv.Code(err); got != connect.CodeUnavailable {
			t.Fatalf("PauseSandbox code = %v (%v), want unavailable", got, err)
		}
	case <-time.After(rpcTimeout):
		t.Fatal("PauseSandbox did not return after the channel closed")
	}
}

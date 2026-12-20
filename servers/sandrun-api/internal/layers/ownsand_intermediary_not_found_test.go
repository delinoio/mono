// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// intermediaryNotFound is what the Connect client reports for a plain HTTP
// 404 from a gateway: not_found, but not a wire error.
func intermediaryNotFound() error {
	return connect.NewError(connect.CodeNotFound, errors.New("404 from a gateway"))
}

// TestStartupSandboxIgnoresIntermediaryNotFound verifies that a gateway 404 on
// the startup status read leaves the runner CREATING and recovers on retry,
// while an OwnSand wire not_found fails the start.
func TestStartupSandboxIgnoresIntermediaryNotFound(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.StartRunning = false
		o.GetError = intermediaryNotFound()
	})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	session := w.createSession(t, w.env.User(w.org.Member), profileID)
	starting := w.waitState(t, session.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_STARTING)
	runnerID := starting.GetRunnerId()
	sandboxID := w.runner(t, runnerID).GetOwnsandSandboxId()

	eventually(t, "repeated status reads", func() bool { return w.fake.Calls("GetSandbox") >= 3 })
	staysCtx(t, "the runner keeps starting", func(ctx context.Context) (bool, error) {
		runner, err := w.runnerCtx(ctx, runnerID)
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_CREATING, err
	})
	w.fake.SetRunning(w.osOrg, sandboxID)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.GetError = nil })
	running := w.waitState(t, session.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if running.GetRunnerId() != runnerID {
		t.Fatalf("recovered session runner = %q, want %q", running.GetRunnerId(), runnerID)
	}
}

// TestActiveSandboxIgnoresIntermediaryNotFound verifies that a gateway 404 on
// the status read of a running runner does not end it.
func TestActiveSandboxIgnoresIntermediaryNotFound(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	session := w.createSession(t, w.env.User(w.org.Member), profileID)
	session = w.waitState(t, session.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	runnerID := session.GetRunnerId()

	calls := w.fake.Calls("GetSandbox")
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.GetError = intermediaryNotFound() })
	eventually(t, "status reads that fail with the gateway 404", func() bool { return w.fake.Calls("GetSandbox") >= calls+3 })
	staysCtx(t, "the runner keeps running", func(ctx context.Context) (bool, error) {
		runner, err := w.runnerCtx(ctx, runnerID)
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_BUSY, err
	})
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.GetError = nil })
	calls = w.fake.Calls("GetSandbox")
	eventually(t, "status reads after recovery", func() bool { return w.fake.Calls("GetSandbox") >= calls+2 })
	if state := w.runner(t, runnerID).GetState(); state != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("runner state after recovery = %s", state)
	}
}

// TestDeleteFinalizeIgnoresIntermediaryNotFound verifies that a gateway 404 on
// DeleteSandbox keeps the sandbox cleanup pending until a retry deletes it.
func TestDeleteFinalizeIgnoresIntermediaryNotFound(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := t.Context()
	member := w.env.User(w.org.Member)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	session := w.createSession(t, member, profileID)
	session = w.waitState(t, session.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	runnerID := session.GetRunnerId()

	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.DeleteError = intermediaryNotFound() })
	if _, err := member.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
		OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(),
	})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "repeated DeleteSandbox attempts", func() bool { return w.fake.Calls("DeleteSandbox") >= 3 })
	staysCtx(t, "the runner stays DELETING with its sandbox", func(ctx context.Context) (bool, error) {
		runner, err := w.runnerCtx(ctx, runnerID)
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETING && w.fake.Active(w.osOrg) == 1, err
	})
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.DeleteError = nil })
	eventuallyCtx(t, "the retry deletes the sandbox", func(ctx context.Context) (bool, error) {
		runner, err := w.runnerCtx(ctx, runnerID)
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED, err
	})
	if got := w.fake.Active(w.osOrg); got != 0 {
		t.Fatalf("active sandboxes after the retry = %d, want 0", got)
	}
}

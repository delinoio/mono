// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// deleteStepDeadline bounds each wait of the key rotation tests for the fake
// deletion to start and for the deletion RPC to return. Both normally take
// milliseconds; the bound only turns a missing event into a diagnosed failure
// instead of a wait for the package test timeout.
const deleteStepDeadline = 10 * time.Second

// awaitDeleteHookStarted waits until the held fake deletion is in flight.
// deleted is the result channel of a direct deletion RPC, or nil when the
// deletion starts in the background. A result on deleted before the hook ran
// is reported at once, because the RPC cannot finish while the hook holds the
// only call that reaches OwnSand.
func awaitDeleteHookStarted(started <-chan struct{}, deleted <-chan error, within time.Duration) error {
	timer := time.NewTimer(within)
	defer timer.Stop()
	select {
	case <-started:
		return nil
	case err := <-deleted:
		return fmt.Errorf("the deletion RPC returned before the fake deletion started (RPC error: %v)", err)
	case <-timer.C:
		return fmt.Errorf("the fake deletion never started within %s", within)
	}
}

// awaitDeleteResult waits for the result of the deletion RPC and returns its
// error. A missing result fails with a message that differs from the one for a
// deletion that never started.
func awaitDeleteResult(deleted <-chan error, within time.Duration) error {
	timer := time.NewTimer(within)
	defer timer.Stop()
	select {
	case err := <-deleted:
		return err
	case <-timer.C:
		return fmt.Errorf("the deletion RPC returned no result within %s after the key rotation", within)
	}
}

// holdFirstDeleteAndReject makes every DeleteSandbox call wait until the test
// replaces the OwnSand key. Then the first call fails like OwnSand rejecting
// the old key on the wire, and later calls pass through to the fake, which
// accepts only the replacement key. Holding all calls keeps another attempt
// from reaching OwnSand with the old key between the rotation of the fake and
// the stored link. started reports that the first call is in flight; rotate
// replaces the key and releases the calls. The test cleanup releases the calls
// too, so a test that ends before it rotates leaves no blocked deletion.
func holdFirstDeleteAndReject(t *testing.T, w *workWorld) (started <-chan struct{}, rotate func()) {
	t.Helper()
	startedCh, releaseCh := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseCh) })
	t.Cleanup(release)
	var calls atomic.Int32
	w.fake.SetDeleteHook(func(ctx context.Context) error {
		first := calls.Add(1) == 1
		if first {
			close(startedCh)
		}
		select {
		case <-releaseCh:
		case <-ctx.Done():
			return ctx.Err()
		}
		if first {
			return connect.NewWireError(connect.CodeUnauthenticated, errors.New("invalid API key"))
		}
		return nil
	})
	return startedCh, func() {
		t.Helper()
		w.fake.AddOrg(w.osOrg, ownsandKey('b'))
		if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('b')); err != nil {
			t.Fatal(err)
		}
		release()
	}
}

func (w *workWorld) linkState(t *testing.T) sandrunv1.OwnSandLinkState {
	t.Helper()
	got, err := w.env.User(w.org.Member).OwnSandLink.GetOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
	if err != nil || got.Msg.GetLink() == nil {
		t.Fatalf("read the link: %v %v", got, err)
	}
	return got.Msg.GetLink().GetState()
}

// TestDeleteSandboxRetriesWithReplacedKey verifies that OwnSand's rejection
// of a key that an admin replaced while the sandbox deletion was in flight
// does not end the deletion through idle_ttl: the runner stays DELETING and
// the next attempt deletes the sandbox with the replacement key. The link
// stays ACTIVE because the rejected key is no longer the stored key.
func TestDeleteSandboxRetriesWithReplacedKey(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	member := w.env.User(w.org.Member)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	session := w.createSession(t, member, profileID)
	session = w.waitState(t, session.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	runnerID := session.GetRunnerId()

	started, rotate := holdFirstDeleteAndReject(t, w)
	deleted := make(chan error, 1)
	go func() {
		_, err := member.DevSession.DeleteDevSession(t.Context(), connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(),
		}))
		deleted <- err
	}()
	if err := awaitDeleteHookStarted(started, deleted, deleteStepDeadline); err != nil {
		t.Fatal(err)
	}
	rotate()
	if err := awaitDeleteResult(deleted, deleteStepDeadline); err != nil {
		t.Fatal(err)
	}

	w.eventuallyRunner(t, "the retry with the replacement key deletes the sandbox", runnerID, func(r *sandrunv1.Runner) bool {
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED && w.fake.Active(w.osOrg) == 0
	})
	if got := w.linkState(t); got != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE {
		t.Fatalf("link state = %s, want ACTIVE", got)
	}
}

// TestTerminalCleanupRetriesWithReplacedKey verifies the same for the cleanup
// of a runner that already ended: the pending mark survives the rejection of
// the replaced key, and the next pass deletes the sandbox with the new key.
func TestTerminalCleanupRetriesWithReplacedKey(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	w.fake.SetExec(func(_ context.Context, _ string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		code := int64(1)
		return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}, nil)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.DeleteError = connect.NewWireError(connect.CodeUnavailable, errors.New("device busy"))
	})
	// The fixture clock keeps warm fill in its backoff after one failed start.
	w.createProfile(t, devProfileProto("warm", 1, 0))
	pool := w.env.DB.Pool
	var runnerID string
	eventually(t, "a failed runner with pending sandbox cleanup", func() bool {
		err := pool.QueryRow(t.Context(), "SELECT runner_id::text FROM runners WHERE organization_id = $1 AND state = $2 AND end_reason = $3 AND sandbox_cleanup",
			w.org.ID, int16(sandrunv1.RunnerState_RUNNER_STATE_FAILED), int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED)).Scan(&runnerID)
		return err == nil && w.fake.Active(w.osOrg) == 1 && w.fake.Calls("DeleteSandbox") > 0
	})
	pending := func() bool {
		var p bool
		if err := pool.QueryRow(t.Context(), "SELECT sandbox_cleanup FROM runners WHERE runner_id = $1", runnerID).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}

	started, rotate := holdFirstDeleteAndReject(t, w)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.DeleteError = nil })
	if err := awaitDeleteHookStarted(started, nil, deleteStepDeadline); err != nil {
		t.Fatal(err)
	}
	rotate()
	eventually(t, "the next pass deletes the sandbox with the replacement key", func() bool {
		return !pending() && w.fake.Active(w.osOrg) == 0
	})
	if got := w.linkState(t); got != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE {
		t.Fatalf("link state = %s, want ACTIVE", got)
	}
}

// TestDeleteStepWaitsDiagnoseFailures verifies the bounded waits of the key
// rotation tests: a deletion that never starts, an RPC result that arrives
// before the deletion started, and a missing RPC result fail with distinct
// messages, and a normal sequence passes.
func TestDeleteStepWaitsDiagnoseFailures(t *testing.T) {
	t.Parallel()
	const short = 20 * time.Millisecond

	t.Run("hook never entered", func(t *testing.T) {
		t.Parallel()
		err := awaitDeleteHookStarted(make(chan struct{}), make(chan error, 1), short)
		if err == nil || !strings.Contains(err.Error(), "never started") {
			t.Fatalf("err = %v, want the never-started diagnostic", err)
		}
	})
	t.Run("RPC result before readiness", func(t *testing.T) {
		t.Parallel()
		deleted := make(chan error, 1)
		deleted <- errors.New("rpc failed")
		began := time.Now()
		err := awaitDeleteHookStarted(make(chan struct{}), deleted, time.Minute)
		if err == nil || !strings.Contains(err.Error(), "returned before") || !strings.Contains(err.Error(), "rpc failed") {
			t.Fatalf("err = %v, want the early-result diagnostic with the RPC error", err)
		}
		if elapsed := time.Since(began); elapsed > 10*time.Second {
			t.Fatalf("the early result took %s to report", elapsed)
		}
	})
	t.Run("RPC result missing", func(t *testing.T) {
		t.Parallel()
		err := awaitDeleteResult(make(chan error, 1), short)
		if err == nil || !strings.Contains(err.Error(), "returned no result") {
			t.Fatalf("err = %v, want the missing-result diagnostic", err)
		}
	})
	t.Run("normal sequence", func(t *testing.T) {
		t.Parallel()
		started, deleted := make(chan struct{}), make(chan error, 1)
		close(started)
		if err := awaitDeleteHookStarted(started, deleted, time.Minute); err != nil {
			t.Fatal(err)
		}
		deleted <- nil
		if err := awaitDeleteResult(deleted, time.Minute); err != nil {
			t.Fatal(err)
		}
	})
}

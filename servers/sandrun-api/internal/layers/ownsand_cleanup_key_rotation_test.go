// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// holdFirstDeleteAndReject makes every DeleteSandbox call wait until the test
// replaces the OwnSand key. Then the first call fails like OwnSand rejecting
// the old key on the wire, and later calls pass through to the fake, which
// accepts only the replacement key. Holding all calls keeps another attempt
// from reaching OwnSand with the old key between the rotation of the fake and
// the stored link. started reports that the first call is in flight; rotate
// replaces the key and releases the calls.
func holdFirstDeleteAndReject(t *testing.T, w *workWorld) (started <-chan struct{}, rotate func()) {
	t.Helper()
	startedCh, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	w.fake.SetDeleteHook(func(ctx context.Context) error {
		first := calls.Add(1) == 1
		if first {
			close(startedCh)
		}
		select {
		case <-release:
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
		close(release)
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
	<-started
	rotate()
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}

	eventually(t, "the retry with the replacement key deletes the sandbox", func() bool {
		return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED && w.fake.Active(w.osOrg) == 0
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
	<-started
	rotate()
	eventually(t, "the next pass deletes the sandbox with the replacement key", func() bool {
		return !pending() && w.fake.Active(w.osOrg) == 0
	})
	if got := w.linkState(t); got != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE {
		t.Fatalf("link state = %s, want ACTIVE", got)
	}
}

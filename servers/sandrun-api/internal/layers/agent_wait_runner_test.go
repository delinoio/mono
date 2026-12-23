// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// runnerStateFixture is a Work service whose GetRunner answers the first
// pending reads with a runner in the preparing state, then either answers with
// the busy state or stalls until the client gives up or the test ends. The
// stalled channel closes when the first read stalls, and canceled closes when
// the request context of a stalled read is canceled.
type runnerStateFixture struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
	pendingReads int32
	stallAfter   bool
	reads        atomic.Int32
	stalled      chan struct{}
	stallOnce    sync.Once
	canceled     chan struct{}
	release      chan struct{}
}

func (f *runnerStateFixture) GetRunner(ctx context.Context, req *connect.Request[sandrunv1.GetRunnerRequest]) (*connect.Response[sandrunv1.GetRunnerResponse], error) {
	state := sandrunv1.RunnerState_RUNNER_STATE_PREPARING
	if f.reads.Add(1) > f.pendingReads {
		if f.stallAfter {
			f.stallOnce.Do(func() { close(f.stalled) })
			select {
			case <-ctx.Done():
				close(f.canceled)
				return nil, ctx.Err()
			case <-f.release:
				return nil, connect.NewError(connect.CodeUnavailable, nil)
			}
		}
		state = sandrunv1.RunnerState_RUNNER_STATE_BUSY
	}
	return connect.NewResponse(&sandrunv1.GetRunnerResponse{Runner: &sandrunv1.Runner{RunnerId: req.Msg.GetRunnerId(), State: state}}), nil
}

func newRunnerStateFixture(t *testing.T, pendingReads int32, stallAfter bool) (sandrunv1connect.WorkServiceClient, *runnerStateFixture) {
	t.Helper()
	fixture := &runnerStateFixture{pendingReads: pendingReads, stallAfter: stallAfter, stalled: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
	path, handler := sandrunv1connect.NewWorkServiceHandler(fixture)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	server := httptest.NewServer(mux)
	// Release first so a handler that is still stalled returns before the
	// server closes.
	t.Cleanup(func() {
		close(fixture.release)
		server.Close()
	})
	return sandrunv1connect.NewWorkServiceClient(server.Client(), server.URL), fixture
}

func TestWaitRunnerStateBoundsStalledReadByTheSharedDeadline(t *testing.T) {
	t.Parallel()
	work, fixture := newRunnerStateFixture(t, 2, true)
	deadline := newTriggeredDeadline(t.Context(), observeBudget)
	defer deadline.cancel()
	// The deadline passes once the stalled read is in the handler, so the wait
	// can only end by cutting that read.
	go func() {
		select {
		case <-fixture.stalled:
			deadline.fire()
		case <-deadline.Done():
		}
	}()
	// The wait runs in a goroutine so that a read that ignores the deadline
	// fails the test at the backstop instead of hanging it.
	done := make(chan error, 1)
	go func() {
		_, err := waitRunnerState(deadline, work, "org", "runner", sandrunv1.RunnerState_RUNNER_STATE_BUSY)
		done <- err
	}()
	var err error
	select {
	case err = <-done:
	case <-time.After(2 * observeBudget):
		t.Fatalf("the wait did not return after the deadline passed, with %d reads served: a read ignores the shared deadline", fixture.reads.Load())
	}
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for runner "+sandrunv1.RunnerState_RUNNER_STATE_BUSY.String()) {
		t.Fatalf("stalled wait error = %v, want a timeout report that names the expected state", err)
	}
	if !deadline.fired.Load() {
		t.Fatalf("the wait ended without the stalled read, after %d reads", fixture.reads.Load())
	}
	select {
	case <-fixture.canceled:
	case <-time.After(2 * observeBudget):
		t.Fatal("the request context of the stalled read was not canceled")
	}
	if got := fixture.reads.Load(); got != 3 {
		t.Fatalf("fixture served %d reads, want the two non-matching reads and then the stalled one", got)
	}
}

func TestWaitRunnerStateReturnsThePromptMatch(t *testing.T) {
	t.Parallel()
	work, fixture := newRunnerStateFixture(t, 2, false)
	ctx, cancel := context.WithTimeout(t.Context(), observeBudget)
	defer cancel()
	r, err := waitRunnerState(ctx, work, "org", "runner", sandrunv1.RunnerState_RUNNER_STATE_BUSY)
	if err != nil {
		t.Fatalf("wait = %v, want success on the first matching read", err)
	}
	if r.GetRunnerId() != "runner" || r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("runner = %v, want runner in the busy state", r)
	}
	if got := fixture.reads.Load(); got != 3 {
		t.Fatalf("fixture served %d reads, want 3", got)
	}
}

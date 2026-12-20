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

// requestStateFixture is a Work service whose GetRequest answers the first
// pending reads with a request in the queued state, then either answers with
// the ready state or stalls until the client gives up or the test ends. The
// stalled channel closes when the first read stalls.
type requestStateFixture struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
	pendingReads int32
	stallAfter   bool
	reads        atomic.Int32
	stalled      chan struct{}
	stallOnce    sync.Once
	release      chan struct{}
}

func (f *requestStateFixture) GetRequest(ctx context.Context, req *connect.Request[sandrunv1.GetRequestRequest]) (*connect.Response[sandrunv1.GetRequestResponse], error) {
	state := sandrunv1.RequestState_REQUEST_STATE_QUEUED
	if f.reads.Add(1) > f.pendingReads {
		if f.stallAfter {
			f.stallOnce.Do(func() { close(f.stalled) })
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-f.release:
				return nil, connect.NewError(connect.CodeUnavailable, nil)
			}
		}
		state = sandrunv1.RequestState_REQUEST_STATE_RUNNING
	}
	return connect.NewResponse(&sandrunv1.GetRequestResponse{Request: &sandrunv1.Request{RequestId: req.Msg.GetRequestId(), State: state}}), nil
}

func newRequestStateFixture(t *testing.T, pendingReads int32, stallAfter bool) (sandrunv1connect.WorkServiceClient, *requestStateFixture) {
	t.Helper()
	fixture := &requestStateFixture{pendingReads: pendingReads, stallAfter: stallAfter, stalled: make(chan struct{}), release: make(chan struct{})}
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

// triggeredDeadline is a context whose deadline passes when the test says so,
// not after a wall-clock budget. The wait under test reads it exactly as it
// reads a timeout context: Done closes and Err reports DeadlineExceeded.
//
// It exists because a fixed budget cannot promise that the reads before the
// stall are served first. Each read crosses a loopback connection, and on a
// loaded runner (Windows CI served only two reads in 0.42s of a 400ms budget)
// the budget can pass before the stalled read reaches the server. Keep it while
// the wait takes its shared deadline from a context; a fake clock in
// waitObserved would make it unnecessary.
type triggeredDeadline struct {
	context.Context
	cancel context.CancelFunc
	fired  atomic.Bool
}

// newTriggeredDeadline returns a context that expires only when fire runs. The
// backstop is a real timeout that turns a missing trigger into a failure that
// the test reports, not a hang.
func newTriggeredDeadline(parent context.Context, backstop time.Duration) *triggeredDeadline {
	ctx, cancel := context.WithTimeout(parent, backstop)
	return &triggeredDeadline{Context: ctx, cancel: cancel}
}

// Err reports DeadlineExceeded for a fired context, as a timeout context does.
func (d *triggeredDeadline) Err() error {
	err := d.Context.Err()
	if err != nil && d.fired.Load() {
		return context.DeadlineExceeded
	}
	return err
}

// fire passes the deadline.
func (d *triggeredDeadline) fire() {
	d.fired.Store(true)
	d.cancel()
}

func TestWaitRequestStateBoundsStalledReadByTheSharedDeadline(t *testing.T) {
	t.Parallel()
	work, fixture := newRequestStateFixture(t, 2, true)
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
		_, err := waitRequestState(deadline, work, "org", "req", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
		done <- err
	}()
	var err error
	select {
	case err = <-done:
	case <-time.After(2 * observeBudget):
		t.Fatalf("the wait did not return after the deadline passed, with %d reads served: a read ignores the shared deadline", fixture.reads.Load())
	}
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for request "+sandrunv1.RequestState_REQUEST_STATE_RUNNING.String()) {
		t.Fatalf("stalled wait error = %v, want a timeout report that names the expected state", err)
	}
	if !deadline.fired.Load() {
		t.Fatalf("the wait ended without the stalled read, after %d reads", fixture.reads.Load())
	}
	if got := fixture.reads.Load(); got != 3 {
		t.Fatalf("fixture served %d reads, want the two non-matching reads and then the stalled one", got)
	}
}

func TestWaitRequestStateReturnsThePromptMatch(t *testing.T) {
	t.Parallel()
	work, fixture := newRequestStateFixture(t, 2, false)
	ctx, cancel := context.WithTimeout(t.Context(), observeBudget)
	defer cancel()
	r, err := waitRequestState(ctx, work, "org", "req", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if err != nil {
		t.Fatalf("wait = %v, want success on the first matching read", err)
	}
	if r.GetRequestId() != "req" || r.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		t.Fatalf("request = %v, want req in the running state", r)
	}
	if got := fixture.reads.Load(); got != 3 {
		t.Fatalf("fixture served %d reads, want 3", got)
	}
}

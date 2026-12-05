// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

const recoveryLookupFailure = "first relay failure before acceptance"

// recoveryLookupOutcome is the result of one Exec or AttachExec call.
type recoveryLookupOutcome struct {
	result *ExecResult
	err    error
}

// awaitRecoveryLookupEntry waits until the lookup entered GetSandbox. When the
// operation outcome is also ready, select picks between the two ready cases at
// random, so a ready outcome is judged by the entry evidence: if the lookup
// entry was already published, the outcome is returned for the later checks.
// An outcome with no lookup entry is a genuine early end and is an error.
func awaitRecoveryLookupEntry(entered <-chan struct{}, done <-chan recoveryLookupOutcome, timeout time.Duration) (*recoveryLookupOutcome, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-entered:
		return nil, nil
	case got := <-done:
		select {
		case <-entered:
			return &got, nil
		default:
		}
		return nil, fmt.Errorf("operation ended before GetSandbox: %+v", got)
	case <-timer.C:
		return nil, errors.New("GetSandbox did not start")
	}
}

func TestAwaitRecoveryLookupEntryKeepsObservedEntry(t *testing.T) {
	t.Parallel()
	// Stage both signals before the observer runs so both select cases are
	// ready. Repeat to cover the pseudo-random case choice.
	for range 200 {
		entered, done := make(chan struct{}, 1), make(chan recoveryLookupOutcome, 1)
		want := recoveryLookupOutcome{err: errors.New("operation outcome")}
		entered <- struct{}{}
		done <- want
		early, err := awaitRecoveryLookupEntry(entered, done, time.Second)
		if err != nil {
			t.Fatalf("observed lookup entry was rejected: %v", err)
		}
		// Whichever case select took, the outcome is retained or still queued.
		if early == nil {
			select {
			case got := <-done:
				early = &got
			default:
				t.Fatal("operation outcome was lost")
			}
		}
		if early.err != want.err {
			t.Fatalf("outcome = %+v, want %+v", early, want)
		}
	}
}

func TestAwaitRecoveryLookupEntryRejectsResultBeforeLookup(t *testing.T) {
	t.Parallel()
	entered, done := make(chan struct{}, 1), make(chan recoveryLookupOutcome, 1)
	done <- recoveryLookupOutcome{err: errors.New("operation outcome")}
	early, err := awaitRecoveryLookupEntry(entered, done, time.Second)
	if err == nil || early != nil {
		t.Fatalf("result before lookup = (%+v, %v), want an error", early, err)
	}
}

func scriptRecoveryLookup(cp *fakeCP, attach, authFailure bool) {
	cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
		if authFailure && n == 2 {
			return authAction{err: failedPrecondition()}
		}
		return authAction{}
	}
	cp.relayScript = func(method string, n int) relayAction {
		if (method == "AttachExec") == attach {
			switch n {
			case 1:
				return relayAction{err: connect.NewError(connect.CodeUnavailable, errors.New(recoveryLookupFailure))}
			case 2:
				return relayAction{err: failedPrecondition()}
			}
		}
		// After a pre-start Exec interruption, the fake has no exec record.
		// Let the first AttachExec return not_found and trigger a resend.
		return relayAction{}
	}
}

func TestExecRecoveryLookupCancellation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		attach        bool
		authFailure   bool
		callerError   error
		wantExecCalls int
		wantAttach    int
	}{
		{name: "exec authorization", authFailure: true, wantExecCalls: 1},
		{name: "attach authorization", attach: true, authFailure: true, wantAttach: 1},
		{name: "resend stream", wantExecCalls: 2, wantAttach: 1},
		{name: "attach stream", attach: true, wantAttach: 2},
		{name: "caller cancellation", callerError: context.Canceled, wantExecCalls: 2, wantAttach: 1},
		{name: "caller deadline", attach: true, authFailure: true, callerError: context.DeadlineExceeded, wantAttach: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			scriptRecoveryLookup(cp, tc.attach, tc.authFailure)
			entered, canceled := make(chan struct{}, 1), make(chan struct{}, 1)
			var lookups atomic.Int32
			cp.beforeGetSandbox = func(ctx context.Context) error {
				first := lookups.Add(1) == 1
				if first {
					entered <- struct{}{}
				}
				<-ctx.Done()
				if first {
					canceled <- struct{}{}
				}
				return ctx.Err()
			}
			window := 700 * time.Millisecond
			if tc.callerError != nil {
				window = 4 * time.Second
			}
			s := cp.handle(t, recoveryDeadlineClient(t, cp, window))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.callerError == context.DeadlineExceeded {
				deadlineCtx, endDeadline := context.WithTimeout(ctx, time.Second)
				defer endDeadline()
				ctx = deadlineCtx
			}
			id := mustID(t)
			done := make(chan recoveryLookupOutcome, 1)
			go func() {
				if tc.attach {
					result, err := s.AttachExec(ctx, id, AttachParams{})
					done <- recoveryLookupOutcome{result, err}
					return
				}
				result, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
				done <- recoveryLookupOutcome{result, err}
			}()
			early, err := awaitRecoveryLookupEntry(entered, done, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if tc.callerError == context.Canceled {
				cancel()
			}
			limit := time.NewTimer(window + time.Second)
			defer limit.Stop()
			if early != nil {
				// The operation already ended after the lookup entered.
				done <- *early
			}
			select {
			case got := <-done:
				if got.result != nil {
					t.Fatalf("unexpected result: %+v", got.result)
				}
				if tc.callerError != nil {
					if got.err != tc.callerError {
						t.Fatalf("error = %v, want %v", got.err, tc.callerError)
					}
				} else {
					var dp *DataPathError
					var prior *connect.Error
					if !errors.As(got.err, &dp) || !errors.Is(got.err, errRecoveryDeadline) ||
						!errors.As(got.err, &prior) || prior.Code() != connect.CodeUnavailable || prior.Message() != recoveryLookupFailure {
						t.Fatalf("want a recovery deadline error wrapping the prior relay failure, got %v", got.err)
					}
				}
			case <-limit.C:
				t.Fatal("operation did not end within its recovery budget")
			}
			select {
			case <-canceled:
			case <-time.After(time.Second):
				t.Fatal("the server did not observe lookup cancellation")
			}
			if n := lookups.Load(); n != 1 {
				t.Fatalf("GetSandbox calls = %d, want 1", n)
			}
			if n := cp.relayCount("Exec"); n != tc.wantExecCalls {
				t.Fatalf("Exec calls = %d, want %d", n, tc.wantExecCalls)
			}
			if n := cp.relayCount("AttachExec"); n != tc.wantAttach {
				t.Fatalf("AttachExec calls = %d, want %d", n, tc.wantAttach)
			}
		})
	}
}

func TestExecRecoveryLookupTimelyTerminal(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	scriptRecoveryLookup(cp, false, true)
	cp.beforeGetSandbox = func(context.Context) error {
		cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
		return nil
	}
	cp.endReason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
	s := cp.handle(t, cp.client(t, TransportRelay))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
	if err != nil || result == nil || result.Kind != ExecResultSandboxEnded || result.EndReason != cp.endReason {
		t.Fatalf("Exec = (%+v, %v), want sandbox ended with %v", result, err, cp.endReason)
	}
}

func TestExecRecoveryLookupTimelyPause(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	scriptRecoveryLookup(cp, false, false)
	cp.agent.run = lineRun(1, 0)
	c := recoveryDeadlineClient(t, cp, 500*time.Millisecond)
	var mu sync.Mutex
	var resumeAt time.Time
	cp.beforeGetSandbox = func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		if resumeAt.IsZero() {
			cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
			resumeAt = time.Now().Add(c.timing.recoveryWindow + 50*time.Millisecond)
		} else if time.Now().After(resumeAt) {
			cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		}
		return nil
	}
	s := cp.handle(t, c)
	result, output := runExec(t, s)
	checkLines(t, result, output, 1)
	// Read the recorded history after the run so extra requests surface in the
	// count assertion instead of blocking a fake handler.
	requests := cp.execRequests()
	if len(requests) != 3 {
		t.Fatalf("Exec calls = %d, want 3", len(requests))
	}
	for _, got := range requests[1:] {
		if !proto.Equal(got, requests[0]) {
			t.Fatalf("resend = %v, want identical request %v", got, requests[0])
		}
	}
}

// recoveryLookupReply simulates a transport that returns a response even
// after the lookup context ends.
type recoveryLookupReply struct {
	ownsandv1connect.SandboxServiceClient
	t                 *testing.T
	state             ownsandv1.SandboxState
	calls             int
	afterCancellation func(context.Context)
}

func (r *recoveryLookupReply) GetSandbox(ctx context.Context, _ *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
	r.t.Helper()
	r.calls++
	// Bound the wait independently of the lookup context under test.
	waitCtx, cancel := context.WithTimeout(r.t.Context(), 2*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
	case <-waitCtx.Done():
		r.t.Errorf("GetSandbox fixture stopped waiting for lookup cancellation: %v", waitCtx.Err())
		return nil, waitCtx.Err()
	}
	if r.afterCancellation != nil {
		r.afterCancellation(ctx)
	}
	sb := &ownsandv1.Sandbox{State: r.state}
	return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: sb}), nil
}

func TestExecRecoveryLookupIgnoresLateState(t *testing.T) {
	t.Parallel()
	for _, state := range []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_PAUSED,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
	} {
		t.Run(state.String(), func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			scriptRecoveryLookup(cp, false, false)
			c := recoveryDeadlineClient(t, cp, 500*time.Millisecond)
			lookup := &recoveryLookupReply{t: t, state: state}
			c.sandboxes = lookup
			s := cp.handle(t, c)
			initialInfo := s.Info()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			lookup.afterCancellation = func(lookupCtx context.Context) {
				if cause := context.Cause(lookupCtx); cause != errRecoveryDeadline {
					t.Errorf("GetSandbox cancellation cause = %v, want %v", cause, errRecoveryDeadline)
				}
				cancel()
			}
			result, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
			if result != nil || !errors.Is(err, errRecoveryDeadline) || lookup.calls != 1 || cp.relayCount("Exec") != 2 {
				t.Fatalf("Exec = (%+v, %v), GetSandbox calls = %d, Exec calls = %d", result, err, lookup.calls, cp.relayCount("Exec"))
			}
			if !proto.Equal(s.Info(), initialInfo) {
				t.Fatalf("late reply updated sandbox info to %v", s.Info())
			}
		})
	}
}

func TestExecRecoveryLookupExpiredOrInactive(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	c := recoveryDeadlineClient(t, cp, 5*time.Millisecond)
	lookup := &recoveryLookupReply{t: t, state: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}
	c.sandboxes = lookup
	op := execOp{s: cp.handle(t, c), rec: newRecovery(0)}
	last := errors.New(recoveryLookupFailure)
	op.rec.fail(last)
	sb, err := op.lookupSandbox(context.Background(), nil)
	if sb != nil || !errors.Is(err, errRecoveryDeadline) || !errors.Is(err, last) || lookup.calls != 0 {
		t.Fatalf("expired lookup = (%v, %v), calls = %d", sb, err, lookup.calls)
	}

	op.rec.reset()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	sb, err = op.lookupSandbox(ctx, nil)
	if sb != nil || err != context.DeadlineExceeded || lookup.calls != 1 {
		t.Fatalf("lookup outside recovery = (%v, %v), calls = %d", sb, err, lookup.calls)
	}
}

// heldLookupReply holds the first GetSandbox of a peer exec until the test
// releases it, and then answers even though the lookup context ended. It
// models a reply that arrives after Sandbox.Close.
type heldLookupReply struct {
	ownsandv1connect.SandboxServiceClient
	t        *testing.T
	state    ownsandv1.SandboxState
	calls    atomic.Int32
	entered  chan struct{}
	canceled chan struct{}
	release  chan struct{}
}

func (r *heldLookupReply) GetSandbox(ctx context.Context, _ *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
	r.t.Helper()
	if r.calls.Add(1) != 1 {
		r.t.Errorf("GetSandbox call %d, want only the first lookup", r.calls.Load())
		return nil, errors.New("unexpected GetSandbox call")
	}
	close(r.entered)
	// Bound each wait independently of the lookup context under test.
	limit := time.NewTimer(5 * time.Second)
	defer limit.Stop()
	select {
	case <-ctx.Done():
		close(r.canceled)
	case <-limit.C:
		r.t.Error("lookup context was not canceled by Close")
		return nil, errors.New("lookup context was not canceled")
	}
	select {
	case <-r.release:
	case <-limit.C:
		r.t.Error("GetSandbox reply was not released")
		return nil, errors.New("reply was not released")
	}
	sb := &ownsandv1.Sandbox{State: r.state}
	return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: sb}), nil
}

// TestPeerExecLookupDiscardsReplyAfterClose closes the handle while the
// advisory lookup after failed_precondition is in flight. The lookup context
// ends with the close, a late terminal or paused reply is discarded, and the
// exec returns the handle-closed error with no retry.
func TestPeerExecLookupDiscardsReplyAfterClose(t *testing.T) {
	t.Parallel()
	for _, state := range []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
		ownsandv1.SandboxState_SANDBOX_STATE_PAUSED,
	} {
		t.Run(state.String(), func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			cp.p2pScript = func(int) p2pAction {
				return peerExecReply(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION})
			}
			c := cp.client(t, TransportPeerToPeer)
			lookup := &heldLookupReply{
				t:        t,
				state:    state,
				entered:  make(chan struct{}),
				canceled: make(chan struct{}),
				release:  make(chan struct{}),
			}
			c.sandboxes = lookup
			s := cp.handle(t, c)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan execResult, 1)
			go func() {
				result, err := s.Exec(ctx, ExecParams{Command: []string{"x"}})
				done <- execResult{res: result, err: err}
			}()
			select {
			case <-lookup.entered:
			case got := <-done:
				t.Fatalf("Exec ended before the lookup: %+v", got)
			case <-ctx.Done():
				t.Fatal("lookup did not start")
			}
			_ = s.Close()
			select {
			case <-lookup.canceled:
			case <-time.After(3 * time.Second):
				t.Fatal("Close did not cancel the lookup context")
			}
			// Deliver the reply after the close.
			close(lookup.release)
			select {
			case got := <-done:
				if got.res != nil || got.err != errHandleClosed {
					t.Fatalf("Exec = (%+v, %v), want the handle-closed error", got.res, got.err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Exec did not return after Close")
			}
			cp.mu.Lock()
			defer cp.mu.Unlock()
			if lookup.calls.Load() != 1 || cp.p2pRequests != 1 || len(cp.relayLog) != 0 {
				t.Errorf("after Close: %d GetSandbox calls, %d peer requests, relay calls %v", lookup.calls.Load(), cp.p2pRequests, cp.relayLog)
			}
		})
	}
}

// TestExecLookupSandboxHandleDone covers lookupSandbox directly: a closed
// handle ends a peer lookup, the caller's cancellation keeps precedence, and
// a nil handleDone (the relay) leaves the lookup unchanged.
func TestExecLookupSandboxHandleDone(t *testing.T) {
	t.Parallel()
	closed := make(chan struct{})
	close(closed)
	t.Run("closed before the lookup", func(t *testing.T) {
		t.Parallel()
		cp := newFakeCP(t)
		lookup := &recoveryLookupReply{t: t, state: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}
		c := cp.client(t, TransportPeerToPeer)
		c.sandboxes = lookup
		op := execOp{s: cp.handle(t, c), rec: newRecovery(0)}
		sb, err := op.lookupSandbox(t.Context(), closed)
		if sb != nil || err != errHandleClosed || lookup.calls != 0 {
			t.Fatalf("lookup = (%v, %v), calls = %d, want errHandleClosed and no call", sb, err, lookup.calls)
		}
	})
	t.Run("caller cancellation wins over close", func(t *testing.T) {
		t.Parallel()
		cp := newFakeCP(t)
		c := cp.client(t, TransportPeerToPeer)
		c.sandboxes = &recoveryLookupReply{t: t, state: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}
		op := execOp{s: cp.handle(t, c), rec: newRecovery(0)}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		sb, err := op.lookupSandbox(ctx, closed)
		if sb != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("lookup = (%v, %v), want context.Canceled", sb, err)
		}
	})
}

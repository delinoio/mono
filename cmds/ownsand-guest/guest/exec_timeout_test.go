// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const execFixtureBound = 10 * time.Second

// controlExecTimeout holds the first timeout until the test delivers it. A
// fallback timer bounds cleanup if an assertion fails before delivery.
func controlExecTimeout(h *harness) <-chan func() bool {
	armed := make(chan func() bool, 1)
	h.srv.execs.mu.Lock()
	h.srv.execs.timeoutAfterFunc = func(_ time.Duration, fire func()) func() bool {
		fallback := time.AfterFunc(2*execFixtureBound, fire)
		armed <- func() bool {
			if !fallback.Stop() {
				return false
			}
			fire()
			return true
		}
		return fallback.Stop
	}
	h.srv.execs.mu.Unlock()
	return armed
}

func deliverExecTimeout(t *testing.T, armed <-chan func() bool) {
	t.Helper()
	select {
	case fire := <-armed:
		if !fire() {
			t.Fatal("the exec timeout was no longer pending")
		}
	case <-time.After(execFixtureBound):
		t.Fatal("the exec did not arm its timeout")
	}
}

// startExecWithin starts a stream and returns a bounded wait for its terminal
// event. The test can observe readiness and deliver the timeout in between.
func (h *harness) startExecWithin(req *ownsandv1.ExecRequest) func() []*ownsandv1.ExecEvent {
	h.t.Helper()
	wait := h.startExecResult(req)
	return func() []*ownsandv1.ExecEvent {
		h.t.Helper()
		evs, err := wait()
		if err != nil {
			h.t.Fatal(err)
		}
		return evs
	}
}

// startExecResult is the non-fatal variant of startExecWithin: the returned
// wait reports a rejected request, a receive error or a missed terminal event
// as an error. A rejected request fails at once with the code and message of
// its error frame, and not when the bound ends.
func (h *harness) startExecResult(req *ownsandv1.ExecRequest) func() ([]*ownsandv1.ExecEvent, error) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), execFixtureBound)
	h.t.Cleanup(cancel)
	s := h.open(ctx)
	s.send(1, req)
	done := make(chan execResult, 1)
	go func() {
		defer s.s.CloseRequest()
		var evs []*ownsandv1.ExecEvent
		for {
			resp, err := s.s.Receive()
			if err != nil {
				done <- execResult{evs: evs, err: fmt.Errorf("receive exec events: %w", err), at: time.Now()}
				return
			}
			// The server ends the worker after an error frame without closing
			// the stream, so this frame is the only diagnostic of a rejection.
			if detail := resp.GetFrame().GetError(); detail != nil {
				done <- execResult{evs: evs, err: fmt.Errorf("exec request rejected: %s: %s", detail.GetCode(), detail.GetMessage()), at: time.Now()}
				return
			}
			ev := resp.GetFrame().GetExecEvent()
			if ev.GetKeepalive() != nil {
				continue
			}
			evs = append(evs, ev)
			switch ev.GetEvent().(type) {
			case *ownsandv1.ExecEvent_Exited, *ownsandv1.ExecEvent_Failed:
				done <- execResult{evs: evs, at: time.Now()}
				return
			}
		}
	}()
	deadline, _ := ctx.Deadline()
	return func() ([]*ownsandv1.ExecEvent, error) {
		h.t.Helper()
		defer cancel()
		return collectExecResult(ctx, done, deadline)
	}
}

// execResult is the outcome of an exec stream together with the time at which
// the receiver observed it.
type execResult struct {
	evs []*ownsandv1.ExecEvent
	err error
	at  time.Time
}

// collectExecResult returns the stream outcome that the receiver observed
// before deadline. A caller may collect after ctx expired, when both done and
// ctx.Done() are ready and select could choose either. The recorded receive
// time decides instead: a result observed before the deadline is returned
// whichever channel select chooses, and a result observed at or after the
// deadline reports the timeout even when it is already buffered. An expired
// ctx with no buffered result returns at once.
func collectExecResult(ctx context.Context, done <-chan execResult, deadline time.Time) ([]*ownsandv1.ExecEvent, error) {
	var r execResult
	select {
	case r = <-done:
	case <-ctx.Done():
		select {
		case r = <-done:
		default:
			return nil, execTimeoutError()
		}
	}
	if !r.at.Before(deadline) {
		return nil, execTimeoutError()
	}
	return r.evs, r.err
}

func execTimeoutError() error {
	return fmt.Errorf("no terminal event within %v: %w", execFixtureBound, context.DeadlineExceeded)
}

func TestStartExecResultReportsRejectedRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	// An exec request without a program is invalid, so the server answers with
	// an error frame and starts nothing.
	req := &ownsandv1.ExecRequest{SandboxId: testSandbox, ExecId: newID(t)}
	start := time.Now()
	evs, err := h.startExecResult(req)()
	if err == nil {
		t.Fatalf("a rejected exec request returned events %v and no error", evs)
	}
	const want = "exec request rejected: ERROR_CODE_INVALID_ARGUMENT: exec request needs an exec_id and a program"
	if err.Error() != want {
		t.Fatalf("error %q, want %q", err, want)
	}
	// The diagnostic comes from the error frame, not from the end of the bound.
	if elapsed := time.Since(start); elapsed >= execFixtureBound/2 {
		t.Fatalf("rejection reported after %v, want it to fail fast", elapsed)
	}
}

// collectExecResultWithin runs the collector and fails the test, instead of
// hanging it, when the collector waits for an event that cannot arrive.
func collectExecResultWithin(t *testing.T, ctx context.Context, done <-chan execResult, deadline time.Time) ([]*ownsandv1.ExecEvent, error) {
	t.Helper()
	type collected struct {
		evs []*ownsandv1.ExecEvent
		err error
	}
	out := make(chan collected, 1)
	go func() {
		evs, err := collectExecResult(ctx, done, deadline)
		out <- collected{evs, err}
	}()
	select {
	case c := <-out:
		return c.evs, c.err
	case <-time.After(execFixtureBound):
		t.Fatal("the collector kept waiting")
		return nil, nil
	}
}

// The deadline and the receive times are explicit, so no case depends on the
// wall clock. Cancelling the context stands for the deadline having passed.
func TestCollectExecResultHonorsReceiveTime(t *testing.T) {
	t.Parallel()
	deadline := time.Unix(1_000, 0)
	exited := []*ownsandv1.ExecEvent{{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{}}}}
	receiveErr := errors.New("receive exec events: stream closed")
	tests := []struct {
		name     string
		buffered *execResult
		expired  bool
		wantEvs  bool
		wantErr  error
	}{
		{name: "buffered before the deadline with an expired context", buffered: &execResult{evs: exited, at: deadline.Add(-time.Nanosecond)}, expired: true, wantEvs: true},
		{name: "buffered before the deadline with an active context", buffered: &execResult{evs: exited, at: deadline.Add(-time.Nanosecond)}, wantEvs: true},
		{name: "buffered at the deadline", buffered: &execResult{evs: exited, at: deadline}, expired: true, wantErr: context.DeadlineExceeded},
		{name: "buffered after the deadline", buffered: &execResult{evs: exited, at: deadline.Add(time.Nanosecond)}, expired: true, wantErr: context.DeadlineExceeded},
		{name: "buffered after the deadline with an active context", buffered: &execResult{evs: exited, at: deadline.Add(time.Nanosecond)}, wantErr: context.DeadlineExceeded},
		{name: "expired with no result", expired: true, wantErr: context.DeadlineExceeded},
		{name: "receive error before the deadline", buffered: &execResult{err: receiveErr, at: deadline.Add(-time.Nanosecond)}, wantErr: receiveErr},
		{name: "receive error after the deadline", buffered: &execResult{err: receiveErr, at: deadline.Add(time.Nanosecond)}, expired: true, wantErr: context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// Both channels are ready for the expired cases, so every run has
			// to give the same answer whichever branch select takes.
			for range 100 {
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan execResult, 1)
				if tt.buffered != nil {
					done <- *tt.buffered
				}
				if tt.expired {
					cancel()
				}
				evs, err := collectExecResultWithin(t, ctx, done, deadline)
				cancel()
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error %v, want %v", err, tt.wantErr)
				}
				if tt.wantEvs != (len(evs) == 1) {
					t.Fatalf("events %v, want events: %v", evs, tt.wantEvs)
				}
			}
		})
	}
}

type blockingExecHandler struct {
	slog.Handler
	message string
	entered chan struct{}
	release chan struct{}
	exited  chan struct{}
}

func (h blockingExecHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelInfo
}

func (h blockingExecHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }

func (h blockingExecHandler) Handle(_ context.Context, record slog.Record) error {
	if record.Message == h.message {
		close(h.entered)
		<-h.release
	}
	if record.Message == "exec exited" {
		close(h.exited)
	}
	return nil
}

func blockExecDiagnostic(t *testing.T, message string) (*harness, blockingExecHandler, func()) {
	t.Helper()
	handler := blockingExecHandler{
		Handler: slog.DiscardHandler,
		message: message,
		entered: make(chan struct{}),
		release: make(chan struct{}),
		exited:  make(chan struct{}),
	}
	h := newHarness(t, func(cfg *Config) { cfg.Logger = slog.New(handler) })
	release := sync.OnceFunc(func() { close(handler.release) })
	t.Cleanup(release)
	return h, handler, release
}

func waitForExecDiagnostic(t *testing.T, message string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(execFixtureBound):
		t.Fatalf("diagnostic %q was not emitted", message)
	}
}

func TestExecTimeoutWithBlockedDiagnostics(t *testing.T) {
	t.Parallel()
	for _, message := range []string{"exec started", "exec timeout reached; terminating"} {
		t.Run(message, func(t *testing.T) {
			h, handler, release := blockExecDiagnostic(t, message)
			req := helperExecReq(t, "sleep", "", 200*time.Millisecond)
			collect := h.startExecWithin(req)
			waitForExecDiagnostic(t, message, handler.entered)
			evs := collect()
			if ex := evs[len(evs)-1].GetExited(); !ex.GetTimedOut() {
				t.Fatalf("expected the child to time out before unblocking %q, got %v", message, ex)
			}
			release()
			waitForExecDiagnostic(t, "exec exited", handler.exited)
		})
	}
}

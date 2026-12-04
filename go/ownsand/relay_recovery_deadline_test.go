// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

const firstRelayFailure = "first relay stream unavailable"

func TestRecoveryRejectsFrameAtExactCutoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rec := newRecovery(time.Second)
		prior := errors.New(firstRelayFailure)
		rec.fail(prior)
		time.Sleep(time.Second)
		if err := rec.checkStreamFrame(t.Context(), true); !errors.Is(err, errRecoveryDeadline) || !errors.Is(err, prior) {
			t.Fatalf("at the cutoff, acceptance returned %v", err)
		}
		if rec.paused {
			t.Fatal("late acceptance paused recovery")
		}
	})
}

func TestRecoveryTimelyAcceptancePreventsTimerCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const window = time.Second
		rec := newRecovery(window)
		rec.fail(errors.New(firstRelayFailure))
		c := &Client{timing: defaultTiming()}
		actx, _, stop := c.stallContext(t.Context(), rec, time.Now().Add(window))
		defer stop()

		time.Sleep(window - time.Nanosecond)
		if err := rec.checkStreamFrame(t.Context(), true); err != nil {
			t.Fatalf("timely acceptance returned %v", err)
		}
		// Let the callback run before the receive loop disarms the timer.
		time.Sleep(2 * time.Nanosecond)
		synctest.Wait()
		if cause := context.Cause(actx); cause != nil {
			t.Fatalf("timer canceled a timely accepted stream: %v", cause)
		}
		if left := rec.remaining(); left != time.Nanosecond {
			t.Fatalf("saved recovery budget = %v, want 1ns", left)
		}
	})
}

type deadlineTestFrame int

const (
	deadlineTestAccepted deadlineTestFrame = iota
	deadlineTestProgress
	deadlineTestTerminal
)

func TestRelayContinuationRejectsLateFrames(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"Exec", "ReadFile"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name       string
				frame      deadlineTestFrame
				waitCancel bool
				cancel     bool
			}{
				{name: "accepted", frame: deadlineTestAccepted},
				{name: "progress", frame: deadlineTestProgress},
				{name: "terminal", frame: deadlineTestTerminal},
				{name: "accepted_after_timer_cancellation", frame: deadlineTestAccepted, waitCancel: true},
				{name: "accepted_with_caller_cancellation", frame: deadlineTestAccepted, cancel: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					testLateRelayFrame(t, method, tc.frame, tc.waitCancel, tc.cancel)
				})
			}
		})
	}
}

func testLateRelayFrame(t *testing.T, method string, frame deadlineTestFrame, waitCancel, cancelCaller bool) {
	t.Helper()
	cp := newFakeCP(t)
	relay := &deadlineTestRelay{frame: frame}
	path, handler := ownsandv1connect.NewRelayServiceHandler(relay)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	server := newFakeServer(mux)
	t.Cleanup(server.Close)
	cp.authScript = func(int, *ownsandv1.AuthorizeRelayRequest) authAction {
		return authAction{relayOrigin: server.URL}
	}
	window := time.Minute
	if waitCancel {
		window = time.Second
	}
	rec := newRecovery(window)
	c := recoveryDeadlineClient(t, cp, window)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Buffer the real Connect response, then hold its first frame at the
	// response body boundary. Advancing recovery here leaves its timer pending.
	transport := c.httpClient.Transport
	var body *relayReadCancelBody
	var reads int
	c.httpClient.Transport = relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		buffer := false
		switch req.URL.Path {
		case ownsandv1connect.RelayServiceReadFileProcedure:
			reads++
			buffer = reads == 2
		case ownsandv1connect.RelayServiceAttachExecProcedure:
			buffer = true
		}
		if !buffer {
			return transport.RoundTrip(req)
		}
		// Stage the response independently of the SDK's recovery timer: the
		// timer may expire during a slow staging step, and the fixture must
		// still reach the response body gate below. Bound the staging by a
		// fixed timeout instead of the request context.
		stageCtx, stageCancel := context.WithTimeout(context.WithoutCancel(req.Context()), 10*time.Second)
		defer stageCancel()
		res, err := transport.RoundTrip(req.WithContext(stageCtx))
		if err != nil {
			return res, err
		}
		wire, err := io.ReadAll(res.Body)
		closeErr := res.Body.Close()
		if err != nil || closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		if len(wire) < 5 || int(binary.BigEndian.Uint32(wire[1:5])) > len(wire)-5 {
			return nil, errors.New("invalid first Connect envelope")
		}
		body = &relayReadCancelBody{
			Reader:            bytes.NewReader(wire),
			remainingAtCancel: len(wire) - 5 - int(binary.BigEndian.Uint32(wire[1:5])),
			cancel: func() {
				if waitCancel {
					<-req.Context().Done()
					if cause := context.Cause(req.Context()); cause != errRecoveryDeadline {
						t.Errorf("stream cancellation cause = %v, want recovery deadline", cause)
					}
					return
				}
				if cause := context.Cause(req.Context()); cause != nil {
					t.Errorf("stream expired before the response body gate: %v", cause)
				}
				rec.mu.Lock()
				rec.used = rec.window
				rec.mu.Unlock()
				if cancelCaller {
					cancel()
				}
			},
		}
		res.Body = body
		return res, nil
	})

	s := cp.handle(t, c)
	id, salt := mustID(t), make([]byte, 32)
	var err error
	if method == "Exec" {
		req := &ownsandv1.ExecRequest{OrganizationId: s.org, SandboxId: s.id, ExecId: id, Command: []string{"run"}, BindingSalt: salt}
		op := &execOp{
			s: s, req: req, execID: id, needExec: true, rec: rec,
			grant: newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, id, relaybinding.ExecDigest(req)),
			onEvent: func(event ExecEvent) error {
				t.Errorf("late Exec callback: %+v", event)
				return nil
			},
		}
		var result *ExecResult
		result, err = op.run(ctx)
		if result != nil || op.outOff != 0 || op.errOff != 0 {
			t.Errorf("Exec result = %+v, offsets = %d, %d", result, op.outOff, op.errOff)
		}
	} else {
		req := &ownsandv1.ReadFileRequest{OrganizationId: s.org, SandboxId: s.id, ReadId: id, Path: "/file", BindingSalt: salt}
		var out prefixWriter
		op := &readOp{
			s: s, base: req, w: &out, rec: rec,
			grant: newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, id, relaybinding.ReadFileDigest(req)),
		}
		var offset int64
		offset, err = op.run(ctx)
		if offset != 0 || out.calls != 0 {
			t.Errorf("ReadFile offset = %d, writer calls = %d", offset, out.calls)
		}
	}
	if cancelCaller {
		if err != context.Canceled {
			t.Errorf("error = %v, want caller cancellation", err)
		}
	} else {
		var dp *DataPathError
		var prior *connect.Error
		if !errors.As(err, &dp) || !errors.Is(err, errRecoveryDeadline) ||
			!errors.As(err, &prior) || prior.Code() != connect.CodeUnavailable || prior.Message() != firstRelayFailure {
			t.Errorf("want recovery deadline wrapping the first relay failure in DataPathError, got %v", err)
		}
	}
	if rec.paused || relay.calls.Load() != 2 || body == nil || !body.canceled || !body.closed {
		t.Errorf("late frame must leave recovery unpaused, close its body and start no retry; paused=%t, calls=%d, body=%+v",
			rec.paused, relay.calls.Load(), body)
	}
}

type deadlineTestRelay struct {
	ownsandv1connect.UnimplementedRelayServiceHandler
	frame deadlineTestFrame
	calls atomic.Int32
}

func (r *deadlineTestRelay) Exec(context.Context, *connect.Request[ownsandv1.ExecRequest], *connect.ServerStream[ownsandv1.ExecResponse]) error {
	r.calls.Add(1)
	return connect.NewError(connect.CodeUnavailable, errors.New(firstRelayFailure))
}

func (r *deadlineTestRelay) AttachExec(_ context.Context, _ *connect.Request[ownsandv1.AttachExecRequest], stream *connect.ServerStream[ownsandv1.AttachExecResponse]) error {
	if r.calls.Add(1) != 2 {
		return connect.NewError(connect.CodeInternal, errors.New("unexpected extra AttachExec attempt"))
	}
	if r.frame == deadlineTestAccepted {
		if err := stream.Send(&ownsandv1.AttachExecResponse{Event: &ownsandv1.ExecEvent{
			Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}},
		}}); err != nil {
			return err
		}
	}
	if r.frame != deadlineTestTerminal {
		if err := stream.Send(&ownsandv1.AttachExecResponse{Event: &ownsandv1.ExecEvent{
			Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("output")}},
		}}); err != nil {
			return err
		}
	}
	return stream.Send(&ownsandv1.AttachExecResponse{Event: &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{}}},
	}})
}

func (r *deadlineTestRelay) ReadFile(_ context.Context, _ *connect.Request[ownsandv1.ReadFileRequest], stream *connect.ServerStream[ownsandv1.ReadFileResponse]) error {
	switch r.calls.Add(1) {
	case 1:
		return connect.NewError(connect.CodeUnavailable, errors.New(firstRelayFailure))
	case 2:
	default:
		return connect.NewError(connect.CodeInternal, errors.New("unexpected extra ReadFile attempt"))
	}
	if r.frame == deadlineTestAccepted {
		if err := stream.Send(&ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{
			Event: &ownsandv1.FileReadEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}},
		}}); err != nil {
			return err
		}
	}
	var size int64
	if r.frame != deadlineTestTerminal {
		data := []byte("file content")
		size = int64(len(data))
		if err := stream.Send(&ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{
			Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Data: data}},
		}}); err != nil {
			return err
		}
	}
	return stream.Send(&ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{
		Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{SizeBytes: size}},
	}})
}

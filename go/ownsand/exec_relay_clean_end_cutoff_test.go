// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// cleanEndExecOp builds an execOp on a scripted relay. The first relay stream
// fails with the unavailable status of firstRelayFailure. stream returns the
// body of relay stream n (n >= 2) and may change the state of rec or cancel
// the caller as the SDK reads that stream. When attachOnly is true, the op
// is an AttachExec operation; otherwise it is an Exec operation, whose first
// stream is an Exec request and whose continuations are AttachExec requests.
func cleanEndExecOp(t *testing.T, rec *recovery, relay *cleanEndRelay, attachOnly bool, onEvent func(ExecEvent) error, stream func(n int, req *http.Request) io.ReadCloser) *execOp {
	t.Helper()
	grant := lateStallGrant(t)
	failure := connectErrorEnvelope(t, connect.CodeUnavailable, firstRelayFailure)
	rt := relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: req}
		if req.URL.Path == ownsandv1connect.DataPathServiceAuthorizeRelayProcedure {
			_ = req.Body.Close()
			relay.authorized()
			resp.Header.Set("Content-Type", "application/proto")
			resp.Body = io.NopCloser(bytes.NewReader(grant))
			return resp, nil
		}
		_ = req.Body.Close()
		relay.mu.Lock()
		relay.streams++
		n := relay.streams
		relay.mu.Unlock()
		resp.Header.Set("Content-Type", "application/connect+proto")
		if n == 1 {
			resp.Body = io.NopCloser(bytes.NewReader(failure))
			return resp, nil
		}
		resp.Body = stream(n, req)
		return resp, nil
	})
	sandbox := lateStallClient(t, rt)
	// Keep the idle timer out of the scenarios: only the recovery window ends
	// an attempt.
	sandbox.c.timing.streamStall = time.Minute
	const execID = "0192f4b6-7c3a-7def-8abc-0123456789ad"
	if attachOnly {
		return &execOp{
			s: sandbox, execID: execID, onEvent: onEvent, rec: rec,
			grant: newRelayGrant(sandbox, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC, execID, nil),
		}
	}
	req := &ownsandv1.ExecRequest{OrganizationId: sandbox.org, SandboxId: sandbox.id, ExecId: execID, Command: []string{"cmd"}, BindingSalt: make([]byte, 32)}
	return &execOp{
		s: sandbox, req: req, execID: execID, needExec: true, onEvent: onEvent, rec: rec,
		grant: newRelayGrant(sandbox, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, execID, relaybinding.ExecDigest(req)),
	}
}

// TestExecRelayCleanEndAtCutoffKeepsFirstFailure checks that a clean end of a
// relay exec continuation that the agent never accepted keeps the failure that
// started the recovery when the end comes at the recovery cutoff. The end used
// to become errNotAccepted and replace that failure. Exec and AttachExec share
// execOp.relayAttempt.
func TestExecRelayCleanEndAtCutoffKeepsFirstFailure(t *testing.T) {
	t.Parallel()
	// A stream without frames: only the end-of-stream envelope.
	end := connectEnvelopes(t)

	for _, attachOnly := range []bool{false, true} {
		name := "exec"
		if attachOnly {
			name = "attach_exec"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out []string
			onEvent := func(ev ExecEvent) error {
				if ev.Kind == ExecEventStdout {
					out = append(out, string(ev.Data))
				}
				return nil
			}

			t.Run("local_timer_pending", func(t *testing.T) {
				// The window is long, so the local timer is still pending when
				// the clock reaches the cutoff during the stream.
				rec := newRecovery(time.Minute)
				relay := &cleanEndRelay{}
				op := cleanEndExecOp(t, rec, relay, attachOnly, onEvent, func(int, *http.Request) io.ReadCloser {
					return &cleanEndBody{data: end, onEnd: func() { expireRecovery(rec) }}
				})
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				res, err := op.run(ctx)
				requireFirstFailureAtWindow(t, err)
				if res != nil || len(out) != 0 {
					t.Errorf("result = %+v, output = %q, want none", res, out)
				}
				if streams := relay.count(); streams != 2 {
					t.Errorf("relay streams = %d, want the failed stream and one continuation", streams)
				}
			})

			t.Run("timer_cause_recorded", func(t *testing.T) {
				// The window is short at the continuation. The local timer
				// ends the attempt context with the recovery deadline cause,
				// and the body still ends cleanly, as a read that was already
				// in progress.
				rec := newRecovery(time.Minute)
				relay := &cleanEndRelay{}
				relay.restartWindowAtContinuation(rec, 50*time.Millisecond)
				op := cleanEndExecOp(t, rec, relay, attachOnly, onEvent, func(_ int, req *http.Request) io.ReadCloser {
					return &cleanEndBody{data: end, onEnd: func() {
						<-req.Context().Done()
						if cause := context.Cause(req.Context()); !errors.Is(cause, errRecoveryDeadline) {
							t.Errorf("attempt cancellation cause = %v, want the recovery deadline", cause)
						}
					}}
				})
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				res, err := op.run(ctx)
				requireFirstFailureAtWindow(t, err)
				if res != nil || len(out) != 0 {
					t.Errorf("result = %+v, output = %q, want none", res, out)
				}
				if streams := relay.count(); streams != 2 {
					t.Errorf("relay streams = %d, want the failed stream and one continuation", streams)
				}
			})

			t.Run("caller_cancellation_at_cutoff", func(t *testing.T) {
				// The caller's cancellation has precedence over the window end.
				rec := newRecovery(time.Minute)
				relay := &cleanEndRelay{}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				op := cleanEndExecOp(t, rec, relay, attachOnly, onEvent, func(int, *http.Request) io.ReadCloser {
					return &cleanEndBody{data: end, onEnd: func() {
						expireRecovery(rec)
						cancel()
					}}
				})
				_, err := op.run(ctx)
				if !errors.Is(err, context.Canceled) || errors.Is(err, errRecoveryDeadline) || errors.Is(err, errNotAccepted) {
					t.Errorf("error = %v, want the caller's cancellation", err)
				}
				if streams := relay.count(); streams != 2 {
					t.Errorf("relay streams = %d, want the failed stream and one continuation", streams)
				}
			})

			t.Run("live_time_control", func(t *testing.T) {
				// With time left in the window, the clean end of an unaccepted
				// continuation stays a retry: the next continuation completes
				// the operation.
				rec := newRecovery(time.Minute)
				relay := &cleanEndRelay{}
				acc := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}}
				stdout := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("abcd")}}}
				wrap := func(ev *ownsandv1.ExecEvent) proto.Message { return &ownsandv1.AttachExecResponse{Event: ev} }
				op := cleanEndExecOp(t, rec, relay, attachOnly, onEvent, func(n int, _ *http.Request) io.ReadCloser {
					if n == 2 {
						return &cleanEndBody{data: end}
					}
					return &cleanEndBody{data: connectEnvelopes(t, wrap(acc), wrap(stdout), wrap(exitedEvent(0)))}
				})
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				res, err := op.run(ctx)
				if err != nil || res == nil || res.ExitCode == nil || *res.ExitCode != 0 {
					t.Fatalf("result = %+v, error = %v, want exit code 0 from the third stream", res, err)
				}
				if want := []string{"abcd"}; !slices.Equal(out, want) {
					t.Errorf("output = %q, want %q", out, want)
				}
				if streams := relay.count(); streams != 3 {
					t.Errorf("relay streams = %d, want 3", streams)
				}
			})
		})
	}
}

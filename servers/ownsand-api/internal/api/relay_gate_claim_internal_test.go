// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
)

// gateClaimHarness runs begin against the request gate of a real relay stream
// whose agent side records the frames, so that the test can tell what the agent
// received. The gate's release hook is the one that the request gate installs.
type gateClaimHarness struct {
	*rotationHarness
	gate        *relayGate
	closeFrames *atomic.Int32
	reqFrames   *atomic.Int32
	cleared     *atomic.Int32
	info        *rpcInfo
	logs        *logInterceptor
	start       time.Time
}

func newGateClaimHarness(t *testing.T, deadline time.Time) *gateClaimHarness {
	t.Helper()
	var closes, requests atomic.Int32
	h := newRotationHarness(t, pastRotation, func(f *ownsandv1.DataFrame) {
		switch {
		case f.GetRelayStreamClose() != nil:
			closes.Add(1)
		case f.GetExecRequest() != nil, f.GetExecAttachRequest() != nil, f.GetFileReadRequest() != nil, f.GetFileWriteChunk() != nil:
			requests.Add(1)
		}
	})
	h.call.grant = &grants.Grant{ID: "grant-1", Request: grants.Request{
		OrgID: "org", SandboxID: "sandbox", OperationID: "op",
		Kind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
	}}
	var cleared atomic.Int32
	g := &relayGate{call: h.call, deadline: deadline, clearRead: func() { cleared.Add(1) }}
	return &gateClaimHarness{
		rotationHarness: h, gate: g, closeFrames: &closes, reqFrames: &requests, cleared: &cleared,
		info: &rpcInfo{}, logs: &logInterceptor{logger: h.plane.S.Logger, now: time.Now}, start: time.Now(),
	}
}

// arm installs the release hook that the request gate installs on the RPC
// context and returns a channel that closes when the hook ran.
func (h *gateClaimHarness) arm(ctx context.Context) <-chan struct{} {
	released := make(chan struct{})
	context.AfterFunc(ctx, func() {
		defer close(released)
		h.plane.releaseGate(ctx, h.gate, h.call.procedure, h.info, h.logs, h.start)
	})
	return released
}

func (h *gateClaimHarness) begin(ctx context.Context) (*relayCall, time.Time, error) {
	ctx = context.WithValue(ctx, relayGateKey{}, h.gate)
	return h.plane.begin(ctx, h.call.procedure, http.Header{}, nil, "org", "sandbox",
		ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, "op")
}

// logCodes returns the code of each log record by message, for the records
// that carry one (relay_rpc and rpc).
func (h *gateClaimHarness) logCodes() map[string][]string {
	h.t.Helper()
	codes := map[string][]string{}
	for _, line := range strings.Split(h.rotationHarness.logs.String(), "\n") {
		var rec struct {
			Msg  string `json:"msg"`
			Code string `json:"code"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Code != "" {
			codes[rec.Msg] = append(codes[rec.Msg], rec.Code)
		}
	}
	return codes
}

func requireCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("begin returned no error, want %s", want)
	}
	if got := connect.CodeOf(err); got != want {
		t.Fatalf("begin returned %s (%v), want %s", got, err, want)
	}
}

// requireOneCloseNoRequest waits for the stream close frame and checks that
// the agent got exactly one and no request frame.
func (h *gateClaimHarness) requireOneCloseNoRequest() {
	h.t.Helper()
	h.waitClose()
	if got := h.closeFrames.Load(); got != 1 {
		h.t.Fatalf("the agent received %d stream close frames, want 1", got)
	}
	if got := h.reqFrames.Load(); got != 0 {
		h.t.Fatalf("the agent received %d request frames, want 0", got)
	}
}

// TestBeginLostGateReturnsCallerContextError checks that a handler that finds
// the gate claimed by the release of the RPC context returns the status that
// the release logs: canceled for a cancellation and deadline_exceeded for an
// expired context deadline or an expired call deadline. The agent gets exactly
// one stream close frame and no request frame, and the RPC log records and the
// handler status agree.
func TestBeginLostGateReturnsCallerContextError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		newCtx       func() (context.Context, context.CancelFunc)
		callDeadline time.Duration // relative to now
		want         connect.Code
	}{
		{"cancel", func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }, time.Hour, connect.CodeCanceled},
		{"context deadline", func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}, time.Hour, connect.CodeDeadlineExceeded},
		{"call deadline passed", func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }, -time.Second, connect.CodeDeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newGateClaimHarness(t, time.Now().Add(tc.callDeadline))
			ctx, cancel := tc.newCtx()
			defer cancel()
			released := h.arm(ctx)
			// The caller ends between the body decode and the handler claim.
			cancel()
			<-released

			c, _, err := h.begin(ctx)
			requireCode(t, err, tc.want)
			if c != nil {
				t.Fatal("begin returned a call for a lost gate")
			}
			h.requireOneCloseNoRequest()
			if got := h.cleared.Load(); got != 0 {
				t.Fatalf("a lost gate cleared the read deadline %d times, want 0", got)
			}
			codes := h.logCodes()
			for _, msg := range []string{"relay_rpc", "rpc"} {
				if got := codes[msg]; len(got) != 1 || got[0] != tc.want.String() {
					t.Fatalf("%s log codes = %v, want one %q", msg, got, tc.want)
				}
			}
		})
	}
}

// TestBeginLostGateDeadlinePassesDuringStreamClose checks that the response
// and the RPC log records carry the same code when the call deadline passes
// after the release claimed the gate, while it closes the stream. The handler
// loses the claim inside that window, before the deadline passes, and the
// release logs afterwards. Both must carry the status that the release decided
// at the claim: canceled for a cancellation, deadline_exceeded for a deadline
// that had already passed.
func TestBeginLostGateDeadlinePassesDuringStreamClose(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// deadlineAtClaim is the call deadline relative to now when the release
		// claims the gate.
		deadlineAtClaim time.Duration
		want            connect.Code
	}{
		{"canceled before the deadline", time.Hour, connect.CodeCanceled},
		{"deadline passed before the claim", -time.Second, connect.CodeDeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newGateClaimHarness(t, time.Now().Add(tc.deadlineAtClaim))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var beginErr error
			h.plane.duringRelayGateRelease.Store(&[]func(*relayGate){func(g *relayGate) {
				// The handler races the release inside the window: it loses the
				// claim, then the call deadline passes during the stream close.
				_, _, beginErr = h.begin(ctx)
				g.deadline = time.Now().Add(-time.Second)
			}}[0])
			released := h.arm(ctx)
			cancel()
			<-released

			requireCode(t, beginErr, tc.want)
			h.requireOneCloseNoRequest()
			codes := h.logCodes()
			for _, msg := range []string{"relay_rpc", "rpc"} {
				if got := codes[msg]; len(got) != 1 || got[0] != tc.want.String() {
					t.Fatalf("%s log codes = %v, want one %q (the response code)", msg, got, tc.want)
				}
			}
		})
	}
}

// TestBeginSecondClaimWithLiveContextReturnsInternal checks that a claim that
// fails while the RPC context is live, which only a second claim by the handler
// can cause, still returns internal and leaves the call to its owner.
func TestBeginSecondClaimWithLiveContextReturnsInternal(t *testing.T) {
	t.Parallel()
	h := newGateClaimHarness(t, time.Now().Add(time.Hour))
	h.gate.claimed.Store(true)
	c, _, err := h.begin(context.Background())
	requireCode(t, err, connect.CodeInternal)
	if c != nil {
		t.Fatal("begin returned a call for a taken gate")
	}
	if got := h.closeFrames.Load(); got != 0 {
		t.Fatalf("a second claim closed the stream of the owner: %d close frames", got)
	}
}

// TestBeginClaimsLiveGate checks the normal path: the handler claims the gate,
// the read deadline is lifted, the grant matches and the call stays open for
// the handler.
func TestBeginClaimsLiveGate(t *testing.T) {
	t.Parallel()
	deadline := time.Now().Add(time.Hour)
	h := newGateClaimHarness(t, deadline)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	released := h.arm(ctx)
	c, got, err := h.begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c != h.call || !got.Equal(deadline) {
		t.Fatalf("begin returned call %p deadline %v, want %p %v", c, got, h.call, deadline)
	}
	if n := h.cleared.Load(); n != 1 {
		t.Fatalf("begin cleared the read deadline %d times, want 1", n)
	}
	// The end of the handler's context finds the gate claimed and does nothing.
	cancel()
	<-released
	if n := h.closeFrames.Load(); n != 0 {
		t.Fatalf("the release of a claimed gate sent %d close frames, want 0", n)
	}
	if codes := h.logCodes(); len(codes) != 0 {
		t.Fatalf("the release of a claimed gate logged %v", codes)
	}
}

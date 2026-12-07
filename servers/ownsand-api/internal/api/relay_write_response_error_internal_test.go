// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// timerLagContext is a call context whose deadline passed while its timer has
// not ended the context yet: Deadline reports a fixed instant and Err stays
// nil until the test ends the context. It reproduces the window in which
// context.WithDeadline has not run its timer function when the handler looks
// at a result that was dequeued at or after the deadline.
type timerLagContext struct {
	context.Context
	deadline time.Time
	err      error
}

func (c *timerLagContext) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *timerLagContext) Err() error                  { return c.err }

func newWriteResponseErrorCall(t *testing.T) *relayCall {
	t.Helper()
	limits := relay.Limits{StreamBuffer: datapath.MinWindowSize, MaxStreamsPerConn: 4, MaxStreamsPerGrant: 4, Keepalive: time.Minute, IdleTimeout: time.Hour}
	conn := relay.NewConn(context.Background(), "device", 1, limits)
	t.Cleanup(func() { conn.Close(errors.New("test finished")) })
	stream, err := conn.Open(context.Background(), "grant-1", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	return &relayCall{procedure: "write", grant: &grants.Grant{ID: "grant-1"}, stream: stream, start: time.Now()}
}

// TestWriteResponseErrorEnforcesAbsoluteDeadline checks that a result handled
// at or after the absolute call deadline is rejected even when the call
// context timer has not ended the context, and that an earlier deadline and
// the caller's own end keep their results.
func TestWriteResponseErrorEnforcesAbsoluteDeadline(t *testing.T) {
	t.Parallel()
	call := newWriteResponseErrorCall(t)
	for _, tt := range []struct {
		name     string
		deadline time.Duration
		callErr  error
		caller   error
		want     connect.Code // the call deadline status when caller is nil
		wantOK   bool
	}{
		{name: "before the deadline", deadline: time.Hour, wantOK: true},
		{name: "past the deadline with a live context", deadline: -time.Second, want: connect.CodeDeadlineExceeded},
		{name: "at the deadline with a live context", deadline: 0, want: connect.CodeDeadlineExceeded},
		{name: "expired context before the deadline", deadline: time.Hour, callErr: context.DeadlineExceeded, want: connect.CodeDeadlineExceeded},
		{name: "caller canceled past the deadline", deadline: -time.Second, caller: context.Canceled},
		{name: "caller deadline past the call deadline", deadline: -time.Second, caller: context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			caller := &timerLagContext{Context: context.Background(), deadline: time.Now().Add(time.Hour), err: tt.caller}
			// A deadline of zero is the instant of the check: time.Now moves
			// on before writeResponseError reads it, so it is never before it.
			cctx := &timerLagContext{Context: context.Background(), deadline: time.Now().Add(tt.deadline), err: tt.callErr}
			err := call.writeResponseError(caller, cctx)
			if tt.wantOK {
				if err != nil {
					t.Fatalf("writeResponseError = %v, want nil", err)
				}
				return
			}
			if tt.caller != nil {
				// The caller's own error keeps precedence and is returned as is.
				if !errors.Is(err, tt.caller) {
					t.Fatalf("writeResponseError = %v, want the caller's %v", err, tt.caller)
				}
				return
			}
			if connect.CodeOf(err) != tt.want {
				t.Fatalf("writeResponseError = %v (code %v), want %v", err, connect.CodeOf(err), tt.want)
			}
		})
	}
}

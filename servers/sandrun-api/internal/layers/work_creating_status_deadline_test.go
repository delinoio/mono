// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestCreatingStatusReadDeadline stalls the first sandbox status read of a
// CREATING runner. The read ends at the smaller of the per-call limit and the
// remaining startup time. A stall that ends at the per-call limit leaves the
// runner eligible for another read, and only the startup deadline fails it.
func TestCreatingStatusReadDeadline(t *testing.T) {
	t.Parallel()
	timing := testenv.FastWorkTiming()
	for _, tc := range []struct {
		name string
		// elapsedAtCreate is the startup time that has passed when the
		// sandbox is stored.
		elapsedAtCreate time.Duration
		// wantDeadline is the upper bound of the first read's deadline.
		wantDeadline time.Duration
		wantTimeout  bool
	}{
		{name: "fresh runner", wantDeadline: timing.CreateTimeout},
		{name: "near startup expiry", elapsedAtCreate: timing.StartTimeout - 400*time.Millisecond, wantDeadline: 400 * time.Millisecond, wantTimeout: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := ownsandfake.New()
			var reads atomic.Int32
			firstDeadline := make(chan time.Duration, 1)
			provider := hookedStatusFactory{Fake: fake, status: func(ctx context.Context, get func() (*ownsandv1.Sandbox, error)) (*ownsandv1.Sandbox, error) {
				if reads.Add(1) > 1 {
					return get()
				}
				at, ok := ctx.Deadline()
				if !ok {
					firstDeadline <- -1
				} else {
					firstDeadline <- time.Until(at)
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}}
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, WorkTiming: &timing})
			var creates atomic.Int32
			fake.SetCreateHook(func(context.Context) error {
				// Prevent replacement sandboxes while checking the first attempt.
				if creates.Add(1) > 1 {
					return connect.NewWireError(connect.CodeUnavailable, errors.New("fixture allows one sandbox"))
				}
				w.env.Clock.Advance(tc.elapsedAtCreate)
				return nil
			})
			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			session := w.createSession(t, w.env.User(w.org.Member), profileID)
			requestID := session.GetDevSessionId()

			select {
			case got := <-firstDeadline:
				if got <= 0 || got > tc.wantDeadline {
					t.Fatalf("first status read deadline = %v, want within (0, %v]", got, tc.wantDeadline)
				}
				// A fresh runner is bounded by the per-call limit, not by the
				// 30-minute startup time: its deadline is close to the limit.
				if tc.wantDeadline == timing.CreateTimeout && got < timing.CreateTimeout/2 {
					t.Fatalf("first status read deadline = %v, want about %v", got, timing.CreateTimeout)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("no status read for the CREATING runner")
			}
			if tc.wantTimeout {
				eventually(t, "runner failed with the start timeout", func() bool {
					return strings.Contains(w.env.Logs.String(), `"cause":"sandbox_start_timeout"`)
				})
				w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_QUEUED)
				return
			}
			// The stalled read ended at its per-call limit. Startup retries and
			// succeeds well before the overall deadline.
			w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
			if got := reads.Load(); got < 2 {
				t.Fatalf("status reads = %d, want a retry after the stalled read", got)
			}
			if strings.Contains(w.env.Logs.String(), `"cause":"sandbox_start_timeout"`) {
				t.Fatal("the runner failed its start although the startup deadline had not passed")
			}
		})
	}
}

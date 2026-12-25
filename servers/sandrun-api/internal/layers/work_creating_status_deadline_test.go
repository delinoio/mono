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
	"google.golang.org/protobuf/proto"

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
//
// The fixture checks that the read has a deadline that is not later than the
// bound, and not how much time remains when the hook runs: a scheduler pause
// between the driver assigning the deadline and the hook running shortens the
// remaining time, and that must not fail the test. The work package tests
// (TestStartupSandboxStatusReadBounds) check the exact per-call limit and the
// remaining startup time under a synthetic clock.
func TestCreatingStatusReadDeadline(t *testing.T) {
	t.Parallel()
	timing := testenv.FastWorkTiming()
	for _, tc := range []struct {
		name string
		// elapsedAtCreate is the startup time that has passed when the
		// sandbox is stored.
		elapsedAtCreate time.Duration
		// wantDeadline is the upper bound of the time that remains until the
		// deadline of the first read, measured when the hook runs.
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
			// firstDeadline carries the time that remained until the deadline of the
			// first read when the hook ran, and whether the read had a deadline.
			type observedDeadline struct {
				remaining time.Duration
				ok        bool
			}
			firstDeadline := make(chan observedDeadline, 1)
			provider := hookedStatusFactory{Fake: fake, status: func(ctx context.Context, get func() (*ownsandv1.Sandbox, error)) (*ownsandv1.Sandbox, error) {
				if reads.Add(1) > 1 {
					return get()
				}
				at, ok := ctx.Deadline()
				firstDeadline <- observedDeadline{remaining: time.Until(at), ok: ok}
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
				if !got.ok {
					t.Fatal("first status read has no deadline")
				}
				// Only an upper bound is stable. The remaining time may already be
				// zero or negative when a pause delays the hook, and the lifecycle
				// assertions below still decide the outcome.
				if got.remaining > tc.wantDeadline {
					t.Fatalf("first status read deadline = %v away, want at most %v", got.remaining, tc.wantDeadline)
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

// TestPreparingStatusAfterCreationDeadline checks that the creation deadline
// does not fail a PREPARING runner. The runner reaches RUNNING and enters
// PREPARING, the clock passes the 30-minute creation deadline, and one status
// read succeeds with UNREACHABLE (a temporary device outage). The runner and
// its request stay in place and OwnSand sees no delete. The next read shows
// RUNNING and preparation proceeds.
func TestPreparingStatusAfterCreationDeadline(t *testing.T) {
	t.Parallel()
	timing := testenv.FastWorkTiming()
	fake := ownsandfake.New()
	var reads atomic.Int32
	var outage atomic.Bool
	var w *workWorld
	provider := hookedStatusFactory{Fake: fake, status: func(_ context.Context, get func() (*ownsandv1.Sandbox, error)) (*ownsandv1.Sandbox, error) {
		sb, err := get()
		// The first read ends CREATING. The second read belongs to the PREPARING
		// step, which runs the guest preparation after it.
		if err != nil || reads.Add(1) != 2 {
			return sb, err
		}
		w.env.Clock.Advance(timing.StartTimeout + time.Minute)
		outage.Store(true)
		unreachable := proto.Clone(sb).(*ownsandv1.Sandbox)
		unreachable.State = ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE
		return unreachable, nil
	}}
	w = newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, WorkTiming: &timing})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	session := w.createSession(t, w.env.User(w.org.Member), profileID)
	requestID := session.GetDevSessionId()

	eventually(t, "the UNREACHABLE read after the creation deadline", outage.Load)
	// The runner continues after the outage, so the request reaches RUNNING.
	w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if got := reads.Load(); got < 3 {
		t.Fatalf("status reads = %d, want a read after the outage", got)
	}
	if strings.Contains(w.env.Logs.String(), `"cause":"sandbox_start_timeout"`) {
		t.Fatal("the PREPARING runner failed its start after the creation deadline")
	}
	if got := fake.Calls("DeleteSandbox"); got != 0 {
		t.Fatalf("DeleteSandbox calls = %d, want none", got)
	}
	if got := fake.Active(w.osOrg); got != 1 {
		t.Fatalf("active sandboxes = %d, want 1", got)
	}
}

// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// profileListGate holds the dispatcher pass that has read the profile list of
// the organization, after the read completed and before the pass reads the
// queue. It is a pgx query tracer (see testenv.WithQueryTracer). The held pass
// keeps the profile snapshot that it read, like a pass that a loaded host
// delays between its two reads.
type profileListGate struct {
	armed            atomic.Bool
	reached, release chan struct{}
}

type profileListKey struct{}

func newProfileListGate() *profileListGate {
	return &profileListGate{reached: make(chan struct{}), release: make(chan struct{})}
}

func (g *profileListGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if g.armed.Load() && strings.Contains(q.SQL, "FROM runner_profiles WHERE organization_id = $1 ORDER BY runner_profile_id") {
		return context.WithValue(ctx, profileListKey{}, true)
	}
	return ctx
}

func (g *profileListGate) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	if ctx.Value(profileListKey{}) == nil || q.Err != nil || !g.armed.CompareAndSwap(true, false) {
		return
	}
	close(g.reached)
	select {
	case <-g.release:
	case <-ctx.Done():
	}
}

// TestWindowsProfileRewriteIsNotLostToAStaleDispatcherSnapshot covers the
// createProfile fixture, which stores a Windows profile as a Linux profile and
// rewrites the row afterwards. A dispatcher pass can read the profile list between the two
// steps and read the queue after a session was created for the rewritten
// profile. The runner of that session must still be a Windows runner: the
// rewrite must change the profile revision that createRunner checks against
// its snapshot, like every profile update does.
func TestWindowsProfileRewriteIsNotLostToAStaleDispatcherSnapshot(t *testing.T) {
	t.Parallel()
	fake := ownsandfake.New()
	gate := newProfileListGate()
	releaseGate := sync.OnceFunc(func() { close(gate.release) })
	t.Cleanup(releaseGate)
	// The held pass keeps one pooled connection until the test ends.
	w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake, DevSessionTiming: devsession.Timing{}, WindowsGuests: true},
		testenv.WithPoolCapacityAtLeast(t, 3), testenv.WithQueryTracer(t, gate))
	member := w.env.User(w.org.Member)

	windowsProfile := devProfileProto("windows-dev", 0, 0)
	windowsProfile.GuestOs = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	w.useFakeWindowsTemplate(windowsProfile)
	windowsProfile.WorkspacePath = `C:\work`
	profileID := w.createProfileBeforeRewrite(t, windowsProfile, func() {
		// The dispatcher runs one pass at a time, so the held pass also keeps
		// the pass that the session creation kicks from reading anything: the
		// stale pass is the first to see the session.
		gate.armed.Store(true)
		w.l.Engine.Kick(w.org.ID)
		select {
		case <-gate.reached:
		case <-time.After(15 * time.Second):
			t.Fatal("no dispatcher pass read the profile list")
		}
	})
	s := w.createSession(t, member, profileID)
	// Let the held pass read the queue, which now has the session.
	releaseGate()

	var runner *sandrunv1.Runner
	eventuallyCtx(t, "a runner for the session", func(ctx context.Context) (bool, error) {
		for _, sb := range fake.Sandboxes(w.osOrg) {
			if id := sb.GetLabels()["sandrun.runner-id"]; id != "" && sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				r, err := w.runnerCtx(ctx, id)
				if err != nil {
					return false, err
				}
				runner = r
				return r.GetRequestId() == s.GetDevSessionId(), nil
			}
		}
		return false, nil
	})
	if runner.GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		t.Fatalf("the runner of the Windows profile has guest OS %v, want WINDOWS: %v", runner.GetGuestOs(), runner)
	}
}

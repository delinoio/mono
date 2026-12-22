// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// snapshotCreateWorkers owns the goroutines that a snapshot fixture launches
// to run creates. The manager does not own these workers, and the fake capture
// blocks on a gate and ignores context cancellation. A fatal assertion in the
// test body would otherwise end the test while a worker is still blocked on
// the gate or still writing fixture files, and the temporary store cleanup
// would start under it.
//
// Create the fixture before the first worker starts. Its cleanup runs on every
// exit path, before the manager and store cleanup that newEnv registered, in
// this order: cancel the worker context, release the gate, join every started
// worker within fixtureWorkerJoinBound, release the claims, and clear the
// fixture hooks. The workers finish before the claims and hooks go away
// because a running worker still reads them.
type snapshotCreateWorkers struct {
	e       *env
	ctx     context.Context
	cancel  context.CancelFunc
	release func()
	workers workerGroup
	results chan claimedCreateResult

	mu     sync.Mutex
	claims []*SnapshotCreateClaim
}

// newSnapshotCreateWorkers registers the cleanup. Set e.rt.snapBlock before
// the call when the fixture gates the capture. capacity is the number of
// workers that the test starts at most, so that no worker blocks on a full
// results channel.
func newSnapshotCreateWorkers(t *testing.T, e *env, capacity int) *snapshotCreateWorkers {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := &snapshotCreateWorkers{
		e:       e,
		ctx:     ctx,
		cancel:  cancel,
		release: func() {},
		results: make(chan claimedCreateResult, capacity),
	}
	if gate := e.rt.snapBlock; gate != nil {
		// The test body and the cleanup both release the gate.
		w.release = sync.OnceFunc(func() { close(gate) })
	}
	t.Cleanup(func() { w.cleanup(t) })
	return w
}

// claim registers a create claim of the snapshot that the cleanup releases.
func (w *snapshotCreateWorkers) claim(snapID string) *SnapshotCreateClaim {
	claim := w.e.m.ClaimSnapshotCreate(snapID)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.claims = append(w.claims, claim)
	return claim
}

// start runs create on its own tracked goroutine with the worker context and
// delivers its result to w.results.
func (w *snapshotCreateWorkers) start(create func(ctx context.Context) (*ownsandv1.SnapshotStateEntry, error)) {
	w.workers.start(func() {
		entry, err := create(w.ctx)
		w.results <- claimedCreateResult{entry, err}
	})
}

// startClaimed runs CreateClaimedSnapshot of the command with the claim.
func (w *snapshotCreateWorkers) startClaimed(cmd *ownsandv1.CreateSnapshotCommand, claim *SnapshotCreateClaim) {
	w.start(func(ctx context.Context) (*ownsandv1.SnapshotStateEntry, error) {
		return w.e.m.CreateClaimedSnapshot(ctx, cmd, claim)
	})
}

// startUnclaimed runs CreateSnapshot of the command.
func (w *snapshotCreateWorkers) startUnclaimed(cmd *ownsandv1.CreateSnapshotCommand) {
	w.start(func(ctx context.Context) (*ownsandv1.SnapshotStateEntry, error) {
		return w.e.m.CreateSnapshot(ctx, cmd)
	})
}

// cleanup tears the fixture down in the documented order. It is idempotent
// for the claims and the gate, so the test body may release them earlier.
func (w *snapshotCreateWorkers) cleanup(t testing.TB) {
	t.Helper()
	w.cancel()
	w.workers.cleanup(t, w.release, fixtureWorkerJoinBound)
	w.mu.Lock()
	claims := w.claims
	w.mu.Unlock()
	for _, claim := range claims {
		claim.Release()
	}
	w.e.m.SetSnapshotLookupHookForTest(nil)
	w.e.m.SetSnapshotRemovalHookForTest(nil)
}

// fixtureHooksCleared reports whether neither the lookup hook nor the removal
// hook is installed.
func (e *env) fixtureHooksCleared() bool {
	e.m.hookMu.Lock()
	defer e.m.hookMu.Unlock()
	return e.m.afterSnapshotLookup == nil && e.m.removalHook == nil
}

// requireSnapshotWorkersJoined checks, after the subtest that owned the
// fixture returned, that the teardown joined want workers, released the
// claims of the snapshot and cleared the hooks.
func requireSnapshotWorkersJoined(t *testing.T, e *env, w *snapshotCreateWorkers, want int) {
	t.Helper()
	if got := len(w.results); got != want {
		t.Errorf("finished workers = %d, want %d joined by the cleanup", got, want)
	}
	if n := e.pendingCount(); n != 0 {
		t.Errorf("pending snapshots after cleanup = %d, want 0 released claims", n)
	}
	if !e.fixtureHooksCleared() {
		t.Error("a fixture hook is still installed after cleanup")
	}
}

// TestSnapshotCreateWorkersCleanupJoinsAfterFailedBody exits the fixture body
// early, as a fatal assertion does, at each synthetic barrier, and checks that
// the cleanup released the capture gate, joined every started worker and
// cleared the hooks before the outer env teardown. The manager and the
// temporary store belong to the outer test, so they stay alive for the check.
func TestSnapshotCreateWorkersCleanupJoinsAfterFailedBody(t *testing.T) {
	// failBody runs inside a subtest, and a plain return from it stands for
	// the t.Fatal of the real fixtures. It reports how many workers it started.
	for _, tc := range []struct {
		name     string
		workers  int
		failBody func(t *testing.T, e *env, w *snapshotCreateWorkers, cmd *ownsandv1.CreateSnapshotCommand)
	}{
		{
			name:    "before the first worker starts",
			workers: 0,
			failBody: func(t *testing.T, e *env, w *snapshotCreateWorkers, cmd *ownsandv1.CreateSnapshotCommand) {
				w.claim(cmd.GetSnapshotId())
			},
		},
		{
			// The first create is in the capture, blocked on the gate that
			// ignores cancellation, and a second create has passed its lookup
			// and waits for the sandbox lock that the first one holds.
			name:    "capture and lookup in flight",
			workers: 2,
			failBody: func(t *testing.T, e *env, w *snapshotCreateWorkers, cmd *ownsandv1.CreateSnapshotCommand) {
				first, second := w.claim(cmd.GetSnapshotId()), w.claim(cmd.GetSnapshotId())
				w.startClaimed(cmd, first)
				select {
				case <-e.rt.snapStarted:
				case <-time.After(5 * time.Second):
					t.Error("first create did not enter the runtime")
					return
				}
				reachedLock := make(chan struct{}, 2)
				e.m.SetSnapshotLookupHookForTest(func(string) { reachedLock <- struct{}{} })
				w.startClaimed(cmd, second)
				select {
				case <-reachedLock:
				case <-time.After(5 * time.Second):
					t.Error("second create did not reach the sandbox lock")
				}
			},
		},
		{
			// The gate is released and the result of the worker is pending
			// when the body fails before it reads the result.
			name:    "after the gate release with a pending result",
			workers: 1,
			failBody: func(t *testing.T, e *env, w *snapshotCreateWorkers, cmd *ownsandv1.CreateSnapshotCommand) {
				w.startUnclaimed(cmd)
				select {
				case <-e.rt.snapStarted:
				case <-time.After(5 * time.Second):
					t.Error("create did not enter the runtime")
					return
				}
				w.release()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			snapID, _ := uuidv7.NewString()
			cmd := &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}
			e.rt.snapStarted = make(chan struct{})
			e.rt.snapBlock = make(chan struct{})
			e.m.SetSnapshotRemovalHookForTest(func(string) error { return nil })

			var w *snapshotCreateWorkers
			t.Run("body", func(t *testing.T) {
				w = newSnapshotCreateWorkers(t, e, 2)
				tc.failBody(t, e, w, cmd)
			})
			requireSnapshotWorkersJoined(t, e, w, tc.workers)
			select {
			case <-e.rt.snapBlock:
			default:
				t.Error("capture gate is still closed after the cleanup")
			}
		})
	}
}

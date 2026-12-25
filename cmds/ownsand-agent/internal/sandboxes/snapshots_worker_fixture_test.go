// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"sync"
	"testing"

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

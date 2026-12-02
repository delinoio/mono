// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"log/slog"
	"sync"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// exportTracker registers the snapshot exports that run on the agent, so
// that the device removal can cancel them and wait until each of them has
// released its temporary archive before it wipes the local data. A command
// worker is not part of the channel lifetime: the channel can stop before an
// export worker closes its archive, and Windows refuses to delete a file that
// another handle holds open (the archive is opened without delete sharing).
type exportTracker struct {
	mu sync.Mutex
	// closed is set by drain, and nothing clears it, because the removal
	// notice is final (a failed removal retries from the interrupted-removal
	// path of the next agent start). No export starts after it.
	closed  bool
	active  map[uint64]context.CancelFunc
	nextID  uint64
	drained chan struct{}
}

// begin registers an export before it acquires a snapshot or creates a
// temporary archive. It returns a context that drain cancels, and the end
// function that the export calls after it released its last file. It refuses
// with FAILED_PRECONDITION once drain started.
func (t *exportTracker) begin(ctx context.Context) (context.Context, func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: "the device is being removed; snapshot exports are refused"}
	}
	if t.active == nil {
		t.active = map[uint64]context.CancelFunc{}
	}
	ctx, cancel := context.WithCancel(ctx)
	t.nextID++
	id := t.nextID
	t.active[id] = cancel
	return ctx, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if _, ok := t.active[id]; !ok {
			return
		}
		delete(t.active, id)
		cancel()
		if len(t.active) == 0 && t.drained != nil {
			close(t.drained)
			t.drained = nil
		}
	}, nil
}

// drain refuses new snapshot exports, cancels the running ones and
// waits until every one of them has ended. The wait ends with ctx.
func (t *exportTracker) drain(ctx context.Context, logger *slog.Logger) error {
	t.mu.Lock()
	t.closed = true
	if len(t.active) == 0 {
		t.mu.Unlock()
		return nil
	}
	for _, cancel := range t.active {
		cancel()
	}
	if t.drained == nil {
		t.drained = make(chan struct{})
	}
	drained := t.drained
	running := len(t.active)
	t.mu.Unlock()
	logger.Info("removal waits for snapshot exports to release their archives", "exports", running)
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

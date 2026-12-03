// SPDX-License-Identifier: FSL-1.1-ALv2

package cursor

import (
	"context"
	"sync"

	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/vendorhttp"
)

type pendingAdmission struct {
	client  *vendorhttp.Client
	request PendingRequest
}

type demandKey struct {
	id     string
	marker int64
}

func (r PendingRequest) key() demandKey {
	return demandKey{id: r.ID, marker: r.CreatedAtMs}
}

// admissionQueue bounds the work of one watcher and coalesces copies of
// each pending entry until admission finishes.
type admissionQueue struct {
	pending chan pendingAdmission
	mu      sync.Mutex
	active  map[demandKey]struct{}
	// failed holds entries whose last admission returned an error. The
	// watcher drops them from its bypass set so that a continued overflow
	// offers them again instead of skipping them forever.
	failed map[demandKey]struct{}
}

func newAdmissionQueue(size int) *admissionQueue {
	return &admissionQueue{
		pending: make(chan pendingAdmission, size),
		active:  make(map[demandKey]struct{}),
		failed:  make(map[demandKey]struct{}),
	}
}

// takeFailed returns and clears the entries whose admission failed.
func (q *admissionQueue) takeFailed() map[demandKey]struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	failed := q.failed
	q.failed = make(map[demandKey]struct{})
	return failed
}

// offer returns false when the queue is full. A later list can offer the
// demand again if it is still pending at Cursor.
func (q *admissionQueue) offer(client *vendorhttp.Client, request PendingRequest) bool {
	a := pendingAdmission{client: client, request: request}
	key := request.key()
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, exists := q.active[key]; exists {
		return true
	}
	select {
	case q.pending <- a:
		q.active[key] = struct{}{}
		return true
	default:
		return false
	}
}

// run admits queued entries one by one. admit reports whether the admission
// succeeded; a failed entry is recorded for takeFailed.
func (q *admissionQueue) run(ctx context.Context, admit func(pendingAdmission) bool) {
	for {
		select {
		case <-ctx.Done():
			return
		case a := <-q.pending:
			if ctx.Err() != nil {
				return
			}
			ok := admit(a)
			key := a.request.key()
			q.mu.Lock()
			if ok {
				delete(q.failed, key)
			} else {
				q.failed[key] = struct{}{}
			}
			delete(q.active, key)
			q.mu.Unlock()
		}
	}
}

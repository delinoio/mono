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
// each pending request ID until admission finishes. While an ID is queued, a
// newer observation of it (a larger createdAtMs) replaces the queued one, so
// the claim never stores a superseded marker as the identity of the turn.
type admissionQueue struct {
	pending chan pendingAdmission
	mu      sync.Mutex
	// active holds the newest observation of each queued request ID.
	active map[string]pendingAdmission
	// failed holds entries whose last admission returned an error. The
	// watcher drops them from its bypass set so that a continued overflow
	// offers them again instead of skipping them forever.
	failed map[demandKey]struct{}
}

func newAdmissionQueue(size int) *admissionQueue {
	return &admissionQueue{
		pending: make(chan pendingAdmission, size),
		active:  make(map[string]pendingAdmission),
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
	q.mu.Lock()
	defer q.mu.Unlock()
	if queued, exists := q.active[request.ID]; exists {
		if request.CreatedAtMs > queued.request.CreatedAtMs {
			q.active[request.ID] = a
		}
		return true
	}
	select {
	case q.pending <- a:
		q.active[request.ID] = a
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
			// Admit the newest observation of the ID, not the one that
			// was queued first.
			q.mu.Lock()
			a = q.active[a.request.ID]
			q.mu.Unlock()
			ok := admit(a)
			key := a.request.key()
			q.mu.Lock()
			if ok {
				delete(q.failed, key)
			} else {
				q.failed[key] = struct{}{}
			}
			q.finish(a)
			q.mu.Unlock()
		}
	}
}

// finish releases the active entry of an admitted observation. The caller
// holds q.mu. offer replaces the active entry of an ID with a newer
// observation while its older one is being admitted and reports that offer as
// accepted, so the watcher never offers it again. Deleting the entry would
// drop that newer observation, so it is queued again instead.
func (q *admissionQueue) finish(admitted pendingAdmission) {
	id := admitted.request.ID
	newer, exists := q.active[id]
	if !exists || newer.request.CreatedAtMs <= admitted.request.CreatedAtMs {
		delete(q.active, id)
		return
	}
	// The receive that started this admission freed a slot, but offers made
	// since then can have filled the queue again. Never block here: run is
	// the only consumer.
	select {
	case q.pending <- newer:
	default:
		// Report the newer observation as failed so that the watcher drops
		// it from its bypass set and offers it again on the next list.
		q.failed[newer.request.key()] = struct{}{}
		delete(q.active, id)
	}
}

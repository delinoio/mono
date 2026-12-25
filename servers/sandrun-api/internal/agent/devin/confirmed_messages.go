// SPDX-License-Identifier: FSL-1.1-ALv2

package devin

import "sync"

// maxUnstoredConfirmations bounds how many requests a Vendor remembers whose
// confirmed operator message the database did not store. A write failure that
// lasts long enough to fill the memory loses the oldest entries first, which
// can show that session's message once more.
const maxUnstoredConfirmations = 1024

// unstoredConfirmations remembers, for the life of the process, the requests
// whose operator message Devin confirmed but whose confirmation write to
// agent_claims failed. The claim column stays empty then, so without this
// memory a retried release (after a 429, a 5xx or an unresolved 3xx answer to
// the release call) reloads the claim and sends the message again.
//
// This is a workaround for a failed write. Its scope is one process: a restart
// or a different replica starts with an empty memory and can show one more
// message for a claim whose write failed. Remove it when the confirmation is
// stored together with the message call, for example through a vendor
// idempotency key (Devin documents none).
type unstoredConfirmations struct {
	mu    sync.Mutex
	order []string // oldest first
	set   map[string]struct{}
}

// add remembers a request; it keeps the order of one that is already there.
func (u *unstoredConfirmations) add(requestID string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, ok := u.set[requestID]; ok {
		return
	}
	if u.set == nil {
		u.set = map[string]struct{}{}
	}
	if len(u.order) >= maxUnstoredConfirmations {
		delete(u.set, u.order[0])
		u.order = u.order[1:]
	}
	u.set[requestID] = struct{}{}
	u.order = append(u.order, requestID)
}

// has reports whether the request has a remembered confirmation.
func (u *unstoredConfirmations) has(requestID string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, ok := u.set[requestID]
	return ok
}

// remove forgets a request once its confirmation is stored.
func (u *unstoredConfirmations) remove(requestID string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, ok := u.set[requestID]; !ok {
		return
	}
	delete(u.set, requestID)
	for i, id := range u.order {
		if id == requestID {
			u.order = append(u.order[:i], u.order[i+1:]...)
			break
		}
	}
}

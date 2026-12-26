// SPDX-License-Identifier: FSL-1.1-ALv2

package devin

import "sync"

// maxUnstoredMessages bounds how many requests a Vendor remembers whose
// operator message the database did not record. A write failure that lasts
// long enough to fill the memory loses the oldest entries first, which can
// show that session's message once more.
const maxUnstoredMessages = 1024

// messageOutcome is what SandRun knows about an operator message that Devin
// may have delivered.
type messageOutcome uint8

const (
	// messageConfirmed: Devin confirmed the message.
	messageConfirmed messageOutcome = iota + 1
	// messageUncertain: the reply does not show whether Devin delivered it.
	messageUncertain
)

// unstoredMessages remembers, for the life of the process, the requests whose
// operator message Devin confirmed or may have delivered but whose write to
// agent_claims failed. The claim columns stay empty then, so without this
// memory a retried release (after a 429, a 5xx or an unresolved 3xx answer to
// the release call) reloads the claim and sends the message again.
//
// This is a workaround for a failed write. Its scope is one process: a restart
// or a different replica starts with an empty memory and can show one more
// message for a claim whose write failed. Remove it when the message is
// recorded together with the message call, for example through a vendor
// idempotency key (Devin documents none).
type unstoredMessages struct {
	mu       sync.Mutex
	order    []string // oldest first
	outcomes map[string]messageOutcome
}

// add remembers a request; it keeps the order and outcome of one that is
// already there.
func (u *unstoredMessages) add(requestID string, outcome messageOutcome) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, ok := u.outcomes[requestID]; ok {
		return
	}
	if u.outcomes == nil {
		u.outcomes = map[string]messageOutcome{}
	}
	if len(u.order) >= maxUnstoredMessages {
		delete(u.outcomes, u.order[0])
		u.order = u.order[1:]
	}
	u.outcomes[requestID] = outcome
	u.order = append(u.order, requestID)
}

// get returns the remembered outcome of a request.
func (u *unstoredMessages) get(requestID string) (messageOutcome, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	outcome, ok := u.outcomes[requestID]
	return outcome, ok
}

// remove forgets a request once its message is recorded.
func (u *unstoredMessages) remove(requestID string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, ok := u.outcomes[requestID]; !ok {
		return
	}
	delete(u.outcomes, requestID)
	for i, id := range u.order {
		if id == requestID {
			u.order = append(u.order[:i], u.order[i+1:]...)
			break
		}
	}
}

// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "time"

// OpenSessionCount reports the number of sessions that the control plane
// tracks as pending or open. It is exported for the external api_test
// package, which cannot reach the unexported session map.
func (p *DataPlane) OpenSessionCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sessions)
}

// SessionRetention returns the retention deadline of a tracked session, which
// is zero while the offer is pending. It reports false when the control plane
// does not track the session.
func (p *DataPlane) SessionRetention(sessionID string) (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sessions[sessionID]
	if !ok {
		return time.Time{}, false
	}
	return s.retainUntil, true
}

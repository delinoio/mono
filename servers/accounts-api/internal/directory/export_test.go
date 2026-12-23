// SPDX-License-Identifier: FSL-1.1-ALv2

package directory

// RefreshWaiters returns how many callers started or joined the token refresh
// that is running, and 0 when none runs. Tests use it to wait until callers
// have joined a refresh without sleeping.
func (l *Logto) RefreshWaiters() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inflight == nil {
		return 0
	}
	return l.inflight.waiters
}

// SameOrigin exposes the origin comparison of the default redirect policy.
var SameOrigin = sameOrigin

// LockCache takes the mutex that guards the token cache and returns the
// function that releases it. Tests use it to simulate code that runs while the
// mutex is held.
func (l *Logto) LockCache() func() {
	l.mu.Lock()
	return l.mu.Unlock
}

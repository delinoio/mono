// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"testing"
	"time"
)

// agentGateTimeout bounds how long fixture setup waits for a request to reach
// the fake agent gate.
const agentGateTimeout = 10 * time.Second

// awaitAgentGate waits until the fake agent reports the gate signal want on
// hits, which means the agent holds the request of the operation op. It
// reports false after it calls fail when the setup cannot finish:
//   - the operation returned on out before the signal, so the request never
//     reached the gate (for example an early validation or transport error),
//   - the signal names another request, or
//   - no signal and no result arrived within timeout.
//
// The helper consumes the operation result only on the failure path, so a
// caller that sees true can still read out later.
func awaitAgentGate(fail func(format string, args ...any), op, want string, hits <-chan string, out <-chan error, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case got := <-hits:
		if got != want {
			fail("%s: agent gate signal %q, want %q", op, got, want)
			return false
		}
		return true
	case err := <-out:
		fail("%s completed before the agent gate signal %q arrived (result: %v)", op, want, err)
		return false
	case <-timer.C:
		fail("%s: agent gate signal %q did not arrive within %v and the operation did not return", op, want, timeout)
		return false
	}
}

// requireAgentGate is awaitAgentGate for fixture setup: it ends the test when
// the gate signal does not arrive.
func requireAgentGate(t *testing.T, op, want string, hits <-chan string, out <-chan error) {
	t.Helper()
	awaitAgentGate(func(format string, args ...any) {
		t.Helper()
		t.Fatalf(format, args...)
	}, op, want, hits, out, agentGateTimeout)
}

// SPDX-License-Identifier: Apache-2.0

//go:build windows

package sandruncmd

import (
	"strings"
	"testing"
	"time"
)

// On Windows the initial credential read takes the store lock. A wait timeout
// must bound that lock wait before the first poll starts.
func TestSessionWaitTimeoutBoundsInitialStoreLockWait(t *testing.T) { //nolint:paralleltest // Uses a real credential store lock and timing.
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	hold := startHeldStoreLock(f.dir)
	start := time.Now()
	r := f.run("", "session", "wait", "01990000-0000-7000-8000-000000000001", "--timeout", "500ms")
	elapsed := time.Since(start)
	hold.releaseLock(t)
	if elapsed > 2*time.Second {
		t.Fatalf("session wait took %s while the store lock was held before it started", elapsed)
	}
	if r.code != ExitError || !strings.Contains(r.stderr, "deadline exceeded") {
		t.Fatalf("session wait = %d, stderr %q, want a deadline error", r.code, r.stderr)
	}
}

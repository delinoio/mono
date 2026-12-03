// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"strings"
	"testing"
)

// TestFirecrackerRuntimeSkip checks that the Firecracker lifecycle is skipped
// on every host except Linux, so a macOS or Windows host never builds the
// binaries or creates a test database for a runtime that cannot start there.
func TestFirecrackerRuntimeSkip(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		goos   string
		reason string
	}{
		{goos: "linux"},
		{goos: "darwin", reason: "darwin host"},
		{goos: "windows", reason: "windows host"},
	} {
		got := firecrackerRuntimeSkip(tc.goos)
		if (tc.reason == "") != (got == "") || !strings.Contains(got, tc.reason) {
			t.Errorf("firecrackerRuntimeSkip(%q) = %q, want a reason containing %q", tc.goos, got, tc.reason)
		}
	}
}

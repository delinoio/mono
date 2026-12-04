// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"path/filepath"
	"testing"
)

// TestLiteralStartPath pins the decision logic of the Windows start path on
// every platform. The Windows-only tests start real processes.
func TestLiteralStartPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	extensionless := filepath.Join(dir, "tool")
	tests := []struct {
		name    string
		path    string
		windows bool
		want    string
	}{
		{"extensionless on Windows gets the explicit empty extension", extensionless, true, extensionless + "."},
		{"extensionless elsewhere is unchanged", extensionless, false, extensionless},
		{"extension on Windows is unchanged", extensionless + ".exe", true, extensionless + ".exe"},
		{"unlisted extension on Windows is unchanged", extensionless + ".v2", true, extensionless + ".v2"},
		{"explicit empty extension is not doubled", extensionless + ".", true, extensionless + "."},
		{"a dot in a directory name is no extension", filepath.Join(dir, "dir.d", "tool"), true, filepath.Join(dir, "dir.d", "tool") + "."},
		{"relative path is unchanged", "tool", true, "tool"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := literalStartPath(tc.path, tc.windows); got != tc.want {
				t.Fatalf("literalStartPath(%q, %v) = %q, want %q", tc.path, tc.windows, got, tc.want)
			}
		})
	}
}

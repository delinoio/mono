// SPDX-License-Identifier: Apache-2.0

//go:build windows

package mcpserver

import (
	"path/filepath"
	"strings"
	"testing"
)

// A path with a root but no drive names the root of the working directory's
// drive. The sync directory does not exist, so the SDK reports the directory it
// opened, which shows where the tool anchored the argument. The check runs
// before any guest command, so the POSIX-only fake guest is not involved. Each
// subtest reports call failures on itself, so one failed call does not skip the
// others.
func TestSyncAnchorsRootedPathToDriveRoot(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	h := newHarness(t, Config{WorkDir: workDir})
	id := h.running()
	// The rooted inputs come from an uncreated child of a test-owned temporary
	// directory on the working directory's volume, so a directory that already
	// exists at the drive root cannot change the result.
	missing := filepath.Join(t.TempDir(), "missing")
	rooted := strings.TrimPrefix(missing, filepath.VolumeName(missing))
	for _, tt := range []struct{ name, arg, want string }{
		{"backslash", rooted, missing},
		{"slash", filepath.ToSlash(rooted), missing},
		{"relative control", `sandrun-relative-missing`, filepath.Join(workDir, `sandrun-relative-missing`)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			text, isErr := h.callT(t, "sync", map[string]any{"session_id": id, "local_path": tt.arg}, nil)
			if !isErr || !strings.Contains(text, "local directory:") || !strings.Contains(text, tt.want) {
				t.Fatalf("sync %q = %q (error %v), want a local directory error naming %q", tt.arg, text, isErr, tt.want)
			}
		})
	}
}

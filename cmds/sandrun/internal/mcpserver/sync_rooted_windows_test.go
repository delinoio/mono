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
// before any guest command, so the POSIX-only fake guest is not involved.
func TestSyncAnchorsRootedPathToDriveRoot(t *testing.T) {
	workDir := t.TempDir()
	h := newHarness(t, Config{WorkDir: workDir})
	id := h.running()
	volume := filepath.VolumeName(workDir)
	for _, tt := range []struct{ name, arg, want string }{
		{"backslash", `\sandrun-rooted-missing`, volume + `\sandrun-rooted-missing`},
		{"slash", `/sandrun-rooted-missing`, volume + `\sandrun-rooted-missing`},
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

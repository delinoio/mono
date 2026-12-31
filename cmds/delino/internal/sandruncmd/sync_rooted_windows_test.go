// SPDX-License-Identifier: Apache-2.0

//go:build windows

package sandruncmd

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// A path with a root but no drive names the root of the working directory's
// drive. The sync directory does not exist, so the SDK reports the directory it
// opened, which shows where the command anchored the argument. The check runs
// before any guest command, so the POSIX-only fake guest is not involved.
func TestSessionSyncAnchorsRootedPathToDriveRoot(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	f.env[EnvAPIKey] = f.srv.APIKey
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	created := f.ok("", "--output", "json", "session", "create", "linux")
	var session struct {
		ID string `json:"dev_session_id"`
	}
	if err := json.Unmarshal([]byte(created.stdout), &session); err != nil || session.ID == "" {
		t.Fatalf("decode created session %q: %v", created.stdout, err)
	}
	// The rooted inputs come from an uncreated child of a test-owned temporary
	// directory on the working directory's volume (f.wd is itself a temporary
	// directory), so a directory that already exists at the drive root cannot
	// change the result.
	missing := filepath.Join(t.TempDir(), "missing")
	rooted := strings.TrimPrefix(missing, filepath.VolumeName(missing))
	for _, tt := range []struct{ name, arg, want string }{
		{"backslash", rooted, missing},
		{"slash", filepath.ToSlash(rooted), missing},
		{"relative control", `sandrun-relative-missing`, filepath.Join(f.wd, `sandrun-relative-missing`)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := f.run("", "session", "sync", session.ID, tt.arg)
			if result.code != 1 || !strings.Contains(result.stderr, "local directory:") || !strings.Contains(result.stderr, tt.want) {
				t.Fatalf("sync %q exited %d with %q, want a local directory error naming %q", tt.arg, result.code, result.stderr, tt.want)
			}
		})
	}
}

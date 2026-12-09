// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestCheckArchiveNameCollisionMixedTypes synthesizes the names a Windows host
// produces when a backslash entry and a slash entry map to one local path, so
// the check runs on every platform.
func TestCheckArchiveNameCollisionMixedTypes(t *testing.T) {
	t.Parallel()

	local := filepath.Join("x", "y")
	tests := []struct {
		name      string
		previous  archiveFileName
		entry     archiveFileName
		wantIndex int
		collision bool
	}{
		{
			name:      "regular-then-symlink-distinct-names",
			previous:  archiveFileName{local: local, archive: `x\y`, modeType: 0},
			entry:     archiveFileName{local: local, archive: "x/y", modeType: fs.ModeSymlink},
			collision: true,
		},
		{
			name:      "symlink-then-regular-distinct-names",
			previous:  archiveFileName{local: local, archive: `x\y`, modeType: fs.ModeSymlink},
			entry:     archiveFileName{local: local, archive: "x/y", modeType: 0},
			collision: true,
		},
		{
			name:      "regular-then-symlink-same-name",
			previous:  archiveFileName{local: local, archive: "x/y", modeType: 0},
			entry:     archiveFileName{local: local, archive: "./x/y", modeType: fs.ModeSymlink},
			wantIndex: 0,
		},
		{
			name:      "symlink-then-regular-same-name",
			previous:  archiveFileName{local: local, archive: "x/y", modeType: fs.ModeSymlink},
			entry:     archiveFileName{local: local, archive: "x/y", modeType: 0},
			wantIndex: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "x"), 0o755); err != nil {
				t.Fatal(err)
			}
			// Stage the previous entry on disk: the check reads its type with Lstat.
			path := filepath.Join(dir, local)
			if tc.previous.modeType == fs.ModeSymlink {
				if err := os.Symlink("target", path); err != nil {
					t.Skipf("a staged symlink is required: %v", err)
				}
			} else if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = root.Close() })

			index, err := checkArchiveNameCollision(root, tc.entry, []archiveFileName{tc.previous})
			if tc.collision {
				var collision *archiveNameCollision
				if !errors.As(err, &collision) || collision.earlier != tc.previous.archive || collision.later != tc.entry.archive {
					t.Fatalf("checkArchiveNameCollision = %d, %v, want a collision of %q and %q", index, err, tc.previous.archive, tc.entry.archive)
				}
				return
			}
			if err != nil || index != tc.wantIndex {
				t.Fatalf("checkArchiveNameCollision = %d, %v, want index %d", index, err, tc.wantIndex)
			}
		})
	}
}

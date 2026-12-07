// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"os"
	"path/filepath"
	"testing"
)

// TestWriteExpiryRemovesStagingLinkOfMovedDirectory checks that the live
// helper removes its own staging link after the destination directory was
// renamed, and that a replacement directory at the old path stays intact.
func TestWriteExpiryRemovesStagingLinkOfMovedDirectory(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		replacement bool
	}{
		{name: "directory moved away"},
		{name: "replacement at the old path", replacement: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, nil)
			releaseOnCleanup(t, h)
			root := t.TempDir()
			dir := filepath.Join(root, "dest")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			req := writePartialTo(t, h, filepath.Join(dir, "target"))
			stage := tempPath(req.GetPath(), req.GetWriteId())
			if !exists(t, stage) {
				t.Fatal("staging link was not created")
			}

			moved := filepath.Join(root, "moved")
			if err := os.Rename(dir, moved); err != nil {
				t.Fatal(err)
			}
			var bystander string
			if tc.replacement {
				// An unrelated directory with an entry under the staging name
				// is not the helper's link and must survive the cleanup.
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				bystander = stage
				if err := os.WriteFile(bystander, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			h.clock.Advance(OperationRetention)
			h.srv.Sweep()

			movedStage := filepath.Join(moved, filepath.Base(stage))
			if exists(t, movedStage) {
				t.Fatal("staging link stayed in the moved directory")
			}
			if !exists(t, filepath.Join(moved, "target")) {
				t.Fatal("the original target of the moved directory was removed")
			}
			if names := recordFiles(t, h); len(names) != 0 {
				t.Fatalf("write records after cleanup = %v", names)
			}
			if tc.replacement {
				if got, err := os.ReadFile(bystander); err != nil || string(got) != "keep" {
					t.Fatalf("replacement entry = %q, %v", got, err)
				}
			}
			h.srv.writes.mu.Lock()
			defer h.srv.writes.mu.Unlock()
			if len(h.srv.writes.entries) != 0 {
				t.Fatalf("write entries after cleanup = %d", len(h.srv.writes.entries))
			}
		})
	}
}

// TestWriteExpiryKeepsReplacedStagingLinkOfMovedDirectory checks that cleanup
// through the pinned directory verifies the file identity: a file that
// replaced the staging link in the moved directory is kept.
func TestWriteExpiryKeepsReplacedStagingLinkOfMovedDirectory(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	releaseOnCleanup(t, h)
	root := t.TempDir()
	dir := filepath.Join(root, "dest")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	req := writePartialTo(t, h, filepath.Join(dir, "target"))
	stage := tempPath(req.GetPath(), req.GetWriteId())
	moved := filepath.Join(root, "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	movedStage := filepath.Join(moved, filepath.Base(stage))
	if err := os.Remove(movedStage); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(movedStage, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}

	h.clock.Advance(OperationRetention)
	h.srv.Sweep()

	if got, err := os.ReadFile(movedStage); err != nil || string(got) != "other" {
		t.Fatalf("replaced staging file = %q, %v", got, err)
	}
	if names := recordFiles(t, h); len(names) != 0 {
		t.Fatalf("write records after cleanup = %v", names)
	}
}

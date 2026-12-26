// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"os"
	"path/filepath"
	"testing"
)

// The destination directory can move right after the helper creates the
// staging link, before it reopens that link by path. Initialization then
// fails, and it must not leave the link behind in the moved directory.
func TestWriteInitializationRemovesStagingLinkOfMovedDirectory(t *testing.T) { //nolint:paralleltest // Replaces stageLink to move the destination.
	for _, tc := range []struct {
		name        string
		replacement bool
	}{
		{name: "directory moved away"},
		{name: "replacement at the old path", replacement: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			releaseOnCleanup(t, h)
			root := t.TempDir()
			dir := filepath.Join(root, "dest")
			moved := filepath.Join(root, "moved")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			req := newInterruptedWrite(t, h)
			req.Path = filepath.Join(dir, "target")
			if err := os.WriteFile(req.GetPath(), []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			stage := tempPath(req.GetPath(), req.GetWriteId())

			original := stageLink
			defer func() { stageLink = original }()
			var intent writeRecord
			stageLink = func(seed string, pinned *os.File, staging string) error {
				if err := original(seed, pinned, staging); err != nil {
					return err
				}
				var err error
				if intent, err = readWriteRecord(h.srv.writes.recordPath(req.GetWriteId())); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(dir, moved); err != nil {
					t.Fatal(err)
				}
				if tc.replacement {
					// An unrelated entry under the staging name is not the
					// helper's link and must survive the cleanup.
					if err := os.Mkdir(dir, 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(stage, []byte("keep"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			}
			if _, errd := h.write(req); errd == nil {
				t.Fatal("initialization succeeded in a moved directory")
			}
			stageLink = original

			h.clock.Advance(OperationRetention)
			h.srv.Sweep()

			if exists(t, filepath.Join(moved, filepath.Base(stage))) {
				t.Fatal("staging link stayed in the moved directory")
			}
			if got, err := os.ReadFile(filepath.Join(moved, "target")); err != nil || string(got) != "old" {
				t.Fatalf("destination = %q, %v", got, err)
			}
			if exists(t, intent.Reservation.Dir) || len(recordFiles(t, h)) != 0 {
				t.Fatalf("reservation or record remains: %v", recordFiles(t, h))
			}
			if tc.replacement {
				if got, err := os.ReadFile(stage); err != nil || string(got) != "keep" {
					t.Fatalf("replacement entry = %q, %v", got, err)
				}
			}
		})
	}
}

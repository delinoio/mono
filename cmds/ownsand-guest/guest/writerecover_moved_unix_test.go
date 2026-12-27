// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWriteRecoveryRemovesStagingLinkOfMovedDirectory checks that a restarted
// helper finds a destination directory that was renamed before the restart and
// removes its own staging link at the expiry, and nothing else.
func TestWriteRecoveryRemovesStagingLinkOfMovedDirectory(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// moved is the new path of the destination directory below root; it
		// is empty when the directory does not move.
		moved       string
		replacement bool
	}{
		{name: "directory not moved"},
		{name: "directory renamed", moved: "moved"},
		{name: "directory moved below another directory", moved: "other/nested/moved"},
		{name: "replacement at the old path", moved: "moved", replacement: true},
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
			stage := filepath.Base(tempPath(req.GetPath(), req.GetWriteId()))
			record, err := readWriteRecord(h.srv.writes.recordPath(req.GetWriteId()))
			if err != nil {
				t.Fatal(err)
			}

			current := dir
			if tc.moved != "" {
				current = filepath.Join(root, tc.moved)
				if err := os.MkdirAll(filepath.Dir(current), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(dir, current); err != nil {
					t.Fatal(err)
				}
			}
			var bystander string
			if tc.replacement {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				bystander = filepath.Join(dir, stage)
				if err := os.WriteFile(bystander, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			h = restart(t, h, nil)
			if !exists(t, filepath.Join(current, stage)) || len(recordFiles(t, h)) != 1 {
				t.Fatal("the restart did not keep the staging link and its record until the expiry")
			}
			h.clock.Advance(OperationRetention)
			h.srv.Sweep()

			if exists(t, filepath.Join(current, stage)) {
				t.Fatal("staging link stayed in the destination directory")
			}
			if exists(t, record.Reservation.Dir) {
				t.Fatal("reservation stayed")
			}
			if got, err := os.ReadFile(filepath.Join(current, "target")); err != nil || string(got) != "old" {
				t.Fatalf("destination = %q, %v", got, err)
			}
			if bystander != "" {
				if got, err := os.ReadFile(bystander); err != nil || string(got) != "keep" {
					t.Fatalf("replacement entry = %q, %v", got, err)
				}
			}
			if names := recordFiles(t, h); len(names) != 0 {
				t.Fatalf("write records after cleanup = %v", names)
			}
		})
	}
}

// TestWriteRecoveryResolvesParentAfterSymlink checks that the search for a
// moved destination directory starts where the operating system resolves the
// recorded path. A ".." after a symbolic link names the parent of the link
// target, which can be on another file system than the link.
func TestWriteRecoveryResolvesParentAfterSymlink(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// volume returns a directory for the link target.
		volume func(t *testing.T, root string) string
	}{
		{name: "one device", volume: func(t *testing.T, root string) string {
			t.Helper()
			volume := filepath.Join(root, "volume")
			if err := os.Mkdir(volume, 0o700); err != nil {
				t.Fatal(err)
			}
			return volume
		}},
		{name: "two devices", volume: otherDeviceDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			volume := tc.volume(t, root)
			h := newHarness(t, nil)
			releaseOnCleanup(t, h)
			dir, moved := filepath.Join(volume, "dest"), filepath.Join(volume, "moved")
			for _, path := range []string{filepath.Join(volume, "subdir"), dir} {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			alias := filepath.Join(root, "alias")
			if err := os.Symlink(filepath.Join(volume, "subdir"), alias); err != nil {
				t.Fatal(err)
			}
			// filepath.Join would clean the ".." away.
			req := writePartialTo(t, h, alias+"/../dest/target")
			stage := filepath.Base(tempPath(req.GetPath(), req.GetWriteId()))
			record, err := readWriteRecord(h.srv.writes.recordPath(req.GetWriteId()))
			if err != nil {
				t.Fatal(err)
			}
			// A reservation beside the target, which the helper uses when the
			// state directory is on another file system, moves with the
			// destination directory.
			reservation := record.Reservation.Dir
			if strings.HasPrefix(reservation, alias) {
				reservation = filepath.Join(moved, h.srv.writes.reservationName, filepath.Base(reservation))
			}
			if err := os.Rename(dir, moved); err != nil {
				t.Fatal(err)
			}
			// Replacements at the recorded path and at its lexically cleaned
			// form, which the helper must not touch.
			var bystanders []string
			for _, replacement := range []string{dir, filepath.Join(root, "dest")} {
				if err := os.MkdirAll(replacement, 0o700); err != nil {
					t.Fatal(err)
				}
				bystander := filepath.Join(replacement, stage)
				if err := os.WriteFile(bystander, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
				bystanders = append(bystanders, bystander)
			}

			h = restart(t, h, nil)
			if !exists(t, filepath.Join(moved, stage)) || len(recordFiles(t, h)) != 1 {
				t.Fatal("the restart did not keep the staging link and its record until the expiry")
			}
			h.clock.Advance(OperationRetention)
			h.srv.Sweep()

			if exists(t, filepath.Join(moved, stage)) {
				t.Fatal("staging link stayed in the destination directory")
			}
			if exists(t, reservation) {
				t.Fatal("reservation stayed")
			}
			if got, err := os.ReadFile(filepath.Join(moved, "target")); err != nil || string(got) != "old" {
				t.Fatalf("destination = %q, %v", got, err)
			}
			for _, bystander := range bystanders {
				if got, err := os.ReadFile(bystander); err != nil || string(got) != "keep" {
					t.Fatalf("replacement entry = %q, %v", got, err)
				}
			}
			if names := recordFiles(t, h); len(names) != 0 {
				t.Fatalf("write records after cleanup = %v", names)
			}
		})
	}
}

// otherDeviceDir returns a directory on a file system other than the one of
// root. It skips the test on a host that has none without privileges.
func otherDeviceDir(t *testing.T, root string) string {
	t.Helper()
	const shared = "/dev/shm"
	rootID, err := identityOfPath(root)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := identityOfPath(shared); err != nil || id.Device == rootID.Device {
		t.Skipf("%s is not a second file system on this host", shared)
	}
	dir, err := os.MkdirTemp(shared, "ownsand-guest-test-")
	if err != nil {
		t.Skipf("%s is not writable: %v", shared, err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

// A staging link that no longer exists needs no search: the restarted helper
// retires the record at the start.
func TestWriteRecoveryRetiresRemovedStagingAtStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		moved, replaced bool
		// renamed moves the staging file to another name in the directory,
		// which did not move, so there is nothing to search for.
		renamed bool
	}{
		{name: "directory removed"},
		{name: "replaced entry in a moved directory", moved: true, replaced: true},
		{name: "staging file renamed", renamed: true},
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
			stage := filepath.Base(tempPath(req.GetPath(), req.GetWriteId()))
			current := dir
			if tc.moved {
				current = filepath.Join(root, "moved")
				if err := os.Rename(dir, current); err != nil {
					t.Fatal(err)
				}
			}
			switch {
			case tc.replaced:
				if err := os.Remove(filepath.Join(current, stage)); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(current, stage), []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			case tc.renamed:
				if err := os.Rename(filepath.Join(current, stage), filepath.Join(current, "renamed")); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.RemoveAll(current); err != nil {
					t.Fatal(err)
				}
			}

			h = restart(t, h, nil)

			if names := recordFiles(t, h); len(names) != 0 {
				t.Fatalf("write records after the start = %v", names)
			}
			if tc.replaced {
				if got, err := os.ReadFile(filepath.Join(current, stage)); err != nil || string(got) != "keep" {
					t.Fatalf("replaced entry = %q, %v", got, err)
				}
			}
		})
	}
}

// The reservation of a cross-volume write moves with the destination
// directory, so a restarted helper finds both there.
func TestWriteRecoveryCleansFallbackReservationOfMovedDirectory(t *testing.T) { //nolint:paralleltest // Replaces stageLink to simulate separate mounts.
	for _, edited := range []bool{false, true} {
		name := "owned staging entry"
		if edited {
			name = "replaced staging entry"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			releaseOnCleanup(t, h)
			useFallbackWorkspace(t, h)
			w := startFallbackWrite(t, h)
			if err := os.Rename(w.dir, w.moved); err != nil {
				t.Fatal(err)
			}
			staging := filepath.Join(w.moved, w.stage)
			if edited {
				if err := os.Remove(staging); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(staging, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			h = restart(t, h, nil)
			h.clock.Advance(OperationRetention)
			h.srv.Sweep()

			if !edited {
				w.requireExpired(t, h, w.moved)
				return
			}
			if got, err := os.ReadFile(staging); err != nil || string(got) != "keep" {
				t.Fatalf("replaced entry = %q, %v", got, err)
			}
			if exists(t, filepath.Join(w.moved, w.reservation)) || len(recordFiles(t, h)) != 0 {
				t.Fatal("cleanup kept the reservation or the record")
			}
		})
	}
}

// A search that fails keeps the record and the reservation, and a later sweep
// searches again.
func TestWriteRecoveryRetriesFailedSearch(t *testing.T) { //nolint:paralleltest // Replaces walkStagingTree.
	h := newHarness(t, nil)
	releaseOnCleanup(t, h)
	root := t.TempDir()
	dir, moved := filepath.Join(root, "dest"), filepath.Join(root, "moved")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	req := writePartialTo(t, h, filepath.Join(dir, "target"))
	stage := filepath.Base(tempPath(req.GetPath(), req.GetWriteId()))
	record, err := readWriteRecord(h.srv.writes.recordPath(req.GetWriteId()))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	h = restart(t, h, nil)

	original := walkStagingTree
	t.Cleanup(func() { walkStagingTree = original })
	walkStagingTree = func(root string, visit fs.WalkDirFunc) error {
		// Report one unreadable directory and visit nothing, and do not climb
		// to the rest of the file system.
		_ = visit(root, nil, errors.New("injected read failure"))
		return fs.SkipAll
	}
	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	if !exists(t, filepath.Join(moved, stage)) || !exists(t, record.Reservation.Dir) || len(recordFiles(t, h)) != 1 {
		t.Fatal("a failed search lost the staging link, the reservation or the record")
	}

	walkStagingTree = original
	h.srv.Sweep()
	if exists(t, filepath.Join(moved, stage)) || exists(t, record.Reservation.Dir) || len(recordFiles(t, h)) != 0 {
		t.Fatal("the retry did not clean up the moved staging link")
	}
}

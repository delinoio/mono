// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"os"
	"path/filepath"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// useFallbackWorkspace makes each staging link from the state workspace fail
// like a link across mounts, so writes use the workspace in the destination
// directory. It replaces stageLink, so the test must not run in parallel.
func useFallbackWorkspace(t *testing.T, h *harness) {
	t.Helper()
	primary := h.srv.writes.reservationDir
	original := stageLink
	t.Cleanup(func() { stageLink = original })
	stageLink = func(seed string, dir *os.File, staging string) error {
		if filepath.Dir(filepath.Dir(seed)) == primary {
			return writeVolumeMismatch
		}
		return original(seed, dir, staging)
	}
}

type fallbackWrite struct {
	req *ownsandv1.WriteFileRequest
	// root holds the destination directory dir and takes the moved directory.
	root, dir, moved string
	// stage and reservation are the names below the destination directory.
	stage, reservation string
}

// startFallbackWrite leaves an unfinished write whose reservation is in the
// destination directory.
func startFallbackWrite(t *testing.T, h *harness) fallbackWrite {
	t.Helper()
	w := fallbackWrite{root: t.TempDir()}
	w.dir, w.moved = filepath.Join(w.root, "dest"), filepath.Join(w.root, "moved")
	if err := os.Mkdir(w.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	w.req = writePartialTo(t, h, filepath.Join(w.dir, "target"))
	w.stage = filepath.Base(tempPath(w.req.GetPath(), w.req.GetWriteId()))
	record, err := readWriteRecord(h.srv.writes.recordPath(w.req.GetWriteId()))
	if err != nil {
		t.Fatal(err)
	}
	w.reservation, err = filepath.Rel(w.dir, record.Reservation.Dir)
	if err != nil || filepath.Dir(w.reservation) != h.srv.writes.reservationName {
		t.Fatalf("reservation %q is not in the destination workspace: %v", w.reservation, err)
	}
	return w
}

// requireExpired checks that dir keeps the original target and no staging or
// reservation entry of the write, and that the helper retired the write.
func (w fallbackWrite) requireExpired(t *testing.T, h *harness, dir string) {
	t.Helper()
	if exists(t, filepath.Join(dir, w.stage)) {
		t.Fatal("staging link stayed in the destination directory")
	}
	if exists(t, filepath.Join(dir, w.reservation)) {
		t.Fatal("reservation stayed in the destination directory")
	}
	if got, err := os.ReadFile(filepath.Join(dir, "target")); err != nil || string(got) != "old" {
		t.Fatalf("destination = %q, %v", got, err)
	}
	if names := recordFiles(t, h); len(names) != 0 {
		t.Fatalf("write records after cleanup = %v", names)
	}
}

func TestWriteExpiryCleansFallbackReservationOfMovedDirectory(t *testing.T) { //nolint:paralleltest // Replaces stageLink to simulate separate mounts.
	for _, tc := range []struct {
		name                      string
		move, replacement, edited bool
	}{
		{name: "directory not moved"},
		{name: "directory moved away", move: true},
		{name: "replacement at the old path", move: true, replacement: true},
		{name: "replaced staging entry", move: true, edited: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			releaseOnCleanup(t, h)
			useFallbackWorkspace(t, h)
			w := startFallbackWrite(t, h)
			dir := w.dir
			if tc.move {
				if err := os.Rename(w.dir, w.moved); err != nil {
					t.Fatal(err)
				}
				dir = w.moved
			}
			var bystander string
			switch {
			case tc.replacement:
				if err := os.Mkdir(w.dir, 0o700); err != nil {
					t.Fatal(err)
				}
				bystander = filepath.Join(w.dir, w.stage)
			case tc.edited:
				bystander = filepath.Join(dir, w.stage)
				if err := os.Remove(bystander); err != nil {
					t.Fatal(err)
				}
			}
			if bystander != "" {
				if err := os.WriteFile(bystander, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			h.clock.Advance(OperationRetention)
			h.srv.Sweep()

			if bystander != "" {
				if got, err := os.ReadFile(bystander); err != nil || string(got) != "keep" {
					t.Fatalf("bystander entry = %q, %v", got, err)
				}
			}
			if tc.edited {
				// Only the helper's reservation and record go.
				if exists(t, filepath.Join(dir, w.reservation)) || len(recordFiles(t, h)) != 0 {
					t.Fatal("cleanup kept the reservation or the record")
				}
				return
			}
			w.requireExpired(t, h, dir)
		})
	}
}

// A cleanup that fails in the moved directory keeps the record and the pinned
// directory, and a later sweep removes the links.
func TestWriteExpiryRetriesFallbackCleanupOfMovedDirectory(t *testing.T) { //nolint:paralleltest // Replaces stageLink to simulate separate mounts.
	if os.Geteuid() == 0 {
		t.Skip("directory permissions do not stop the superuser")
	}
	h := newHarness(t, nil)
	releaseOnCleanup(t, h)
	useFallbackWorkspace(t, h)
	w := startFallbackWrite(t, h)
	if err := os.Rename(w.dir, w.moved); err != nil {
		t.Fatal(err)
	}
	reservation := filepath.Join(w.moved, w.reservation)
	if err := os.Chmod(reservation, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(reservation, 0o700) })

	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	if !exists(t, filepath.Join(w.moved, w.stage)) || !exists(t, reservation) || len(recordFiles(t, h)) != 1 {
		t.Fatal("a failed cleanup lost the staging link, the reservation or the record")
	}

	if err := os.Chmod(reservation, 0o700); err != nil {
		t.Fatal(err)
	}
	h.srv.Sweep()
	w.requireExpired(t, h, w.moved)
}

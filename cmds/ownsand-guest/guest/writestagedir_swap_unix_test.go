// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// swapFixture is a write that waits for expiry, with the path of its staging
// name in a destination directory that others can change.
type swapFixture struct {
	h     *harness
	stage string
}

// newSwapFixture starts a write in one of the three states that cleanup
// handles: live (pinned directory), recovered (path lookup with a
// reservation) and legacy (record without a reservation).
func newSwapFixture(t *testing.T, kind string) swapFixture {
	t.Helper()
	h := newHarness(t, nil)
	releaseOnCleanup(t, h)
	target := filepath.Join(t.TempDir(), "f")
	if kind == "legacy" {
		req := newInterruptedWrite(t, h)
		stage := tempPath(req.GetPath(), req.GetWriteId())
		if err := os.WriteFile(stage, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		identity, err := identityOfPath(stage)
		if err != nil {
			t.Fatal(err)
		}
		seconds, nanosecond := h.clock.Now().Unix(), 0
		data, err := json.Marshal(writeRecord{
			Version: writeRecordVersionSplitTime, WriteID: req.GetWriteId(), TmpPath: stage,
			Identity: &identity, LastSeconds: &seconds, LastNanosecond: &nanosecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(h.srv.writes.recordPath(req.GetWriteId()), data, 0o600); err != nil {
			t.Fatal(err)
		}
		return swapFixture{h: restart(t, h, nil), stage: stage}
	}
	req := writePartialTo(t, h, target)
	if kind == "recovered" {
		h = restart(t, h, nil)
	}
	return swapFixture{h: h, stage: tempPath(target, req.GetWriteId())}
}

func (f swapFixture) expire() {
	f.h.clock.Advance(OperationRetention)
	f.h.srv.Sweep()
}

// moveAside takes the staging file away but keeps it alive, so that a
// replacement cannot get its inode number.
func (f swapFixture) moveAside(t *testing.T) {
	t.Helper()
	if err := os.Rename(f.stage, f.stage+".original"); err != nil {
		t.Fatal(err)
	}
}

func (f swapFixture) requireRetired(t *testing.T) {
	t.Helper()
	if names := recordFiles(t, f.h); len(names) != 0 {
		t.Fatalf("write records after cleanup = %v", names)
	}
	f.h.srv.writes.mu.Lock()
	defer f.h.srv.writes.mu.Unlock()
	if len(f.h.srv.writes.entries) != 0 {
		t.Fatalf("write entries after cleanup = %d", len(f.h.srv.writes.entries))
	}
}

// privateNames lists what is left in the private workspace of the state
// directory, with the entries of its reservations.
func privateNames(t *testing.T, h *harness) []string {
	t.Helper()
	var names []string
	root := h.srv.writes.reservationDir
	items, err := os.ReadDir(root)
	if isAbsentError(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		names = append(names, item.Name())
		if item.IsDir() {
			children, err := os.ReadDir(filepath.Join(root, item.Name()))
			if err != nil {
				t.Fatal(err)
			}
			for _, child := range children {
				names = append(names, item.Name()+"/"+child.Name())
			}
		}
	}
	return names
}

func onStagingMove(t *testing.T, change func()) {
	t.Helper()
	original := beforeStagingMove
	t.Cleanup(func() { beforeStagingMove = original })
	beforeStagingMove = func() {
		beforeStagingMove = original
		change()
	}
}

// The staging name changes after the identity check and before the removal.
func TestWriteExpiryKeepsEntryThatReplacesStagingDuringCleanup(t *testing.T) { //nolint:paralleltest // Replaces beforeStagingMove.
	replacements := map[string]struct {
		create func(path string) error
		check  func(path string) (string, error)
	}{
		"file": {
			create: func(path string) error { return os.WriteFile(path, []byte("keep"), 0o600) },
			check: func(path string) (string, error) {
				data, err := os.ReadFile(path)
				return string(data), err
			},
		},
		"symlink": {
			create: func(path string) error { return os.Symlink("keep", path) },
			check:  os.Readlink,
		},
		"directory": {
			create: func(path string) error {
				if err := os.Mkdir(path, 0o700); err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(path, "inner"), []byte("keep"), 0o600)
			},
			check: func(path string) (string, error) {
				data, err := os.ReadFile(filepath.Join(path, "inner"))
				return string(data), err
			},
		},
	}
	for _, kind := range []string{"live", "recovered", "legacy"} {
		for name, replacement := range replacements {
			t.Run(kind+"/"+name, func(t *testing.T) {
				f := newSwapFixture(t, kind)
				onStagingMove(t, func() {
					f.moveAside(t)
					if err := replacement.create(f.stage); err != nil {
						t.Fatal(err)
					}
				})

				f.expire()

				if got, err := replacement.check(f.stage); err != nil || got != "keep" {
					t.Fatalf("replacement = %q, %v", got, err)
				}
				f.requireRetired(t)
				if names := privateNames(t, f.h); len(names) != 0 {
					t.Fatalf("private entries after cleanup = %v", names)
				}
			})
		}
	}
}

func TestWriteExpiryRetiresStagingThatVanishesDuringCleanup(t *testing.T) { //nolint:paralleltest // Replaces beforeStagingMove.
	for _, kind := range []string{"live", "recovered", "legacy"} {
		t.Run(kind, func(t *testing.T) {
			f := newSwapFixture(t, kind)
			onStagingMove(t, func() { f.moveAside(t) })

			f.expire()
			// The failed move keeps the record; the next sweep sees absence.
			f.h.srv.Sweep()

			f.requireRetired(t)
		})
	}
}

// Another entry takes the name before the moved one can go back. Both stay.
func TestWriteExpiryKeepsBothEntriesWhenStagingNameIsTakenAgain(t *testing.T) { //nolint:paralleltest // Replaces the staging cleanup hooks.
	for _, kind := range []string{"live", "recovered"} {
		t.Run(kind, func(t *testing.T) {
			f := newSwapFixture(t, kind)
			onStagingMove(t, func() {
				f.moveAside(t)
				if err := os.WriteFile(f.stage, []byte("first"), 0o600); err != nil {
					t.Fatal(err)
				}
			})
			original := beforeStagingRestore
			t.Cleanup(func() { beforeStagingRestore = original })
			beforeStagingRestore = func() {
				if err := os.WriteFile(f.stage, []byte("second"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			f.expire()

			if got, err := os.ReadFile(f.stage); err != nil || string(got) != "second" {
				t.Fatalf("entry at the staging name = %q, %v", got, err)
			}
			var kept []string
			for _, name := range privateNames(t, f.h) {
				if strings.Contains(name, "/"+writeRetirePrefix) {
					kept = append(kept, name)
				}
			}
			if len(kept) != 1 {
				t.Fatalf("moved entries in the private workspace = %v", kept)
			}
			got, err := os.ReadFile(filepath.Join(f.h.srv.writes.reservationDir, kept[0]))
			if err != nil || string(got) != "first" {
				t.Fatalf("moved entry = %q, %v", got, err)
			}
			f.requireRetired(t)
		})
	}
}

// A reservation that lost its private mode cannot hold the entry. Cleanup
// still retires the owned staging link.
func TestWriteExpiryRemovesStagingWithoutPrivateReservation(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"live", "recovered"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newSwapFixture(t, kind)
			reservation := filepath.Join(f.h.srv.writes.reservationDir, privateNames(t, f.h)[0])
			if err := os.Chmod(reservation, 0o750); err != nil {
				t.Fatal(err)
			}

			f.expire()

			if exists(t, f.stage) {
				t.Fatal("owned staging link stayed")
			}
			f.requireRetired(t)
		})
	}
}

// A helper that stops between the move and the removal leaves the staging link
// in the reservation. The next helper removes it, but not another file there.
func TestWriteRecoveryRemovesInterruptedStagingMove(t *testing.T) {
	t.Parallel()
	for _, foreign := range []bool{false, true} {
		f := newSwapFixture(t, "live")
		releaseWriteFiles(f.h)
		items := privateNames(t, f.h)
		if len(items) == 0 {
			t.Fatal("no reservation")
		}
		reservation := filepath.Join(f.h.srv.writes.reservationDir, items[0])
		moved := filepath.Join(reservation, writeRetirePrefix+"interrupted")
		if err := os.Rename(f.stage, moved); err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(reservation, writeRetirePrefix+"other")
		if foreign {
			if err := os.WriteFile(other, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		f.h = restart(t, f.h, nil)

		f.requireRetired(t)
		if exists(t, moved) {
			t.Fatal("interrupted staging link stayed")
		}
		if !foreign {
			if names := privateNames(t, f.h); len(names) != 0 {
				t.Fatalf("private entries = %v", names)
			}
			continue
		}
		if got, err := os.ReadFile(other); err != nil || string(got) != "keep" {
			t.Fatalf("foreign entry = %q, %v", got, err)
		}
	}
}

// A write without a usable private reservation moves its staging entry to a
// private workspace, which its record does not name. The next helper removes
// the link of an interrupted removal from there, but not another file.
func TestWriteRecoveryRemovesInterruptedFallbackStagingMove(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"live", "legacy"} {
		for _, place := range []string{"state", "sibling"} {
			t.Run(kind+"/"+place, func(t *testing.T) {
				t.Parallel()
				f := newSwapFixture(t, kind)
				if kind == "live" {
					releaseWriteFiles(f.h)
					reservation := filepath.Join(f.h.srv.writes.reservationDir, privateNames(t, f.h)[0])
					if err := os.Chmod(reservation, 0o750); err != nil {
						t.Fatal(err)
					}
				}
				dir, _ := splitTarget(f.stage)
				workspace := f.h.srv.writes.retireWorkspaces(dir)[0]
				if place == "sibling" {
					workspace = f.h.srv.writes.retireWorkspaces(dir)[1]
				}
				private, err := openRetireWorkspace(workspace)
				if err != nil {
					t.Fatal(err)
				}
				if err := unix.Close(private); err != nil {
					t.Fatal(err)
				}
				moved := filepath.Join(workspace, writeRetirePrefix+"interrupted")
				if err := os.Rename(f.stage, moved); err != nil {
					t.Fatal(err)
				}
				other := filepath.Join(workspace, writeRetirePrefix+"other")
				if err := os.WriteFile(other, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}

				f.h = restart(t, f.h, nil)

				f.requireRetired(t)
				if exists(t, moved) {
					t.Fatal("interrupted staging link stayed")
				}
				if got, err := os.ReadFile(other); err != nil || string(got) != "keep" {
					t.Fatalf("foreign entry = %q, %v", got, err)
				}
			})
		}
	}
}

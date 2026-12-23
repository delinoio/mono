// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// sourceStatFault replaces the descriptor stat of the read manager. Calls
// before failAt use the real stat, and the call number failAt (counted from 1)
// returns err. A failAt of 0 never fails, so a test can switch the fault off
// between two reads without changing the manager.
type sourceStatFault struct {
	failAt atomic.Int32
	calls  atomic.Int32
	err    error
}

func (f *sourceStatFault) stat(in *os.File) (os.FileInfo, error) {
	n := f.calls.Add(1)
	if at := f.failAt.Load(); at != 0 && n == at {
		return nil, f.err
	}
	return in.Stat()
}

func (f *sourceStatFault) arm(at int32) {
	f.calls.Store(0)
	f.failAt.Store(at)
}

// syntheticEIO is a stat error that wraps EIO and names a synthetic path, as
// (*os.File).Stat does. The helper must not echo any part of it.
func syntheticEIO() error {
	return &fs.PathError{Op: "stat", Path: "/synthetic/secret/source-path", Err: syscall.EIO}
}

// copyingReflink is a reflink substitute that succeeds on any file system. It
// copies with ReadAt, so the offset of the source stays as the real reflink
// leaves it.
func copyingReflink(dst, src *os.File) error {
	_, err := io.Copy(dst, io.NewSectionReader(src, 0, 1<<30))
	return err
}

type readBranch struct {
	name  string
	setup func(m *readManager)
	// statCalls is the call number of the descriptor stat in sourceUnchanged.
	statCalls int32
	kind      SnapshotKind
}

var readBranches = []readBranch{
	{name: "copy", setup: func(m *readManager) { m.forceCopy = true }, statCalls: 2, kind: SnapshotKindCopy},
	{name: "reflink", setup: func(m *readManager) { m.reflinkFile = copyingReflink }, statCalls: 2, kind: SnapshotKindReflink},
}

func requireSourceStatError(t *testing.T, err error) {
	t.Helper()
	var op *opError
	if !errors.As(err, &op) {
		t.Fatalf("error %v is not an operation error", err)
	}
	if op.code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL || op.msg != "read: file system error" {
		t.Fatalf("error = %v (%v), want INTERNAL \"read: file system error\"", op.msg, op.code)
	}
}

func newSourceStatManager(t *testing.T, fault *sourceStatFault) (*readManager, string) {
	t.Helper()
	m, err := newReadManager(filepath.Join(t.TempDir(), "reads"), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.close(time.Second) })
	m.statSourceFile = fault.stat
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, []byte("source bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	return m, src
}

func TestMakeSnapshotReportsDescriptorStatFailureBeforeCreate(t *testing.T) {
	t.Parallel()
	for _, branch := range readBranches {
		t.Run(branch.name, func(t *testing.T) {
			t.Parallel()
			fault := &sourceStatFault{err: syntheticEIO()}
			fault.arm(1)
			m, src := newSourceStatManager(t, fault)
			branch.setup(m)
			dst := filepath.Join(m.dir, "snap")
			_, _, created, err := m.makeSnapshot(src, dst)
			requireSourceStatError(t, err)
			if created {
				t.Fatal("makeSnapshot reported a created snapshot before the create")
			}
			if _, statErr := os.Lstat(dst); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("the snapshot exists after the failed check: %v", statErr)
			}
		})
	}
}

func TestMakeSnapshotReportsDescriptorStatFailureAfterCopy(t *testing.T) {
	t.Parallel()
	for _, branch := range readBranches {
		t.Run(branch.name, func(t *testing.T) {
			t.Parallel()
			fault := &sourceStatFault{err: syntheticEIO()}
			fault.arm(branch.statCalls)
			m, src := newSourceStatManager(t, fault)
			branch.setup(m)
			_, _, created, err := m.makeSnapshot(src, filepath.Join(m.dir, "snap"))
			requireSourceStatError(t, err)
			if !created {
				t.Fatal("makeSnapshot did not report the output it created, so prepare could not remove it")
			}
		})
	}
}

// A descriptor whose file is gone keeps the file-changed result, before and
// after the copy.
func TestMakeSnapshotKeepsAbortedForVanishedDescriptor(t *testing.T) {
	t.Parallel()
	for _, branch := range readBranches {
		for _, at := range []int32{1, branch.statCalls} {
			t.Run(branch.name+"/call"+strconv.Itoa(int(at)), func(t *testing.T) {
				t.Parallel()
				fault := &sourceStatFault{err: &fs.PathError{Op: "stat", Path: "/synthetic", Err: fs.ErrNotExist}}
				fault.arm(at)
				m, src := newSourceStatManager(t, fault)
				branch.setup(m)
				_, _, _, err := m.makeSnapshot(src, filepath.Join(m.dir, "snap"))
				var op *opError
				if !errors.As(err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || op.msg != "read: file changed during the snapshot copy" {
					t.Fatalf("error = %v, want the file-changed abort", err)
				}
			})
		}
	}
}

// An observed change of the source after the copy keeps the abort result, and
// an unchanged source returns the bytes.
func TestMakeSnapshotObservedSourceChange(t *testing.T) {
	t.Parallel()
	for _, branch := range readBranches {
		t.Run(branch.name, func(t *testing.T) {
			t.Parallel()
			fault := &sourceStatFault{err: syntheticEIO()}
			m, src := newSourceStatManager(t, fault)
			branch.setup(m)
			dst := filepath.Join(m.dir, "snap")
			kind, size, _, err := m.makeSnapshot(src, dst)
			if err != nil || kind != branch.kind || size != int64(len("source bytes")) {
				t.Fatalf("unchanged source: kind %v size %d err %v", kind, size, err)
			}
			if got, readErr := os.ReadFile(dst); readErr != nil || string(got) != "source bytes" {
				t.Fatalf("snapshot = %q, %v", got, readErr)
			}
			if err := os.Remove(dst); err != nil {
				t.Fatal(err)
			}

			// Change the modification time between the copy and the check.
			change := func() {
				later := time.Now().Add(time.Hour)
				if err := os.Chtimes(src, later, later); err != nil {
					t.Error(err)
				}
			}
			m.copyHook = change
			m.reflinkFile = func(dst, in *os.File) error {
				err := copyingReflink(dst, in)
				change()
				return err
			}
			_, _, _, err = m.makeSnapshot(src, dst)
			var op *opError
			if !errors.As(err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
				t.Fatalf("changed source: error = %v, want the file-changed abort", err)
			}
		})
	}
}

// A failed descriptor stat during preparation publishes no snapshot or marker,
// sends no chunk or final size, and a later read of the same read_id succeeds.
func TestReadFileDescriptorStatFailureLeavesNoState(t *testing.T) {
	t.Parallel()
	for _, branch := range readBranches {
		for _, at := range []int32{1, branch.statCalls} {
			t.Run(branch.name+"/call"+strconv.Itoa(int(at)), func(t *testing.T) {
				t.Parallel()
				fault := &sourceStatFault{err: syntheticEIO()}
				h := newHarness(t, nil)
				m := h.srv.reads
				m.statSourceFile = fault.stat
				branch.setup(m)
				src := filepath.Join(t.TempDir(), "src")
				payload := []byte("source bytes")
				if err := os.WriteFile(src, payload, 0o600); err != nil {
					t.Fatal(err)
				}
				req := readReq(t, src)

				fault.arm(at)
				data, size, detail := h.readAll(req)
				if detail == nil || detail.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL || detail.GetMessage() != "read: file system error" {
					t.Fatalf("detail = %v, want INTERNAL \"read: file system error\"", detail)
				}
				if len(data) != 0 || size != 0 {
					t.Fatalf("the failed read sent %d bytes and size %d", len(data), size)
				}
				if files := filesUnder(t, m.dir); len(files) != 0 {
					t.Fatalf("files after the failed preparation: %v", files)
				}

				// The handler sends the error frame before it ends the call
				// and forgets the failed entry. A retry that reaches the helper
				// first joins the failed entry and gets its error, so wait for
				// the helper to end the first call before the retry.
				h.waitReadCallsEnded(req.GetReadId())
				fault.arm(0)
				data, size, detail = h.readAll(req)
				if detail != nil || string(data) != string(payload) || size != int64(len(payload)) {
					t.Fatalf("retry: data %q size %d detail %v", data, size, detail)
				}
			})
		}
	}
}

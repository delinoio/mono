// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// finishWithFailedPublishLookup finishes a partial write while the lookup of
// the private publication name after the rename fails with an I/O error. The
// lookup keeps failing until the returned function is called.
func finishWithFailedPublishLookup(t *testing.T, h *harness, req *ownsandv1.WriteFileRequest) (restore func()) {
	t.Helper()
	orig := lstatPublishName
	t.Cleanup(func() { lstatPublishName = orig })
	lstatPublishName = func(path string) (os.FileInfo, error) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: errors.New("input/output error")}
	}
	finish := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: req.GetWriteId(), Path: req.GetPath(), BindingSalt: make([]byte, 32),
		Offset: int64(len(req.GetData())), Finish: &ownsandv1.WriteFileFinish{SizeBytes: int64(len(req.GetData()))},
	}
	resp, errd := h.write(finish)
	if errd != nil || !resp.GetFinished() {
		t.Fatalf("finish %v %v", resp, errd)
	}
	return func() { lstatPublishName = orig }
}

// A transient error at the lookup after the rename does not show whether the
// publication name remains. The finish keeps its success and the destination
// bytes, and the record stays until a later sweep or a restart cleans the
// staging link.
func TestWriteFinishKeepsRecordWhenPostRenameLookupFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	restore := finishWithFailedPublishLookup(t, h, req)

	assertRegularFile(t, target, "partial")
	if !exists(t, tmp) {
		t.Fatal("staging link removed although the lookup was indeterminate")
	}
	if got := recordFiles(t, h); len(got) != 1 {
		t.Fatalf("records after the indeterminate finish: %v", got)
	}

	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	if !exists(t, tmp) || len(recordFiles(t, h)) != 1 {
		t.Fatal("sweep cleaned up while the lookup still failed")
	}
	assertRegularFile(t, target, "partial")

	restore()
	h.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging link kept after the lookup recovered")
	}
	if got := recordFiles(t, h); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
	assertRegularFile(t, target, "partial")
}

// The retained record and publication fence let the next helper process
// clean the staging link without touching the destination.
func TestWriteRestartCleansStagingAfterFailedPostRenameLookup(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	restore := finishWithFailedPublishLookup(t, h, req)
	restore()
	if !exists(t, tmp) || len(recordFiles(t, h)) != 1 {
		t.Fatal("staging link or record missing before the restart")
	}

	// A publication fence marks the write as expired at startup, so the
	// restart removes the staging link and the record.
	h2 := restart(t, h, nil)
	releaseOnCleanup(t, h2)
	if exists(t, tmp) {
		t.Fatal("staging link kept after the restart")
	}
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("record kept after the restart: %v", got)
	}
	assertRegularFile(t, target, "partial")
}

// failPublishLookup makes every later lookup of the publication name fail with
// cause, until the test ends.
func failPublishLookup(t *testing.T, cause error) {
	t.Helper()
	orig := lstatPublishName
	t.Cleanup(func() { lstatPublishName = orig })
	lstatPublishName = func(path string) (os.FileInfo, error) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: cause}
	}
}

// Only a lookup that succeeds keeps the staging name for good. ENOTDIR and
// ENOENT prove absence, and any other error leaves the outcome unknown.
func TestSettlePublishNameClassifiesLookupResult(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	for _, tc := range []struct {
		name                string
		err                 error
		listing             []string
		listErr             error
		recordOnly, unknown bool
	}{
		{name: "present, alias of the destination", recordOnly: true, listing: []string{"f"}},
		{name: "present, distinct staging entry", listing: []string{"f", ".ownsand-w.tmp"}},
		{name: "present, listing fails", listErr: syscall.EIO, unknown: true},
		{name: "present, directory gone", listErr: syscall.ENOENT},
		{name: "ENOENT", err: syscall.ENOENT},
		{name: "ENOTDIR", err: syscall.ENOTDIR},
		{name: "EIO", err: syscall.EIO, unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := lstatPublishName
			t.Cleanup(func() { lstatPublishName = orig })
			lstatPublishName = func(path string) (os.FileInfo, error) {
				if tc.err == nil {
					return nil, nil
				}
				return nil, &fs.PathError{Op: "lstat", Path: path, Err: tc.err}
			}
			origList := readPublishDir
			t.Cleanup(func() { readPublishDir = origList })
			readPublishDir = func(name string) ([]os.DirEntry, error) {
				if tc.listErr != nil {
					return nil, &fs.PathError{Op: "open", Path: name, Err: tc.listErr}
				}
				var items []os.DirEntry
				for _, n := range tc.listing {
					items = append(items, fakeDirEntry(n))
				}
				return items, nil
			}
			e := &writeEntry{
				reservation: &writeReservation{Dir: t.TempDir()}, publishUnknown: true,
				target: "/dest/f", tmp: "/dest/.ownsand-w.tmp",
			}
			e.settlePublishName()
			if e.recordOnly != tc.recordOnly || e.publishUnknown != tc.unknown {
				t.Fatalf("recordOnly=%v publishUnknown=%v", e.recordOnly, e.publishUnknown)
			}
		})
	}
}

// An ENOTDIR lookup proves that the publication name is absent, so a later
// sweep that sees it after an I/O error retires the write.
func TestWriteRetiresWhenPublishLookupChangesFromEIOToENOTDIR(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	finishWithFailedPublishLookup(t, h, req)

	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	if !exists(t, tmp) || len(recordFiles(t, h)) != 1 {
		t.Fatal("sweep cleaned up while the lookup failed with an I/O error")
	}

	failPublishLookup(t, syscall.ENOTDIR)
	h.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging link kept after an ENOTDIR lookup")
	}
	assertRetired(t, h, req.GetWriteId())
	assertRegularFile(t, target, "partial")
}

// A private write workspace that became a regular file makes the real lookup
// of the publication name fail with ENOTDIR.
func TestWriteRetiresWhenWriteWorkspaceBecomesRegularFile(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	restore := finishWithFailedPublishLookup(t, h, req)
	restore()

	h.srv.writes.mu.Lock()
	workspace := filepath.Dir(h.srv.writes.entries[req.GetWriteId()].reservation.Dir)
	h.srv.writes.mu.Unlock()
	replaceDirWithFile(t, workspace, "regular")

	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	assertRetired(t, h, req.GetWriteId())
	assertRegularFile(t, target, "partial")
	assertRegularFile(t, workspace, "regular")
}

// assertRetired checks that the record is gone and that the entry goes away
// when its publication fence expires.
func assertRetired(t *testing.T, h *harness, id string) {
	t.Helper()
	if got := recordFiles(t, h); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
	h.clock.Advance(ExpiredMemory)
	h.srv.Sweep()
	h.srv.writes.mu.Lock()
	defer h.srv.writes.mu.Unlock()
	if _, ok := h.srv.writes.entries[id]; ok {
		t.Fatal("entry kept after the publication fence expired")
	}
}

type fakeDirEntry string

func (f fakeDirEntry) Name() string               { return string(f) }
func (f fakeDirEntry) IsDir() bool                { return false }
func (f fakeDirEntry) Type() fs.FileMode          { return 0 }
func (f fakeDirEntry) Info() (fs.FileInfo, error) { return nil, errors.ErrUnsupported }

// finishLinkedToDestination finishes a partial write after the destination
// became a second link to the staged file, so the publication rename changes
// nothing and the publication link stays.
func finishLinkedToDestination(t *testing.T, h *harness) (target, tmp string, req *ownsandv1.WriteFileRequest) {
	t.Helper()
	target, req = startPartialWrite(t, h)
	tmp = tempPath(target, req.GetWriteId())
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(tmp, target); err != nil {
		t.Fatal(err)
	}
	finish := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: req.GetWriteId(), Path: req.GetPath(), BindingSalt: make([]byte, 32),
		Offset: int64(len(req.GetData())), Finish: &ownsandv1.WriteFileFinish{SizeBytes: int64(len(req.GetData()))},
	}
	resp, errd := h.write(finish)
	if errd != nil || !resp.GetFinished() {
		t.Fatalf("finish %v %v", resp, errd)
	}
	return target, tmp, req
}

// A destination that already is a second link to the staged file leaves both
// names after the rename. The finish removes the distinct staging name, keeps
// the destination, and retires the reservation and the record.
func TestWriteFinishRemovesDistinctStagingLinkToPublishedFile(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, tmp, req := finishLinkedToDestination(t, h)

	assertRegularFile(t, target, "partial")
	if exists(t, tmp) {
		t.Fatal("distinct staging link kept after the finish")
	}
	if got := recordFiles(t, h); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	assertRetired(t, h, req.GetWriteId())
	assertRegularFile(t, target, "partial")
}

// A staging name that is an alias of the destination must not be removed: the
// destination would go with it. The listing shows one spelling only.
func TestWriteFinishKeepsDestinationWhenStagingAliasesIt(t *testing.T) { //nolint:paralleltest // Not parallel: replaces readPublishDir, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(tmp, target); err != nil {
		t.Fatal(err)
	}
	orig := readPublishDir
	t.Cleanup(func() { readPublishDir = orig })
	readPublishDir = func(string) ([]os.DirEntry, error) {
		// A case-insensitive file system lists the one stored spelling.
		return []os.DirEntry{fakeDirEntry(filepath.Base(target))}, nil
	}
	finish := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: req.GetWriteId(), Path: req.GetPath(), BindingSalt: make([]byte, 32),
		Offset: int64(len(req.GetData())), Finish: &ownsandv1.WriteFileFinish{SizeBytes: int64(len(req.GetData()))},
	}
	if resp, errd := h.write(finish); errd != nil || !resp.GetFinished() {
		t.Fatalf("finish %v %v", resp, errd)
	}
	assertRegularFile(t, target, "partial")
	if !exists(t, tmp) {
		t.Fatal("the helper removed a name that it could not tell from the destination")
	}
	if got := recordFiles(t, h); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	assertRetired(t, h, req.GetWriteId())
	assertRegularFile(t, target, "partial")
}

// A failed removal of the distinct staging name keeps the record and the
// reservation, and a later sweep removes the name.
func TestWriteFinishRetriesDistinctStagingRemoval(t *testing.T) { //nolint:paralleltest // Not parallel: replaces readPublishDir, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(tmp, target); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	// Workaround: the mode 0500 directory makes only the unlink fail on Linux.
	// On macOS the same setup already fails the publication step, which ends
	// the write with an unknown completion before the cleanup runs, so the
	// retry of the removal is not reachable this way there (the macOS (other)
	// CI job failed deterministically with "write completion is unknown"). Remove
	// this skip when a macOS-capable way to fail only the unlink exists.
	if runtime.GOOS != "linux" {
		t.Skip("a read-only directory fails the publication step before the cleanup on this OS")
	}
	finishRequest := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: req.GetWriteId(), Path: req.GetPath(), BindingSalt: make([]byte, 32),
		Offset: int64(len(req.GetData())), Finish: &ownsandv1.WriteFileFinish{SizeBytes: int64(len(req.GetData()))},
	}
	// Make the destination directory unwritable for the unlink only: the
	// lookups that the cleanup does first keep working.
	dir := filepath.Dir(target)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if resp, errd := h.write(finishRequest); errd != nil || !resp.GetFinished() {
		t.Fatalf("finish %v %v", resp, errd)
	}
	assertRegularFile(t, target, "partial")
	if !exists(t, tmp) || len(recordFiles(t, h)) != 1 {
		t.Fatal("record or staging name dropped although the removal failed")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging name kept after the retry")
	}
	assertRetired(t, h, req.GetWriteId())
	assertRegularFile(t, target, "partial")
}

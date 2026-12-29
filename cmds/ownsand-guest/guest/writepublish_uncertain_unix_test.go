// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// renameEffect is what a publication rename does before it reports an error.
type renameEffect int

const (
	// renameNotApplied leaves the publication link and the destination as
	// they were.
	renameNotApplied renameEffect = iota
	// renameApplied renames the publication link onto the destination.
	renameApplied
	// renameAppliedLinkCached publishes to the destination while the lookup of
	// the publication link still finds it, as a client cache can report.
	renameAppliedLinkCached
)

// failPublicationRename makes the first n publication renames report cause
// after they had the given effect. It returns the number of renames.
func failPublicationRename(t *testing.T, n int, cause error, effect renameEffect) *int {
	t.Helper()
	orig := renamePublication
	t.Cleanup(func() { renamePublication = orig })
	calls := 0
	renamePublication = func(from int, fromName string, to int, toName string) error {
		calls++
		if calls > n {
			return orig(from, fromName, to, toName)
		}
		var err error
		switch effect {
		case renameApplied:
			err = orig(from, fromName, to, toName)
		case renameAppliedLinkCached:
			err = unix.Linkat(from, fromName, to, toName, 0)
		}
		if err != nil {
			t.Errorf("apply the publication: %v", err)
		}
		return cause
	}
	return &calls
}

func failPublicationDestinationLookup(t *testing.T, target string, cause error) {
	t.Helper()
	orig := statWriteLink
	t.Cleanup(func() { statWriteLink = orig })
	statWriteLink = func(dir int, name string, info *unix.Stat_t, flags int) error {
		if name == target {
			return cause
		}
		return orig(dir, name, info, flags)
	}
}

// replaceFile publishes content at path the way another writer does, without
// changing the inode that path named before.
func replaceFile(t *testing.T, path, content string) {
	t.Helper()
	next := path + ".next"
	if err := os.WriteFile(next, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
}

func assertNoWriteRecords(t *testing.T, m *writeManager) {
	t.Helper()
	items, err := os.ReadDir(m.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("write records left: %v", items)
	}
}

func TestWriteNeverRepublishesAfterUncertainRename(t *testing.T) { //nolint:paralleltest // Replaces renamePublication.
	// Not parallel: every publication of this package goes through
	// renamePublication.
	for _, tc := range []struct {
		name      string
		cause     error
		effect    renameEffect
		lookupErr error
		// published reports whether the failed rename reached the destination.
		published bool
	}{
		{name: "applied rename reports ENOENT", cause: syscall.ENOENT, effect: renameApplied, published: true},
		{name: "applied rename reports EPERM", cause: syscall.EPERM, effect: renameApplied, published: true},
		{name: "applied rename reports EIO", cause: syscall.EIO, effect: renameApplied, published: true},
		{name: "destination names the staged file", cause: syscall.EPERM, effect: renameAppliedLinkCached, published: true},
		{name: "destination lookup reports EIO", cause: syscall.EPERM, effect: renameNotApplied, lookupErr: syscall.EIO},
		{name: "destination lookup reports ESTALE after publication", cause: syscall.EPERM, effect: renameAppliedLinkCached, lookupErr: syscall.ESTALE, published: true},
		{name: "no reply EIO", cause: syscall.EIO, effect: renameNotApplied},
		{name: "no reply ETIMEDOUT", cause: syscall.ETIMEDOUT, effect: renameNotApplied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReopenFixture(t, 0o600)
			renames := failPublicationRename(t, 1, tc.cause, tc.effect)
			if _, err := f.m.apply(f.chunk); err != nil {
				t.Fatalf("first chunk: %v", err)
			}
			reservation := f.entry(t).reservation.Dir
			if tc.lookupErr != nil {
				failPublicationDestinationLookup(t, filepath.Base(f.target), tc.lookupErr)
			}

			_, err := f.m.apply(f.finish)
			wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write completion is unknown")
			if *renames != 1 {
				t.Fatalf("publication renames after first finish = %d, want 1", *renames)
			}
			if tc.published {
				assertRegularFile(t, f.target, "hello")
			} else if exists(t, f.target) {
				t.Fatal("destination exists although the rename did not happen")
			}

			replaceFile(t, f.target, "newer")
			for _, req := range []*ownsandv1.WriteFileRequest{f.finish, f.chunk} {
				_, err = f.m.apply(req)
				wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write completion is unknown")
			}
			assertRegularFile(t, f.target, "newer")

			// The sweep removes the staging files and keeps the fence.
			f.m.sweep(f.clock.Now())
			if exists(t, tempPath(f.target, f.id)) {
				t.Fatal("staging file left after the sweep")
			}
			if exists(t, reservation) {
				t.Fatal("private reservation left after the sweep")
			}
			assertNoWriteRecords(t, f.m)
			_, err = f.m.apply(f.finish)
			wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write completion is unknown")
			if !exists(t, f.m.publicationPath(f.id)) {
				t.Fatal("publication fence removed before its deadline")
			}

			restarted, err := newWriteManager(filepath.Dir(f.m.dir), f.clock.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			_, err = restarted.apply(f.finish)
			wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write completion is unknown after helper restart")

			f.clock.Advance(f.m.retention + ExpiredMemory)
			f.m.sweep(f.clock.Now())
			if exists(t, f.m.publicationPath(f.id)) {
				t.Fatal("publication fence kept after its deadline")
			}
			if *renames != 1 {
				t.Fatalf("publication renames = %d, want 1", *renames)
			}
			assertRegularFile(t, f.target, "newer")
		})
	}
}

// A rename that left the publication link in place and did not reach the
// destination stays retryable, and a repeated finish returns the receipt.
func TestWriteRetriesAfterRenameThatDidNotPublish(t *testing.T) { //nolint:paralleltest // Replaces renamePublication.
	// Not parallel: every publication of this package goes through
	// renamePublication.
	for _, tc := range []struct {
		name        string
		destination string
	}{
		{name: "destination absent"},
		{name: "destination names another file", destination: "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReopenFixture(t, 0o600)
			if tc.destination != "" {
				replaceFile(t, f.target, tc.destination)
			}
			renames := failPublicationRename(t, 1, syscall.EACCES, renameNotApplied)
			if _, err := f.m.apply(f.chunk); err != nil {
				t.Fatalf("first chunk: %v", err)
			}

			_, err := f.m.apply(f.finish)
			wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, "write: permission denied")
			receipt, err := f.m.apply(f.finish)
			if err != nil || !receipt.GetFinished() || receipt.GetSizeBytes() != 5 {
				t.Fatalf("finish after the failed rename: %v %v", receipt, err)
			}
			repeat, err := f.m.apply(f.finish)
			if err != nil || !proto.Equal(repeat, receipt) {
				t.Fatalf("repeated finish = %v, %v, want %v", repeat, err, receipt)
			}
			if *renames != 2 {
				t.Fatalf("publication renames = %d, want 2", *renames)
			}
			assertRegularFile(t, f.target, "hello")
			if exists(t, tempPath(f.target, f.id)) {
				t.Fatal("staging file left after the finish")
			}
		})
	}
}

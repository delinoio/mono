// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/lockfile"
)

// Reset rejects a state directory that resolves to the filesystem root before
// it takes a lock or lists entries to delete. The fakes record and fail both
// operations, so that this test never creates or deletes anything in the root,
// also when it runs as root and the check is missing.
func TestResetRejectsFilesystemRoot(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lockStateDirForReset.
	link := t.TempDir() + "/link"
	if err := os.Symlink("/", link); err != nil {
		t.Fatal(err)
	}
	locks, lists := 0, 0
	prevLock, prevRead := lockStateDirForReset, readStateDir
	lockStateDirForReset = func(context.Context, string, lockfile.Mode) (func(), error) {
		locks++
		return nil, errors.New("test: no lock in the filesystem root")
	}
	readStateDir = func(string) ([]fs.DirEntry, error) {
		lists++
		return nil, errors.New("test: no deletion in the filesystem root")
	}
	t.Cleanup(func() { lockStateDirForReset, readStateDir = prevLock, prevRead })

	for _, tt := range []struct{ name, dir string }{
		{name: "root", dir: "/"},
		{name: "repeated separators", dir: "//"},
		{name: "current directory entry", dir: "/."},
		{name: "parent of root", dir: "/.."},
		{name: "parent of a link to root", dir: link + "/.."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			locks, lists = 0, 0
			wipes := 0
			err := ResetDirBeforeWipe(tt.dir, func() error { wipes++; return nil })
			var rejection *StatePathError
			if !errors.As(err, &rejection) || rejection.Reason != StatePathFilesystemRoot {
				t.Errorf("ResetDirBeforeWipe(%q) = %v, want the %q rejection", tt.dir, err, StatePathFilesystemRoot)
			}
			if locks != 0 || lists != 0 || wipes != 0 {
				t.Errorf("locks %d, listings %d, callbacks %d; want none", locks, lists, wipes)
			}
		})
	}
}

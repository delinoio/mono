// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestSnapshotContentFlushedBeforeRecord(t *testing.T) {
	f := newImportFixtureWithSource(t, nil, nil, func(root string) {
		dir := filepath.Join(root, "subdir")
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		for name, mode := range map[string]os.FileMode{"readonly": 0o400, "writable": 0o600} {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte(name), mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink("missing", filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
	})
	a := f.h.agent
	for _, name := range []string{"capture", "import"} {
		t.Run(name, func(t *testing.T) {
			id, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			dir, err := f.h.st.SnapshotDir(id)
			if err != nil {
				t.Fatal(err)
			}
			var paths []string
			a.Sandboxes.SetSnapshotSyncHookForTest(func(path string) error {
				rel, err := filepath.Rel(dir, path)
				if err != nil {
					return err
				}
				paths = append(paths, rel)
				for _, record := range []string{".record.pending", "record.json"} {
					if _, err := os.Lstat(filepath.Join(dir, record)); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("%s exists during flush of %s: %v", record, rel, err)
					}
				}
				return nil
			})
			t.Cleanup(func() { a.Sandboxes.SetSnapshotSyncHookForTest(nil) })
			var entry *ownsandv1.SnapshotStateEntry
			if name == "capture" {
				entry, err = a.Sandboxes.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: id, SandboxId: f.sandboxID})
			} else {
				entry, err = a.importSnapshot(t.Context(), f.stage(t, id, false).GetImportSnapshot())
			}
			if err != nil || entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
				t.Fatalf("%s = (%v, %v), want READY", name, entry, err)
			}
			wantPaths := []string{"content/disk/subdir/readonly", "content/disk/subdir/writable", "content/disk/subdir", "content/disk", "content", "."}
			if !slices.Equal(paths, wantPaths) {
				t.Errorf("flushed paths = %v, want %v", paths, wantPaths)
			}
			if _, err := os.Stat(filepath.Join(dir, "record.json")); err != nil {
				t.Errorf("published record: %v", err)
			}
			subdir := filepath.Join(dir, "content", "disk", "subdir")
			readonly := filepath.Join(subdir, "readonly")
			if info, err := os.Stat(readonly); err != nil || info.Mode().Perm() != 0o400 {
				t.Errorf("read-only file mode after publication = (%v, %v), want 0400", info, err)
			}
			if data, err := os.ReadFile(readonly); err != nil || string(data) != "readonly" {
				t.Errorf("read-only data after publication = (%q, %v)", data, err)
			}
			if link, err := os.Readlink(filepath.Join(subdir, "link")); err != nil || link != "missing" {
				t.Errorf("link after publication = (%q, %v), want missing", link, err)
			}
		})
	}
}

func TestImportSnapshotFlushFailureCleansContent(t *testing.T) {
	f := newImportFixture(t, nil)
	a := f.h.agent
	for _, tc := range []struct {
		cause error
		code  ownsandv1.ErrorCode
	}{
		{syscall.ENOSPC, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED},
		{syscall.EDQUOT, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED},
		{syscall.EIO, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
	} {
		t.Run(tc.cause.Error(), func(t *testing.T) {
			id, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			cmd := f.stage(t, id, false)
			cmd.CommandId, _ = uuidv7.NewString()
			dir, err := f.h.st.SnapshotDir(id)
			if err != nil {
				t.Fatal(err)
			}
			a.Sandboxes.SetSnapshotSyncHookForTest(func(path string) error {
				return &os.PathError{Op: "sync", Path: path, Err: tc.cause}
			})
			t.Cleanup(func() { a.Sandboxes.SetSnapshotSyncHookForTest(nil) })
			a.handleCommand(context.Background(), context.Background(), cmd, 0)
			res := f.h.result(cmd.GetCommandId())
			if res.GetError().GetCode() != tc.code || res.GetImportSnapshot() != nil {
				t.Errorf("import = %v, want %v and no snapshot", res, tc.code)
			}
			if a.Sandboxes.HasSnapshot(id) {
				t.Error("a failed flush left a manager entry")
			}
			if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("import directory after failed flush: %v", err)
			}
		})
	}
}

// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

// SyncSnapshotContent flushes any regular files that the producer did not
// already flush. On Linux it then flushes the directories from the leaves to
// the snapshot directory. The caller owns the unpublished tree and removes it
// if the flush fails.
func SyncSnapshotContent(ctx context.Context, content string, filesSynced bool, beforeSync func(path string) error) error {
	var dirs []snapshotSyncEntry
	err := filepath.WalkDir(content, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == content && !d.IsDir() {
			return fmt.Errorf("store: snapshot content %s is not a directory", path)
		}
		if filesSynced && runtime.GOOS != "linux" {
			return fs.SkipDir
		}
		if !d.IsDir() && (filesSynced || !d.Type().IsRegular()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry := snapshotSyncEntry{path: path, mode: info.Mode()}
		if d.IsDir() {
			// Imported directories can lack the read or search bit needed
			// to reach their children. Keep access until the children are done.
			if runtime.GOOS != "windows" {
				if err := entry.allowOwnerAccess(0o500); err != nil {
					return err
				}
			}
			dirs = append(dirs, entry)
			return nil
		}
		access := fs.FileMode(0o400)
		if runtime.GOOS == "windows" {
			// FlushFileBuffers requires a handle with write access.
			access = 0o200
		}
		if err := entry.allowOwnerAccess(access); err != nil {
			return err
		}
		return entry.sync(ctx, beforeSync)
	})
	if err != nil {
		return err
	}
	// WalkDir visits parents first. Reverse the order so the mode of a
	// directory cannot block access to a child that still needs a flush.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := dirs[i].sync(ctx, beforeSync); err != nil {
			return err
		}
	}
	parent := snapshotSyncEntry{path: filepath.Dir(content), mode: fs.ModeDir}
	if err := parent.sync(ctx, beforeSync); err != nil {
		return err
	}
	return ctx.Err()
}

type snapshotSyncEntry struct {
	path    string
	mode    fs.FileMode
	restore bool
}

func (e *snapshotSyncEntry) allowOwnerAccess(access fs.FileMode) error {
	if e.mode&access == access {
		return nil
	}
	e.restore = true
	return os.Chmod(e.path, e.mode|access)
}

func (e snapshotSyncEntry) sync(ctx context.Context, beforeSync func(path string) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	directory := e.mode.IsDir()
	if directory && runtime.GOOS != "linux" {
		if e.restore {
			return os.Chmod(e.path, e.mode)
		}
		return nil
	}
	flag := os.O_RDONLY
	if runtime.GOOS == "windows" {
		flag = os.O_WRONLY
	}
	f, err := os.OpenFile(e.path, flag, 0)
	if f != nil {
		defer func() { err = errors.Join(err, f.Close()) }()
	}
	// Restore the mode before Sync so it is flushed with the file or
	// directory. The open handle retains access after the mode change.
	if e.restore {
		err = errors.Join(err, os.Chmod(e.path, e.mode))
	}
	if err != nil {
		return err
	}
	if beforeSync != nil {
		if err := beforeSync(e.path); err != nil {
			return err
		}
	}
	err = f.Sync()
	if directory {
		return directorySyncError(err)
	}
	return err
}

// A filesystem that cannot synchronize a directory has no stronger
// guarantee to offer. Every other failure must stop publication.
func directorySyncError(err error) error {
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		return nil
	}
	return err
}

// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"io/fs"
	"os"
)

// pinStagingDir keeps a handle to the destination directory of a live write.
// The staging name is a hard link in that directory. When something renames
// the directory, the recorded path no longer reaches the link, and cleanup by
// path would treat it as already removed and leave the link behind. Cleanup
// through the pinned directory still reaches it.
//
// The handle is opened after the link exists, so it can belong to another
// directory if the destination moved in between. The identity of the staging
// file inside the handle proves that it belongs to the directory that holds
// the link; otherwise the write keeps the path-based cleanup. It runs with e
// locked and the staging link created.
func (m *writeManager) pinStagingDir(e *writeEntry, parent string) {
	if e.identity == nil {
		return
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		m.logger.Warn("pin write staging directory failed", "write_id", e.id, "error", sanitizedError(err))
		return
	}
	_, name := splitTarget(e.tmp)
	info, err := root.Lstat(name)
	if err == nil {
		var current fileIdentity
		if current, err = identityOfInfo(info); err == nil && current != *e.identity {
			err = os.ErrNotExist
		}
	}
	if err != nil {
		root.Close()
		m.logger.Warn("write staging directory changed before it was pinned", "write_id", e.id, "error", sanitizedError(err))
		return
	}
	e.stageDir = root
}

// removePinnedStaging removes the staging name from the pinned destination
// directory, wherever that directory is now, when the name still holds the
// file that the helper created. A different file at the name (somebody
// replaced it) is kept, and a replacement directory at the old path is never
// touched.
func (e *writeEntry) removePinnedStaging() error {
	_, name := splitTarget(e.tmp)
	info, err := e.stageDir.Lstat(name)
	if err != nil {
		if isAbsentError(err) {
			return nil
		}
		return err
	}
	current, err := identityOfInfo(info)
	if err != nil {
		return err
	}
	if current != *e.identity {
		return nil
	}
	if err := e.stageDir.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

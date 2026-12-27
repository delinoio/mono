// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// A restarted helper has no handle to the destination directory of a recovered
// write, only the recorded path and the identity of the directory. When that
// directory was renamed before the restart, the helper searches for it. A
// rename cannot leave the file system, so the search stays on the file system
// of the directory.

// walkStagingTree walks a directory tree in the search for a moved destination
// directory; tests replace it to fail the search.
var walkStagingTree = filepath.WalkDir

// stagingMayHaveMoved reports whether the staging link of a recovered write can
// be in a destination directory that moved away from its recorded path. A
// lookup that fails reports true, so the record stays and a later cleanup looks
// again.
func (m *writeManager) stagingMayHaveMoved(e *writeEntry) bool {
	if e.reservation == nil || e.identity == nil || e.directory == nil {
		// The record has no pinned destination directory to look for.
		return false
	}
	parent, _ := splitTarget(e.tmp)
	// The path can name the directory through a symbolic link.
	switch info, err := os.Stat(parent); {
	case err == nil:
		if id, err := identityOfInfo(info); err == nil && id == *e.directory {
			return false
		}
	case !isAbsentError(err):
		return true
	}
	var seed unix.Stat_t
	switch err := unix.Lstat(e.reservation.file(), &seed); {
	case err == nil:
		// Without a second link, the staging link does not exist any more.
		return seed.Nlink > 1
	case !isAbsentError(err):
		return true
	}
	// The seed is not at its recorded path. A reservation in the destination
	// directory moves with that directory.
	return e.reservationBelow(m.reservationName) != ""
}

// locateMovedStaging pins the destination directory of a recovered write that
// moved away from its recorded path. It leaves the write unpinned when the
// staging link cannot exist or the directory is not found, and then cleanup
// uses the recorded paths.
func (m *writeManager) locateMovedStaging(e *writeEntry) error {
	if !m.stagingMayHaveMoved(e) {
		return nil
	}
	parent, _ := splitTarget(e.tmp)
	found, err := findDirectory(parent, *e.directory)
	if err != nil {
		return err
	}
	if found == "" {
		m.logger.Warn("moved write staging directory not found", "write_id", e.id)
		return nil
	}
	dir, err := openStagingParent(found)
	if err != nil {
		return err
	}
	if id, err := identityOfFile(dir); err != nil || id != *e.directory {
		dir.Close()
		return errors.Join(errors.New("write staging directory moved during the search"), err)
	}
	e.setStagingPin(dir, m.reservationName)
	m.logger.Info("found moved write staging directory", "write_id", e.id)
	return nil
}

// findDirectory returns the path of the directory with the identity want, or an
// empty string when there is none. It searches the nearest existing ancestor of
// start first and then widens the search one parent at a time, up to the root
// of that file system, because a moved directory usually stays near its old
// place. It skips directories that the helper may not read. Another read
// failure is returned when the directory was not found.
func findDirectory(start string, want fileIdentity) (string, error) {
	dir, err := resolveExistingAncestor(start)
	if err != nil {
		return "", err
	}
	var searched, found string
	var failure error
	skip := func(err error) error {
		if !isAbsentError(err) && !errors.Is(err, fs.ErrPermission) {
			failure = pathFree(err)
		}
		return fs.SkipDir
	}
	visit := func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return skip(err)
		}
		if !entry.IsDir() {
			return nil
		}
		if path == searched {
			return fs.SkipDir
		}
		id, err := identityOfPath(path)
		if err != nil {
			return skip(err)
		}
		if id == want {
			found = path
			return fs.SkipAll
		}
		if id.Device != want.Device {
			return fs.SkipDir
		}
		return nil
	}
	for {
		id, err := identityOfPath(dir)
		if err != nil {
			return "", pathFree(err)
		}
		if id.Device != want.Device {
			break
		}
		if err := walkStagingTree(dir, visit); err != nil && !errors.Is(err, fs.SkipAll) {
			return "", pathFree(err)
		}
		if found != "" {
			return found, nil
		}
		searched = dir
		if dir = filepath.Dir(dir); dir == searched {
			break
		}
	}
	return "", failure
}

// resolveExistingAncestor returns the physical path of the nearest existing
// ancestor of path, or of path itself. It removes missing final elements as
// text and never cleans the rest, because a ".." after a symbolic link names
// the parent of the link target, which can be on another file system than the
// link. filepath.EvalSymlinks follows each link before it applies a "..".
func resolveExistingAncestor(path string) (string, error) {
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return resolved, nil
		}
		parent, _ := splitTarget(path)
		if !isAbsentError(err) || parent == "" {
			return "", pathFree(err)
		}
		path = parent
	}
}

// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// pinStagingDir keeps a handle to the destination directory of a live write.
// The staging name is a hard link in that directory. When something renames
// the directory, the recorded path no longer reaches the link, and cleanup by
// path would treat it as already removed and leave the link behind. Cleanup
// through the pinned directory still reaches it.
//
// The handle is opened before the link exists and linkStaging creates the link
// in it, so there is no interval in which a move separates the two. A write
// whose directory cannot be opened fails before it creates the link. It runs
// with e locked.
func (m *writeManager) pinStagingDir(e *writeEntry, parent string) error {
	dir, err := openStagingParent(parent)
	if err != nil {
		return err
	}
	// The record keeps the identity, so that a restarted helper can find the
	// directory after it moved.
	if id, err := identityOfFile(dir); err != nil {
		m.logger.Warn("identify write staging directory failed", "write_id", e.id, "error", sanitizedError(err))
	} else {
		e.directory = &id
	}
	e.setStagingPin(dir, m.reservationName)
	return nil
}

// linkStaging creates the staging name in the pinned directory dir as a hard
// link to seed. It never replaces an existing entry.
func linkStaging(seed string, dir *os.File, staging string) error {
	_, name := splitTarget(staging)
	if err := unix.Linkat(unix.AT_FDCWD, seed, int(dir.Fd()), name, 0); err != nil {
		return &os.LinkError{Op: "link", Old: seed, New: staging, Err: err}
	}
	return nil
}

// setStagingPin keeps dir as the pinned destination directory of e. A
// reservation below that directory moves with it; see reservationBelow.
func (e *writeEntry) setStagingPin(dir *os.File, workspaceName string) {
	e.stageDir = dir
	e.pinnedReservationPath = e.reservationBelow(workspaceName)
}

// reservationBelow returns the path of the reservation of e relative to the
// destination directory, or an empty string when the reservation is not in the
// workspace with workspaceName in that directory.
func (e *writeEntry) reservationBelow(workspaceName string) string {
	r := e.reservation
	if r == nil || r.Workspace == nil {
		return ""
	}
	parent, _ := splitTarget(e.tmp)
	_, name := splitTarget(r.Dir)
	if r.Dir != siblingPath(siblingPath(parent, workspaceName), name) {
		return ""
	}
	return workspaceName + "/" + name
}

const pinnedDirectoryAccess = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// pinnedReservation reaches a reservation directory below the pinned
// destination directory through open handles.
type pinnedReservation struct {
	// workspace holds the reservation directory dir under name.
	workspace, dir int
	name           string
}

// openPinnedReservation opens the reservation of e below the pinned
// destination directory. It returns nil when the reservation is not there or
// another directory has its place.
func (e *writeEntry) openPinnedReservation() (reservationDirectory, error) {
	workspaceName, name, _ := strings.Cut(e.pinnedReservationPath, "/")
	workspace, err := unix.Openat(int(e.stageDir.Fd()), workspaceName, pinnedDirectoryAccess, 0)
	if isAbsentError(err) || errors.Is(err, unix.ELOOP) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dir, err := unix.Openat(workspace, name, pinnedDirectoryAccess, 0)
	if err == nil {
		var info unix.Stat_t
		if err = unix.Fstat(dir, &info); err == nil && matchesWriteIdentity(&info, e.reservation.Identity) {
			return &pinnedReservation{workspace: workspace, dir: dir, name: name}, nil
		}
		unix.Close(dir)
	}
	unix.Close(workspace)
	if isAbsentError(err) || errors.Is(err, unix.ELOOP) {
		return nil, nil
	}
	return nil, err
}

func (p *pinnedReservation) matches(name string, identity fileIdentity) (bool, error) {
	current, err := identityAt(p.dir, name)
	if isAbsentError(err) {
		return false, nil
	}
	return err == nil && current == identity, err
}

func (p *pinnedReservation) remove(name string) error {
	if err := unix.Unlinkat(p.dir, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}

func (p *pinnedReservation) entryNames() ([]string, error) {
	fd, err := unix.Openat(p.dir, ".", pinnedDirectoryAccess, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), "write-reservation")
	defer dir.Close()
	return dir.Readdirnames(-1)
}

func (p *pinnedReservation) removeSelf() error {
	err := unix.Unlinkat(p.workspace, p.name, unix.AT_REMOVEDIR)
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}

func (p *pinnedReservation) close() {
	unix.Close(p.dir)
	unix.Close(p.workspace)
}

func openStagingParent(path string) (*os.File, error) {
	fd, err := unix.Open(path, writeParentAccess|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "write-staging-parent"), nil
}

// identityAt returns the identity of the entry name in the open directory dir
// without following a symbolic link.
func identityAt(dir int, name string) (fileIdentity, error) {
	var info unix.Stat_t
	if err := unix.Fstatat(dir, name, &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fileIdentity{}, err
	}
	return fileIdentity{Device: uint64(info.Dev), Index: uint64(info.Ino)}, nil //nolint:unconvert // field types differ between Unix systems
}

// removePinnedStaging removes the staging name from the pinned destination
// directory, wherever that directory is now, when the name still holds the
// file that the helper created. A different file at the name (somebody
// replaced it) is kept, and a replacement directory at the old path is never
// touched.
func (m *writeManager) removePinnedStaging(e *writeEntry) error {
	return m.retireStaging(e, e.stageDir)
}

// removeStagingByPath removes the staging name of a write that has no pinned
// destination directory.
func (m *writeManager) removeStagingByPath(e *writeEntry) error {
	if e.identity == nil {
		return m.removeStagingName(e, os.Remove)
	}
	parent, _ := splitTarget(e.tmp)
	dir, err := openStagingParent(parent)
	if isAbsentError(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	return m.retireStaging(e, dir)
}

// syncStagingDirectory flushes a destination directory that held a staging
// name; tests replace it to count, order or fail the flush.
var syncStagingDirectory = syncDirectoryFile

// syncStagingDir flushes the directory that held the staging name of e, so the
// removal of the name (or its absence, when an earlier attempt or process
// removed it) is on stable storage before cleanup releases the seed or removes
// the record. The pinned directory serves a live write; a recovered write opens
// the parent path, as the removal does. A directory that is gone has no entry
// to flush. A failure keeps the record and the seed for the next attempt.
//
// The parent handle can be an O_PATH or O_SEARCH descriptor, which cannot be
// flushed. A new descriptor of the same directory can.
func (m *writeManager) syncStagingDir(e *writeEntry) error {
	if e.identity == nil {
		// The helper did not expose a staging name.
		return nil
	}
	var parent int
	if e.stageDir != nil {
		parent = int(e.stageDir.Fd())
	} else {
		parentPath, _ := splitTarget(e.tmp)
		dir, err := openStagingParent(parentPath)
		if isAbsentError(err) {
			return nil
		}
		if err != nil {
			return err
		}
		defer dir.Close()
		parent = int(dir.Fd())
	}
	fd, err := unix.Openat(parent, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	flush := os.NewFile(uintptr(fd), "write-staging-sync")
	defer flush.Close()
	if err := syncStagingDirectory(flush); err != nil {
		return fmt.Errorf("guest: sync write staging directory: %w", pathFree(err))
	}
	return nil
}

// beforeStagingMove and beforeStagingRestore let tests change the staging name
// after its identity check, and before a moved entry goes back to it.
var (
	beforeStagingMove    = func() {}
	beforeStagingRestore = func() {}
)

// retireStaging removes the staging name of e from dir when it holds the file
// that the helper created. Other users can change the directory, so a check
// followed by a removal by name could delete an entry that replaced the file
// in between. It first moves the entry, in one rename, into a private
// directory, and removes it there only when it is the recorded file. It moves
// any other entry back without overwriting anything.
func (m *writeManager) retireStaging(e *writeEntry, dir *os.File) error {
	parent := int(dir.Fd())
	_, name := splitTarget(e.tmp)
	current, err := identityAt(parent, name)
	switch {
	case isAbsentError(err):
		return nil
	case err != nil:
		return err
	case current != *e.identity:
		m.logger.Warn("keep replaced file at the write staging path", "write_id", e.id)
		return nil
	}

	moved := writeRetirePrefix + rand.Text()
	private, err := m.moveStagingAside(e, parent, name, moved)
	if err != nil {
		return err
	}
	defer unix.Close(private)
	current, err = identityAt(private, moved)
	owned := err == nil && current == *e.identity
	if owned {
		if err = unix.Unlinkat(private, moved, 0); err == nil {
			return nil
		}
	}
	beforeStagingRestore()
	if restoreErr := restoreStagingEntry(private, moved, parent, name); restoreErr != nil {
		// The name has another entry again, or the file system cannot move
		// this one back. The private directory keeps it with its content.
		m.logger.Warn("moved write staging entry stays in a private directory", "write_id", e.id, "error", sanitizedError(restoreErr))
	}
	if err != nil {
		// The lookup or the removal failed; a later sweep retries.
		return err
	}
	m.logger.Warn("keep replaced file at the write staging path", "write_id", e.id)
	return nil
}

// moveStagingAside moves the entry name of parent to moved in a private
// directory on the same file system and returns the open directory. A write
// with a reservation uses it, so the record leads a later cleanup to an entry
// that an interrupted removal left there. A legacy write has no reservation.
// It, and a write whose reservation is no longer private, use a private
// workspace.
func (m *writeManager) moveStagingAside(e *writeEntry, parent int, name, moved string) (int, error) {
	if e.reservation != nil {
		private, err := e.openPrivateReservation(parent)
		switch {
		case err == nil:
			return private, moveStagingInto(private, parent, name, moved)
		case !errors.Is(err, errUnverifiedStaging):
			return -1, err
		}
	}
	dir, _ := splitTarget(e.tmp)
	var err error
	// The state workspace cannot take an entry of another mount.
	for _, workspace := range m.retireWorkspaces(dir) {
		var private int
		if private, err = openRetireWorkspace(workspace); err != nil {
			break
		}
		if err = moveStagingInto(private, parent, name, moved); !errors.Is(err, writeVolumeMismatch) {
			return private, err
		}
	}
	return -1, err
}

// retireWorkspaces returns the private workspaces that can take the staging
// entry of a write whose destination directory is dir, in the order of use.
func (m *writeManager) retireWorkspaces(dir string) []string {
	return []string{m.reservationDir, siblingPath(dir, m.reservationName)}
}

// removeFallbackStaging removes the staging link that an interrupted removal
// left in a private workspace. The record of a write does not name the
// workspace that took its entry, so cleanup looks in each one.
func (m *writeManager) removeFallbackStaging(e *writeEntry) error {
	if e.identity == nil {
		return nil
	}
	if e.reservation != nil {
		// Without the reservation file, another file can have the identity.
		owned, err := e.ownsStaging()
		if err != nil || !owned {
			return err
		}
	}
	dir, _ := splitTarget(e.tmp)
	for _, workspace := range m.retireWorkspaces(dir) {
		root, _, err := openWriteWorkspace(workspace, false)
		if isAbsentError(err) || errors.Is(err, errWriteWorkspaceRejected) {
			continue
		}
		if err != nil {
			return err
		}
		root.Close()
		if err := removeRetiredStaging(pathReservation(workspace), *e.identity); err != nil {
			return err
		}
	}
	return nil
}

// moveStagingInto closes private when the move fails.
func moveStagingInto(private, parent int, name, moved string) error {
	beforeStagingMove()
	err := unix.Renameat(parent, name, private, moved)
	if err != nil {
		unix.Close(private)
	}
	return err
}

func openRetireWorkspace(path string) (int, error) {
	root, _, err := openWriteWorkspace(path, true)
	if err != nil {
		return -1, err
	}
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		return -1, err
	}
	defer f.Close()
	return unix.FcntlInt(f.Fd(), unix.F_DUPFD_CLOEXEC, 0)
}

// restoreStagingEntry moves an entry back to its name without overwriting
// anything.
func restoreStagingEntry(from int, moved string, to int, name string) error {
	err := renameNoReplaceAt(from, moved, to, name)
	if err == nil || errors.Is(err, unix.EEXIST) {
		return err
	}
	// Some file systems reject the flag. A hard link also never overwrites,
	// but it cannot restore a directory.
	if unix.Linkat(from, moved, to, name, 0) != nil {
		return err
	}
	return unix.Unlinkat(from, moved, 0)
}

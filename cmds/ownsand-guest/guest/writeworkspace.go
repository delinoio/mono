// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// errWriteWorkspaceRejected reports that the workspace was inspected and is
// not the private directory its record names: it is not a directory, its
// identity changed, or its owner, mode or ACL is wrong. It wraps
// fs.ErrPermission for callers that already classify that error. Inspection
// failures such as a raw EACCES or EIO do not carry it, because they say
// nothing about the workspace and a later retry may succeed.
var errWriteWorkspaceRejected = fmt.Errorf("write workspace rejected: %w", fs.ErrPermission)

// lstatWriteWorkspace lets tests inject an inspection error that says nothing
// about the workspace, such as a transient EACCES.
var lstatWriteWorkspace = os.Lstat

// openWriteWorkspace pins the directory used for acquisition and verifies
// that only the helper's account can add or replace entries in it. It restores
// the owner access of an existing private workspace first, for acquisition and
// for cleanup alike: a write to another volume cleans up its first attempt in
// both workspaces before it acquires the one in the destination directory.
func openWriteWorkspace(path string, create bool) (*os.Root, fileIdentity, error) {
	info, err := lstatWriteWorkspace(path)
	if create && errors.Is(err, fs.ErrNotExist) {
		if err := mkdirWriteReservation(path); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fileIdentity{}, err
		}
		info, err = lstatWriteWorkspace(path)
	}
	if err != nil {
		return nil, fileIdentity{}, err
	}
	if !info.IsDir() {
		return nil, fileIdentity{}, errWriteWorkspaceRejected
	}
	if err := restoreWriteWorkspaceAccess(path, info); err != nil {
		return nil, fileIdentity{}, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fileIdentity{}, err
	}
	id, err := verifyWriteWorkspace(root)
	if err == nil {
		var same bool
		same, err = checkWriteIdentity(path, id)
		if err == nil && !same {
			err = errWriteWorkspaceRejected
		}
	}
	if err != nil {
		root.Close()
		return nil, fileIdentity{}, err
	}
	return root, id, nil
}

func verifyWriteWorkspace(root *os.Root) (fileIdentity, error) {
	f, err := root.Open(".")
	if err != nil {
		return fileIdentity{}, err
	}
	defer f.Close()
	if err := checkWriteWorkspaceAccess(f); err != nil {
		return fileIdentity{}, err
	}
	return identityOfFile(f)
}

// removeAcquisition has no identity for the child yet. Its intent recorded
// an unused name inside a private workspace that still matches its identity.
// Only remove an empty directory at that name. The removal itself proves that
// the directory is empty, so the helper never reads it: a helper that stopped
// before it set the mode leaves what the umask allowed, and a mask such as
// 0400 leaves a directory that its owner cannot read.
//
// Cleanup retires the record only when the workspace is conclusively gone
// (absent, including a parent that became a non-directory) or verifiably not
// the recorded workspace. Any other inspection error is returned so the
// record stays and the next sweep retries.
func (r *writeReservation) removeAcquisition() error {
	path, name := splitTarget(r.Dir)
	path = strings.TrimRight(path, string(os.PathSeparator))
	root, id, err := openWriteWorkspace(path, false)
	if isAbsentError(err) || errors.Is(err, errWriteWorkspaceRejected) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if id != *r.Workspace {
		return nil
	}
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return err
	}
	err = root.Remove(name)
	// A directory that is not empty matches fs.ErrExist. It stays with its
	// content, which the helper did not create.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrExist) {
		return nil
	}
	return err
}

// validWriteWorkspace rejects records that point outside one of the helper's
// workspaces, even if the path has the expected reservation name and owner.
func (m *writeManager) validWriteWorkspace(rec writeRecord) bool {
	r := rec.Reservation
	if r == nil || r.Workspace == nil {
		return false
	}
	_, name := splitTarget(r.Dir)
	parent, _ := splitTarget(rec.TmpPath)
	return r.Dir == siblingPath(m.reservationDir, name) ||
		r.Dir == siblingPath(siblingPath(parent, m.reservationName), name)
}

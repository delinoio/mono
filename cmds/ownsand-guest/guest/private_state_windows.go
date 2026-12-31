// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	inspectStateEntry uint32 = windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL
	shareStateEntry          = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
)

type privateState struct {
	root windows.Handle
	path string
	user *windows.SID
	sids []*windows.SID
}

// PrepareServiceStateDir secures the Windows state directory and log files
// before the service can open or rotate a log. Release the returned directory
// handle after opening the log.
func PrepareServiceStateDir(dir string) (string, func(), error) {
	state, err := openPrivateState(dir)
	if err != nil {
		return "", nil, err
	}
	if err := state.prepareLogs(); err != nil {
		state.close()
		return "", nil, err
	}
	if err := state.allowChildRenames(); err != nil {
		state.close()
		return "", nil, err
	}
	return state.path, state.close, nil
}

func lockStateDir(dir string) (*stateLock, error) {
	state, err := openPrivateState(dir)
	if err != nil {
		return nil, err
	}
	lock, err := state.lock()
	if err != nil {
		state.close()
		return nil, err
	}
	lock.closeDir = state.close
	for _, name := range []string{"reads", readIDDirName, "writes", "write-publications", execAdmissionDir, "write-reservations"} {
		kind := stateTree
		switch name {
		case "reads":
			kind = stateReadSnapshots
		case readIDDirName:
			kind = stateReadMarkers
		case "write-reservations":
			kind = stateReservationWorkspace
		}
		if err := state.prepareEntry(state.root, name, kind); err != nil {
			lock.release()
			return nil, fmt.Errorf("guest: secure %s: %w", name, err)
		}
	}
	if err := state.allowChildRenames(); err != nil {
		lock.release()
		return nil, err
	}
	return lock, nil
}

func (s *privateState) lock() (*stateLock, error) {
	if err := s.prepareEntry(s.root, stateLockName, stateFile); err != nil {
		return nil, fmt.Errorf("guest: secure state directory lock: %w", err)
	}
	lock, err := lockPreparedStateDir(s.path)
	if err != nil {
		return nil, err
	}
	if err := s.prepareLogs(); err != nil {
		lock.release()
		return nil, err
	}
	return lock, nil
}

func (s *privateState) prepareLogs() error {
	for _, name := range []string{"guest.log", "guest.log.1"} {
		if err := s.prepareEntry(s.root, name, stateFile); err != nil {
			return fmt.Errorf("guest: secure %s: %w", name, err)
		}
	}
	return nil
}

func openPrivateState(dir string) (*privateState, error) {
	if dir == "" {
		return nil, errors.New("guest: state directory is required")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("guest: resolve state directory: %w", pathFree(err))
	}
	state, err := newPrivateState()
	if err != nil {
		return nil, fmt.Errorf("guest: identify state directory accounts: %w", err)
	}
	name, err := windows.UTF16PtrFromString(extendedPath(dir))
	if err != nil {
		return nil, fmt.Errorf("guest: name state directory: %w", err)
	}
	descriptor, err := state.descriptor("P", "OICI")
	if err != nil {
		return nil, fmt.Errorf("guest: build state directory ACL: %w", err)
	}
	if err := state.openRoot(dir, name, descriptor); err != nil {
		return nil, fmt.Errorf("guest: open state directory: %w", err)
	}
	if err := state.prepareRoot(dir, descriptor); err != nil {
		state.close()
		return nil, fmt.Errorf("guest: secure state directory: %w", err)
	}
	return state, nil
}

func newPrivateState() (*privateState, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, err
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, err
	}
	s := &privateState{user: user.User.Sid, sids: []*windows.SID{system, admins}}
	if !s.trusts(s.user) {
		s.sids = append(s.sids, s.user)
	}
	return s, nil
}

func (s *privateState) trusts(owner *windows.SID) bool {
	for _, sid := range s.sids {
		if owner != nil && owner.Equals(sid) {
			return true
		}
	}
	return false
}

func (s *privateState) descriptor(control, inheritance string) (*windows.SECURITY_DESCRIPTOR, error) {
	sddl := "D:" + control
	for _, sid := range s.sids {
		sddl += "(A;" + inheritance + ";FA;;;" + sid.String() + ")"
	}
	return windows.SecurityDescriptorFromString(sddl)
}

func (s *privateState) openRoot(dir string, name *uint16, descriptor *windows.SECURITY_DESCRIPTOR) error {
	open := func() (windows.Handle, error) {
		return windows.CreateFile(name, inspectStateEntry|windows.FILE_LIST_DIRECTORY|windows.WRITE_DAC, windows.FILE_SHARE_READ, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	}
	h, err := open()
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return pathFree(err)
		}
		attrs := windows.SecurityAttributes{
			Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			SecurityDescriptor: descriptor,
		}
		if err := windows.CreateDirectory(name, &attrs); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		h, err = open()
	}
	s.root = h
	return err
}

func (s *privateState) close() { _ = windows.CloseHandle(s.root) }

func (s *privateState) allowChildRenames() error {
	if err := s.reopenSharedRoot(); err != nil {
		return fmt.Errorf("guest: reopen private state directory: %w", err)
	}
	return nil
}

func (s *privateState) reopenSharedRoot() error {
	// Deny open writers while the legacy ACLs are being repaired. Once the
	// state is private, share writes so Windows can reopen the parent for
	// log rotation and other child renames. Keep the root pinned against
	// deletion across the handoff to the shared handle.
	name, err := windows.UTF16PtrFromString(extendedPath(s.path))
	if err != nil {
		return err
	}
	shared, err := windows.CreateFile(name, inspectStateEntry|windows.FILE_LIST_DIRECTORY, shareStateEntry, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	var before, current windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(s.root, &before)
	if err == nil {
		err = windows.GetFileInformationByHandle(shared, &current)
	}
	if err == nil && !sameStateEntry(before, current) {
		err = errors.New("state directory changed during reopen")
	}
	if err != nil {
		windows.CloseHandle(shared)
		return err
	}
	s.close()
	s.root = shared
	return nil
}

func (s *privateState) prepareRoot(dir string, descriptor *windows.SECURITY_DESCRIPTOR) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(s.root, &info); err != nil {
		return err
	}
	if isStateReparsePoint(info) {
		return errors.New("state directory is a reparse point")
	}
	if !isStateDirectory(info) {
		return windows.ERROR_PATH_NOT_FOUND
	}
	// VOLUME_NAME_NONE yields the path below the volume. A root is a single separator.
	const volumeNameNone = 4
	var volumePath [4]uint16
	n, err := windows.GetFinalPathNameByHandle(s.root, &volumePath[0], uint32(len(volumePath)), volumeNameNone)
	if err != nil {
		return err
	}
	if n == 1 && volumePath[0] == '\\' {
		return errors.New("state directory is a volume root")
	}
	owner, err := stateEntryOwner(s.root)
	if err != nil {
		return err
	}
	if !s.trusts(owner) {
		return errors.New("state directory has an untrusted owner")
	}
	// Keep the path spelling used by existing reservation records, while
	// verifying that the resolved path still names the pinned directory.
	s.path, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return pathFree(err)
	}
	id, err := identityOfPath(s.path)
	if err != nil {
		return pathFree(err)
	}
	if id.Device != uint64(info.VolumeSerialNumber) || id.Index != uint64(info.FileIndexHigh)<<32|uint64(info.FileIndexLow) {
		return errors.New("state directory changed during resolution")
	}
	return setStateDACL(s.root, descriptor)
}

type stateEntryKind uint8

const (
	stateFile stateEntryKind = iota
	stateTree
	stateReservationWorkspace
	stateReadSnapshots
	stateSnapshotRoot
	stateSnapshotEntry
	stateReadMarkers
)

func (kind stateEntryKind) child(name string) stateEntryKind {
	switch kind {
	case stateReadSnapshots:
		if strings.HasPrefix(name, snapshotDirPrefix) {
			return stateSnapshotRoot
		}
	case stateSnapshotRoot, stateSnapshotEntry:
		return stateSnapshotEntry
	case stateReadMarkers:
		return stateReadMarkers
	}
	return stateTree
}

func (s *privateState) prepareEntry(parent windows.Handle, name string, kind stateEntryKind) error {
	h, info, err := openStateChild(parent, name, inspectStateEntry, shareStateEntry)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		// An entry whose owner cannot be inspected may still be trusted.
		// Keep it and stop before recovery can consume it.
		return fmt.Errorf("inspect state entry: %w", err)
	}
	reject := isStateReparsePoint(info) || (!isStateDirectory(info) && info.NumberOfLinks != 1)
	if !reject {
		owner, err := stateEntryOwner(h)
		if err != nil {
			windows.CloseHandle(h)
			return fmt.Errorf("inspect state entry owner: %w", err)
		}
		reject = !s.trusts(owner)
	}
	if reject {
		windows.CloseHandle(h)
		err := removeStateChild(parent, name, &info)
		if kind == stateSnapshotEntry && isStateReparsePoint(info) && errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			// Leave a held link for clearReadRoot's obsolete snapshot cleanup.
			// That cleanup never opens the target, and the new helper creates
			// a fresh snapshot directory outside the retained tree.
			return nil
		}
		return err
	}
	defer windows.CloseHandle(h)

	if kind == stateReservationWorkspace {
		if !isStateDirectory(info) {
			return errWriteWorkspaceRejected
		}
		// The workspace already grants access only to the helper. Its seeds
		// share their ACL with staging files outside the workspace.
		return checkWriteWorkspaceHandleAccess(h, s.user)
	}
	return s.repairStateChild(parent, name, kind, h, info)
}

func (s *privateState) repairStateChild(parent windows.Handle, name string, kind stateEntryKind, h windows.Handle, info windows.ByHandleFileInformation) error {
	inheritance := "ID"
	if isStateDirectory(info) {
		inheritance = "OICIID"
	}
	descriptor, err := s.descriptor("AI", inheritance)
	if err != nil {
		return err
	}
	matches, err := stateDACLMatches(h, descriptor)
	if err != nil || (matches && (kind == stateFile || !isStateDirectory(info))) {
		return err
	}
	access := inspectStateEntry | windows.WRITE_DAC
	if kind != stateReadMarkers || isStateDirectory(info) {
		// Data access enforces sharing and lets us enumerate directories.
		access |= windows.FILE_READ_DATA
	}
	// Startup only needs marker metadata. Recheck the identity and owner
	// before repair because a metadata-only handle does not pin the name.
	target, current, err := openStateChild(parent, name, access, windows.FILE_SHARE_READ)
	if kind == stateSnapshotEntry && !isStateDirectory(info) && errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		// An earlier snapshot worker can still be writing this file. Keep
		// the name pinned against deletion and repair its ACL before the
		// obsolete snapshot cleanup decides whether the file can be removed.
		target, current, err = openStateChild(parent, name, access, shareStateEntry)
	}
	if err != nil {
		return err
	}
	err = s.repairStateACL(target, info, current, descriptor, matches)
	if err != nil || !isStateDirectory(info) || kind == stateFile {
		windows.CloseHandle(target)
		return err
	}
	f := os.NewFile(uintptr(target), name)
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return pathFree(err)
	}
	for _, child := range names {
		if err := s.prepareEntry(target, child, kind.child(child)); err != nil {
			return err
		}
	}
	return nil
}

func (s *privateState) repairStateACL(target windows.Handle, before, current windows.ByHandleFileInformation, descriptor *windows.SECURITY_DESCRIPTOR, matches bool) error {
	if !sameStateEntry(before, current) || (!isStateDirectory(current) && current.NumberOfLinks != 1) {
		return errors.New("state entry changed during ACL repair")
	}
	owner, err := stateEntryOwner(target)
	if err != nil {
		return err
	}
	if !s.trusts(owner) {
		return errors.New("state entry owner changed during ACL repair")
	}
	if matches {
		return nil
	}
	if err := descriptor.SetControl(windows.SE_DACL_AUTO_INHERIT_REQ, windows.SE_DACL_AUTO_INHERIT_REQ); err != nil {
		return err
	}
	return setStateDACL(target, descriptor)
}

func openStateChild(parent windows.Handle, name string, access, share uint32) (windows.Handle, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `\/:`) {
		return 0, info, errors.New("invalid state entry name")
	}
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, info, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: objectName, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	options := uint32(windows.FILE_OPEN_REPARSE_POINT)
	if access&windows.FILE_READ_DATA != 0 {
		access |= windows.SYNCHRONIZE
		options |= windows.FILE_SYNCHRONOUS_IO_NONALERT
	}
	var h windows.Handle
	err = windows.NtCreateFile(&h, access, &attrs, &windows.IO_STATUS_BLOCK{}, nil, 0, share, windows.FILE_OPEN, options, 0, 0)
	if err != nil {
		var status windows.NTStatus
		if errors.As(err, &status) {
			err = status.Errno()
		}
		return 0, info, err
	}
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return 0, info, err
	}
	return h, info, nil
}

func sameStateEntry(a, b windows.ByHandleFileInformation) bool {
	const kind = windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_REPARSE_POINT
	return a.VolumeSerialNumber == b.VolumeSerialNumber && a.FileIndexHigh == b.FileIndexHigh &&
		a.FileIndexLow == b.FileIndexLow && a.FileAttributes&kind == b.FileAttributes&kind
}

func isStateDirectory(info windows.ByHandleFileInformation) bool {
	return info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
}

func isStateReparsePoint(info windows.ByHandleFileInformation) bool {
	return info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func stateEntryOwner(h windows.Handle) (*windows.SID, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	owner, _, err := sd.Owner()
	return owner, err
}

func removeStateChild(parent windows.Handle, name string, expected *windows.ByHandleFileInformation) error {
	h, info, err := openStateChild(parent, name, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	if expected != nil && !sameStateEntry(*expected, info) {
		return errors.New("state entry changed before removal")
	}
	if isStateDirectory(info) && !isStateReparsePoint(info) {
		if err := removeStateChildContents(parent, name, info); err != nil {
			return err
		}
	}
	// Unlink only this name, including for read-only hard links. Clearing
	// attributes before deletion would also change the other names.
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
}

func removeStateChildContents(parent windows.Handle, name string, expected windows.ByHandleFileInformation) error {
	// The caller already holds DELETE access. Share it while enumerating
	// the verified directory so we can remove the contents first.
	h, info, err := openStateChild(parent, name, windows.FILE_LIST_DIRECTORY|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), name)
	defer f.Close()
	if !sameStateEntry(expected, info) {
		return errors.New("state directory changed before removal")
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		return pathFree(err)
	}
	for _, child := range names {
		if err := removeStateChild(h, child, nil); err != nil {
			return err
		}
	}
	return nil
}

func setStateDACL(h windows.Handle, sd *windows.SECURITY_DESCRIPTOR) error {
	// SetSecurityInfo propagates directory ACLs before the children can be
	// checked. SetKernelObjectSecurity changes only the inspected object so
	// unrelated files and targets of rejected links keep their descriptors.
	return windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, sd)
}

func stateDACLMatches(h windows.Handle, expected *windows.SECURITY_DESCRIPTOR) (bool, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	defer runtime.KeepAlive(sd)
	defer runtime.KeepAlive(expected)
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED != 0 {
		return false, err
	}
	acl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	want, _, err := expected.DACL()
	if err != nil || acl == nil || acl.AceCount != want.AceCount {
		return false, err
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var actual, entry *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &actual); err != nil {
			return false, err
		}
		if err := windows.GetAce(want, i, &entry); err != nil {
			return false, err
		}
		if actual.Header != entry.Header || actual.Mask != entry.Mask ||
			!(*windows.SID)(unsafe.Pointer(&actual.SidStart)).Equals((*windows.SID)(unsafe.Pointer(&entry.SidStart))) {
			return false, nil
		}
	}
	return true, nil
}

// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package ownsandcmd

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// macOS keeps the extended access control list (ACL) of a file apart from its
// mode bits. The C library reads and writes it through acl(3), which needs
// cgo, and the release builds use CGO_ENABLED=0. The CLI therefore moves the
// kernel's kauth_filesec structure with the ATTR_CMN_EXTENDED_SECURITY
// attribute of getattrlist(2) and setattrlist(2). The structure is a magic
// number, an owner and a group UUID that the kernel ignores here, the entry
// count, the ACL flags and one record for each entry, in host byte order
// (bsd/sys/kauth.h in XNU). The CLI copies it as it is, so the order, rights
// and flags of the entries do not change.
const (
	filesecMagic      = 0x012cc16d          // KAUTH_FILESEC_MAGIC
	filesecHeaderSize = 4 + 16 + 16 + 4 + 4 // magic, owner, group, count, flags
	filesecEntrySize  = 16 + 4 + 4          // UUID, flags, rights
	filesecNoACL      = ^uint32(0)          // KAUTH_FILESEC_NOACL
	filesecMaxEntries = 128                 // KAUTH_ACL_MAX_ENTRIES
	attrReferenceSize = 8                   // int32 offset, uint32 length
	attrReturnedSize  = 4 + 5*4             // total length, attribute_set_t
	filesecMaxSize    = filesecHeaderSize + filesecMaxEntries*filesecEntrySize
)

// The ACL calls are variables so that tests can force a failure of each step.
var (
	// getDownloadACL returns the kauth_filesec of path, or nil when the file
	// is confirmed to have no ACL.
	getDownloadACL = func(path string) ([]byte, error) {
		p, err := unix.BytePtrFromString(path)
		if err != nil {
			return nil, err
		}
		list := unix.Attrlist{
			Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
			Commonattr:  unix.ATTR_CMN_RETURNED_ATTRS | unix.ATTR_CMN_EXTENDED_SECURITY,
		}
		buf := make([]byte, attrReturnedSize+attrReferenceSize+filesecMaxSize)
		// x/sys has no Getattrlist wrapper.
		if _, _, errno := unix.Syscall6(unix.SYS_GETATTRLIST,
			uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&list)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
			unix.FSOPT_REPORT_FULLSIZE, 0); errno != 0 {
			return nil, errno
		}
		return parseFilesecAttribute(buf)
	}
	setDownloadACL = func(f *os.File, filesec []byte) error {
		list, buf := filesecAttribute(filesec)
		// x/sys only wraps the path form, setattrlist. The descriptor form
		// changes the staging file that the CLI created, whatever its name
		// refers to by now.
		if _, _, errno := unix.Syscall6(unix.SYS_FSETATTRLIST,
			f.Fd(), uintptr(unsafe.Pointer(&list)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0); errno != 0 {
			return errno
		}
		return nil
	}
	removeDownloadACL = func(f *os.File) error {
		return setDownloadACL(f, emptyFilesec())
	}
)

// parseFilesecAttribute reads the answer of getattrlist for
// ATTR_CMN_RETURNED_ATTRS and ATTR_CMN_EXTENDED_SECURITY. A file without an
// ACL, also one on a filesystem that stores none, does not return the second
// attribute. An answer that does not have the expected layout is an error and
// never means that the file has no ACL.
func parseFilesecAttribute(buf []byte) ([]byte, error) {
	order := binary.NativeEndian
	malformed := errors.New("unexpected access control list data from the system")
	if len(buf) < attrReturnedSize {
		return nil, malformed
	}
	total := int(order.Uint32(buf))
	if total < attrReturnedSize || total > len(buf) {
		return nil, malformed
	}
	if order.Uint32(buf[4:])&unix.ATTR_CMN_EXTENDED_SECURITY == 0 {
		return nil, nil
	}
	if total < attrReturnedSize+attrReferenceSize {
		return nil, malformed
	}
	// The offset of an attribute reference starts at the reference itself.
	start := attrReturnedSize + int(int32(order.Uint32(buf[attrReturnedSize:])))
	length := int(order.Uint32(buf[attrReturnedSize+4:]))
	if length == 0 {
		return nil, nil
	}
	if start < attrReturnedSize+attrReferenceSize || length < filesecHeaderSize || start > total-length {
		return nil, malformed
	}
	filesec := buf[start : start+length]
	if order.Uint32(filesec) != filesecMagic {
		return nil, malformed
	}
	count := order.Uint32(filesec[36:])
	if count == filesecNoACL {
		return nil, nil
	}
	if count > filesecMaxEntries || length != filesecHeaderSize+int(count)*filesecEntrySize {
		return nil, malformed
	}
	return filesec, nil
}

// emptyFilesec is the kauth_filesec that removes the ACL of a file.
func emptyFilesec() []byte {
	filesec := make([]byte, filesecHeaderSize)
	binary.NativeEndian.PutUint32(filesec, filesecMagic)
	binary.NativeEndian.PutUint32(filesec[36:], filesecNoACL)
	return filesec
}

// filesecAttribute builds the setattrlist arguments that store filesec: an
// attribute reference and the data that it points to.
func filesecAttribute(filesec []byte) (unix.Attrlist, []byte) {
	list := unix.Attrlist{
		Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
		Commonattr:  unix.ATTR_CMN_EXTENDED_SECURITY,
	}
	buf := binary.NativeEndian.AppendUint32(nil, attrReferenceSize)
	buf = binary.NativeEndian.AppendUint32(buf, uint32(len(filesec)))
	return list, append(buf, filesec...)
}

// aclUnsupported reports whether err means that the filesystem cannot store
// an ACL, so that there is none to remove.
func aclUnsupported(err error) bool {
	return errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP)
}

// preserveDownloadAccess gives the staging file f the extended ACL of the
// existing destination. The rename publishes the metadata of the staging
// file, so without this call a successful download would drop the entries of
// the replaced file, including the ones that deny access.
//
// A destination that has no ACL is not an error. In that case the call removes
// the ACL that the staging file inherited from its directory, because the
// replaced file did not have those entries.
//
// The call runs after preserveDownloadGroup and before the CLI writes any
// content. The ACL does not affect the writes through the open descriptor or
// the later Chmod: the owner of a file can always change it. On an error the
// caller removes the staging file, so the destination stays as it was.
func preserveDownloadAccess(f *os.File, destination string) error {
	acl, err := getDownloadACL(destination)
	if err != nil {
		return fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	if acl == nil {
		if err := removeDownloadACL(f); err != nil && !aclUnsupported(err) {
			return fmt.Errorf("remove the inherited access control list of the temporary file: %w", err)
		}
		return nil
	}
	if err := setDownloadACL(f, acl); err != nil {
		return fmt.Errorf("apply the access control list of %s to the temporary file: %w", destination, err)
	}
	return nil
}

// removeStagingFile removes the staging file of a download that the CLI does
// not publish. An ACL entry that denies delete, copied from the destination or
// inherited from the directory, also stops this removal. The CLI created the
// file and therefore owns it, and an owner can always change the ACL, so it
// clears the ACL and tries again. A failure is ignored, because the caller
// already reports the error that ended the download.
func removeStagingFile(name string) {
	if err := os.Remove(name); !errors.Is(err, os.ErrPermission) {
		return
	}
	list, buf := filesecAttribute(emptyFilesec())
	if err := unix.Setattrlist(name, &list, buf, unix.FSOPT_NOFOLLOW); err != nil {
		return
	}
	_ = os.Remove(name)
}

// SPDX-License-Identifier: Apache-2.0

//go:build linux

package ownsandcmd

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// posixACLAccessXattr is the extended attribute that holds the POSIX access
// ACL of a file on Linux. The kernel keeps the owner, mask and other entries
// of the ACL in sync with the mode bits of the file.
const posixACLAccessXattr = "system.posix_acl_access"

// The extended attribute calls are variables so that tests can force a
// failure of each step.
var (
	getDownloadACL = func(path string) ([]byte, error) {
		for {
			size, err := unix.Getxattr(path, posixACLAccessXattr, nil)
			if err != nil {
				return nil, err
			}
			buf := make([]byte, size)
			n, err := unix.Getxattr(path, posixACLAccessXattr, buf)
			if errors.Is(err, unix.ERANGE) {
				// Another process grew the ACL between the two calls.
				continue
			}
			if err != nil {
				return nil, err
			}
			return buf[:n], nil
		}
	}
	setDownloadACL = func(f *os.File, acl []byte) error {
		return unix.Fsetxattr(int(f.Fd()), posixACLAccessXattr, acl, 0)
	}
	removeDownloadACL = func(f *os.File) error {
		return unix.Fremovexattr(int(f.Fd()), posixACLAccessXattr)
	}
)

// aclAbsent reports whether err means that the file has no access ACL or
// that its filesystem cannot store one. Neither case is a failure.
func aclAbsent(err error) bool {
	return errors.Is(err, unix.ENODATA) || errors.Is(err, unix.EOPNOTSUPP)
}

// preserveDownloadAccess gives the staging file f the POSIX access ACL of the
// existing destination. The rename publishes the metadata of the staging
// file, so without this call a successful download would drop the named user
// and group entries of the replaced file and could take away the access of
// the users that they list.
//
// A destination without an access ACL, or on a filesystem that stores none,
// is not an error. In that case the call removes the access ACL that the
// staging file inherited from the default ACL of its directory, because the
// replaced file did not grant that access.
//
// The call runs after preserveDownloadGroup and before the CLI writes any
// content and before the caller sets the exact mode bits. Setting an ACL
// changes the group bits of the mode to the mask entry, and the Chmod that
// follows sets the mask back to the permission bits of the destination. On
// an error the caller removes the staging file, so the destination stays as
// it was.
func preserveDownloadAccess(f *os.File, destination string) error {
	acl, err := getDownloadACL(destination)
	if aclAbsent(err) {
		if err := removeDownloadACL(f); err != nil && !aclAbsent(err) {
			return fmt.Errorf("remove the inherited access control list of the temporary file: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	if err := setDownloadACL(f, acl); err != nil {
		return fmt.Errorf("apply the access control list of %s to the temporary file: %w", destination, err)
	}
	return nil
}

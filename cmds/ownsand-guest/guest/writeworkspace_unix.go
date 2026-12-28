// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"os"
	"syscall"
)

// inspectWriteWorkspaceACL lets tests simulate a failed ACL lookup after the
// workspace's owner and mode have been verified.
var inspectWriteWorkspaceACL = verifyWriteReservationACL

func checkWriteWorkspaceAccess(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || st.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o077 != 0 {
		return errWriteWorkspaceRejected
	}
	err = inspectWriteWorkspaceACL(int(f.Fd()))
	if errors.Is(err, errUnverifiedStaging) {
		return errWriteWorkspaceRejected
	}
	return err
}

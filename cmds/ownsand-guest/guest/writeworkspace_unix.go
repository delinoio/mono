// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"io/fs"
	"os"
	"syscall"
)

func checkWriteWorkspaceAccess(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || st.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o077 != 0 {
		return fs.ErrPermission
	}
	return verifyWriteReservationACL(int(f.Fd()))
}

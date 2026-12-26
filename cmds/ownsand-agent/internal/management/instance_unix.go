// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package management

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// Claim excludes a second system service even with a different state root.
// Non-privileged interactive commands cannot run a system service.
func Claim() (io.Closer, error) {
	if os.Geteuid() != 0 {
		return nil, nil
	}
	return claimLock("/var/run/ownsand-agent.lock")
}

func claimLock(path string) (io.Closer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	// Do not unlink: the inode is the common point of exclusion across
	// successive starts, including after a crash.
	return f, nil
}

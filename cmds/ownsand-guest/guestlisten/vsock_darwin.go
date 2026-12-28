// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import "golang.org/x/sys/unix"

// socketCloexec creates a vsock stream socket. macOS has no SOCK_CLOEXEC, so
// the socket is marked close-on-exec under syscall.ForkLock (see
// createCloexec).
func socketCloexec() (int, error) {
	return createCloexec(func() (int, error) {
		return unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0)
	}, setCloseOnExec)
}

// acceptNonblockOS accepts a connection. macOS has no accept4, so the
// connection is marked close-on-exec under syscall.ForkLock right after the
// accept (see createCloexec) and made non-blocking after the lock is
// released. The listener must be non-blocking, because the lock is held for
// reading during the accept.
func acceptNonblockOS(fd int) (int, unix.Sockaddr, error) {
	var sa unix.Sockaddr
	nfd, err := createCloexec(func() (int, error) {
		nfd, peer, err := unix.Accept(fd)
		sa = peer
		return nfd, err
	}, setCloseOnExec)
	if err != nil {
		return -1, nil, err
	}
	if err := unix.SetNonblock(nfd, true); err != nil {
		unix.Close(nfd)
		return -1, nil, err
	}
	return nfd, sa, nil
}

// admitVsockPeer reports whether the peer with this CID can connect. The
// helper serves only the host, whose CID is VMADDR_CID_HOST on the
// Virtualization.framework virtio socket. XNU also lets a guest process
// connect to the guest's own CID and delivers that connection locally, so
// such a peer must not pass. It is a variable so that a test can carry data
// over another transport.
var admitVsockPeer = func(cid uint32) bool { return cid == unix.VMADDR_CID_HOST }

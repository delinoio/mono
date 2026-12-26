// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import "golang.org/x/sys/unix"

// admitVsockPeer reports whether the peer with this CID can connect. The
// helper serves only the host, whose CID is VMADDR_CID_HOST on every Linux
// guest transport: virtio sockets (Firecracker and Virtualization.framework)
// and Hyper-V sockets. A guest-local client arrives through the loopback
// transport with VMADDR_CID_LOCAL. It is a variable so that a test can carry
// data over the loopback transport.
var admitVsockPeer = func(cid uint32) bool { return cid == unix.VMADDR_CID_HOST }

// socketCloexec creates a vsock stream socket that is close-on-exec from its
// creation, so no lock is needed.
func socketCloexec() (int, error) {
	return unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
}

// acceptNonblockOS accepts a connection that is close-on-exec and
// non-blocking from its creation.
func acceptNonblockOS(fd int) (int, unix.Sockaddr, error) {
	return unix.Accept4(fd, unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC)
}

// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"errors"
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// admitVsockPeer reports whether the peer with this CID can connect. The
// helper serves only the host, whose CID is VMADDR_CID_HOST on every Linux
// guest transport: virtio sockets (Firecracker and Virtualization.framework)
// and Hyper-V sockets. A guest-local client arrives through the loopback
// transport with VMADDR_CID_LOCAL. It is a variable so that a test can carry
// data over the loopback transport.
var admitVsockPeer = func(cid uint32) bool { return cid == unix.VMADDR_CID_HOST }

// ListenVsockFile binds a vsock port for init to keep open and pass to its
// helper children. If prepare is set, it must succeed before the socket
// starts listening. The caller owns the returned file.
func ListenVsockFile(port uint32, prepare func() error) (*os.File, error) {
	fd, err := bindVsock(port)
	if err != nil {
		return nil, err
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			unix.Close(fd)
			return nil, err
		}
	}
	if err := startVsockListener(fd); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "vsock-listener"), nil
}

// InheritVsock takes ownership of a listener descriptor passed by init.
func InheritVsock(fd int, port uint32) (net.Listener, error) {
	if err := prepareInheritedVsock(fd, port); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("guestlisten: inherited vsock listener: %w", err)
	}
	return newVsockListener(fd, port)
}

func prepareInheritedVsock(fd int, port uint32) error {
	// ExtraFiles clears close-on-exec in the child. Restore it before the
	// helper can launch sandbox commands.
	if err := setCloseOnExec(fd); err != nil {
		return fmt.Errorf("mark close-on-exec: %w", err)
	}
	addr, err := unix.Getsockname(fd)
	if err != nil {
		return err
	}
	if vm, ok := addr.(*unix.SockaddrVM); !ok || vm.Port != port {
		return errors.New("expected a vsock socket on the configured port")
	}
	socketType, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil {
		return err
	}
	listening, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
	if err != nil {
		return err
	}
	if socketType != unix.SOCK_STREAM || listening != 1 {
		return errors.New("expected a listening vsock stream socket")
	}
	return unix.SetNonblock(fd, true)
}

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

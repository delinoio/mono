// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guestlisten

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// VsockAddr is the address of a vsock endpoint.
type VsockAddr struct {
	CID  uint32
	Port uint32
}

func (a *VsockAddr) Network() string { return "vsock" }
func (a *VsockAddr) String() string {
	return strconv.FormatUint(uint64(a.CID), 10) + ":" + strconv.FormatUint(uint64(a.Port), 10)
}

type vsockListener struct {
	file *os.File
	raw  syscall.RawConn
	addr *VsockAddr
	once sync.Once
	// rejected receives the CID of every peer that Accept rejects. It is set
	// before the first Accept and can be nil.
	rejected func(peerCID uint32)
}

func (l *vsockListener) reportRejectedPeers(report func(peerCID uint32)) { l.rejected = report }

// setCloseOnExec marks fd close-on-exec. It is a variable so that tests can
// inject a failure.
var setCloseOnExec = func(fd int) error {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC)
	return err
}

// acceptNonblock accepts one connection on the non-blocking listener fd and
// returns it non-blocking and close-on-exec. It is a variable so that tests
// can inject accept results; the default is the per-OS acceptNonblockOS.
var acceptNonblock = acceptNonblockOS

// createCloexec runs create, which makes a new file descriptor, and marks the
// descriptor close-on-exec while it holds syscall.ForkLock for reading.
//
// macOS has no SOCK_CLOEXEC and no accept4, so the descriptor is created
// first and marked afterwards. Without the lock, an os/exec fork between the
// two steps copies the descriptor into the child. os/exec takes ForkLock for
// writing around fork, so holding it for reading makes creation and marking
// atomic with respect to every fork of this process. When the mark fails, the
// descriptor is closed and the error is returned.
//
// create must not block: a reader that waits holds off every pending fork.
// Callers pass a non-blocking listener, so accept returns EAGAIN at once.
func createCloexec(create func() (int, error), mark func(int) error) (int, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	fd, err := create()
	if err != nil {
		return -1, err
	}
	if err := mark(fd); err != nil {
		unix.Close(fd)
		return -1, fmt.Errorf("guestlisten: mark close-on-exec: %w", err)
	}
	return fd, nil
}

// bindVsock creates and binds a non-blocking, close-on-exec socket.
func bindVsock(port uint32) (int, error) {
	fd, err := socketCloexec()
	if err != nil {
		return -1, fmt.Errorf("guestlisten: vsock socket: %w", err)
	}
	// The listener must stay non-blocking: acceptNonblock holds
	// syscall.ForkLock for reading around each accept on macOS, and a
	// blocking accept would hold it until a peer connects and stall every
	// os/exec start in the process.
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return -1, fmt.Errorf("guestlisten: vsock nonblock: %w", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_ANY, Port: port}); err != nil {
		unix.Close(fd)
		return -1, fmt.Errorf("guestlisten: vsock bind port %d: %w", port, err)
	}
	return fd, nil
}

// startVsockListener starts listening on a bound socket and closes it on error.
func startVsockListener(fd int) error {
	if err := unix.Listen(fd, 128); err != nil {
		unix.Close(fd)
		return fmt.Errorf("guestlisten: vsock listen: %w", err)
	}
	return nil
}

// listenVsock listens on port. Port vsockPortAny asks the kernel to choose a
// free port; the listener's Addr then reports the chosen port. Parse never
// produces vsockPortAny, so only tests reach that path.
func listenVsock(port uint32) (net.Listener, error) {
	fd, err := bindVsock(port)
	if err != nil {
		return nil, err
	}
	if err := startVsockListener(fd); err != nil {
		return nil, err
	}
	if port == vsockPortAny {
		bound, err := unix.Getsockname(fd)
		if err != nil {
			unix.Close(fd)
			return nil, fmt.Errorf("guestlisten: vsock getsockname: %w", err)
		}
		vm, ok := bound.(*unix.SockaddrVM)
		if !ok {
			unix.Close(fd)
			return nil, fmt.Errorf("guestlisten: vsock getsockname returned %T", bound)
		}
		port = vm.Port
	}
	return newVsockListener(fd, port)
}

// newVsockListener takes ownership of a non-blocking, close-on-exec fd.
func newVsockListener(fd int, port uint32) (net.Listener, error) {
	f := os.NewFile(uintptr(fd), "vsock-listener")
	raw, err := f.SyscallConn()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &vsockListener{file: f, raw: raw, addr: &VsockAddr{CID: unix.VMADDR_CID_ANY, Port: port}}, nil
}

// Accept waits for a connection of an admitted peer (see admitVsockPeer). It
// closes the connection of every other peer and waits for the next one, so
// that such a peer never reaches the caller.
func (l *vsockListener) Accept() (net.Conn, error) {
	for {
		nfd, remote, err := l.acceptPeer()
		if err != nil {
			return nil, err
		}
		if admitVsockPeer(remote.CID) {
			return &vsockConn{File: os.NewFile(uintptr(nfd), "vsock-conn"), local: l.addr, remote: remote}, nil
		}
		unix.Close(nfd)
		if l.rejected != nil {
			l.rejected(remote.CID)
		}
	}
}

// acceptPeer accepts one connection and returns its descriptor and peer. A
// peer without a vsock address has the CID VMADDR_CID_ANY. It follows the
// contract of the standard library's internal/poll.FD.Accept: EINTR and
// ECONNABORTED retry at once inside the same raw read callback, and only
// EAGAIN waits for readiness.
//
// EINTR reaches here on Linux guest kernels before commit 98f28d8d6e5a, where
// a non-blocking accept on an empty backlog fails with EINTR when a signal is
// pending. ECONNABORTED reaches here on macOS guests, where a queued
// connection that resets before accept makes x/sys/unix close the descriptor
// and report ECONNABORTED. Neither is terminal: http.Server.Serve treats
// ECONNABORTED as fatal, so returning it would end the helper.
func (l *vsockListener) acceptPeer() (int, *VsockAddr, error) {
	var (
		nfd       int
		peer      unix.Sockaddr
		acceptErr error
	)
	err := l.raw.Read(func(fd uintptr) bool {
		for {
			nfd, peer, acceptErr = acceptNonblock(int(fd))
			switch {
			case errors.Is(acceptErr, unix.EINTR), errors.Is(acceptErr, unix.ECONNABORTED):
				continue
			case errors.Is(acceptErr, unix.EAGAIN):
				return false
			default:
				return true
			}
		}
	})
	if err != nil {
		return -1, nil, err
	}
	if acceptErr != nil {
		return -1, nil, acceptErr
	}
	remote := &VsockAddr{CID: unix.VMADDR_CID_ANY}
	if vm, ok := peer.(*unix.SockaddrVM); ok {
		remote.CID, remote.Port = vm.CID, vm.Port
	}
	return nfd, remote, nil
}

func (l *vsockListener) Close() error {
	var err error
	l.once.Do(func() { err = l.file.Close() })
	return err
}

func (l *vsockListener) Addr() net.Addr { return l.addr }

// vsockConn is a net.Conn over a non-blocking vsock file descriptor. The
// os.File uses the runtime poller, so deadlines work.
type vsockConn struct {
	*os.File
	local, remote *VsockAddr
}

func (c *vsockConn) LocalAddr() net.Addr  { return c.local }
func (c *vsockConn) RemoteAddr() net.Addr { return c.remote }
func (c *vsockConn) SetDeadline(t time.Time) error {
	return c.File.SetDeadline(t)
}

// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/guid"
	"golang.org/x/sys/windows"
)

// This file owns the connect of a Hyper-V socket (AF_HYPERV), for the guest
// helper connection and the network tunnel. winio.Dial cannot be used for
// them: its overlapped ConnectEx waits for the native completion without a
// deadline or a way to cancel, and it keeps its socket private until the
// connect completes. A connect to a guest that does not answer would then
// outlive the caller's context and a VM exit. dialHvsock keeps the socket
// handle, so a canceled context runs CancelIoEx on the pending ConnectEx and
// the socket is closed before dialHvsock returns.
//
// The connected socket is served by hvConn, a minimal net.Conn over overlapped
// WSARecv and WSASend, because go-winio cannot adopt a connected socket.
//
// Workaround scope: this replaces winio.Dial for the Hyper-V socket dials of
// the agent (see dialGuestPort). Remove it when go-winio exposes a cancelable
// Hyper-V dial, or an adoptable socket handle, and use that instead.

const (
	afHyperV      = 34 // AF_HYPERV
	hvProtocolRaw = 1  // HV_PROTOCOL_RAW
)

// sockaddrHV is SOCKADDR_HV.
type sockaddrHV struct {
	Family    uint16
	_         uint16
	VMID      windows.GUID
	ServiceID windows.GUID
}

var procBind = windows.NewLazySystemDLL("ws2_32.dll").NewProc("bind")

// hvsockDialer connects to a Hyper-V socket address.
type hvsockDialer func(ctx context.Context, addr *winio.HvsockAddr) (net.Conn, error)

// guestEnds are the terminal conditions of a VM that end its guest dials. A
// nil channel never closes.
type guestEnds struct {
	// exited is closed when the VM exits.
	exited    <-chan struct{}
	exitedErr error
	// stopped is closed when the owner of the VM releases it.
	stopped    <-chan struct{}
	stoppedErr error
}

// err returns the error of a closed condition, or nil. It checks stopped first:
// a release also ends the VM, so both can be closed after it.
func (e guestEnds) err() error {
	select {
	case <-e.stopped:
		return e.stoppedErr
	default:
	}
	select {
	case <-e.exited:
		return e.exitedErr
	default:
	}
	return nil
}

// dialGuestPort connects to a vsock port of the VM runtimeID through a Hyper-V
// socket, which dial opens; a nil dial is dialHvsock. It returns when the
// connect completes, ctx ends, the dial timeout passes or one of ends closes.
// A connection that completes after one of these ended the dial, or whose
// result arrives when one of ends is already closed, is closed, not returned.
func dialGuestPort(ctx context.Context, runtimeID guid.GUID, port uint32, dial hvsockDialer, ends guestEnds) (net.Conn, error) {
	if dial == nil {
		dial = dialHvsock
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	go func() {
		select {
		case <-ends.exited:
			cancel()
		case <-ends.stopped:
			cancel()
		case <-ctx.Done():
		}
	}()
	conn, err := dial(ctx, &winio.HvsockAddr{VMID: runtimeID, ServiceID: winio.VsockServiceID(port)})
	// The goroutine above cancels ctx only after it observes a closed channel,
	// so ctx can still be active here when the VM already ended.
	ended := ends.err()
	if err == nil {
		if err = ctx.Err(); err != nil || ended != nil {
			conn.Close()
		}
	}
	if ended != nil {
		return nil, ended
	}
	if err != nil {
		return nil, fmt.Errorf("hcsrt: connect to guest port %d: %w", port, err)
	}
	return conn, nil
}

func hvsockOpError(op string, addr *winio.HvsockAddr, err error) error {
	return &net.OpError{Op: op, Net: "hvsock", Addr: addr, Err: err}
}

// dialHvsock connects to addr. It returns when the connect completes, ctx
// ends or the connect fails. When ctx ends first, the pending connect is
// canceled and its socket is closed before dialHvsock returns, so no native
// socket or operation outlives the call. The returned connection does not
// depend on ctx.
func dialHvsock(ctx context.Context, addr *winio.HvsockAddr) (net.Conn, error) {
	const op = "dial"
	if err := ctx.Err(); err != nil {
		return nil, hvsockOpError(op, addr, err)
	}
	s, err := windows.Socket(afHyperV, windows.SOCK_STREAM, hvProtocolRaw)
	if err != nil {
		return nil, hvsockOpError(op, addr, os.NewSyscallError("socket", err))
	}
	owned := true
	defer func() {
		if owned {
			windows.Closesocket(s)
		}
	}()
	// A best-effort measure: a child process must not inherit the socket.
	_ = windows.SetHandleInformation(s, windows.HANDLE_FLAG_INHERIT, 0)

	sa := sockaddrHV{Family: afHyperV, VMID: windows.GUID(addr.VMID), ServiceID: windows.GUID(addr.ServiceID)}
	// go-winio binds the socket to the target address before it connects.
	if r, _, e := procBind.Call(uintptr(s), uintptr(unsafe.Pointer(&sa)), unsafe.Sizeof(sa)); int32(r) != 0 {
		return nil, hvsockOpError(op, addr, os.NewSyscallError("bind", e))
	}
	connectEx, err := loadConnectEx(s)
	if err != nil {
		return nil, hvsockOpError(op, addr, os.NewSyscallError("connectex", err))
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, hvsockOpError(op, addr, os.NewSyscallError("createevent", err))
	}
	// awaitPendingConnect returns only after the operation completed, so the
	// event and the overlapped structure are free to release by then.
	defer windows.CloseHandle(event)
	o := &windows.Overlapped{HEvent: event}
	var sent uint32
	r, _, e := syscall.SyscallN(connectEx, uintptr(s), uintptr(unsafe.Pointer(&sa)), unsafe.Sizeof(sa),
		0, 0, uintptr(unsafe.Pointer(&sent)), uintptr(unsafe.Pointer(o)))
	if r == 0 && !errors.Is(e, windows.ERROR_IO_PENDING) {
		return nil, hvsockOpError(op, addr, os.NewSyscallError("connectex", e))
	}
	// Both a pending and an immediately completed connect signal the event,
	// so one wait covers them.
	err = awaitPendingConnect(ctx,
		func() { _ = windows.CancelIoEx(s, o) },
		func() error {
			var n uint32
			return windows.GetOverlappedResult(s, o, &n, true)
		})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else {
			err = os.NewSyscallError("connectex", err)
		}
		return nil, hvsockOpError(op, addr, err)
	}
	// Update the connection properties, so that shutdown can be used.
	if err := windows.Setsockopt(s, windows.SOL_SOCKET, windows.SO_UPDATE_CONNECT_CONTEXT, nil, 0); err != nil {
		return nil, hvsockOpError(op, addr, os.NewSyscallError("setsockopt", err))
	}
	conn, err := newHvConn(s, addr)
	if err != nil {
		return nil, hvsockOpError(op, addr, err)
	}
	owned = false
	return conn, nil
}

// loadConnectEx returns the address of the ConnectEx function of the provider
// of s.
func loadConnectEx(s windows.Handle) (uintptr, error) {
	guid := windows.WSAID_CONNECTEX
	var fn uintptr
	var n uint32
	err := windows.WSAIoctl(s, windows.SIO_GET_EXTENSION_FUNCTION_POINTER,
		(*byte)(unsafe.Pointer(&guid)), uint32(unsafe.Sizeof(guid)),
		(*byte)(unsafe.Pointer(&fn)), uint32(unsafe.Sizeof(fn)),
		&n, nil, 0)
	if err != nil {
		return 0, err
	}
	return fn, nil
}

// hvDirection is the state of one direction (read or write) of an hvConn.
type hvDirection struct {
	// opMu serializes the operations of the direction, which share event.
	opMu  sync.Mutex
	event windows.Handle
	// The fields below are guarded by hvConn.mu.
	deadline time.Time
	timer    *time.Timer
	// gen identifies the current deadline, so a timer of a replaced
	// deadline does nothing.
	gen uint64
	// expired is set when the deadline passed. A new deadline clears it.
	expired bool
	// cur is the pending overlapped operation, if any.
	cur *windows.Overlapped
	// curExpired is set when the deadline passes while cur is pending. It
	// belongs to that operation: a new deadline does not clear it, so the
	// canceled operation still reports a timeout.
	curExpired bool
}

// hvConn is a connected Hyper-V socket. Every operation is an overlapped
// request that waits on an event, so Close, a deadline or a canceled context
// can abort it with CancelIoEx.
type hvConn struct {
	s      windows.Handle
	remote *winio.HvsockAddr

	mu     sync.Mutex
	closed bool
	// ops counts the operations that use s; Close waits for them before it
	// closes the handles.
	ops         sync.WaitGroup
	read, write hvDirection
}

var _ net.Conn = (*hvConn)(nil)

func newHvConn(s windows.Handle, remote *winio.HvsockAddr) (*hvConn, error) {
	c := &hvConn{s: s, remote: remote}
	for _, d := range []*hvDirection{&c.read, &c.write} {
		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			c.closeEvents()
			return nil, os.NewSyscallError("createevent", err)
		}
		d.event = ev
	}
	return c, nil
}

func (c *hvConn) closeEvents() {
	for _, d := range []*hvDirection{&c.read, &c.write} {
		if d.event != 0 {
			windows.CloseHandle(d.event)
			d.event = 0
		}
	}
}

// do runs one overlapped operation of direction d. start issues it. do returns
// only after the operation completed, so a caller that pins the buffer of the
// operation can unpin it then.
func (c *hvConn) do(d *hvDirection, start func(o *windows.Overlapped) error) (uint32, error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	// The timer callback can run after the deadline passed, so check the clock
	// too.
	if d.expired || (!d.deadline.IsZero() && time.Until(d.deadline) <= 0) {
		c.mu.Unlock()
		return 0, os.ErrDeadlineExceeded
	}
	c.ops.Add(1)
	defer c.ops.Done()
	o := &windows.Overlapped{HEvent: d.event}
	d.cur, d.curExpired = o, false
	c.mu.Unlock()
	_ = windows.ResetEvent(d.event)

	err := start(o)
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		c.mu.Lock()
		d.cur = nil
		closed, expired := c.closed, d.curExpired
		c.mu.Unlock()
		// A cancellation can interrupt the submission call itself.
		return 0, hvIOError(err, closed, expired)
	}
	// A Close or a deadline that ran before the operation was issued found
	// nothing to cancel. Check again now that the operation is issued; one of
	// the two sides always sees the other.
	c.mu.Lock()
	if c.closed || d.curExpired {
		_ = windows.CancelIoEx(c.s, o)
	}
	c.mu.Unlock()
	var n uint32
	err = windows.GetOverlappedResult(c.s, o, &n, true)
	c.mu.Lock()
	d.cur = nil
	closed, expired := c.closed, d.curExpired
	c.mu.Unlock()
	if err != nil {
		return 0, hvIOError(err, closed, expired)
	}
	return n, nil
}

// hvIOError returns the error of a failed overlapped operation. closed and
// expired tell whether this hvConn canceled it for Close or for its deadline.
//
// A canceled operation usually fails with ERROR_OPERATION_ABORTED. A Hyper-V
// socket instead completes a canceled pending receive with
// ERROR_CONNECTION_ABORTED, and fails a WSASend canceled while it still runs
// with WSAEINTR; the socket stays usable. Without this hvConn's own
// cancellation, each code is an ordinary error.
func hvIOError(err error, closed, expired bool) error {
	if errors.Is(err, windows.ERROR_OPERATION_ABORTED) ||
		errors.Is(err, windows.ERROR_CONNECTION_ABORTED) ||
		errors.Is(err, windows.WSAEINTR) {
		switch {
		case closed:
			return net.ErrClosed
		case expired:
			return os.ErrDeadlineExceeded
		}
	}
	return os.NewSyscallError("wsaio", err)
}

func (c *hvConn) wrap(op string, err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	return &net.OpError{Op: op, Net: "hvsock", Source: nil, Addr: c.remote, Err: err}
}

// Read reads from the socket. A graceful close of the peer is io.EOF.
func (c *hvConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	b = b[:min(len(b), math.MaxInt32)]
	// The kernel fills b after WSARecv returned, until the operation completed.
	// Keep b alive and at its address until do returns.
	var pinner runtime.Pinner
	pinner.Pin(&b[0])
	defer pinner.Unpin()
	n, err := c.do(&c.read, func(o *windows.Overlapped) error {
		buf := windows.WSABuf{Len: uint32(len(b)), Buf: &b[0]}
		var recvd, flags uint32
		return windows.WSARecv(c.s, &buf, 1, &recvd, &flags, o, nil)
	})
	if err != nil {
		return 0, c.wrap("read", err)
	}
	if n == 0 {
		return 0, io.EOF
	}
	return int(n), nil
}

// Write writes all of b to the socket.
func (c *hvConn) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	// The kernel reads b after WSASend returned, until the operation completed.
	// Keep b alive and at its address until every operation on it completed.
	var pinner runtime.Pinner
	pinner.Pin(&b[0])
	defer pinner.Unpin()
	written := 0
	for len(b) > 0 {
		chunk := b[:min(len(b), math.MaxInt32)]
		n, err := c.do(&c.write, func(o *windows.Overlapped) error {
			buf := windows.WSABuf{Len: uint32(len(chunk)), Buf: &chunk[0]}
			var sent uint32
			return windows.WSASend(c.s, &buf, 1, &sent, 0, o, nil)
		})
		written += int(n)
		if err != nil {
			return written, c.wrap("write", err)
		}
		if n == 0 {
			return written, c.wrap("write", io.ErrShortWrite)
		}
		b = b[n:]
	}
	return written, nil
}

// Close aborts the pending operations and closes the socket. It is safe to
// call more than once.
func (c *hvConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	for _, d := range []*hvDirection{&c.read, &c.write} {
		if d.timer != nil {
			d.timer.Stop()
			d.timer = nil
		}
		if d.cur != nil {
			_ = windows.CancelIoEx(c.s, d.cur)
		}
	}
	c.mu.Unlock()
	c.ops.Wait()
	err := windows.Closesocket(c.s)
	c.closeEvents()
	return err
}

func (c *hvConn) shutdown(how int) error {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return net.ErrClosed
	}
	return os.NewSyscallError("shutdown", windows.Shutdown(c.s, how))
}

// CloseRead disables receiving on the socket.
func (c *hvConn) CloseRead() error { return c.shutdown(windows.SHUT_RD) }

// CloseWrite disables sending on the socket.
func (c *hvConn) CloseWrite() error { return c.shutdown(windows.SHUT_WR) }

// LocalAddr returns an empty address: the agent does not use it.
func (c *hvConn) LocalAddr() net.Addr { return &winio.HvsockAddr{} }

// RemoteAddr returns the address that was dialed.
func (c *hvConn) RemoteAddr() net.Addr { return c.remote }

func (c *hvConn) SetDeadline(t time.Time) error {
	return errors.Join(c.setDeadline(&c.read, t), c.setDeadline(&c.write, t))
}

func (c *hvConn) SetReadDeadline(t time.Time) error { return c.setDeadline(&c.read, t) }

func (c *hvConn) SetWriteDeadline(t time.Time) error { return c.setDeadline(&c.write, t) }

// setDeadline replaces the deadline of direction d. A zero t removes it. A
// pending operation of d is canceled when the deadline passes.
func (c *hvConn) setDeadline(d *hvDirection, t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.gen++
	gen := d.gen
	d.deadline = t
	d.expired = false
	if t.IsZero() {
		return nil
	}
	expire := func() {
		d.expired = true
		if d.cur != nil {
			d.curExpired = true
			_ = windows.CancelIoEx(c.s, d.cur)
		}
	}
	if dur := time.Until(t); dur > 0 {
		d.timer = time.AfterFunc(dur, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if d.gen == gen && !c.closed {
				expire()
			}
		})
	} else {
		expire()
	}
	return nil
}

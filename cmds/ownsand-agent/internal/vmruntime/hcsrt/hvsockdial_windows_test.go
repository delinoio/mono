// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"testing"
	"time"
	"weak"

	"connectrpc.com/connect"
	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/guid"
	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// newTestHvConn returns an hvConn over a TCP loopback socket, and the peer of
// that socket. hvConn needs only a connected overlapped stream socket, so these
// tests also run on a host without Hyper-V sockets.
func newTestHvConn(t *testing.T) (*hvConn, net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	s, err := windows.Socket(windows.AF_INET, windows.SOCK_STREAM, windows.IPPROTO_TCP)
	if err != nil {
		t.Fatal(err)
	}
	address := &windows.SockaddrInet4{Port: listener.Addr().(*net.TCPAddr).Port, Addr: [4]byte{127, 0, 0, 1}}
	if err := windows.Connect(s, address); err != nil {
		windows.Closesocket(s)
		t.Fatal(err)
	}
	conn, err := newHvConn(s, &winio.HvsockAddr{})
	if err != nil {
		windows.Closesocket(s)
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	// A broken deadline or cancellation must fail a test, not hang it.
	watchdog := time.AfterFunc(10*time.Second, func() {
		_ = peer.Close()
		_ = conn.Close()
	})
	t.Cleanup(func() { watchdog.Stop() })
	return conn, peer
}

// holdExpiredDeadline moves the deadline of d into the past without its timer
// callback: the state between the deadline and a late callback.
func holdExpiredDeadline(t *testing.T, c *hvConn, d *hvDirection) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if d.timer == nil || !d.timer.Stop() {
		t.Fatal("the deadline has no pending timer")
	}
	d.deadline = time.Now().Add(-time.Millisecond)
}

func TestHvConnStartsNoIOAfterTheDeadlineBeforeItsTimerRuns(t *testing.T) {
	t.Parallel()
	c, peer := newTestHvConn(t)
	for name, d := range map[string]*hvDirection{"read": &c.read, "write": &c.write} {
		if err := c.SetDeadline(time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		holdExpiredDeadline(t, c, d)
		started := false
		_, err := c.do(d, func(*windows.Overlapped) error {
			started = true
			return windows.ERROR_INVALID_FUNCTION
		})
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%s: error = %v, want a deadline error", name, err)
		}
		if started {
			t.Errorf("%s: native I/O started after the deadline", name)
		}
	}

	// A replaced or cleared deadline governs the next operation.
	for _, deadline := range []time.Time{time.Now().Add(time.Hour), {}} {
		if err := c.SetWriteDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write([]byte("ok")); err != nil {
			t.Fatalf("write with deadline %v: %v", deadline, err)
		}
		got := make([]byte, 2)
		if _, err := io.ReadFull(peer, got); err != nil || string(got) != "ok" {
			t.Fatalf("peer read %q, %v", got, err)
		}
	}
}

func TestHvConnKeepsTheTimeoutOfACanceledReadAfterADeadlineChange(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		// submitted selects whether the receive is pending when the deadline
		// expires, or only admitted.
		submitted bool
		next      time.Duration
	}{
		{name: "pending receive, cleared deadline", submitted: true},
		{name: "pending receive, later deadline", submitted: true, next: time.Hour},
		{name: "receive not yet submitted", next: time.Hour},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			c, peer := newTestHvConn(t)
			var next time.Time
			if test.next != 0 {
				next = time.Now().Add(test.next)
			}
			// The deadline expires and then changes inside start, so both happen
			// before do processes the result of the canceled operation.
			changeDeadline := func() {
				if err := c.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
					t.Error(err)
				}
				if err := c.SetReadDeadline(next); err != nil {
					t.Error(err)
				}
			}
			buf := make([]byte, 8)
			var pinner runtime.Pinner
			pinner.Pin(&buf[0])
			defer pinner.Unpin()
			_, err := c.do(&c.read, func(o *windows.Overlapped) error {
				if !test.submitted {
					changeDeadline()
				}
				wsaBuf := windows.WSABuf{Len: uint32(len(buf)), Buf: &buf[0]}
				var received, flags uint32
				err := windows.WSARecv(c.s, &wsaBuf, 1, &received, &flags, o, nil)
				if test.submitted {
					changeDeadline()
				}
				return err
			})
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("canceled read error = %v, want a deadline error", err)
			}

			// The next read uses the new deadline.
			if _, err := peer.Write([]byte("next")); err != nil {
				t.Fatal(err)
			}
			n, err := c.Read(buf)
			if err != nil || string(buf[:n]) == "" {
				t.Fatalf("next read = %q, %v", buf[:n], err)
			}
		})
	}
}

func TestHvConnClassifiesAnErrorOnlyAsItsOwnCancellation(t *testing.T) {
	t.Parallel()
	for _, code := range []error{windows.ERROR_OPERATION_ABORTED, windows.ERROR_CONNECTION_ABORTED, windows.WSAEINTR} {
		c, _ := newTestHvConn(t)
		// Without a cancellation the code stays an ordinary error.
		_, err := c.do(&c.write, func(*windows.Overlapped) error { return code })
		if !errors.Is(err, code) || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%v without a cancellation: error = %v", code, err)
		}
		// The deadline expires while the submission call runs.
		_, err = c.do(&c.write, func(*windows.Overlapped) error {
			if err := c.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
				t.Error(err)
			}
			return code
		})
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%v after the deadline: error = %v, want a deadline error", code, err)
		}
	}
}

// A Hyper-V socket reports a canceled operation differently from the TCP socket
// of the other tests, so this test uses a loopback Hyper-V connection.
func TestHvConnClassifiesCanceledOperationsOfAHyperVSocket(t *testing.T) {
	t.Parallel()
	serviceID, err := guid.NewV4()
	if err != nil {
		t.Fatal(err)
	}
	address := &winio.HvsockAddr{VMID: winio.HvsockGUIDLoopback(), ServiceID: serviceID}
	listener, err := winio.ListenHvsock(address)
	if err != nil {
		t.Skipf("Hyper-V sockets are not available: %v", err)
	}
	defer listener.Close()
	peers := make(chan net.Conn, 1)
	go func() {
		peer, err := listener.Accept()
		if err != nil {
			peer = nil
		}
		peers <- peer
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := dialHvsock(ctx, address)
	if err != nil {
		t.Skipf("Hyper-V loopback connections are not available: %v", err)
	}
	defer conn.Close()
	peer := <-peers
	if peer == nil {
		t.Fatal("the listener accepted no connection")
	}
	defer peer.Close()

	if err := conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8)
	if _, err := conn.Read(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read at the deadline: error = %v, want a deadline error", err)
	}

	// The canceled read leaves the connection usable.
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Write([]byte("next")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, buf[:4]); err != nil || string(buf[:4]) != "next" {
		t.Fatalf("next read = %q, %v", buf[:4], err)
	}

	// The peer reads nothing more, so a later send stays pending until the
	// deadline cancels it.
	if err := conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	var writeErr error
	for i := 0; i < 64 && writeErr == nil; i++ {
		_, writeErr = conn.Write(chunk)
	}
	if !errors.Is(writeErr, os.ErrDeadlineExceeded) {
		t.Fatalf("write at the deadline: error = %v, want a deadline error", writeErr)
	}

	result := make(chan error, 1)
	go func() {
		_, err := conn.Read(buf)
		result <- err
	}()
	// Close cancels the read when it is pending, and refuses it otherwise.
	time.Sleep(50 * time.Millisecond)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("read at close: error = %v, want net.ErrClosed", err)
	}
}

// readyService answers CheckReady with a fixed helper version.
type readyService struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
}

func (readyService) CheckReady(context.Context, *connect.Request[ownsandv1.CheckReadyRequest]) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
	return connect.NewResponse(&ownsandv1.CheckReadyResponse{HelperVersion: "loopback"}), nil
}

// The guest helper connection runs HTTP/2 over the Hyper-V socket that
// dialPort connects, so this test uses a loopback Hyper-V connection.
func TestGuestHelperRequestsUseTheDialedHyperVSocket(t *testing.T) {
	t.Parallel()
	// A random vsock port keeps the service ID of this listener private to this
	// test run.
	id, err := guid.NewV4()
	if err != nil {
		t.Fatal(err)
	}
	port := id.Data1
	listener, err := winio.ListenHvsock(&winio.HvsockAddr{VMID: winio.HvsockGUIDLoopback(), ServiceID: winio.VsockServiceID(port)})
	if err != nil {
		t.Skipf("Hyper-V sockets are not available: %v", err)
	}
	path, handler := ownsandv1connect.NewGuestServiceHandler(readyService{})
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	server := &http.Server{Handler: mux, Protocols: &protocols, ReadHeaderTimeout: 5 * time.Second}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = server.Close()
		<-served
	})

	v := newDialTestVM()
	v.runtimeID = winio.HvsockGUIDLoopback()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	probe, err := v.dialPort(ctx, port)
	if err != nil {
		t.Skipf("Hyper-V loopback connections are not available: %v", err)
	}
	_ = probe.Close()

	client := guestclient.New(func(ctx context.Context) (net.Conn, error) { return v.dialPort(ctx, port) })
	defer client.Close()
	// The second request reuses the pooled connection.
	for range 2 {
		resp, err := client.CheckReady(ctx)
		if err != nil || resp.GetHelperVersion() != "loopback" {
			t.Fatalf("CheckReady = %v, %v", resp, err)
		}
	}
}

func TestHvConnKeepsTheReadBufferWhileTheReadIsPending(t *testing.T) {
	t.Parallel()
	c, peer := newTestHvConn(t)
	references := make(chan weak.Pointer[[4096]byte], 1)
	result := make(chan error, 1)
	go func() {
		// Read holds the only strong reference to the buffer.
		buf := new([4096]byte)
		references <- weak.Make(buf)
		_, err := c.Read(buf[:])
		result <- err
	}()
	reference := <-references
	for {
		c.mu.Lock()
		pending := c.read.cur != nil
		c.mu.Unlock()
		if pending {
			break
		}
		time.Sleep(time.Millisecond)
	}
	// Let the receive be submitted, so that only the wait for it remains.
	time.Sleep(100 * time.Millisecond)
	runtime.GC()
	runtime.GC()
	if reference.Value() == nil {
		t.Error("the buffer of a pending read was collected")
	}
	if _, err := peer.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

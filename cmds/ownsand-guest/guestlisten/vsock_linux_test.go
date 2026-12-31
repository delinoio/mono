// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// vsockReceived is what the accepting side of a loopback test got.
type vsockReceived struct {
	data []byte
	err  error
}

// writeAll writes all of p to the raw socket. A stream socket may accept fewer
// bytes than requested, and a signal may interrupt the call, so it loops over
// partial counts and retries EINTR.
func writeAll(fd int, p []byte) error {
	for len(p) > 0 {
		n, err := unix.Write(fd, p)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

// The kernel returns ENODEV when it cannot select a transport and
// ENETUNREACH when the selected transport cannot reach VMADDR_CID_LOCAL.
func rawVsockLoopbackUnavailable(err error) bool {
	return errors.Is(err, unix.ENODEV) || errors.Is(err, unix.ENETUNREACH)
}

func requireVsockLoopback(t *testing.T) {
	t.Helper()
	requireVsockSocket(t)

	listener, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open raw vsock probe listener: %v", err)
	}
	defer unix.Close(listener)
	if err := unix.Bind(listener, &unix.SockaddrVM{CID: unix.VMADDR_CID_ANY, Port: unix.VMADDR_PORT_ANY}); err != nil {
		t.Fatalf("bind raw vsock probe listener: %v", err)
	}
	if err := unix.Listen(listener, 1); err != nil {
		t.Fatalf("listen on raw vsock probe socket: %v", err)
	}
	address, err := unix.Getsockname(listener)
	if err != nil {
		t.Fatalf("get raw vsock probe listener address: %v", err)
	}
	bound, ok := address.(*unix.SockaddrVM)
	if !ok || bound.Port == unix.VMADDR_PORT_ANY || bound.Port == 0 {
		t.Fatalf("raw vsock probe listener has invalid address: %v", address)
	}

	client, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open raw vsock probe client: %v", err)
	}
	defer unix.Close(client)
	timeout := unix.NsecToTimeval((2 * time.Second).Nanoseconds())
	if err := unix.SetsockoptTimeval(client, unix.AF_VSOCK, unix.SO_VM_SOCKETS_CONNECT_TIMEOUT, &timeout); err != nil {
		t.Fatalf("set raw vsock probe connect timeout: %v", err)
	}
	if err := unix.Connect(client, &unix.SockaddrVM{CID: unix.VMADDR_CID_LOCAL, Port: bound.Port}); err != nil {
		if rawVsockLoopbackUnavailable(err) {
			t.Skipf("raw vsock probe could not connect to VMADDR_CID_LOCAL, local transport unavailable: %v", err)
		}
		t.Fatalf("raw vsock probe connect to VMADDR_CID_LOCAL: %v", err)
	}
}

// A guest-local process reaches the helper only through the loopback
// transport. The listener closes that connection before it can reach the
// service.
func TestVsockLoopbackPeerIsRejected(t *testing.T) {
	t.Parallel()
	requireVsockLoopback(t)

	l, err := listenVsock(vsockPortAny)
	if err != nil {
		t.Fatalf("listenVsock: %v", err)
	}
	defer l.Close()
	rejected := make(chan uint32, 1)
	ReportRejectedPeers(l, func(cid uint32) { rejected <- cid })
	accepted := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			_ = c.Close()
		}
		accepted <- err
	}()

	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open vsock loopback client socket: %v", err)
	}
	defer unix.Close(fd)
	port := l.Addr().(*VsockAddr).Port
	if err := unix.Connect(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_LOCAL, Port: port}); err != nil {
		t.Fatalf("connect vsock loopback client to VMADDR_CID_LOCAL port %d: %v", port, err)
	}
	select {
	case cid := <-rejected:
		if cid != unix.VMADDR_CID_LOCAL {
			t.Errorf("rejected peer CID = %d, want %d", cid, unix.VMADDR_CID_LOCAL)
		}
	case err := <-accepted:
		t.Fatalf("Accept returned for a loopback peer: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for the rejection of the loopback peer")
	}
	timeout := unix.NsecToTimeval((5 * time.Second).Nanoseconds())
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &timeout); err != nil {
		t.Fatalf("set the client receive timeout: %v", err)
	}
	if n, err := unix.Read(fd, make([]byte, 1)); n > 0 || errors.Is(err, unix.EAGAIN) {
		t.Fatalf("read of the rejected client = %d, %v; want a closed connection", n, err)
	}

	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-accepted:
		if err == nil {
			t.Fatal("Accept returned a connection after Close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for Accept to end after Close")
	}
}

func TestInheritedVsockPeerAdmissionAcrossRestart(t *testing.T) { //nolint:paralleltest // Not parallel: replaces admitVsockPeer.
	const (
		fixture = "OWNSAND_GUEST_TEST_INHERITED_VSOCK"
		reply   = "ready"
	)
	if mode := os.Getenv(fixture); mode != "" {
		addr, err := unix.Getsockname(3)
		if err != nil {
			t.Fatal(err)
		}
		l, err := InheritVsock(3, addr.(*unix.SockaddrVM).Port)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if mode == "host-only" {
			var cid uint32
			ReportRejectedPeers(l, func(peerCID uint32) {
				cid = peerCID
				l.Close()
			})
			conn, err := l.Accept()
			if conn != nil {
				conn.Close()
			}
			if err == nil || cid != unix.VMADDR_CID_LOCAL {
				t.Fatalf("production admission returned %v, rejected CID %d", err, cid)
			}
			return
		}
		admit := admitVsockPeer
		admitVsockPeer = func(cid uint32) bool { return cid == unix.VMADDR_CID_LOCAL }
		t.Cleanup(func() { admitVsockPeer = admit })
		conn, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, reply); err != nil {
			t.Fatal(err)
		}
		return
	}

	requireVsockLoopback(t)
	file, err := ListenVsockFile(vsockPortAny, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	address, err := unix.Getsockname(int(file.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	port := address.(*unix.SockaddrVM).Port
	for _, mode := range []string{"host-only", "loopback"} {
		t.Run(mode, func(t *testing.T) {
			// Queue the connection before the helper starts, including during
			// the interval after the first helper has exited.
			fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(fd)
			timeout := unix.NsecToTimeval((5 * time.Second).Nanoseconds())
			if err := unix.SetsockoptTimeval(fd, unix.AF_VSOCK, unix.SO_VM_SOCKETS_CONNECT_TIMEOUT, &timeout); err != nil {
				t.Fatal(err)
			}
			if err := unix.Connect(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_LOCAL, Port: port}); err != nil {
				t.Fatalf("connect while the helper is down: %v", err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/proc/self/exe", "-test.run=^TestInheritedVsockPeerAdmissionAcrossRestart$", "-test.v")
			cmd.Env = append(os.Environ(), fixture+"="+mode)
			cmd.ExtraFiles = []*os.File{file}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("helper fixture failed on port %d: %v\n%s", port, err, out)
			}
			if mode == "loopback" {
				if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &timeout); err != nil {
					t.Fatal(err)
				}
				data := make([]byte, len(reply))
				for n := 0; n < len(data); {
					count, err := unix.Read(fd, data[n:])
					if count <= 0 || err != nil {
						t.Fatalf("read helper reply at offset %d: %d, %v", n, count, err)
					}
					n += count
				}
				if string(data) != reply {
					t.Fatalf("helper reply = %q, want %q", data, reply)
				}
			}
		})
	}
}

// TestVsockLoopback needs the vsock loopback transport (CID 1) of the host
// kernel; it skips when the host has none. A stream carries no message
// boundaries, so the payload is read to its full length and one case delivers
// it in two writes.
func TestVsockLoopback(t *testing.T) { //nolint:paralleltest // Not parallel: replaces admitVsockPeer.
	requireVsockLoopback(t)
	// The test carries data over the loopback transport, whose peer the
	// listener rejects in a guest.
	admit := admitVsockPeer
	admitVsockPeer = func(cid uint32) bool { return cid == unix.VMADDR_CID_LOCAL }
	t.Cleanup(func() { admitVsockPeer = admit })

	cases := []struct {
		name   string
		chunks []string
	}{
		{name: "single write", chunks: []string{"hello"}},
		{name: "split writes", chunks: []string{"hel", "lo"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := strings.Join(tc.chunks, "")
			l, err := listenVsock(vsockPortAny)
			if err != nil {
				t.Fatalf("listenVsock: %v", err)
			}
			defer l.Close()
			address := l.Addr()
			addr, ok := address.(*VsockAddr)
			if !ok || addr == nil || addr.Port == 0 || addr.Port == vsockPortAny {
				t.Fatalf("listenVsock returned an unexpected address: %v", address)
			}
			fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatalf("open vsock loopback client socket: %v", err)
			}
			defer unix.Close(fd)
			if err := unix.Connect(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_LOCAL, Port: addr.Port}); err != nil {
				t.Fatalf("connect vsock loopback client to VMADDR_CID_LOCAL port %d: %v", addr.Port, err)
			}

			done := make(chan vsockReceived, 1)
			// firstRead reports that the receiver has read the first chunk, so
			// the sender can write the next one only after that acknowledgment.
			firstRead := make(chan struct{})
			go func() {
				c, err := l.Accept()
				if err != nil {
					done <- vsockReceived{err: fmt.Errorf("accept vsock loopback client: %w", err)}
					return
				}
				defer c.Close()
				if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					done <- vsockReceived{err: fmt.Errorf("set accepted vsock connection deadline: %w", err)}
					return
				}
				buf := make([]byte, len(want))
				first := len(tc.chunks[0])
				n, err := io.ReadFull(c, buf[:first])
				if err != nil {
					done <- vsockReceived{data: buf[:n], err: fmt.Errorf("read first chunk, %d of %d bytes (%q): %w", n, first, buf[:n], err)}
					return
				}
				close(firstRead)
				m, err := io.ReadFull(c, buf[first:])
				n += m
				if err != nil {
					err = fmt.Errorf("read %d of %d bytes (%q): %w", n, len(want), buf[:n], err)
				}
				done <- vsockReceived{data: buf[:n], err: err}
			}()
			for j, chunk := range tc.chunks {
				if j > 0 {
					// Write the next chunk only after the receiver has read
					// and acknowledged the previous one, so the split is
					// observed regardless of reader scheduling.
					select {
					case <-firstRead:
					case got := <-done:
						t.Fatalf("receiver finished before the first chunk was acknowledged: %v", got.err)
					case <-time.After(5 * time.Second):
						t.Fatal("timeout waiting for the receiver to acknowledge the first chunk")
					}
				}
				if err := writeAll(fd, []byte(chunk)); err != nil {
					t.Fatalf("write %q: %v", chunk, err)
				}
			}
			select {
			case got := <-done:
				if got.err != nil {
					t.Fatal(got.err)
				}
				if string(got.data) != want {
					t.Fatalf("got %q, want %q", got.data, want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("timeout waiting for the accepted connection to read the payload")
			}
		})
	}
}

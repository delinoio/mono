// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestFormAcceptsIPv4MappedPeer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		callback bool
	}{{"page", false}, {"callback", true}} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := NewAuthorization(KeyOptions{})
			if err != nil {
				t.Fatal(err)
			}
			f := openForm(t, Page{Authorization: a, Confirmed: tc.callback}, 0)
			port := f.listeners[0].Addr().(*net.TCPAddr).Port
			conn := dialIPv4MappedLoopback(t, port)
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			address := f.URL()
			if tc.callback {
				address = f.callback()
			}
			r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Write(conn); err != nil {
				t.Fatal(err)
			}
			res, err := http.ReadResponse(bufio.NewReader(conn), r)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want %d", res.StatusCode, http.StatusOK)
			}
			if tc.callback {
				if _, err := f.Wait(t.Context()); !errors.Is(err, ErrDenied) {
					t.Fatalf("Wait after provider refusal = %v", err)
				}
			}
		})
	}
}

func dialIPv4MappedLoopback(t *testing.T, port int) net.Conn {
	t.Helper()
	// Open an IPv6 socket explicitly so the kernel keeps it in the IPv6 table.
	fd, err := unix.Socket(unix.AF_INET6, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if errors.Is(err, unix.EAFNOSUPPORT) || errors.Is(err, unix.EPROTONOSUPPORT) {
		t.Skipf("IPv6 sockets are unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(fd), "mapped-loopback")
	defer file.Close()
	if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 0); err != nil {
		t.Fatal(err)
	}
	addr := &unix.SockaddrInet6{Addr: netip.MustParseAddr("::ffff:127.0.0.1").As16(), Port: port}
	if err := unix.Connect(fd, addr); err != nil {
		t.Fatal(err)
	}
	conn, err := net.FileConn(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

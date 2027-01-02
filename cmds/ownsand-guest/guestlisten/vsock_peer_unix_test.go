// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guestlisten

import (
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

// Accept returns only the connection of the host. It closes the connection of
// every other peer, also of one without a vsock address, and reports its CID.
func TestAcceptAdmitsOnlyHostPeers(t *testing.T) { //nolint:paralleltest // Not parallel: replaces acceptNonblock.
	rejected := []struct {
		peer unix.Sockaddr
		cid  uint32
	}{
		// A macOS guest can connect to its own CID.
		{peer: &unix.SockaddrVM{CID: 3, Port: 5000}, cid: 3},
		// CID 1 is VMADDR_CID_LOCAL on Linux and reserved on macOS.
		{peer: &unix.SockaddrVM{CID: 1, Port: 5000}, cid: 1},
		{peer: &unix.SockaddrVM{CID: unix.VMADDR_CID_HYPERVISOR, Port: 5000}, cid: unix.VMADDR_CID_HYPERVISOR},
		// Unidentified peers.
		{peer: &unix.SockaddrVM{CID: unix.VMADDR_CID_ANY, Port: 5000}, cid: unix.VMADDR_CID_ANY},
		{peer: &unix.SockaddrUnix{Name: "peer"}, cid: unix.VMADDR_CID_ANY},
		{peer: nil, cid: unix.VMADDR_CID_ANY},
	}
	var results []acceptResult
	var fds []int
	var want []uint32
	for _, r := range rejected {
		fd := openDevNull(t)
		fds = append(fds, fd)
		want = append(want, r.cid)
		results = append(results, acceptResult{fd: fd, peer: r.peer})
	}
	// The host connection stays queued behind the rejected ones.
	results = append(results, acceptResult{fd: openDevNull(t), peer: &unix.SockaddrVM{CID: unix.VMADDR_CID_HOST, Port: 5000}})
	calls := stubAccept(t, results...)

	l := newFakeListener(&fakeRawConn{})
	var got []uint32
	ReportRejectedPeers(l, func(cid uint32) { got = append(got, cid) })
	conn, err := l.Accept()
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	defer conn.Close()
	if addr := conn.RemoteAddr().String(); addr != "2:5000" {
		t.Errorf("RemoteAddr = %q, want %q", addr, "2:5000")
	}
	if *calls != len(results) {
		t.Errorf("accept calls = %d, want %d", *calls, len(results))
	}
	if !slices.Equal(got, want) {
		t.Errorf("rejected peer CIDs = %v, want %v", got, want)
	}
	for _, fd := range fds {
		if fdOpen(fd) {
			t.Errorf("rejected connection fd %d is still open", fd)
		}
	}
}

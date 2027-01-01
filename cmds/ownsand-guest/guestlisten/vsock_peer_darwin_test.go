// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

func TestAcceptAdmitsOnlyHostPeers(t *testing.T) { //nolint:paralleltest // Not parallel: replaces acceptNonblock.
	const guestCID, peerPort = 3, 5000
	results := []acceptResult{
		{fd: openDevNull(t), peer: &unix.SockaddrVM{CID: guestCID, Port: peerPort}},
		{fd: openDevNull(t), peer: &unix.SockaddrVM{CID: unix.VMADDR_CID_ANY, Port: peerPort}},
		{fd: openDevNull(t), peer: nil},
		{fd: openDevNull(t), peer: &unix.SockaddrVM{CID: unix.VMADDR_CID_HOST, Port: peerPort}},
	}
	calls := stubAccept(t, results...)
	t.Cleanup(func() {
		for _, result := range results[*calls:] {
			unix.Close(result.fd)
		}
	})

	l := newFakeListener(&fakeRawConn{})
	var rejected []uint32
	ReportRejectedPeers(l, func(cid uint32) { rejected = append(rejected, cid) })
	conn, err := l.Accept()
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	defer conn.Close()
	wantAddr := (&VsockAddr{CID: unix.VMADDR_CID_HOST, Port: peerPort}).String()
	if got := conn.RemoteAddr().String(); got != wantAddr {
		t.Fatalf("RemoteAddr = %q, want %q", got, wantAddr)
	}
	wantRejected := []uint32{guestCID, unix.VMADDR_CID_ANY, unix.VMADDR_CID_ANY}
	if !slices.Equal(rejected, wantRejected) {
		t.Errorf("rejected peer CIDs = %v, want %v", rejected, wantRejected)
	}
	for _, result := range results[:len(wantRejected)] {
		if fdOpen(result.fd) {
			t.Errorf("rejected connection fd %d is still open", result.fd)
		}
	}
}

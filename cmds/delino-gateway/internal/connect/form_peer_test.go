// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestScanTCPOwner(t *testing.T) {
	const (
		header = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
		row    = "   4: %s %s %s 00000000:00000000 00:00000000 00000000  %s  0 %s 1 0000000000000000 20 4 30 10 -1\n"
	)
	for _, family := range []struct{ name, client, server, unrelated string }{
		{"tcp", "0100007F:C350", "0100007F:1F40", "0200007F:1F40"},
		{"tcp6", "00000000000000000000000001000000:C350", "00000000000000000000000001000000:1F40", "00000000000000000000000002000000:1F40"},
	} {
		t.Run(family.name, func(t *testing.T) {
			decoys := header + fmt.Sprintf(row, family.server, family.client, "01", "1009", "339012") +
				fmt.Sprintf(row, family.client, family.unrelated, "01", "0", "339013")
			for _, tc := range []struct {
				name, state, uid, inode string
				wantUID                 uint32
				wantFound               bool
			}{
				{"current user", "01", "1001", "339011", 1001, true},
				{"root", "01", "0", "339011", 0, true},
				{"time wait", "06", "0", "0", 0, false},
				{"fin wait", "04", "0", "339011", 0, false},
				{"fin wait 2", "05", "0", "339011", 0, false},
				{"zero inode", "01", "0", "0", 0, false},
				{"invalid inode", "01", "0", "-1", 0, false},
				{"invalid uid", "01", "4294967296", "339011", 0, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					rows := decoys + fmt.Sprintf(row, family.client, family.server, tc.state, tc.uid, tc.inode)
					uid, found := scanTCPOwner(strings.NewReader(rows), family.client, family.server)
					if found != tc.wantFound || found && uid != tc.wantUID {
						t.Fatalf("owner = %d, found = %t, want %d, %t", uid, found, tc.wantUID, tc.wantFound)
					}
				})
			}
			if _, found := scanTCPOwner(strings.NewReader(decoys), family.client, family.server); found {
				t.Fatal("matched a different socket")
			}
		})
	}
}

func TestLookupTCPOwnerLoopback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux TCP socket table required")
	}
	for _, tc := range []struct{ network, address string }{{"tcp4", "127.0.0.1:0"}, {"tcp6", "[::1]:0"}} {
		t.Run(tc.network, func(t *testing.T) {
			var listen net.ListenConfig
			l, err := listen.Listen(t.Context(), tc.network, tc.address)
			if err != nil {
				if tc.network == "tcp6" {
					t.Skipf("IPv6 loopback is unavailable: %v", err)
				}
				t.Fatal(err)
			}
			defer l.Close()
			var dial net.Dialer
			conn, err := dial.DialContext(t.Context(), tc.network, l.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			client, server := conn.LocalAddr().(*net.TCPAddr).AddrPort(), conn.RemoteAddr().(*net.TCPAddr).AddrPort()
			if uid, found := lookupTCPOwner(client, server); !found || uid != uint32(os.Getuid()) {
				t.Fatalf("owner = %d, found = %t, want UID %d", uid, found, os.Getuid())
			}
		})
	}
}

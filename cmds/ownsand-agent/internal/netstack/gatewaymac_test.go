// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"log/slog"
	"net"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
)

// TestGatewayMAC checks that the gateway keeps the address that the guest of a
// restored memory state knows, and gets an address of its own without one.
func TestGatewayMAC(t *testing.T) {
	t.Parallel()
	link, err := netpolicy.LinkFor(1)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := RandomMAC()
	if err != nil {
		t.Fatal(err)
	}
	gateway := func(mac net.HardwareAddr) string {
		t.Helper()
		logger := slog.New(slog.DiscardHandler)
		n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: guest, GatewayMAC: mac, Filter: allowAllFilter(t, logger), Logger: logger})
		if err != nil {
			t.Fatal(err)
		}
		defer n.Close()
		return n.stack.NICInfo()[nicID].LinkAddress.String()
	}
	want := net.HardwareAddr{0x02, 1, 2, 3, 4, 5}
	if got := gateway(want); got != want.String() {
		t.Fatalf("gateway MAC = %s, want %s", got, want)
	}
	if a, b := gateway(nil), gateway(nil); a == b {
		t.Fatalf("two gateways without a given MAC share %s", a)
	}
}

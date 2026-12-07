// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
)

// pickHostLANAddress returns an IPv4 address of a host interface that is not
// loopback or link-local, which the OUTBOUND policy of the Hyper-V integration
// test must block. override, when it is not empty, wins. When no address is
// eligible, the address is empty and reason says why, so that the test can
// name the host LAN case that it did not perform.
func pickHostLANAddress(override string, addrs []net.Addr, addrsErr error) (addr, reason string) {
	if override != "" {
		return override, ""
	}
	if addrsErr != nil {
		return "", "listing the host interface addresses failed: " + addrsErr.Error()
	}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		if ip := ipn.IP.To4(); ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			return ip.String(), ""
		}
	}
	return "", "the host has no non-loopback, non-link-local IPv4 interface address"
}

func ipNet(t *testing.T, cidr string) net.Addr {
	t.Helper()
	p := netip.MustParsePrefix(cidr)
	return &net.IPNet{IP: net.IP(p.Addr().AsSlice()), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())}
}

func TestPickHostLANAddress(t *testing.T) {
	t.Parallel()
	loopback, linkLocal, lan := ipNet(t, "127.0.0.1/8"), ipNet(t, "169.254.10.2/16"), ipNet(t, "192.168.1.20/24")
	v6 := ipNet(t, "fd00::1/64")
	for _, tc := range []struct {
		name       string
		override   string
		addrs      []net.Addr
		addrsErr   error
		wantAddr   string
		wantReason string
	}{
		{name: "override wins", override: "10.1.2.3", addrs: []net.Addr{lan}, wantAddr: "10.1.2.3"},
		{name: "override wins over a listing error", override: "10.1.2.3", addrsErr: errors.New("boom"), wantAddr: "10.1.2.3"},
		{name: "eligible interface", addrs: []net.Addr{loopback, linkLocal, v6, lan}, wantAddr: "192.168.1.20"},
		{name: "no eligible interface", addrs: []net.Addr{loopback, linkLocal, v6}, wantReason: "no non-loopback, non-link-local IPv4"},
		{name: "no interface", wantReason: "no non-loopback, non-link-local IPv4"},
		{name: "listing error", addrs: []net.Addr{lan}, addrsErr: errors.New("boom"), wantReason: "listing the host interface addresses failed: boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			addr, reason := pickHostLANAddress(tc.override, tc.addrs, tc.addrsErr)
			if addr != tc.wantAddr {
				t.Fatalf("address = %q, want %q", addr, tc.wantAddr)
			}
			if tc.wantReason == "" && reason != "" || !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("reason = %q, want it to contain %q", reason, tc.wantReason)
			}
		})
	}
}

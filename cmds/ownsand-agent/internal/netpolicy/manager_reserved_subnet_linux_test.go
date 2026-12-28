// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestAttachRejectsHostAddressInReservedSubnet(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	forwarding := false
	m.forwarding.readSysctl = func(string) (int, error) { forwarding = true; return 1, nil }
	m.hostInterfaces = func() ([]interfacePrefix, error) {
		return []interfacePrefix{
			{Name: "eth0", Prefix: netip.MustParsePrefix("192.0.2.10/24")},
			{Name: "vpn0", Prefix: netip.MustParsePrefix("172.30.5.9/24")},
		}, nil
	}
	_, _, err := m.Attach(context.Background(), "sb-1")
	if !errors.Is(err, errReservedSubnetConflict) {
		t.Fatalf("Attach error = %v, want errReservedSubnetConflict", err)
	}
	for _, want := range []string{`"vpn0"`, "172.30.5.9/24", GuestSubnet.String()} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.cmds) != 0 || forwarding || len(m.used) != 0 || len(m.attached) != 0 {
		t.Errorf("Attach changed state: cmds=%v forwarding=%v used=%v attached=%d", h.cmds, forwarding, m.used, len(m.attached))
	}
}

func TestAttachAcceptsHostWithoutReservedSubnetConflict(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	m.hostInterfaces = func() ([]interfacePrefix, error) {
		return []interfacePrefix{
			{Name: "eth0", Prefix: netip.MustParsePrefix("192.0.2.10/24")},
			{Name: "docker0", Prefix: netip.MustParsePrefix("172.31.0.1/16")},
			{Name: "lo", Prefix: netip.MustParsePrefix("::1/128")},
		}, nil
	}
	if _, _, err := m.Attach(context.Background(), "sb-1"); err != nil {
		t.Fatalf("Attach: %v", err)
	}
}

func TestCheckReservedSubnet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		prefix   string
		conflict bool
	}{
		{"172.30.0.1/30", true},
		{"172.30.255.254/16", true},
		{"172.16.0.1/12", false}, // the address is outside GuestSubnet
		{"::ffff:172.30.1.1/120", true},
		{"172.29.255.255/16", false},
		{"172.31.0.1/16", false},
		{"fd00::1/64", false},
	} {
		err := checkReservedSubnet([]interfacePrefix{{Name: "x0", Prefix: netip.MustParsePrefix(tc.prefix)}})
		if (err != nil) != tc.conflict {
			t.Errorf("%s: err = %v, conflict want %v", tc.prefix, err, tc.conflict)
		}
	}
}

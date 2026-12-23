// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"net/netip"
	"slices"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// dnsAddress is one DNS server entry as GetAdaptersAddresses reports it.
type dnsAddress struct {
	ip    string
	scope uint32
}

// testAdapter is an adapter entry with the fields that adapterNameservers reads.
func testAdapter(ipv6IfIndex uint32, servers ...dnsAddress) *windows.IpAdapterAddresses {
	adapter := &windows.IpAdapterAddresses{
		OperStatus:          windows.IfOperStatusUp,
		Ipv6IfIndex:         ipv6IfIndex,
		FirstGatewayAddress: &windows.IpAdapterGatewayAddress{},
	}
	next := &adapter.FirstDnsServerAddress
	for _, server := range servers {
		// The raw address has the size of the largest one, as the union does.
		raw := new(syscall.RawSockaddrAny)
		var length uintptr
		if ip := netip.MustParseAddr(server.ip); ip.Is4() {
			in := (*windows.RawSockaddrInet4)(unsafe.Pointer(raw))
			in.Family, in.Addr = windows.AF_INET, ip.As4()
			length = unsafe.Sizeof(*in)
		} else {
			in := (*windows.RawSockaddrInet6)(unsafe.Pointer(raw))
			in.Family, in.Addr, in.Scope_id = windows.AF_INET6, ip.As16(), server.scope
			length = unsafe.Sizeof(*in)
		}
		*next = &windows.IpAdapterDnsServerAdapter{
			Address: windows.SocketAddress{Sockaddr: raw, SockaddrLength: int32(length)},
		}
		next = &(*next).Next
	}
	return adapter
}

// adapterList links the adapters in order and returns the first one.
func adapterList(adapters ...*windows.IpAdapterAddresses) *windows.IpAdapterAddresses {
	for i := 1; i < len(adapters); i++ {
		adapters[i-1].Next = adapters[i]
	}
	return adapters[0]
}

// Only an IPv6 link-local server carries the interface of its adapter.
func TestAdapterNameserversZone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		server  dnsAddress
		ifIndex uint32
		want    string
	}{
		{name: "link-local with a scope id", server: dnsAddress{ip: "fe80::1", scope: 7}, ifIndex: 9, want: "[fe80::1%7]:53"},
		{name: "link-local without a scope id", server: dnsAddress{ip: "fe80::1"}, ifIndex: 9, want: "[fe80::1%9]:53"},
		{name: "link-local without any index", server: dnsAddress{ip: "fe80::1"}, want: "[fe80::1]:53"},
		{name: "end of the link-local range", server: dnsAddress{ip: "febf::1", scope: 7}, want: "[febf::1%7]:53"},
		{name: "global IPv6", server: dnsAddress{ip: "2001:db8::1", scope: 7}, ifIndex: 9, want: "[2001:db8::1]:53"},
		{name: "unique local IPv6", server: dnsAddress{ip: "fd00::1"}, ifIndex: 9, want: "[fd00::1]:53"},
		{name: "IPv4", server: dnsAddress{ip: "192.0.2.1"}, ifIndex: 9, want: "192.0.2.1:53"},
		{name: "IPv4 link-local", server: dnsAddress{ip: "169.254.0.1"}, ifIndex: 9, want: "169.254.0.1:53"},
	} {
		got := adapterNameservers(testAdapter(c.ifIndex, c.server))
		if !slices.Equal(got, []string{c.want}) {
			t.Errorf("%s: servers = %q, want %q", c.name, got, c.want)
		}
	}
}

// The same link-local address on two interfaces names two servers, and a
// repeated endpoint stays one entry.
func TestAdapterNameserversDeduplication(t *testing.T) {
	t.Parallel()
	got := adapterNameservers(adapterList(
		testAdapter(7,
			dnsAddress{ip: "fe80::1", scope: 7},
			dnsAddress{ip: "192.0.2.1"},
			dnsAddress{ip: "fe80::1"},
			dnsAddress{ip: "fec0:0:0:ffff::1", scope: 1},
		),
		testAdapter(9,
			dnsAddress{ip: "fe80::1", scope: 9},
			dnsAddress{ip: "192.0.2.1"},
			dnsAddress{ip: "2001:db8::1"},
		),
		testAdapter(11, dnsAddress{ip: "2001:db8::1"}, dnsAddress{ip: "fe80::1", scope: 7}),
	))
	want := []string{"[fe80::1%7]:53", "192.0.2.1:53", "[fe80::1%9]:53", "[2001:db8::1]:53"}
	if !slices.Equal(got, want) {
		t.Errorf("servers = %q, want %q", got, want)
	}
}

// An adapter that is down or has no gateway contributes no server.
func TestAdapterNameserversSkipsUnusableAdapters(t *testing.T) {
	t.Parallel()
	down := testAdapter(7, dnsAddress{ip: "fe80::1", scope: 7})
	down.OperStatus = windows.IfOperStatusDown
	noGateway := testAdapter(9, dnsAddress{ip: "192.0.2.1"})
	noGateway.FirstGatewayAddress = nil
	if got := adapterNameservers(adapterList(down, noGateway)); len(got) != 0 {
		t.Errorf("servers = %q, want none", got)
	}
}

// No server of the deprecated site-local range fec0::/10 is used, and the
// servers around it keep their endpoints and order.
func TestAdapterNameserversSiteLocal(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		servers []dnsAddress
		want    []string
	}{
		{name: "start of the range", servers: []dnsAddress{{ip: "fec0::"}, {ip: "fec0::1"}}},
		{
			name: "Windows default anycast",
			servers: []dnsAddress{
				{ip: "fec0:0:0:ffff::1"}, {ip: "fec0:0:0:ffff::2"}, {ip: "fec0:0:0:ffff::3"},
			},
		},
		{name: "outside fec0::/16", servers: []dnsAddress{{ip: "fec1::1"}, {ip: "fed0::1"}, {ip: "feff::1"}}},
		{name: "end of the range", servers: []dnsAddress{{ip: "feff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"}}},
		{
			name: "mixed list",
			servers: []dnsAddress{
				{ip: "fed0::1"}, {ip: "192.0.2.1"}, {ip: "fe80::1", scope: 7}, {ip: "feff::1"},
				{ip: "febf:ffff:ffff:ffff:ffff:ffff:ffff:ffff", scope: 7}, {ip: "2001:db8::1"}, {ip: "fd00::1"},
			},
			want: []string{
				"192.0.2.1:53", "[fe80::1%7]:53", "[febf:ffff:ffff:ffff:ffff:ffff:ffff:ffff%7]:53",
				"[2001:db8::1]:53", "[fd00::1]:53",
			},
		},
	} {
		got := adapterNameservers(testAdapter(9, c.servers...))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: servers = %q, want %q", c.name, got, c.want)
		}
	}
}

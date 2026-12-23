// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"net"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

// hostNameservers reads the DNS servers of the Windows host on every call,
// so a change of the host DNS configuration (a VPN, a network switch) applies
// to the next query. See dnsforward.go.
var hostNameservers = windowsNameservers

// windowsNameservers returns the DNS servers ("ip:53") of the operational
// adapters that have a gateway, in adapter order and without repeats. It
// selects the servers by the rules of the Go resolver on Windows, so that the
// typed lookups and the forwarded record types use the same servers, and it
// returns nothing when the adapter table cannot be read. Unlike the Go
// resolver, it keeps the interface of an IPv6 link-local server and excludes
// all of fec0::/10, of which the Go resolver excludes fec0::/16 only.
func windowsNameservers() []string {
	var buf []byte
	size := uint32(15000) // the recommended initial size
	const flags = windows.GAA_FLAG_INCLUDE_PREFIX | windows.GAA_FLAG_INCLUDE_GATEWAYS
	for {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW || size <= uint32(len(buf)) {
			return nil
		}
	}
	return adapterNameservers((*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])))
}

// adapterNameservers returns the DNS servers of the adapter list that starts
// at first. See windowsNameservers.
func adapterNameservers(first *windows.IpAdapterAddresses) []string {
	var servers []string
	seen := map[string]bool{}
	for aa := first; aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp || aa.FirstGatewayAddress == nil {
			continue
		}
		for dns := aa.FirstDnsServerAddress; dns != nil; dns = dns.Next {
			ip := dns.Address.IP()
			if ip == nil {
				continue
			}
			if ip.To4() == nil && ip[0] == 0xfe && ip[1]&0xc0 == 0xc0 {
				// fec0::/10 is the deprecated site-local range (RFC 3879).
				// Windows sets anycast addresses of it as the DNS servers
				// when no IPv6 DNS server is configured.
				continue
			}
			server := net.JoinHostPort(nameserverHost(ip, &dns.Address, aa.Ipv6IfIndex), "53")
			if !seen[server] {
				seen[server] = true
				servers = append(servers, server)
			}
		}
	}
	return servers
}

// nameserverHost returns the host part of the dial address of the DNS server
// ip, which was read from address of an adapter with the IPv6 interface index
// ipv6IfIndex.
//
// An IPv6 link-local address exists on every interface, so it names a server
// only together with a zone. The zone is the scope id of the socket address,
// or the interface index of the adapter when Windows reports no scope id. It
// stays numeric, which the Go dialer accepts and an interface rename does not
// change.
func nameserverHost(ip net.IP, address *windows.SocketAddress, ipv6IfIndex uint32) string {
	// IsLinkLocalUnicast also matches the IPv4 range 169.254.0.0/16.
	if ip.To4() != nil || !ip.IsLinkLocalUnicast() {
		return ip.String()
	}
	// An IPv6 ip comes from a RawSockaddrInet6, see SocketAddress.IP.
	zone := (*windows.RawSockaddrInet6)(unsafe.Pointer(address.Sockaddr)).Scope_id
	if zone == 0 {
		zone = ipv6IfIndex
	}
	if zone == 0 {
		return ip.String()
	}
	return ip.String() + "%" + strconv.FormatUint(uint64(zone), 10)
}

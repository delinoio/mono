// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

// hostNameservers reads the DNS servers of the Windows host on every call,
// so a change of the host DNS configuration (a VPN, a network switch) applies
// to the next query. See dnsforward.go.
var hostNameservers = windowsNameservers

// windowsNameservers returns the DNS servers ("ip:53") of the operational
// adapters that have a gateway, in adapter order and without repeats. It
// applies the rules of the Go resolver on Windows, so that the typed lookups
// and the forwarded record types use the same servers, and it returns
// nothing when the adapter table cannot be read.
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
	var servers []string
	seen := map[string]bool{}
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp || aa.FirstGatewayAddress == nil {
			continue
		}
		for dns := aa.FirstDnsServerAddress; dns != nil; dns = dns.Next {
			ip := dns.Address.IP()
			if ip == nil {
				continue
			}
			if ip.To4() == nil && ip[0] == 0xfe && ip[1] == 0xc0 {
				// fec0::/10 are the deprecated site-local anycast addresses
				// that Windows sets when no IPv6 DNS server is configured.
				continue
			}
			server := net.JoinHostPort(ip.String(), "53")
			if !seen[server] {
				seen[server] = true
				servers = append(servers, server)
			}
		}
	}
	return servers
}

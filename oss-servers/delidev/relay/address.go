// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

func trusted(proxies []netip.Prefix, address netip.Addr) bool {
	return slices.ContainsFunc(proxies, func(p netip.Prefix) bool { return p.Contains(address) })
}

// sourceAddress returns the key that the registration limit counts. It starts at
// the peer of the connection and follows X-Forwarded-For from its end while the
// address belongs to a trusted proxy, so a caller cannot choose its own address.
func sourceAddress(proxies []netip.Prefix, peer string, header http.Header) string {
	addrPort, err := netip.ParseAddrPort(peer)
	if err != nil {
		return "unknown"
	}
	address := addrPort.Addr().Unmap().WithZone("")
	forwarded := strings.Split(strings.Join(header.Values("X-Forwarded-For"), ","), ",")
	for i := len(forwarded) - 1; i >= 0 && trusted(proxies, address); i-- {
		next, err := netip.ParseAddr(strings.TrimSpace(forwarded[i]))
		if err != nil {
			break
		}
		address = next.Unmap().WithZone("")
	}
	if address.Is6() {
		// One subscriber usually has a whole /64 network.
		network, _ := address.Prefix(64)
		return network.String()
	}
	return address.String()
}

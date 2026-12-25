// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

func prefixes(texts ...string) []netip.Prefix {
	networks := make([]netip.Prefix, len(texts))
	for i, text := range texts {
		networks[i] = netip.MustParsePrefix(text)
	}
	return networks
}

var (
	// proxyNetworks contains the reverse proxy. Caddy reaches the container on a
	// Docker network, and the container publishes no port, so every peer in a
	// private network is Caddy.
	proxyNetworks = prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7", "127.0.0.0/8", "::1/128")
	// cloudflareNetworks are the addresses that Cloudflare connects from:
	// https://www.cloudflare.com/ips/. Update them when Cloudflare changes the
	// list. A request from a missing address counts as one source address.
	cloudflareNetworks = prefixes(
		"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18",
		"108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20", "197.234.240.0/22", "198.41.128.0/17",
		"162.158.0.0/15", "104.16.0.0/13", "104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
		"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32", "2405:8100::/32",
		"2a06:98c0::/29", "2c0f:f248::/32",
	)
)

func contains(networks []netip.Prefix, address netip.Addr) bool {
	return slices.ContainsFunc(networks, func(p netip.Prefix) bool { return p.Contains(address) })
}

func parseAddress(text string) (netip.Addr, bool) {
	address, err := netip.ParseAddr(strings.TrimSpace(text))
	return address.Unmap().WithZone(""), err == nil
}

// clientAddress replaces X-Forwarded-For with the address of the caller, which
// the relay uses for its registration limit.
//
// Caddy trusts no proxy, so the last entry of the header is the peer of Caddy.
// Behind a proxied DNS record, this peer is Cloudflare, and all callers would
// share a few addresses. Cloudflare then names the caller in CF-Connecting-IP,
// and it replaces a value that the caller sent. Any other peer could forge that
// header, so only the peer itself counts.
func clientAddress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		caller, known := parseAddress(forwarded[len(forwarded)-1])
		if known && contains(cloudflareNetworks, caller) {
			if values := r.Header.Values("CF-Connecting-IP"); len(values) == 1 {
				if address, ok := parseAddress(values[0]); ok {
					caller = address
				}
			}
		}
		request := *r
		request.Header = r.Header.Clone()
		request.Header.Del("X-Forwarded-For")
		if known {
			request.Header.Set("X-Forwarded-For", caller.String())
		}
		next.ServeHTTP(w, &request)
	})
}

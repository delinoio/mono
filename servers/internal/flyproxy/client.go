// SPDX-License-Identifier: FSL-1.1-ALv2

// Package flyproxy adapts Fly Proxy's client address to the single trusted
// forwarding hop that the hosted servers use for rate limiting.
package flyproxy

import (
	"net/http"
	"net/netip"
	"os"
)

// Wrap preserves local and VPS behavior. On Fly, the public listener binds
// only IPv4 so other Machines cannot reach it through the private IPv6 network.
// Fly's X-Forwarded-For can end in a proxy address. Never forward that chain.
func Wrap(next http.Handler) http.Handler {
	if os.Getenv("FLY_APP_NAME") == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("X-Forwarded-For")
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		if err == nil && peer.Addr().Unmap().Is4() && peer.Addr().Unmap().IsPrivate() {
			if values := r.Header.Values("Fly-Client-IP"); len(values) == 1 {
				if ip, err := netip.ParseAddr(values[0]); err == nil && ip.Zone() == "" {
					r.Header.Set("X-Forwarded-For", ip.Unmap().String())
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
